package httpapi

import (
	"io"
	"net/http/httptest"
	"testing"

	"github.com/MAJIIDMN/everything-microservices/internal/logging"
)

// Answers hold tokens, names and orders. No cache may keep them, and no browser may guess that
// one of them is a page.
func TestNoAnswerIsStoredOrGuessedAt(t *testing.T) {
	server := &Server{Log: logging.New(io.Discard), Routes: HealthRoutes(nil)}
	for _, path := range []string{"/healthz", "/nowhere"} {
		answer := httptest.NewRecorder()
		server.Handler().ServeHTTP(answer, httptest.NewRequest("GET", path, nil))
		for name, want := range map[string]string{"X-Content-Type-Options": "nosniff", "Cache-Control": "no-store"} {
			if got := answer.Header().Get(name); got != want {
				t.Errorf("%s: %s is %q, want %q", path, name, got, want)
			}
		}
	}
}

// "<" would become "\u003c" and six times as long.
func TestAnAnswerIsNotLongerThanItsText(t *testing.T) {
	answer := httptest.NewRecorder()
	if err := Reply(answer, 200, "<&>"); err != nil {
		t.Fatal(err)
	}
	if got := answer.Body.String(); got != "\"<&>\"\n" {
		t.Errorf("got %q", got)
	}
}
