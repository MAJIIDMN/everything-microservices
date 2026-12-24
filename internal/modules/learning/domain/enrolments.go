package domain

import (
	"context"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/learning/public"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/learning/store"
)

type orderPaid struct {
	OrderID   uuid.UUID   `json:"order_id"`
	PaymentID uuid.UUID   `json:"payment_id"`
	UserID    uuid.UUID   `json:"user_id"`
	CourseIDs []uuid.UUID `json:"course_ids"`
}

// orderPaid gives access to all courses of an order, or to none when one of them is impossible.
func (s *Service) orderPaid(ctx context.Context, tx *messaging.Tx, e orderPaid) error {
	q := s.queries.WithTx(tx)
	if err := q.LockLearner(ctx, e.UserID); err != nil {
		return err
	}
	reason, err := s.whyNot(ctx, q, e)
	if err != nil {
		return err
	}
	if reason != "" {
		return tx.Publish(ctx, public.EnrolmentRejected{UserID: e.UserID, OrderID: e.OrderID, Reason: reason})
	}
	err = q.Enrol(ctx, store.EnrolParams{UserID: e.UserID, OrderID: e.OrderID, PaymentID: &e.PaymentID,
		CourseIds: e.CourseIDs, Now: s.module.Now()})
	if err != nil {
		return err
	}
	return tx.Publish(ctx, public.EnrolmentGranted{UserID: e.UserID, OrderID: e.OrderID, CourseIDs: e.CourseIDs})
}

// whyNot returns the reason why an order cannot be delivered, or "".
func (s *Service) whyNot(ctx context.Context, q *store.Queries, e orderPaid) (string, error) {
	courses, err := s.catalog.Courses(ctx, e.CourseIDs)
	if err != nil {
		return "", err
	}
	for _, course := range courses {
		if !course.ForSale() {
			return "course_unavailable", nil
		}
	}
	owned, err := q.OwnsAny(ctx, store.OwnsAnyParams{UserID: e.UserID, CourseIds: e.CourseIDs})
	if err != nil || !owned {
		return "", err
	}
	return "already_enrolled", nil
}

type paymentRefunded struct {
	PaymentID uuid.UUID `json:"payment_id"`
}

// paymentRefunded takes back what this payment has bought. The refund of a payment that bought
// nothing, such as an earlier attempt for the same order, changes nothing.
func (s *Service) paymentRefunded(ctx context.Context, tx *messaging.Tx, e paymentRefunded) error {
	revoked, err := s.queries.WithTx(tx).RevokeEnrolments(ctx, e.PaymentID)
	if err != nil || len(revoked) == 0 {
		return err
	}
	news := public.EnrolmentRevoked{UserID: revoked[0].UserID, OrderID: revoked[0].OrderID}
	for _, enrolment := range revoked {
		news.CourseIDs = append(news.CourseIDs, enrolment.CourseID)
	}
	return tx.Publish(ctx, news)
}
