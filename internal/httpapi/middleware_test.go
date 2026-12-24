package httpapi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/MAJIIDMN/everything-microservices/internal/logging"
	"github.com/MAJIIDMN/everything-microservices/internal/problem"
)

func TestAnUnexpectedErrorHidesItsCause(t *testing.T) {
	var logs bytes.Buffer
	app := &Server{Log: logging.New(&logs)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /fails", func(w http.ResponseWriter, r *http.Request) {
		app.writeError(w, r, errors.New("secret detail"))
	})
	mux.HandleFunc("GET /panics", func(http.ResponseWriter, *http.Request) {
		panic("secret detail")
	})
	mux.HandleFunc("GET /writes", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	mux.HandleFunc("GET /waits", func(w http.ResponseWriter, r *http.Request) { app.writeError(w, r, r.Context().Err()) })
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

	logs.Reset()
	app.middleware(mux).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/writes", nil))
	if !strings.Contains(logs.String(), `"status":200`) {
		t.Errorf("a wrong status in the log: %s", &logs)
	}

	logs.Reset()
	ctx, leave := context.WithCancel(context.Background())
	leave()
	app.middleware(mux).ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, "GET", "/waits", nil))
	if strings.Contains(logs.String(), "ERROR") {
		t.Errorf("a client that leaves is no fault: %s", &logs)
	}
}

// slowBody takes longer than the time limit of a request.
type slowBody struct{ text *strings.Reader }

func (b slowBody) Read(p []byte) (int, error) {
	time.Sleep(20 * time.Millisecond)
	return b.text.Read(p)
}

func TestASlowUploadStillHasTimeForTheDatabase(t *testing.T) {
	app := &Server{Log: logging.New(&bytes.Buffer{}), Timeout: 10 * time.Millisecond}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /upload", func(w http.ResponseWriter, r *http.Request) {
		if _, err := ReadBody(w, r, SmallBody); err != nil {
			t.Error(err)
		}
		ctx, cancel := AfterUpload(r)
		defer cancel()
		if r.Context().Err() == nil || ctx.Err() != nil {
			t.Errorf("got %v before and %v after", r.Context().Err(), ctx.Err())
		}
	})
	app.middleware(mux).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/upload", slowBody{strings.NewReader("{}")}))
}

func TestRetryAfterIsNeverTooEarly(t *testing.T) {
	answer := httptest.NewRecorder()
	writeProblem(answer, httptest.NewRequest("GET", "/", nil), &problem.Error{Code: problem.RateLimited, RetryAfter: 59100 * time.Millisecond})
	if got := answer.Header().Get("Retry-After"); got != "60" {
		t.Errorf("got %s", got)
	}
}

func TestOnlyTheGatewayNamesTheClient(t *testing.T) {
	const gateway = "10.0.0.2"
	for name, test := range map[string]struct {
		gateway, peer string
		header        []string
		want          string
	}{
		"through the gateway":       {gateway, "10.0.0.2:4000", []string{"203.0.113.7"}, "203.0.113.7"},
		"a client that made one up": {gateway, "10.0.0.2:4000", []string{"1.1.1.1, 203.0.113.7"}, "203.0.113.7"},
		"in a header of its own":    {gateway, "10.0.0.2:4000", []string{"1.1.1.1", "203.0.113.7"}, "203.0.113.7"},
		"IPv6":                      {gateway, "10.0.0.2:4000", []string{"2001:db8::7"}, "2001:db8::7"},
		"not through the gateway":   {gateway, "10.0.0.3:4000", []string{"203.0.113.7"}, "10.0.0.3"},
		"no gateway at all":         {"", "10.0.0.2:4000", []string{"203.0.113.7"}, "10.0.0.2"},
		"no header":                 {gateway, "10.0.0.2:4000", nil, "10.0.0.2"},
		"no address":                {gateway, "10.0.0.2:4000", []string{"unknown"}, "10.0.0.2"},
	} {
		got := ""
		mux := http.NewServeMux()
		mux.HandleFunc("GET /", func(_ http.ResponseWriter, r *http.Request) { got = ClientAddress(r) })
		server := &Server{Log: logging.New(io.Discard), Gateway: test.gateway}
		request := httptest.NewRequest("GET", "/", nil)
		request.RemoteAddr, request.Header["X-Forwarded-For"] = test.peer, test.header
		server.middleware(mux).ServeHTTP(httptest.NewRecorder(), request)
		if got != test.want {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
	}
}
