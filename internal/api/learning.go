package api

import (
	"net/http"

	"github.com/MAJIIDMN/everything-microservices/internal/auth"
)

func (a *API) library(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	q, err := readQuery(r)
	if err != nil {
		return err
	}
	page := q.page()
	if err := q.check(); err != nil {
		return err
	}
	library, err := a.Service.Library(r.Context(), caller.UserID, page)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, library)
}

func (a *API) ownedCourse(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	courseID, err := pathID(r, "course_id")
	if err != nil {
		return err
	}
	course, err := a.Service.OwnedCourse(r.Context(), caller.UserID, courseID)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, course)
}

func (a *API) completeLesson(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	return a.setCompleted(w, r, caller, true)
}

func (a *API) reopenLesson(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	return a.setCompleted(w, r, caller, false)
}

func (a *API) setCompleted(w http.ResponseWriter, r *http.Request, caller auth.Identity, completed bool) error {
	courseID, err := pathID(r, "course_id")
	if err != nil {
		return err
	}
	lessonID, err := pathID(r, "lesson_id")
	if err != nil {
		return err
	}
	progress, err := a.Service.SetCompleted(r.Context(), caller.UserID, courseID, lessonID, completed)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, progress)
}

func (a *API) reviews(w http.ResponseWriter, r *http.Request) error {
	courseID, err := pathID(r, "course_id")
	if err != nil {
		return err
	}
	q, err := readQuery(r)
	if err != nil {
		return err
	}
	page := q.page()
	if err := q.check(); err != nil {
		return err
	}
	reviews, err := a.Service.Reviews(r.Context(), courseID, page)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, reviews)
}

func (a *API) createReview(w http.ResponseWriter, r *http.Request, caller auth.Identity) error {
	courseID, err := pathID(r, "course_id")
	if err != nil {
		return err
	}
	in, err := readBody(w, r, smallBody)
	if err != nil {
		return err
	}
	rating, body := in.integer("rating", 1, 5), in.text("body", 1, 2000)
	if err := in.check(); err != nil {
		return err
	}
	review, err := a.Service.CreateReview(r.Context(), caller.UserID, courseID, int16(rating), body)
	if err != nil {
		return err
	}
	return reply(w, http.StatusCreated, review)
}
