package domain

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	catalog "github.com/MAJIIDMN/everything-microservices/internal/modules/catalog/public"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/learning/public"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/learning/store"
	"github.com/MAJIIDMN/everything-microservices/internal/page"
	"github.com/MAJIIDMN/everything-microservices/internal/problem"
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

func (s *Service) Library(ctx context.Context, userID uuid.UUID, query page.Query) (page.Page[LibraryItem], error) {
	last, err := page.DecodeCursor(query.Cursor, "library")
	if err != nil {
		return page.Page[LibraryItem]{}, err
	}
	params := store.LibraryParams{UserID: userID, RowLimit: query.Rows()}
	if params.AfterValue, err = last.Time(); err != nil {
		return page.Page[LibraryItem]{}, err
	}
	if last != nil {
		params.AfterID = &last.ID
	}
	rows, err := s.queries.Library(ctx, params)
	if err != nil {
		return page.Page[LibraryItem]{}, err
	}
	items, err := s.libraryItems(ctx, userID, rows)
	if err != nil {
		return page.Page[LibraryItem]{}, err
	}
	return page.New(query, items,
		func(item LibraryItem) LibraryItem { return item },
		func(item LibraryItem) string {
			return page.EncodeCursor("library", item.GrantedAt.Format(time.RFC3339Nano), item.CourseID)
		}), nil
}

// libraryItems adds the titles and the lessons, which catalog knows, and the progress.
func (s *Service) libraryItems(ctx context.Context, userID uuid.UUID, rows []store.LibraryRow) ([]LibraryItem, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	ids := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		ids[i] = row.CourseID
	}
	courses, err := s.catalog.Courses(ctx, ids)
	if err != nil {
		return nil, err
	}
	lessons, err := s.catalog.LessonIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	var allLessons []uuid.UUID
	for _, ofCourse := range lessons {
		allLessons = append(allLessons, ofCourse...)
	}
	completed, err := s.completed(ctx, userID, allLessons)
	if err != nil {
		return nil, err
	}
	var items []LibraryItem
	for _, row := range rows {
		i := slices.IndexFunc(courses, func(course catalog.Course) bool { return course.ID == row.CourseID })
		if i < 0 {
			return nil, fmt.Errorf("catalog does not know course %s", row.CourseID)
		}
		items = append(items, LibraryItem{row.CourseID, courses[i].Slug, courses[i].Title,
			countProgress(lessons[row.CourseID], completed), row.GrantedAt})
	}
	return items, nil
}

// completed returns those of the lessons that the learner has done. A map, because a page of the library
// asks for each lesson of up to 50 courses.
func (s *Service) completed(ctx context.Context, userID uuid.UUID, lessons []uuid.UUID) (map[uuid.UUID]bool, error) {
	ids, err := s.queries.CompletedLessons(ctx, store.CompletedLessonsParams{UserID: userID, LessonIds: lessons})
	done := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		done[id] = true
	}
	return done, err
}

func countProgress(lessons []uuid.UUID, done map[uuid.UUID]bool) Progress {
	progress := Progress{TotalLessons: int64(len(lessons))}
	for _, id := range lessons {
		if done[id] {
			progress.CompletedLessons++
		}
	}
	return progress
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
	if err := requireOwned(ctx, s.queries, userID, courseID); err != nil {
		return course, err
	}
	courses, err := s.catalog.Courses(ctx, []uuid.UUID{courseID})
	if err != nil {
		return course, err
	}
	if len(courses) == 0 {
		return course, fmt.Errorf("catalog does not know course %s", courseID)
	}
	course.Title = courses[0].Title
	lessons, err := s.catalog.Lessons(ctx, courseID)
	if err != nil {
		return course, err
	}
	ids := make([]uuid.UUID, len(lessons))
	for i, lesson := range lessons {
		ids[i] = lesson.ID
	}
	completed, err := s.completed(ctx, userID, ids)
	if err != nil {
		return course, err
	}
	for _, lesson := range lessons {
		course.Lessons = append(course.Lessons, OwnedLesson{
			ID:        lesson.ID,
			Position:  lesson.Position,
			Title:     lesson.Title,
			DurationS: lesson.DurationS,
			Body:      lesson.Body,
			Completed: completed[lesson.ID],
		})
	}
	course.Progress = countProgress(ids, completed)
	reviews, err := s.queries.OwnReview(ctx, store.OwnReviewParams{UserID: userID, CourseID: courseID})
	for _, review := range reviews {
		course.OwnReview = &Review{review.ID, review.AuthorName, review.Rating, review.Body, review.CreatedAt}
	}
	return course, err
}

// SetCompleted marks a lesson as done or as open again. Repeating it changes nothing.
func (s *Service) SetCompleted(ctx context.Context, userID, courseID, lessonID uuid.UUID, completed bool) (Progress, error) {
	if err := requireOwned(ctx, s.queries, userID, courseID); err != nil {
		return Progress{}, err
	}
	lessons, err := s.catalog.LessonIDs(ctx, []uuid.UUID{courseID})
	if err != nil {
		return Progress{}, err
	}
	if !slices.Contains(lessons[courseID], lessonID) {
		return Progress{}, problem.New(problem.NotFound)
	}
	if completed {
		err = s.queries.CompleteLesson(ctx, store.CompleteLessonParams{UserID: userID, LessonID: lessonID, CompletedAt: s.module.Now()})
	} else {
		err = s.queries.ReopenLesson(ctx, store.ReopenLessonParams{UserID: userID, LessonID: lessonID})
	}
	if err != nil {
		return Progress{}, err
	}
	done, err := s.completed(ctx, userID, lessons[courseID])
	return countProgress(lessons[courseID], done), err
}

func (s *Service) Reviews(ctx context.Context, courseID uuid.UUID, query page.Query) (page.Page[Review], error) {
	before, err := query.BeforeID()
	if err != nil {
		return page.Page[Review]{}, err
	}
	courses, err := s.catalog.Courses(ctx, []uuid.UUID{courseID})
	if err != nil {
		return page.Page[Review]{}, err
	}
	if len(courses) == 0 || !courses[0].ForSale() {
		return page.Page[Review]{}, problem.New(problem.NotFound)
	}
	rows, err := s.queries.Reviews(ctx, store.ReviewsParams{CourseID: courseID, Before: before, RowLimit: query.Rows()})
	if err != nil {
		return page.Page[Review]{}, err
	}
	return page.New(query, rows,
		func(row store.ReviewsRow) Review {
			return Review{row.ID, row.AuthorName, row.Rating, row.Body, row.CreatedAt}
		},
		func(row store.ReviewsRow) string { return page.IDCursor(row.ID) }), nil
}

func (s *Service) CreateReview(ctx context.Context, author auth.Identity, courseID uuid.UUID, rating int16, body string) (Review, error) {
	courses, err := s.catalog.Courses(ctx, []uuid.UUID{courseID})
	if err != nil {
		return Review{}, err
	}
	if len(courses) == 0 || courses[0].Status == "draft" {
		return Review{}, problem.New(problem.NotFound)
	}
	review := Review{ID: messaging.NewID(), AuthorName: author.Name, Rating: rating, Body: body, CreatedAt: s.module.Now()}
	err = s.inTx(ctx, func(tx *messaging.Tx, q *store.Queries) error {
		if err := q.LockReviews(ctx, courseID); err != nil {
			return err
		}
		owned, err := q.OwnsAny(ctx, store.OwnsAnyParams{UserID: author.UserID, CourseIds: []uuid.UUID{courseID}})
		if err != nil {
			return err
		}
		if !owned {
			return &problem.Error{Code: problem.Forbidden, Detail: "Only learners who own this course can review it."}
		}
		added, err := q.CreateReview(ctx, store.CreateReviewParams{ID: review.ID, UserID: author.UserID,
			AuthorName: author.Name, CourseID: courseID, Rating: rating, Body: body, CreatedAt: review.CreatedAt})
		if err != nil {
			return err
		}
		if added == 0 {
			return problem.New(problem.AlreadyReviewed)
		}
		now, err := q.Rating(ctx, courseID)
		if err != nil {
			return err
		}
		return tx.Publish(ctx, public.ReviewPosted{CourseID: courseID, RatingAvg: now.Average, RatingCount: now.Count})
	})
	return review, err
}
