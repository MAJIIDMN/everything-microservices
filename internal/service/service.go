// Package service holds the rules of the shop. Each method is one use case and opens its own
// transactions. It knows nothing about HTTP.
package service

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/provider"
	"github.com/MAJIIDMN/everything-microservices/internal/store"
)

type Options struct {
	Now                     func() time.Time // time.Now when it is nil
	RegistrationsPerAddress int              // in 15 minutes
	TimeToPay               time.Duration    // an order without a payment is cancelled after it

	Provider           *provider.Client
	WebhookSecret      string        // shared with the provider
	CheckPaymentsAfter time.Duration // without a report the provider is asked after this time

	Log *slog.Logger // for what goes wrong without an error for the caller
}

type Service struct {
	db        *pgxpool.Pool
	queries   *store.Queries // outside of transactions
	passwords *auth.Passwords
	options   Options
}

func New(db *pgxpool.Pool, options Options) *Service {
	if options.Now == nil {
		options.Now = time.Now
	}
	if options.Log == nil {
		options.Log = slog.New(slog.DiscardHandler)
	}
	return &Service{db: db, queries: store.New(db), passwords: auth.NewPasswords(), options: options}
}

// Ready returns an error when the database does not answer.
func (s *Service) Ready(ctx context.Context) error {
	return s.db.Ping(ctx)
}

// inTx runs work in one transaction. It commits when work returns nil and rolls back otherwise.
func (s *Service) inTx(ctx context.Context, work func(q *store.Queries) error) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		return work(s.queries.WithTx(tx))
	})
}

// inSnapshot runs queries that belong together. A change between two of them stays invisible.
func (s *Service) inSnapshot(ctx context.Context, read func(q *store.Queries) error) error {
	snapshot := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	return pgx.BeginTxFunc(ctx, s.db, snapshot, func(tx pgx.Tx) error {
		return read(s.queries.WithTx(tx))
	})
}

// now is in UTC and as exact as PostgreSQL, so a value is the same before and after it is stored.
func (s *Service) now() time.Time {
	return s.options.Now().UTC().Truncate(time.Microsecond)
}

// newID returns a UUIDv7. These ids sort by the time they were made.
func newID() uuid.UUID {
	return uuid.Must(uuid.NewV7())
}
