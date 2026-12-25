package app_test

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MAJIIDMN/everything-microservices/internal/cutover"
)

// The lock of a cut-over lives as long as its connections. When the network drops them at the worst moment,
// a second operator can work before the first command notices. Whatever the two do, the gateway may only
// send requests where the data is.

// loseLocks cuts the connections of all commands that hold the lock in these databases.
func (s *shop) loseLocks(databases ...*pgxpool.Pool) {
	s.t.Helper()
	for _, db := range databases {
		var cut int
		err := db.QueryRow(context.Background(), `SELECT count(pg_terminate_backend(pid, 1000)) FROM pg_locks WHERE locktype = 'advisory'
			AND objid = 7201226 AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`).Scan(&cut)
		if err != nil || cut != 1 {
			s.t.Fatalf("%d connections cut, %v", cut, err)
		}
	}
}

func TestACutoverOfRecommendationsThatLostItsLock(t *testing.T) {
	s := newShopToRetire(t)
	if s.copy.app == nil {
		s.startCopy()
	}
	options := s.copyOptions()
	options.StopKeeping = func(context.Context) error { return nil }
	if err := cutover.Recommendations(t.Context(), options, 100); err != nil {
		t.Fatal(err)
	}
	back := options
	back.After = func(step string) {
		if step == "the core can answer" {
			s.loseLocks(s.db)
			if err := cutover.RetireRecommendations(t.Context(), options, true); err != nil {
				t.Error(err)
			}
		}
	}
	if err := cutover.Recommendations(t.Context(), back, 50); err == nil || !strings.Contains(err.Error(), "lost") {
		t.Errorf("the command answers %v", err)
	}
	if route, _ := os.ReadFile(options.RouteFile); !strings.Contains(string(route), "{ name: core, weight: 0 }") {
		t.Errorf("the core has no tables, and the gateway sends it requests: %q", route)
	}
}

func TestACutoverOfPaymentsThatLostItsLock(t *testing.T) {
	for _, test := range []struct {
		name              string
		back, interrupted bool
	}{
		{name: "into the service"},
		{name: "back into the core", back: true},
		{name: "and the operator presses Ctrl+C", interrupted: true}, // the route may not stay wrong for that
	} {
		t.Run(test.name, func(t *testing.T) {
			back := test.back
			s := newShop(t)
			s.move(false)
			s.history(s.signedIn("ada", "learner"))
			if back {
				s.cutover(false)
			}
			options := s.cutoverOptions(&bytes.Buffer{})
			ctx, interrupt := context.WithCancel(t.Context())
			defer interrupt()
			options.After = func(step string) {
				if step == "decided the route" {
					if test.interrupted {
						interrupt()
					}
					s.loseLocks(s.db, s.service.db)
					s.cutover(!back) // somebody else wants the opposite
				}
			}
			if err := cutover.Payments(ctx, options, back); err == nil || !strings.Contains(err.Error(), "lost") {
				t.Errorf("the command answers %v", err)
			}
			_, err := os.Stat(s.service.route)
			if routed := err == nil; routed != back || s.isMoved() != back {
				t.Errorf("payments is in the service: %v, and the gateway sends its routes there: %v", s.isMoved(), routed)
			}
			s.settled()
		})
	}
}

// Dropping the tables needs the lock too. Otherwise payments could come back into a core without any.
func TestARetireThatLostItsLockDropsNothing(t *testing.T) {
	s := newShopToRetire(t)
	s.move(false)
	s.history(s.signedIn("ada", "learner"))
	s.cutover(false)
	options := s.cutoverOptions(&bytes.Buffer{})
	options.After = func(step string) {
		if step == "the service has everything" {
			s.loseLocks(s.db)
		}
	}
	wantRefusal(t, cutover.RetirePayments(t.Context(), options, true), "")
	if !s.hasTable("payments.payments") {
		t.Error("the tables are gone, and another command may have been working with them")
	}
}
