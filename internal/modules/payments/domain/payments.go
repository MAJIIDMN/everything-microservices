// Package domain holds the rules of payments.
//
// Two rules keep the money right. The provider is called outside of transactions, after the
// payment is stored. And whatever the provider reports goes through apply, which locks the
// payment first and only moves it forward. What a payment means for its order is not decided
// here: the events tell ordering, and ordering asks for the money to go back when it must.
package domain

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	var connect *pgconn.ConnectError
	if errors.As(err, &connect) { // nothing reached the database, so nothing is stored
		return errors.Join(public.ErrUnavailable, err)
	}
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

// askSoon lets the worker ask again in a moment, and not after CheckAfter: the provider is late already.
func (s *Service) askSoon(ctx context.Context, payment store.Payment) error {
	err := s.queries.AskSoon(ctx, store.AskSoonParams{ID: payment.ID, NextCheck: s.module.Now().Add(askAgain)})
	if errors.Is(moved(err), public.ErrMoved) {
		return nil // the worker of the other place asks
	}
	return err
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
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.ConstraintName == "uq_payments_active" {
		return payment, public.ErrInProgress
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

// A payment that has ended can still change at the provider, and the reports about it can get lost.
// So the worker keeps asking: after CheckAfter, and then each time after twice as long.
const (
	askAgain   = 10 * time.Second    // after a question that got no answer
	keepAsking = 30 * 24 * time.Hour // after the end of a payment, see docs/adr/0022-rechecks.md
	rechecks   = 10                  // per round, which bounds what a long queue asks of the provider
)

// Settle sends the refunds, and asks about payments that the provider did not report. After those
// it asks about some that have ended. It takes one payment after the other and stops after a while,
// so that a stop of the process does not have to wait for a long round.
//
// shortcut: with a provider that needs seconds for an answer, one process settles only a few
// payments per round. Ask in parallel once the queue grows.
func (s *Service) Settle(ctx context.Context) error {
	if here, err := s.Here(ctx); err != nil || !here {
		return err
	}
	rechecked := 0
	for started := time.Now(); time.Since(started) < 10*time.Second; {
		now := s.module.Now()
		soonest := now.Add(s.options.CheckAfter)
		payment, err := s.queries.ClaimUnsettled(ctx, store.ClaimUnsettledParams{Now: now, NextCheck: soonest})
		isOpen := err == nil
		if errors.Is(err, pgx.ErrNoRows) && rechecked < rechecks {
			rechecked++
			payment, err = s.queries.ClaimEnded(ctx, store.ClaimEndedParams{Now: now, Soonest: soonest, LastEnd: now.Add(-keepAsking)})
		}
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(moved(err), public.ErrMoved) {
			return nil
		}
		if err != nil {
			return err
		}
		err = s.settle(ctx, payment)
		noAnswer := errors.Is(err, provider.ErrNoAnswer)
		if noAnswer {
			s.options.Log.WarnContext(ctx, "payment not settled", "payment", payment.ID, logging.Error(err))
		}
		if isOpen && (noAnswer || errors.Is(err, provider.ErrNotReached)) {
			if err := s.askSoon(ctx, payment); err != nil {
				return err
			}
		}
		switch {
		case err == nil, noAnswer && isOpen:
			// Go on with the next one.
		case noAnswer: // a recheck can wait until the provider answers again
			return nil
		case errors.Is(moved(err), public.ErrMoved): // the other place asks the provider again
			return nil
		default:
			return fmt.Errorf("payment %s: %w", payment.ID, err) // the next round goes on with the others
		}
	}
	return nil
}

func (s *Service) settle(ctx context.Context, payment store.Payment) error {
	if payment.RefundRequestedAt != nil && payment.ProviderRef != nil {
		charge, err := s.options.Provider.Refund(ctx, *payment.ProviderRef)
		if err != nil || charge.Status != "refunded" {
			return err // most refunds take a moment, their webhook comes later
		}
		return s.inTx(ctx, func(tx *messaging.Tx, q *store.Queries) error {
			return s.apply(ctx, tx, q, payment, report{status: charge.Status})
		})
	}
	charge, err := s.options.Provider.FindCharge(ctx, payment.ID.String())
	hasCharge := !errors.Is(err, provider.ErrNoCharge)
	if err != nil && hasCharge {
		return err
	}
	if !hasCharge && s.module.Now().Before(payment.CreatedAt.Add(s.options.CheckAfter)) {
		return s.askSoon(ctx, payment) // the call that starts the charge may still be on its way
	}
	return s.inTx(ctx, func(tx *messaging.Tx, q *store.Queries) error {
		if _, err := q.LockPayment(ctx, payment.ID); err != nil {
			return err
		}
		notReceived := "not_received"
		says := report{status: "failed", failureCode: &notReceived}
		if hasCharge {
			if err := q.SetCharge(ctx, store.SetChargeParams{ID: payment.ID, ProviderRef: &charge.ID}); err != nil {
				return err
			}
			says = report{status: charge.Status, failureCode: charge.FailureCode}
		}
		if err := s.apply(ctx, tx, q, payment, says); err != nil {
			return err
		}
		return q.EndChecks(ctx, store.EndChecksParams{ID: payment.ID, LastEnd: s.module.Now().Add(-keepAsking)})
	})
}
