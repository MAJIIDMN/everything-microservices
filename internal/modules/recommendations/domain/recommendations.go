// Package domain finds courses that a learner may like.
package domain

import (
	"context"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/recommendations/store"
	"github.com/MAJIIDMN/everything-microservices/internal/money"
)

type Service struct {
	queries *store.Queries
}

func New(module *messaging.Module) *Service {
	s := &Service{queries: store.New(module.DB)}
	s.listen(module)
	return s
}

// Here tells whether this database still has the tables of recommendations. `market retire` puts views
// in their place, which nobody can write.
func (s *Service) Here(ctx context.Context) (bool, error) { return s.queries.HasTables(ctx) }

// CourseCard is a course in a list, as the contract shows it.
type CourseCard struct {
	ID             uuid.UUID   `json:"id"`
	Slug           string      `json:"slug"`
	Title          string      `json:"title"`
	Summary        string      `json:"summary"`
	Category       string      `json:"category"`
	Level          string      `json:"level"`
	Price          money.Money `json:"price"`
	Rating         Rating      `json:"rating"`
	InstructorName string      `json:"instructor_name"`
}

type Rating struct {
	Average *float64 `json:"average"`
	Count   int32    `json:"count"`
}

func showCard(card store.CourseCopy) CourseCard {
	return CourseCard{
		ID:             card.ID,
		Slug:           card.Slug,
		Title:          card.Title,
		Summary:        card.Summary,
		Category:       card.Category,
		Level:          card.Level,
		Price:          money.Money{AmountMinor: int64(card.PriceMinor), Currency: card.Currency},
		Rating:         Rating{Average: card.RatingAvg, Count: card.RatingCount},
		InstructorName: card.InstructorName,
	}
}

type Recommendations struct {
	Strategy string       `json:"strategy"`
	Items    []CourseCard `json:"items"`
}

// Recommend returns courses that were bought together with this course, or without a course
// together with those the user owns. When there are none, it returns the best sellers. Both ids
// may be nil.
func (s *Service) Recommend(ctx context.Context, userID, courseID *uuid.UUID, limit int) (Recommendations, error) {
	var owned []uuid.UUID
	var err error
	if userID != nil {
		if owned, err = s.queries.OwnedCourses(ctx, *userID); err != nil {
			return Recommendations{}, err
		}
	}
	start, hidden := owned, owned
	if courseID != nil {
		start = []uuid.UUID{*courseID}
		hidden = append(hidden, *courseID)
	}
	if hidden == nil {
		hidden = []uuid.UUID{} // nil would be NULL, and nothing is different from NULL
	}
	strategy := "bought_together"
	courses, err := s.queries.BoughtTogether(ctx, store.BoughtTogetherParams{CourseIds: start, Hidden: hidden, RowLimit: int32(limit)})
	if err == nil && len(courses) == 0 {
		strategy = "popular"
		courses, err = s.queries.PopularCourses(ctx, store.PopularCoursesParams{Hidden: hidden, RowLimit: int32(limit)})
	}
	if err != nil {
		return Recommendations{}, err
	}
	recommended := Recommendations{Strategy: strategy, Items: []CourseCard{}}
	for _, course := range courses {
		recommended.Items = append(recommended.Items, showCard(course))
	}
	return recommended, nil
}
