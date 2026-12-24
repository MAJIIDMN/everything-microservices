// Package domain holds the rules of catalog: who may change a course, and what the public sees.
package domain

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/catalog/public"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/catalog/store"
)

// Service is also the public.Catalog of the other modules.
type Service struct {
	module  *messaging.Module
	queries *store.Queries // outside of transactions
}

func New(module *messaging.Module) *Service {
	s := &Service{module: module, queries: store.New(module.DB)}
	messaging.Subscribe(module, "ReviewPosted", s.reviewPosted)
	messaging.Subscribe(module, "EnrolmentGranted", s.enrolmentGranted)
	messaging.Subscribe(module, "EnrolmentRevoked", s.enrolmentRevoked)
	return s
}

func (s *Service) inTx(ctx context.Context, work func(tx *messaging.Tx, q *store.Queries) error) error {
	return s.module.InTx(ctx, func(tx *messaging.Tx) error { return work(tx, s.queries.WithTx(tx)) })
}

func (s *Service) Courses(ctx context.Context, ids []uuid.UUID) ([]public.Course, error) {
	rows, err := s.queries.CoursesByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	courses := make([]public.Course, len(rows))
	for i, row := range rows {
		courses[i] = public.Course{CourseCard: showCard(row), Status: row.Status}
	}
	return courses, nil
}

func (s *Service) LessonIDs(ctx context.Context, courseIDs []uuid.UUID) (map[uuid.UUID][]uuid.UUID, error) {
	rows, err := s.queries.LessonIDs(ctx, courseIDs)
	lessons := map[uuid.UUID][]uuid.UUID{}
	for _, row := range rows {
		lessons[row.CourseID] = append(lessons[row.CourseID], row.ID)
	}
	return lessons, err
}

func (s *Service) Lessons(ctx context.Context, courseID uuid.UUID) ([]public.Lesson, error) {
	rows, err := s.queries.LessonsOfCourses(ctx, []uuid.UUID{courseID})
	lessons := make([]public.Lesson, len(rows))
	for i, row := range rows {
		lessons[i] = public.Lesson{ID: row.ID, Position: row.Position, Title: row.Title, Body: row.Body, DurationS: row.DurationS}
	}
	return lessons, err
}

type reviewPosted struct {
	CourseID    uuid.UUID `json:"course_id"`
	RatingAvg   float64   `json:"rating_avg"`
	RatingCount int32     `json:"rating_count"`
}

func (s *Service) reviewPosted(ctx context.Context, tx *messaging.Tx, e reviewPosted) error {
	q := s.queries.WithTx(tx)
	changed, err := q.SetRating(ctx, store.SetRatingParams{ID: e.CourseID, RatingAvg: e.RatingAvg, RatingCount: e.RatingCount})
	if err != nil || changed == 1 {
		return err
	}
	if exists, err := q.CourseExists(ctx, e.CourseID); err != nil || exists {
		return err // the rating is newer than this event
	}
	return errors.New("a review of an unknown course")
}

type enrolmentChanged struct {
	CourseIDs []uuid.UUID `json:"course_ids"`
}

func (s *Service) enrolmentGranted(ctx context.Context, tx *messaging.Tx, e enrolmentChanged) error {
	return s.queries.WithTx(tx).AddSales(ctx, store.AddSalesParams{CourseIds: e.CourseIDs, Change: 1})
}

func (s *Service) enrolmentRevoked(ctx context.Context, tx *messaging.Tx, e enrolmentChanged) error {
	return s.queries.WithTx(tx).AddSales(ctx, store.AddSalesParams{CourseIds: e.CourseIDs, Change: -1})
}
