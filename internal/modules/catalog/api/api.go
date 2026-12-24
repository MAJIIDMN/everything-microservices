// Package api is the HTTP side of catalog: the public pages of courses, and writing them.
package api

import (
	"net/http"

	"github.com/MAJIIDMN/everything-microservices/internal/httpapi"

	"github.com/MAJIIDMN/everything-microservices/internal/modules/catalog/domain"
)

type api struct {
	service *domain.Service
}

// Routes lists what this module answers.
func Routes(service *domain.Service, callers httpapi.Callers) httpapi.Routes {
	a := &api{service: service}
	// A course has up to 8 MiB, and reading or writing one takes several times as much memory.
	writing, reading := httpapi.NewGate(2), httpapi.NewGate(3)
	return httpapi.Routes{
		"GET /v1/categories":     a.categories,
		"GET /v1/courses":        a.courses,
		"GET /v1/courses/{slug}": a.course,

		"GET /v1/instructor/courses":                       callers.Instructor(reading.Let(a.ownCourses)),
		"POST /v1/instructor/courses":                      callers.Instructor(writing.Let(a.createCourse)),
		"GET /v1/instructor/courses/{course_id}":           callers.Instructor(reading.Let(a.ownCourse)),
		"PUT /v1/instructor/courses/{course_id}":           callers.Instructor(writing.Let(a.updateCourse)),
		"POST /v1/instructor/courses/{course_id}/publish":  callers.Instructor(reading.Let(a.publishCourse)),
		"POST /v1/instructor/courses/{course_id}/withdraw": callers.Instructor(reading.Let(a.withdrawCourse)),
	}
}

func (a *api) categories(w http.ResponseWriter, r *http.Request) error {
	categories, err := a.service.Categories(r.Context())
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusOK, map[string]any{"items": categories})
}

func (a *api) courses(w http.ResponseWriter, r *http.Request) error {
	q, err := httpapi.ReadQuery(r)
	if err != nil {
		return err
	}
	query := domain.CourseQuery{
		Search:   q.Text("q", 1, 100),
		Category: q.Text("category", 0, httpapi.NoLimit),
		Level:    q.OneOf("level", "beginner", "intermediate", "advanced"),
		MaxPrice: q.Integer("max_price_minor", 0, httpapi.NoLimit),
		Sort:     "newest",
		Query:    q.Page(),
	}
	if sort := q.OneOf("sort", "relevance", "newest", "rating", "price_asc", "price_desc"); sort != nil {
		query.Sort = *sort
	}
	if err := q.Check(); err != nil {
		return err
	}
	page, err := a.service.List(r.Context(), query)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusOK, page)
}

func (a *api) course(w http.ResponseWriter, r *http.Request) error {
	slug := r.PathValue("slug")
	if !httpapi.IsText(slug) {
		return httpapi.Invalid("slug", "invalid_format")
	}
	course, err := a.service.Page(r.Context(), slug)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusOK, course)
}
