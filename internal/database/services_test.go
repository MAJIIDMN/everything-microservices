package database_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/MAJIIDMN/everything-microservices/internal/database"
)

// definitions describes the schema of a module as PostgreSQL knows it: columns, constraints, indexes,
// triggers, functions and rights.
func definitions(t *testing.T, url, module string) []string {
	t.Helper()
	db, err := database.Open(url, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(context.Background(), `
		SELECT concat_ws(' ', 'column', table_name, column_name, data_type, is_nullable, column_default) FROM information_schema.columns WHERE table_schema = $1
		UNION ALL SELECT concat_ws(' ', 'constraint', conrelid::regclass, conname, pg_get_constraintdef(oid)) FROM pg_constraint WHERE connamespace = $1::text::regnamespace
		UNION ALL SELECT 'index ' || indexdef FROM pg_indexes WHERE schemaname = $1
		UNION ALL SELECT 'trigger ' || pg_get_triggerdef(oid) FROM pg_trigger WHERE NOT tgisinternal AND tgrelid IN (SELECT oid FROM pg_class WHERE relnamespace = $1::text::regnamespace)
		UNION ALL SELECT pg_get_functiondef(oid) FROM pg_proc WHERE pronamespace = $1::text::regnamespace
		UNION ALL SELECT concat_ws(' ', 'right', table_name, privilege_type) FROM information_schema.role_table_grants WHERE table_schema = $1 AND grantee = 'market_' || $1
		ORDER BY 1`, module)
	if err != nil {
		t.Fatal(err)
	}
	found, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// Rows move or are copied from the core into a service, so the tables have to be the same in both. A
// migration of one of them has to come with one of the other.
func TestAServiceHasTheSameTablesAsItsModule(t *testing.T) {
	core := newDatabase(t, 0)
	if err := database.Migrate(context.Background(), core); err != nil {
		t.Fatal(err)
	}
	payments, recommendations := newDatabase(t, 1), newDatabase(t, 4)
	if err := errors.Join(database.MigratePayments(context.Background(), payments), database.MigrateRecommendations(context.Background(), recommendations)); err != nil {
		t.Fatal(err)
	}
	compareTables(t, core, payments, "payments", 40)
	compareTables(t, core, recommendations, "recommendations", 25, "filled") // only the service gets a copy
}

func compareTables(t *testing.T, core, service, module string, atLeast int, extra ...string) {
	t.Helper()
	got, want := definitions(t, service, module), definitions(t, core, module)
	for _, definition := range got {
		if !slices.Contains(want, definition) && !slices.ContainsFunc(extra, func(table string) bool { return strings.Contains(definition, table) }) {
			t.Errorf("only in the service %s: %s", module, definition)
		}
	}
	for _, definition := range want {
		if !slices.Contains(got, definition) {
			t.Errorf("only in the core: %s", definition)
		}
	}
	if len(got) < atLeast {
		t.Errorf("only %d definitions were compared", len(got))
	}
	for _, table := range readable(t, service, module) {
		if !strings.HasPrefix(table, module+".") {
			t.Errorf("the service reads %s", table)
		}
	}
}

// Every process has to respect the owner, also one that does not ask first.
func TestOnlyTheOwnerOfPaymentsWrites(t *testing.T) {
	ctx := context.Background()
	core, service := newDatabase(t, 2), newDatabase(t, 3)
	if err := errors.Join(database.Migrate(ctx, core), database.MigratePayments(ctx, service)); err != nil {
		t.Fatal(err)
	}
	for name, url := range map[string]string{"core": core, "service": service} {
		owner, err := database.Open(url, "", 1)
		if err != nil {
			t.Fatal(err)
		}
		defer owner.Close()
		module, err := database.Open(url, "payments", 1)
		if err != nil {
			t.Fatal(err)
		}
		defer module.Close()
		for _, state := range []string{"here", "moving", "away"} {
			if _, err := owner.Exec(ctx, "UPDATE payments.ownership SET state = $1", state); err != nil {
				t.Fatal(err)
			}
			for _, sql := range []string{
				"INSERT INTO payments.inbox VALUES (gen_random_uuid(), now())",
				"UPDATE payments.payments SET status = 'failed'",
				"DELETE FROM payments.provider_events",
				"UPDATE payments.outbox SET attempts = 0",
			} {
				_, err := module.Exec(ctx, sql)
				var refused *pgconn.PgError
				if state == "here" && err != nil || state != "here" && (!errors.As(err, &refused) || refused.Code != "MK001") {
					t.Errorf("%s, %s: %s: %v", name, state, sql, err)
				}
			}
		}
		if _, err := module.Exec(ctx, "UPDATE payments.ownership SET state = 'here'"); err == nil {
			t.Errorf("%s: the module made itself the owner", name)
		}
	}
}
