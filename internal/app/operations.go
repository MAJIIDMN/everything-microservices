package app

import (
	"net/http"

	"github.com/MAJIIDMN/everything-microservices/contracts"
	"github.com/MAJIIDMN/everything-microservices/internal/httpapi"
)

var statusOK = map[string]string{"status": "ok"}

func (a *App) health(w http.ResponseWriter, _ *http.Request) error {
	return httpapi.Reply(w, http.StatusOK, statusOK)
}

func (a *App) ready(w http.ResponseWriter, r *http.Request) error {
	if err := a.Ready(r.Context()); err != nil {
		return err
	}
	return httpapi.Reply(w, http.StatusOK, statusOK)
}

func (a *App) contract(w http.ResponseWriter, _ *http.Request) error {
	w.Header().Set("Content-Type", "application/yaml")
	_, _ = w.Write(contracts.OpenAPI)
	return nil
}
