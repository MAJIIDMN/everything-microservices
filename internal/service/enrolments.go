package service

import (
	"context"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/problem"
	"github.com/MAJIIDMN/everything-microservices/internal/store"
)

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

// grant gives access to all courses of an order, or to none when one of them is impossible.
func (s *Service) grant(ctx context.Context, q *store.Queries, order store.Order) (bool, error) {
	// The lock makes two paid orders of one learner for the same course take turns.
	if _, err := q.LockUser(ctx, order.UserID); err != nil {
		return false, err
	}
	courseIDs, err := coursesOfOrder(ctx, q, order.ID)
	if err != nil {
		return false, err
	}
	courses, err := q.LockCourses(ctx, courseIDs)
	if err != nil {
		return false, err
	}
	for _, course := range courses {
		if course.Status != "published" {
			return false, nil
		}
	}
	owned, err := q.OwnsAny(ctx, store.OwnsAnyParams{UserID: order.UserID, CourseIds: courseIDs})
	if err != nil || owned {
		return false, err
	}
	err = q.Enrol(ctx, store.EnrolParams{UserID: order.UserID, OrderID: order.ID, CourseIds: courseIDs, Now: s.now()})
	if err != nil {
		return false, err
	}
	return true, q.AddSales(ctx, store.AddSalesParams{CourseIds: courseIDs, Change: 1})
}

// revoke takes back what an order gave. An order that gave nothing changes nothing.
func revoke(ctx context.Context, q *store.Queries, order store.Order) error {
	if _, err := q.LockUser(ctx, order.UserID); err != nil {
		return err
	}
	courseIDs, err := q.RevokeEnrolments(ctx, order.ID)
	if err != nil {
		return err
	}
	if _, err := q.LockCourses(ctx, courseIDs); err != nil {
		return err
	}
	return q.AddSales(ctx, store.AddSalesParams{CourseIds: courseIDs, Change: -1})
}
