package app_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MAJIIDMN/everything-microservices/internal/app"
	"github.com/MAJIIDMN/everything-microservices/internal/database"
	"github.com/MAJIIDMN/everything-microservices/internal/testdb"
)

// databases holds the URLs of the databases that no test uses right now. That is how many tests
// run at the same time. Without a PostgreSQL there are none.
var databases = make(chan string, 8)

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
		if err := database.Migrate(ctx, url); err != nil {
			fmt.Fprintln(os.Stderr, "migrations:", err)
			return 1
		}
		databases <- url
	}
	hasDatabase = len(databases) > 0
	code := m.Run()
	if err := errors.Join(uncheckedAnswers(), unsentEvents()); code == 0 && err != nil {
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
	pool, err := database.Open(testdb.AllTables(url), "", size)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// offline is an application whose database does not answer.
func offline(t *testing.T) http.Handler {
	t.Helper()
	return build(t, app.Options{DatabaseURL: "postgres://nobody@127.0.0.1:1/none", PoolSize: 2}).Handler()
}

// build puts an application together. Options that are empty get a value for tests.
func build(t *testing.T, options app.Options) *app.App {
	t.Helper()
	options.TokenSecret, options.WebhookSecret = tokenSecret, webhookSecret
	options.BrokerURL = cmp.Or(options.BrokerURL, "nats://127.0.0.1:1")
	if options.Log == nil {
		options.Log = slog.New(slog.DiscardHandler)
	}
	built, err := app.New(options)
	if err != nil {
		t.Fatal(err)
	}
	built.Bus.Retry, built.Bus.AckWait = time.Millisecond, time.Second
	t.Cleanup(built.Close)
	return built
}
