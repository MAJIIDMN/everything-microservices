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

// databases holds the URLs of the databases that no test uses right now. That is how many tests
// run at the same time. Without a PostgreSQL there are none.
var databases = make(chan string, 4)

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	ctx := context.Background()
	for number := range cap(databases) {
		url, drop, err := testdb.Create(ctx, number)
		if err != nil {
			fmt.Fprintln(os.Stderr, "test database:", err)
			return 1
		}
		defer drop()
		if url == "" {
			break
		}
		if err := store.Migrate(ctx, url); err != nil {
			fmt.Fprintln(os.Stderr, "migrations:", err)
			return 1
		}
		databases <- url
	}
	hasDatabase = len(databases) > 0
	code := m.Run()
	if err := uncheckedAnswers(); code == 0 && err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	return code
}

var hasDatabase bool

// takeDatabase lets a test run next to others, with a database of its own.
func takeDatabase(t *testing.T) string {
	t.Helper()
	if !hasDatabase {
		t.Skip("needs PostgreSQL, see `make test-pg`")
	}
	t.Parallel()
	url := <-databases
	t.Cleanup(func() { databases <- url })
	return url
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

// offline is an application whose database does not answer.
func offline(t *testing.T) http.Handler {
	t.Helper()
	pool := openPool(t, "postgres://nobody@127.0.0.1:1/none", 2)
	return newAPI(pool).Handler()
}

func newAPI(pool *pgxpool.Pool) *api.API {
	return &api.API{
		Service: service.New(pool, service.Options{WebhookSecret: webhookSecret}),
		Tokens:  auth.Tokens{Secret: []byte(tokenSecret), Now: time.Now},
		Log:     slog.New(slog.DiscardHandler),
	}
}
