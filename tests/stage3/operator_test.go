package stage3

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// What an operator does by hand, as the README and the runbook write it down.

func TestTheSeedFillsAShop(t *testing.T) {
	base := gateway(t)
	seed := exec.Command("go", "run", "../../cmd/seed")
	seed.Env = append(os.Environ(), "SEED_URL="+base)
	output, err := seed.CombinedOutput()
	if err != nil || !strings.Contains(string(output), "10 courses at "+base+", the learner owns 2 of them") {
		t.Fatalf("%v\n%s", err, output)
	}
	// The second one cannot know the passwords of the first one, so it says what to do instead.
	seed = exec.Command("go", "run", "../../cmd/seed")
	seed.Env = append(os.Environ(), "SEED_URL="+base)
	if output, err := seed.CombinedOutput(); err == nil || !strings.Contains(string(output), "A shop is seeded once") {
		t.Errorf("a second seed: %v\n%s", err, output)
	}
}

// The database of payments is lost, and its last backup is older than the last purchase.
func TestPaymentsComesBackFromABackup(t *testing.T) {
	base := gateway(t)
	compose(t, "run", "--rm", "operator", "cutover", "payments")
	instructor, learner := register(t, base, "instructor"), register(t, base, "learner")
	buy := func() (order string) {
		order = learner.order(instructor.course())
		learner.want(202, "POST", order+"/payment", card)
		learner.sees(order, "completed captured")
		return order
	}
	before := buy()
	backup := filepath.Join(t.TempDir(), "payments.dump")
	if err := os.WriteFile(backup, []byte(compose(t, "exec", "-T", "payments-db", "pg_dump", "-U", "payments", "-Fc", "payments")), 0o600); err != nil {
		t.Fatal(err)
	}
	after := buy()

	restore := exec.Command("../../scripts/restore-payments.sh", backup)
	if output, err := restore.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	const unknown = "SELECT string_agg(relname, ' ') FROM pg_stat_user_tables WHERE schemaname = 'payments' AND last_analyze IS NULL"
	if tables := strings.TrimSpace(compose(t, "exec", "-T", "payments-db", "psql", "-U", "payments", "-Atc", unknown)); tables != "" {
		t.Errorf("PostgreSQL knows nothing about the restored rows of %s", tables)
	}
	up(t, "payments")
	// The payment that the backup does not know is there again when the provider has been asked.
	for started := time.Now(); ; time.Sleep(time.Second) {
		report := compose(t, "run", "--rm", "--no-deps", "operator", "audit") // fails on a mismatch
		if strings.Contains(report, "\n0 orders in motion") {
			break
		}
		if time.Since(started) > time.Minute {
			t.Fatalf("a minute after the restore:\n%s", report)
		}
	}
	for _, order := range []string{before, after} {
		learner.want(202, "POST", order+"/refund", map[string]any{"reason": "It has to work after a restore"})
		learner.sees(order, "refunded refunded")
	}
	buy()
}
