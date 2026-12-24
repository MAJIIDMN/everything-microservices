// Package public is what catalog offers to the other modules: a few questions they may ask, and
// the events that tell about its courses.
package public

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/money"
)

// Catalog answers ordering and learning.
type Catalog interface {
	// Courses returns those that exist, in any order and any status.
	Courses(ctx context.Context, ids []uuid.UUID) ([]Course, error)
	// LessonIDs returns the lessons of each course.
	LessonIDs(ctx context.Context, courseIDs []uuid.UUID) (map[uuid.UUID][]uuid.UUID, error)
	// Lessons returns the lessons of one course with their texts, in their order.
	Lessons(ctx context.Context, courseID uuid.UUID) ([]Lesson, error)
}

// Course is a card and what the public does not see.
type Course struct {
	CourseCard
	Status string // draft, published or withdrawn
}

func (c Course) ForSale() bool { return c.Status == "published" }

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

type Lesson struct {
	ID        uuid.UUID
	Position  int32
	Title     string
	Body      string
	DurationS int32
}

// CourseState is what the events say about a course. It holds all that a list shows, except for
// the rating, which has an event of its own.
type CourseState struct {
	CourseID       uuid.UUID `json:"course_id"`
	Slug           string    `json:"slug"`
	Title          string    `json:"title"`
	Summary        string    `json:"summary"`
	Category       string    `json:"category"`
	Level          string    `json:"level"`
	PriceMinor     int32     `json:"price_minor"`
	Currency       string    `json:"currency"`
	Status         string    `json:"status"`
	InstructorName string    `json:"instructor_name"`
	PublishedAt    time.Time `json:"published_at"`
	CourseVersion  int32     `json:"course_version"` // a listener ignores an older one
}

// CoursePublished says that a course is for sale.
type CoursePublished struct{ CourseState }

func (e CoursePublished) About() (string, string) {
	return "CoursePublished", "course:" + e.CourseID.String()
}

// CourseUpdated says that a course that was published has changed or was withdrawn.
type CourseUpdated struct{ CourseState }

func (e CourseUpdated) About() (string, string) {
	return "CourseUpdated", "course:" + e.CourseID.String()
}
