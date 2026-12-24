// Package domain holds the rules of ordering: carts, orders, and what happens to an order after
// its payment. Read saga.go for the second part.
package domain

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	catalog "github.com/MAJIIDMN/everything-microservices/internal/modules/catalog/public"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/ordering/store"
	payments "github.com/MAJIIDMN/everything-microservices/internal/modules/payments/public"
	"github.com/MAJIIDMN/everything-microservices/internal/problem"
)

type Options struct {
	TimeToPay time.Duration // an order without a payment is cancelled after it
	Log       *slog.Logger  // for what goes wrong without an error for the caller
}

type Service struct {
	module   *messaging.Module
	queries  *store.Queries // outside of transactions
	catalog  catalog.Catalog
	payments payments.Payments
	options  Options
}

func New(module *messaging.Module, catalog catalog.Catalog, payments payments.Payments, options Options) *Service {
	s := &Service{module: module, queries: store.New(module.DB), catalog: catalog, payments: payments, options: options}
	s.listen()
	return s
}

func (s *Service) inTx(ctx context.Context, work func(tx *messaging.Tx, q *store.Queries) error) error {
	return s.module.InTx(ctx, func(tx *messaging.Tx) error { return work(tx, s.queries.WithTx(tx)) })
}

// courses asks catalog for courses and returns them by their id.
func (s *Service) courses(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]catalog.Course, error) {
	found, err := s.catalog.Courses(ctx, ids)
	courses := map[uuid.UUID]catalog.Course{}
	for _, course := range found {
		courses[course.ID] = course
	}
	return courses, err
}

func refuseOwned(ctx context.Context, q *store.Queries, userID uuid.UUID, courseIDs []uuid.UUID) error {
	owned, err := q.OwnsAny(ctx, store.OwnsAnyParams{UserID: userID, CourseIds: courseIDs})
	if err != nil {
		return err
	}
	if owned {
		return problem.New(problem.AlreadyEnrolled)
	}
	return nil
}
