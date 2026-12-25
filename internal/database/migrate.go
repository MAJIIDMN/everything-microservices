package database

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

//go:embed migrations/*.sql payments/*.sql recommendations/*.sql contract/*.sql
var migrations embed.FS

// Any number works, as long as every process uses the same one.
const migrationLock = 7_201_224

// Migrate brings the database up to date. It runs the files that schema_migrations does not
// list, in the order of their names and each in a transaction of its own. When one fails, those
// before it stay, and the next call goes on from there.
func Migrate(ctx context.Context, url string) error {
	return migrate(ctx, url, "migrations", func(string) bool { return true })
}

// MigratePayments does the same for the database of the payments service.
func MigratePayments(ctx context.Context, url string) error {
	return migrate(ctx, url, "payments", func(string) bool { return true })
}

// MigrateRecommendations does the same for the database of the recommendations service.
func MigrateRecommendations(ctx context.Context, url string) error {
	return migrate(ctx, url, "recommendations", func(string) bool { return true })
}

// Expand leaves out the files that end with ".contract.sql". They remove what the stage before
// still needs, so they run after it has stopped. All others run while it serves.
func Expand(ctx context.Context, url string) error {
	return migrate(ctx, url, "migrations", func(file string) bool { return !strings.HasSuffix(file, ".contract.sql") })
}

// Retire removes the tables of a module that has moved into a service, from the database of the core.
// No other call runs these files, because there is no way back. Package cutover checks first whether
// the service has everything, and gives the connection that holds its lock: without the lock, nothing may go.
func Retire(ctx context.Context, conn *pgx.Conn, module string) error {
	return migrateOver(ctx, conn, "contract", func(file string) bool { return file == "contract/"+module+".sql" })
}

func migrate(ctx context.Context, url, directory string, wanted func(file string) bool) error {
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return err
	}
	defer conn.Close(ctx) // which also gives the lock back
	return migrateOver(ctx, conn, directory, wanted)
}

func migrateOver(ctx context.Context, conn *pgx.Conn, directory string, wanted func(file string) bool) error {
	// Two processes that start together must not run the same file.
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", migrationLock); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, "CREATE TABLE IF NOT EXISTS public.schema_migrations (name text PRIMARY KEY)"); err != nil {
		return err
	}
	files, err := fs.Glob(migrations, directory+"/*.sql") // sorted by name
	if err != nil {
		return err
	}
	for _, file := range files {
		if !wanted(file) {
			continue
		}
		if err := runWhenFree(ctx, conn, file); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
	}
	return nil
}

// runWhenFree repeats a file until it gets its locks. A change of a table waits for everybody who
// uses it, and everybody who comes later waits behind the change. So it waits for a moment only,
// lets the others through and tries again.
func runWhenFree(ctx context.Context, conn *pgx.Conn, file string) error {
	for try := 1; ; try++ {
		err := runFile(ctx, conn, file)
		var pg *pgconn.PgError
		blocked := errors.As(err, &pg) && (pg.Code == "55P03" || pg.Code == "40P01") // lock_timeout, deadlock
		if !blocked || try == 100 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func runFile(ctx context.Context, conn *pgx.Conn, file string) error {
	sql, err := migrations.ReadFile(file)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		// Shorter than the second after which PostgreSQL looks for a deadlock. The migration
		// gives way before a request of the application would be the one that fails.
		if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '500ms'"); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, "INSERT INTO public.schema_migrations VALUES ($1) ON CONFLICT DO NOTHING",
			path.Base(file))
		if err != nil || tag.RowsAffected() == 0 {
			return err // without an error the file ran before
		}
		// Exec of the lower level accepts several statements in one text.
		_, err = conn.PgConn().Exec(ctx, string(sql)).ReadAll()
		return err
	})
}
