package database

import (
	"context"
	"embed"
	"fmt"

	"github.com/jackc/pgx/v5"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Any number works, as long as every process uses the same one.
const migrationLock = 7_201_224

// Migrate brings the database up to date. It runs the files that schema_migrations does not
// list, in the order of their names and in one transaction: all of them or none.
func Migrate(ctx context.Context, url string) error {
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)

	files, err := migrations.ReadDir("migrations") // sorted by name
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		// Two processes that start together must not run the same file.
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", migrationLock); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "CREATE TABLE IF NOT EXISTS schema_migrations (name text PRIMARY KEY)"); err != nil {
			return err
		}
		for _, file := range files {
			tag, err := tx.Exec(ctx, "INSERT INTO schema_migrations VALUES ($1) ON CONFLICT DO NOTHING", file.Name())
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				continue // this file ran before
			}
			sql, err := migrations.ReadFile("migrations/" + file.Name())
			if err != nil {
				return err
			}
			// Exec of the lower level accepts several statements in one text.
			if _, err := conn.PgConn().Exec(ctx, string(sql)).ReadAll(); err != nil {
				return fmt.Errorf("%s: %w", file.Name(), err)
			}
		}
		return nil
	})
}
