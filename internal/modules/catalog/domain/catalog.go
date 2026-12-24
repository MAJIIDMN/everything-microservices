package domain

import (
	"context"
	"errors"
	"math"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/MAJIIDMN/everything-microservices/internal/modules/catalog/public"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/catalog/store"
	"github.com/MAJIIDMN/everything-microservices/internal/money"
	"github.com/MAJIIDMN/everything-microservices/internal/page"
	"github.com/MAJIIDMN/everything-microservices/internal/problem"
)

type Category struct {
	Slug string `json:"slug"`
	Name string `json:"name"`
}

func showCard(card store.CourseCard) public.CourseCard {
	return public.CourseCard{
		ID:             card.ID,
		Slug:           card.Slug,
		Title:          card.Title,
		Summary:        card.Summary,
		Category:       card.Category,
		Level:          card.Level,
		Price:          money.Money{AmountMinor: int64(card.PriceMinor), Currency: card.Currency},
		Rating:         public.Rating{Average: card.RatingAvg, Count: card.RatingCount},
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
	public.CourseCard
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
	page.Query
	Search   *string
	Category *string
	Level    *string
	MaxPrice *int64
	Sort     string // newest, rating, price_asc, price_desc or relevance
}

// List returns published courses. Each order has its own query and its own kind of sort value.
func (s *Service) List(ctx context.Context, q CourseQuery) (page.Page[public.CourseCard], error) {
	if q.Sort == "relevance" && q.Search == nil {
		q.Sort = "newest" // without a search nothing is more relevant than anything else
	}
	after, err := page.DecodeCursor(q.Cursor, q.Sort)
	if err != nil {
		return page.Page[public.CourseCard]{}, err
	}
	var afterID *uuid.UUID
	if after != nil {
		afterID = &after.ID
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
		if value, err = after.Time(); err != nil {
			return page.Page[public.CourseCard]{}, err
		}
		cards, err = s.queries.CoursesByNewest(ctx, store.CoursesByNewestParams{
			Category: q.Category, Level: q.Level, MaxPrice: maxPrice, Q: q.Search,
			AfterID: afterID, AfterValue: value, RowLimit: q.Rows()})
		sortValue = func(card store.CourseCard) string { return card.PublishedAt.Format(time.RFC3339Nano) }
	case "rating":
		var value *float64
		if value, err = after.Float(5); err != nil {
			return page.Page[public.CourseCard]{}, err
		}
		cards, err = s.queries.CoursesByRating(ctx, store.CoursesByRatingParams{
			Category: q.Category, Level: q.Level, MaxPrice: maxPrice, Q: q.Search,
			AfterID: afterID, AfterValue: value, RowLimit: q.Rows()})
		sortValue = func(card store.CourseCard) string {
			if card.RatingAvg == nil {
				return "0"
			}
			return page.FormatFloat(*card.RatingAvg)
		}
	case "price_asc", "price_desc":
		var value *int32
		if value, err = after.Price(); err != nil {
			return page.Page[public.CourseCard]{}, err
		}
		params := store.CoursesByPriceUpParams{
			Category: q.Category, Level: q.Level, MaxPrice: maxPrice, Q: q.Search,
			AfterID: afterID, AfterValue: value, RowLimit: q.Rows()}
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
		return page.Page[public.CourseCard]{}, err
	}
	return page.New(q.Query, cards, showCard, func(card store.CourseCard) string {
		return page.EncodeCursor(q.Sort, sortValue(card), card.ID)
	}), nil
}

// coursesByRelevance is apart because its sort value is no column of the course.
func (s *Service) coursesByRelevance(ctx context.Context, q CourseQuery, maxPrice int32, after *page.Place, afterID *uuid.UUID) (page.Page[public.CourseCard], error) {
	value, err := after.Float(1)
	if err != nil {
		return page.Page[public.CourseCard]{}, err
	}
	rows, err := s.queries.CoursesByRelevance(ctx, store.CoursesByRelevanceParams{
		Category: q.Category, Level: q.Level, MaxPrice: maxPrice, Q: *q.Search,
		AfterID: afterID, AfterValue: value, RowLimit: q.Rows()})
	if err != nil {
		return page.Page[public.CourseCard]{}, err
	}
	return page.New(q.Query, rows,
		func(row store.CoursesByRelevanceRow) public.CourseCard { return showCard(row.CourseCard) },
		func(row store.CoursesByRelevanceRow) string {
			return page.EncodeCursor(q.Sort, page.FormatFloat(row.Rank), row.CourseCard.ID)
		}), nil
}

func (s *Service) Page(ctx context.Context, slug string) (Course, error) {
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
