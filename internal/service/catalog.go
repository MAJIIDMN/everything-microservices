package service

import (
	"context"
	"errors"
	"math"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/MAJIIDMN/everything-microservices/internal/problem"
	"github.com/MAJIIDMN/everything-microservices/internal/store"
)

// currency is the only one on sale. Amounts carry it, so that a second one needs no migration.
const currency = "USD"

// Money is an amount in the smallest unit of a currency. It is never a float.
type Money struct {
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
}

type Category struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

type Rating struct {
	Average *float64 `json:"average"`
	Count   int32    `json:"count"`
}

// CourseCard is a course in a list.
type CourseCard struct {
	ID             uuid.UUID `json:"id"`
	Slug           string    `json:"slug"`
	Title          string    `json:"title"`
	Summary        string    `json:"summary"`
	Category       string    `json:"category"`
	Level          string    `json:"level"`
	Price          Money     `json:"price"`
	Rating         Rating    `json:"rating"`
	InstructorName string    `json:"instructor_name"`
}

func showCard(card store.CourseCard) CourseCard {
	return CourseCard{
		ID:             card.ID,
		Slug:           card.Slug,
		Title:          card.Title,
		Summary:        card.Summary,
		Category:       card.Category,
		Level:          card.Level,
		Price:          Money{int64(card.PriceMinor), card.Currency},
		Rating:         Rating{card.RatingAvg, card.RatingCount},
		InstructorName: card.InstructorName,
	}
}

type LessonOutline struct {
	ID        uuid.UUID `json:"id"`
	Position  int32     `json:"position"`
	Title     string    `json:"title"`
	DurationS int32     `json:"duration_s"`
}

// Course is the public page of a course. It shows no lesson texts.
type Course struct {
	CourseCard
	Description string          `json:"description"`
	Lessons     []LessonOutline `json:"lessons"`
	PublishedAt *time.Time      `json:"published_at"`
}

func (s *Service) Categories(ctx context.Context) ([]Category, error) {
	rows, err := s.queries.Categories(ctx)
	if err != nil {
		return nil, err
	}
	categories := make([]Category, len(rows))
	for i, row := range rows {
		categories[i] = Category(row)
	}
	return categories, nil
}

// CourseQuery asks for published courses. A filter that is nil does not count.
type CourseQuery struct {
	PageQuery
	Search   *string
	Category *string
	Level    *string
	MaxPrice *int64
	Sort     string // newest, rating, price_asc, price_desc or relevance
}

// Courses lists published courses. Each order has its own query and its own kind of sort value.
func (s *Service) Courses(ctx context.Context, q CourseQuery) (Page[CourseCard], error) {
	if q.Sort == "relevance" && q.Search == nil {
		q.Sort = "newest" // without a search nothing is more relevant than anything else
	}
	after, err := decodeCursor(q.Cursor, q.Sort)
	if err != nil {
		return Page[CourseCard]{}, err
	}
	var afterID *uuid.UUID
	if after != nil {
		afterID = &after.id
	}
	// The column has 32 bits. A higher limit excludes nothing.
	maxPrice := int32(math.MaxInt32)
	if q.MaxPrice != nil && *q.MaxPrice < math.MaxInt32 {
		maxPrice = int32(*q.MaxPrice)
	}

	var cards []store.CourseCard
	var sortValue func(store.CourseCard) string
	switch q.Sort {
	case "newest":
		var value *time.Time
		if value, err = after.time(); err != nil {
			return Page[CourseCard]{}, err
		}
		cards, err = s.queries.CoursesByNewest(ctx, store.CoursesByNewestParams{
			Category: q.Category, Level: q.Level, MaxPrice: maxPrice, Q: q.Search,
			AfterID: afterID, AfterValue: value, RowLimit: q.rows()})
		sortValue = func(card store.CourseCard) string { return card.PublishedAt.Format(time.RFC3339Nano) }
	case "rating":
		var value *float64
		if value, err = after.float(5); err != nil {
			return Page[CourseCard]{}, err
		}
		cards, err = s.queries.CoursesByRating(ctx, store.CoursesByRatingParams{
			Category: q.Category, Level: q.Level, MaxPrice: maxPrice, Q: q.Search,
			AfterID: afterID, AfterValue: value, RowLimit: q.rows()})
		sortValue = func(card store.CourseCard) string {
			if card.RatingAvg == nil {
				return "0"
			}
			return formatFloat(*card.RatingAvg)
		}
	case "price_asc", "price_desc":
		var value *int32
		if value, err = after.price(); err != nil {
			return Page[CourseCard]{}, err
		}
		params := store.CoursesByPriceUpParams{
			Category: q.Category, Level: q.Level, MaxPrice: maxPrice, Q: q.Search,
			AfterID: afterID, AfterValue: value, RowLimit: q.rows()}
		if q.Sort == "price_asc" {
			cards, err = s.queries.CoursesByPriceUp(ctx, params)
		} else {
			cards, err = s.queries.CoursesByPriceDown(ctx, store.CoursesByPriceDownParams(params))
		}
		sortValue = func(card store.CourseCard) string { return strconv.Itoa(int(card.PriceMinor)) }
	case "relevance":
		return s.coursesByRelevance(ctx, q, maxPrice, after, afterID)
	}
	if err != nil {
		return Page[CourseCard]{}, err
	}
	return newPage(q.PageQuery, cards, showCard, func(card store.CourseCard) string {
		return encodeCursor(q.Sort, sortValue(card), card.ID)
	}), nil
}

// coursesByRelevance is apart because its sort value is no column of the course.
func (s *Service) coursesByRelevance(ctx context.Context, q CourseQuery, maxPrice int32, after *place, afterID *uuid.UUID) (Page[CourseCard], error) {
	value, err := after.float(1)
	if err != nil {
		return Page[CourseCard]{}, err
	}
	rows, err := s.queries.CoursesByRelevance(ctx, store.CoursesByRelevanceParams{
		Category: q.Category, Level: q.Level, MaxPrice: maxPrice, Q: *q.Search,
		AfterID: afterID, AfterValue: value, RowLimit: q.rows()})
	if err != nil {
		return Page[CourseCard]{}, err
	}
	return newPage(q.PageQuery, rows,
		func(row store.CoursesByRelevanceRow) CourseCard { return showCard(row.CourseCard) },
		func(row store.CoursesByRelevanceRow) string {
			return encodeCursor(q.Sort, formatFloat(row.Rank), row.CourseCard.ID)
		}), nil
}

func (s *Service) Course(ctx context.Context, slug string) (Course, error) {
	row, err := s.queries.PublishedCourse(ctx, slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return Course{}, problem.New(problem.NotFound)
	}
	if err != nil {
		return Course{}, err
	}
	lessons, err := s.queries.LessonOutlines(ctx, row.CourseCard.ID)
	if err != nil {
		return Course{}, err
	}
	course := Course{
		CourseCard:  showCard(row.CourseCard),
		Description: row.Description,
		Lessons:     make([]LessonOutline, len(lessons)),
		PublishedAt: row.CourseCard.PublishedAt,
	}
	for i, lesson := range lessons {
		course.Lessons[i] = LessonOutline(lesson)
	}
	return course, nil
}
