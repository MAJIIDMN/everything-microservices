package app_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MAJIIDMN/everything-microservices/internal/cutover"
)

// PostgreSQL chooses a plan by its statistics, and collects them by itself only once a minute. So a copy
// has to bring them, or the first minute after a cut-over reads whole tables.

// The shop is as large as the one of load/seed.sql. In a small one every plan is fast.
func TestTheFirstRecommendationAfterACutoverUsesTheIndex(t *testing.T) {
	s := newShop(t)
	if inService {
		t.Skip("this test starts the service itself")
	}
	ctx := context.Background()
	t.Cleanup(func() { // the next test would delete these rows one by one
		for _, db := range []*pgxpool.Pool{s.db, s.copy.db} {
			if _, err := db.Exec(ctx, "TRUNCATE recommendations.courses, recommendations.purchases"); err != nil {
				t.Error(err)
			}
		}
	})
	_, err := s.db.Exec(ctx, `
		INSERT INTO recommendations.courses (id, slug, title, summary, category, level, price_minor, currency, status, instructor_name, published_at, version)
		SELECT md5('course' || n)::uuid, 'course-' || n, 'Course ' || n, 'About it', 'go', 'beginner', 4900, 'USD', 'published', 'Grace', now(), 1
		FROM generate_series(1, 5000) AS n`)
	if err != nil {
		t.Fatal(err)
	}
	// A few courses sell a lot and most sell little. Every third order has a second course.
	_, err = s.db.Exec(ctx, `
		INSERT INTO recommendations.purchases (order_id, course_id, user_id, revoked)
		SELECT md5('order' || n)::uuid, md5('course' || 1 + floor(5000 * power(random(), 2)))::uuid, md5('user' || n % 50000)::uuid, false
		FROM generate_series(1, 200000) AS n, generate_series(1, CASE WHEN n % 3 = 0 THEN 2 ELSE 1 END)
		ON CONFLICT DO NOTHING`)
	if err != nil {
		t.Fatal(err)
	}
	s.startCopy()
	if err := cutover.Recommendations(ctx, s.copyOptions(), 100); err != nil {
		t.Fatal(err)
	}
	s.copy.routed = true

	read := func() (byIndex, oneByOne int64) {
		t.Helper()
		err := s.copy.db.QueryRow(ctx, "SELECT idx_scan, seq_tup_read FROM pg_stat_user_tables WHERE relid = 'recommendations.purchases'::regclass").Scan(&byIndex, &oneByOne)
		if err != nil {
			t.Fatal(err)
		}
		return byIndex, oneByOne
	}
	var asked string
	if err := s.db.QueryRow(ctx, "SELECT md5('course2500')::uuid").Scan(&asked); err != nil {
		t.Fatal(err)
	}
	guest := s.guest()
	scans, rows := read()
	for started := time.Now(); ; time.Sleep(50 * time.Millisecond) { // a connection reports what it has read once a second
		guest.get("/v1/recommendations?course_id=" + asked).want(200)
		nowScans, nowRows := read()
		if nowScans > scans {
			if nowRows > rows {
				t.Errorf("the requests read %d purchases one after the other", nowRows-rows)
			}
			return
		}
		if time.Since(started) > 15*time.Second {
			t.Fatal("nobody has read the purchases")
		}
	}
}

// No query of payments was seen to need them, so this only looks whether they are there. They have to come
// while the old place still works, because nobody can pay after it has closed.
func TestPaymentsBringsItsStatisticsBeforeItStandsStill(t *testing.T) {
	s := newShop(t)
	s.move(false)
	s.history(s.signedIn("ada", "learner"))
	for _, test := range []struct {
		back  bool
		to    *pgxpool.Pool
		close string // the step that closes the old place
	}{
		{false, s.service.db, "core moving"},
		{true, s.db, "service moving"},
	} {
		var started time.Time
		if err := test.to.QueryRow(t.Context(), "SELECT clock_timestamp()").Scan(&started); err != nil {
			t.Fatal(err)
		}
		closed := false
		options := s.cutoverOptions(&bytes.Buffer{})
		options.After = func(step string) {
			if step != test.close {
				return
			}
			closed = true
			var missing []string
			err := test.to.QueryRow(t.Context(), `SELECT array_agg(relname::text) FROM pg_stat_user_tables WHERE schemaname = 'payments'
				AND relname IN ('payments', 'provider_events', 'outbox', 'inbox') AND (last_analyze IS NULL OR last_analyze < $1)`, started).Scan(&missing)
			if err != nil || len(missing) > 0 {
				t.Errorf("back %v: without statistics: %v, %v", test.back, missing, err)
			}
		}
		if err := cutover.Payments(t.Context(), options, test.back); err != nil || !closed {
			t.Fatalf("back %v: closed %v, %v", test.back, closed, err)
		}
	}
}
