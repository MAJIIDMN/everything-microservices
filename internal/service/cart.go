package service

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/MAJIIDMN/everything-microservices/internal/problem"
	"github.com/MAJIIDMN/everything-microservices/internal/store"
)

// CartItem is a course in a cart. One that was withdrawn stays visible, but does not count.
type CartItem struct {
	Course    CourseCard `json:"course"`
	Available bool       `json:"available"`
}

type Cart struct {
	Items []CartItem `json:"items"`
	Total Money      `json:"total"`
}

func (s *Service) Cart(ctx context.Context, userID uuid.UUID) (Cart, error) {
	courses, err := s.queries.CartCourses(ctx, userID)
	if err != nil {
		return Cart{}, err
	}
	cart := Cart{Items: make([]CartItem, len(courses)), Total: Money{Currency: currency}}
	for i, course := range courses {
		available := course.Status == "published"
		cart.Items[i] = CartItem{showCard(course), available}
		if available {
			cart.Total.AmountMinor += int64(course.PriceMinor)
		}
	}
	return cart, nil
}

// AddToCart changes nothing when the course is in the cart already.
func (s *Service) AddToCart(ctx context.Context, userID, courseID uuid.UUID) (Cart, error) {
	status, err := s.queries.CourseStatus(ctx, courseID)
	if errors.Is(err, pgx.ErrNoRows) || status == "draft" {
		return Cart{}, problem.New(problem.NotFound)
	}
	if err != nil {
		return Cart{}, err
	}
	if status == "withdrawn" {
		return Cart{}, problem.New(problem.CourseUnavailable)
	}
	if err := refuseOwned(ctx, s.queries, userID, []uuid.UUID{courseID}); err != nil {
		return Cart{}, err
	}
	err = s.queries.AddToCart(ctx, store.AddToCartParams{UserID: userID, CourseID: courseID, AddedAt: s.now()})
	if err != nil {
		return Cart{}, err
	}
	return s.Cart(ctx, userID)
}

func (s *Service) RemoveFromCart(ctx context.Context, userID, courseID uuid.UUID) (Cart, error) {
	err := s.queries.RemoveFromCart(ctx, store.RemoveFromCartParams{UserID: userID, CourseIds: []uuid.UUID{courseID}})
	if err != nil {
		return Cart{}, err
	}
	return s.Cart(ctx, userID)
}
