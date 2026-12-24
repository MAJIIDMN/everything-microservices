package domain

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/ordering/public"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/ordering/store"
	payments "github.com/MAJIIDMN/everything-microservices/internal/modules/payments/public"
	"github.com/MAJIIDMN/everything-microservices/internal/problem"
)

const refundPeriod = 14 * 24 * time.Hour

// Pay starts a payment. Its result comes later, as an event.
//
// Two modules cannot share a transaction. The order is reserved for the attempt first, so that
// nobody cancels it or pays it twice in the meantime. Then payments is called.
//
// shortcut: when the process dies between the two, the order says "processing" for a payment
// that does not exist, until it expires. Ask payments about old attempts once the call leaves
// the process and can get lost.
func (s *Service) Pay(ctx context.Context, userID, orderID uuid.UUID, token string) (Order, error) {
	start, err := s.reserve(ctx, userID, orderID)
	if err != nil {
		return Order{}, err
	}
	// The attempt is stored now, so it is carried through even when the learner leaves.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()

	start.Token = token
	if err := s.payments.Start(ctx, start); err != nil {
		code, answer := "not_started", err
		switch {
		case errors.Is(err, payments.ErrUnknownToken):
			code, answer = "unknown_token", problem.Invalid(problem.Field{Field: "payment_token", Code: "unknown"})
		case errors.Is(err, payments.ErrUnavailable):
			code, answer = "provider_unavailable", &problem.Error{Code: problem.PaymentsUnavailable, RetryAfter: 30 * time.Second}
		case errors.Is(err, payments.ErrInProgress):
			answer = problem.New(problem.PaymentInProgress)
		}
		// The learner may try again at once, without waiting for the event. If the payment lives
		// after all, its capture still counts, and payments refuses a second one next to it.
		err := s.inTx(ctx, func(_ *messaging.Tx, q *store.Queries) error {
			return s.endAttempt(ctx, q, orderID, start.PaymentID, &code)
		})
		return Order{}, errors.Join(answer, err)
	}
	return s.Order(ctx, userID, orderID)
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
		return q.StartAttempt(ctx, store.StartAttemptParams{ID: order.ID, PaymentID: start.PaymentID})
	})
	return start, err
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
			if err := q.SetOrderStatus(ctx, store.SetOrderStatusParams{ID: order.ID, Status: order.Status}); err != nil {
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
	if err := q.AskRefund(ctx, store.AskRefundParams{ID: order.ID, Reason: reason}); err != nil {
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
