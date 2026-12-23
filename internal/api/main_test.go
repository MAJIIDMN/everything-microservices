package api_test

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MAJIIDMN/everything-microservices/internal/api"
	"github.com/MAJIIDMN/everything-microservices/internal/auth"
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
	if url != "" {
		if err := store.Migrate(context.Background(), url); err != nil {
			drop()
			fmt.Fprintln(os.Stderr, "migrations:", err)
			os.Exit(1)
		}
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
	return newAPI(pool).Handler()
}

func newAPI(pool *pgxpool.Pool) *api.API {
	return &api.API{
		Service: service.New(pool, service.Options{}),
		Tokens:  auth.Tokens{Secret: []byte(tokenSecret), Now: time.Now},
		Log:     slog.New(slog.DiscardHandler),
	}
}
