package database_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/MAJIIDMN/everything-microservices/internal/database"
)

func TestExpandLeavesTheOldNamesAndTheRestRemovesThem(t *testing.T) {
	ctx := context.Background()
	url := newDatabase(t, 1)
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	oldNames := func() (count int) {
		t.Helper()
		err := conn.QueryRow(ctx, "SELECT count(*) FROM pg_views WHERE schemaname = 'public'").Scan(&count)
		if err != nil {
			t.Fatal(err)
		}
		return count
	}
	for range 2 { // repeating it changes nothing
		if err := database.Expand(ctx, url); err != nil {
			t.Fatal(err)
		}
		if got := oldNames(); got == 0 {
			t.Error("stage 1 does not find its tables any more")
		}
	}
	for range 2 {
		if err := database.Migrate(ctx, url); err != nil {
			t.Fatal(err)
		}
		if got := oldNames(); got != 0 {
			t.Errorf("%d old names are left", got)
		}
	}
}

func TestAMigrationWaitsForALockInShortTries(t *testing.T) {
	ctx := context.Background()
	url := newDatabase(t, 2)
	if err := database.Expand(ctx, url); err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "LOCK TABLE catalog.courses IN ACCESS SHARE MODE"); err != nil {
		t.Fatal(err)
	}
	migrated := make(chan error, 1)
	go func() { migrated <- database.Migrate(ctx, url) }()

	// The migration gives up its place in the queue again and again, so that others get through.
	time.Sleep(time.Second)
	reader, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close(ctx)
	limited, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if _, err := reader.Exec(limited, "SELECT FROM catalog.courses"); err != nil {
		t.Errorf("a reader waits behind the migration: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-migrated; err != nil {
		t.Error(err)
	}
}
