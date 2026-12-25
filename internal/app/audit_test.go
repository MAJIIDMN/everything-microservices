package app_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/MAJIIDMN/everything-microservices/internal/audit"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
)

func (s *shop) audit() audit.Report {
	s.t.Helper()
	report, err := s.runAudit()
	if err != nil {
		s.t.Fatal(err)
	}
	return report
}

func (s *shop) runAudit() (audit.Report, error) {
	return audit.Run(context.Background(), audit.Sources{DatabaseURL: s.urls.core, PaymentsDatabaseURL: s.urls.payments,
		RecommendationsDatabaseURL: s.urls.recommendations, Bus: s.app.Bus})
}

func TestTheAuditFindsWhatDoesNotFit(t *testing.T) {
	s := newShop(t)
	ada, bob := s.signedIn("ada", "learner"), s.signedIn("bob", "learner")
	python := s.addCourse(course{})
	s.own(ada, python)
	review(ada, python, 4, "Good").want(201)
	returned := s.own(bob, python)
	askRefund(bob, returned).want(202)
	if report := s.audit(); len(report.Moving) != 1 || !strings.Contains(report.Moving[0], returned.at("id").(string)) || report.Err() != nil {
		t.Errorf("a refund on its way: %s", report)
	}
	s.work()
	s.wait(time.Second)
	cancel(bob, buy(bob, python)).want(200)
	if report := s.audit(); report.Orders != 3 || report.Payments != 2 || report.Enrolments != 1 || len(report.Moving) != 0 || report.Err() != nil {
		t.Errorf("a shop that is fine: %s", report)
	}

	// Each change breaks one thing, and the other statement repairs it.
	for _, test := range []struct{ breaks, repairs, problem string }{
		{"UPDATE payments SET amount_minor = 1 WHERE status = 'captured'", "UPDATE payments SET amount_minor = 4900", "completed order without its money"},
		{"UPDATE payments SET status = 'captured' WHERE status = 'refunded'", "UPDATE payments SET status = 'refunded' WHERE refund_requested_at IS NOT NULL", ""},
		{"UPDATE orders SET status = 'cancelled' WHERE status = 'completed'", "UPDATE orders SET status = 'completed' WHERE payment_status = 'captured'", "money is kept for an order that is not completed"},
		{"UPDATE enrolments SET status = 'revoked' WHERE status = 'active'", "UPDATE enrolments SET status = 'active' WHERE course_id IN (SELECT course_id FROM reviews) AND user_id IN (SELECT user_id FROM reviews)", "completed order without all of its courses"},
		{"UPDATE enrolments SET status = 'active' WHERE status = 'revoked'", "UPDATE enrolments SET status = 'revoked' WHERE user_id NOT IN (SELECT user_id FROM reviews)", "access without a completed order"},
		{"UPDATE orders SET payment_status = 'failed' WHERE status = 'completed'", "UPDATE orders SET payment_status = 'captured' WHERE status = 'completed'", "order that shows another state of its payment"},
		{"UPDATE orders SET total_minor = total_minor + 1 WHERE status = 'cancelled'", "UPDATE orders SET total_minor = 4900", "order whose lines do not add up"},
		{"UPDATE catalog.courses SET sales = 7", "UPDATE catalog.courses SET sales = 1", "course with a wrong number of sales"},
		{"UPDATE catalog.courses SET rating_avg = 1", "UPDATE catalog.courses SET rating_avg = 4", "course with a wrong rating"},
		{"UPDATE recommendations.courses SET title = 'Old'", "UPDATE recommendations.courses SET title = 'Python basics'", "course that recommendations knows differently"},
	} {
		s.exec(test.breaks)
		report := s.audit()
		if test.problem == "" {
			if len(report.Moving) != 1 {
				t.Errorf("%s: not in motion: %s", test.breaks, report)
			}
		} else if !slices.ContainsFunc(report.Mismatches, func(line string) bool { return strings.HasPrefix(line, test.problem+": ") }) {
			t.Errorf("%s: not found: %s", test.breaks, report)
		}
		s.exec(test.repairs)
		if report := s.audit(); report.Err() != nil {
			t.Fatalf("%s: still broken: %s", test.repairs, report)
		}
	}
}

func TestTheAuditNamesADeadLetter(t *testing.T) {
	s := newSlowShop(t)
	ada := s.signedIn("ada", "learner")
	python := s.addCourse(course{})
	order, _ := s.paid(ada, python)
	s.bring("payments")
	if report := s.audit(); report.Events == 0 || len(report.Moving) != 1 {
		t.Errorf("an event in an outbox: %s", report)
	}
	s.exec("ALTER TABLE learning.enrolments RENAME TO gone")
	s.bring("ordering")
	s.exec("ALTER TABLE learning.gone RENAME TO enrolments")
	s.deliver()
	report := s.audit()
	if len(report.Mismatches) != 1 || !strings.Contains(report.Mismatches[0], "learning failed on OrderPaid") || len(report.Moving) != 1 {
		t.Errorf("a dead letter: %s", report)
	}
	wantState(ada, order, "paid", "captured")
	s.replay()
	if report := s.audit(); report.Events != 0 || len(report.Moving) != 0 || report.Err() != nil {
		t.Errorf("after the replay: %s", report)
	}
	wantState(ada, order, "completed", "captured")
}

// During an outage of the broker the databases can still be compared, and that is when somebody asks.
func TestTheAuditWorksWithoutTheBroker(t *testing.T) {
	s := newShop(t)
	s.own(s.signedIn("ada", "learner"), s.addCourse(course{}))
	s.broker.Cut()
	defer s.broker.Restore()
	for s.app.Bus.Ready(t.Context()) == nil {
		time.Sleep(time.Millisecond)
	}
	report := s.audit()
	if report.Orders != 1 || len(report.Mismatches) != 0 || !report.NoBroker || !strings.Contains(report.String(), "dead letters are missing") {
		t.Errorf("%s", report)
	}
	if err := report.Err(); !errors.Is(err, messaging.ErrNoBroker) {
		t.Errorf("a script would take it for a full audit: %v", err)
	}
	s.exec("UPDATE catalog.courses SET sales = 7")
	if report := s.audit(); len(report.Mismatches) == 0 || report.Err().Error() == "" {
		t.Errorf("a mismatch is not found: %s", report)
	}
	s.exec("UPDATE catalog.courses SET sales = 1")
}

// Old events and notes are deleted. The audit then knows less, and must not take that for a mistake.
func TestTheAuditGoesOnAfterTheCleanup(t *testing.T) {
	s := newShop(t)
	ada, python := s.signedIn("ada", "learner"), s.addCourse(course{})
	s.own(ada, python)
	for _, age := range []time.Duration{91*day + time.Hour, day} { // only the events are gone, then their notes as well
		s.wait(age)
		for _, module := range s.publishers() {
			if err := module.DeleteSent(t.Context()); err != nil {
				t.Error(err)
			}
		}
		for _, module := range s.listeners() {
			if err := module.DeleteNotes(t.Context()); err != nil {
				t.Error(err)
			}
		}
		if left := s.count("SELECT count(*) FROM ordering.outbox") + s.count("SELECT count(*) FROM payments.outbox"); left != 0 {
			t.Errorf("%d events are left", left)
		}
		if report := s.audit(); report.Orders != 1 || report.Events != 0 || len(report.Moving) != 0 || report.Err() != nil {
			t.Errorf("after %s more: %s", age, report)
		}
	}
	if left := s.count("SELECT count(*) FROM learning.inbox") + s.count("SELECT count(*) FROM payments.inbox"); left != 0 {
		t.Errorf("%d notes are left", left)
	}
}
