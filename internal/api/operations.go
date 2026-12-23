package api

import "net/http"

var statusOK = map[string]string{"status": "ok"}

func (a *API) health(w http.ResponseWriter, _ *http.Request) error {
	return reply(w, http.StatusOK, statusOK)
}

func (a *API) ready(w http.ResponseWriter, r *http.Request) error {
	if err := a.Service.Ready(r.Context()); err != nil {
		return err
	}
	return reply(w, http.StatusOK, statusOK)
}
