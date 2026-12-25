package app_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// record keeps the spans of the traces that a test asks for, and the times of all requests. The
// library takes a receiver only once in a process, so all tests share it.
var record = sync.OnceValues(func() (*tracetest.SpanRecorder, *sdkmetric.ManualReader) {
	spans, times := tracetest.NewSpanRecorder(), sdkmetric.NewManualReader()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(
		sdktrace.WithSampler(sdktrace.ParentBased(sdktrace.NeverSample())), sdktrace.WithSpanProcessor(spans)))
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(times)))
	return spans, times
})

func TestOnePurchaseIsOneTrace(t *testing.T) {
	spans, _ := record()
	for place, inService := range map[string]bool{"in the core": false, "in the service": true} {
		t.Run(place, func(t *testing.T) {
			s := newShop(t)
			s.move(inService)
			s.providerAnswers(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("traceparent") != "" {
					t.Error("the provider gets our trace")
				}
				s.fakepay.Handler().ServeHTTP(w, r)
			})
			learner := s.signedIn("judith", "learner") // an id cannot spell this name, as it can "ada"
			order := buy(learner, s.addCourse(course{Title: "Secret hobby"}))
			traceID := strings.ReplaceAll(uuid.NewString(), "-", "")
			learner.do("POST", orderURL(order)+"/payment?note=private", map[string]any{"payment_token": "tok_ok"},
				"traceparent", "00-"+traceID+"-00000000000000aa-01").want(202)
			s.wait(time.Second) // the report of the provider comes in a request without this trace
			wantState(learner, order, "completed", "captured")

			ids, parents := map[trace.SpanID]bool{}, map[trace.SpanID]string{}
			var names []string
			for _, span := range spans.Ended() {
				if span.SpanContext().TraceID().String() != traceID {
					continue
				}
				names = append(names, span.Name())
				for _, about := range span.Attributes() {
					if about.Key == "market.module" {
						names = append(names, span.Name()+" by "+about.Value.AsString())
					}
				}
				ids[span.SpanContext().SpanID()] = true
				parents[span.Parent().SpanID()] = span.Name()
				for _, about := range span.Attributes() {
					if !slices.Contains([]string{"http.route", "http.response.status_code", "messaging.system",
						"market.module", "market.event_id", "market.subject"}, string(about.Key)) {
						t.Errorf("%s has the attribute %s. Can it hold something personal?", span.Name(), about.Key)
					}
				}
				said := fmt.Sprint(span.Name(), span.Attributes(), span.Status(), span.Events())
				for _, private := range []string{"judith", "example.com", "tok_ok", "private", "Secret", learner.token} {
					if strings.Contains(said, private) {
						t.Errorf("the span %s tells %q: %s", span.Name(), private, said)
					}
				}
			}
			want := []string{"POST /v1/orders/{order_id}/payment", "create a charge", "payment captured",
				"send PaymentCaptured", "handle PaymentCaptured", "send OrderPaid", "handle OrderPaid",
				"send EnrolmentGranted", "handle EnrolmentGranted by ordering"} // which completes the order
			if inService {
				want = append(want, "ask payments /internal/v1/payments", "POST /internal/v1/payments")
			}
			for _, name := range want {
				if !slices.Contains(names, name) {
					t.Errorf("the trace has no span %q", name)
				}
			}
			for parent, child := range parents {
				if !ids[parent] && parent != (trace.SpanID{7: 0xaa}) {
					t.Errorf("%s hangs in the air", child)
				}
			}
			if t.Failed() {
				t.Log(names)
			}
		})
	}
}

// gauges reads what the shop measures between requests, as "name value-of-its-label" to a number.
func (s *shop) gauges() map[string]float64 {
	s.t.Helper()
	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test")
	if err := s.app.Observe(meter); err != nil {
		s.t.Fatal(err)
	}
	return read(s.t, reader)
}

func read(t *testing.T, reader *sdkmetric.ManualReader) map[string]float64 {
	t.Helper()
	var found metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &found); err != nil {
		t.Fatal(err)
	}
	values := map[string]float64{}
	for _, scope := range found.ScopeMetrics {
		for _, metric := range scope.Metrics {
			switch data := metric.Data.(type) {
			case metricdata.Gauge[int64]:
				for _, point := range data.DataPoints {
					values[metric.Name+labels(point.Attributes)] = float64(point.Value)
				}
			case metricdata.Gauge[float64]:
				for _, point := range data.DataPoints {
					values[metric.Name+labels(point.Attributes)] = point.Value
				}
			case metricdata.Histogram[float64]:
				for _, point := range data.DataPoints {
					values[metric.Name+labels(point.Attributes)] = float64(point.Count)
				}
			}
		}
	}
	return values
}

func labels(set attribute.Set) (text string) {
	for _, label := range set.ToSlice() {
		text += " " + label.Value.String()
	}
	return text
}

func TestWhatWaitsIsMeasured(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	first := buy(ada, s.addCourse(course{}))
	s.webhooksWork.Store(false)
	pay(ada, first, "tok_ok").want(202)
	s.wait(4 * time.Minute)
	calm := s.gauges()
	for _, name := range []string{"market.orders.stuck processing", "market.orders.stuck paid", "market.orders.stuck refund_pending",
		"market.outbox.age ordering", "market.consumer.lag learning", "market.dead_letters"} {
		if value, ok := calm[name]; !ok || value != 0 {
			t.Errorf("%s is %v (%v), want 0", name, value, ok)
		}
	}
	s.wait(2 * time.Minute)
	equal(t, s.gauges()["market.orders.stuck processing"], 1.0)

	// The order is cancelled, and its event stays in the outbox.
	s.eventsWait.Store(true)
	second := buy(ada, s.addCourse(course{}))
	ada.do("POST", orderURL(second)+"/cancel", nil).want(200)
	s.wait(90 * time.Second)
	if age := s.gauges()["market.outbox.age ordering"]; age < 90 || age > 100 { // the clock goes on by itself
		t.Errorf("the oldest event waits for %v seconds, want 90", age)
	}
}

// The order is over for the shop, and the learner still waits for their money.
func TestAnExpiredOrderWithoutItsRefundIsStuck(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	s.clock.advance(29 * time.Minute)
	s.renew(ada)
	s.webhooksWork.Store(false)
	pay(ada, order, "tok_ok").want(202)
	s.clock.advance(time.Minute)
	if err := s.app.Ordering.ExpireOrders(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantState(ada, order, "cancelled", "processing")
	s.wait(6 * time.Minute)
	stuck := s.gauges()
	equal(t, stuck["market.orders.stuck processing"], 1.0)
	if _, ok := stuck["market.orders.stuck cancelled"]; ok {
		t.Error("a state that is never reported as 0 again")
	}

	s.work() // the provider says that it has the money, and nobody has sent it back yet
	wantState(ada, order, "cancelled", "captured")
	stuck = s.gauges()
	equal(t, stuck["market.orders.stuck processing"], 0.0)
	equal(t, stuck["market.orders.stuck refund_pending"], 1.0)

	s.webhooksWork.Store(true)
	s.work()
	s.wait(3 * time.Minute)
	s.work()
	s.renew(ada)
	wantState(ada, order, "cancelled", "refunded")
	equal(t, s.gauges()["market.orders.stuck refund_pending"], 0.0)
}

// The library sends nothing at all when one look fails. But an outage of the broker is just when somebody
// has to see how old the outbox gets.
func TestAnOutageDoesNotSilenceTheMetrics(t *testing.T) {
	s := newShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	s.gauges() // the consumers are known before the broker goes
	s.eventsWait.Store(true)
	ada.do("POST", orderURL(order)+"/cancel", nil).want(200)
	s.wait(2 * time.Minute)
	s.broker.Cut()
	found := s.gauges()
	if found["market.outbox.age ordering"] < 120 {
		t.Errorf("nobody sees that an event waits: %v", found)
	}
	if _, ok := found["market.orders.stuck paid"]; !ok {
		t.Errorf("nobody sees the orders: %v", found)
	}
}

func TestARouteIsMeasuredByItsPattern(t *testing.T) {
	_, times := record()
	s := newShop(t)
	id := uuid.NewString()
	s.guest().get("/v1/courses/" + id)
	s.app.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("BREW", "/coffee/"+id, nil))
	found := read(t, times)
	for name := range found {
		if strings.Contains(name, id) || strings.Contains(name, "BREW") {
			t.Errorf("a client can make up the series %q", name)
		}
	}
	for _, name := range []string{"404 GET /v1/courses/{slug}", "404 no route"} {
		if found["http.server.request.duration "+name] == 0 {
			t.Errorf("nothing was measured for %s: %v", name, found)
		}
	}
}
