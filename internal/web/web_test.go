package web_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/MAJIIDMN/everything-microservices/internal/web"
)

var build = fstest.MapFS{
	"index.html":        {Data: []byte("<title>shop</title>")},
	"theme.js":          {Data: []byte("theme()")},
	"assets/app-1a2.js": {Data: []byte("app()")},
}

func get(t *testing.T, method, target string) *http.Response {
	t.Helper()
	api := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "api") })
	answer := httptest.NewRecorder()
	web.Handler(build, api).ServeHTTP(answer, httptest.NewRequest(method, target, nil))
	return answer.Result()
}

func TestWhoAnswersAPath(t *testing.T) {
	const page = "<title>shop</title>"
	for _, test := range []struct {
		method, path string
		status       int
		body         string
	}{
		{"GET", "/", 200, page},
		{"GET", "/courses/go-basics-1a2b3c4d", 200, page}, // the frontend knows this path
		{"GET", "/theme.js", 200, "theme()"},
		{"GET", "/assets/app-1a2.js", 200, "app()"},
		{"GET", "/assets/app-old.js", 404, ""}, // not the page: a browser would run it as a script
		{"GET", "/assets", 404, ""},
		{"GET", "/assets/", 404, ""},    // no list of the files
		{"GET", "/index.html", 301, ""}, // to "/"
		{"POST", "/", 405, ""},
		{"GET", "/v1/courses", 200, "api"},
		{"POST", "/v1/orders", 200, "api"},
		{"GET", "/v1", 200, "api"},
		{"GET", "/healthz", 200, "api"},
		{"GET", "/readyz", 200, "api"},
		{"GET", "/openapi.yaml", 200, "api"},
	} {
		answer := get(t, test.method, test.path)
		body, _ := io.ReadAll(answer.Body)
		if answer.StatusCode != test.status || test.body != "" && string(body) != test.body {
			t.Errorf("%s %s: got %d %q", test.method, test.path, answer.StatusCode, body)
		}
	}
}

func TestPagesCarryTheSecurityHeaders(t *testing.T) {
	answer := get(t, "GET", "/cart")
	policy := answer.Header.Get("Content-Security-Policy")
	for _, rule := range []string{"default-src 'none'", "script-src 'self'", "frame-ancestors 'none'"} {
		if !strings.Contains(policy, rule) {
			t.Errorf("no %q in %q", rule, policy)
		}
	}
	if strings.Contains(policy, "unsafe") {
		t.Errorf("the policy allows inline code: %q", policy)
	}
	if answer.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Error("the browser may guess content types")
	}
}

func TestOnlyFilesWithAHashAreCachedForever(t *testing.T) {
	for path, want := range map[string]string{
		"/":                  "no-cache",
		"/courses":           "no-cache",
		"/theme.js":          "no-cache",
		"/assets/app-1a2.js": "public, max-age=31536000, immutable",
		"/assets/app-old.js": "",
	} {
		if got := get(t, "GET", path).Header.Get("Cache-Control"); got != want {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
	}
}
