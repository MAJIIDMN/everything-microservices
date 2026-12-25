package messaging_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/MAJIIDMN/everything-microservices/internal/database"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/testdb"
	"github.com/MAJIIDMN/everything-microservices/internal/testnats"
	"github.com/MAJIIDMN/everything-microservices/internal/worker"
)

// noted is an event for tests. Catalog sends it, learning and recommendations listen.
type noted struct {
	Text string `json:"text"`
}

func (noted) About() (string, string) { return "Noted", "note:1" }

// world is one database that several processes use. Each process has its own bus.
type world struct {
	*testing.T
	url    string // of the database
	nats   string
	name   string       // of the streams
	offset atomic.Int64 // what the clock of the outboxes is ahead
}

func newWorld(t *testing.T) *world {
	t.Helper()
	url, drop, err := testdb.Create(context.Background(), int(databases.Add(1)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(drop)
	if url == "" {
		t.Skip("needs PostgreSQL, see `make test-pg`")
	}
	if err := database.Migrate(t.Context(), url); err != nil {
		t.Fatal(err)
	}
	address := testnats.URL(t)
	return &world{T: t, url: url, nats: address, name: testnats.Name(t, address)}
}

var databases atomic.Int64

func (w *world) now() time.Time { return time.Now().Add(time.Duration(w.offset.Load())) }

type process struct {
	*world
	sender    *messaging.Module
	bus       *messaging.Bus
	listeners []*messaging.Module
}

func (w *world) process() *process {
	log := slog.New(slog.DiscardHandler)
	broker, err := messaging.Connect(w.nats, w.name, log)
	if err != nil {
		w.Fatal(err)
	}
	w.Cleanup(broker.Close)
	p := &process{world: w, bus: messaging.NewBus(broker, w.now, log)}
	p.bus.Retry = 20 * time.Millisecond
	p.sender = p.module("catalog")
	for started := time.Now(); broker.Ready(w.Context()) != nil; time.Sleep(time.Millisecond) {
		if time.Since(started) > 10*time.Second {
			w.Fatal("no connection to the broker")
		}
	}
	return p
}

func (p *process) module(name string) *messaging.Module {
	db, err := database.Open(p.url, name, 5)
	if err != nil {
		p.Fatal(err)
	}
	p.Cleanup(db.Close)
	return p.bus.Module(name, db)
}

func (p *process) listen(name string, handle func(ctx context.Context, tx *messaging.Tx, data noted) error) *messaging.Module {
	module := p.module(name)
	messaging.Subscribe(module, "Noted", handle)
	p.listeners = append(p.listeners, module)
	return module
}

func (p *process) publish(text string) {
	p.Helper()
	err := p.sender.InTx(p.Context(), func(tx *messaging.Tx) error { return tx.Publish(p.Context(), noted{text}) })
	if err != nil {
		p.Fatal(err)
	}
}

// deliver sends what is due and lets the listeners of this process handle it. It returns how many
// events it sent.
func (p *process) deliver() int {
	p.Helper()
	sent, err := testnats.Deliver(p.Context(), []*messaging.Module{p.sender}, p.listeners)
	if err != nil {
		p.Error(err)
	}
	return sent
}

func (p *process) count(sql string) (number int) {
	p.Helper()
	if err := p.sender.DB.QueryRow(p.Context(), sql).Scan(&number); err != nil {
		p.Fatal(err)
	}
	return number
}

// run starts the jobs of the process, as the program does it.
func (p *process) run() (stop func()) {
	jobs := p.sender.Relays()
	for _, module := range p.listeners {
		jobs = append(jobs, module.Listeners()...)
	}
	running := worker.Start(slog.New(slog.DiscardHandler), jobs...)
	stop = sync.OnceFunc(func() { _ = running.Stop(context.Background()) })
	p.Cleanup(stop)
	return stop
}

func (w *world) eventually(what string, reached func() bool) {
	w.Helper()
	for started := time.Now(); !reached(); time.Sleep(10 * time.Millisecond) {
		if time.Since(started) > 20*time.Second {
			w.Fatalf("%s: still waiting", what)
		}
	}
}

func TestAnEventLeavesWithItsTransaction(t *testing.T) {
	p := newWorld(t).process()
	var got []string
	p.listen("learning", func(_ context.Context, _ *messaging.Tx, data noted) error {
		got = append(got, data.Text)
		return nil
	})
	failure := errors.New("no")
	err := p.sender.InTx(t.Context(), func(tx *messaging.Tx) error {
		if err := tx.Publish(t.Context(), noted{"rolled back"}); err != nil {
			t.Fatal(err)
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatal(err)
	}
	p.publish("committed")
	if sent := p.deliver(); sent != 1 || len(got) != 1 || got[0] != "committed" {
		t.Errorf("%d events sent, got %v", sent, got)
	}
}

// A relay dies after it has reserved an event, and a listener dies before its transaction ends.
func TestACrashLosesNoEvent(t *testing.T) {
	w := newWorld(t)
	first := w.process()
	first.listen("learning", func(context.Context, *messaging.Tx, noted) error { return nil })
	first.publish("reserved")
	if _, err := first.sender.DB.Exec(t.Context(), "UPDATE catalog.outbox SET next_attempt_at = $1", w.now().Add(30*time.Second)); err != nil {
		t.Fatal(err)
	}

	second := w.process()
	handled := 0
	second.listen("learning", func(context.Context, *messaging.Tx, noted) error {
		handled++
		return nil
	})
	if second.deliver() != 0 {
		t.Error("the event was taken while the first process may still be working on it")
	}
	w.offset.Store(int64(31 * time.Second))
	if sent := second.deliver(); sent != 1 || handled != 1 {
		t.Errorf("sent %d times, handled %d times", sent, handled)
	}

	dying, die := context.WithCancel(t.Context())
	third := w.process()
	listener := third.listen("learning", func(ctx context.Context, tx *messaging.Tx, _ noted) error {
		_, err := tx.Exec(ctx, "INSERT INTO learning.progress VALUES ($1, $1, now())", uuid.Nil)
		die()
		return err
	})
	third.publish("in the middle")
	if _, err := third.sender.Send(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, _ = listener.Listen(dying, time.Second)
	if second.deliver(); handled != 2 {
		t.Errorf("handled %d times", handled)
	}
}

// Here the broker recognises the copy. The inbox does it for a replay, see the dead letters below.
func TestAnEventDeliveredTwiceIsHandledOnce(t *testing.T) {
	p := newWorld(t).process()
	handled := 0
	p.listen("learning", func(context.Context, *messaging.Tx, noted) error {
		handled++
		return nil
	})
	p.publish("once")
	p.deliver()
	// The process died after the broker had the event and before it could note that.
	forget := "UPDATE catalog.outbox SET published_at = NULL, next_attempt_at = '-infinity'"
	if _, err := p.sender.DB.Exec(t.Context(), forget); err != nil {
		t.Fatal(err)
	}
	if sent := p.deliver(); sent != 1 || handled != 1 {
		t.Errorf("sent again %d times, handled %d times", sent, handled)
	}
}

func TestAListenerThatFailsIsAskedAgainAlone(t *testing.T) {
	p := newWorld(t).process()
	failing, fine := 0, 0
	p.listen("learning", func(ctx context.Context, tx *messaging.Tx, data noted) error {
		if data.Text != "news" {
			return nil
		}
		failing++
		// This change goes back together with the note in the inbox.
		if _, err := tx.Exec(ctx, "INSERT INTO learning.progress VALUES ($1, $1, now())", uuid.Nil); err != nil {
			return err
		}
		if failing < 3 {
			return errors.New("not yet")
		}
		return nil
	})
	p.listen("recommendations", func(context.Context, *messaging.Tx, noted) error {
		fine++
		return nil
	})
	p.publish("news")
	p.publish("behind it")
	p.publish("and another one")
	p.deliver()
	if failing != 3 || fine != 3 {
		t.Errorf("%d tries, and %d events for the other listener", failing, fine)
	}
}

// The failing event does not come again during this test. So those behind it can only arrive when
// they do not wait for it, however slow the computer is.
func TestAFailingEventHoldsUpNobody(t *testing.T) {
	p := newWorld(t).process()
	p.bus.Retry = time.Hour
	var got []string
	learning := p.listen("learning", func(_ context.Context, _ *messaging.Tx, data noted) error {
		got = append(got, data.Text)
		if data.Text == "news" {
			return errors.New("never")
		}
		return nil
	})
	for _, text := range []string{"news", "behind it", "and another one"} {
		p.publish(text)
		if _, err := p.sender.Send(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		if _, err := learning.Listen(t.Context(), 10*time.Second); err != nil {
			t.Error(err)
		}
	}
	if want := []string{"news", "behind it", "and another one"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestThePauseBetweenAttemptsGrows(t *testing.T) {
	p := newWorld(t).process()
	var times []time.Time
	p.listen("learning", func(context.Context, *messaging.Tx, noted) error {
		times = append(times, time.Now())
		return errors.New("never")
	})
	p.publish("news")
	p.deliver()
	if len(times) != 5 {
		t.Fatalf("%d attempts, want 5", len(times))
	}
	for i := 1; i < len(times); i++ {
		if pause, least := times[i].Sub(times[i-1]), p.bus.Retry<<(i-1); pause < least {
			t.Errorf("pause %d took %s, want at least %s", i, pause, least)
		}
	}
}

func TestFiveFailuresMoveAnEventToTheDeadLettersAndAReplayBringsItBack(t *testing.T) {
	p := newWorld(t).process()
	attempts, fine, broken := 0, 0, true
	p.listen("learning", func(context.Context, *messaging.Tx, noted) error {
		attempts++
		if attempts == 1 {
			panic("a mistake in the code")
		}
		if broken {
			return errors.New("still broken")
		}
		return nil
	})
	p.listen("recommendations", func(context.Context, *messaging.Tx, noted) error {
		fine++
		return nil
	})
	letters := func() []messaging.DeadLetter {
		t.Helper()
		found, err := p.bus.DeadLetters(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	p.publish("poison")
	p.deliver()
	dead := letters()
	if attempts != 5 || len(dead) != 1 || dead[0].Listener != "learning" || dead[0].Reason != "still broken" || dead[0].Event.Type != "Noted" {
		t.Fatalf("%d attempts, dead letters %+v", attempts, dead)
	}

	// A replay before the repair comes back as a new dead letter.
	for _, repaired := range []bool{false, true} {
		broken = !repaired
		if err := p.bus.Replay(t.Context(), letters()[0]); err != nil {
			t.Fatal(err)
		}
		p.deliver()
		if got := len(letters()); got != map[bool]int{false: 1, true: 0}[repaired] {
			t.Errorf("repaired %t: %d dead letters", repaired, got)
		}
	}
	if attempts != 11 || fine != 1 {
		t.Errorf("%d attempts, and the other listener handled it %d times", attempts, fine)
	}
}

// The database of the listener is away. That is no fault of the event.
func TestAnEventKeepsItsAttemptsWhileTheDatabaseIsAway(t *testing.T) {
	w := newWorld(t)
	p := w.process()
	db, err := database.Open("postgres://nobody@127.0.0.1:1/none", "", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	blind := p.bus.Module("learning", db)
	handled := 0
	handle := func(context.Context, *messaging.Tx, noted) error {
		handled++
		return nil
	}
	messaging.Subscribe(blind, "Noted", handle)
	p.publish("news")
	if _, err := p.sender.Send(t.Context()); err != nil {
		t.Fatal(err)
	}
	for range 7 {
		if _, err := blind.Listen(t.Context(), 0); err == nil {
			t.Error("nobody hears about the database")
		}
	}
	healthy := w.process()
	healthy.listen("learning", handle)
	healthy.deliver()
	dead, err := healthy.bus.DeadLetters(t.Context())
	if err != nil || len(dead) != 0 || handled != 1 {
		t.Errorf("handled %d times, dead letters %v, %v", handled, dead, err)
	}
}

func TestTwoProcessesNeverHandleTheSameEventAtTheSameTime(t *testing.T) {
	w := newWorld(t)
	var mu sync.Mutex
	times := map[string]int{}
	handle := func(_ context.Context, _ *messaging.Tx, data noted) error {
		mu.Lock()
		times[data.Text]++
		mu.Unlock()
		time.Sleep(5 * time.Millisecond) // the others look for work in the meantime
		return nil
	}
	processes := []*process{w.process(), w.process()}
	const events = 40
	for range events {
		processes[0].publish(uuid.NewString())
	}
	var sent atomic.Int64
	var working sync.WaitGroup
	for _, p := range processes {
		p.listen("learning", handle)
		for range 4 {
			working.Go(func() { sent.Add(int64(p.deliver())) })
		}
	}
	working.Wait()
	if sent.Load() != events || len(times) != events {
		t.Errorf("%d events were sent %d times, %d arrived", events, sent.Load(), len(times))
	}
	for text, count := range times {
		if count != 1 {
			t.Errorf("%s arrived %d times", text, count)
		}
	}
}

func TestANewEventWakesTheRelay(t *testing.T) {
	p := newWorld(t).process()
	arrived := make(chan struct{}, 1)
	learning := p.listen("learning", func(context.Context, *messaging.Tx, noted) error {
		arrived <- struct{}{}
		return nil
	})
	jobs := p.sender.Relays()
	for i := range jobs {
		jobs[i].Pause = time.Hour // without the wake-up nothing would happen today
	}
	running := worker.Start(slog.New(slog.DiscardHandler), append(jobs, learning.Listeners()...)...)
	defer func() { _ = running.Stop(context.Background()) }()
	time.Sleep(100 * time.Millisecond) // the first rounds find nothing
	p.publish("now")
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Error("the event is still waiting")
	}
}

// Requests go on while the broker is away. The outbox grows, and drains by itself afterwards.
func TestABrokerThatIsAwayDelaysEventsOnly(t *testing.T) {
	w := newWorld(t)
	proxy := testnats.NewProxy(t, w.nats)
	w.nats = proxy.URL
	p := w.process()
	var handled atomic.Int64
	p.listen("learning", func(context.Context, *messaging.Tx, noted) error {
		handled.Add(1)
		return nil
	})
	stop := p.run()
	p.publish("before")
	unsent := func() int { return p.count("SELECT count(*) FROM catalog.outbox WHERE published_at IS NULL") }
	w.eventually("the first event", func() bool { return handled.Load() == 1 && unsent() == 0 })

	proxy.Cut()
	started := time.Now()
	for range 20 {
		p.publish("during")
	}
	if took := time.Since(started); took > 5*time.Second {
		t.Errorf("20 transactions took %s", took)
	}
	time.Sleep(1500 * time.Millisecond) // the relays look at least once
	if waiting := unsent(); waiting != 20 {
		t.Errorf("%d events wait, want 20", waiting)
	}

	proxy.Restore()
	w.eventually("the events", func() bool { return handled.Load() == 21 })
	stop() // which lets the relays finish. A listener can be faster than the note that an event is sent
	if waiting := unsent(); waiting != 0 {
		t.Errorf("%d events still wait", waiting)
	}
}

// The broker is killed while events are on their way: some in the outbox, some stored at the
// broker, some with a listener.
func TestARestartedBrokerLosesNoEvent(t *testing.T) {
	w := newWorld(t)
	server := testnats.NewContainer(t)
	w.nats = server.URL
	p := w.process()
	var mu sync.Mutex
	times := map[string]int{}
	p.listen("learning", func(_ context.Context, _ *messaging.Tx, data noted) error {
		mu.Lock()
		defer mu.Unlock()
		times[data.Text]++
		return nil
	})
	held := make(chan struct{})
	p.listen("recommendations", func(ctx context.Context, _ *messaging.Tx, _ noted) error {
		select {
		case <-held:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	p.run()
	const events = 60
	for number := range events {
		if number == events/3 {
			server.Kill()
		}
		if number == 2*events/3 {
			server.Start()
		}
		p.publish(uuid.NewString())
	}
	close(held)
	inboxes := func(module string) int {
		var count int
		for _, listener := range p.listeners {
			if listener.Name == module {
				if err := listener.DB.QueryRow(t.Context(), "SELECT count(*) FROM "+module+".inbox").Scan(&count); err != nil {
					t.Fatal(err)
				}
			}
		}
		return count
	}
	w.eventually("the events", func() bool { return inboxes("learning") == events && inboxes("recommendations") == events })
	mu.Lock()
	defer mu.Unlock()
	for text, count := range times {
		if count != 1 {
			t.Errorf("%s was handled %d times", text, count)
		}
	}
}

func TestTheOutboxHoldsTheWholeEvent(t *testing.T) {
	p := newWorld(t).process()
	p.publish("news")
	rows, err := p.sender.DB.Query(t.Context(), "SELECT payload FROM catalog.outbox")
	if err != nil {
		t.Fatal(err)
	}
	event, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[messaging.Event])
	if err != nil {
		t.Fatal(err)
	}
	if event.ID.Version() != 7 || event.Type != "Noted" || event.Version != 1 || event.Source != "catalog" ||
		event.Subject != "note:1" || event.OccurredAt.IsZero() || string(event.Data) != `{"text": "news"}` {
		t.Errorf("got %+v", event)
	}
}

func TestAModuleListensOnceToAType(t *testing.T) {
	module := messaging.NewBus(nil, time.Now, slog.New(slog.DiscardHandler)).Module("learning", nil)
	listen := func() {
		messaging.Subscribe(module, "Noted", func(context.Context, *messaging.Tx, noted) error { return nil })
	}
	listen()
	defer func() {
		if recover() == nil {
			t.Error("the inbox would hide the event from the second listener")
		}
	}()
	listen()
}

// The computer may sleep between two rounds. Then the pause is over although the last round asked for
// none, and that request still lies there when the next round makes its own.
func TestAListenerDoesNotWaitForItself(t *testing.T) {
	p := newWorld(t).process()
	learning := p.module("learning")
	messaging.Subscribe(learning, "Noted", func(context.Context, *messaging.Tx, noted) error { return nil })
	jobs := learning.Listeners()
	done := make(chan error, 1)
	go func() {
		last := jobs[len(jobs)-1]
		done <- errors.Join(last.Run(t.Context()), last.Run(t.Context()))
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(10 * time.Second):
		t.Error("the second round never ends")
	}
}
