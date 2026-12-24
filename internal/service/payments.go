package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/MAJIIDMN/everything-microservices/internal/logging"
	"github.com/MAJIIDMN/everything-microservices/internal/problem"
	"github.com/MAJIIDMN/everything-microservices/internal/provider"
	"github.com/MAJIIDMN/everything-microservices/internal/store"
)

// Two rules keep the money right. The provider is called outside of transactions, after the
// payment is stored. And whatever the provider reports goes through apply, which locks the order
// first and only moves a payment forward.
//
// Every transaction locks the order first and then its courses by id, so none waits for another
// in a circle.

// Pay starts a payment. Its result comes later, by a webhook or because the worker asks.
func (s *Service) Pay(ctx context.Context, userID, orderID uuid.UUID, token string) (Order, error) {
	payment, err := s.openPayment(ctx, userID, orderID)
	if err != nil {
		return Order{}, err
	}
	// The payment is stored now, so it is carried through even when the learner leaves.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()

	charge, err := s.options.Provider.CreateCharge(ctx, payment.ID.String(), payment.AmountMinor, payment.Currency, token)
	switch {
	case errors.Is(err, provider.ErrUnknownToken):
		if err := s.closeUnsent(ctx, payment, "unknown_token"); err != nil {
			return Order{}, err
		}
		return Order{}, problem.Invalid(problem.Field{Field: "payment_token", Code: "unknown"})
	case errors.Is(err, provider.ErrNotReached):
		s.options.Log.WarnContext(ctx, "payment not started", "payment", payment.ID, logging.Error(err))
		if err := s.closeUnsent(ctx, payment, "provider_unavailable"); err != nil {
			return Order{}, err
		}
		return Order{}, &problem.Error{Code: problem.PaymentsUnavailable, RetryAfter: 30 * time.Second}
	case err != nil:
		// There may be a charge. The payment stays open until the worker has asked.
		s.options.Log.WarnContext(ctx, "payment without an answer", "payment", payment.ID, logging.Error(err))
	default:
		if err := s.storeCharge(ctx, payment, charge.ID); err != nil {
			return Order{}, err
		}
	}
	return s.Order(ctx, userID, orderID)
}

func (s *Service) openPayment(ctx context.Context, userID, orderID uuid.UUID) (store.Payment, error) {
	var payment store.Payment
	err := s.inTx(ctx, func(q *store.Queries) error {
		order, err := lockOwnOrder(ctx, q, userID, orderID)
		if err != nil {
			return err
		}
		switch order.Status {
		case "pending_payment":
		case "cancelled":
			return problem.New(problem.OrderNotPayable)
		default:
			return problem.New(problem.OrderAlreadyPaid)
		}
		if open, err := q.HasOpenPayment(ctx, order.ID); err != nil {
			return err
		} else if open {
			return problem.New(problem.PaymentInProgress)
		}
		now := s.now()
		if !now.Before(order.ExpiresAt) {
			return problem.New(problem.OrderNotPayable)
		}
		courseIDs, err := coursesOfOrder(ctx, q, order.ID)
		if err != nil {
			return err
		}
		if published, err := q.CountPublished(ctx, courseIDs); err != nil {
			return err
		} else if int(published) != len(courseIDs) {
			return problem.New(problem.CourseUnavailable)
		}
		if err := refuseOwned(ctx, q, userID, courseIDs); err != nil {
			return err
		}
		payment, err = q.CreatePayment(ctx, store.CreatePaymentParams{
			ID:          newID(),
			OrderID:     order.ID,
			AmountMinor: order.TotalMinor,
			Currency:    order.Currency,
			NextCheckAt: now.Add(s.options.CheckPaymentsAfter),
			Now:         now,
		})
		return err
	})
	return payment, err
}

func lockOwnOrder(ctx context.Context, q *store.Queries, userID, orderID uuid.UUID) (store.Order, error) {
	order, err := q.LockOwnOrder(ctx, store.LockOwnOrderParams{ID: orderID, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return order, problem.New(problem.NotFound)
	}
	return order, err
}

func coursesOfOrder(ctx context.Context, q *store.Queries, orderID uuid.UUID) ([]uuid.UUID, error) {
	lines, err := q.LinesOfOrders(ctx, []uuid.UUID{orderID})
	ids := make([]uuid.UUID, len(lines))
	for i, line := range lines {
		ids[i] = line.CourseID
	}
	return ids, err
}

// closeUnsent ends a payment that the provider never accepted.
func (s *Service) closeUnsent(ctx context.Context, payment store.Payment, failureCode string) error {
	return s.inTx(ctx, func(q *store.Queries) error {
		return s.apply(ctx, q, payment, report{status: "failed", failureCode: &failureCode})
	})
}

func (s *Service) storeCharge(ctx context.Context, payment store.Payment, chargeID string) error {
	return s.inTx(ctx, func(q *store.Queries) error {
		if _, err := q.LockOrder(ctx, payment.OrderID); err != nil {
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
			if err := s.apply(ctx, q, payment, event.report()); err != nil {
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
	if !provider.ValidSignature(s.options.WebhookSecret, timestamp, seconds, signature, body, s.now()) {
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
	return s.inTx(ctx, func(q *store.Queries) error {
		added, err := q.RecordEvent(ctx, store.RecordEventParams{
			ProviderEventID: event.ID,
			Type:            event.Type,
			ChargeID:        event.ChargeID,
			Payload:         payload,
			ReceivedAt:      s.now(),
		})
		if err != nil || added == 0 {
			return err
		}
		payment, err := q.PaymentOfCharge(ctx, &event.ChargeID)
		if errors.Is(err, pgx.ErrNoRows) {
			// The answer that names the charge is still on its way, see storeCharge. If both
			// commit at the same moment, neither sees the other, and the worker asks later.
			//
			// shortcut: a charge that starts after the worker asked for it and got "none" stays
			// unknown, and its money is not paid back. Refund unknown charges once a provider
			// can deliver a request minutes late.
			s.options.Log.WarnContext(ctx, "event for an unknown charge", "event", event.ID)
			return nil
		}
		if err != nil {
			return err
		}
		return s.apply(ctx, q, payment, event.report())
	})
}

// report is what the provider says about a charge: failed, captured or refunded. Processing is
// no news.
type report struct {
	status      string
	failureCode *string
}

// apply moves a payment and its order to what the provider reports. A late report does nothing.
func (s *Service) apply(ctx context.Context, q *store.Queries, payment store.Payment, report report) error {
	order, err := q.LockOrder(ctx, payment.OrderID)
	if err != nil {
		return err
	}
	// Read it again: the caller read it without the lock.
	payment, err = q.Payment(ctx, payment.ID)
	if err != nil {
		return err
	}
	setStatus := func() error {
		return q.SetPaymentStatus(ctx, store.SetPaymentStatusParams{
			ID: payment.ID, Status: report.status, FailureCode: report.failureCode, Now: s.now()})
	}
	switch payment.Status + " to " + report.status {
	case "processing to failed", "processing to refunded", "failed to refunded":
		return setStatus()
	case "processing to captured":
		if err := setStatus(); err != nil {
			return err
		}
		return s.deliver(ctx, q, order, payment)
	case "failed to captured":
		// The money was taken for an attempt that counts as failed. It stays failed until the
		// money is back, because a later attempt may have paid the order.
		return q.RequestRefund(ctx, store.RequestRefundParams{ID: payment.ID, Now: s.now()})
	case "captured to refunded":
		if err := setStatus(); err != nil {
			return err
		}
		if order.Status != "completed" && order.Status != "refund_pending" {
			return nil // it was cancelled before the money came
		}
		if err := q.SetOrderStatus(ctx, store.SetOrderStatusParams{ID: order.ID, Status: "refunded"}); err != nil {
			return err
		}
		return revoke(ctx, q, order)
	}
	return nil
}

// deliver gives a paid order to the learner. The money goes back when that is impossible.
func (s *Service) deliver(ctx context.Context, q *store.Queries, order store.Order, payment store.Payment) error {
	if order.Status == "pending_payment" {
		granted, err := s.grant(ctx, q, order)
		if err != nil {
			return err
		}
		if granted {
			return q.CompleteOrder(ctx, store.CompleteOrderParams{ID: order.ID, Now: s.now()})
		}
		if err := q.SetOrderStatus(ctx, store.SetOrderStatusParams{ID: order.ID, Status: "refund_pending"}); err != nil {
			return err
		}
	}
	return q.RequestRefund(ctx, store.RequestRefundParams{ID: payment.ID, Now: s.now()})
}
