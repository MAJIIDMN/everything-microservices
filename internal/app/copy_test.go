package app_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MAJIIDMN/everything-microservices/internal/app/recommendationsapp"
	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/cutover"
)

// copied is the recommendations service next to a shop. It has a copy of the courses and the buyers,
// and events keep it up to date.
type copied struct {
	db     *pgxpool.Pool // of the test
	app    *recommendationsapp.App
	routed bool // the gateway sends it all requests for recommendations
}

// startCopy starts the service, which waits for its copy.
func (s *shop) startCopy() {
	s.t.Helper()
	service, err := recommendationsapp.New(recommendationsapp.Options{
		DatabaseURL: s.urls.recommendations, PoolSize: 5, BrokerURL: s.broker.URL, Stream: s.stream,
		Now: s.clock.Now, Log: slog.New(slog.DiscardHandler),
		TokenKey: auth.Tokens{Secret: []byte(tokenSecret)}.PublicKey(),
	})
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(service.Close)
	service.Bus.Retry, service.Bus.AckWait = time.Millisecond, time.Second
	s.copy.app = service
	if err := s.app.Bus.Subscribed(context.Background()); err != nil { // the core makes the streams
		s.t.Fatal(err)
	}
	for started := time.Now(); service.Ready(context.Background()) != nil; time.Sleep(time.Millisecond) {
		if time.Since(started) > 10*time.Second {
			s.t.Fatalf("the service does not get ready: %v", service.Ready(context.Background()))
		}
	}
}

func (s *shop) copyOptions() cutover.Options {
	return cutover.Options{CoreURL: s.urls.core, ServiceURL: s.urls.recommendations, Log: &bytes.Buffer{},
		RouteFile: filepath.Join(s.t.TempDir(), "recommendations.yaml"), Check: s.copy.app.Ready}
}

// fillCopy moves all requests to the service.
func (s *shop) fillCopy() {
	s.t.Helper()
	if err := cutover.Recommendations(context.Background(), s.copyOptions(), 100); err != nil {
		s.t.Fatal(err)
	}
	s.copy.routed = true
}

// copyCourse brings a course into the service that a test has written into the core directly.
func (s *shop) copyCourse(c course) {
	s.t.Helper()
	if !s.copy.routed {
		return
	}
	ctx := context.Background()
	rows, err := s.db.Query(ctx, "SELECT to_jsonb(courses) FROM recommendations.courses WHERE id = $1", c.ID)
	if err != nil {
		s.t.Fatal(err)
	}
	found, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		s.t.Fatal(err)
	}
	for _, row := range found { // a draft has none
		_, err := s.copy.db.Exec(ctx, "DELETE FROM recommendations.courses WHERE id = $1", c.ID)
		if err == nil {
			_, err = s.copy.db.Exec(ctx, `INSERT INTO recommendations.courses
				SELECT * FROM jsonb_populate_record(NULL::recommendations.courses, $1)`, row)
		}
		if err != nil {
			s.t.Fatal(err)
		}
	}
}

// both asks the core and the service, which have to give the same answer.
func (s *shop) both(c *client, query string) (same bool) {
	s.t.Helper()
	s.copy.routed = false
	core := c.get("/v1/recommendations" + query).want(200)
	s.copy.routed = true
	service := c.get("/v1/recommendations" + query).want(200)
	s.copy.routed = false
	return bytes.Equal(core.Body.Bytes(), service.Body.Bytes())
}

// The service starts with what the core knows, and events bring what comes later. Some of them were
// waiting while the copy was made, and are in it already.
func TestTheServiceGetsACopyAndThenEvents(t *testing.T) {
	s := newShop(t)
	if inService {
		t.Skip("this test starts the service itself")
	}
	ada, bob := s.signedIn("ada", "learner"), s.signedIn("bob", "learner")
	python, sql, bread := s.addCourse(course{Title: "Python"}), s.addCourse(course{Title: "SQL"}), s.addCourse(course{Title: "Bread"})
	s.own(ada, python, sql) // before the service exists

	s.startCopy()
	s.eventsWait.Store(true) // from now on the broker keeps the events for the service
	refunded := buy(bob, python, bread)
	pay(bob, refunded, "tok_ok").want(202)
	s.wait(time.Second)
	s.onlyCore()
	wantState(bob, refunded, "completed", "captured")
	if s.both(s.guest(), nextTo(python)) {
		t.Error("the service knows the courses before it has got them")
	}
	if found, err := s.copy.app.Module.Listen(context.Background(), 0); found || err != nil {
		t.Errorf("the service has taken an event before its copy: %v %v", found, err)
	}

	log := s.copyOptions()
	if err := cutover.Recommendations(context.Background(), log, 10); err != nil {
		t.Fatal(err)
	}
	s.eventsWait.Store(false)
	s.deliver() // the events that waited are in the copy, so nothing counts twice
	s.same("after the copy", ada, bob, python, sql, bread)

	review(ada, sql, 5, "Good").want(201)
	askRefund(bob, refunded).want(202)
	s.work()
	s.wait(time.Second)
	s.same("after a review and a refund", ada, bob, python, sql, bread)

	// A second command only changes the share.
	if err := cutover.Recommendations(context.Background(), log, 50); err != nil {
		t.Fatal(err)
	}
	s.same("after the second command", ada, bob, python, sql, bread)
	if report := s.audit(); report.Err() != nil || report.Behind != 0 {
		t.Error(report)
	}
}

// onlyCore delivers events while the service does not run.
func (s *shop) onlyCore() {
	s.t.Helper()
	ctx := context.Background()
	for busy := true; busy; {
		busy = false
		for _, module := range s.publishers() {
			sent, err := module.Send(ctx)
			busy = busy || sent
			if err != nil {
				s.t.Fatal(err)
			}
		}
		for _, module := range s.andService(s.app.Listeners) {
			handled, err := module.Listen(ctx, 0)
			busy = busy || handled
			if err != nil {
				s.t.Fatal(err)
			}
		}
	}
}

func (s *shop) same(when string, ada, bob *client, courses ...course) {
	s.t.Helper()
	for _, c := range []*client{s.guest(), ada, bob} {
		queries := []string{"", "?limit=1"}
		for _, course := range courses {
			queries = append(queries, nextTo(course))
		}
		for _, query := range queries {
			if !s.both(c, query) {
				s.t.Errorf("%s: the core and the service answer %q differently", when, query)
			}
		}
	}
}

// The service was away for a while. The broker has kept the events, so it finds its way back alone.
func TestTheServiceCatchesUp(t *testing.T) {
	s := newShop(t)
	if s.copy.app == nil {
		s.startCopy()
		s.fillCopy()
	}
	s.copy.routed = false
	s.eventsWait.Store(true)
	grace, ada, bob := s.signedIn("grace", "instructor"), s.signedIn("ada", "learner"), s.signedIn("bob", "learner")
	var courses []course
	for _, title := range []string{"Go", "SQL", "Bread"} {
		written := draft(grace, map[string]any{"title": title})
		grace.do("POST", ownURL(written)+"/publish", nil).want(200)
		courses = append(courses, course{ID: written.at("id").(string)})
	}
	s.onlyCore()
	order := buy(ada, courses[:2]...) // nobody buys the third one, so only its own events tell about it
	pay(ada, order, "tok_ok").want(202)
	s.wait(time.Second)
	s.onlyCore()
	wantState(ada, order, "completed", "captured") // nobody has waited for the service
	report := s.audit()
	if report.Err() != nil || report.Behind == 0 || len(report.Moving) != 0 {
		t.Errorf("a service that is behind is no mistake, and hides none: %s", report)
	}
	// A service that is away cannot tell how much waits for it, so the core does.
	if waiting := s.gauges()["market.consumer.lag recommendations-service"]; waiting == 0 {
		t.Error("nobody sees that the service is behind")
	}
	s.deliver()
	s.same("after the break", ada, bob, courses...)
	if report := s.audit(); report.Err() != nil || report.Behind != 0 {
		t.Error(report)
	}
}

func TestADifferenceStopsTheCopy(t *testing.T) {
	s := newShop(t)
	if inService {
		t.Skip("this test starts the service itself")
	}
	s.own(s.signedIn("ada", "learner"), s.addCourse(course{}))
	s.startCopy()
	options := s.copyOptions()
	run := func(share int) error { return cutover.Recommendations(context.Background(), options, share) }
	noRoute := func() {
		t.Helper()
		if _, err := os.Stat(options.RouteFile); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the gateway got a route: %v", err)
		}
		var rows int
		err := s.copy.db.QueryRow(context.Background(), "SELECT (SELECT count(*) FROM recommendations.courses) + (SELECT count(*) FROM recommendations.filled)").Scan(&rows)
		if rows != 0 || err != nil {
			t.Errorf("%d rows are left: %v", rows, err)
		}
	}

	ready := options.Check
	options.Check = func(context.Context) error { return errors.New("not there") }
	if err := run(10); err == nil {
		t.Error("the service was not ready, and nobody noticed")
	}
	noRoute()
	options.Check = ready
	// A rule in the service that changes a row on its way. No copy may end like this.
	trigger := `CREATE FUNCTION recommendations.spoil() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN NEW.sales = 7; RETURN NEW; END $$;
		CREATE TRIGGER spoil BEFORE INSERT ON recommendations.courses FOR EACH ROW EXECUTE FUNCTION recommendations.spoil()`
	if _, err := s.copy.db.Exec(context.Background(), trigger); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.copy.db.Exec(context.Background(), "DROP FUNCTION recommendations.spoil CASCADE")
	})
	if err := run(10); err == nil || !strings.Contains(err.Error(), "recommendations.courses differs") {
		t.Errorf("the difference was not found: %v", err)
	}
	noRoute()
	for _, share := range []int{-1, 101} {
		if err := run(share); err == nil {
			t.Errorf("%d percent were accepted", share)
		}
	}
	if _, err := s.copy.db.Exec(context.Background(), "DROP FUNCTION recommendations.spoil CASCADE"); err != nil {
		t.Fatal(err)
	}
	for share, want := range map[int]string{10: "name: core, weight: 90 }", 100: "name: recommendations, weight: 100 }"} {
		if err := run(share); err != nil {
			t.Fatal(err)
		}
		if route, err := os.ReadFile(options.RouteFile); err != nil || !strings.Contains(string(route), want) {
			t.Errorf("the route for %d %% says %s %v", share, route, err)
		}
	}
	if err := run(0); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(options.RouteFile); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the route is still there: %v", err)
	}
}

func TestTheAuditComparesTheCopyOfTheService(t *testing.T) {
	s := newShop(t)
	if s.copy.app == nil {
		s.startCopy()
		s.fillCopy()
	}
	s.own(s.signedIn("ada", "learner"), s.addCourse(course{}))
	if report := s.audit(); report.Err() != nil {
		t.Fatal(report)
	}
	for _, test := range []struct{ breaks, repairs, problem string }{
		{"UPDATE recommendations.courses SET price_minor = 1", "UPDATE recommendations.courses SET price_minor = 4900", "course that the recommendations service knows differently"},
		{"UPDATE recommendations.purchases SET revoked = true", "UPDATE recommendations.purchases SET revoked = false", "course with other buyers in the recommendations service"},
		{"UPDATE recommendations.purchases SET user_id = gen_random_uuid()", "", "course with other buyers in the recommendations service"},
	} {
		if _, err := s.copy.db.Exec(context.Background(), test.breaks); err != nil {
			t.Fatal(err)
		}
		report := s.audit()
		if len(report.Mismatches) != 1 || !strings.HasPrefix(report.Mismatches[0], test.problem) {
			t.Errorf("%s: %s", test.breaks, report)
		}
		if _, err := s.copy.db.Exec(context.Background(), test.repairs); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTheServiceHasOneRouteOfTheContract(t *testing.T) {
	service, err := recommendationsapp.New(recommendationsapp.Options{BrokerURL: "nats://127.0.0.1:1", PoolSize: 1, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	if got := service.Patterns(); !slices.Equal(got, []string{"GET /healthz", "GET /readyz", "GET /v1/recommendations"}) {
		t.Errorf("routes %v", got)
	}
	answer := httptest.NewRecorder()
	service.Handler().ServeHTTP(answer, httptest.NewRequest(http.MethodPost, "/v1/recommendations", nil))
	equal(t, answer.Code, 405)
}
