// Package messaging connects the modules. A module changes its data in a transaction and tells
// the others about it with an event. Who listens is none of its business.
package messaging

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MAJIIDMN/everything-microservices/internal/telemetry"
)

// Event is something that happened in a module. Its form is in contracts/events/.
type Event struct {
	ID         uuid.UUID       `json:"id"`
	Type       string          `json:"type"`
	Version    int             `json:"version"`
	OccurredAt time.Time       `json:"occurred_at"`
	Source     string          `json:"source"`  // the module
	Subject    string          `json:"subject"` // what it is about, for example "order:<id>"
	Data       json.RawMessage `json:"data"`
	// Traceparent is the trace that it belongs to, "" when nobody records one. The event may wait in
	// the outbox or at the broker, and its trace goes on when somebody handles it.
	Traceparent string `json:"traceparent,omitempty"`
}

// Data is what one type of event says. About returns the type and the subject.
type Data interface {
	About() (eventType, subject string)
}

// Bus knows who listens to what in this process, and how events travel to others.
type Bus struct {
	// StreamsOfOthers is for a service. It may not make the streams or change them, so it waits until the
	// core has made them.
	StreamsOfOthers bool

	Retry   time.Duration // the pause after the first failure of a listener. It doubles each time
	AckWait time.Duration // a listener that says nothing for this long is dead, and another one gets the event

	now         func() time.Time
	log         *slog.Logger
	broker      *Broker
	topology    topology
	subscribers map[string][]subscriber // by the type of the event
}

type subscriber struct {
	module *Module
	data   reflect.Type
	handle func(ctx context.Context, tx *Tx, event Event) error
}

func NewBus(broker *Broker, now func() time.Time, log *slog.Logger) *Bus {
	return &Bus{Retry: time.Second, AckWait: reserved, broker: broker, now: now, log: log, subscribers: map[string][]subscriber{}}
}

// Subscription tells who listens to a type of event, and which fields it reads.
type Subscription struct {
	EventType string
	Consumer  string
	Data      reflect.Type
}

// Subscriptions lists all listeners, for the comparison with the schemas.
func (b *Bus) Subscriptions() []Subscription {
	var all []Subscription
	for eventType, listeners := range b.subscribers {
		for _, listener := range listeners {
			all = append(all, Subscription{eventType, listener.module.Consumer, listener.data})
		}
	}
	return all
}

// Module is how one module reaches its data and the others.
type Module struct {
	Name string // also of its schema
	DB   *pgxpool.Pool
	// Consumer is its name at the broker, where two readers of the same events need two names.
	Consumer string
	// Here tells whether the module works in this process. Without it, it always does.
	Here func(ctx context.Context) (bool, error)
	// AloneAtBroker is for a module whose name at the broker nobody else uses. When it is not here any
	// more, the broker must not keep events for it. They would fill the stream, and nobody could sell.
	AloneAtBroker bool

	bus  *Bus
	wake chan struct{} // tells the relays that an event was committed
}

func (b *Bus) Module(name string, db *pgxpool.Pool) *Module {
	return &Module{Name: name, Consumer: name, DB: db, bus: b, wake: make(chan struct{}, relays)}
}

// Now is in UTC and as exact as PostgreSQL, so a value is the same before and after it is stored.
func (m *Module) Now() time.Time {
	return m.bus.now().UTC().Truncate(time.Microsecond)
}

// Tx is a transaction of one module.
type Tx struct {
	pgx.Tx
	module    *Module
	published bool
}

// InTx runs work in one transaction. It commits when work returns nil and rolls back otherwise.
func (m *Module) InTx(ctx context.Context, work func(tx *Tx) error) error {
	published := false
	err := pgx.BeginFunc(ctx, m.DB, func(tx pgx.Tx) error {
		own := &Tx{Tx: tx, module: m}
		err := work(own)
		published = own.published
		return err
	})
	if err == nil && published {
		m.wakeRelay()
	}
	return err
}

// InSnapshot runs queries that belong together. A change between two of them stays invisible.
func (m *Module) InSnapshot(ctx context.Context, read func(tx pgx.Tx) error) error {
	snapshot := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	return pgx.BeginTxFunc(ctx, m.DB, snapshot, read)
}

// Subscribe makes a module listen to one type of event. handle changes data with the
// transaction it gets, so that the change and the note that the event was handled belong together.
// A second listener of the same module for a type would never hear of it: the inbox knows the
// event by then.
func Subscribe[D any](m *Module, eventType string, handle func(ctx context.Context, tx *Tx, data D) error) {
	if slices.ContainsFunc(m.bus.subscribers[eventType], func(s subscriber) bool { return s.module.Name == m.Name }) {
		panic(m.Name + " listens to " + eventType + " twice")
	}
	m.bus.subscribers[eventType] = append(m.bus.subscribers[eventType], subscriber{
		module: m,
		data:   reflect.TypeFor[D](),
		handle: func(ctx context.Context, tx *Tx, event Event) error {
			var data D
			if err := json.Unmarshal(event.Data, &data); err != nil {
				return err
			}
			return handle(ctx, tx, data)
		},
	})
}

// Publish writes an event into the outbox. It leaves when the transaction commits, and it never
// existed when the transaction rolls back.
func (tx *Tx) Publish(ctx context.Context, data Data) error {
	content, err := json.Marshal(data)
	if err != nil {
		return err
	}
	eventType, subject := data.About()
	event := Event{
		ID:         NewID(),
		Type:       eventType,
		Version:    1,
		OccurredAt: tx.module.Now(),
		Source:     tx.module.Name,
		Subject:    subject,
		Data:       content,

		Traceparent: telemetry.Traceparent(ctx),
	}
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "INSERT INTO "+tx.module.Name+".outbox (id, type, payload, occurred_at, next_attempt_at) VALUES ($1, $2, $3, $4, $4)",
		event.ID, event.Type, payload, event.OccurredAt)
	if err != nil {
		return fmt.Errorf("outbox: %w", err)
	}
	tx.published = true
	return nil
}

// NewID returns a UUIDv7. These ids sort by the time they were made.
func NewID() uuid.UUID {
	return uuid.Must(uuid.NewV7())
}
