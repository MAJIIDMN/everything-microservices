package domain

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"golang.org/x/text/unicode/norm"

	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/catalog/public"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/catalog/store"
	"github.com/MAJIIDMN/everything-microservices/internal/money"
	"github.com/MAJIIDMN/everything-microservices/internal/page"
	"github.com/MAJIIDMN/everything-microservices/internal/problem"
)

// CourseContent is what an instructor writes.
type CourseContent struct {
	Title, Summary, Description string
	Category                    string // slug
	Level                       string
	PriceMinor                  int32 // 0 means that there is no price yet
	Lessons                     []LessonContent
}

// LessonContent is one lesson. ID is nil for a new one.
type LessonContent struct {
	ID          *uuid.UUID
	Title, Body string
	DurationS   int32
}

type InstructorLesson struct {
	ID        uuid.UUID `json:"id"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	DurationS int32     `json:"duration_s"`
}

// InstructorCourse is a course as its instructor sees it.
type InstructorCourse struct {
	ID          uuid.UUID          `json:"id"`
	Slug        string             `json:"slug"`
	Status      string             `json:"status"`
	Version     int32              `json:"version"`
	Title       string             `json:"title"`
	Summary     string             `json:"summary"`
	Description string             `json:"description"`
	Category    string             `json:"category"`
	Level       string             `json:"level"`
	Lessons     []InstructorLesson `json:"lessons"`
	Price       money.Money        `json:"price"`
	Sales       int32              `json:"sales"`
	UpdatedAt   time.Time          `json:"updated_at"`
}

// showOwnCourse makes the view of a course. lessons may hold those of other courses too.
func showOwnCourse(course store.OwnCourseRow, lessons []store.Lesson) InstructorCourse {
	view := InstructorCourse{
		ID:          course.ID,
		Slug:        course.Slug,
		Status:      course.Status,
		Version:     course.Version,
		Title:       course.Title,
		Summary:     course.Summary,
		Description: course.Description,
		Category:    course.Category,
		Level:       course.Level,
		Lessons:     []InstructorLesson{},
		Price:       money.Money{AmountMinor: int64(course.PriceMinor), Currency: course.Currency},
		Sales:       course.Sales,
		UpdatedAt:   course.UpdatedAt,
	}
	for _, lesson := range lessons {
		if lesson.CourseID == course.ID {
			view.Lessons = append(view.Lessons,
				InstructorLesson{lesson.ID, lesson.Title, lesson.Body, lesson.DurationS})
		}
	}
	return view
}

func (s *Service) OwnCourses(ctx context.Context, instructorID uuid.UUID, query page.Query) (page.Page[InstructorCourse], error) {
	before, err := query.BeforeID()
	if err != nil {
		return page.Page[InstructorCourse]{}, err
	}
	courses, err := s.queries.OwnCourses(ctx, store.OwnCoursesParams{
		InstructorID: instructorID, Before: before, RowLimit: query.Rows()})
	if err != nil {
		return page.Page[InstructorCourse]{}, err
	}
	ids := make([]uuid.UUID, len(courses))
	for i, course := range courses {
		ids[i] = course.ID
	}
	sizes, err := s.queries.LessonBytes(ctx, ids)
	if err != nil {
		return page.Page[InstructorCourse]{}, err
	}
	if fitting := fitting(ids, sizes); fitting < len(courses) {
		query.Limit = min(query.Limit, fitting)
		courses = courses[:query.Limit+1] // the extra one tells that there is a next page
	}
	lessons, err := s.queries.LessonsOfCourses(ctx, ids[:min(len(ids), query.Limit)])
	if err != nil {
		return page.Page[InstructorCourse]{}, err
	}
	return page.New(query, courses,
		func(row store.OwnCoursesRow) InstructorCourse { return showOwnCourse(store.OwnCourseRow(row), lessons) },
		func(row store.OwnCoursesRow) string { return page.IDCursor(row.ID) }), nil
}

// pageBytes is how much lesson text one page of own courses holds, unless a single course has more.
const pageBytes = 8 << 20

// fitting returns how many of the courses fit into a page, and at least one.
func fitting(ids []uuid.UUID, sizes []store.LessonBytesRow) int {
	bytes := map[uuid.UUID]int64{}
	for _, size := range sizes {
		bytes[size.CourseID] = size.Bytes
	}
	total := int64(0)
	for i, id := range ids {
		if total += bytes[id]; total > pageBytes && i > 0 {
			return i
		}
	}
	return len(ids)
}

func (s *Service) OwnCourse(ctx context.Context, instructorID, courseID uuid.UUID) (InstructorCourse, error) {
	return ownCourse(ctx, s.queries, instructorID, courseID)
}

func ownCourse(ctx context.Context, q *store.Queries, instructorID, courseID uuid.UUID) (InstructorCourse, error) {
	course, err := q.OwnCourse(ctx, store.OwnCourseParams{ID: courseID, InstructorID: instructorID})
	if errors.Is(err, pgx.ErrNoRows) {
		return InstructorCourse{}, problem.New(problem.NotFound)
	}
	if err != nil {
		return InstructorCourse{}, err
	}
	lessons, err := q.LessonsOfCourses(ctx, []uuid.UUID{courseID})
	return showOwnCourse(course, lessons), err
}

func (s *Service) CreateCourse(ctx context.Context, instructorID uuid.UUID, instructorName string, content CourseContent) (InstructorCourse, error) {
	id := messaging.NewID()
	var created InstructorCourse
	err := s.inTx(ctx, func(_ *messaging.Tx, q *store.Queries) error {
		categoryID, err := findCategory(ctx, q, content.Category)
		if err != nil {
			return err
		}
		err = q.CreateCourse(ctx, store.CreateCourseParams{
			ID:             id,
			Slug:           newSlug(content.Title),
			InstructorID:   instructorID,
			InstructorName: instructorName,
			CategoryID:     categoryID,
			Title:          content.Title,
			Summary:        content.Summary,
			Description:    content.Description,
			Level:          content.Level,
			PriceMinor:     content.PriceMinor,
			Currency:       money.Currency,
			UpdatedAt:      s.module.Now(),
		})
		if err != nil {
			return err
		}
		if err := saveLessons(ctx, q, id, content.Lessons, nil); err != nil {
			return err
		}
		created, err = ownCourse(ctx, q, instructorID, id)
		return err
	})
	return created, err
}

// changeOwnCourse locks a course of the instructor, runs change with its current state and
// returns the new state. The other modules hear about it once the course is public.
func (s *Service) changeOwnCourse(ctx context.Context, instructorID, courseID uuid.UUID,
	change func(q *store.Queries, course InstructorCourse) error) (InstructorCourse, error) {
	var changed InstructorCourse
	err := s.inTx(ctx, func(tx *messaging.Tx, q *store.Queries) error {
		_, err := q.LockOwnCourse(ctx, store.LockOwnCourseParams{ID: courseID, InstructorID: instructorID})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		// Read after the lock, so that this sees what another editor has just saved.
		course, err := ownCourse(ctx, q, instructorID, courseID)
		if err != nil {
			return err
		}
		if err := change(q, course); err != nil {
			return err
		}
		changed, err = ownCourse(ctx, q, instructorID, courseID)
		if err != nil || changed.Status == "draft" || changed.Version == course.Version {
			return err
		}
		return announce(ctx, tx, q, changed, course.Status == "draft")
	})
	return changed, err
}

func announce(ctx context.Context, tx *messaging.Tx, q *store.Queries, course InstructorCourse, isNew bool) error {
	cards, err := q.CoursesByID(ctx, []uuid.UUID{course.ID})
	if err != nil {
		return err
	}
	card := cards[0]
	state := public.CourseState{
		CourseID:       card.ID,
		Slug:           card.Slug,
		Title:          card.Title,
		Summary:        card.Summary,
		Category:       card.Category,
		Level:          card.Level,
		PriceMinor:     card.PriceMinor,
		Currency:       card.Currency,
		Status:         card.Status,
		InstructorName: card.InstructorName,
		PublishedAt:    *card.PublishedAt, // only a draft has none
		CourseVersion:  course.Version,
	}
	if isNew {
		return tx.Publish(ctx, public.CoursePublished{CourseState: state})
	}
	return tx.Publish(ctx, public.CourseUpdated{CourseState: state})
}

// UpdateCourse replaces the content, unless somebody saved the course after version was read.
func (s *Service) UpdateCourse(ctx context.Context, instructorID, courseID uuid.UUID, version int64, content CourseContent) (InstructorCourse, error) {
	return s.changeOwnCourse(ctx, instructorID, courseID, func(q *store.Queries, course InstructorCourse) error {
		if int64(course.Version) != version {
			return problem.New(problem.VersionConflict)
		}
		categoryID, err := findCategory(ctx, q, content.Category)
		if err != nil {
			return err
		}
		if err := saveLessons(ctx, q, courseID, content.Lessons, course.Lessons); err != nil {
			return err
		}
		if course.Status != "draft" {
			if err := requireComplete(len(content.Lessons), int64(content.PriceMinor)); err != nil {
				return err
			}
		}
		return q.UpdateCourse(ctx, store.UpdateCourseParams{
			ID:          courseID,
			CategoryID:  categoryID,
			Title:       content.Title,
			Summary:     content.Summary,
			Description: content.Description,
			Level:       content.Level,
			PriceMinor:  content.PriceMinor,
			UpdatedAt:   s.module.Now(),
		})
	})
}

func (s *Service) PublishCourse(ctx context.Context, instructorID, courseID uuid.UUID) (InstructorCourse, error) {
	return s.changeOwnCourse(ctx, instructorID, courseID, func(q *store.Queries, course InstructorCourse) error {
		switch course.Status {
		case "published":
			return nil // repeating it is safe
		case "withdrawn":
			return &problem.Error{Code: problem.CourseNotPublishable, Detail: "A withdrawn course cannot come back."}
		}
		if err := requireComplete(len(course.Lessons), course.Price.AmountMinor); err != nil {
			return err
		}
		return q.PublishCourse(ctx, store.PublishCourseParams{Now: s.module.Now(), ID: courseID})
	})
}

func (s *Service) WithdrawCourse(ctx context.Context, instructorID, courseID uuid.UUID) (InstructorCourse, error) {
	return s.changeOwnCourse(ctx, instructorID, courseID, func(q *store.Queries, course InstructorCourse) error {
		switch course.Status {
		case "withdrawn":
			return nil // repeating it is safe
		case "draft":
			return problem.New(problem.CourseNotPublished)
		}
		return q.WithdrawCourse(ctx, store.WithdrawCourseParams{Now: s.module.Now(), ID: courseID})
	})
}

func requireComplete(lessons int, priceMinor int64) error {
	var missing []problem.Field
	if lessons == 0 {
		missing = append(missing, problem.Field{Field: "lessons", Code: "required"})
	}
	if priceMinor == 0 {
		missing = append(missing, problem.Field{Field: "price_minor", Code: "required"})
	}
	if missing != nil {
		return &problem.Error{Code: problem.CourseNotPublishable, Fields: missing}
	}
	return nil
}

func findCategory(ctx context.Context, q *store.Queries, slug string) (int32, error) {
	id, err := q.CategoryID(ctx, slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, problem.Invalid(problem.Field{Field: "category", Code: "unknown"})
	}
	return id, err
}

// saveLessons stores the sent lessons in their order and deletes the others.
func saveLessons(ctx context.Context, q *store.Queries, courseID uuid.UUID, sent []LessonContent, existing []InstructorLesson) error {
	const open, used = 1, 2
	known := map[uuid.UUID]int{}
	for _, lesson := range existing {
		known[lesson.ID] = open
	}
	rows := store.SaveLessonsParams{CourseID: courseID, Ids: []uuid.UUID{}}
	for i, lesson := range sent {
		id := messaging.NewID()
		if lesson.ID != nil {
			id = *lesson.ID
			if known[id] != open {
				code := "unknown"
				if known[id] == used {
					code = "repeated"
				}
				return problem.Invalid(problem.Field{Field: fmt.Sprintf("lessons.%d.id", i), Code: code})
			}
			known[id] = used
		}
		rows.Ids = append(rows.Ids, id)
		rows.Positions = append(rows.Positions, int32(i+1))
		rows.Titles = append(rows.Titles, lesson.Title)
		rows.Bodies = append(rows.Bodies, lesson.Body)
		rows.Durations = append(rows.Durations, lesson.DurationS)
	}
	err := q.DeleteOtherLessons(ctx, store.DeleteOtherLessonsParams{CourseID: courseID, Kept: rows.Ids})
	if err != nil {
		return err
	}
	return q.SaveLessons(ctx, rows)
}

// newSlug makes "cafe-creme-1a2b3c4d" from "Café crème". The random end makes it unique.
func newSlug(title string) string {
	var slug strings.Builder
	// NFKD splits "é" into "e" and an accent. The accent is no ASCII character and gets lost.
	for _, char := range strings.ToLower(norm.NFKD.String(title)) {
		switch {
		case char >= 'a' && char <= 'z', char >= '0' && char <= '9':
			slug.WriteRune(char)
		case char < 128 && slug.Len() > 0 && !strings.HasSuffix(slug.String(), "-"):
			slug.WriteByte('-')
		}
	}
	words := strings.TrimSuffix(slug.String(), "-")
	if words == "" {
		words = "course"
	}
	random := make([]byte, 4)
	_, _ = rand.Read(random) // never fails
	return fmt.Sprintf("%s-%x", words, random)
}
