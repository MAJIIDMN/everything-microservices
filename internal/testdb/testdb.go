// Package testdb creates a database for the tests of one package.
package testdb

import (
	"context"
	"fmt"
	"net/url"
	"os"

	"github.com/jackc/pgx/v5"
)

// Variable names the PostgreSQL server for the tests. Without it they are skipped.
const Variable = "MARKET_TEST_DATABASE_URL"

// Create returns the URL of a new, empty database and a function that drops it. The URL is empty
// when no server is configured. The process id in the name lets packages run side by side, the number is for more databases in one.
func Create(ctx context.Context, number int) (databaseURL string, drop func(), err error) {
	server := os.Getenv(Variable)
	if server == "" {
		return "", func() {}, nil
	}
	admin, err := pgx.Connect(ctx, server)
	if err != nil {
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
