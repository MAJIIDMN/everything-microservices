package app_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MAJIIDMN/everything-microservices/internal/app"
	"github.com/MAJIIDMN/everything-microservices/internal/database"
	"github.com/MAJIIDMN/everything-microservices/internal/testdb"
)

// databases holds the URLs of the databases that no test uses right now. That is how many tests
// run at the same time. Without a PostgreSQL there are none.
var databases = make(chan databaseSet, 8)

// databaseSet is a database for the core and one for each service.
type databaseSet struct{ core, payments, recommendations string }

// inService lets all tests run while payments and recommendations work in their services, see
// `make test-service`.
var inService = os.Getenv("MARKET_TEST_SERVICES") == "yes"

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	drop, err := createDatabases()
	defer drop()
	if err != nil {
		fmt.Fprintln(os.Stderr, "test databases:", err)
		return 1
	}
	hasDatabase = len(databases) > 0
	code := m.Run()
	if err := errors.Join(uncheckedAnswers(), unsentEvents()); code == 0 && err != nil {
		fmt.Fprintln(os.Stderr, err)
		code = 1
	}
	return code
}

// createDatabases fills databases, all of them at the same time.
func createDatabases() (drop func(), err error) {
	var mu sync.Mutex
	var drops []func()
	create := func(number int, migrate func(context.Context, string) error) (string, error) {
		url, drop, err := testdb.Create(context.Background(), number)
		if err != nil || url == "" {
			return "", err
		}
		mu.Lock()
		drops = append(drops, drop)
		mu.Unlock()
		return url, migrate(context.Background(), url)
	}
	errs := make([]error, cap(databases))
	var sets sync.WaitGroup
	for number := range errs {
		sets.Go(func() {
			core, inCore := create(3*number, database.Migrate)
			payments, inPayments := create(3*number+1, database.MigratePayments)
			recommendations, inRecommendations := create(3*number+2, database.MigrateRecommendations)
			if errs[number] = errors.Join(inCore, inPayments, inRecommendations); errs[number] == nil && core != "" {
				databases <- databaseSet{core, payments, recommendations}
			}
		})
	}
	sets.Wait()
	return func() {
		for _, drop := range drops {
			drop()
		}
	}, errors.Join(errs...)
}

var hasDatabase bool

// takeDatabase lets a test run next to others, with a database of its own.
func takeDatabase(t *testing.T) databaseSet {
	t.Helper()
	if !hasDatabase {
		t.Skip("needs PostgreSQL, see `make test-pg`")
	}
	t.Parallel()
	set := <-databases
	t.Cleanup(func() { databases <- set })
	return set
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
