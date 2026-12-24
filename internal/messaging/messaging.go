// Package messaging connects the modules. A module changes its data in a transaction and tells
// the others about it with an event. Who listens is none of its business.
package messaging

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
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
}

// Data is what one type of event says. About returns the type and the subject.
type Data interface {
	About() (eventType, subject string)
}

// Bus knows who listens to what.
type Bus struct {
	now         func() time.Time
	log         *slog.Logger
	subscribers map[string][]subscriber // by the type of the event
	inTx        map[string][]subscriber // of the checkout, which still shares one transaction
}

type subscriber struct {
	module *Module
	data   reflect.Type
	handle func(ctx context.Context, tx *Tx, event Event) error
}

func NewBus(now func() time.Time, log *slog.Logger) *Bus {
	return &Bus{now: now, log: log, subscribers: map[string][]subscriber{}, inTx: map[string][]subscriber{}}
}

// Subscription tells which module listens to a type of event, and which fields it reads.
type Subscription struct {
	EventType string
	Module    string
	Data      reflect.Type
}

// Subscriptions lists all listeners, for the comparison with the schemas.
func (b *Bus) Subscriptions() []Subscription {
	var all []Subscription
	for _, subscribers := range []map[string][]subscriber{b.subscribers, b.inTx} {
		for eventType, listeners := range subscribers {
			for _, listener := range listeners {
				all = append(all, Subscription{eventType, listener.module.Name, listener.data})
			}
		}
	}
	return all
}

// Module is how one module reaches its data and the others.
type Module struct {
	Name string
	DB   *pgxpool.Pool
	bus  *Bus
	wake chan struct{} // tells the relays that an event was committed
}

func (b *Bus) Module(name string, db *pgxpool.Pool) *Module {
	return &Module{Name: name, DB: db, bus: b, wake: make(chan struct{}, relays)}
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
func Subscribe[D any](m *Module, eventType string, handle func(ctx context.Context, tx *Tx, data D) error) {
	m.bus.subscribers[eventType] = append(m.bus.subscribers[eventType], newSubscriber(m, handle))
}

// SubscribeInTx makes a module part of the transaction that publishes the event.
func SubscribeInTx[D any](m *Module, eventType string, handle func(ctx context.Context, tx *Tx, data D) error) {
	m.bus.inTx[eventType] = append(m.bus.inTx[eventType], newSubscriber(m, handle))
}

func newSubscriber[D any](m *Module, handle func(ctx context.Context, tx *Tx, data D) error) subscriber {
	return subscriber{
		module: m,
		data:   reflect.TypeFor[D](),
		handle: func(ctx context.Context, tx *Tx, event Event) error {
			var data D
			if err := json.Unmarshal(event.Data, &data); err != nil {
				return err
			}
			return handle(ctx, tx, data)
		},
	}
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
	for _, subscriber := range tx.module.bus.inTx[eventType] {
		if err := tx.become(ctx, subscriber.module); err != nil {
			return err
		}
		if err := subscriber.handle(ctx, &Tx{Tx: tx.Tx, module: subscriber.module}, event); err != nil {
			return fmt.Errorf("%s in %s: %w", eventType, subscriber.module.Name, err)
		}
	}
	return tx.become(ctx, tx.module)
}

// become takes the role of a module until the transaction ends or somebody else takes it.
func (tx *Tx) become(ctx context.Context, module *Module) error {
	_, err := tx.Exec(ctx, "SET LOCAL ROLE market_"+module.Name)
	return err
}

// NewID returns a UUIDv7. These ids sort by the time they were made.
func NewID() uuid.UUID {
	return uuid.Must(uuid.NewV7())
}
