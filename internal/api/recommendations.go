package api

import (
	"net/http"

	"github.com/google/uuid"
)

func (a *API) recommendations(w http.ResponseWriter, r *http.Request) error {
	q, err := readQuery(r)
	if err != nil {
		return err
	}
	courseID, limit := q.id("course_id"), 6
	if wanted := q.integer("limit", 1, 12); wanted != nil {
		limit = int(*wanted)
	}
	if err := q.check(); err != nil {
		return err
	}
	var userID *uuid.UUID
	if caller, ok := a.caller(r); ok { // guests are welcome
		userID = &caller.UserID
	}
	recommendations, err := a.Service.Recommend(r.Context(), userID, courseID, limit)
	if err != nil {
		return err
	}
	return reply(w, http.StatusOK, recommendations)
}
