package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/MAJIIDMN/everything-microservices/internal/problem"
	"github.com/MAJIIDMN/everything-microservices/internal/store"
)

const refundPeriod = 14 * 24 * time.Hour

type OrderLine struct {
	CourseID uuid.UUID `json:"course_id"`
	Title    string    `json:"title"`
	Price    Money     `json:"price"`
}

type Payment struct {
	ID          uuid.UUID `json:"id"`
	Status      string    `json:"status"`
	FailureCode *string   `json:"failure_code"`
}

type Order struct {
	ID              uuid.UUID   `json:"id"`
	Status          string      `json:"status"`
	Lines           []OrderLine `json:"lines"`
	Total           Money       `json:"total"`
	Payment         *Payment    `json:"payment"` // the latest attempt
	CreatedAt       time.Time   `json:"created_at"`
	ExpiresAt       *time.Time  `json:"expires_at"`       // only while it waits for a payment
	RefundableUntil *time.Time  `json:"refundable_until"` // only while it is completed
}

// showOrders loads what belongs to the orders and makes their views.
func showOrders(ctx context.Context, q *store.Queries, orders ...store.Order) ([]Order, error) {
	ids := make([]uuid.UUID, len(orders))
	for i, order := range orders {
		ids[i] = order.ID
	}
	lines, err := q.LinesOfOrders(ctx, ids)
	if err != nil {
		return nil, err
	}
	payments, err := q.LatestPayments(ctx, ids)
	if err != nil {
		return nil, err
	}
	views := make([]Order, len(orders))
	for i, order := range orders {
		views[i] = Order{
			ID:        order.ID,
			Status:    order.Status,
			Lines:     []OrderLine{},
			Total:     Money{order.TotalMinor, order.Currency},
			CreatedAt: order.CreatedAt,
		}
		if order.Status == "pending_payment" {
			views[i].ExpiresAt = &order.ExpiresAt
		}
		if order.Status == "completed" && order.CompletedAt != nil {
			until := order.CompletedAt.Add(refundPeriod)
			views[i].RefundableUntil = &until
		}
		for _, payment := range payments {
			if payment.OrderID == order.ID {
				views[i].Payment = &Payment{payment.ID, payment.Status, payment.FailureCode}
			}
		}
		for _, line := range lines {
			if line.OrderID == order.ID {
				price := Money{int64(line.PriceMinor), order.Currency}
				views[i].Lines = append(views[i].Lines, OrderLine{line.CourseID, line.Title, price})
			}
		}
	}
	return views, nil
}

func showOrder(ctx context.Context, q *store.Queries, order store.Order) (Order, error) {
	views, err := showOrders(ctx, q, order)
	if err != nil {
		return Order{}, err
	}
	return views[0], nil
}

// CreateOrder turns the cart into an order. Repeating a call with the same key returns the first
// order, so a client can retry when an answer gets lost.
func (s *Service) CreateOrder(ctx context.Context, userID, key uuid.UUID, expected Money) (Order, error) {
	hash := sha256.Sum256(fmt.Appendf(nil, "%d %s", expected.AmountMinor, expected.Currency))
	var created Order
	err := s.inTx(ctx, func(q *store.Queries) error {
		// One checkout at a time per learner. A repeated call waits here, then finds the order.
		if _, err := q.LockUser(ctx, userID); err != nil {
			return err
		}
		first, err := q.OrderByKey(ctx, store.OrderByKeyParams{UserID: userID, IdempotencyKey: key})
		if err == nil {
			if !bytes.Equal(first.RequestHash, hash[:]) {
				return problem.New(problem.IdempotencyKeyReused)
			}
			created, err = showOrder(ctx, q, first)
			return err
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err := s.orderCart(ctx, q, userID, key, hash[:], expected); err != nil {
			return err
		}
		order, err := q.OrderByKey(ctx, store.OrderByKeyParams{UserID: userID, IdempotencyKey: key})
		if err != nil {
			return err
		}
		created, err = showOrder(ctx, q, order)
		return err
	})
	return created, err
}

// orderCart stores the cart as an order and empties it.
func (s *Service) orderCart(ctx context.Context, q *store.Queries, userID, key uuid.UUID, hash []byte, expected Money) error {
	courses, err := q.CartCourses(ctx, userID)
	if err != nil {
		return err
	}
	if len(courses) == 0 {
		return problem.New(problem.CartEmpty)
	}
	lines := store.CreateOrderLinesParams{OrderID: newID()}
	total := Money{Currency: currency}
	for _, course := range courses {
		if course.Status != "published" {
			return problem.New(problem.CourseUnavailable)
		}
		lines.CourseIds = append(lines.CourseIds, course.ID)
		lines.Titles = append(lines.Titles, course.Title)
		lines.Prices = append(lines.Prices, course.PriceMinor)
		total.AmountMinor += int64(course.PriceMinor)
	}
	if err := refuseOwned(ctx, q, userID, lines.CourseIds); err != nil {
		return err
	}
	if total != expected {
		return problem.New(problem.PriceChanged)
	}
	now := s.now()
	err = q.CreateOrder(ctx, store.CreateOrderParams{
		ID:             lines.OrderID,
		UserID:         userID,
		TotalMinor:     total.AmountMinor,
		Currency:       total.Currency,
		IdempotencyKey: key,
		RequestHash:    hash,
		CreatedAt:      now,
		ExpiresAt:      now.Add(s.options.TimeToPay),
	})
	if err != nil {
		return err
	}
	if err := q.CreateOrderLines(ctx, lines); err != nil {
		return err
	}
	// Only what was ordered: another tab may have added a course in the meantime.
	return q.RemoveFromCart(ctx, store.RemoveFromCartParams{UserID: userID, CourseIds: lines.CourseIds})
}

func (s *Service) Order(ctx context.Context, userID, orderID uuid.UUID) (Order, error) {
	var found Order
	err := s.inSnapshot(ctx, func(q *store.Queries) error {
		order, err := q.OwnOrder(ctx, store.OwnOrderParams{ID: orderID, UserID: userID})
		if errors.Is(err, pgx.ErrNoRows) {
			return problem.New(problem.NotFound)
		}
		if err != nil {
			return err
		}
		found, err = showOrder(ctx, q, order)
		return err
	})
	return found, err
}

func (s *Service) Orders(ctx context.Context, userID uuid.UUID, page PageQuery) (Page[Order], error) {
	before, err := page.beforeID()
	if err != nil {
		return Page[Order]{}, err
	}
	var orders []Order
	err = s.inSnapshot(ctx, func(q *store.Queries) error {
		rows, err := q.OwnOrders(ctx, store.OwnOrdersParams{UserID: userID, Before: before, RowLimit: page.rows()})
		if err != nil {
			return err
		}
		orders, err = showOrders(ctx, q, rows...)
		return err
	})
	if err != nil {
		return Page[Order]{}, err
	}
	return newPage(page, orders,
		func(order Order) Order { return order },
		func(order Order) string { return idCursor(order.ID) }), nil
}
