package app_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

// What happens between the steps of a purchase, and when their events arrive late, twice or in
// another order. In these tests nothing is delivered unless they say so.

func newSlowShop(t *testing.T) *shop {
	s := newShop(t)
	s.eventsWait.Store(true)
	return s
}

func (s *shop) bring(from ...string) {
	s.t.Helper()
	if err := s.deliverFrom(context.Background(), from...); err != nil {
		s.t.Error(err)
	}
}

// hold keeps the waiting events of one type back until release.
func (s *shop) hold(eventType string) {
	s.t.Helper()
	for _, module := range []string{"catalog", "ordering", "payments", "learning"} {
		s.exec("UPDATE "+module+".outbox SET next_attempt_at = 'infinity' WHERE published_at IS NULL AND type = $1", eventType)
	}
}

func (s *shop) release() {
	s.t.Helper()
	for _, module := range []string{"catalog", "ordering", "payments", "learning"} {
		s.exec("UPDATE " + module + ".outbox SET next_attempt_at = occurred_at WHERE published_at IS NULL")
	}
	s.deliver()
}

// paid returns an order whose payment was captured, before anybody else heard of it.
func (s *shop) paid(c *client, courses ...course) (order response, chargeID string) {
	s.t.Helper()
	order = buy(c, courses...)
	pay(c, order, "tok_ok").want(202)
	s.wait(time.Second)
	return order, s.charge(order).ID
}

func TestAPurchaseIsVisibleStepByStep(t *testing.T) {
	s := newSlowShop(t)
	ada := s.signedIn("ada", "learner")
	python := s.addCourse(course{})
	order, _ := s.paid(ada, python)
	wantState(ada, order, "pending_payment", "processing")
	s.bring("payments")
	wantState(ada, order, "paid", "captured")
	ada.get(inLibrary(python)).want(404)
	// The course is as good as owned, and nothing can be undone in between.
	ada.do("PUT", inCart(python.ID), nil).wantProblem(409, "already_enrolled")
	cancel(ada, order).wantProblem(409, "order_already_paid")
	askRefund(ada, order).wantProblem(409, "refund_not_allowed")
	s.bring("ordering")
	wantState(ada, order, "paid", "captured")
	ada.get(inLibrary(python)).want(200)
	s.bring("learning")
	wantState(ada, order, "completed", "captured")
}

func TestAnImpossibleDeliveryIsUndoneStepByStep(t *testing.T) {
	s := newSlowShop(t)
	ada := s.signedIn("ada", "learner")
	python := s.addCourse(course{})
	order, _ := s.paid(ada, python)
	s.setStatus(python, "withdrawn")
	s.bring("payments", "ordering")
	wantState(ada, order, "paid", "captured")
	s.bring("learning")
	wantState(ada, order, "refund_pending", "captured")
	s.bring("ordering")
	s.work()
	s.wait(time.Second)
	wantState(ada, order, "refund_pending", "captured")
	s.bring("payments")
	wantState(ada, order, "refunded", "refunded")
	ada.get(inLibrary(python)).want(404)
	equal(t, s.sales(python), 0)
}

func TestEveryEventMayArriveTwice(t *testing.T) {
	s := newShop(t)
	ada, bob := s.signedIn("ada", "learner"), s.signedIn("bob", "learner")
	python := s.addCourse(course{})
	kept, returned := s.own(ada, python), s.own(bob, python)
	askRefund(bob, returned).want(202)
	s.work()
	s.wait(time.Second)
	for range 2 {
		wantState(ada, kept, "completed", "captured")
		wantState(bob, returned, "refunded", "refunded")
		equal(t, s.sales(python), 1)
		equal(t, s.count("SELECT sales FROM recommendations.courses WHERE id = $1", python.ID), 1)
		for _, module := range []string{"catalog", "ordering", "payments", "learning"} {
			s.exec("UPDATE " + module + ".outbox SET published_at = NULL, next_attempt_at = occurred_at")
		}
		s.deliver()
		s.work()
	}
}

func TestARefundMayOvertakeTheDelivery(t *testing.T) {
	s := newSlowShop(t)
	ada := s.signedIn("ada", "learner")
	python := s.addCourse(course{})
	order, chargeID := s.paid(ada, python)
	s.bring("payments")
	// The provider takes the payment back by itself. Learning hears of it before it hears of the order.
	s.webhook(event(chargeID, "charge.refunded", 2)).want(204)
	s.bring("payments")
	wantState(ada, order, "paid", "refunded")
	s.deliver()
	wantState(ada, order, "refunded", "refunded")
	ada.get(inLibrary(python)).want(404)
	equal(t, s.sales(python), 0)
	fillCart(ada, python) // it can be bought again
}

func TestARefundMayOvertakeItsCapture(t *testing.T) {
	s := newSlowShop(t)
	ada := s.signedIn("ada", "learner")
	python := s.addCourse(course{})
	order, chargeID := s.paid(ada, python)
	s.hold("PaymentCaptured")
	s.webhook(event(chargeID, "charge.refunded", 2)).want(204)
	s.deliver()
	wantState(ada, order, "pending_payment", "refunded")
	s.release()
	wantState(ada, order, "pending_payment", "refunded")
	ada.get(inLibrary(python)).want(404)

	pay(ada, order, "tok_ok").want(202)
	s.wait(time.Second)
	s.deliver()
	wantState(ada, order, "completed", "captured")
}

// The capture of a payment that is refunded already arrives while the learner pays again. The
// random runs found this one: the order waited for ever for a refund that was long done.
func TestALateCaptureOfARefundedPaymentStillEnds(t *testing.T) {
	s := newSlowShop(t)
	ada := s.signedIn("ada", "learner")
	python := s.addCourse(course{})
	order, chargeID := s.paid(ada, python)
	s.hold("PaymentCaptured")
	s.webhook(event(chargeID, "charge.refunded", 2)).want(204)
	s.deliver()
	pay(ada, order, "tok_ok").want(202)
	s.release()
	for range 3 { // the second payment comes in, and goes back
		s.wait(time.Second)
		s.work()
	}
	wantState(ada, order, "refunded", "refunded")
	equal(t, s.charge(order).Status, "refunded")
	fillCart(ada, python)
}

// The provider took the money of a failed attempt and gave it back, before the order heard of the failure.
func TestAFailureMayArriveAfterTheRefund(t *testing.T) {
	s := newSlowShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	pay(ada, order, "tok_slow").want(202)
	chargeID := s.charge(order).ID
	s.webhook(event(chargeID, "charge.failed", 1)).want(204)
	s.hold("PaymentFailed")
	s.webhook(event(chargeID, "charge.captured", 2)).want(204)
	s.webhook(event(chargeID, "charge.refunded", 3)).want(204)
	s.deliver()
	wantState(ada, order, "pending_payment", "refunded")
	s.release()
	wantState(ada, order, "pending_payment", "refunded")
}

// Two attempts for one order take money, and the order cannot be delivered. It is refunded when the
// money of the second one is back, and not when that of the first one is.
func TestTheRefundOfAnEarlierAttemptDoesNotEndTheOrder(t *testing.T) {
	s := newSlowShop(t)
	ada := s.signedIn("ada", "learner")
	python := s.addCourse(course{})
	order := buy(ada, python)
	pay(ada, order, "tok_slow").want(202)
	first := s.charge(order).ID
	s.webhook(event(first, "charge.failed", 1)).want(204)
	s.deliver()
	pay(ada, order, "tok_ok").want(202)
	s.wait(time.Second)
	s.setStatus(python, "withdrawn")
	s.deliver()
	wantState(ada, order, "refund_pending", "captured")
	s.webhook(event(first, "charge.captured", 2)).want(204)
	s.webhook(event(first, "charge.refunded", 3)).want(204)
	s.deliver()
	wantState(ada, order, "refund_pending", "captured")
	s.work()
	s.wait(time.Second)
	s.deliver()
	wantState(ada, order, "refunded", "refunded")
}

func TestARevocationMayOvertakeItsGrant(t *testing.T) {
	s := newSlowShop(t)
	ada := s.signedIn("ada", "learner")
	python := s.addCourse(course{})
	order, chargeID := s.paid(ada, python)
	s.bring("payments", "ordering")
	s.hold("EnrolmentGranted")
	s.webhook(event(chargeID, "charge.refunded", 2)).want(204)
	s.deliver()
	wantState(ada, order, "refunded", "refunded")
	s.release()
	s.replay() // a count below 0 was refused five times
	wantState(ada, order, "refunded", "refunded")
	equal(t, s.sales(python), 0)
	equal(t, s.count("SELECT sales FROM recommendations.courses WHERE id = $1", python.ID), 0)
}

func TestARefundAndADeliveryAtTheSameMomentLeaveNoAccess(t *testing.T) {
	s := newSlowShop(t)
	python := s.addCourse(course{})
	const learners = 10
	var orders []response
	var clients []*client
	for number := range learners {
		c := s.signedIn(string(rune('a'+number)), "learner")
		order := buy(c, python)
		pay(c, order, "tok_slow").want(202)
		chargeID := s.charge(order).ID
		s.webhook(event(chargeID, "charge.captured", 2*number)).want(204)
		s.bring("payments")
		s.webhook(event(chargeID, "charge.refunded", 2*number+1)).want(204)
		clients, orders = append(clients, c), append(orders, order)
	}
	parallel(8, func(number int) int {
		if number%2 == 0 {
			s.bring("payments")
		} else {
			s.bring("ordering")
		}
		return 0
	})
	s.deliver()
	s.replay()
	for i, c := range clients {
		wantState(c, orders[i], "refunded", "refunded")
	}
	equal(t, s.count("SELECT count(*) FROM enrolments WHERE status = 'active'"), 0)
	equal(t, s.sales(python), 0)
}

// The process dies after the order was reserved and before payments heard of it.
func TestAnAttemptThatNeverReachedPaymentsEnds(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	s.exec(`UPDATE orders SET payment_id = gen_random_uuid(), payment_status = 'processing', payment_started_at = $1`, s.clock.Now())
	s.work()
	wantState(ada, order, "pending_payment", "processing") // it may still be on its way
	s.clock.advance(61 * time.Second)
	s.work()
	wantState(ada, order, "pending_payment", "failed")
	pay(ada, order, "tok_ok").want(202)
	s.wait(time.Second)
	wantState(ada, order, "completed", "captured")
}

func TestALongPaymentIsNotTakenForLost(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	s.providerAnswers(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	pay(ada, order, "tok_ok").want(202)
	s.clock.advance(90 * time.Second)
	if err := errors.Join(s.app.Ordering.EndLostAttempts(context.Background())); err != nil {
		t.Error(err)
	}
	wantState(ada, order, "pending_payment", "processing")
}

func TestOlderNewsAboutACourseChangesNothing(t *testing.T) {
	s := newSlowShop(t)
	grace, ada, bob := s.signedIn("grace", "instructor"), s.signedIn("ada", "learner"), s.signedIn("bob", "learner")
	written := draft(grace, nil)
	python := course{ID: written.at("id").(string)}
	published := grace.do("POST", ownURL(written)+"/publish", nil).want(200)
	s.deliver()
	for _, learner := range []*client{ada, bob} {
		s.paid(learner, python)
		s.deliver()
	}
	changed := grace.do("PUT", ownURL(written), updateBody(published, map[string]any{"title": "Second"})).want(200)
	review(ada, python, 1, "Bad").want(201)
	s.hold("CourseUpdated")
	s.hold("ReviewPosted")
	grace.do("PUT", ownURL(written), updateBody(changed, map[string]any{"title": "Third"})).want(200)
	review(bob, python, 5, "Good").want(201)
	s.deliver()
	for range 2 {
		for _, list := range []string{"/v1/courses", "/v1/recommendations"} {
			card := s.guest().get(list).at("items.0")
			equal(t, []any{dig(t, card, "title"), dig(t, card, "rating.average"), dig(t, card, "rating.count")}, []any{"Third", 3.0, 2.0})
		}
		s.release()
	}
	equal(t, s.count("SELECT count(*) FROM learning.outbox WHERE published_at IS NULL"), 0)
}
