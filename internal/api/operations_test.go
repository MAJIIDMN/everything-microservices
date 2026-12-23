package api_test

import (
	"context"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/MAJIIDMN/everything-microservices/internal/api"
	"github.com/MAJIIDMN/everything-microservices/internal/service"
)

func TestHealthNeedsNoDatabase(t *testing.T) {
	answer := call(t, offline(t), "GET", "/healthz")
	if answer.Code != http.StatusOK || answer.JSON["status"] != "ok" {
		t.Errorf("got %d %s", answer.Code, answer.Body)
	}
}

func TestNotReadyWithoutADatabase(t *testing.T) {
	answer := call(t, offline(t), "GET", "/readyz")
	answer.wantProblem(t, 503, "service_unavailable")
	if got := answer.Header().Get("Content-Type"); got != "application/problem+json" {
		t.Errorf("content type %q", got)
	}
	if got := answer.Header().Get("Retry-After"); got != "5" {
		t.Errorf("Retry-After %q", got)
	}
}

func TestErrorsAreProblemDocumentsWithTheRequestID(t *testing.T) {
	answer := call(t, offline(t), "GET", "/nowhere")
	answer.wantProblem(t, 404, "not_found")
	if id := answer.Header().Get("X-Request-Id"); id == "" || answer.JSON["request_id"] != id {
		t.Errorf("header %q, body %v", id, answer.JSON["request_id"])
	}
}

func TestWrongMethodNamesTheRightOnes(t *testing.T) {
	answer := call(t, offline(t), "POST", "/healthz")
	answer.wantProblem(t, 405, "method_not_allowed")
	if got := answer.Header().Get("Allow"); got != "GET, HEAD" {
		t.Errorf("Allow %q", got)
	}
}

func TestReadyWithPostgreSQL(t *testing.T) {
	needsPostgres(t)
	app := &api.API{Service: service.New(openPool(t, databaseURL, 2)), Log: slog.New(slog.DiscardHandler)}
	if answer := call(t, app.Handler(), "GET", "/readyz"); answer.Code != http.StatusOK {
		t.Errorf("got %d %s", answer.Code, answer.Body)
	}
}

func TestAFullPoolAnswers503(t *testing.T) {
	needsPostgres(t)
	pool := openPool(t, databaseURL, 1)
	busy, err := pool.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Release()
	app := &api.API{Service: service.New(pool), Log: slog.New(slog.DiscardHandler), Timeout: 100 * time.Millisecond}
	call(t, app.Handler(), "GET", "/readyz").wantProblem(t, 503, "service_unavailable")
}
