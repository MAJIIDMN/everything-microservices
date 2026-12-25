// Package testdb creates a database for the tests of one package.
package testdb

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Variable names the PostgreSQL server for the tests. Without it they are skipped.
const Variable = "MARKET_TEST_DATABASE_URL"

// roles makes the roles of the migrations, one test database after the other. They belong to the whole server.
// When many databases make them at the same moment, a connection can remember that a role does not exist.
// In the shop every server has one database, so there the migrations make them.
const roles = `DO $$
DECLARE
	role_name text;
BEGIN
	PERFORM pg_advisory_xact_lock(7201227);
	FOREACH role_name IN ARRAY ARRAY['identity', 'catalog', 'ordering', 'payments', 'learning', 'recommendations'] LOOP
		role_name := 'market_' || role_name;
		IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = role_name) THEN
			EXECUTE format('CREATE ROLE %I NOLOGIN', role_name);
		END IF;
	END LOOP;
END $$`

// Create returns the URL of a new, empty database and a function that drops it. The URL is empty
// when no server is configured. The process id in the name lets packages run side by side, and the
// number is for more databases in one of them.
func Create(ctx context.Context, number int) (databaseURL string, drop func(), err error) {
	server := os.Getenv(Variable)
	if server == "" {
		return "", func() {}, nil
	}
	admin, err := pgx.Connect(ctx, server)
	if err != nil {
		return "", nil, err
	}
	if _, err := admin.Exec(ctx, roles); err != nil {
		return "", nil, err
	}
	name := fmt.Sprintf("market_test_%d_%d", os.Getpid(), number)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		return "", nil, err
	}
	drop = func() {
		if _, err := admin.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			fmt.Fprintln(os.Stderr, "drop the test database:", err)
		}
		_ = admin.Close(ctx)
	}
	parsed, err := url.Parse(server)
	if err != nil {
		drop()
		return "", nil, err
	}
	parsed.Path = "/" + name
	return parsed.String(), drop, nil
}

// AllTables lets a test write "courses" for "catalog.courses", without naming the module.
func AllTables(databaseURL string) string {
	separator := "?"
	if strings.Contains(databaseURL, "?") {
		separator = "&"
	}
	return databaseURL + separator + "search_path=identity,catalog,ordering,payments,learning,recommendations,public"
}
