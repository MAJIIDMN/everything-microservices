// Package messaging connects the modules. A module changes its data in a transaction and tells
// the others about it with an event. Who listens is none of its business.
package messaging

import (
	"context"
	"encoding/json"
	"fmt"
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
	subscribers map[string][]subscriber // by the type of the event
}

type subscriber struct {
	module *Module
	handle func(ctx context.Context, tx *Tx, event Event) error
}

func NewBus(now func() time.Time) *Bus {
	return &Bus{now: now, subscribers: map[string][]subscriber{}}
}

// Module is how one module reaches its data and the others.
type Module struct {
	Name string
	DB   *pgxpool.Pool
	bus  *Bus
}

func (b *Bus) Module(name string, db *pgxpool.Pool) *Module {
	return &Module{Name: name, DB: db, bus: b}
}

// Now is in UTC and as exact as PostgreSQL, so a value is the same before and after it is stored.
func (m *Module) Now() time.Time {
	return m.bus.now().UTC().Truncate(time.Microsecond)
}

// Tx is a transaction of one module.
type Tx struct {
	pgx.Tx
	module *Module
}

// InTx runs work in one transaction. It commits when work returns nil and rolls back otherwise.
func (m *Module) InTx(ctx context.Context, work func(tx *Tx) error) error {
	return pgx.BeginFunc(ctx, m.DB, func(tx pgx.Tx) error {
		return work(&Tx{Tx: tx, module: m})
	})
}

// InSnapshot runs queries that belong together. A change between two of them stays invisible.
func (m *Module) InSnapshot(ctx context.Context, read func(tx pgx.Tx) error) error {
	snapshot := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	return pgx.BeginTxFunc(ctx, m.DB, snapshot, read)
}

// Subscribe makes a module listen to one type of event. handle changes data with the
// transaction it gets, so that the change and the note that the event was handled belong together.
func Subscribe[D any](m *Module, eventType string, handle func(ctx context.Context, tx *Tx, data D) error) {
	m.bus.subscribers[eventType] = append(m.bus.subscribers[eventType], subscriber{
		module: m,
		handle: func(ctx context.Context, tx *Tx, event Event) error {
			var data D
			if err := json.Unmarshal(event.Data, &data); err != nil {
				return err
			}
			return handle(ctx, tx, data)
		},
	})
}

// Publish tells the other modules. They change their data in the same transaction.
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
	for _, subscriber := range tx.module.bus.subscribers[eventType] {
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
