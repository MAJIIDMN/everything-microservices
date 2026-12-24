// Package httpapi is what the HTTP layers of all modules share: reading and checking requests,
// finding out who is calling, and writing answers that follow contracts/openapi.yaml.
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"
)

// A request that waits longer than this, for example for a database connection, answers 503.
const defaultTimeout = 10 * time.Second

// Routes connects methods and paths, such as "GET /v1/cart", with their handlers.
type Routes map[string]HandlerFunc

// HandlerFunc is an http.HandlerFunc that may fail. The server turns the error into an answer,
// so no handler has to write one itself.
type HandlerFunc func(w http.ResponseWriter, r *http.Request) error

// Server answers the requests for all routes.
type Server struct {
	Routes  Routes
	Log     *slog.Logger
	Timeout time.Duration // of one request, 10 seconds when it is 0
	Gateway string        // the address of the proxy in front, "" without one
}

// Handler returns the server as one http.Handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	for pattern, handle := range s.Routes {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if err := handle(w, r); err != nil {
				s.writeError(w, r, err)
			}
		})
	}
	return s.middleware(mux)
}

// Reply writes an answer in JSON.
func Reply(w http.ResponseWriter, status int, body any) error {
	var content bytes.Buffer
	encoder := json.NewEncoder(&content)
	encoder.SetEscapeHTML(false) // no answer is a page, and "\u003c" is six times as long as "<"
	if err := encoder.Encode(body); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(content.Bytes()) // it fails only when the client is gone
	return nil
}

var errNotReady = errors.New("not ready")

// HealthRoutes are the two answers that every program has: /healthz while the process runs, and
// /readyz while ready returns nil.
func HealthRoutes(ready func(ctx context.Context) error) Routes {
	ok := map[string]string{"status": "ok"}
	return Routes{
		"GET /healthz": func(w http.ResponseWriter, _ *http.Request) error { return Reply(w, http.StatusOK, ok) },
		"GET /readyz": func(w http.ResponseWriter, r *http.Request) error {
			if err := ready(r.Context()); err != nil {
				return errors.Join(errNotReady, err)
			}
			return Reply(w, http.StatusOK, ok)
		},
	}
}
