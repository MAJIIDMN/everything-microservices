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

// definitions describes the schema payments as PostgreSQL knows it: columns, constraints, indexes,
// triggers, functions and rights.
func definitions(t *testing.T, url string) []string {
	t.Helper()
	db, err := database.Open(url, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(context.Background(), `
		SELECT concat_ws(' ', 'column', table_name, column_name, data_type, is_nullable, column_default) FROM information_schema.columns WHERE table_schema = 'payments'
		UNION ALL SELECT concat_ws(' ', 'constraint', conrelid::regclass, conname, pg_get_constraintdef(oid)) FROM pg_constraint WHERE connamespace = 'payments'::regnamespace
		UNION ALL SELECT 'index ' || indexdef FROM pg_indexes WHERE schemaname = 'payments'
		UNION ALL SELECT 'trigger ' || pg_get_triggerdef(oid) FROM pg_trigger WHERE NOT tgisinternal AND tgrelid IN (SELECT oid FROM pg_class WHERE relnamespace = 'payments'::regnamespace)
		UNION ALL SELECT pg_get_functiondef(oid) FROM pg_proc WHERE pronamespace = 'payments'::regnamespace
		UNION ALL SELECT concat_ws(' ', 'right', table_name, privilege_type) FROM information_schema.role_table_grants WHERE table_schema = 'payments' AND grantee = 'market_payments'
		ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	found, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// Rows of payments move between the two databases, so its tables have to be the same in both. A
// migration of one of them has to come with one of the other.
func TestPaymentsHasTheSameTablesInBothDatabases(t *testing.T) {
	core, service := newDatabase(t, 0), newDatabase(t, 1)
	if err := errors.Join(database.Migrate(context.Background(), core), database.MigratePayments(context.Background(), service)); err != nil {
		t.Fatal(err)
	}
	got, want := definitions(t, service), definitions(t, core)
	for _, definition := range got {
		if !slices.Contains(want, definition) {
			t.Errorf("only in the service: %s", definition)
		}
	}
	for _, definition := range want {
		if !slices.Contains(got, definition) {
			t.Errorf("only in the core: %s", definition)
		}
	}
	if len(got) < 40 {
		t.Errorf("only %d definitions were compared", len(got))
	}
	for _, table := range readable(t, service, "payments") {
		if !strings.HasPrefix(table, "payments.") {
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
