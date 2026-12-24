package stage3

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/fakepay"
)

// person is somebody with an account who talks to the gateway.
type person struct {
	t     *testing.T
	base  string
	token string
}

func register(t *testing.T, base, role string) *person {
	t.Helper()
	p := &person{t: t, base: base}
	answer := p.want(201, "POST", "/v1/auth/register", map[string]any{"email": uuid.NewString() + "@example.com",
		"password": "correct horse battery", "display_name": "Ada", "role": role})
	p.token = answer["access_token"].(string)
	return p
}

func (p *person) do(method, path string, body any, headers ...string) (int, map[string]any) {
	p.t.Helper()
	content := []byte{}
	if body != nil {
		var err error
		if content, err = json.Marshal(body); err != nil {
			p.t.Fatal(err)
		}
	}
	return ask(p.t, method, p.base+path, string(content), append(headers, "Authorization", "Bearer "+p.token)...)
}

func (p *person) want(status int, method, path string, body any, headers ...string) map[string]any {
	p.t.Helper()
	got, answer := p.do(method, path, body, headers...)
	if got != status {
		p.t.Fatalf("%s %s answers %d, want %d: %v", method, path, got, status, answer)
	}
	return answer
}

func (p *person) course() string {
	p.t.Helper()
	course := p.want(201, "POST", "/v1/instructor/courses", map[string]any{"title": "Read a map", "summary": "s", "description": "d",
		"category": "photography", "level": "beginner", "price_minor": 1900,
		"lessons": []any{map[string]any{"title": "Contour lines", "body": "b", "duration_s": 300}}})
	p.want(200, "POST", "/v1/instructor/courses/"+course["id"].(string)+"/publish", nil)
	return course["id"].(string)
}

func (p *person) order(course string) (path string) {
	p.t.Helper()
	cart := p.want(200, "PUT", "/v1/cart/items/"+course, nil)
	order := p.want(201, "POST", "/v1/orders", map[string]any{"expected_total": cart["total"]}, "Idempotency-Key", uuid.NewString())
	return "/v1/orders/" + order["id"].(string)
}

var card = map[string]any{"payment_token": "tok_ok"}

func (p *person) state(order string) string {
	p.t.Helper()
	answer := p.want(200, "GET", order, nil)
	payment, _ := answer["payment"].(map[string]any)
	return fmt.Sprint(answer["status"], " ", payment["status"])
}

func (p *person) sees(order, state string) {
	p.t.Helper()
	for started := time.Now(); p.state(order) != state; time.Sleep(200 * time.Millisecond) {
		if time.Since(started) > 25*time.Second {
			p.t.Fatalf("the order is %s and not %s", p.state(order), state)
		}
	}
}

// within runs a step and fails when it takes longer.
func within(t *testing.T, limit time.Duration, what string, step func()) {
	t.Helper()
	started := time.Now()
	step()
	if took := time.Since(started); took > limit {
		t.Errorf("%s took %s", what, took)
	}
}

// report sends a signed report about a charge that nobody knows, as the provider would.
func report(t *testing.T, base string) (status int) {
	t.Helper()
	settings, err := os.ReadFile(os.Getenv("COMPOSE_ENV_FILES"))
	if err != nil {
		t.Fatal(err)
	}
	_, secret, _ := strings.Cut(string(settings), "\nWEBHOOK_SECRET=")
	secret, _, _ = strings.Cut(secret, "\n")
	body := `{"id": "evt_nobody", "type": "charge.captured", "charge_id": "ch_nobody", "created_at": "2027-01-05T10:15:30Z"}`
	now := strconv.FormatInt(time.Now().Unix(), 10)
	status, _ = ask(t, "POST", base+"/v1/payments/webhook", body,
		"X-Provider-Timestamp", now, "X-Provider-Signature", fakepay.Sign(secret, now, []byte(body)))
	return status
}

// Payments is away: stopped, and then hanging, which is worse because it still takes connections.
// Everything else goes on, and nothing gets lost.
func TestAnOutageOfPaymentsStaysThere(t *testing.T) {
	base := gateway(t)
	compose(t, "run", "--rm", "operator", "cutover", "payments")
	learner, instructor := register(t, base, "learner"), register(t, base, "instructor")
	started, meanwhile, hanging := instructor.course(), instructor.course(), instructor.course()

	before := learner.order(started)
	learner.want(202, "POST", before+"/payment", card)
	compose(t, "stop", "payments") // before the provider reports

	var during string
	within(t, 3*time.Second, "browsing and an order without payments", func() {
		for _, path := range []string{"/", "/v1/courses", "/v1/courses?q=map", "/v1/categories", "/v1/recommendations", "/v1/cart", "/v1/library", "/v1/orders"} {
			learner.want(200, "GET", path, nil)
		}
		during = learner.order(meanwhile)
	})
	for range 3 { // each try is refused, and the next one is possible at once
		within(t, 3*time.Second, "a payment without payments", func() {
			if answer := learner.want(503, "POST", during+"/payment", card); answer["code"] != "payments_unavailable" {
				t.Errorf("payOrder answers %v", answer)
			}
		})
	}
	if got := learner.state(during); got != "pending_payment failed" {
		t.Errorf("the order that nobody could pay is %s", got)
	}
	// Before the gateway has noticed its new route the core answers, and later nobody does. A report
	// has to be refused in both cases, or the provider would not send it again.
	if status := report(t, base); status < 500 {
		t.Errorf("a webhook without payments answers %d, so the provider would not send it again", status)
	}

	compose(t, "up", "--detach", "--wait", "--no-deps", "payments")
	if status := report(t, base); status != 204 { // so the ones before were refused for the outage only
		t.Errorf("a webhook answers %d", status)
	}
	learner.want(202, "POST", during+"/payment", card)
	learner.sees(before, "completed captured")
	learner.sees(during, "completed captured")

	// A program that hangs. The core cannot know whether the payment started, so it does not say
	// that it failed.
	order := learner.order(hanging)
	compose(t, "pause", "payments")
	within(t, 3*time.Second, "browsing while payments hangs", func() { learner.want(200, "GET", "/v1/courses", nil) })
	within(t, 10*time.Second, "a payment while payments hangs", func() { learner.want(202, "POST", order+"/payment", card) })
	if got := learner.state(order); got != "pending_payment processing" {
		t.Errorf("the order whose payment nobody confirmed is %s", got)
	}
	compose(t, "unpause", "payments")
	learner.sees(order, "completed captured")
}

// The other way round: a report of the provider does not need the core.
func TestPaymentsTakesReportsWithoutTheCore(t *testing.T) {
	base := gateway(t)
	compose(t, "run", "--rm", "operator", "cutover", "payments")
	learner := register(t, base, "learner")
	order := learner.order(register(t, base, "instructor").course())
	learner.want(202, "POST", order+"/payment", card)
	compose(t, "stop", "core")
	if status, _ := ask(t, "GET", base+"/v1/courses", ""); status < 500 {
		t.Errorf("without the core the catalogue answers %d", status)
	}
	captured := func() int {
		count := 0
		_, err := fmt.Sscan(compose(t, "exec", "-T", "payments-db", "psql", "-U", "payments", "-qtAc",
			"SELECT count(*) FROM payments.payments WHERE status = 'processing'"), &count)
		if err != nil {
			t.Fatal(err)
		}
		return count
	}
	for started := time.Now(); captured() > 0; time.Sleep(200 * time.Millisecond) {
		if time.Since(started) > 15*time.Second {
			t.Fatal("the report did not arrive")
		}
	}
	compose(t, "up", "--detach", "--wait", "--no-deps", "core")
	learner.sees(order, "completed captured") // the broker has kept the event
}
