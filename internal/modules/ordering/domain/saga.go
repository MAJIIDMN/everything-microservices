package domain

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/ordering/public"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/ordering/store"
)

// A paid order needs three modules, and there is no transaction around them. Each step commits
// alone and tells the next module with an event:
//
//	payments: PaymentCaptured -> ordering: paid, OrderPaid -> learning: EnrolmentGranted -> ordering: completed
//
// When a step is impossible, the steps before it are undone by new ones:
//
//	learning: EnrolmentRejected -> ordering: refund_pending, RefundRequested -> payments: PaymentRefunded -> ordering: refunded
//
// Every step locks the order first and looks at its status, because events can be late.

func (s *Service) listen() {
	messaging.Subscribe(s.module, "PaymentCaptured", s.paymentCaptured)
	messaging.Subscribe(s.module, "PaymentFailed", s.paymentFailed)
	messaging.Subscribe(s.module, "PaymentRefunded", s.paymentRefunded)
	messaging.Subscribe(s.module, "EnrolmentGranted", s.enrolmentGranted)
	messaging.Subscribe(s.module, "EnrolmentRejected", s.enrolmentRejected)
	messaging.Subscribe(s.module, "EnrolmentRevoked", s.enrolmentRevoked)
}

// These hold the fields that ordering reads.

type paymentEvent struct {
	OrderID   uuid.UUID `json:"order_id"`
	PaymentID uuid.UUID `json:"payment_id"`
}

type paymentFailed struct {
	OrderID     uuid.UUID `json:"order_id"`
	PaymentID   uuid.UUID `json:"payment_id"`
	FailureCode *string   `json:"failure_code"`
}

type enrolmentEvent struct {
	OrderID uuid.UUID `json:"order_id"`
}

func (s *Service) paymentCaptured(ctx context.Context, tx *messaging.Tx, e paymentEvent) error {
	q := s.queries.WithTx(tx)
	order, err := q.LockOrder(ctx, e.OrderID)
	if err != nil {
		return err
	}
	isLatest := order.PaymentID != nil && *order.PaymentID == e.PaymentID
	if isLatest && order.PaymentStatus != nil && (*order.PaymentStatus == "refunded" || *order.PaymentStatus == "captured") {
		// The refund was faster than this event, so nothing is paid. Or the news is old: payments
		// tells it again after a backup of its database was restored.
		return nil
	}
	if order.Status != "pending_payment" {
		// It expired while the payment was running. Nobody waits for the courses any more.
		err := q.SetAttempt(ctx, store.SetAttemptParams{ID: order.ID, PaymentID: e.PaymentID, Status: "captured"})
		if err != nil {
			return err
		}
		return tx.Publish(ctx, public.RefundRequested{OrderID: order.ID, PaymentID: e.PaymentID, Reason: "order_cancelled"})
	}
	if err := q.MarkPaid(ctx, store.MarkPaidParams{ID: order.ID, PaymentID: e.PaymentID, Now: s.module.Now()}); err != nil {
		return err
	}
	courseIDs, err := coursesOfOrder(ctx, q, order.ID)
	if err != nil {
		return err
	}
	return tx.Publish(ctx, public.OrderPaid{OrderID: order.ID, PaymentID: e.PaymentID, UserID: order.UserID, CourseIDs: courseIDs})
}

func (s *Service) paymentFailed(ctx context.Context, tx *messaging.Tx, e paymentFailed) error {
	return s.endAttempt(ctx, s.queries.WithTx(tx), e.OrderID, e.PaymentID, e.FailureCode)
}

// endAttempt notes that a payment failed, so that the learner may try again.
func (s *Service) endAttempt(ctx context.Context, q *store.Queries, orderID, paymentID uuid.UUID, failureCode *string) error {
	order, err := q.LockOrder(ctx, orderID)
	if err != nil || order.PaymentStatus == nil || *order.PaymentStatus != "processing" {
		return err
	}
	return q.SetAttempt(ctx, store.SetAttemptParams{ID: orderID, PaymentID: paymentID, Status: "failed", FailureCode: failureCode})
}

// paymentRefunded ends an order that was never delivered. A delivered one ends when learning has
// taken the courses back, because a learner keeps them until the order is refunded. The refund
// of an earlier attempt changes nothing.
func (s *Service) paymentRefunded(ctx context.Context, tx *messaging.Tx, e paymentEvent) error {
	q := s.queries.WithTx(tx)
	order, err := q.LockOrder(ctx, e.OrderID)
	if err != nil || order.PaymentID == nil || *order.PaymentID != e.PaymentID {
		return err
	}
	if err := q.SetAttempt(ctx, store.SetAttemptParams{ID: order.ID, PaymentID: e.PaymentID, Status: "refunded"}); err != nil {
		return err
	}
	if order.Status == "refund_pending" && order.CompletedAt == nil {
		return q.SetOrderStatus(ctx, store.SetOrderStatusParams{ID: order.ID, Status: "refunded", Now: s.module.Now()})
	}
	return nil
}

func (s *Service) enrolmentGranted(ctx context.Context, tx *messaging.Tx, e enrolmentEvent) error {
	q := s.queries.WithTx(tx)
	order, err := q.LockOrder(ctx, e.OrderID)
	if err != nil || order.Status != "paid" {
		return err
	}
	return q.CompleteOrder(ctx, store.CompleteOrderParams{ID: order.ID, Now: s.module.Now()})
}

func (s *Service) enrolmentRejected(ctx context.Context, tx *messaging.Tx, e enrolmentEvent) error {
	q := s.queries.WithTx(tx)
	order, err := q.LockOrder(ctx, e.OrderID)
	if err != nil || order.Status != "paid" {
		return err
	}
	if *order.PaymentStatus == "refunded" { // the provider was faster
		return q.SetOrderStatus(ctx, store.SetOrderStatusParams{ID: order.ID, Status: "refunded", Now: s.module.Now()})
	}
	if err := q.SetOrderStatus(ctx, store.SetOrderStatusParams{ID: order.ID, Status: "refund_pending", Now: s.module.Now()}); err != nil {
		return err
	}
	return tx.Publish(ctx, public.RefundRequested{OrderID: order.ID, PaymentID: *order.PaymentID, Reason: "enrolment_rejected"})
}

// enrolmentRevoked is the last step of a refund. Learning only revokes what was paid back.
func (s *Service) enrolmentRevoked(ctx context.Context, tx *messaging.Tx, e enrolmentEvent) error {
	q := s.queries.WithTx(tx)
	order, err := q.LockOrder(ctx, e.OrderID)
	if err != nil || !slices.Contains([]string{"paid", "completed", "refund_pending"}, order.Status) {
		return err
	}
	if err := q.SetAttempt(ctx, store.SetAttemptParams{ID: order.ID, PaymentID: *order.PaymentID, Status: "refunded"}); err != nil {
		return err
	}
	return q.SetOrderStatus(ctx, store.SetOrderStatusParams{ID: order.ID, Status: "refunded", Now: s.module.Now()})
}

func coursesOfOrder(ctx context.Context, q *store.Queries, orderID uuid.UUID) ([]uuid.UUID, error) {
	lines, err := q.LinesOfOrders(ctx, []uuid.UUID{orderID})
	ids := make([]uuid.UUID, len(lines))
	for i, line := range lines {
		ids[i] = line.CourseID
	}
	return ids, err
}
