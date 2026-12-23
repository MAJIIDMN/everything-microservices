package api

import (
	"net/http"

	"github.com/MAJIIDMN/everything-microservices/internal/service"
)

func (a *API) categories(w http.ResponseWriter, r *http.Request) error {
	categories, err := a.Service.Categories(r.Context())
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, map[string]any{"items": categories})
}

func (a *API) courses(w http.ResponseWriter, r *http.Request) error {
	q, err := readQuery(r)
	if err != nil {
		return err
	}
	query := service.CourseQuery{
		Search:    q.text("q", 1, 100),
		Category:  q.text("category", 0, noLimit),
		Level:     q.oneOf("level", "beginner", "intermediate", "advanced"),
		MaxPrice:  q.integer("max_price_minor", 0, noLimit),
		Sort:      "newest",
		PageQuery: q.page(),
	}
	if sort := q.oneOf("sort", "relevance", "newest", "rating", "price_asc", "price_desc"); sort != nil {
		query.Sort = *sort
	}
	if err := q.check(); err != nil {
		return err
	}
	page, err := a.Service.Courses(r.Context(), query)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, page)
}

func (a *API) course(w http.ResponseWriter, r *http.Request) error {
	slug := r.PathValue("slug")
	if !isText(slug) {
		return invalid("slug", "invalid_format")
	}
	course, err := a.Service.Course(r.Context(), slug)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, course)
}
