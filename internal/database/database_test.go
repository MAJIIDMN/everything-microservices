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
