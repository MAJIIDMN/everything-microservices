package domain

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/recommendations/store"
)

// This module asks nobody. It keeps its own copy of the public courses and of who bought what,
// and events keep the copy up to date. They may arrive late or in another order.

func (s *Service) listen(module *messaging.Module) {
	messaging.Subscribe(module, "CoursePublished", s.courseChanged)
	messaging.Subscribe(module, "CourseUpdated", s.courseChanged)
	messaging.Subscribe(module, "ReviewPosted", s.reviewPosted)
	messaging.Subscribe(module, "EnrolmentGranted", s.enrolmentGranted)
	messaging.Subscribe(module, "EnrolmentRevoked", s.enrolmentRevoked)
}

type courseChanged struct {
	CourseID       uuid.UUID `json:"course_id"`
	Slug           string    `json:"slug"`
	Title          string    `json:"title"`
	Summary        string    `json:"summary"`
	Category       string    `json:"category"`
	Level          string    `json:"level"`
	PriceMinor     int32     `json:"price_minor"`
	Currency       string    `json:"currency"`
	Status         string    `json:"status"`
	InstructorName string    `json:"instructor_name"`
	PublishedAt    time.Time `json:"published_at"`
	CourseVersion  int32     `json:"course_version"`
}

func (s *Service) courseChanged(ctx context.Context, tx *messaging.Tx, e courseChanged) error {
	return s.queries.WithTx(tx).SaveCourse(ctx, store.SaveCourseParams{
		ID:             e.CourseID,
		Slug:           e.Slug,
		Title:          e.Title,
		Summary:        e.Summary,
		Category:       e.Category,
		Level:          e.Level,
		PriceMinor:     e.PriceMinor,
		Currency:       e.Currency,
		Status:         e.Status,
		InstructorName: e.InstructorName,
		PublishedAt:    e.PublishedAt,
		Version:        e.CourseVersion,
	})
}

type reviewPosted struct {
	CourseID    uuid.UUID `json:"course_id"`
	RatingAvg   float64   `json:"rating_avg"`
	RatingCount int32     `json:"rating_count"`
}

func (s *Service) reviewPosted(ctx context.Context, tx *messaging.Tx, e reviewPosted) error {
	q := s.queries.WithTx(tx)
	if err := lockCourses(ctx, q, []uuid.UUID{e.CourseID}); err != nil {
		return err
	}
	return q.SetRating(ctx, store.SetRatingParams{ID: e.CourseID, RatingAvg: e.RatingAvg, RatingCount: e.RatingCount})
}

type enrolmentChanged struct {
	OrderID   uuid.UUID   `json:"order_id"`
	UserID    uuid.UUID   `json:"user_id"`
	CourseIDs []uuid.UUID `json:"course_ids"`
}

func (s *Service) enrolmentGranted(ctx context.Context, tx *messaging.Tx, e enrolmentChanged) error {
	q := s.queries.WithTx(tx)
	if err := lockCourses(ctx, q, e.CourseIDs); err != nil {
		return err
	}
	added, err := q.AddPurchases(ctx, store.AddPurchasesParams{OrderID: e.OrderID, UserID: e.UserID, CourseIds: e.CourseIDs})
	if err != nil {
		return err
	}
	return q.AddSales(ctx, store.AddSalesParams{CourseIds: added, Change: 1})
}

func (s *Service) enrolmentRevoked(ctx context.Context, tx *messaging.Tx, e enrolmentChanged) error {
	q := s.queries.WithTx(tx)
	if err := lockCourses(ctx, q, e.CourseIDs); err != nil {
		return err
	}
	revoked, err := q.RevokePurchases(ctx, e.OrderID)
	if err != nil {
		return err
	}
	if err := q.AddSales(ctx, store.AddSalesParams{CourseIds: revoked, Change: -1}); err != nil {
		return err
	}
	return q.NoteRevoked(ctx, store.NoteRevokedParams{OrderID: e.OrderID, UserID: e.UserID, CourseIds: e.CourseIDs})
}

// lockCourses fails when the news about a course came before the course itself. The event is
// delivered again later, and by then the course is here.
func lockCourses(ctx context.Context, q *store.Queries, ids []uuid.UUID) error {
	known, err := q.LockCourses(ctx, ids)
	if err != nil {
		return err
	}
	if len(known) != len(ids) {
		return fmt.Errorf("unknown course in %v", ids)
	}
	return nil
}
