package client

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/public"
)

// A connection waits for the next call, and payments closes it just when that call is sent. Nobody has
// to hear of it, because payments is there.
func TestACallOnADeadConnectionIsAskedAgain(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
		}
		if _, sent := r.Header["Idempotency-Key"]; sent {
			t.Error("the header for net/http left the program")
		}
		if calls.Add(1) == 2 {
			panic(http.ErrAbortHandler) // closes the connection without an answer
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	client := New(server.URL, auth.ServiceTokens{Secret: []byte("a secret for this test, long enough"), Now: time.Now})
	for range 2 {
		if err := client.Start(t.Context(), public.Start{PaymentID: uuid.New(), OrderID: uuid.New(), AmountMinor: 1, Currency: "USD", Token: "tok_ok"}); err != nil {
			t.Error(err)
		}
	}
	if calls.Load() != 3 {
		t.Errorf("%d calls arrived", calls.Load())
	}
}

// Payments gets a call and dies before it answers. net/http asks once more, and nobody is there. The
// first call may have started the payment, so nobody may say that nothing has happened.
func TestACallThatMayHaveArrivedIsNeverCalledUnsent(t *testing.T) {
	for name, second := range map[string]http.HandlerFunc{
		"nobody is there": nil,
		"the new process has no database": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"code": "payments_unavailable"}`))
		},
		"payments moves": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"code": "payments_moved"}`))
		},
	} {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int64
			var server *httptest.Server
			server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				switch calls.Add(1) {
				case 1:
					w.WriteHeader(http.StatusAccepted)
				case 2:
					if second == nil {
						_ = server.Listener.Close()
					}
					panic(http.ErrAbortHandler)
				default:
					second(w, r)
				}
			}))
			defer server.Close()
			client := New(server.URL, auth.ServiceTokens{Secret: []byte("a secret for this test, long enough"), Now: time.Now})
			start := public.Start{PaymentID: uuid.New(), OrderID: uuid.New(), AmountMinor: 1, Currency: "USD", Token: "tok_ok"}
			if err := client.Start(t.Context(), start); err != nil {
				t.Fatal(err)
			}
			err := client.Start(t.Context(), start)
			if !errors.Is(err, public.ErrNoAnswer) || errors.Is(err, public.ErrUnavailable) || errors.Is(err, public.ErrMoved) {
				t.Errorf("got %v after %d calls", err, calls.Load())
			}
		})
	}
}
