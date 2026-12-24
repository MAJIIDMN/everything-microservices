// Package problem holds the errors that a client is meant to see.
//
// Every other error is a fault of the application: the client gets "internal_error" and the
// cause goes to the log. The codes are listed in contracts/API_CONTRACT.md.
package problem

import "time"

// Code is what the frontend decides on.
type Code string

const (
	Internal             Code = "internal_error"
	AlreadyEnrolled      Code = "already_enrolled"
	AlreadyReviewed      Code = "already_reviewed"
	CartEmpty            Code = "cart_empty"
	CartFull             Code = "cart_full"
	CourseNotPublishable Code = "course_not_publishable"
	CourseNotPublished   Code = "course_not_published"
	CourseUnavailable    Code = "course_unavailable"
	EmailTaken           Code = "email_taken"
	Forbidden            Code = "forbidden"
	IdempotencyKeyReused Code = "idempotency_key_reused"
	InvalidCredentials   Code = "invalid_credentials"
	MethodNotAllowed     Code = "method_not_allowed"
	NotFound             Code = "not_found"
	OrderAlreadyPaid     Code = "order_already_paid"
	OrderNotPayable      Code = "order_not_payable"
	PaymentInProgress    Code = "payment_in_progress"
	PaymentsMoved        Code = "payments_moved" // between services only, see contracts/payments-internal.yaml
	PaymentsUnavailable  Code = "payments_unavailable"
	PriceChanged         Code = "price_changed"
	RateLimited          Code = "rate_limited"
	ServiceUnavailable   Code = "service_unavailable"
	RefundNotAllowed     Code = "refund_not_allowed"
	Unauthenticated      Code = "unauthenticated"
	ValidationFailed     Code = "validation_failed"
	VersionConflict      Code = "version_conflict"
)

// Error is an answer to the client, not a fault.
type Error struct {
	Code       Code
	Detail     string
	Fields     []Field
	RetryAfter time.Duration
}

// Field names one invalid input, for example {"lessons.0.title", "too_long"}.
type Field struct {
	Field string `json:"field"`
	Code  string `json:"code"`
}

func (e *Error) Error() string { return string(e.Code) }

func New(code Code) *Error { return &Error{Code: code} }

// Invalid says what is wrong with the input.
func Invalid(fields ...Field) *Error {
	return &Error{Code: ValidationFailed, Fields: fields}
}
