package messaging_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/MAJIIDMN/everything-microservices/internal/database"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
)

const day = 24 * time.Hour

func (w *world) wait(d time.Duration) { w.offset.Add(int64(d)) }

func (p *process) exec(sql string, args ...any) {
	p.Helper()
	if _, err := p.sender.DB.Exec(p.Context(), sql, args...); err != nil {
		p.Fatal(err)
	}
}

// clean deletes what is old, as the jobs of the process do it.
func (p *process) clean() {
	p.Helper()
	for _, module := range p.listeners {
		if err := module.DeleteNotes(p.Context()); err != nil {
			p.Error(err)
		}
	}
	if err := p.sender.DeleteSent(p.Context()); err != nil {
		p.Error(err)
	}
}

func (p *process) notes() (number int) {
	p.Helper()
	if err := p.listeners[0].DB.QueryRow(p.Context(), "SELECT count(*) FROM learning.inbox").Scan(&number); err != nil {
		p.Fatal(err)
	}
	return number
}

func (p *process) events() int {
	p.Helper()
	return p.count("SELECT count(*) FROM catalog.outbox")
}

func TestOldEventsAndNotesAreDeleted(t *testing.T) {
	w := newWorld(t)
	p := w.process()
	p.listen("learning", func(context.Context, *messaging.Tx, noted) error { return nil })
	p.publish("sent")
	p.deliver()
	p.publish("never sent")
	w.wait(90 * day)
	p.clean()
	if p.events() != 2 || p.notes() != 1 {
		t.Errorf("after 90 days %d events and %d notes are left, want 2 and 1", p.events(), p.notes())
	}
	w.wait(day + time.Hour) // the audit needs the note for as long as the event is there
	p.clean()
	if p.events() != 1 || p.notes() != 1 {
		t.Errorf("after 91 days %d events and %d notes are left, want 1 and 1", p.events(), p.notes())
	}
	w.wait(day)
	p.clean()
	if p.events() != 1 || p.notes() != 0 {
		t.Errorf("after 92 days %d events and %d notes are left, want 1 and 0", p.events(), p.notes())
	}
	if p.count("SELECT count(*) FROM catalog.outbox WHERE published_at IS NULL") != 1 {
		t.Error("an event is gone that nobody has got")
	}
}

// More rows than one batch holds, and two processes that clean at the same time.
func TestTheCleanupGoesOnUntilNothingOldIsLeft(t *testing.T) {
	w := newWorld(t)
	first, second := w.process(), w.process()
	first.exec(`INSERT INTO catalog.outbox (id, type, payload, occurred_at, published_at, next_attempt_at)
		SELECT overlay(gen_random_uuid()::text placing '0193f0c2-7c1e-7' from 1 for 15)::uuid, 'Noted', '{}', now(), now(), now() FROM generate_series(1, 2500)`)
	done := make(chan error)
	for _, p := range []*process{first, second} {
		go func() { done <- p.sender.DeleteSent(t.Context()) }()
	}
	if err := errors.Join(<-done, <-done); err != nil {
		t.Error(err)
	}
	if left := first.events(); left != 0 {
		t.Errorf("%d events are left", left)
	}
}

// The note of an event is gone, and the event comes once more. Nobody can tell any more whether it was
// handled, so it must not count again.
func TestADuplicateIsRefusedHoweverLateItComes(t *testing.T) {
	w := newWorld(t)
	p := w.process()
	handled := 0
	p.listen("learning", func(context.Context, *messaging.Tx, noted) error {
		handled++
		return nil
	})
	p.publish("once")
	p.deliver()
	var event []byte
	if err := p.sender.DB.QueryRow(t.Context(), "SELECT payload FROM catalog.outbox").Scan(&event); err != nil {
		t.Fatal(err)
	}
	broker, err := nats.Connect(w.nats)
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()
	for _, age := range []time.Duration{89 * day, 3*day + time.Hour} {
		w.wait(age)
		p.clean()
		// Without the id of the event, or the broker would drop the copy.
		if _, err := broker.Request(w.name+".catalog.Noted.v1", event, 5*time.Second); err != nil {
			t.Fatal(err)
		}
		p.deliver()
		if handled != 1 {
			t.Errorf("handled %d times", handled)
		}
	}
	if p.notes() != 0 {
		t.Error("the note is still there, so this test proves nothing")
	}
	dead, err := p.bus.DeadLetters(t.Context())
	if err != nil || len(dead) != 1 || !strings.Contains(dead[0].Reason, "too old") {
		t.Errorf("dead letters %+v, %v", dead, err)
	}
	// Those who had handled it would refuse it as well, and make more dead letters.
	if err := p.bus.Replay(t.Context(), dead[0]); !errors.Is(err, messaging.ErrTooOld) {
		t.Errorf("the replay says %v", err)
	}
	if dead, err := p.bus.DeadLetters(t.Context()); err != nil || len(dead) != 1 {
		t.Errorf("%d dead letters are left, %v", len(dead), err)
	}
}

// Every batch stops for a second before it commits. Purchases must not notice.
func TestTheCleanupHoldsUpNobody(t *testing.T) {
	w := newWorld(t)
	p := w.process()
	p.listen("learning", func(context.Context, *messaging.Tx, noted) error { return nil })
	p.publish("old")
	p.deliver()
	w.wait(93 * day)
	owner, err := database.Open(w.url, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	for _, sql := range []string{
		`CREATE FUNCTION public.slowly() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_sleep(1); RETURN NULL; END $$`,
		`CREATE TRIGGER slowly AFTER DELETE ON catalog.outbox FOR EACH STATEMENT EXECUTE FUNCTION public.slowly()`,
		`CREATE TRIGGER slowly AFTER DELETE ON learning.inbox FOR EACH STATEMENT EXECUTE FUNCTION public.slowly()`,
	} {
		if _, err := owner.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}

	cleaned := make(chan struct{})
	go func() {
		p.clean()
		close(cleaned)
	}()
	rounds := 0
	var slowest time.Duration
	for working := true; working; rounds++ {
		select {
		case <-cleaned:
			working = false
		default:
		}
		started := time.Now()
		p.exec(`INSERT INTO catalog.outbox (id, type, payload, occurred_at, next_attempt_at) VALUES ($1, 'Noted', '{}', now(), 'infinity')`, messaging.NewID())
		p.exec(`UPDATE catalog.outbox SET attempts = attempts + 1 WHERE id = (SELECT id FROM catalog.outbox WHERE published_at IS NULL LIMIT 1 FOR UPDATE SKIP LOCKED)`)
		if _, err := p.listeners[0].DB.Exec(t.Context(), "INSERT INTO learning.inbox VALUES ($1, now())", messaging.NewID()); err != nil {
			t.Fatal(err)
		}
		slowest = max(slowest, time.Since(started))
	}
	if rounds < 20 || slowest > 500*time.Millisecond {
		t.Errorf("%d events during the cleanup, and one took %s", rounds, slowest)
	}
}

// The rows of the old place are part of what a cut-over compares, so it must not touch them.
func TestAModuleThatHasMovedDeletesNothing(t *testing.T) {
	w := newWorld(t)
	p := w.process()
	learning := p.listen("learning", func(context.Context, *messaging.Tx, noted) error { return nil })
	p.publish("old")
	p.deliver()
	w.wait(93 * day)
	elsewhere := func(context.Context) (bool, error) { return false, nil }
	p.sender.Here, learning.Here = elsewhere, elsewhere
	p.clean()
	if p.events() != 1 || p.notes() != 1 {
		t.Errorf("%d events and %d notes are left", p.events(), p.notes())
	}
}

func TestTheJobsClean(t *testing.T) {
	p := newWorld(t).process()
	learning := p.listen("learning", func(context.Context, *messaging.Tx, noted) error { return nil })
	names := []string{}
	for _, job := range append(p.sender.Relays(), learning.Listeners()...) {
		names = append(names, job.Name)
	}
	for _, want := range []string{"delete sent events of catalog", "delete notes of learning"} {
		if !slices.Contains(names, want) {
			t.Errorf("no job %q in %v", want, names)
		}
	}
}
