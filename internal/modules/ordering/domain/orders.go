package domain

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/ordering/public"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/ordering/store"
	"github.com/MAJIIDMN/everything-microservices/internal/money"
	"github.com/MAJIIDMN/everything-microservices/internal/page"
	"github.com/MAJIIDMN/everything-microservices/internal/problem"
)

type OrderLine struct {
	CourseID uuid.UUID   `json:"course_id"`
	Title    string      `json:"title"`
	Price    money.Money `json:"price"`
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
	Total           money.Money `json:"total"`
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
	views := make([]Order, len(orders))
	for i, order := range orders {
		views[i] = Order{
			ID:        order.ID,
			Status:    order.Status,
			Lines:     []OrderLine{},
			Total:     money.Money{AmountMinor: order.TotalMinor, Currency: order.Currency},
			CreatedAt: order.CreatedAt,
		}
		if order.Status == "pending_payment" {
			views[i].ExpiresAt = &order.ExpiresAt
		}
		if order.Status == "completed" && order.CompletedAt != nil {
			until := order.CompletedAt.Add(refundPeriod)
			views[i].RefundableUntil = &until
		}
		if order.PaymentID != nil {
			views[i].Payment = &Payment{*order.PaymentID, *order.PaymentStatus, order.PaymentFailureCode}
		}
		for _, line := range lines {
			if line.OrderID == order.ID {
				price := money.Money{AmountMinor: int64(line.PriceMinor), Currency: order.Currency}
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
func (s *Service) CreateOrder(ctx context.Context, userID, key uuid.UUID, expected money.Money) (Order, error) {
	hash := sha256.Sum256(fmt.Appendf(nil, "%d %s", expected.AmountMinor, expected.Currency))
	var created Order
	err := s.inTx(ctx, func(tx *messaging.Tx, q *store.Queries) error {
		// One checkout at a time per learner. A repeated call waits here, then finds the order.
		if err := q.LockLearner(ctx, userID); err != nil {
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
		if err := s.orderCart(ctx, tx, q, userID, key, hash[:], expected); err != nil {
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
func (s *Service) orderCart(ctx context.Context, tx *messaging.Tx, q *store.Queries, userID, key uuid.UUID, hash []byte, expected money.Money) error {
	courses, err := s.cartCourses(ctx, q, userID)
	if err != nil {
		return err
	}
	if len(courses) == 0 {
		return problem.New(problem.CartEmpty)
	}
	lines := store.CreateOrderLinesParams{OrderID: messaging.NewID()}
	placed := public.OrderPlaced{OrderID: lines.OrderID, UserID: userID}
	total := money.Money{Currency: money.Currency}
	for _, course := range courses {
		if !course.ForSale() {
			return problem.New(problem.CourseUnavailable)
		}
		price := int32(course.Price.AmountMinor) // a column of 32 bits in both modules
		lines.CourseIds = append(lines.CourseIds, course.ID)
		lines.Titles = append(lines.Titles, course.Title)
		lines.Prices = append(lines.Prices, price)
		placed.Lines = append(placed.Lines, public.OrderLine{CourseID: course.ID, PriceMinor: price})
		total.AmountMinor += course.Price.AmountMinor
	}
	if err := refuseOwned(ctx, q, userID, lines.CourseIds); err != nil {
		return err
	}
	if total != expected {
		return problem.New(problem.PriceChanged)
	}
	now := s.module.Now()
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
	err = q.RemoveFromCart(ctx, store.RemoveFromCartParams{UserID: userID, CourseIds: lines.CourseIds})
	if err != nil {
		return err
	}
	placed.TotalMinor, placed.Currency = total.AmountMinor, total.Currency
	return tx.Publish(ctx, placed)
}

func (s *Service) Order(ctx context.Context, userID, orderID uuid.UUID) (Order, error) {
	var found Order
	err := s.module.InSnapshot(ctx, func(tx pgx.Tx) error {
		q := s.queries.WithTx(tx)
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

func (s *Service) Orders(ctx context.Context, userID uuid.UUID, query page.Query) (page.Page[Order], error) {
	before, err := query.BeforeID()
	if err != nil {
		return page.Page[Order]{}, err
	}
	var orders []Order
	err = s.module.InSnapshot(ctx, func(tx pgx.Tx) error {
		q := s.queries.WithTx(tx)
		rows, err := q.OwnOrders(ctx, store.OwnOrdersParams{UserID: userID, Before: before, RowLimit: query.Rows()})
		if err != nil {
			return err
		}
		orders, err = showOrders(ctx, q, rows...)
		return err
	})
	if err != nil {
		return page.Page[Order]{}, err
	}
	return page.New(query, orders,
		func(order Order) Order { return order },
		func(order Order) string { return page.IDCursor(order.ID) }), nil
}
