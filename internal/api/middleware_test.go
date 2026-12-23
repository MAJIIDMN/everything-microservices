package api

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MAJIIDMN/everything-microservices/internal/logging"
)

func TestAnUnexpectedErrorHidesItsCause(t *testing.T) {
	var logs bytes.Buffer
	app := &API{Log: logging.New(&logs)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /fails", func(w http.ResponseWriter, r *http.Request) {
		app.writeError(w, r, errors.New("secret detail"))
	})
	mux.HandleFunc("GET /panics", func(http.ResponseWriter, *http.Request) {
		panic("secret detail")
	})
	for _, path := range []string{"/fails", "/panics"} {
		logs.Reset()
		answer := httptest.NewRecorder()
		app.middleware(mux).ServeHTTP(answer, httptest.NewRequest("GET", path, nil))
		id := answer.Header().Get("X-Request-Id")
		body := answer.Body.String()
		if answer.Code != 500 || !strings.Contains(body, "internal_error") || !strings.Contains(body, id) {
			t.Errorf("%s: got %d %s", path, answer.Code, body)
		}
		if strings.Contains(body, "secret detail") {
			t.Errorf("%s: the answer shows the cause: %s", path, body)
		}
		if !strings.Contains(logs.String(), "secret detail") || !strings.Contains(logs.String(), id) {
			t.Errorf("%s: the log lacks the cause or the request id: %s", path, logs.String())
		}
	}
}
