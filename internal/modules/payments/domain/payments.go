// Package domain holds the rules of payments.
//
// Two rules keep the money right. The provider is called outside of transactions, after the
// payment is stored. And whatever the provider reports goes through apply, which locks the
// payment first and only moves it forward. What a payment means for its order is not decided
// here: the events tell ordering, and ordering asks for the money to go back when it must.
package domain

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/MAJIIDMN/everything-microservices/internal/logging"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/provider"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/public"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/store"
	"github.com/MAJIIDMN/everything-microservices/internal/problem"
	"github.com/MAJIIDMN/everything-microservices/internal/telemetry"
)

// Start starts a payment. Its result comes later, by a webhook or because the worker asks. The same
// payment does not start twice, so a caller may repeat a call that got lost.
func (s *Service) Start(ctx context.Context, start public.Start) error {
	payment, err := s.open(ctx, start)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // an earlier call has started it, and the caller hears of the result like always
	}
	if err != nil {
		return err
	}
	charge, err := s.options.Provider.CreateCharge(ctx, payment.ID.String(), payment.AmountMinor, payment.Currency, start.Token)
	switch {
	case errors.Is(err, provider.ErrUnknownToken):
		return errors.Join(public.ErrUnknownToken, s.closeUnsent(ctx, payment, "unknown_token"))
	case errors.Is(err, provider.ErrNotReached):
		s.options.Log.WarnContext(ctx, "payment not started", "payment", payment.ID, logging.Error(err))
		return errors.Join(public.ErrUnavailable, s.closeUnsent(ctx, payment, "provider_unavailable"))
	case err != nil:
		// There may be a charge. The payment stays open until the worker has asked.
		s.options.Log.WarnContext(ctx, "payment without an answer", "payment", payment.ID, logging.Error(err))
		if err := s.askSoon(ctx, payment); err != nil {
			s.options.Log.ErrorContext(ctx, "the worker asks later", "payment", payment.ID, logging.Error(err))
		}
		return nil
	}
	if err := s.storeCharge(ctx, payment, charge.ID); err != nil {
		// The charge exists, so this is no failure of the payment. The worker finds it.
		s.options.Log.ErrorContext(ctx, "charge not stored", "payment", payment.ID, logging.Error(err))
	}
	return nil
}

func (s *Service) Known(ctx context.Context, ids []uuid.UUID) ([]uuid.UUID, error) {
	if here, err := s.Here(ctx); err != nil || !here {
		return nil, errors.Join(err, public.ErrMoved)
	}
	return s.queries.Known(ctx, ids)
}

func (s *Service) open(ctx context.Context, start public.Start) (store.Payment, error) {
	now := s.module.Now()
	payment, err := s.queries.CreatePayment(ctx, store.CreatePaymentParams{
		ID:          start.PaymentID,
		OrderID:     start.OrderID,
		AmountMinor: start.AmountMinor,
		Currency:    start.Currency,
		NextCheck:   now.Add(s.options.CheckAfter),
		Now:         now,
		Traceparent: trace(ctx),
	})
	var connect *pgconn.ConnectError
	if errors.As(err, &connect) { // nothing reached the database, so nothing is stored
		return payment, errors.Join(public.ErrUnavailable, err)
	}
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.ConstraintName == "uq_payments_active" {
		// The active payment may be this one: of two calls at the same moment, PostgreSQL can refuse
		// the second one here, before it looks at the id.
		known, err := s.queries.Known(ctx, []uuid.UUID{start.PaymentID})
		if err == nil && len(known) == 0 {
			err = public.ErrInProgress
		}
		return payment, cmp.Or(err, pgx.ErrNoRows)
	}
	return payment, moved(err)
}

// LongestID is how long the ids of the provider may be.
const LongestID = provider.LongestID

// trace returns the present trace for the row of a payment, nil when nobody records one.
func trace(ctx context.Context) *string {
	if traceparent := telemetry.Traceparent(ctx); traceparent != "" {
		return &traceparent
	}
	return nil
}

// closeUnsent ends a payment that the provider never accepted.
func (s *Service) closeUnsent(ctx context.Context, payment store.Payment, failureCode string) error {
	return s.inTx(ctx, func(tx *messaging.Tx, q *store.Queries) error {
		return s.apply(ctx, tx, q, payment, report{status: "failed", failureCode: &failureCode})
	})
}

func (s *Service) storeCharge(ctx context.Context, payment store.Payment, chargeID string) error {
	return s.inTx(ctx, func(tx *messaging.Tx, q *store.Queries) error {
		if _, err := q.LockPayment(ctx, payment.ID); err != nil {
			return err
		}
		if err := q.SetCharge(ctx, store.SetChargeParams{ID: payment.ID, ProviderRef: &chargeID}); err != nil {
			return err
		}
		// A webhook can arrive before the answer that names the charge.
		payloads, err := q.EventsOfCharge(ctx, chargeID)
		if err != nil {
			return err
		}
		for _, payload := range payloads {
			var event ProviderEvent
			if err := json.Unmarshal(payload, &event); err != nil {
				return err
			}
			if err := s.apply(ctx, tx, q, payment, event.report()); err != nil {
				return err
			}
		}
		return nil
	})
}

// ProviderEvent is what the provider tells in a webhook.
type ProviderEvent struct {
	ID          string    `json:"id"`
	Type        string    `json:"type"`
	ChargeID    string    `json:"charge_id"`
	FailureCode *string   `json:"failure_code"`
	CreatedAt   time.Time `json:"created_at"`
}

func (e ProviderEvent) report() report {
	return report{status: strings.TrimPrefix(e.Type, "charge."), failureCode: e.FailureCode}
}

// CheckSignature refuses a webhook that does not come from the provider or is too old.
func (s *Service) CheckSignature(timestamp string, seconds int64, signature string, body []byte) error {
	if !provider.ValidSignature(s.options.WebhookSecret, timestamp, seconds, signature, body, s.module.Now()) {
		return problem.New(problem.Unauthenticated)
	}
	return nil
}

// HandleEvent stores an event and does what it says. A repeated event changes nothing.
func (s *Service) HandleEvent(ctx context.Context, event ProviderEvent) error {
	payload, err := json.Marshal(event)
	if err != nil {
		return err
	}
	err = s.inTx(ctx, func(tx *messaging.Tx, q *store.Queries) error {
		added, err := q.RecordEvent(ctx, store.RecordEventParams{
			ProviderEventID: event.ID,
			Type:            event.Type,
			ChargeID:        event.ChargeID,
			Payload:         payload,
			ReceivedAt:      s.module.Now(),
		})
		if err != nil || added == 0 {
			return err
		}
		payment, err := q.PaymentOfCharge(ctx, &event.ChargeID)
		if errors.Is(err, pgx.ErrNoRows) {
			// The answer that names the charge is still on its way, see storeCharge. If both
			// commit at the same moment, neither sees the other, and the worker asks later. It also
			// finds a charge that starts after the provider has said that there is none.
			s.options.Log.WarnContext(ctx, "event for an unknown charge", "event", event.ID)
			return nil
		}
		if err != nil {
			return err
		}
		return s.apply(ctx, tx, q, payment, event.report())
	})
	if err = moved(err); errors.Is(err, public.ErrMoved) {
		// The provider sends it again, and the route leads to the other place by then.
		return &problem.Error{Code: problem.ServiceUnavailable, RetryAfter: time.Second}
	}
	return err
}

// report is what the provider says about a charge: failed, captured or refunded. Processing is
// no news.
type report struct {
	status      string
	failureCode *string
}

// apply moves a payment to what the provider reports, and tells ordering. A late report does
// nothing.
func (s *Service) apply(ctx context.Context, tx *messaging.Tx, q *store.Queries, payment store.Payment, report report) error {
	// Read it again: the caller read it without the lock.
	payment, err := q.LockPayment(ctx, payment.ID)
	if err != nil {
		return err
	}
	if payment.Traceparent != nil {
		// The report comes in a request of the provider or in a round of the worker. What follows
		// from it belongs to the purchase.
		resumed, span := telemetry.Resume(ctx, *payment.Traceparent, "payment "+report.status)
		defer span.End()
		ctx = resumed
	}
	var news messaging.Data
	switch payment.Status + " to " + report.status {
	case "processing to failed":
		news = public.PaymentFailed{PaymentID: payment.ID, OrderID: payment.OrderID, FailureCode: report.failureCode}
	case "processing to captured":
		news = public.PaymentCaptured{PaymentID: payment.ID, OrderID: payment.OrderID,
			AmountMinor: payment.AmountMinor, Currency: payment.Currency}
	case "failed to captured":
		// The money was taken for an attempt that counts as failed. It stays failed until the
		// money is back, because a later attempt may have paid the order.
		return q.RequestRefund(ctx, store.RequestRefundParams{ID: payment.ID, Now: s.module.Now()})
	case "processing to refunded", "failed to refunded", "captured to refunded":
		news = refunded(payment)
	default:
		return nil
	}
	now := s.module.Now()
	err = q.SetPaymentStatus(ctx, store.SetPaymentStatusParams{
		ID: payment.ID, Status: report.status, FailureCode: report.failureCode, Now: now, NextCheck: now.Add(s.options.CheckAfter)})
	if err != nil {
		return err
	}
	return tx.Publish(ctx, news)
}

func refunded(payment store.Payment) public.PaymentRefunded {
	return public.PaymentRefunded{PaymentID: payment.ID, OrderID: payment.OrderID,
		AmountMinor: payment.AmountMinor, Currency: payment.Currency}
}
