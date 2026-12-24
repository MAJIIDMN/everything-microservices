// Package api is the HTTP side of recommendations.
package api

import (
	"net/http"

	"github.com/MAJIIDMN/everything-microservices/internal/httpapi"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/recommendations/domain"

	"github.com/google/uuid"
)

type api struct {
	service *domain.Service
	callers httpapi.Callers
}

// Routes lists what this module answers.
func Routes(service *domain.Service, callers httpapi.Callers) httpapi.Routes {
	a := &api{service: service, callers: callers}
	return httpapi.Routes{
		"GET /v1/recommendations": a.recommendations,
	}
}

func (a *api) recommendations(w http.ResponseWriter, r *http.Request) error {
	q, err := httpapi.ReadQuery(r)
	if err != nil {
		return err
	}
	courseID, limit := q.ID("course_id"), 6
	if wanted := q.Integer("limit", 1, 12); wanted != nil {
		limit = int(*wanted)
	}
	if err := q.Check(); err != nil {
		return err
	}
	var userID *uuid.UUID
	if caller, ok := a.callers.Caller(r); ok { // guests are welcome
		userID = &caller.UserID
	}
	recommendations, err := a.service.Recommend(r.Context(), userID, courseID, limit)
	if err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusOK, recommendations)
}
