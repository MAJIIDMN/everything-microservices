package cutover

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func core(t *testing.T, status int) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			t.Errorf("asked for %s", r.URL.Path)
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(server.Close)
	return strings.TrimPrefix(server.URL, "http://")
}

func TestOnlyCoresThatAnswerAreListed(t *testing.T) {
	works, broken, gone := core(t, 200), core(t, 503), "127.0.0.1:1"
	file := filepath.Join(t.TempDir(), "cores.yaml")
	if err := listCores(file, healthy(t.Context(), []string{gone, works, broken})); err != nil {
		t.Fatal(err)
	}
	list, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(list), "url:") != 1 || !strings.Contains(string(list), "url: http://"+works+"\n") {
		t.Errorf("want only %s in\n%s", works, list)
	}
	before, _ := os.Stat(file)
	if err := listCores(file, []string{works}); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.Stat(file); !os.SameFile(before, after) {
		t.Error("the gateway has to read the same list again")
	}
	if err := listCores(file, healthy(t.Context(), []string{gone, broken})); err == nil {
		t.Error("nobody hears that no core answers")
	}
	if after, _ := os.Stat(file); !os.SameFile(before, after) {
		t.Error("the last list is gone")
	}
}
