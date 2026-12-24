// Package public is what payments offers to the other modules: a way to start a payment, and the
// events that tell how it went.
package public

import (
	"context"
	"errors"

	"github.com/google/uuid"
)

var (
	// ErrUnknownToken means that the provider refused the token. Nothing was charged.
	ErrUnknownToken = errors.New("the payment provider does not know this token")
	// ErrUnavailable means that payments or the provider was not reached. Nothing was charged.
	ErrUnavailable = errors.New("payments is not available")
	// ErrInProgress means that the order has another payment that is open or captured.
	ErrInProgress = errors.New("the order has an active payment")
	// ErrNoAnswer means that nobody knows whether the payment started. Ask with Known later.
	ErrNoAnswer = errors.New("no clear answer from payments")
	// ErrMoved means that payments does not work in this place, or not right now. Nothing happened,
	// and the other place may answer.
	ErrMoved = errors.New("payments has moved")
)

// Payments answers ordering.
type Payments interface {
	// Start asks the provider for the money. Without an error the payment is processing, and an
	// event tells the result. After any error that is not listed above the payment may exist.
	Start(ctx context.Context, payment Start) error
	// Known returns those of the payments that exist, in any state.
	Known(ctx context.Context, ids []uuid.UUID) ([]uuid.UUID, error)
}

// Start describes a payment. Ordering chooses its id, so that it knows the payment before it
// exists.
type Start struct {
	PaymentID   uuid.UUID
	OrderID     uuid.UUID
	AmountMinor int64
	Currency    string
	Token       string
}

// PaymentCaptured says that the money is here.
type PaymentCaptured struct {
	PaymentID   uuid.UUID `json:"payment_id"`
	OrderID     uuid.UUID `json:"order_id"`
	AmountMinor int64     `json:"amount_minor"`
	Currency    string    `json:"currency"`
}

func (e PaymentCaptured) About() (string, string) {
	return "PaymentCaptured", "order:" + e.OrderID.String()
}

// PaymentFailed says that an attempt ended without money.
type PaymentFailed struct {
	PaymentID   uuid.UUID `json:"payment_id"`
	OrderID     uuid.UUID `json:"order_id"`
	FailureCode *string   `json:"failure_code"` // null when the provider gave no reason
}

func (e PaymentFailed) About() (string, string) {
	return "PaymentFailed", "order:" + e.OrderID.String()
}

// PaymentRefunded says that the money went back.
type PaymentRefunded struct {
	PaymentID   uuid.UUID `json:"payment_id"`
	OrderID     uuid.UUID `json:"order_id"`
	AmountMinor int64     `json:"amount_minor"`
	Currency    string    `json:"currency"`
}

func (e PaymentRefunded) About() (string, string) {
	return "PaymentRefunded", "order:" + e.OrderID.String()
}
