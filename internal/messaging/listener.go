package messaging

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/MAJIIDMN/everything-microservices/internal/logging"
	"github.com/MAJIIDMN/everything-microservices/internal/worker"
)

// A listener takes one event after the other from the broker. It acknowledges an event after its
// own transaction has committed. When the process dies in between, the event comes again, and the
// inbox knows it.

const (
	listeners   = 4 // of each module, in each process
	maxAttempts = 5 // then the event goes to the dead letters
)

// Listeners are the jobs that handle events for this module, and one that deletes old notes about them.
func (m *Module) Listeners() []worker.Job {
	jobs := []worker.Job{{Name: "delete notes of " + m.Name, Pause: cleaningPause, Run: m.DeleteNotes}}
	for range listeners {
		again := make(chan struct{}, 1)
		jobs = append(jobs, worker.Job{Name: "listen for " + m.Name, Pause: time.Second, Wake: again, Run: func(ctx context.Context) error {
			_, err := m.listen(ctx, time.Second)
			if errors.Is(err, ErrNoBroker) || errors.Is(err, errElsewhere) {
				return nil // look again after the pause. The connection reports its loss by itself
			}
			if err == nil {
				again <- struct{}{} // without a pause
			}
			return err
		}})
	}
	return jobs
}

// Listen waits for the next event and handles it. It returns false when none came. Without a time
// to wait it only looks. The error of a handler is logged, and the event comes again later.
func (m *Module) Listen(ctx context.Context, wait time.Duration) (found bool, err error) {
	found, err = m.listen(ctx, wait)
	if errors.Is(err, errElsewhere) {
		return false, nil
	}
	return found, err
}

var errElsewhere = errors.New("the module works in another process")

func (m *Module) listen(ctx context.Context, wait time.Duration) (found bool, err error) {
	consumers, err := m.bus.consumers(ctx)
	if err != nil {
		return false, err
	}
	if !m.bus.broker.conn.IsConnected() {
		return false, ErrNoBroker
	}
	// Without its database the module leaves the events where they are. Otherwise each of them
	// would use up its attempts on a fault that is not its own.
	if err := m.DB.Ping(ctx); err != nil {
		return false, err
	}
	here, err := m.here(ctx)
	if err != nil {
		return false, err
	}
	if !here {
		if m.AloneAtBroker && consumers[m.Consumer] != nil {
			// It was made just before the module was retired, and nobody would ever empty it.
			if err := m.bus.broker.StopKeeping(ctx, m.Consumer); err != nil {
				return false, err
			}
			m.bus.forgetConsumers()
		}
		return false, errElsewhere
	}
	message, err := next(consumers[m.Consumer], wait)
	switch {
	case errors.Is(err, nats.ErrTimeout), errors.Is(err, jetstream.ErrNoMessages):
		return false, nil
	case err != nil:
		if !m.bus.broker.conn.IsConnected() {
			return false, ErrNoBroker
		}
		m.bus.forgetConsumers() // they may be gone together with the disk of the broker
		return false, err
	}
	return true, m.handle(ctx, message)
}

func next(consumer jetstream.Consumer, wait time.Duration) (jetstream.Msg, error) {
	if wait > 0 {
		return consumer.Next(jetstream.FetchMaxWait(wait))
	}
	batch, err := consumer.FetchNoWait(1)
	if err != nil {
		return nil, err
	}
	if message, ok := <-batch.Messages(); ok {
		return message, nil
	}
	return nil, cmp.Or(batch.Error(), error(jetstream.ErrNoMessages))
}

// handle lets the module react to an event, and tells the broker how it went.
//
// An event that fails steps aside: it comes again after 1, 2, 4 and 8 seconds, and those behind it
// go on. After the fifth attempt it waits in the dead letters for somebody to look at it.
func (m *Module) handle(ctx context.Context, message jetstream.Msg) error {
	about, err := message.Metadata()
	if err != nil {
		return err
	}
	var event Event
	cause := json.Unmarshal(message.Data(), &event)
	if cause == nil {
		cause = m.receive(ctx, event)
	}
	if cause == nil {
		return message.Ack()
	}
	if m.gone(ctx) {
		return message.NakWithDelay(m.bus.Retry) // for the process in the other place
	}
	attempt := int(about.NumDelivered)
	pause := m.bus.Retry << min(attempt-1, maxAttempts)
	log := m.bus.log.With("event", event.ID, "type", event.Type, "module", m.Name, "attempt", attempt, logging.Error(cause))
	if attempt < maxAttempts || m.DB.Ping(ctx) != nil {
		log.WarnContext(ctx, "event not handled")
		return message.NakWithDelay(pause)
	}
	if err := m.bus.broker.bury(ctx, m.Consumer, about.Sequence.Stream, message.Data(), cause); err != nil {
		log.ErrorContext(ctx, "event not handled, and the dead letters do not take it")
		return errors.Join(err, message.NakWithDelay(pause))
	}
	log.ErrorContext(ctx, "event moved to the dead letters")
	return message.Ack()
}

// receive lets the module react to an event once. The note in the inbox and the reaction are one
// transaction, so there is never one without the other.
func (m *Module) receive(ctx context.Context, event Event) (err error) {
	defer func() {
		if cause := recover(); cause != nil {
			err = fmt.Errorf("panic: %v\n%s", cause, debug.Stack())
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, giveUp)
	defer cancel()
	listening := m.bus.subscribers[event.Type]
	i := slices.IndexFunc(listening, func(s subscriber) bool { return s.module == m })
	if i < 0 {
		// A newer version of this process may have asked for it. It is not ours to drop.
		return fmt.Errorf("%s does not listen to %s", m.Name, event.Type)
	}
	ctx, span := startSpan(ctx, "handle", m.Consumer, event, trace.SpanKindConsumer)
	defer func() {
		if err != nil {
			span.SetStatus(codes.Error, "") // the log has the reason
		}
		span.End()
	}()
	return m.InTx(ctx, func(tx *Tx) error {
		isNew, err := noteEvent(ctx, tx, event.ID)
		if err != nil || !isNew {
			return err
		}
		if m.bus.tooOld(event) {
			return ErrTooOld
		}
		return listening[i].handle(ctx, tx, event)
	})
}

func noteEvent(ctx context.Context, tx *Tx, id uuid.UUID) (isNew bool, err error) {
	tag, err := tx.Exec(ctx, "INSERT INTO "+tx.module.Name+".inbox VALUES ($1, $2) ON CONFLICT DO NOTHING", id, tx.module.Now())
	if err != nil {
		return false, fmt.Errorf("inbox: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}
