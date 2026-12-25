package app_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/MAJIIDMN/everything-microservices/internal/app"
	"github.com/MAJIIDMN/everything-microservices/internal/cutover"
	"github.com/MAJIIDMN/everything-microservices/internal/database"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/testnats"
)

// After a move that is over, the core gives up its old tables. Nothing brings them back, so the
// command has to refuse as long as they may still be needed.

// newShopToRetire is a shop whose core gets all tables again when the test is over.
func newShopToRetire(t *testing.T) *shop {
	s := newShop(t)
	t.Cleanup(func() {
		s.checkEvents() // while there are any
		ctx := context.Background()
		_, err := s.db.Exec(ctx, "DROP SCHEMA identity, catalog, ordering, payments, learning, recommendations CASCADE; DROP TABLE schema_migrations")
		if err == nil {
			err = database.Migrate(ctx, s.urls.core)
		}
		if err != nil {
			t.Fatal(err)
		}
	})
	return s
}

func (s *shop) retirePayments(forGood bool) error {
	return cutover.RetirePayments(context.Background(), s.cutoverOptions(&bytes.Buffer{}), forGood)
}

func (s *shop) hasTable(name string) bool {
	s.t.Helper()
	return s.count("SELECT count(*) FROM pg_class WHERE oid = to_regclass($1) AND relkind = 'r'", name) == 1
}

func wantRefusal(t *testing.T, err error, reason string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "nothing has changed") || !strings.Contains(err.Error(), reason) {
		t.Errorf("the command says %v, and not %q", err, reason)
	}
}

func TestPaymentsKeepsItsOldTablesWhileTheyMayBeNeeded(t *testing.T) {
	s := newShopToRetire(t)
	s.move(false)
	ada := s.signedIn("ada", "learner")
	s.own(ada, s.addCourse(course{}))
	for _, pair := range [][2]string{{"here", "away"}, {"moving", "away"}, {"moving", "here"}, {"away", "moving"}, {"here", "moving"}, {"away", "away"}} {
		s.exec("UPDATE payments.ownership SET state = $1", pair[0])
		if _, err := s.service.db.Exec(t.Context(), "UPDATE payments.ownership SET state = $1", pair[1]); err != nil {
			t.Fatal(err)
		}
		wantRefusal(t, s.retirePayments(true), "Finish `market cutover payments` first")
		if pair[0] != "away" { // the migration looks for itself as well
			conn, err := pgx.Connect(t.Context(), s.urls.core)
			if err != nil {
				t.Fatal(err)
			}
			err = database.Retire(t.Context(), conn, "payments")
			_ = conn.Close(t.Context())
			if err == nil || !strings.Contains(err.Error(), "has not left") {
				t.Fatalf("%v: the migration says %v", pair, err)
			}
		}
	}
	s.move(false)
	s.cutover(false)

	if err := os.Rename(s.service.route, s.service.route+".away"); err != nil {
		t.Fatal(err)
	}
	wantRefusal(t, s.retirePayments(true), "the gateway does not send all requests")
	if err := os.Rename(s.service.route+".away", s.service.route); err != nil {
		t.Fatal(err)
	}

	// A service that was restored from an old backup lacks payments. The core still has them.
	unlock := "SET LOCAL market.moves_payments = 'yes'; "
	if _, err := s.service.db.Exec(t.Context(), unlock+"CREATE TABLE payments.lost AS TABLE payments.payments; DELETE FROM payments.payments"); err != nil {
		t.Fatal(err)
	}
	wantRefusal(t, s.retirePayments(true), "the service lacks 1 rows of payments.payments")
	if _, err := s.service.db.Exec(t.Context(), unlock+"INSERT INTO payments.payments TABLE payments.lost; DROP TABLE payments.lost"); err != nil {
		t.Fatal(err)
	}

	if err := s.retirePayments(false); err != nil { // only looks
		t.Fatal(err)
	}
	if !s.hasTable("payments.payments") {
		t.Fatal("somebody only looked, and the tables are gone")
	}
	s.cutover(true) // so payments can still come back
	wantRefusal(t, s.retirePayments(true), "Finish `market cutover payments` first")
	s.settled()
}

func TestTheCoreWorksWithoutItsOldTablesOfPayments(t *testing.T) {
	s := newShopToRetire(t)
	s.move(false)
	ada := s.signedIn("ada", "learner")
	open := s.history(ada)
	s.cutover(false)
	later := s.own(ada, s.addCourse(course{})) // the service has more than the core by now
	for range 2 {                              // the second time after an answer that got lost
		if err := s.retirePayments(true); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"payments.payments", "payments.provider_events", "payments.outbox", "payments.inbox"} {
		if s.hasTable(name) {
			t.Errorf("%s is still there", name)
		}
	}
	err := cutover.Payments(t.Context(), s.cutoverOptions(&bytes.Buffer{}), true)
	wantRefusal(t, err, "payments cannot come back")
	s.cutover(false) // repairs the route, and needs no table
	if err := database.Migrate(t.Context(), s.urls.core); err != nil {
		t.Errorf("the next version cannot start: %v", err)
	}
	s.start(app.Options{RegistrationsPerAddress: 20}) // a new process

	askRefund(ada, later).want(202)
	s.own(ada, s.addCourse(course{}))
	s.wait(10 * time.Minute)
	wantState(ada, open, "completed", "captured")
	s.settled()
}

func TestRecommendationsLeavesTheCoreForGood(t *testing.T) {
	s := newShopToRetire(t)
	grace, ada, bob := s.signedIn("grace", "instructor"), s.signedIn("ada", "learner"), s.signedIn("bob", "learner")
	python, sql, bread := s.addCourse(course{Title: "Python"}), s.addCourse(course{Title: "SQL"}), s.addCourse(course{Title: "Bread"})
	s.own(ada, python, sql)
	s.own(bob, python, bread)
	if s.copy.app == nil {
		s.startCopy()
	}
	options := s.copyOptions()
	options.StopKeeping = func(ctx context.Context) error {
		broker, err := messaging.Connect(testnats.URL(t), s.stream, slog.New(slog.DiscardHandler))
		if err != nil {
			return err
		}
		defer broker.Close()
		return broker.StopKeeping(ctx, "recommendations")
	}
	move := func(share int) error { return cutover.Recommendations(t.Context(), options, share) }
	retire := func(forGood bool) error { return cutover.RetireRecommendations(t.Context(), options, forGood) }

	if !inService {
		wantRefusal(t, retire(true), "the service has no copy")
	}
	if err := move(50); err != nil {
		t.Fatal(err)
	}
	wantRefusal(t, retire(true), "the gateway does not send all requests")
	if err := errors.Join(move(100), retire(false)); err != nil {
		t.Fatal(err)
	}
	if !s.hasTable("recommendations.courses") {
		t.Fatal("somebody only looked, and the tables are gone")
	}
	for range 2 {
		if err := retire(true); err != nil {
			t.Fatal(err)
		}
	}
	s.copy.routed = true
	wantRefusal(t, move(50), "the core has given up its copy")
	wantRefusal(t, move(0), "the core has given up its copy")

	// The core goes on, before and after a new version starts. The broker keeps nothing for it.
	for range 2 {
		written := draft(grace, map[string]any{"title": "Go"})
		grace.do("POST", ownURL(written)+"/publish", nil).want(200)
		refunded := s.own(bob, course{ID: written.at("id").(string)})
		askRefund(bob, refunded).want(202)
		s.wait(time.Second)
		s.work()
		review(ada, sql, 4, "Good")
		s.deliver()
		wantConsumers(t, s.stream, "catalog", "learning", "ordering", "payments", "recommendations-service")
		if report := s.audit(); report.Err() != nil || report.Behind != 0 {
			t.Error(report)
		}
		if err := database.Migrate(t.Context(), s.urls.core); err != nil {
			t.Fatal(err)
		}
		s.start(app.Options{RegistrationsPerAddress: 20})
	}

	// The service loses its database. The views of the core have everything for a new copy.
	answers := func() (all []string) {
		for _, c := range []*client{s.guest(), ada, bob} {
			for _, query := range []string{"", nextTo(python), nextTo(sql), nextTo(bread)} {
				all = append(all, c.get("/v1/recommendations"+query).want(200).Body.String())
			}
		}
		return all
	}
	before := answers()
	if _, err := s.copy.db.Exec(t.Context(), "TRUNCATE recommendations.courses, recommendations.purchases, recommendations.inbox, recommendations.filled"); err != nil {
		t.Fatal(err)
	}
	if err := move(100); err != nil {
		t.Fatal(err)
	}
	if after := answers(); !slices.Equal(before, after) {
		t.Errorf("before the loss\n%s\nand after it\n%s", before, after)
	}
	s.own(ada, bread)
	if report := s.audit(); report.Err() != nil || report.Behind != 0 {
		t.Error(report)
	}
}

// One operator retires recommendations while another one brings some requests back to the core. Only one
// of them may win, or the gateway sends requests to a core that cannot answer.
func TestNoRequestGoesBackToACoreThatIsRetiredMeanwhile(t *testing.T) {
	for _, share := range []int{0, 50} {
		t.Run(fmt.Sprint(share), func(t *testing.T) {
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
					_ = cutover.RetireRecommendations(t.Context(), options, true)
				}
			}
			_ = cutover.Recommendations(t.Context(), back, share)
			route, _ := os.ReadFile(options.RouteFile)
			all := strings.Contains(string(route), "{ name: core, weight: 0 }")
			if !s.hasTable("recommendations.courses") && !all {
				t.Errorf("the core has no tables, and the gateway sends it requests: %q", route)
			}
		})
	}
}

// A core that starts just then, or a command that dies before its last step, leaves a consumer behind that
// nobody empties. The broker would keep events for it until it is full, and nobody could buy.
func TestACoreWithoutRecommendationsCleansUpAtTheBroker(t *testing.T) {
	t.Run("a core that runs on", func(t *testing.T) { cleansUpAtTheBroker(t, false) })
	t.Run("a core that starts later", func(t *testing.T) { cleansUpAtTheBroker(t, true) })
}

func cleansUpAtTheBroker(t *testing.T, restarted bool) {
	s := newShopToRetire(t)
	if inService {
		t.Skip("this test starts the service itself")
	}
	python := s.addCourse(course{})
	s.startCopy()
	options := s.copyOptions()
	options.StopKeeping = func(context.Context) error { return errors.New("pulled the plug") }
	if err := cutover.Recommendations(t.Context(), options, 100); err != nil {
		t.Fatal(err)
	}
	if err := cutover.RetireRecommendations(t.Context(), options, true); err == nil {
		t.Fatal("the command did not die")
	}
	if restarted {
		s.start(app.Options{RegistrationsPerAddress: 20})
	}
	s.copy.routed = true
	s.own(s.signedIn("ada", "learner"), python)
	s.deliver()
	wantConsumers(t, s.stream, "catalog", "learning", "ordering", "payments", "recommendations-service")
}

func wantConsumers(t *testing.T, stream string, want ...string) {
	t.Helper()
	conn, err := nats.Connect(testnats.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	js, err := jetstream.New(conn)
	if err != nil {
		t.Fatal(err)
	}
	found, err := js.Stream(t.Context(), stream)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for name := range found.ConsumerNames(t.Context()).Name() {
		names = append(names, name)
	}
	slices.Sort(names)
	if !slices.Equal(names, want) {
		t.Errorf("the broker keeps events for %v, and not for %v", names, want)
	}
	if waiting := found.CachedInfo().State.Msgs; waiting != 0 {
		t.Errorf("%d events wait at the broker", waiting)
	}
}
