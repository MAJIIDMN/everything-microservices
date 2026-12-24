// Package public is what learning tells the other modules. Nobody calls it.
package public

import "github.com/google/uuid"

// EnrolmentGranted says that a learner owns the courses of an order.
type EnrolmentGranted struct {
	UserID    uuid.UUID   `json:"user_id"`
	OrderID   uuid.UUID   `json:"order_id"`
	CourseIDs []uuid.UUID `json:"course_ids"`
}

func (e EnrolmentGranted) About() (string, string) {
	return "EnrolmentGranted", "order:" + e.OrderID.String()
}

// EnrolmentRejected says that an order cannot be delivered. Nothing of it was granted.
type EnrolmentRejected struct {
	UserID  uuid.UUID `json:"user_id"`
	OrderID uuid.UUID `json:"order_id"`
	Reason  string    `json:"reason"` // course_unavailable, already_enrolled or payment_refunded
}

func (e EnrolmentRejected) About() (string, string) {
	return "EnrolmentRejected", "order:" + e.OrderID.String()
}

// EnrolmentRevoked says that a learner lost the courses of an order, because it was paid back.
type EnrolmentRevoked struct {
	UserID    uuid.UUID   `json:"user_id"`
	OrderID   uuid.UUID   `json:"order_id"`
	CourseIDs []uuid.UUID `json:"course_ids"`
}

func (e EnrolmentRevoked) About() (string, string) {
	return "EnrolmentRevoked", "order:" + e.OrderID.String()
}

// ReviewPosted tells the new rating of a course. The count only grows, so a listener can tell
// which of two events is newer.
type ReviewPosted struct {
	CourseID    uuid.UUID `json:"course_id"`
	RatingAvg   float64   `json:"rating_avg"`
	RatingCount int32     `json:"rating_count"`
}

func (e ReviewPosted) About() (string, string) {
	return "ReviewPosted", "course:" + e.CourseID.String()
}
