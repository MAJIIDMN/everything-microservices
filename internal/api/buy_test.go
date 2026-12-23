package api_test

import "github.com/google/uuid"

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
