package app_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/auth"
)

// Who may do what: every route of the contract, and seven kinds of callers. Ada has bought a course and
// Grace has written one. Bob and Eve know all their ids, which is what an attacker would need.
//
// A new route fails this test until its row is here.
func TestWhoMayCallWhat(t *testing.T) {
	s := newShop(t)
	ada, bob := s.signedIn("ada", "learner"), s.signedIn("bob", "learner")
	grace, eve := s.signedIn("grace", "instructor"), s.signedIn("eve", "instructor")
	bought, inHerCart := s.addCourse(course{Title: "Bought"}), s.addCourse(course{Title: "Wanted"})
	paid := s.own(ada, bought)
	open := buy(ada, s.addCourse(course{Title: "Unpaid"}))
	fillCart(ada, inHerCart)
	written := draft(grace, nil)

	service := s.guest()
	token, err := auth.ServiceTokens{Secret: []byte(serviceSecret), Now: s.clock.Now}.Issue("core", "payments")
	if err != nil {
		t.Fatal(err)
	}
	service.token = token
	broken := s.guest()
	broken.token = ada.token[:len(ada.token)-8] + "AAAAAAAA"

	private := func() []any { // what nobody else may change
		var all []any
		for _, url := range []string{"/v1/cart", "/v1/library", orderURL(open), orderURL(paid)} {
			all = append(all, ada.get(url).want(200).JSON)
		}
		return append(all, grace.get(ownURL(written)).want(200).JSON)
	}
	before := private()

	lesson := completion(bought, bought.LessonIDs[0])
	// The answers for: a guest (also with a service token or a changed one), Bob, Eve, Ada, Grace.
	// Reading and deleting have no other effect on the owner, so the rows can follow each other.
	type answers [5]int
	everybody := func(status int) answers { return answers{status, status, status, status, status} }
	rows := []struct {
		route, url string
		body       any
		want       answers
	}{
		{"GET /healthz", "", nil, everybody(200)},
		{"GET /readyz", "", nil, everybody(200)},
		{"GET /v1/categories", "", nil, everybody(200)},
		{"GET /v1/courses", "", nil, everybody(200)},
		{"GET /v1/courses/{slug}", "/v1/courses/" + bought.Slug, nil, everybody(200)},
		{"GET /v1/courses/{course_id}/reviews", "/v1/courses/" + bought.ID + "/reviews", nil, everybody(200)},
		{"GET /v1/recommendations", "", nil, everybody(200)},
		{"POST /v1/auth/register", "", map[string]any{}, everybody(422)},
		{"POST /v1/auth/login", "", map[string]any{}, everybody(422)},
		{"POST /v1/auth/refresh", "", nil, everybody(401)}, // an access token is no refresh token
		{"POST /v1/auth/logout", "", nil, everybody(204)},
		{"POST /v1/payments/webhook", "", event("ch_1", "captured", 1), everybody(422)}, // no signature

		{"GET /v1/me", "", nil, answers{401, 200, 200, 200, 200}},
		{"GET /v1/cart", "", nil, answers{401, 200, 200, 200, 200}},
		{"GET /v1/orders", "", nil, answers{401, 200, 200, 200, 200}},
		{"GET /v1/library", "", nil, answers{401, 200, 200, 200, 200}},
		{"PUT /v1/cart/items/{course_id}", inCart(inHerCart.ID), nil, answers{401, 200, 200, 200, 200}},
		{"DELETE /v1/cart/items/{course_id}", inCart(inHerCart.ID), nil, answers{401, 200, 200, 200, 200}},
		{"POST /v1/orders", "", map[string]any{}, answers{401, 422, 422, 422, 422}},

		{"GET /v1/library/{course_id}", inLibrary(bought), nil, answers{401, 404, 404, 200, 404}},
		{"PUT /v1/library/{course_id}/lessons/{lesson_id}/completion", lesson, nil, answers{401, 404, 404, 200, 404}},
		{"DELETE /v1/library/{course_id}/lessons/{lesson_id}/completion", lesson, nil, answers{401, 404, 404, 200, 404}},
		{"POST /v1/courses/{course_id}/reviews", "/v1/courses/" + bought.ID + "/reviews", map[string]any{"rating": 1, "body": "Bad"}, answers{401, 403, 403, 201, 403}},
		{"GET /v1/orders/{order_id}", orderURL(open), nil, answers{401, 404, 404, 200, 404}},
		{"POST /v1/orders/{order_id}/payment", orderURL(open) + "/payment", map[string]any{"payment_token": "tok_declined"}, answers{401, 404, 404, 202, 404}},
		{"POST /v1/orders/{order_id}/cancel", orderURL(open) + "/cancel", nil, answers{401, 404, 404, 409, 404}}, // her payment has just begun
		{"POST /v1/orders/{order_id}/refund", orderURL(paid) + "/refund", map[string]any{"reason": "Mine"}, answers{401, 404, 404, 202, 404}},

		{"GET /v1/instructor/courses", "", nil, answers{401, 403, 200, 403, 200}},
		{"POST /v1/instructor/courses", "", map[string]any{}, answers{401, 403, 422, 403, 422}},
		{"GET /v1/instructor/courses/{course_id}", ownURL(written), nil, answers{401, 403, 404, 403, 200}},
		{"PUT /v1/instructor/courses/{course_id}", ownURL(written), updateBody(written, nil), answers{401, 403, 404, 403, 200}},
		{"POST /v1/instructor/courses/{course_id}/publish", ownURL(written) + "/publish", nil, answers{401, 403, 404, 403, 200}},
		{"POST /v1/instructor/courses/{course_id}/withdraw", ownURL(written) + "/withdraw", nil, answers{401, 403, 404, 403, 200}},
	}
	call := func(who string, c *client, column int) {
		for _, row := range rows {
			method, path, _ := strings.Cut(row.route, " ")
			if row.url != "" {
				path = row.url
			}
			if row.route == "POST /v1/payments/webhook" && inService { // the core has given it away
				continue
			}
			headers := []string{}
			if row.route == "POST /v1/orders" {
				headers = []string{"Idempotency-Key", uuid.NewString()}
			}
			if answer := c.do(method, path, row.body, headers...); answer.Code != row.want[column] {
				t.Errorf("%s: %s answers %d, want %d: %s", who, row.route, answer.Code, row.want[column], answer.Body)
			}
		}
	}
	call("a guest", s.guest(), 0)
	call("a service", service, 0)
	call("a changed token", broken, 0)
	call("another learner", bob, 1)
	call("another instructor", eve, 2)
	equal(t, private(), before)
	call("the learner", ada, 3)
	call("the instructor", grace, 4)

	var tested, all []string
	for _, row := range rows {
		tested = append(tested, row.route)
	}
	for route := range served.Operations {
		all = append(all, route)
	}
	slices.Sort(tested)
	slices.Sort(all)
	equal(t, tested, all)
}
