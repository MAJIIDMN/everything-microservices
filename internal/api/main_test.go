package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MAJIIDMN/everything-microservices/internal/api"
	"github.com/MAJIIDMN/everything-microservices/internal/service"
	"github.com/MAJIIDMN/everything-microservices/internal/store"
	"github.com/MAJIIDMN/everything-microservices/internal/testdb"
)

// databaseURL is the database of this test run, or "" when there is no PostgreSQL.
var databaseURL string

func TestMain(m *testing.M) {
	url, drop, err := testdb.Create(context.Background())
	if err != nil {
		fmt.Fprintln(os.Stderr, "test database:", err)
		os.Exit(1)
	}
	databaseURL = url
	code := m.Run()
	drop()
	if err := uncheckedAnswers(); code == 0 && err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	os.Exit(code)
}

func openPool(t *testing.T, url string, size int32) *pgxpool.Pool {
	t.Helper()
	pool, err := store.Open(url, size)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func needsPostgres(t *testing.T) {
	t.Helper()
	if databaseURL == "" {
		t.Skip("needs PostgreSQL, see `make test-pg`")
	}
}

// offline is an application whose database does not answer.
func offline(t *testing.T) http.Handler {
	t.Helper()
	pool := openPool(t, "postgres://nobody@127.0.0.1:1/none", 2)
	app := &api.API{Service: service.New(pool), Log: slog.New(slog.DiscardHandler)}
	return app.Handler()
}

// response is an answer of the application with its decoded body.
type response struct {
	*httptest.ResponseRecorder
	JSON map[string]any
}

// call sends a request and checks the answer against the contract.
func call(t *testing.T, app http.Handler, method, target string) response {
	t.Helper()
	recorder := httptest.NewRecorder()
	app.ServeHTTP(recorder, httptest.NewRequest(method, target, nil))
	if err := served.check(method, strings.Split(target, "?")[0], recorder); err != nil {
		t.Errorf("contract: %v", err)
	}
	answer := response{ResponseRecorder: recorder}
	if recorder.Body.Len() > 0 {
		if err := json.NewDecoder(bytes.NewReader(recorder.Body.Bytes())).Decode(&answer.JSON); err != nil {
			t.Fatalf("%s %s: body is not JSON: %v", method, target, err)
		}
	}
	return answer
}

// wantProblem checks the status and the code of an error.
func (r response) wantProblem(t *testing.T, status int, code string) {
	t.Helper()
	if r.Code != status || r.JSON["code"] != code {
		t.Errorf("got %d %v, want %d %s: %s", r.Code, r.JSON["code"], status, code, r.Body)
	}
}
