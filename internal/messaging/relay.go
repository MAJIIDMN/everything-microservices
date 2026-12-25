package messaging

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/MAJIIDMN/everything-microservices/internal/worker"
)

// The relay brings events from the outbox of a module to the broker. An event can be sent more than
// once, late, and in another order than it was written. It cannot get lost: it counts as sent only
// after the broker has stored it.

const (
	relays   = 4                // of each module, in each process
	reserved = 30 * time.Second // an event belongs to one relay or one listener for this long
	giveUp   = 20 * time.Second // earlier than that, so that two never work on the same event
)

// Relays are the jobs that send the events of this module, and one that deletes old ones.
func (m *Module) Relays() []worker.Job {
	jobs := []worker.Job{{Name: "delete sent events of " + m.Name, Pause: cleaningPause, Run: m.DeleteSent}}
	for range relays {
		// A new event wakes a relay. The pause finds what was not sent the first time, and what
		// another process has left behind.
		jobs = append(jobs, worker.Job{Name: "send events of " + m.Name, Pause: time.Second, Wake: m.wake, Run: m.sendAll})
	}
	return jobs
}

// sendAll sends events until none is due. It stops after a while, so that a stop of the process
// does not have to wait for a long queue.
func (m *Module) sendAll(ctx context.Context) error {
	for started := time.Now(); time.Since(started) < 10*time.Second; {
		found, err := m.Send(ctx)
		if errors.Is(err, ErrNoBroker) {
			return nil // the connection reports its loss once, not once per second
		}
		if err != nil || !found {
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

// Send gives the event that waits longest to the broker. It returns false when none is due.
func (m *Module) Send(ctx context.Context) (found bool, err error) {
	// First, so that events stay untouched in the outbox while the broker is away.
	if _, err := m.bus.consumers(ctx); err != nil {
		return false, err
	}
	if !m.bus.broker.conn.IsConnected() {
		return false, ErrNoBroker
	}
	if here, err := m.here(ctx); err != nil || !here {
		return false, err
	}
	payload, err := m.claim(ctx)
	if errors.Is(err, pgx.ErrNoRows) || err != nil && m.gone(ctx) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var event Event
	if err := json.Unmarshal(payload, &event); err != nil {
		return true, err
	}
	ctx, span := startSpan(ctx, "send", m.Name, event, trace.SpanKindProducer)
	defer span.End()
	// The id lets the broker drop the second copy when its answer to the first one got lost.
	broker := m.bus.broker
	if err := broker.send(ctx, broker.subject(event.Source, event.Type, event.Version), event.ID.String(), nil, payload); err != nil {
		if errors.Is(err, jetstream.ErrNoStreamResponse) {
			m.bus.forgetConsumers()
		}
		span.SetStatus(codes.Error, "")
		_, later := m.DB.Exec(ctx, "UPDATE "+m.Name+".outbox SET next_attempt_at = $2 WHERE id = $1", event.ID, m.Now().Add(time.Second))
		return false, errors.Join(err, later)
	}
	_, err = m.DB.Exec(ctx, "UPDATE "+m.Name+".outbox SET published_at = $2 WHERE id = $1", event.ID, m.Now())
	if err != nil && m.gone(ctx) {
		return false, nil // the event is sent once more from the other place
	}
	return true, err
}

func (m *Module) here(ctx context.Context) (bool, error) {
	if m.Here == nil {
		return true, nil
	}
	return m.Here(ctx)
}

// gone explains an error: the module has moved away in the meantime.
func (m *Module) gone(ctx context.Context) bool {
	here, err := m.here(ctx)
	return err == nil && !here
}

// claim reserves an event. The reservation is a time in the row and no lock: it needs no open
// transaction while the broker works, and it ends by itself when the process dies.
func (m *Module) claim(ctx context.Context) (payload []byte, err error) {
	now := m.Now()
	err = m.DB.QueryRow(ctx, `UPDATE `+m.Name+`.outbox SET attempts = attempts + 1, next_attempt_at = $2
		WHERE id = (SELECT id FROM `+m.Name+`.outbox WHERE published_at IS NULL AND next_attempt_at <= $1
			ORDER BY next_attempt_at LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING payload`, now, now.Add(reserved)).Scan(&payload)
	return payload, err
}
