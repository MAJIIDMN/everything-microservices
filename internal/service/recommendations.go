package service

import (
	"context"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/store"
)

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
