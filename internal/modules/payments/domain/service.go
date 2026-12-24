package domain

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/provider"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/store"
)

type Options struct {
	Provider      *provider.Client
	WebhookSecret string        // shared with the provider
	CheckAfter    time.Duration // without a report the provider is asked after this time
	Log           *slog.Logger  // for what goes wrong without an error for the caller
}

// Service is also the public.Payments of ordering.
type Service struct {
	module  *messaging.Module
	queries *store.Queries // outside of transactions
	options Options
}

func New(module *messaging.Module, options Options) *Service {
	s := &Service{module: module, queries: store.New(module.DB), options: options}
	messaging.SubscribeInTx(module, "RefundRequested", s.refundRequested)
	return s
}

func (s *Service) inTx(ctx context.Context, work func(tx *messaging.Tx, q *store.Queries) error) error {
	return s.module.InTx(ctx, func(tx *messaging.Tx) error { return work(tx, s.queries.WithTx(tx)) })
}

type refundRequested struct {
	PaymentID uuid.UUID `json:"payment_id"`
}

// refundRequested lets the worker send the money back. Money that is back already stays there.
func (s *Service) refundRequested(ctx context.Context, tx *messaging.Tx, e refundRequested) error {
	q := s.queries.WithTx(tx)
	payment, err := q.LockPayment(ctx, e.PaymentID)
	if err != nil || payment.Status != "captured" {
		return err
	}
	return q.RequestRefund(ctx, store.RequestRefundParams{ID: payment.ID, Now: s.module.Now()})
}
