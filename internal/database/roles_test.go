package database_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/MAJIIDMN/everything-microservices/internal/database"
	"github.com/MAJIIDMN/everything-microservices/internal/testdb"
)

var modules = []string{"identity", "catalog", "ordering", "payments", "learning", "recommendations"}

// newDatabase returns the URL of an empty database that is dropped after the test.
func newDatabase(t *testing.T, number int) string {
	t.Helper()
	url, drop, err := testdb.Create(context.Background(), number)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(drop)
	if url == "" {
		t.Skip("needs PostgreSQL, see `make test-pg`")
	}
	return url
}

// readable returns the tables and views that a module can read, by asking for a row of each.
func readable(t *testing.T, url, module string) []string {
	t.Helper()
	ctx := context.Background()
	db, err := database.Open(url, module, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// The catalogue of PostgreSQL shows the names of all tables to everybody.
	rows, err := db.Query(ctx, `SELECT format('%I.%I', nspname, relname)
		FROM pg_class JOIN pg_namespace ON pg_namespace.oid = relnamespace
		WHERE relkind IN ('r', 'v') AND nspname NOT IN ('pg_catalog', 'information_schema') ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	var allowed []string
	for _, table := range tables {
		_, err := db.Exec(ctx, "SELECT FROM "+table+" LIMIT 1")
		var refused *pgconn.PgError
		switch {
		case err == nil:
			allowed = append(allowed, table)
		case !errors.As(err, &refused) || refused.Code != "42501": // insufficient_privilege
			t.Errorf("%s as %s: %v", table, module, err)
		}
	}
	return allowed
}

func TestAModuleReadsItsOwnTablesOnly(t *testing.T) {
	url := newDatabase(t, 0)
	if err := database.Migrate(context.Background(), url); err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"identity":        {"identity.rate_limit_hits", "identity.refresh_tokens", "identity.users"},
		"catalog":         {"catalog.categories", "catalog.course_cards", "catalog.courses", "catalog.inbox", "catalog.lessons", "catalog.outbox"},
		"ordering":        {"ordering.cart_items", "ordering.inbox", "ordering.order_lines", "ordering.orders", "ordering.outbox"},
		"payments":        {"payments.inbox", "payments.outbox", "payments.ownership", "payments.payments", "payments.provider_events"},
		"learning":        {"learning.enrolments", "learning.inbox", "learning.outbox", "learning.progress", "learning.refunded_payments", "learning.reviews"},
		"recommendations": {"recommendations.courses", "recommendations.inbox", "recommendations.purchases"},
	}
	for _, module := range modules {
		if got := readable(t, url, module); !slices.Equal(got, want[module]) {
			t.Errorf("%s reads %v, want %v", module, got, want[module])
		}
	}

	// A right that nobody planned shows up.
	owner, err := database.Open(url, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	_, err = owner.Exec(context.Background(), `GRANT USAGE ON SCHEMA catalog TO market_ordering;
		GRANT SELECT ON catalog.courses TO market_ordering`)
	if err != nil {
		t.Fatal(err)
	}
	if got := readable(t, url, "ordering"); !slices.Contains(got, "catalog.courses") {
		t.Errorf("the planted right was not found in %v", got)
	}
}
