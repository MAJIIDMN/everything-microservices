package service

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/MAJIIDMN/everything-microservices/internal/problem"
	"github.com/MAJIIDMN/everything-microservices/internal/store"
)

type Progress struct {
	CompletedLessons int64 `json:"completed_lessons"`
	TotalLessons     int64 `json:"total_lessons"`
}

type LibraryItem struct {
	CourseID  uuid.UUID `json:"course_id"`
	Slug      string    `json:"slug"`
	Title     string    `json:"title"`
	Progress  Progress  `json:"progress"`
	GrantedAt time.Time `json:"granted_at"`
}

type OwnedLesson struct {
	ID        uuid.UUID `json:"id"`
	Position  int32     `json:"position"`
	Title     string    `json:"title"`
	DurationS int32     `json:"duration_s"`
	Body      string    `json:"body"`
	Completed bool      `json:"completed"`
}

// OwnedCourse is a course as its owner sees it, with the texts of the lessons.
type OwnedCourse struct {
	CourseID  uuid.UUID     `json:"course_id"`
	Title     string        `json:"title"`
	Lessons   []OwnedLesson `json:"lessons"`
	Progress  Progress      `json:"progress"`
	OwnReview *Review       `json:"own_review"`
}

type Review struct {
	ID         uuid.UUID `json:"id"`
	AuthorName string    `json:"author_name"`
	Rating     int16     `json:"rating"`
	Body       string    `json:"body"`
	CreatedAt  time.Time `json:"created_at"`
}

func (s *Service) Library(ctx context.Context, userID uuid.UUID, page PageQuery) (Page[LibraryItem], error) {
	last, err := decodeCursor(page.Cursor, "library")
	if err != nil {
		return Page[LibraryItem]{}, err
	}
	params := store.LibraryParams{UserID: userID, RowLimit: page.rows()}
	if params.AfterValue, err = last.time(); err != nil {
		return Page[LibraryItem]{}, err
	}
	if last != nil {
		params.AfterID = &last.id
	}
	rows, err := s.queries.Library(ctx, params)
	if err != nil {
		return Page[LibraryItem]{}, err
	}
	return newPage(page, rows,
		func(row store.LibraryRow) LibraryItem {
			return LibraryItem{row.ID, row.Slug, row.Title, Progress{row.CompletedLessons, row.TotalLessons}, row.GrantedAt}
		},
		func(row store.LibraryRow) string {
			return encodeCursor("library", row.GrantedAt.Format(time.RFC3339Nano), row.ID)
		}), nil
}

// requireOwned hides that a course exists from learners who do not own it.
func requireOwned(ctx context.Context, q *store.Queries, userID, courseID uuid.UUID) error {
	owned, err := q.OwnsAny(ctx, store.OwnsAnyParams{UserID: userID, CourseIds: []uuid.UUID{courseID}})
	if err != nil {
		return err
	}
	if !owned {
		return problem.New(problem.NotFound)
	}
	return nil
}

func (s *Service) OwnedCourse(ctx context.Context, userID, courseID uuid.UUID) (OwnedCourse, error) {
	course := OwnedCourse{CourseID: courseID, Lessons: []OwnedLesson{}}
	err := s.inSnapshot(ctx, func(q *store.Queries) error {
		if err := requireOwned(ctx, q, userID, courseID); err != nil {
			return err
		}
		var err error
		if course.Title, err = q.CourseTitle(ctx, courseID); err != nil {
			return err
		}
		lessons, err := q.LessonsOfCourses(ctx, []uuid.UUID{courseID})
		if err != nil {
			return err
		}
		completed, err := q.CompletedLessons(ctx, store.CompletedLessonsParams{UserID: userID, CourseID: courseID})
		if err != nil {
			return err
		}
		for _, lesson := range lessons {
			course.Lessons = append(course.Lessons, OwnedLesson{
				ID:        lesson.ID,
				Position:  lesson.Position,
				Title:     lesson.Title,
				DurationS: lesson.DurationS,
				Body:      lesson.Body,
				Completed: slices.Contains(completed, lesson.ID),
			})
		}
		course.Progress = Progress{int64(len(completed)), int64(len(lessons))}
		reviews, err := q.OwnReview(ctx, store.OwnReviewParams{UserID: userID, CourseID: courseID})
		if err != nil {
			return err
		}
		for _, review := range reviews {
			course.OwnReview = &Review{review.ID, review.AuthorName, review.Rating, review.Body, review.CreatedAt}
		}
		return nil
	})
	return course, err
}

// SetCompleted marks a lesson as done or as open again. Repeating it changes nothing.
func (s *Service) SetCompleted(ctx context.Context, userID, courseID, lessonID uuid.UUID, completed bool) (Progress, error) {
	var progress Progress
	err := s.inTx(ctx, func(q *store.Queries) error {
		if err := requireOwned(ctx, q, userID, courseID); err != nil {
			return err
		}
		if found, err := q.HasLesson(ctx, store.HasLessonParams{ID: lessonID, CourseID: courseID}); err != nil {
			return err
		} else if !found {
			return problem.New(problem.NotFound)
		}
		var err error
		if completed {
			err = q.CompleteLesson(ctx, store.CompleteLessonParams{UserID: userID, LessonID: lessonID, CompletedAt: s.now()})
		} else {
			err = q.ReopenLesson(ctx, store.ReopenLessonParams{UserID: userID, LessonID: lessonID})
		}
		if err != nil {
			return err
		}
		row, err := q.CourseProgress(ctx, store.CourseProgressParams{UserID: userID, CourseID: courseID})
		progress = Progress{row.CompletedLessons, row.TotalLessons}
		return err
	})
	return progress, err
}

func (s *Service) Reviews(ctx context.Context, courseID uuid.UUID, page PageQuery) (Page[Review], error) {
	before, err := page.beforeID()
	if err != nil {
		return Page[Review]{}, err
	}
	status, err := s.queries.CourseStatus(ctx, courseID)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && status != "published" {
		return Page[Review]{}, problem.New(problem.NotFound)
	}
	if err != nil {
		return Page[Review]{}, err
	}
	rows, err := s.queries.Reviews(ctx, store.ReviewsParams{CourseID: courseID, Before: before, RowLimit: page.rows()})
	if err != nil {
		return Page[Review]{}, err
	}
	return newPage(page, rows,
		func(row store.ReviewsRow) Review {
			return Review{row.ID, row.AuthorName, row.Rating, row.Body, row.CreatedAt}
		},
		func(row store.ReviewsRow) string { return idCursor(row.ID) }), nil
}

func (s *Service) CreateReview(ctx context.Context, userID, courseID uuid.UUID, rating int16, body string) (Review, error) {
	review := Review{ID: newID(), Rating: rating, Body: body, CreatedAt: s.now()}
	err := s.inTx(ctx, func(q *store.Queries) error {
		// The lock lets reviews of one course take turns, so that the average counts all of them.
		courses, err := q.LockCourses(ctx, []uuid.UUID{courseID})
		if err != nil {
			return err
		}
		if len(courses) == 0 || courses[0].Status == "draft" {
			return problem.New(problem.NotFound)
		}
		owned, err := q.OwnsAny(ctx, store.OwnsAnyParams{UserID: userID, CourseIds: []uuid.UUID{courseID}})
		if err != nil {
			return err
		}
		if !owned {
			return &problem.Error{Code: problem.Forbidden, Detail: "Only learners who own this course can review it."}
		}
		added, err := q.CreateReview(ctx, store.CreateReviewParams{
			ID: review.ID, UserID: userID, CourseID: courseID, Rating: rating, Body: body, CreatedAt: review.CreatedAt})
		if err != nil {
			return err
		}
		if added == 0 {
			return problem.New(problem.AlreadyReviewed)
		}
		author, err := q.UserByID(ctx, userID)
		if err != nil {
			return err
		}
		review.AuthorName = author.DisplayName
		return q.UpdateRating(ctx, courseID)
	})
	return review, err
}
