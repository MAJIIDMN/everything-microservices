package fakepay

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

// shop receives the webhooks and answers with the status that the test chose.
type shop struct {
	t        *testing.T
	time     time.Time
	status   int
	received []delivery
	provider *Provider
	handler  http.Handler
}

type delivery struct {
	body, timestamp, signature string
}

func newShop(t *testing.T) *shop {
	s := &shop{t: t, time: time.Unix(1000, 0), status: 204}
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.received = append(s.received, delivery{
			string(body), r.Header.Get("X-Provider-Timestamp"), r.Header.Get("X-Provider-Signature")})
		w.WriteHeader(s.status)
	}))
	t.Cleanup(receiver.Close)
	s.provider = New(receiver.URL, "secret", func() time.Time { return s.time })
	s.handler = s.provider.Handler()
	return s
}

func (s *shop) call(method, target, body string, wantStatus int) Charge {
	s.t.Helper()
	recorder := httptest.NewRecorder()
	s.handler.ServeHTTP(recorder, httptest.NewRequest(method, target, strings.NewReader(body)))
	if recorder.Code != wantStatus {
		s.t.Fatalf("%s %s: got %d, want %d: %s", method, target, recorder.Code, wantStatus, recorder.Body)
	}
	var charge Charge
	if wantStatus < 300 {
		if err := json.Unmarshal(recorder.Body.Bytes(), &charge); err != nil {
			s.t.Fatal(err)
		}
	}
	return charge
}

func (s *shop) pay(token string) Charge {
	s.t.Helper()
	return s.call("POST", "/charges", `{"reference": "payment-1", "amount_minor": 4900, "currency": "USD", "token": "`+token+`"}`, 201)
}

func (s *shop) charge() Charge {
	s.t.Helper()
	return s.call("GET", "/charges?reference=payment-1", "", 200)
}

func (s *shop) wait(d time.Duration) {
	s.time = s.time.Add(d)
	s.provider.RunDue(context.Background())
}

func (s *shop) wantEvents(want ...string) {
	s.t.Helper()
	var got []string
	for _, delivery := range s.received {
		var event struct{ Type string }
		if err := json.Unmarshal([]byte(delivery.body), &event); err != nil {
			s.t.Fatal(err)
		}
		got = append(got, event.Type)
	}
	if !slices.Equal(got, want) {
		s.t.Errorf("events: got %v, want %v", got, want)
	}
}

func TestTheSignatureCoversTimestampAndBody(t *testing.T) {
	// Checked with: printf '1000.{}' | openssl dgst -sha256 -hmac secret
	const want = "026360fb6284f077f1148b1ae7c62679730497810a6a0321574de01e8b009e7a"
	if got := Sign("secret", "1000", []byte("{}")); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestTheTokenDecidesTheOutcome(t *testing.T) {
	for _, test := range []struct {
		token  string
		after  time.Duration
		status string
		events []string
	}{
		{"tok_ok", time.Second, "captured", []string{"charge.captured"}},
		{"tok_declined", time.Second, "failed", []string{"charge.failed"}},
		{"tok_slow", 7 * time.Second, "processing", nil},
		{"tok_slow", 8 * time.Second, "captured", []string{"charge.captured"}},
		{"tok_lost_webhook", time.Second, "captured", nil},
	} {
		t.Run(test.token+" after "+test.after.String(), func(t *testing.T) {
			s := newShop(t)
			if charge := s.pay(test.token); charge.Status != "processing" {
				t.Errorf("starts as %s", charge.Status)
			}
			s.wait(test.after)
			if got := s.charge().Status; got != test.status {
				t.Errorf("got %s, want %s", got, test.status)
			}
			s.wantEvents(test.events...)
		})
	}
}

func TestARepeatedReferenceIsChargedOnce(t *testing.T) {
	s := newShop(t)
	first := s.pay("tok_ok")
	if again := s.pay("tok_ok"); again.ID != first.ID {
		t.Errorf("got %s, want %s", again.ID, first.ID)
	}
	s.wait(time.Second)
	s.wantEvents("charge.captured")
}

func TestARefundHappensOnceAndOnlyAfterACapture(t *testing.T) {
	s := newShop(t)
	refund := "/charges/" + s.pay("tok_ok").ID + "/refund"
	s.call("POST", refund, "", 409)
	s.wait(time.Second)
	s.call("POST", refund, "", 200)
	s.call("POST", refund, "", 200)
	s.wait(time.Second)
	if got := s.charge().Status; got != "refunded" {
		t.Errorf("got %s", got)
	}
	s.call("POST", refund, "", 200)
	s.wait(time.Second)
	s.wantEvents("charge.captured", "charge.refunded")
}

func TestARefusedWebhookIsSentAgainWithTheSameEvent(t *testing.T) {
	s := newShop(t)
	s.status = 503
	s.pay("tok_ok")
	s.wait(time.Second)
	s.status = 204
	s.wait(time.Second)
	s.wait(time.Minute)
	if len(s.received) != 2 {
		t.Fatalf("got %d deliveries, want 2", len(s.received))
	}
	first, second := s.received[0], s.received[1]
	if first.body != second.body {
		t.Errorf("another event: %s, then %s", first.body, second.body)
	}
	if first.timestamp == second.timestamp || second.signature != Sign("secret", second.timestamp, []byte(second.body)) {
		t.Errorf("not signed again: %v, then %v", first, second)
	}
}

func TestWhatTheProviderRefuses(t *testing.T) {
	s := newShop(t)
	s.call("POST", "/charges", `{"reference": "a", "amount_minor": 1, "currency": "USD", "token": "tok_unknown"}`, 422)
	s.call("POST", "/charges", `{"reference": "a", "amount_minor": 0, "currency": "USD", "token": "tok_ok"}`, 422)
	s.call("POST", "/charges", `not json`, 422)
	s.call("GET", "/charges?reference=a", "", 404)
	s.call("POST", "/charges/ch_1/refund", "", 404)
}
