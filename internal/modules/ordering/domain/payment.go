package domain

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/MAJIIDMN/everything-microservices/internal/logging"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/ordering/public"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/ordering/store"
	payments "github.com/MAJIIDMN/everything-microservices/internal/modules/payments/public"
	"github.com/MAJIIDMN/everything-microservices/internal/problem"
)

const (
	refundPeriod = 14 * 24 * time.Hour
	startTimeout = 10 * time.Second // of the call to payments
	lostAfter    = time.Minute      // much longer than that call can take
)

// Pay starts a payment. Its result comes later, as an event.
//
// Two modules cannot share a transaction. The order is reserved for the attempt first, so that
// nobody cancels it or pays it twice in the meantime. Then payments is called.
//
// Payments may be another process, so the call has three results. It started, it did not, or
// nobody knows, because the answer got lost. In the third case there may be a charge, so the
// attempt must not count as failed. It stays open until an event or EndLostAttempts tells more.
func (s *Service) Pay(ctx context.Context, userID, orderID uuid.UUID, token string) (Order, error) {
	start, err := s.reserve(ctx, userID, orderID)
	if err != nil {
		return Order{}, err
	}
	// The attempt is stored now, so it is carried through even when the learner leaves.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), startTimeout)
	defer cancel()

	start.Token = token
	err = s.payments.Start(ctx, start)
	var code string
	var answer error
	switch {
	case errors.Is(err, payments.ErrUnknownToken):
		code, answer = "unknown_token", problem.Invalid(problem.Field{Field: "payment_token", Code: "unknown"})
	case errors.Is(err, payments.ErrUnavailable):
		code, answer = "provider_unavailable", &problem.Error{Code: problem.PaymentsUnavailable, RetryAfter: 30 * time.Second}
	case errors.Is(err, payments.ErrInProgress):
		code, answer = "not_started", problem.New(problem.PaymentInProgress)
	default:
		if err != nil {
			s.options.Log.WarnContext(ctx, "nobody knows whether the payment started", "order", orderID, "payment", start.PaymentID, logging.Error(err))
		}
		// The time for the call may be over. Reading the order has nothing to do with it.
		return s.Order(context.WithoutCancel(ctx), userID, orderID)
	}
	s.options.Log.WarnContext(ctx, "payment not started", "order", orderID, "payment", start.PaymentID, logging.Error(err))
	// It did not start for certain, so the learner may try again at once.
	err = s.inTx(ctx, func(_ *messaging.Tx, q *store.Queries) error {
		return s.endAttempt(ctx, q, orderID, start.PaymentID, &code)
	})
	return Order{}, errors.Join(answer, err)
}

// reserve checks that the order can be paid and delivered, and notes the attempt.
func (s *Service) reserve(ctx context.Context, userID, orderID uuid.UUID) (payments.Start, error) {
	start := payments.Start{PaymentID: messaging.NewID(), OrderID: orderID}
	err := s.inTx(ctx, func(_ *messaging.Tx, q *store.Queries) error {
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
		if isProcessing(order) {
			return problem.New(problem.PaymentInProgress)
		}
		if !s.module.Now().Before(order.ExpiresAt) {
			return problem.New(problem.OrderNotPayable)
		}
		courseIDs, err := coursesOfOrder(ctx, q, order.ID)
		if err != nil {
			return err
		}
		courses, err := s.courses(ctx, courseIDs)
		if err != nil {
			return err
		}
		for _, id := range courseIDs {
			if !courses[id].ForSale() {
				return problem.New(problem.CourseUnavailable)
			}
		}
		if err := refuseOwned(ctx, q, userID, courseIDs); err != nil {
			return err
		}
		start.AmountMinor, start.Currency = order.TotalMinor, order.Currency
		return q.StartAttempt(ctx, store.StartAttemptParams{ID: order.ID, PaymentID: start.PaymentID, Now: s.module.Now()})
	})
	return start, err
}

// EndLostAttempts looks for attempts that payments has never heard of, so that the learner can
// try again. While payments cannot answer, all attempts stay as they are.
//
// It waits for lostAfter first, because a call may still be on its way. A call that arrives even
// later finds a service token that is too old, so it cannot start what is given up here.
func (s *Service) EndLostAttempts(ctx context.Context) error {
	page := store.OldAttemptsParams{Before: s.module.Now().Add(-lostAfter)}
	for {
		attempts, err := s.queries.OldAttempts(ctx, page)
		if err != nil || len(attempts) == 0 {
			return err
		}
		if err := s.endUnknown(ctx, attempts); err != nil {
			return err
		}
		last := attempts[len(attempts)-1]
		page.AfterStartedAt, page.AfterID = last.StartedAt, last.ID
	}
}

// endUnknown ends those of the attempts that payments does not know.
func (s *Service) endUnknown(ctx context.Context, attempts []store.OldAttemptsRow) error {
	ids := make([]uuid.UUID, len(attempts))
	for i, attempt := range attempts {
		ids[i] = attempt.PaymentID
	}
	known, err := s.payments.Known(ctx, ids)
	if err != nil {
		return err
	}
	code := "not_started"
	for _, attempt := range attempts {
		if slices.Contains(known, attempt.PaymentID) {
			continue
		}
		err := s.inTx(ctx, func(_ *messaging.Tx, q *store.Queries) error {
			return s.endAttempt(ctx, q, attempt.ID, attempt.PaymentID, &code)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func isProcessing(order store.Order) bool {
	return order.PaymentStatus != nil && *order.PaymentStatus == "processing"
}

func lockOwnOrder(ctx context.Context, q *store.Queries, userID, orderID uuid.UUID) (store.Order, error) {
	order, err := q.LockOwnOrder(ctx, store.LockOwnOrderParams{ID: orderID, UserID: userID})
	if errors.Is(err, pgx.ErrNoRows) {
		return order, problem.New(problem.NotFound)
	}
	return order, err
}

// CancelOrder gives up an order that nobody paid. Repeating it changes nothing.
func (s *Service) CancelOrder(ctx context.Context, userID, orderID uuid.UUID) (Order, error) {
	var cancelled Order
	err := s.inTx(ctx, func(tx *messaging.Tx, q *store.Queries) error {
		order, err := lockOwnOrder(ctx, q, userID, orderID)
		if err != nil {
			return err
		}
		switch {
		case order.Status == "cancelled":
		case order.Status != "pending_payment":
			return problem.New(problem.OrderAlreadyPaid)
		case isProcessing(order):
			return problem.New(problem.PaymentInProgress)
		default:
			order.Status = "cancelled"
			if err := q.SetOrderStatus(ctx, store.SetOrderStatusParams{ID: order.ID, Status: order.Status, Now: s.module.Now()}); err != nil {
				return err
			}
			if err := tx.Publish(ctx, public.OrderCancelled{OrderID: order.ID, Reason: "learner"}); err != nil {
				return err
			}
		}
		cancelled, err = showOrder(ctx, q, order)
		return err
	})
	return cancelled, err
}

// RefundOrder asks for the money back. The learner keeps the access until the provider has paid.
func (s *Service) RefundOrder(ctx context.Context, userID, orderID uuid.UUID, reason string) (Order, error) {
	var refunded Order
	err := s.inTx(ctx, func(tx *messaging.Tx, q *store.Queries) error {
		order, err := lockOwnOrder(ctx, q, userID, orderID)
		if err != nil {
			return err
		}
		if order.Status != "refund_pending" {
			if err := s.askRefund(ctx, tx, q, order, reason); err != nil {
				return err
			}
			order.Status = "refund_pending"
		}
		refunded, err = showOrder(ctx, q, order)
		return err
	})
	return refunded, err
}

func (s *Service) askRefund(ctx context.Context, tx *messaging.Tx, q *store.Queries, order store.Order, reason string) error {
	if order.Status != "completed" || order.CompletedAt == nil {
		return &problem.Error{Code: problem.RefundNotAllowed, Detail: fmt.Sprintf("The order is %s.", order.Status)}
	}
	if s.module.Now().After(order.CompletedAt.Add(refundPeriod)) {
		return &problem.Error{Code: problem.RefundNotAllowed, Detail: "The 14 days are over."}
	}
	if err := q.AskRefund(ctx, store.AskRefundParams{ID: order.ID, Reason: reason, Now: s.module.Now()}); err != nil {
		return err
	}
	return tx.Publish(ctx, public.RefundRequested{OrderID: order.ID, PaymentID: *order.PaymentID, Reason: "learner"})
}

// ExpireOrders cancels what was not paid in time, also while a payment is processing. A capture
// that comes later is refunded.
func (s *Service) ExpireOrders(ctx context.Context) error {
	return s.inTx(ctx, func(tx *messaging.Tx, q *store.Queries) error {
		expired, err := q.ExpireOrders(ctx, s.module.Now())
		if err != nil {
			return err
		}
		for _, id := range expired {
			if err := tx.Publish(ctx, public.OrderCancelled{OrderID: id, Reason: "expired"}); err != nil {
				return err
			}
		}
		return nil
	})
}
