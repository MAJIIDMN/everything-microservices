// Package api is the HTTP side of learning: the library, progress and reviews.
package api

import (
	"net/http"

	"github.com/MAJIIDMN/everything-microservices/internal/httpapi"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/learning/domain"

	"github.com/MAJIIDMN/everything-microservices/internal/auth"
)

type api struct {
	service *domain.Service
}

// Routes lists what this module answers.
func Routes(service *domain.Service, callers httpapi.Callers) httpapi.Routes {
	a := &api{service: service}
	reading := httpapi.NewGate(6) // a course may have 8 MiB of text
	return httpapi.Routes{
		"GET /v1/courses/{course_id}/reviews":                           a.reviews,
		"POST /v1/courses/{course_id}/reviews":                          callers.SignedIn(a.createReview),
		"GET /v1/library":                                               callers.SignedIn(a.library),
		"GET /v1/library/{course_id}":                                   callers.SignedIn(reading.Let(a.ownedCourse)),
		"PUT /v1/library/{course_id}/lessons/{lesson_id}/completion":    callers.SignedIn(a.completeLesson),
		"DELETE /v1/library/{course_id}/lessons/{lesson_id}/completion": callers.SignedIn(a.reopenLesson),
	}
}

func (a *api) library(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	q, err := httpapi.ReadQuery(r)
	if err != nil {
		return err
	}
	query := q.Page()
	if err := q.Check(); err != nil {
		return err
	}
	library, err := a.service.Library(r.Context(), caller.UserID, query)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusOK, library)
}

func (a *api) ownedCourse(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	courseID, err := httpapi.PathID(r, "course_id")
	if err != nil {
		return err
	}
	course, err := a.service.OwnedCourse(r.Context(), caller.UserID, courseID)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusOK, course)
}

func (a *api) completeLesson(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	return a.setCompleted(w, r, caller, true)
}

func (a *api) reopenLesson(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	return a.setCompleted(w, r, caller, false)
}

func (a *api) setCompleted(w http.ResponseWriter, r *http.Request, caller auth.Identity, completed bool) error {
	courseID, err := httpapi.PathID(r, "course_id")
	if err != nil {
		return err
	}
	lessonID, err := httpapi.PathID(r, "lesson_id")
	if err != nil {
		return err
	}
	progress, err := a.service.SetCompleted(r.Context(), caller.UserID, courseID, lessonID, completed)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusOK, progress)
}

func (a *api) reviews(w http.ResponseWriter, r *http.Request) error {
	courseID, err := httpapi.PathID(r, "course_id")
	if err != nil {
		return err
	}
	q, err := httpapi.ReadQuery(r)
	if err != nil {
		return err
	}
	query := q.Page()
	if err := q.Check(); err != nil {
		return err
	}
	reviews, err := a.service.Reviews(r.Context(), courseID, query)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusOK, reviews)
}

func (a *api) createReview(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	courseID, err := httpapi.PathID(r, "course_id")
	if err != nil {
		return err
	}
	in, err := httpapi.ReadBody(w, r, httpapi.SmallBody)
	if err != nil {
		return err
	}
	rating, body := in.Integer("rating", 1, 5), in.Text("body", 1, 2000)
	if err := in.Check(); err != nil {
		return err
	}
	review, err := a.service.CreateReview(r.Context(), caller, courseID, int16(rating), body)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusCreated, review)
}
