package upgrade

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

// client is one person with a browser. Like the frontend it renews an old access token. That also
// brings a token of stage 2 to somebody who signed in at stage 1.
type client struct {
	u        *upgrade
	browser  http.Client
	token    string
	refresh  string // the cookie. A cookie jar keeps it back, because this is no HTTPS
	requests *atomic.Int64
}

func (u *upgrade) client(name, role string) *client {
	c := &client{u: u, browser: http.Client{Timeout: 15 * time.Second}, requests: new(atomic.Int64)}
	email := fmt.Sprintf("%s.%d@example.com", name, u.shoppers.Add(1))
	c.token, _ = c.do("POST", "/auth/register", map[string]any{"email": email, "password": "correct horse battery",
		"display_name": name, "role": role})["access_token"].(string)
	return c
}

func (u *upgrade) shopper(name string) *client { return u.client(name, "learner") }

// do sends a request. Everything but a success is an error of the test.
func (c *client) do(method, path string, body any) map[string]any {
	status, answer := c.send(method, path, body)
	if status == http.StatusUnauthorized {
		if status, renewed := c.send("POST", "/auth/refresh", nil); status == http.StatusOK {
			c.token = renewed["access_token"].(string)
		}
		status, answer = c.send(method, path, body)
	}
	if status >= 300 || status == 0 {
		c.u.Errorf("%s %s: %d %v", method, path, status, answer)
	}
	return answer
}

func (c *client) send(method, path string, body any) (status int, decoded map[string]any) {
	c.requests.Add(1)
	content := []byte{}
	if body != nil {
		var err error
		if content, err = json.Marshal(body); err != nil {
			c.u.Error(err)
			return 0, nil
		}
	}
	request, err := http.NewRequest(method, "http://"+c.u.address+"/v1"+path, bytes.NewReader(content))
	if err != nil {
		c.u.Error(err)
		return 0, nil
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", uuid.NewString())
	if c.token != "" {
		request.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.refresh != "" {
		request.AddCookie(&http.Cookie{Name: "refresh_token", Value: c.refresh})
	}
	answer, err := c.browser.Do(request)
	if err != nil {
		c.u.Error(err)
		return 0, nil
	}
	defer discard(answer.Body)
	for _, cookie := range answer.Cookies() {
		c.refresh = cookie.Value
	}
	_ = json.NewDecoder(answer.Body).Decode(&decoded) // some answers are empty
	return answer.StatusCode, decoded
}

// buy orders one course, starts the payment and returns the id of the order.
func (c *client) buy(courseID, token string) string {
	cart := c.do("PUT", "/cart/items/"+courseID, nil)
	order, _ := c.do("POST", "/orders", map[string]any{"expected_total": cart["total"]})["id"].(string)
	c.pay(order, token)
	return order
}

func (c *client) pay(order, token string) {
	c.do("POST", "/orders/"+order+"/payment", map[string]any{"payment_token": token})
}

// await asks for an order until its payment has ended and it has this status.
func (c *client) await(order, status string) {
	var last map[string]any
	for range 300 {
		last = c.do("GET", "/orders/"+order, nil)
		payment, _ := last["payment"].(map[string]any)
		if last["status"] == status && payment["status"] != "processing" {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	c.u.Errorf("order %s is not %s: %v", order, status, last)
}

func (c *client) study(courseID string) {
	lessons, _ := c.do("GET", "/library/"+courseID, nil)["lessons"].([]any)
	for _, lesson := range lessons {
		id, _ := lesson.(map[string]any)["id"].(string)
		c.do("PUT", "/library/"+courseID+"/lessons/"+id+"/completion", nil)
	}
	c.do("POST", "/courses/"+courseID+"/reviews", map[string]any{"rating": 4, "body": "Good"})
}
