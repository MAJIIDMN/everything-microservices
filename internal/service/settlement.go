package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/MAJIIDMN/everything-microservices/internal/logging"
	"github.com/MAJIIDMN/everything-microservices/internal/problem"
	"github.com/MAJIIDMN/everything-microservices/internal/provider"
	"github.com/MAJIIDMN/everything-microservices/internal/store"
)

// CancelOrder gives up an order that nobody paid. Repeating it changes nothing.
func (s *Service) CancelOrder(ctx context.Context, userID, orderID uuid.UUID) (Order, error) {
	var cancelled Order
	err := s.inTx(ctx, func(q *store.Queries) error {
		order, err := lockOwnOrder(ctx, q, userID, orderID)
		if err != nil {
			return err
		}
		switch order.Status {
		case "cancelled":
		case "pending_payment":
			if open, err := q.HasOpenPayment(ctx, order.ID); err != nil {
				return err
			} else if open {
				return problem.New(problem.PaymentInProgress)
			}
			order.Status = "cancelled"
			if err := q.SetOrderStatus(ctx, store.SetOrderStatusParams{ID: order.ID, Status: order.Status}); err != nil {
				return err
			}
		default:
			return problem.New(problem.OrderAlreadyPaid)
		}
		cancelled, err = showOrder(ctx, q, order)
		return err
	})
	return cancelled, err
}

// RefundOrder asks for the money back. The worker sends the refund to the provider, and the
// learner keeps the access until the provider has paid.
func (s *Service) RefundOrder(ctx context.Context, userID, orderID uuid.UUID, reason string) (Order, error) {
	var refunded Order
	err := s.inTx(ctx, func(q *store.Queries) error {
		order, err := lockOwnOrder(ctx, q, userID, orderID)
		if err != nil {
			return err
		}
		if order.Status != "refund_pending" {
			if err := s.askRefund(ctx, q, order, reason); err != nil {
				return err
			}
			order.Status = "refund_pending"
		}
		refunded, err = showOrder(ctx, q, order)
		return err
	})
	return refunded, err
}

func (s *Service) askRefund(ctx context.Context, q *store.Queries, order store.Order, reason string) error {
	if order.Status != "completed" || order.CompletedAt == nil {
		return &problem.Error{Code: problem.RefundNotAllowed, Detail: fmt.Sprintf("The order is %s.", order.Status)}
	}
	now := s.now()
	if now.After(order.CompletedAt.Add(refundPeriod)) {
		return &problem.Error{Code: problem.RefundNotAllowed, Detail: "The 14 days are over."}
	}
	if err := q.AskRefund(ctx, store.AskRefundParams{ID: order.ID, Reason: reason}); err != nil {
		return err
	}
	payment, err := q.CapturedPayment(ctx, order.ID)
	if err != nil {
		return err
	}
	return q.RequestRefund(ctx, store.RequestRefundParams{ID: payment.ID, Now: now})
}

// ExpireOrders cancels what was not paid in time, also while a payment is processing. A capture
// that comes later is refunded.
func (s *Service) ExpireOrders(ctx context.Context) error {
	return s.queries.ExpireOrders(ctx, s.now())
}

// SettlePayments sends the refunds, and asks about payments that the provider did not report. It
// takes one payment after the other and stops after a while, so that a stop of the process does
// not have to wait for a long round.
//
// shortcut: with a provider that needs seconds for an answer, one process settles only a few
// payments per round. Ask in parallel once the queue grows.
func (s *Service) SettlePayments(ctx context.Context) error {
	for started := time.Now(); time.Since(started) < 10*time.Second; {
		now := s.now()
		payment, err := s.queries.ClaimUnsettled(ctx, store.ClaimUnsettledParams{
			Now: now, NextCheck: now.Add(s.options.CheckPaymentsAfter)})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		err = s.settle(ctx, payment)
		if errors.Is(err, provider.ErrNoAnswer) {
			s.options.Log.WarnContext(ctx, "payment not settled", "payment", payment.ID, logging.Error(err))
			continue
		}
		if err != nil {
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
		return s.inTx(ctx, func(q *store.Queries) error {
			return s.apply(ctx, q, payment, report{status: charge.Status})
		})
	}
	charge, err := s.options.Provider.FindCharge(ctx, payment.ID.String())
	if errors.Is(err, provider.ErrNoCharge) {
		return s.closeUnsent(ctx, payment, "not_received")
	}
	if err != nil {
		return err
	}
	return s.inTx(ctx, func(q *store.Queries) error {
		if _, err := q.LockOrder(ctx, payment.OrderID); err != nil {
			return err
		}
		if err := q.SetCharge(ctx, store.SetChargeParams{ID: payment.ID, ProviderRef: &charge.ID}); err != nil {
			return err
		}
		return s.apply(ctx, q, payment, report{status: charge.Status, failureCode: charge.FailureCode})
	})
}
