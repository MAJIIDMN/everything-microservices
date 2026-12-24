package app

import (
	"net/http"

	"github.com/MAJIIDMN/everything-microservices/contracts"
)

func (a *App) contract(w http.ResponseWriter, _ *http.Request) error {
	w.Header().Set("Content-Type", "application/yaml")
	_, _ = w.Write(contracts.OpenAPI)
	return nil
}
