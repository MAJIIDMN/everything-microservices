package messaging_test

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/MAJIIDMN/everything-microservices/internal/database"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/testdb"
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
	url    string
	offset atomic.Int64 // what the clock is ahead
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
	return &world{T: t, url: url}
}

var databases atomic.Int64

func (w *world) now() time.Time { return time.Now().Add(time.Duration(w.offset.Load())) }

type process struct {
	*world
	sender *messaging.Module
	bus    *messaging.Bus
}

func (w *world) process() *process {
	p := &process{world: w, bus: messaging.NewBus(w.now, slog.New(slog.DiscardHandler))}
	p.sender = p.module("catalog")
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

func (p *process) listen(name string, handle func(ctx context.Context, tx *messaging.Tx, data noted) error) {
	messaging.Subscribe(p.module(name), "Noted", handle)
}

func (p *process) publish(text string) {
	p.Helper()
	err := p.sender.InTx(p.Context(), func(tx *messaging.Tx) error { return tx.Publish(p.Context(), noted{text}) })
	if err != nil {
		p.Fatal(err)
	}
}

// deliver sends what is due and returns how many events that were.
func (p *process) deliver(ctx context.Context) int {
	p.Helper()
	for count := 0; ; count++ {
		found, err := p.sender.Deliver(ctx)
		if err != nil {
			p.Error(err)
		}
		if !found {
			return count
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
	if count := p.deliver(t.Context()); count != 1 || len(got) != 1 || got[0] != "committed" {
		t.Errorf("%d deliveries of %v", count, got)
	}
}

func TestACrashBetweenCommitAndDeliveryLosesNoEvent(t *testing.T) {
	w := newWorld(t)
	first := w.process()
	first.publish("never sent") // the process dies before its relay starts
	dying, die := context.WithCancel(t.Context())
	first.listen("learning", func(context.Context, *messaging.Tx, noted) error {
		die() // the process dies in the middle of the delivery
		return dying.Err()
	})
	_, _ = first.sender.Deliver(dying)

	second := w.process()
	handled := 0
	second.listen("learning", func(context.Context, *messaging.Tx, noted) error {
		handled++
		return nil
	})
	if second.deliver(t.Context()) != 0 {
		t.Error("the event was taken while the first process may still be working on it")
	}
	w.offset.Store(int64(31 * time.Second))
	if count := second.deliver(t.Context()); count != 1 || handled != 1 {
		t.Errorf("delivered %d times, handled %d times", count, handled)
	}
}

func TestAnEventDeliveredTwiceIsHandledOnce(t *testing.T) {
	p := newWorld(t).process()
	handled := 0
	p.listen("learning", func(context.Context, *messaging.Tx, noted) error {
		handled++
		return nil
	})
	p.publish("once")
	p.deliver(t.Context())
	// The process died after the delivery and before it could note it.
	if _, err := p.sender.DB.Exec(t.Context(), "UPDATE catalog.outbox SET published_at = NULL, next_attempt_at = '-infinity'"); err != nil {
		t.Fatal(err)
	}
	if count := p.deliver(t.Context()); count != 1 || handled != 1 {
		t.Errorf("delivered again %d times, handled %d times", count, handled)
	}
}

func TestAListenerThatFailsIsAskedAgainAlone(t *testing.T) {
	p := newWorld(t).process()
	failing, fine := 0, 0
	p.listen("learning", func(ctx context.Context, tx *messaging.Tx, _ noted) error {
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
	for _, step := range []struct {
		wait              time.Duration
		deliveries, tried int
	}{{0, 1, 1}, {900 * time.Millisecond, 0, 1}, {200 * time.Millisecond, 1, 2}, {1800 * time.Millisecond, 0, 2}, {time.Second, 1, 3}, {time.Hour, 0, 3}} {
		p.offset.Add(int64(step.wait))
		if got := p.deliver(t.Context()); got != step.deliveries || failing != step.tried || fine != 1 {
			t.Errorf("after %s: %d deliveries, %d tries and %d of the other listener", step.wait, got, failing, fine)
		}
	}
}

func TestTwoRelaysNeverSendTheSameEventAtTheSameTime(t *testing.T) {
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
	var relays sync.WaitGroup
	var deliveries atomic.Int64
	for _, p := range processes {
		p.listen("learning", handle)
		for range 4 {
			relays.Go(func() { deliveries.Add(int64(p.deliver(t.Context()))) })
		}
	}
	relays.Wait()
	if deliveries.Load() != events || len(times) != events {
		t.Errorf("%d events needed %d deliveries, %d arrived", events, deliveries.Load(), len(times))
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
	p.listen("learning", func(context.Context, *messaging.Tx, noted) error {
		arrived <- struct{}{}
		return nil
	})
	jobs := p.sender.Jobs()
	for i := range jobs {
		jobs[i].Pause = time.Hour // without the wake-up nothing would happen today
	}
	relay := worker.Start(slog.New(slog.DiscardHandler), jobs...)
	defer func() { _ = relay.Stop(context.Background()) }()
	time.Sleep(100 * time.Millisecond) // the first rounds find nothing
	p.publish("now")
	select {
	case <-arrived:
	case <-time.After(5 * time.Second):
		t.Error("the event is still waiting")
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
	module := messaging.NewBus(time.Now, slog.New(slog.DiscardHandler)).Module("learning", nil)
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
