package app_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// What happens when nobody watches: expiry, lost webhooks and refunds.

// settle runs the job in both places. The one that payments has left does nothing.
func (s *shop) settle(ctx context.Context) error {
	err := s.app.Payments.Settle(ctx)
	if !s.service.stopped.Load() {
		err = errors.Join(err, s.service.app.Payments.Settle(ctx))
	}
	return err
}

// work runs one round of the background jobs.
func (s *shop) work() {
	s.t.Helper()
	ctx := context.Background()
	if err := errors.Join(s.app.Ordering.ExpireOrders(ctx), s.app.Ordering.EndLostAttempts(ctx), s.settle(ctx), s.app.Identity.DeleteExpired(ctx)); err != nil {
		s.t.Error(err)
	}
	s.deliver()
}

func askRefund(c *client, order response) response {
	c.t.Helper()
	return c.do("POST", orderURL(order)+"/refund", map[string]any{"reason": "Not for me"})
}

func cancel(c *client, order response) response {
	c.t.Helper()
	return c.do("POST", orderURL(order)+"/cancel", nil)
}

func TestAnUnpaidOrderIsCancelledAfter30Minutes(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	s.clock.advance(30*time.Minute - 10*time.Second)
	s.renew(ada)
	s.work()
	wantState(ada, order, "pending_payment", "")
	s.clock.advance(10 * time.Second)
	s.work()
	wantState(ada, order, "cancelled", "")
	equal(t, ada.get(orderURL(order)).at("expires_at"), nil)
	equal(t, s.count("SELECT count(*) FROM ordering.outbox WHERE type = 'OrderCancelled'"), 1)
	pay(ada, order, "tok_ok").wantProblem(409, "order_not_payable")
}

func TestACaptureAfterTheExpiryIsRefunded(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	python := s.addCourse(course{})
	order := buy(ada, python)
	s.clock.advance(29 * time.Minute)
	s.renew(ada)
	pay(ada, order, "tok_slow").want(202)
	// The provider is slow, its report comes after the expiry.
	s.clock.advance(time.Minute)
	if err := s.app.Ordering.ExpireOrders(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantState(ada, order, "cancelled", "processing")
	s.wait(0)
	wantState(ada, order, "cancelled", "captured")
	s.work()
	s.wait(time.Second)
	wantState(ada, order, "cancelled", "refunded")
	fillCart(ada, python)
}

func TestALostWebhookIsFoundByAsking(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	pay(ada, order, "tok_lost_webhook").want(202)
	s.wait(110 * time.Second)
	s.work()
	wantState(ada, order, "pending_payment", "processing") // two minutes are not over
	s.wait(10 * time.Second)
	s.work()
	wantState(ada, order, "completed", "captured")
}

func TestAPaymentWithoutAnAnswerIsSettled(t *testing.T) {
	for name, arrived := range map[string]bool{"it arrived": true, "it was lost": false} {
		t.Run(name, func(t *testing.T) {
			s := newShop(t)
			ada := s.signedIn("ada", "learner")
			order := buy(ada, s.addCourse(course{}))
			s.providerAnswers(func(w http.ResponseWriter, r *http.Request) {
				if arrived {
					s.fakepay.Handler().ServeHTTP(w, r)
				}
				panic(http.ErrAbortHandler)
			})
			pay(ada, order, "tok_ok").want(202)
			s.providerAnswers(s.fakepay.Handler().ServeHTTP)
			s.wait(121 * time.Second)
			s.work()
			if arrived {
				wantState(ada, order, "completed", "captured")
				return
			}
			wantState(ada, order, "pending_payment", "failed")
			equal(t, ada.get(orderURL(order)).at("payment.failure_code"), any("not_received"))
			pay(ada, order, "tok_ok").want(202)
		})
	}
}

// The provider hangs and comes back. Whoever paid in the meantime is not left waiting for minutes.
func TestAFrozenProviderDelaysAnOrderForSecondsOnly(t *testing.T) {
	for name, arrived := range map[string]bool{"it arrived": true, "it is still on its way": false} {
		t.Run(name, func(t *testing.T) {
			s := newShop(t)
			ada := s.signedIn("ada", "learner")
			order, refund := buy(ada, s.addCourse(course{})), s.own(ada, s.addCourse(course{}))
			var late atomic.Pointer[http.Request] // without an answer, nothing else orders the two sides
			s.providerAnswers(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				if r.Method == "POST" && r.URL.Path == "/charges" {
					call := httptest.NewRequest(r.Method, r.URL.Path, bytes.NewReader(body))
					late.Store(call)
					if arrived {
						s.fakepay.Handler().ServeHTTP(httptest.NewRecorder(), call)
					}
				}
				panic(http.ErrAbortHandler)
			})
			pay(ada, order, "tok_ok").want(202)
			askRefund(ada, refund).want(202)
			for range 3 { // it still hangs
				s.wait(11 * time.Second)
				_ = s.settle(context.Background())
			}
			wantState(ada, order, "pending_payment", "processing")
			wantState(ada, refund, "refund_pending", "captured")

			s.providerAnswers(s.fakepay.Handler().ServeHTTP)
			s.wait(11 * time.Second)
			s.work()
			s.wait(time.Second) // the refund takes a moment
			wantState(ada, refund, "refunded", "refunded")
			if !arrived {
				// The provider knows nothing yet. That is no proof, so the attempt stays open.
				wantState(ada, order, "pending_payment", "processing")
				s.fakepay.Handler().ServeHTTP(httptest.NewRecorder(), late.Load())
				s.wait(11 * time.Second)
				s.work()
			}
			wantState(ada, order, "completed", "captured")
			equal(t, len(s.fakepay.Charges()), 2)
		})
	}
}

// The provider has trouble with one payment. The others do not wait behind it.
func TestAPaymentWithoutAnAnswerDoesNotHoldUpTheNext(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	broken := buy(ada, s.addCourse(course{}))
	pay(ada, broken, "tok_lost_webhook").want(202)
	s.clock.advance(time.Second) // so that the worker comes to it first
	next := buy(ada, s.addCourse(course{}))
	pay(ada, next, "tok_lost_webhook").want(202)
	reference := s.charge(broken).Reference
	s.providerAnswers(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("reference") == reference {
			w.WriteHeader(500)
			return
		}
		s.fakepay.Handler().ServeHTTP(w, r)
	})
	s.wait(121 * time.Second)
	s.work() // one round
	wantState(ada, broken, "pending_payment", "processing")
	wantState(ada, next, "completed", "captured")
}

func TestAnOutageOfTheProviderDelaysTheSettlement(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	pay(ada, order, "tok_lost_webhook").want(202)
	online := s.provider.URL

	s.provider.URL = "http://127.0.0.1:1"
	s.wait(121 * time.Second)
	if err := s.settle(context.Background()); err == nil {
		t.Error("nobody hears about the outage")
	}
	wantState(ada, order, "pending_payment", "processing")

	s.providerAnswers(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) })
	s.wait(121 * time.Second)
	s.work()
	wantState(ada, order, "pending_payment", "processing")

	s.provider.URL = online
	s.wait(121 * time.Second)
	s.work()
	wantState(ada, order, "completed", "captured")
}

func TestARefundWithin14DaysTakesTheAccessBack(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	python := s.addCourse(course{})
	order := s.own(ada, python)
	equal(t, s.sales(python), 1)
	s.clock.advance(14*day - time.Hour)
	s.renew(ada)
	asked := askRefund(ada, order).want(202)
	equal(t, []any{asked.at("status"), asked.at("refundable_until")}, []any{"refund_pending", nil})
	equal(t, askRefund(ada, order).want(202).JSON, asked.JSON)

	s.work()
	s.wait(time.Second)
	wantState(ada, order, "refunded", "refunded")
	equal(t, s.sales(python), 0)
	askRefund(ada, order).wantProblem(409, "refund_not_allowed")

	s.own(ada, python)
	equal(t, s.sales(python), 1)
}

func TestARefundReachesTheProviderAfterAnOutage(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order := s.own(ada, s.addCourse(course{}))
	askRefund(ada, order).want(202)
	s.providerAnswers(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) })
	s.work()
	wantState(ada, order, "refund_pending", "captured")
	s.providerAnswers(s.fakepay.Handler().ServeHTTP)
	s.wait(121 * time.Second)
	s.work()
	s.wait(time.Second)
	wantState(ada, order, "refunded", "refunded")
}

func TestALostRefundWebhookIsFoundByAsking(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order := s.own(ada, s.addCourse(course{}))
	askRefund(ada, order).want(202)
	s.webhooksWork.Store(false)
	s.work()
	s.wait(time.Second)
	wantState(ada, order, "refund_pending", "captured")
	s.clock.advance(2 * time.Minute)
	s.work()
	wantState(ada, order, "refunded", "refunded")
}

func TestWhatCannotBeRefunded(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order := s.own(ada, s.addCourse(course{}))
	askRefund(ada, buy(ada, s.addCourse(course{}))).wantProblem(409, "refund_not_allowed")
	askRefund(s.signedIn("bob", "learner"), order).wantProblem(404, "not_found")
	ada.do("POST", orderURL(order)+"/refund", map[string]any{"reason": ""}).wantProblem(422, "validation_failed")
	s.clock.advance(14 * day)
	s.renew(ada)
	late := askRefund(ada, order).wantProblem(409, "refund_not_allowed")
	if !strings.Contains(late.at("detail").(string), "14 days") {
		t.Errorf("the reason is missing: %s", late.Body)
	}
	wantState(ada, order, "completed", "captured")
}

func TestAnOrderThatCannotBeDeliveredEndsRefunded(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	python := s.addCourse(course{})
	order := buy(ada, python)
	pay(ada, order, "tok_ok").want(202)
	s.setStatus(python, "withdrawn")
	s.wait(time.Second)
	s.work()
	s.wait(time.Second)
	wantState(ada, order, "refunded", "refunded")
	equal(t, s.sales(python), 0)
}

func TestParallelWorkersAndRequestsRefundOnce(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	python := s.addCourse(course{})
	order := s.own(ada, python)
	statuses := parallel(12, func(number int) int {
		if number%2 == 0 {
			s.work()
			return 0
		}
		return askRefund(ada, order).Code
	})
	equal(t, statuses, map[int]int{0: 6, 202: 6})
	s.work()
	s.wait(time.Second)
	wantState(ada, order, "refunded", "refunded")
	equal(t, s.sales(python), 0)
	equal(t, s.count("SELECT count(*) FROM provider_events WHERE type = 'charge.refunded'"), 1)
}

func TestMoneyTakenForAFailedAttemptGoesBack(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	pay(ada, order, "tok_slow").want(202)
	failed := event(s.charge(order).ID, "charge.failed", 1)
	failed["failure_code"] = "timeout"
	s.webhook(failed).want(204)
	wantState(ada, order, "pending_payment", "failed")
	s.wait(8 * time.Second) // the provider takes the money after all
	s.work()
	s.wait(time.Second)
	equal(t, s.charge(order).Status, "refunded")
	wantState(ada, order, "pending_payment", "refunded")
	equal(t, ada.get(orderURL(order)).at("payment.failure_code"), any("timeout"))
	pay(ada, order, "tok_ok").want(202)
}

func TestARefundOfAnEarlierAttemptKeepsThePaidOrder(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	python := s.addCourse(course{})
	order := buy(ada, python)
	pay(ada, order, "tok_slow").want(202)
	first := s.charge(order)
	s.webhook(event(first.ID, "charge.failed", 1)).want(204)
	pay(ada, order, "tok_ok").want(202)
	s.wait(time.Second)
	wantState(ada, order, "completed", "captured")

	s.wait(8 * time.Second)
	s.work()
	s.wait(time.Second)
	equal(t, s.count("SELECT count(*) FROM payments WHERE provider_ref = $1 AND status = 'refunded'", first.ID), 1)
	wantState(ada, order, "completed", "captured")
	equal(t, s.sales(python), 1)
}

func TestCancelling(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	cancel(s.signedIn("bob", "learner"), order).wantProblem(404, "not_found")
	pay(ada, order, "tok_declined").want(202)
	cancel(ada, order).wantProblem(409, "payment_in_progress")
	s.wait(time.Second)
	cancelled := cancel(ada, order).want(200)
	equal(t, cancelled.at("status"), any("cancelled"))
	equal(t, cancel(ada, order).want(200).JSON, cancelled.JSON)
	equal(t, s.count("SELECT count(*) FROM ordering.outbox WHERE type = 'OrderCancelled'"), 1)
	cancel(ada, s.own(ada, s.addCourse(course{}))).wantProblem(409, "order_already_paid")
}

func TestPayingAndCancellingAtOnceHasOneWinner(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	for range 5 {
		order := buy(ada, s.addCourse(course{}))
		statuses := parallel(2, func(number int) int {
			if number == 0 {
				return cancel(ada, order).Code
			}
			return pay(ada, order, "tok_ok").Code
		})
		if statuses[409] != 1 {
			t.Errorf("got %v", statuses)
		}
	}
}

func TestOldTokensAndAttemptsAreDeleted(t *testing.T) {
	s := newShop(t)
	ada := s.signUp("ada@example.com", "learner")
	ada.do("POST", "/v1/auth/login", map[string]any{"email": "ada@example.com", "password": "wrong password"}).want(401)
	s.work()
	equal(t, s.count("SELECT count(*) FROM refresh_tokens"), 1)
	s.clock.advance(31 * day)
	s.work()
	equal(t, s.count("SELECT count(*) FROM refresh_tokens"), 0)
	equal(t, s.count("SELECT count(*) FROM rate_limit_hits"), 0)
}

func TestAPaymentThatCannotBeSettledDoesNotHoldUpOthers(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	broken, fine := buy(ada, s.addCourse(course{})), buy(ada, s.addCourse(course{}))
	pay(ada, broken, "tok_lost_webhook").want(202)
	s.clock.advance(time.Second)
	pay(ada, fine, "tok_lost_webhook").want(202)
	s.wait(2 * time.Minute)
	s.exec("UPDATE payments SET provider_ref = NULL")
	// The charge of the first payment seems to belong to another one.
	s.exec("UPDATE payments SET provider_ref = $1 WHERE order_id = $2", s.charge(broken).ID, fine.at("id"))
	if err := s.settle(context.Background()); err == nil {
		t.Error("nobody hears about the broken payment")
	}
	s.work()
	wantState(ada, fine, "completed", "captured")
}
