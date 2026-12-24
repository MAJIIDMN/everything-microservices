package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/MAJIIDMN/everything-microservices/internal/logging"
	"github.com/MAJIIDMN/everything-microservices/internal/worker"
)

// The relay brings events from the outbox of a module to the listeners. An event can arrive more
// than once, late, and in another order than it was sent. It cannot get lost.

const (
	relays   = 4                // of each module, in each process
	reserved = 30 * time.Second // an event belongs to one relay for this long
	giveUp   = 20 * time.Second // earlier than that, so that two relays never work on the same event
	longest  = time.Minute      // between two attempts
)

// Jobs are the relays of the events that this module publishes.
func (m *Module) Jobs() []worker.Job {
	jobs := make([]worker.Job, relays)
	for i := range jobs {
		// A new event wakes a relay. The pause finds what is due again, and what another process
		// has left behind.
		jobs[i] = worker.Job{Name: "send events of " + m.Name, Pause: time.Second, Wake: m.wake, Run: m.deliverAll}
	}
	return jobs
}

// deliverAll sends events until none is due. It stops after a while, so that a stop of the
// process does not have to wait for a long queue.
func (m *Module) deliverAll(ctx context.Context) error {
	for started := time.Now(); time.Since(started) < 10*time.Second; {
		if found, err := m.Deliver(ctx); err != nil || !found {
			return err
		}
	}
	m.wakeRelay()
	return nil
}

func (m *Module) wakeRelay() {
	select {
	case m.wake <- struct{}{}:
	default: // every relay has a call waiting already
	}
}

// Deliver takes the event that waits longest and gives it to every listener. It returns false
// when none is due. The error of a listener is logged, and the event becomes due again later.
func (m *Module) Deliver(ctx context.Context) (found bool, err error) {
	event, attempts, err := m.claim(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, giveUp)
	defer cancel()
	failed := false
	for _, subscriber := range m.bus.subscribers[event.Type] {
		if err := subscriber.receive(ctx, event); err != nil {
			failed = true
			level := slog.LevelWarn
			if attempts >= 5 {
				level = slog.LevelError // it does not go away by itself
			}
			m.bus.log.Log(ctx, level, "event not handled", "event", event.ID, "type", event.Type,
				"module", subscriber.module.Name, "attempt", attempts, logging.Error(err))
		}
	}
	if failed {
		// 1, 2, 4, ... seconds. A listener that has handled the event ignores it next time.
		pause := min(longest, time.Second<<min(attempts-1, 10))
		_, err = m.DB.Exec(ctx, "UPDATE "+m.Name+".outbox SET next_attempt_at = $2 WHERE id = $1", event.ID, m.Now().Add(pause))
		return true, err
	}
	_, err = m.DB.Exec(ctx, "UPDATE "+m.Name+".outbox SET published_at = $2 WHERE id = $1", event.ID, m.Now())
	return true, err
}

// claim reserves an event. The reservation is a time in the row and no lock: it needs no open
// transaction while the listeners work, and it ends by itself when the process dies.
func (m *Module) claim(ctx context.Context) (event Event, attempts int, err error) {
	now := m.Now()
	var payload []byte
	err = m.DB.QueryRow(ctx, `UPDATE `+m.Name+`.outbox SET attempts = attempts + 1, next_attempt_at = $2
		WHERE id = (SELECT id FROM `+m.Name+`.outbox WHERE published_at IS NULL AND next_attempt_at <= $1
			ORDER BY next_attempt_at LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING payload, attempts`, now, now.Add(reserved)).Scan(&payload, &attempts)
	if err != nil {
		return event, attempts, err
	}
	return event, attempts, json.Unmarshal(payload, &event)
}

// receive lets a module react to an event once. The note in the inbox and the reaction are one
// transaction, so there is never one without the other.
func (s subscriber) receive(ctx context.Context, event Event) error {
	return s.module.InTx(ctx, func(tx *Tx) error {
		isNew, err := noteEvent(ctx, tx, event.ID)
		if err != nil || !isNew {
			return err
		}
		return s.handle(ctx, tx, event)
	})
}

func noteEvent(ctx context.Context, tx *Tx, id uuid.UUID) (isNew bool, err error) {
	tag, err := tx.Exec(ctx, "INSERT INTO "+tx.module.Name+".inbox VALUES ($1, $2) ON CONFLICT DO NOTHING", id, tx.module.Now())
	if err != nil {
		return false, fmt.Errorf("inbox: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}
