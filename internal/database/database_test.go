package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/MAJIIDMN/everything-microservices/internal/database"
)

// A new connection costs PostgreSQL more than most queries. If each visitor who gives up took one along,
// a slow moment would make the next one slower.
func TestAConnectionOutlivesWhoGivesUp(t *testing.T) {
	db, err := database.Open(newDatabase(t, 5), "", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	connection := func() (pid int) {
		if err := db.QueryRow(t.Context(), "SELECT pg_backend_pid()").Scan(&pid); err != nil {
			t.Fatal(err)
		}
		return pid
	}
	before := connection()
	for _, query := range []string{"SELECT pg_sleep(0.03)", "SELECT pg_sleep(20)"} { // one that ends soon, and one that has to be stopped
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
		started := time.Now()
		_, err := db.Exec(ctx, query)
		cancel()
		if took := time.Since(started); took > 2*time.Second {
			t.Errorf("%s: gave up after %s, with %v", query, took, err)
		}
		if after := connection(); after != before {
			t.Errorf("%s: connection %d was replaced by %d", query, before, after)
			before = after
		}
	}
}

// PostgreSQL restarts while a request is between two queries.
func TestAConnectionThatClosedMeansUnavailable(t *testing.T) {
	db, err := database.Open(newDatabase(t, 6), "", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }() // or db.Close waits for it
	if err := tx.Conn().Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), "SELECT 1"); !database.Unavailable(err) {
		t.Errorf("%v would be an internal error", err)
	}
	if _, err := tx.Conn().Prepare(t.Context(), "", "SELECT 1"); !database.Unavailable(err) { // says it in another way
		t.Errorf("%v would be an internal error", err)
	}
}
