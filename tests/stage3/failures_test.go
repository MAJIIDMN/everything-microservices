package stage3

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

// crowd buys courses without a break while a test breaks things. Everybody in it repeats a request
// until it works, as a patient learner would.
type crowd struct {
	t       *testing.T
	base    string
	done    chan struct{}
	buyers  sync.WaitGroup
	bought  atomic.Int64
	refused atomic.Int64 // with an answer that says "try again"

	mu      sync.Mutex
	orders  []string       // that somebody tried to pay
	answers map[string]int // how often each one came, like "POST /v1/orders 201"
}

const usual = 150 * time.Millisecond // between two courses that somebody buys

func newCrowd(t *testing.T, size int, pause time.Duration) *crowd {
	t.Helper()
	c := &crowd{t: t, base: gateway(t), done: make(chan struct{}), answers: map[string]int{}}
	instructor := register(t, c.base, "instructor")
	courses := make([]string, 180) // enough for a slow computer, where the cut-overs take long
	for i := range courses {
		courses[i] = instructor.course()
	}
	for range size {
		var learners [5]*person // one after the other, because each buys a course once
		for i := range learners {
			learners[i] = register(t, c.base, "learner")
		}
		c.buyers.Go(func() {
			for _, learner := range learners {
				for _, course := range courses {
					select {
					case <-c.done:
						return
					case <-time.After(pause):
						c.buy(learner, course)
					}
				}
			}
			t.Error("a buyer has run out of courses")
		})
	}
	t.Cleanup(c.stop)
	return c
}

func (c *crowd) buy(learner *person, course string) {
	cart := c.until(learner, "PUT", "/v1/cart/items/"+course, nil, 200)
	order := c.until(learner, "POST", "/v1/orders", map[string]any{"expected_total": cart["total"]}, 201)
	id, ok := order["id"].(string)
	if !ok {
		return // until has reported it
	}
	c.until(learner, "POST", "/v1/orders/"+id+"/payment", card, 202)
	c.mu.Lock()
	c.orders = append(c.orders, id)
	c.mu.Unlock()
	c.bought.Add(1)
}

// until repeats one request until it has the answer that it wants. Only a 502, 503 or 504 is a reason
// to try again: they promise that nothing is wrong with the request.
func (c *crowd) until(learner *person, method, path string, body any, want int) map[string]any {
	content := []byte{}
	if body != nil {
		content, _ = json.Marshal(body)
	}
	key := uuid.NewString()
	for started := time.Now(); time.Since(started) < time.Minute; time.Sleep(100 * time.Millisecond) {
		request, err := http.NewRequest(method, c.base+path, bytes.NewReader(content))
		if err != nil {
			c.t.Error(err)
			return nil
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+learner.token)
		request.Header.Set("Idempotency-Key", key)
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			c.count(method, path, "no answer from the gateway")
			c.refused.Add(1)
			continue
		}
		text, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		var answer map[string]any
		_ = json.Unmarshal(text, &answer)
		code, fromShop := answer["code"].(string)
		if response.StatusCode >= 500 && !fromShop { // the shop sends a code with every error
			code = "from the gateway"
		}
		c.count(method, path, fmt.Sprint(response.StatusCode, " ", code))
		switch {
		case response.StatusCode == want:
			return answer
		case code == "payment_in_progress", code == "order_already_paid": // an earlier try has worked
			return answer
		case response.StatusCode < 502 || response.StatusCode > 504:
			c.t.Errorf("%s %s answers %d: %s", method, path, response.StatusCode, text)
			return nil
		}
		c.refused.Add(1)
	}
	c.t.Errorf("%s %s did not work for a minute", method, path)
	return nil
}

var anID = regexp.MustCompile(`[0-9a-f-]{36}`)

func (c *crowd) count(method, path, answer string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.answers[strings.TrimSpace(method+" "+anID.ReplaceAllString(path, "{id}")+" "+answer)]++
}

// buysOn waits until the crowd has bought some more.
func (c *crowd) buysOn() {
	c.t.Helper()
	for goal, started := c.bought.Load()+10, time.Now(); c.bought.Load() < goal; time.Sleep(50 * time.Millisecond) {
		if time.Since(started) > time.Minute {
			c.t.Fatal("nobody can buy any more")
		}
	}
}

func (c *crowd) stop() {
	select {
	case <-c.done:
	default:
		close(c.done)
		c.buyers.Wait()
	}
}

// settle ends the buying and looks at every order that somebody tried to pay. It has to end, and the
// provider has to have the money for it exactly when the learner has the course. A payment that did not
// get through may fail, and the order then expires.
func (c *crowd) settle() {
	c.t.Helper()
	c.stop()
	list := "('" + strings.Join(c.orders, "','") + "')"
	var completed, cancelled int
	states := map[string]string{}
	for started := time.Now(); completed+cancelled < len(c.orders); time.Sleep(500 * time.Millisecond) {
		if time.Since(started) > 90*time.Second {
			c.t.Fatalf("of %d orders only %d are completed and %d cancelled", len(c.orders), completed, cancelled)
		}
		completed, cancelled = 0, 0
		states = pairs(query(c.t, "core-db", "market", "SELECT id, status FROM ordering.orders WHERE id IN "+list))
		for _, status := range states {
			switch status {
			case "completed":
				completed++
			case "cancelled":
				cancelled++
			}
		}
	}
	c.t.Logf("%d orders completed, %d cancelled, %d answers said to try again", completed, cancelled, c.refused.Load())
	if completed < 9*cancelled {
		c.t.Error("too many payments did not get through")
	}
	compose(c.t, "run", "--rm", "operator", "audit")

	database, user := "core-db", "market"
	if query(c.t, "payments-db", "payments", "SELECT state FROM payments.ownership") == "here" {
		database, user = "payments-db", "payments"
	}
	// An event that a killed core had taken comes again after 30 seconds, and the order may have expired by
	// then. Its refund is on the way for a moment. It has to arrive, and nothing else may be wrong.
	var wrong []string
	for started := time.Now(); time.Since(started) < time.Minute; time.Sleep(time.Second) {
		if wrong = c.wrongMoney(states, database, user, list); len(wrong) == 0 {
			return
		}
	}
	c.t.Error(strings.Join(wrong, "\n"))
}

// wrongMoney names the orders for which the provider has more or less money than it should.
func (c *crowd) wrongMoney(states map[string]string, database, user, list string) (wrong []string) {
	c.t.Helper()
	taken := map[string]int{}
	for payment, order := range pairs(query(c.t, database, user, "SELECT id, order_id FROM payments.payments WHERE order_id IN "+list)) {
		if _, charge := ask(c.t, "GET", os.Getenv("PROVIDER_URL")+"/charges?reference="+url.QueryEscape(payment), ""); charge["status"] == "captured" {
			taken[order]++
		}
	}
	for order, status := range states {
		if want := map[string]int{"completed": 1}[status]; taken[order] != want {
			wrong = append(wrong, fmt.Sprintf("the order %s is %s, and the provider has the money for it %d times", order, status, taken[order]))
		}
	}
	return wrong
}

func pairs(rows string) map[string]string {
	found := map[string]string{}
	for line := range strings.Lines(rows) {
		first, second, _ := strings.Cut(strings.TrimSpace(line), "|")
		found[first] = second
	}
	return found
}

// query returns the rows of a database as text.
func query(t *testing.T, service, user, sql string) string {
	t.Helper()
	return strings.TrimSpace(compose(t, "exec", "-T", service, "psql", "-U", user, "-qtAc", sql))
}

// up starts what a test has killed.
func up(t *testing.T, args ...string) {
	t.Helper()
	compose(t, append([]string{"up", "--detach", "--wait", "--no-deps", "--no-recreate"}, args...)...)
}

func TestNoPurchaseIsLostWhenServersRestart(t *testing.T) {
	gateway(t)
	compose(t, "run", "--rm", "operator", "cutover", "payments")
	c := newCrowd(t, 6, usual)
	c.buysOn()
	for _, server := range []string{"core-db", "payments-db", "nats", "core", "payments"} {
		compose(t, "restart", server) // it can finish its work
		c.buysOn()
		compose(t, "kill", server) // it cannot, like after a power cut
		up(t, server)
		c.buysOn()
	}
	c.settle()
}

// A second core gets its half at once, also when the gateway has open connections to the first one.
func TestTwoCoresShareTheWork(t *testing.T) {
	gateway(t)
	defer up(t, "--scale", "core=1", "core")
	c := newCrowd(t, 6, usual)
	c.buysOn() // the first one alone
	up(t, "--scale", "core=2", "core")
	c.sharedFairly()
	first := os.Getenv("STAGE3_NAME") + "-core-1"
	if output, err := exec.Command("docker", "kill", first).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
	c.buysOn() // from the second one alone
	up(t, "--scale", "core=2", "core")
	c.sharedFairly()                   // the first one is a full member again
	up(t, "--scale", "core=1", "core") // the second one leaves
	c.buysOn()
	c.settle()
}

// The gateway reads all its files again when one of them changes. Payments and recommendations move there
// and back while learners buy without a pause, and the gateway may not refuse a single request. The shop
// itself may: payments is closed for a moment, and says so.
func TestNewRoutesFailNobody(t *testing.T) {
	gateway(t)
	for _, cores := range []string{"1", "2"} {
		t.Run(cores, func(t *testing.T) {
			up(t, "--scale", "core="+cores, "core")
			defer up(t, "--scale", "core=1", "core")
			c := newCrowd(t, 6, 0)
			if cores == "2" {
				c.sharedFairly()
			}
			for _, move := range []string{"payments", "recommendations 50", "payments rollback", "recommendations 0"} {
				compose(t, append([]string{"run", "--rm", "--no-deps", "operator", "cutover"}, strings.Fields(move)...)...)
				c.buysOn()
				time.Sleep(time.Second) // for as long the gateway would trust a core that it has not checked
			}
			c.stop()
			for _, answer := range slices.Sorted(maps.Keys(c.answers)) {
				t.Logf("%6d %s", c.answers[answer], answer)
				if strings.HasSuffix(answer, "the gateway") {
					t.Error("the gateway has refused a request")
				}
			}
			c.settle()
		})
	}
}

// sharedFairly counts the requests that each of the two cores answers while the crowd buys.
func (c *crowd) sharedFairly() {
	c.t.Helper()
	answered := func(core string) int {
		output, err := exec.Command("docker", "logs", os.Getenv("STAGE3_NAME")+"-"+core).CombinedOutput()
		if err != nil {
			c.t.Fatalf("%v: %s", err, output)
		}
		return strings.Count(string(output), " /v1/")
	}
	for _, core := range []string{"core-1", "core-2"} { // the gateway looks for a new one once per second
		for before, started := answered(core), time.Now(); answered(core) == before; time.Sleep(50 * time.Millisecond) {
			if time.Since(started) > 5*time.Second {
				c.t.Fatalf("%s does nothing", core)
			}
		}
	}
	first, second := answered("core-1"), answered("core-2")
	for range 3 {
		c.buysOn()
	}
	first, second = answered("core-1")-first, answered("core-2")-second
	c.t.Logf("the cores answered %d and %d requests", first, second)
	if all := first + second; all < 50 || min(first, second) < all*45/100 {
		c.t.Errorf("of %d requests the first core answered %d and the second one %d", all, first, second)
	}
}

// manyPayments adds failed attempts from long ago that nobody has asked the provider about yet.
func manyPayments(t *testing.T, count int) {
	t.Helper()
	learner := register(t, gateway(t), "learner")
	order := strings.TrimPrefix(learner.order(register(t, gateway(t), "instructor").course()), "/v1/orders/")
	query(t, "core-db", "market", fmt.Sprintf(`INSERT INTO payments.payments (id, order_id, amount_minor, currency, status, failure_code, next_check_at, created_at, updated_at)
		SELECT gen_random_uuid(), '%s', 1900, 'USD', 'failed', 'card_declined', at, at, at
		FROM (SELECT now() - interval '40 days' - n * interval '1 second' AS at FROM generate_series(1, %d) AS n) AS old`, order, count))
}

// The command dies in each of its steps, and somebody starts it again. Meanwhile the shop goes on.
func TestAKilledCutoverCanBeRepeated(t *testing.T) {
	gateway(t)
	const name = "everything-ms-killed-cutover"
	compose(t, "run", "--rm", "operator", "cutover", "payments", "rollback") // whatever ran before
	manyPayments(t, 20_000)
	c := newCrowd(t, 4, usual)
	for _, step := range []string{"copy the rows", "nobody writes payments now", "outbox ", "payments works in"} {
		for _, direction := range [][]string{nil, {"rollback"}} { // there and back
			args := append([]string{"operator", "cutover", "payments"}, direction...)
			command := exec.Command("docker", append([]string{"compose", "run", "--rm", "--no-deps", "--name", name}, args...)...)
			output, err := command.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := command.Start(); err != nil {
				t.Fatal(err)
			}
			last := ""
			for lines := bufio.NewScanner(output); lines.Scan(); {
				if last = lines.Text(); strings.Contains(last, step) {
					_ = exec.Command("docker", "kill", name).Run() // it may have ended
				}
			}
			t.Logf("killed after %q: %v", last, command.Wait())
			// Payments can be closed now, and stays so until somebody repeats the command.
			compose(t, append([]string{"run", "--rm"}, args...)...)
			c.buysOn()
		}
	}
	c.settle()
}
