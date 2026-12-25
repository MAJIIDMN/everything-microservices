package stage3

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func jaeger() string     { return "http://127.0.0.1:" + os.Getenv("JAEGER_PORT") }
func prometheus() string { return "http://127.0.0.1:" + os.Getenv("PROMETHEUS_PORT") }

// One checkout is one trace: the gateway, the core, the payments service, the broker between them, and
// the way back until the order is completed.
func TestOneCheckoutIsOneTrace(t *testing.T) {
	base := gateway(t)
	compose(t, "run", "--rm", "operator", "cutover", "payments")
	learner := register(t, base, "learner")
	order := learner.order(register(t, base, "instructor").course())
	traceID := strings.ReplaceAll(uuid.NewString(), "-", "")
	learner.want(202, "POST", order+"/payment?note=private", card,
		"traceparent", "00-"+traceID+"-00000000000000aa-01", "User-Agent", "private browser", "Cookie", "private=1")
	learner.sees(order, "completed captured")

	want := []string{"gateway: POST", "core: POST /v1/orders/{order_id}/payment", "payments: POST /internal/v1/payments",
		"payments: create a charge", "payments: payment captured", "payments: send PaymentCaptured",
		"core: handle PaymentCaptured", "core: send OrderPaid", "core: handle OrderPaid", "core: handle EnrolmentGranted"}
	var missing, found []string
	var trace string
	for started := time.Now(); time.Since(started) < 30*time.Second; time.Sleep(time.Second) { // they arrive in parts
		found, trace = spansOf(t, traceID)
		missing = slices.DeleteFunc(slices.Clone(want), func(name string) bool {
			return slices.ContainsFunc(found, func(span string) bool { return strings.HasPrefix(span, name) })
		})
		if len(missing) == 0 {
			break
		}
	}
	if len(missing) > 0 {
		t.Errorf("the trace has no %q, only %q", missing, found)
	}
	for _, private := range []string{"private", learner.token, "tok_ok", "Ada", "@example.com", os.Getenv("STAGE3_SUBNET") + ".1\""} {
		if strings.Contains(trace, private) {
			t.Errorf("the trace tells %q", private)
		}
	}
}

// spansOf returns "service: name" for each span of a trace, and all that Jaeger knows about it.
func spansOf(t *testing.T, traceID string) (spans []string, all string) {
	t.Helper()
	status, answer := ask(t, "GET", jaeger()+"/api/traces/"+traceID, "")
	if status != 200 {
		return nil, ""
	}
	text, err := json.Marshal(answer)
	if err != nil {
		t.Fatal(err)
	}
	var found struct {
		Data []struct {
			Spans []struct {
				OperationName, ProcessID string
			}
			Processes map[string]struct{ ServiceName string }
		}
	}
	if err := json.Unmarshal(text, &found); err != nil {
		t.Fatal(err)
	}
	for _, trace := range found.Data {
		for _, span := range trace.Spans {
			spans = append(spans, trace.Processes[span.ProcessID].ServiceName+": "+span.OperationName)
		}
	}
	return spans, string(text)
}

// The tests of the rules themselves use made-up numbers, see `make test-alerts`.
func TestPrometheusKnowsTheAlerts(t *testing.T) {
	gateway(t)
	var answer struct {
		Data struct {
			Groups []struct {
				Rules []struct{ Name, Health, State string }
			}
		}
	}
	quiet := 0
	for started := time.Now(); quiet < 5 && time.Since(started) < 40*time.Second; time.Sleep(time.Second) {
		_, found := ask(t, "GET", prometheus()+"/api/v1/rules", "")
		text, err := json.Marshal(found)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(text, &answer); err != nil {
			t.Fatal(err)
		}
		quiet = 0
		for _, group := range answer.Data.Groups {
			for _, rule := range group.Rules { // the first metrics may arrive after the first look
				if rule.Health == "ok" && rule.State == "inactive" {
					quiet++
				}
			}
		}
	}
	if quiet != 5 {
		t.Errorf("not all 5 alerts work and are quiet: %+v", answer.Data.Groups)
	}
}

func TestTheMetricsArrive(t *testing.T) {
	base := gateway(t)
	status, _ := ask(t, "GET", base+"/v1/courses/"+uuid.NewString(), "")
	if status != 404 {
		t.Fatalf("a course that nobody made answers %d", status)
	}
	for _, query := range []string{
		`http_server_request_duration_seconds_count{job="core",http_route="GET /v1/courses/{slug}"}`,
		`market_outbox_age_seconds{job="core",module="ordering"}`,
		`market_outbox_age_seconds{job="payments",module="payments"}`,
		`market_consumer_lag{consumer="learning"}`,
		`market_consumer_lag{job="recommendations",consumer="recommendations-service"}`,
		`market_dead_letters{job="core"}`,
		`market_orders_stuck{state="paid"}`,
	} {
		var answer map[string]any
		for started := time.Now(); time.Since(started) < 20*time.Second; time.Sleep(time.Second) {
			_, answer = ask(t, "GET", prometheus()+"/api/v1/query?query="+url.QueryEscape(query), "")
			if strings.Contains(fmt.Sprint(answer), "metric:") {
				break
			}
		}
		if !strings.Contains(fmt.Sprint(answer), "metric:") {
			_, names := ask(t, "GET", prometheus()+"/api/v1/label/__name__/values", "")
			t.Errorf("no value for %s among %v", query, names)
		}
	}
}
