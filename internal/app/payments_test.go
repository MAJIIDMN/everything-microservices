package app_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/fakepay"
)

func TestACapturedPaymentCompletesTheOrder(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{Price: 1000}), s.addCourse(course{Price: 250}))
	started := pay(ada, order, "tok_ok").want(202)
	equal(t, []any{started.at("status"), started.at("payment.status")}, []any{"pending_payment", "processing"})

	s.wait(time.Second)

	paid := ada.get(orderURL(order)).want(200)
	equal(t, []any{paid.at("status"), paid.at("payment.status")}, []any{"completed", "captured"})
	equal(t, []any{paid.at("payment.failure_code"), paid.at("expires_at")}, []any{nil, nil})
	until, err := time.Parse(time.RFC3339, paid.at("refundable_until").(string))
	if left := until.Sub(s.clock.Now()); err != nil || left > 14*24*time.Hour || left < 14*24*time.Hour-time.Minute {
		t.Errorf("refundable for %s more, %v", left, err)
	}
	charge := s.charge(order)
	equal(t, []any{charge.AmountMinor, charge.Currency}, []any{int64(1250), "USD"})
}

func TestADeclinedPaymentCanBeTriedAgain(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	pay(ada, order, "tok_declined").want(202)
	s.wait(time.Second)
	wantState(ada, order, "pending_payment", "failed")
	equal(t, ada.get(orderURL(order)).at("payment.failure_code"), any("card_declined"))

	pay(ada, order, "tok_ok").want(202)
	s.wait(time.Second)
	wantState(ada, order, "completed", "captured")
}

func TestASlowPaymentIsProcessingUntilTheProviderReports(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	pay(ada, order, "tok_slow").want(202)
	s.wait(7 * time.Second)
	wantState(ada, order, "pending_payment", "processing")
	s.wait(time.Second)
	wantState(ada, order, "completed", "captured")
}

func TestAnOrderIsPaidOnce(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	statuses := parallel(5, func(int) int { return pay(ada, order, "tok_ok").Code })
	equal(t, statuses, map[int]int{202: 1, 409: 4})
	pay(ada, order, "tok_ok").wantProblem(409, "payment_in_progress")
	s.wait(time.Second)
	pay(ada, order, "tok_ok").wantProblem(409, "order_already_paid")
	equal(t, s.count("SELECT count(*) FROM payments"), 1)
}

func TestWhatCannotBePaid(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	python := s.addCourse(course{})
	order := buy(ada, python)
	pay(s.signedIn("bob", "learner"), order, "tok_ok").wantProblem(404, "not_found")
	pay(ada, order, "tok_unknown").wantProblem(422, "validation_failed").wantFields("payment_token", "unknown")
	wantState(ada, order, "pending_payment", "failed")
	s.exec("UPDATE courses SET status = 'withdrawn' WHERE id = $1", python.ID)
	pay(ada, order, "tok_ok").wantProblem(409, "course_unavailable")
	s.clock.advance(30 * time.Minute)
	s.renew(ada)
	pay(ada, order, "tok_ok").wantProblem(409, "order_not_payable")
}

func TestACourseIsBoughtOnce(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	python := s.addCourse(course{Price: 1000})
	waiting := buy(ada, python)
	paid := buy(ada, python)
	fillCart(ada, python)
	pay(ada, paid, "tok_ok").want(202)
	s.wait(time.Second)
	ada.do("PUT", inCart(python.ID), nil).wantProblem(409, "already_enrolled")
	pay(ada, waiting, "tok_ok").wantProblem(409, "already_enrolled")
	// It went into the cart before it was paid.
	order(ada, 1000, uuid.NewString()).wantProblem(409, "already_enrolled")
}

func TestACourseWithdrawnDuringThePaymentLeadsToARefund(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	kept, withdrawn := s.addCourse(course{}), s.addCourse(course{})
	order := buy(ada, kept, withdrawn)
	pay(ada, order, "tok_ok").want(202)
	s.exec("UPDATE courses SET status = 'withdrawn' WHERE id = $1", withdrawn.ID)
	s.wait(time.Second)
	wantState(ada, order, "refund_pending", "captured")
	// Nothing was granted, so the other course can be bought again.
	fillCart(ada, kept)
}

func TestTheSecondOfTwoPaymentsForOneCourseIsRefunded(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	python := s.addCourse(course{})
	first, second := buy(ada, python), buy(ada, python)
	pay(ada, first, "tok_ok").want(202)
	pay(ada, second, "tok_ok").want(202)
	s.wait(time.Second)
	wantState(ada, first, "completed", "captured")
	wantState(ada, second, "refund_pending", "captured")
	equal(t, s.sales(python), 1)
}

func TestTwoOrdersPaidAtTheSameMomentGrantTheCourseOnce(t *testing.T) {
	s := newShop(t)
	python, design := s.addCourse(course{}), s.addCourse(course{})
	const learners = 10 // one pair of webhooks alone may miss each other
	var charges []string
	for number := range learners {
		learner := s.signedIn(strconv.Itoa(number), "learner")
		for _, order := range []response{buy(learner, python, design), buy(learner, design, python)} {
			pay(learner, order, "tok_slow").want(202)
			charges = append(charges, s.charge(order).ID)
		}
	}
	statuses := parallel(len(charges), func(n int) int { return s.webhook(event(charges[n], "charge.captured", n)).Code })
	equal(t, statuses, map[int]int{204: 2 * learners})
	equal(t, s.count("SELECT count(*) FROM orders WHERE status = 'completed'"), learners)
	equal(t, s.count("SELECT count(*) FROM orders WHERE status = 'refund_pending'"), learners)
	equal(t, []int{s.sales(python), s.sales(design)}, []int{learners, learners})
}

func TestAnUnreachableProviderKeepsTheOrder(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	online := s.provider.URL
	s.provider.URL = "http://127.0.0.1:1"
	answer := pay(ada, order, "tok_ok").wantProblem(503, "payments_unavailable")
	equal(t, answer.Header().Get("Retry-After"), "30")
	s.provider.URL = online
	pay(ada, order, "tok_ok").want(202)
	s.wait(time.Second)
	wantState(ada, order, "completed", "captured")
}

func TestWithoutAClearAnswerThePaymentStaysOpen(t *testing.T) {
	// The provider may have the charge, so a second one would be a risk.
	for name, answer := range map[string]http.HandlerFunc{
		"error":      func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) },
		"no answer":  func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		"unreadable": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newShop(t)
			ada := s.signedIn("ada", "learner")
			order := buy(ada, s.addCourse(course{}))
			s.providerAnswers(answer)
			pay(ada, order, "tok_ok").want(202)
			wantState(ada, order, "pending_payment", "processing")
		})
	}
}

func TestAWebhookMayOvertakeTheAnswerOfTheProvider(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	s.providerAnswers(func(w http.ResponseWriter, r *http.Request) {
		s.fakepay.Handler().ServeHTTP(w, r)
		s.wait(time.Second) // the answer above is still in the buffer
	})
	equal(t, pay(ada, order, "tok_ok").want(202).at("status"), any("completed"))
}

func TestALearnerWhoLeavesDoesNotBreakThePayment(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	ctx, leave := context.WithCancel(context.Background())
	s.providerAnswers(func(w http.ResponseWriter, r *http.Request) {
		leave()
		s.fakepay.Handler().ServeHTTP(w, r)
	})
	id := uuid.MustParse(order.at("id").(string))
	if _, err := s.app.Ordering.Pay(ctx, ada.identity.UserID, id, "tok_ok"); err != nil {
		t.Error(err)
	}
	s.wait(time.Second)
	wantState(ada, order, "completed", "captured")
}

func event(chargeID, kind string, number int) map[string]any {
	return map[string]any{"id": "evt_test_" + strconv.Itoa(number), "type": kind, "charge_id": chargeID,
		"created_at": "2027-01-05T10:15:30Z"}
}

const webhookPath = "/v1/payments/webhook"

// webhook sends an event as the provider does.
func (s *shop) webhook(event map[string]any) response {
	s.t.Helper()
	body, err := json.Marshal(event)
	if err != nil {
		s.t.Fatal(err)
	}
	return s.signedWebhook(body, webhookSecret, strconv.FormatInt(s.clock.Now().Unix(), 10))
}

func (s *shop) signedWebhook(body []byte, secret, timestamp string) response {
	s.t.Helper()
	return s.guest().do("POST", webhookPath, body,
		"X-Provider-Timestamp", timestamp, "X-Provider-Signature", fakepay.Sign(secret, timestamp, body))
}

func TestARepeatedEventChangesNothing(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	python := s.addCourse(course{})
	order := buy(ada, python)
	pay(ada, order, "tok_slow").want(202)
	captured := event(s.charge(order).ID, "charge.captured", 1)
	statuses := parallel(8, func(int) int { return s.webhook(captured).Code })
	equal(t, statuses, map[int]int{204: 8})
	before := ada.get(orderURL(order)).want(200)
	equal(t, before.at("status"), any("completed"))
	s.clock.advance(time.Minute)
	s.webhook(captured).want(204)
	equal(t, ada.get(orderURL(order)).JSON, before.JSON)
	equal(t, s.sales(python), 1)
}

func TestAFinalStateIgnoresLateEvents(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	pay(ada, order, "tok_slow").want(202)
	s.webhook(event(s.charge(order).ID, "charge.captured", 1)).want(204)
	s.webhook(event(s.charge(order).ID, "charge.failed", 2)).want(204)
	wantState(ada, order, "completed", "captured")
}

func TestAWebhookNeedsAFreshAndValidSignature(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	pay(ada, order, "tok_slow").want(202)
	body, _ := json.Marshal(event(s.charge(order).ID, "charge.captured", 1))
	ago := func(seconds int64) string { return strconv.FormatInt(s.clock.Now().Unix()-seconds, 10) }

	for what, answer := range map[string]response{
		"another secret": s.signedWebhook(body, "another secret of 32 bytes or more", ago(0)),
		"too old":        s.signedWebhook(body, webhookSecret, ago(302)),
		"in the future":  s.signedWebhook(body, webhookSecret, ago(-302)),
		"400 digits":     s.signedWebhook(body, webhookSecret, strings.Repeat("9", 400)),
		"-400 digits":    s.signedWebhook(body, webhookSecret, "-"+strings.Repeat("9", 400)),
		"zeros":          s.guest().do("POST", webhookPath, body, "X-Provider-Timestamp", ago(0), "X-Provider-Signature", strings.Repeat("0", 64)),
		"not ASCII":      s.guest().do("POST", webhookPath, body, "X-Provider-Timestamp", ago(0), "X-Provider-Signature", "é"),
		// The signature comes first: nobody else learns what a valid body looks like.
		"not JSON": s.guest().do("POST", webhookPath, []byte("not json"), "X-Provider-Timestamp", ago(0), "X-Provider-Signature", "0"),
	} {
		if answer.Code != 401 || answer.JSON["code"] != "unauthenticated" {
			t.Errorf("%s: got %d %s", what, answer.Code, answer.Body)
		}
	}
	wantState(ada, order, "pending_payment", "processing")
	s.signedWebhook(body, webhookSecret, ago(299)).want(204)
	wantState(ada, order, "completed", "captured")
}

func TestASignedWebhookIsStillValidated(t *testing.T) {
	s := newShop(t)
	now := strconv.FormatInt(s.clock.Now().Unix(), 10)
	s.signedWebhook([]byte("not json"), webhookSecret, now).wantProblem(422, "validation_failed")
	s.webhook(event("ch_1", "charge.disputed", 1)).wantProblem(422, "validation_failed").wantFields("type", "not_allowed")
	wrong := event("ch_1", "charge.captured", 1)
	wrong["created_at"], wrong["failure_code"] = "yesterday", 5
	delete(wrong, "charge_id")
	s.webhook(wrong).wantProblem(422, "validation_failed").wantFields(
		"charge_id", "required", "failure_code", "invalid_format", "created_at", "invalid_format")

	// The provider may add fields. One that is null is the same as none.
	extended := event("ch_1", "charge.captured", 1)
	extended["livemode"], extended["failure_code"] = false, nil
	s.webhook(extended).want(204)
}

func TestSalesCountPaidCourses(t *testing.T) {
	s := newShop(t)
	python := s.addCourse(course{})
	s.own(s.signedIn("ada", "learner"), python)
	s.own(s.signedIn("bob", "learner"), python)
	equal(t, s.sales(python), 2)
}
