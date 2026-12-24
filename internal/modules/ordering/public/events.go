// Package public is what ordering tells the other modules. Nobody calls it.
package public

import "github.com/google/uuid"

// OrderPlaced says that a cart became an order.
type OrderPlaced struct {
	OrderID    uuid.UUID   `json:"order_id"`
	UserID     uuid.UUID   `json:"user_id"`
	Lines      []OrderLine `json:"lines"`
	TotalMinor int64       `json:"total_minor"`
	Currency   string      `json:"currency"`
}

type OrderLine struct {
	CourseID   uuid.UUID `json:"course_id"`
	PriceMinor int32     `json:"price_minor"`
}

func (e OrderPlaced) About() (string, string) { return "OrderPlaced", "order:" + e.OrderID.String() }

// OrderPaid asks for the delivery of the courses.
type OrderPaid struct {
	OrderID   uuid.UUID   `json:"order_id"`
	PaymentID uuid.UUID   `json:"payment_id"`
	UserID    uuid.UUID   `json:"user_id"`
	CourseIDs []uuid.UUID `json:"course_ids"`
}

func (e OrderPaid) About() (string, string) { return "OrderPaid", "order:" + e.OrderID.String() }

// OrderCancelled says that an order ended without a payment.
type OrderCancelled struct {
	OrderID uuid.UUID `json:"order_id"`
	Reason  string    `json:"reason"` // learner or expired
}

func (e OrderCancelled) About() (string, string) {
	return "OrderCancelled", "order:" + e.OrderID.String()
}

// RefundRequested asks for the money to go back.
type RefundRequested struct {
	OrderID   uuid.UUID `json:"order_id"`
	PaymentID uuid.UUID `json:"payment_id"`
	Reason    string    `json:"reason"` // learner, enrolment_rejected or order_cancelled
}

func (e RefundRequested) About() (string, string) {
	return "RefundRequested", "order:" + e.OrderID.String()
}
