package app_test

import (
	"testing"

	"github.com/google/uuid"
)

func TestTheCartAddsUpCurrentPrices(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	equal(t, ada.get("/v1/cart").want(200).JSON, map[string]any{
		"items": []any{}, "total": map[string]any{"amount_minor": 0.0, "currency": "USD"}})
	first, second := s.addCourse(course{Title: "First", Price: 1000}), s.addCourse(course{Title: "Second", Price: 250})
	fillCart(ada, first, second, first)
	s.exec("UPDATE courses SET price_minor = 300 WHERE id = $1", second.ID)
	cart := ada.get("/v1/cart").want(200)
	equal(t, cart.each("items", "course.title"), []any{"First", "Second"})
	equal(t, cart.each("items", "available"), []any{true, true})
	equal(t, cart.at("total.amount_minor"), 1300.0)

	cart = ada.do("DELETE", inCart(first.ID), nil).want(200)
	equal(t, cart.each("items", "course.title"), []any{"Second"})
	equal(t, cart.at("total.amount_minor"), 300.0)
	ada.do("DELETE", inCart(first.ID), nil).want(200)
}

func TestAWithdrawnCourseStaysVisibleButDoesNotCount(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	withdrawn := s.addCourse(course{})
	fillCart(ada, withdrawn, s.addCourse(course{Price: 100}))
	s.exec("UPDATE courses SET status = 'withdrawn' WHERE id = $1", withdrawn.ID)
	cart := ada.get("/v1/cart").want(200)
	equal(t, cart.each("items", "available"), []any{false, true})
	equal(t, cart.at("total.amount_minor"), 100.0)
	order(ada, 100, uuid.NewString()).wantProblem(409, "course_unavailable")
}

func TestWhatCannotGoIntoACart(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	ada.do("PUT", inCart(s.addCourse(course{Status: "draft"}).ID), nil).wantProblem(404, "not_found")
	ada.do("PUT", inCart(uuid.NewString()), nil).wantProblem(404, "not_found")
	ada.do("PUT", inCart(s.addCourse(course{Status: "withdrawn"}).ID), nil).wantProblem(409, "course_unavailable")
}

func TestAnOrderCopiesTitlesAndPricesAndEmptiesTheCart(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	first := s.addCourse(course{Title: "First", Price: 1000})
	fillCart(ada, first, s.addCourse(course{Title: "Second", Price: 250}))
	created := order(ada, 1250, uuid.NewString()).want(201)
	equal(t, created.at("status"), "pending_payment")
	equal(t, created.at("total.amount_minor"), 1250.0)
	equal(t, []any{created.at("payment"), created.at("refundable_until")}, []any{nil, nil})
	if created.at("expires_at").(string) <= created.at("created_at").(string) {
		t.Errorf("expires before it was created: %s", created.Body)
	}
	equal(t, ada.get("/v1/cart").at("items"), any([]any{}))

	s.exec("UPDATE courses SET price_minor = 9999, title = 'Renamed' WHERE id = $1", first.ID)
	again := ada.get(orderURL(created)).want(200)
	equal(t, again.JSON, created.JSON)
	equal(t, again.each("lines", "title"), []any{"First", "Second"})
	equal(t, again.each("lines", "price.amount_minor"), []any{1000.0, 250.0})
}

func TestTenParallelCallsWithOneKeyCreateOneOrder(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	fillCart(ada, s.addCourse(course{Price: 1000}))
	key := uuid.NewString()
	ids := make(chan any, 10)
	statuses := parallel(10, func(int) int {
		answer := order(ada, 1000, key)
		ids <- answer.JSON["id"]
		return answer.Code
	})
	equal(t, statuses, map[int]int{201: 10})
	first := <-ids
	for range 9 {
		equal(t, <-ids, first)
	}
	equal(t, ada.get("/v1/orders").want(200).each("items", "id"), []any{first})
}

func TestParallelCallsWithDifferentKeysSellTheCartOnce(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	fillCart(ada, s.addCourse(course{Price: 1000}))
	statuses := parallel(5, func(int) int { return order(ada, 1000, uuid.NewString()).Code })
	equal(t, statuses, map[int]int{201: 1, 409: 4})
}

func TestAKeyBelongsToOneBodyAndOneLearner(t *testing.T) {
	s := newShop(t)
	ada, bob := s.signedIn("ada", "learner"), s.signedIn("bob", "learner")
	python := s.addCourse(course{Price: 1000})
	fillCart(ada, python)
	key := uuid.NewString()
	first := order(ada, 1000, key).want(201)
	order(ada, 999, key).wantProblem(422, "idempotency_key_reused")
	fillCart(bob, python)
	if order(bob, 1000, key).want(201).at("id") == first.at("id") {
		t.Error("bob got the order of ada")
	}
}

func TestAChangedPriceNeedsANewConsent(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	python := s.addCourse(course{Price: 1000})
	fillCart(ada, python)
	s.exec("UPDATE courses SET price_minor = 1100 WHERE id = $1", python.ID)
	key := uuid.NewString()
	order(ada, 1000, key).wantProblem(409, "price_changed")
	// Nothing was created, so the cart is intact and the key is still free.
	order(ada, 1100, key).want(201)
}

func TestTheTotalHasACurrency(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	fillCart(ada, s.addCourse(course{Price: 1000}))
	body := []byte(`{"expected_total": {"amount_minor": 1000, "currency": "EUR"}}`)
	ada.do("POST", "/v1/orders", body, "Idempotency-Key", uuid.NewString()).wantProblem(409, "price_changed")
	body = []byte(`{"expected_total": {"amount_minor": 1000000000000000000000, "currency": "USD"}}`)
	ada.do("POST", "/v1/orders", body, "Idempotency-Key", uuid.NewString()).wantProblem(409, "price_changed")
}

func TestAnEmptyCartAndAMissingKey(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order(ada, 0, uuid.NewString()).wantProblem(409, "cart_empty")
	order(ada, 0, "").wantProblem(422, "validation_failed").wantFields("Idempotency-Key", "required")
	order(ada, 0, "not-a-uuid").wantProblem(422, "validation_failed").wantFields("Idempotency-Key", "invalid_format")
}

func TestOrdersOfOthersDoNotExist(t *testing.T) {
	s := newShop(t)
	created := buy(s.signedIn("ada", "learner"), s.addCourse(course{}))
	bob := s.signedIn("bob", "learner")
	bob.get(orderURL(created)).wantProblem(404, "not_found")
	equal(t, bob.get("/v1/orders").want(200).at("items"), any([]any{}))
}

func TestOwnOrdersNewestFirstInPages(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	var created []response
	for range 3 {
		created = append(created, buy(ada, s.addCourse(course{})))
	}
	first := ada.get("/v1/orders?limit=2").want(200)
	equal(t, first.at("items"), any([]any{created[2].JSON, created[1].JSON}))
	second := ada.get("/v1/orders?limit=2&cursor=" + first.at("next_cursor").(string)).want(200)
	equal(t, second.JSON, map[string]any{"items": []any{created[0].JSON}, "next_cursor": nil})
}

func TestGuestsHaveNeitherCartNorOrders(t *testing.T) {
	guest := newShop(t).guest()
	guest.get("/v1/cart").wantProblem(401, "unauthenticated")
	guest.get("/v1/orders").wantProblem(401, "unauthenticated")
}
