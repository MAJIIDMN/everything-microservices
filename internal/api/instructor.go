package api

import (
	"math"
	"net/http"

	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/service"
)

// A course may have 100 lessons of 50,000 characters, with up to 4 bytes each.
const courseBody = 32 << 20

func (a *API) ownCourses(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	q, err := readQuery(r)
	if err != nil {
		return err
	}
	page := q.page()
	if err := q.check(); err != nil {
		return err
	}
	courses, err := a.Service.OwnCourses(r.Context(), caller.UserID, page)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, courses)
}

func (a *API) createCourse(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	in, err := readBody(w, r, courseBody)
	if err != nil {
		return err
	}
	content := courseContent(in)
	if err := in.check(); err != nil {
		return err
	}
	ctx, cancel := a.afterUpload(r)
	defer cancel()
	course, err := a.Service.CreateCourse(ctx, caller.UserID, content)
	if err != nil {
		return err
	}
	return reply(w, http.StatusCreated, course)
}

func (a *API) ownCourse(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	id, err := pathID(r, "course_id")
	if err != nil {
		return err
	}
	course, err := a.Service.OwnCourse(r.Context(), caller.UserID, id)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, course)
}

func (a *API) updateCourse(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	id, err := pathID(r, "course_id")
	if err != nil {
		return err
	}
	in, err := readBody(w, r, courseBody)
	if err != nil {
		return err
	}
	content := courseContent(in)
	version := in.integer("version", -noLimit, noLimit)
	if err := in.check(); err != nil {
		return err
	}
	ctx, cancel := a.afterUpload(r)
	defer cancel()
	course, err := a.Service.UpdateCourse(ctx, caller.UserID, id, version, content)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, course)
}

func (a *API) publishCourse(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	id, err := pathID(r, "course_id")
	if err != nil {
		return err
	}
	course, err := a.Service.PublishCourse(r.Context(), caller.UserID, id)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, course)
}

func (a *API) withdrawCourse(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	id, err := pathID(r, "course_id")
	if err != nil {
		return err
	}
	course, err := a.Service.WithdrawCourse(r.Context(), caller.UserID, id)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, course)
}

func courseContent(in *input) service.CourseContent {
	content := service.CourseContent{
		Title:       in.text("title", 1, 120),
		Summary:     in.text("summary", 1, 300),
		Description: in.text("description", 1, 20_000),
		Category:    in.text("category", 0, noLimit),
		Level:       in.oneOf("level", "beginner", "intermediate", "advanced"),
		PriceMinor:  int32(in.integer("price_minor", 0, 100_000)),
	}
	for _, lesson := range in.list("lessons", 100) {
		content.Lessons = append(content.Lessons, service.LessonContent{
			ID:        lesson.optionalID("id"),
			Title:     lesson.text("title", 1, 120),
			Body:      lesson.text("body", 1, 50_000),
			DurationS: int32(lesson.integer("duration_s", 0, math.MaxInt32)),
		})
	}
	return content
}
