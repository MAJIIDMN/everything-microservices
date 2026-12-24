package app_test

import (
	"time"

	"github.com/google/uuid"
)

func usd(amount int) map[string]any {
	return map[string]any{"amount_minor": amount, "currency": "USD"}
}

func inCart(courseID string) string { return "/v1/cart/items/" + courseID }

func fillCart(c *client, courses ...course) {
	c.t.Helper()
	for _, course := range courses {
		c.do("PUT", inCart(course.ID), nil).want(200)
	}
}

// order sends the cart with an expected total in cents.
func order(c *client, total int, key string) response {
	c.t.Helper()
	return c.do("POST", "/v1/orders", map[string]any{"expected_total": usd(total)}, "Idempotency-Key", key)
}

// buy returns an unpaid order for these courses.
func buy(c *client, courses ...course) response {
	c.t.Helper()
	fillCart(c, courses...)
	total := c.get("/v1/cart").want(200).at("total")
	return c.do("POST", "/v1/orders", map[string]any{"expected_total": total}, "Idempotency-Key", uuid.NewString()).want(201)
}

func orderURL(order response) string { return "/v1/orders/" + order.at("id").(string) }

func pay(c *client, order response, token string) response {
	c.t.Helper()
	return c.do("POST", orderURL(order)+"/payment", map[string]any{"payment_token": token})
}

// wantState compares the status of an order and of its latest payment, "" without one.
func wantState(c *client, order response, status, payment string) {
	c.t.Helper()
	found := c.get(orderURL(order)).want(200)
	got := ""
	if latest, ok := found.at("payment").(map[string]any); ok {
		got = latest["status"].(string)
	}
	equal(c.t, []string{found.at("status").(string), got}, []string{status, payment})
}

// own buys and pays, and returns the completed order.
func (s *shop) own(c *client, courses ...course) response {
	s.t.Helper()
	order := buy(c, courses...)
	pay(c, order, "tok_ok").want(202)
	s.wait(time.Second)
	wantState(c, order, "completed", "captured")
	return order
}
