package api

import (
	"math"
	"net/http"

	"github.com/MAJIIDMN/everything-microservices/internal/httpapi"

	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/catalog/domain"
)

// Enough for 100 lessons of 50,000 letters. With 4 bytes for each character they would be 20 MiB, and
// a few of those at once are more memory than the process has, see docs/adr/0026-limits-per-client.md.
const courseBody = 8 << 20

func (a *api) ownCourses(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	q, err := httpapi.ReadQuery(r)
	if err != nil {
		return err
	}
	query := q.Page()
	if err := q.Check(); err != nil {
		return err
	}
	courses, err := a.service.OwnCourses(r.Context(), caller.UserID, query)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusOK, courses)
}

func (a *api) createCourse(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	in, err := httpapi.ReadBody(w, r, courseBody)
	if err != nil {
		return err
	}
	content := courseContent(in)
	if err := in.Check(); err != nil {
		return err
	}
	ctx, cancel := httpapi.AfterUpload(r)
	defer cancel()
	course, err := a.service.CreateCourse(ctx, caller.UserID, caller.Name, content)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusCreated, course)
}

func (a *api) ownCourse(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	id, err := httpapi.PathID(r, "course_id")
	if err != nil {
		return err
	}
	course, err := a.service.OwnCourse(r.Context(), caller.UserID, id)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusOK, course)
}

func (a *api) updateCourse(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	id, err := httpapi.PathID(r, "course_id")
	if err != nil {
		return err
	}
	in, err := httpapi.ReadBody(w, r, courseBody)
	if err != nil {
		return err
	}
	content := courseContent(in)
	version := in.Integer("version", -httpapi.NoLimit, httpapi.NoLimit)
	if err := in.Check(); err != nil {
		return err
	}
	ctx, cancel := httpapi.AfterUpload(r)
	defer cancel()
	course, err := a.service.UpdateCourse(ctx, caller.UserID, id, version, content)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusOK, course)
}

func (a *api) publishCourse(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	id, err := httpapi.PathID(r, "course_id")
	if err != nil {
		return err
	}
	course, err := a.service.PublishCourse(r.Context(), caller.UserID, id)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusOK, course)
}

func (a *api) withdrawCourse(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	id, err := httpapi.PathID(r, "course_id")
	if err != nil {
		return err
	}
	course, err := a.service.WithdrawCourse(r.Context(), caller.UserID, id)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusOK, course)
}

func courseContent(in *httpapi.Input) domain.CourseContent {
	content := domain.CourseContent{
		Title:       in.Text("title", 1, 120),
		Summary:     in.Text("summary", 1, 300),
		Description: in.Text("description", 1, 20_000),
		Category:    in.Text("category", 0, httpapi.NoLimit),
		Level:       in.OneOf("level", "beginner", "intermediate", "advanced"),
		PriceMinor:  int32(in.Integer("price_minor", 0, 100_000)),
	}
	for _, lesson := range in.List("lessons", 100) {
		content.Lessons = append(content.Lessons, domain.LessonContent{
			ID:        lesson.OptionalID("id"),
			Title:     lesson.Text("title", 1, 120),
			Body:      lesson.Text("body", 1, 50_000),
			DurationS: int32(lesson.Integer("duration_s", 0, math.MaxInt32)),
		})
	}
	return content
}
