package app_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// The provider changes its mind about a payment that has ended, and none of its reports arrives.

// inSilence does something at the provider whose reports all get lost.
func (s *shop) inSilence(happens func()) {
	s.t.Helper()
	s.webhooksWork.Store(false)
	happens()
	for range 6 { // 31 seconds, then the provider gives up
		s.wait(16 * time.Second)
	}
	s.webhooksWork.Store(true)
}

func (s *shop) refundAtProvider(order response) {
	s.fakepay.Handler().ServeHTTP(discard{}, httptest.NewRequest("POST", "/charges/"+s.charge(order).ID+"/refund", nil))
}

// isBalanced fails when the shop and the provider do not agree about the money.
func (s *shop) isBalanced() {
	s.t.Helper()
	if report := s.audit(); report.Err() != nil || len(report.Moving) > 0 {
		s.t.Errorf("%s", report)
	}
}

func TestMoneyThatWentBackInSilenceIsNoticed(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	python := s.addCourse(course{})
	order := s.own(ada, python)
	s.inSilence(func() { s.refundAtProvider(order) })
	equal(t, s.charge(order).Status, "refunded")
	s.work()
	wantState(ada, order, "completed", "captured") // nobody has asked yet

	s.clock.advance(time.Minute)
	s.work()
	wantState(ada, order, "refunded", "refunded")
	ada.get(inLibrary(python)).want(404)
	equal(t, s.sales(python), 0)
	s.isBalanced()
}

func TestMoneyTakenInSilenceForAFailedAttemptGoesBack(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	pay(ada, order, "tok_slow").want(202)
	s.webhook(event(s.charge(order).ID, "charge.failed", 1)).want(204)
	s.inSilence(func() {})
	equal(t, s.charge(order).Status, "captured")
	wantState(ada, order, "pending_payment", "failed")

	s.clock.advance(time.Minute)
	s.work()
	s.wait(time.Second)
	equal(t, s.charge(order).Status, "refunded")
	wantState(ada, order, "pending_payment", "refunded")
	s.isBalanced()
}

// The provider answers "no such charge" once, and makes the charge later.
func TestAChargeThatStartsLateIsPaidBack(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	var request atomic.Pointer[[]byte] // without an answer, nothing else orders the two sides
	s.providerAnswers(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		request.Store(&body)
		panic(http.ErrAbortHandler)
	})
	pay(ada, order, "tok_ok").want(202)
	s.providerAnswers(s.fakepay.Handler().ServeHTTP)
	s.clock.advance(121 * time.Second)
	s.work()
	wantState(ada, order, "pending_payment", "failed")

	s.inSilence(func() {
		s.fakepay.Handler().ServeHTTP(discard{}, httptest.NewRequest("POST", "/charges", bytes.NewReader(*request.Load())))
	})
	equal(t, s.charge(order).Status, "captured")
	s.clock.advance(time.Minute)
	s.work()
	s.wait(time.Second)
	equal(t, s.charge(order).Status, "refunded")
	s.isBalanced()
}

// asked counts the questions about payments. The provider answers them unless it is silent.
func (s *shop) asked() (references *[]string, silent *bool) {
	references, silent = &[]string{}, new(bool)
	s.providerAnswers(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			*references = append(*references, r.FormValue("reference"))
		}
		if *silent {
			w.WriteHeader(500)
			return
		}
		s.fakepay.Handler().ServeHTTP(w, r)
	})
	return references, silent
}

func (s *shop) nextCheck() (at *time.Time) {
	s.t.Helper()
	if err := s.dbOf("payments").QueryRow(context.Background(), "SELECT next_check_at FROM payments").Scan(&at); err != nil {
		s.t.Fatal(err)
	}
	return at
}

func TestRechecksGrowApartAndEndAfter30Days(t *testing.T) {
	s := newShop(t)
	s.own(s.signedIn("ada", "learner"), s.addCourse(course{}))
	ended := s.clock.Now()
	asked, silent := s.asked()
	var ages []time.Duration // of the payment, at each check
	for at := s.nextCheck(); at != nil && len(ages) < 50; at = s.nextCheck() {
		s.clock.advance(at.Sub(s.clock.Now()) - time.Second)
		s.work()
		equal(t, len(*asked), len(ages)) // not before its time
		s.clock.advance(time.Second)
		s.work()
		ages = append(ages, at.Sub(ended))
		equal(t, len(*asked), len(ages))
		*silent = len(ages) >= 15 && len(ages) < 18 // the last answer counts, so it is asked for until it comes
	}
	near := func(got, want time.Duration) bool { return (got - want).Abs() < time.Minute }
	if len(ages) != 19 || !near(ages[0], 2*time.Minute) || !near(ages[15], 30*day) || !near(ages[18], 30*day+6*time.Minute) {
		t.Fatalf("checked after %v", ages)
	}
	for i := 1; i < 15; i++ {
		if !near(ages[i], 2*ages[i-1]) {
			t.Errorf("checked after %s and then after %s", ages[i-1], ages[i])
		}
	}
	s.clock.advance(365 * day)
	s.work()
	equal(t, len(*asked), len(ages))
}

func TestRechecksComeAfterOpenPaymentsAndAFewAtATime(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	for range 12 {
		s.own(ada, s.addCourse(course{}))
	}
	open := buy(ada, s.addCourse(course{}))
	pay(ada, open, "tok_lost_webhook").want(202)
	s.wait(time.Second)
	s.exec("UPDATE payments SET next_check_at = next_check_at - interval '1 day' WHERE status = 'captured'") // they wait longer
	s.clock.advance(2 * time.Minute)
	asked, silent := s.asked()
	s.work()
	equal(t, len(*asked), 1+10)
	equal(t, (*asked)[0], s.charge(open).Reference)
	wantState(ada, open, "completed", "captured")
	s.work()
	equal(t, len(*asked), 1+12)

	*silent = true
	s.clock.advance(time.Hour)
	s.work()
	equal(t, len(*asked), 1+12+1) // without an answer the round ends
}

// Payments from before the rechecks have ended long ago, and the time of their next check is over.
func TestAnOldPaymentIsCheckedOnce(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	kept, returned := s.own(ada, s.addCourse(course{})), s.own(ada, s.addCourse(course{}))
	s.inSilence(func() { s.refundAtProvider(returned) })
	s.exec("UPDATE payments SET updated_at = updated_at - interval '60 days', next_check_at = next_check_at - interval '60 days'")
	asked, _ := s.asked()
	s.work()
	wantState(ada, kept, "completed", "captured")
	wantState(ada, returned, "refunded", "refunded")
	s.clock.advance(365 * day)
	s.work()
	equal(t, len(*asked), 2)
}

func TestRechecksMoveWithThePayments(t *testing.T) {
	s := newShop(t)
	s.move(false)
	ada := s.signedIn("ada", "learner")
	s.own(ada, s.addCourse(course{}))
	s.exec("UPDATE payments SET next_check_at = NULL") // its last check is over
	returned := s.own(ada, s.addCourse(course{}))
	s.inSilence(func() { s.refundAtProvider(returned) })
	s.cutover(false) // which compares the checksums
	asked, _ := s.asked()
	s.clock.advance(time.Hour)
	s.work()
	equal(t, *asked, []string{s.charge(returned).Reference})
	s.renew(ada)
	wantState(ada, returned, "refunded", "refunded")
	s.isBalanced()
}

// A backup of payments knows nothing of what came after it. The provider then reports a payment a second
// time, in a new event. The learner has the course already and keeps it.
func TestARestoredPaymentDoesNotEndAPurchase(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	course := s.addCourse(course{})
	order := s.own(ada, course)
	s.exec("UPDATE payments SET status = 'processing', next_check_at = now() - interval '1 day' WHERE order_id = $1", order.at("id"))
	s.work()
	s.wait(time.Second)
	s.work()
	wantState(ada, order, "completed", "captured")
	equal(t, s.count("SELECT count(*) FROM payments WHERE status = 'captured' AND refund_requested_at IS NULL"), 1)
	equal(t, s.sales(course), 1)
}
