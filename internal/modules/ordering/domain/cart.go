package domain

import (
	"context"
	"slices"

	"github.com/google/uuid"

	catalog "github.com/MAJIIDMN/everything-microservices/internal/modules/catalog/public"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/ordering/store"
	"github.com/MAJIIDMN/everything-microservices/internal/money"
	"github.com/MAJIIDMN/everything-microservices/internal/problem"
)

// cartSize is how many courses a cart holds. The events of an order list all of them, and the broker
// takes no event over 1 MB.
const cartSize = 100

// CartItem is a course in a cart. One that was withdrawn stays visible, but does not count.
type CartItem struct {
	Course    catalog.CourseCard `json:"course"`
	Available bool               `json:"available"`
}

type Cart struct {
	Items []CartItem  `json:"items"`
	Total money.Money `json:"total"`
}

func (s *Service) Cart(ctx context.Context, userID uuid.UUID) (Cart, error) {
	courses, err := s.cartCourses(ctx, s.queries, userID)
	if err != nil {
		return Cart{}, err
	}
	cart := Cart{Items: make([]CartItem, len(courses)), Total: money.Money{Currency: money.Currency}}
	for i, course := range courses {
		cart.Items[i] = CartItem{course.CourseCard, course.ForSale()}
		if course.ForSale() {
			cart.Total.AmountMinor += course.Price.AmountMinor
		}
	}
	return cart, nil
}

// cartCourses returns the courses in a cart with their current prices, the oldest item first.
func (s *Service) cartCourses(ctx context.Context, q *store.Queries, userID uuid.UUID) ([]catalog.Course, error) {
	ids, err := q.CartItems(ctx, userID)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	found, err := s.courses(ctx, ids)
	courses := make([]catalog.Course, 0, len(ids))
	for _, id := range ids {
		if course, ok := found[id]; ok {
			courses = append(courses, course)
		}
	}
	return courses, err
}

// AddToCart changes nothing when the course is in the cart already.
func (s *Service) AddToCart(ctx context.Context, userID, courseID uuid.UUID) (Cart, error) {
	courses, err := s.courses(ctx, []uuid.UUID{courseID})
	if err != nil {
		return Cart{}, err
	}
	// Without the course, the status is "".
	switch courses[courseID].Status {
	case "", "draft":
		return Cart{}, problem.New(problem.NotFound)
	case "withdrawn":
		return Cart{}, problem.New(problem.CourseUnavailable)
	}
	if err := refuseOwned(ctx, s.queries, userID, []uuid.UUID{courseID}); err != nil {
		return Cart{}, err
	}
	err = s.queries.AddToCart(ctx, store.AddToCartParams{UserID: userID, CourseID: courseID, AddedAt: s.module.Now(), Most: cartSize})
	if err != nil {
		return Cart{}, err
	}
	cart, err := s.Cart(ctx, userID)
	if err != nil {
		return Cart{}, err
	}
	if !slices.ContainsFunc(cart.Items, func(item CartItem) bool { return item.Course.ID == courseID }) {
		return Cart{}, problem.New(problem.CartFull)
	}
	return cart, nil
}

func (s *Service) RemoveFromCart(ctx context.Context, userID, courseID uuid.UUID) (Cart, error) {
	err := s.queries.RemoveFromCart(ctx, store.RemoveFromCartParams{UserID: userID, CourseIds: []uuid.UUID{courseID}})
	if err != nil {
		return Cart{}, err
	}
	return s.Cart(ctx, userID)
}
