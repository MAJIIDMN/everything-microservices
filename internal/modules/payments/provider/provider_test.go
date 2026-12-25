package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const captured = `{"id": "ch_1", "status": "captured", "failure_code": null}`

func answering(t *testing.T, status int, body string) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return New(server.URL)
}

func longID(length int) string {
	return fmt.Sprintf(`{"id": "ch_%s", "status": "captured"}`, strings.Repeat("1", length-len("ch_")))
}

func TestWhatAnAnswerToANewChargeMeans(t *testing.T) {
	for _, test := range []struct {
		status int
		body   string
		want   error
	}{
		{201, captured, nil},
		{422, "", ErrUnknownToken},
		{500, "", ErrNoAnswer},
		{500, captured, ErrNoAnswer},
		{404, "", ErrNoAnswer},
		{302, "", ErrNoAnswer},
		{201, "not json", ErrNoAnswer},
		{201, `{"id": "ch_1", "status": "lost"}`, ErrNoAnswer},
		{201, `{"status": "captured"}`, ErrNoAnswer},
		{201, longID(LongestID), nil},
		{201, longID(LongestID + 1), ErrNoAnswer},
	} {
		charge, err := answering(t, test.status, test.body).CreateCharge(context.Background(), "ref", 100, "USD", "tok_ok")
		if !errors.Is(err, test.want) {
			t.Errorf("%d %s: got %v, want %v", test.status, test.body, err, test.want)
		}
		if err == nil && (!strings.HasPrefix(charge.ID, "ch_") || charge.Status != "captured") {
			t.Errorf("got %+v", charge)
		}
	}
}

func TestAnUnknownReferenceHasNoCharge(t *testing.T) {
	if _, err := answering(t, 404, "").FindCharge(context.Background(), "ref"); !errors.Is(err, ErrNoCharge) {
		t.Errorf("got %v", err)
	}
	if _, err := answering(t, 200, captured).FindCharge(context.Background(), "ref"); err != nil {
		t.Error(err)
	}
}

// The difference decides about money: after "not reached" the learner may pay again.
func TestNotReachedAndNoAnswerAreDifferent(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	if _, err := New(closed.URL).CreateCharge(context.Background(), "ref", 100, "USD", "tok"); !errors.Is(err, ErrNotReached) {
		t.Errorf("a refused connection: got %v", err)
	}

	release := make(chan struct{})
	silent := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer silent.Close()
	defer close(release)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := New(silent.URL).CreateCharge(ctx, "ref", 100, "USD", "tok"); !errors.Is(err, ErrNoAnswer) {
		t.Errorf("a silent provider: got %v", err)
	}

	hangUp := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	defer hangUp.Close()
	if _, err := New(hangUp.URL).CreateCharge(context.Background(), "ref", 100, "USD", "tok"); !errors.Is(err, ErrNoAnswer) {
		t.Errorf("a broken connection: got %v", err)
	}
}

// The provider closes a connection that waited, just when the next charge is sent over it.
func TestACallOnADeadConnectionIsAskedAgain(t *testing.T) {
	var calls atomic.Int64 // each connection has a goroutine of its own
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if calls.Add(1) == 2 {
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(201)
		_, _ = w.Write([]byte(captured))
	}))
	defer server.Close()
	client := New(server.URL)
	for range 2 {
		if _, err := client.CreateCharge(context.Background(), "ref", 100, "USD", "tok_ok"); err != nil {
			t.Error(err)
		}
	}
}

// The provider gets a charge and dies before it answers. net/http asks once more, and nobody is there.
// The money may be taken, so this is not the same as a provider that was never reached.
func TestAChargeThatMayHaveArrivedIsNeverCalledUnsent(t *testing.T) {
	var calls atomic.Int64
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if calls.Add(1) == 2 {
			_ = server.Listener.Close()
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(201)
		_, _ = w.Write([]byte(captured))
	}))
	defer server.Close()
	client := New(server.URL)
	if _, err := client.CreateCharge(t.Context(), "first", 100, "USD", "tok_ok"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.CreateCharge(t.Context(), "second", 100, "USD", "tok_ok"); !errors.Is(err, ErrNoAnswer) {
		t.Errorf("got %v after %d calls", err, calls.Load())
	}
}

// The first copy of a charge may have taken the money. A refusal of the second one, whose token is used up
// by now for example, says nothing about it.
func TestARefusalOfARepeatedChargeIsNoClearAnswer(t *testing.T) {
	var calls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch calls.Add(1) {
		case 1:
			w.WriteHeader(201)
			_, _ = w.Write([]byte(captured))
		case 2:
			panic(http.ErrAbortHandler)
		default:
			w.WriteHeader(422)
		}
	}))
	defer server.Close()
	client := New(server.URL)
	if _, err := client.CreateCharge(t.Context(), "first", 100, "USD", "tok_ok"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.CreateCharge(t.Context(), "second", 100, "USD", "tok_ok"); !errors.Is(err, ErrNoAnswer) || errors.Is(err, ErrUnknownToken) {
		t.Errorf("got %v after %d calls", err, calls.Load())
	}
}

func TestOnlyAFreshSignatureOfThisSecretIsValid(t *testing.T) {
	// The same value as in the test of the fake provider, made with openssl.
	const signature = "026360fb6284f077f1148b1ae7c62679730497810a6a0321574de01e8b009e7a"
	body := []byte("{}")
	at := func(seconds int64) time.Time { return time.Unix(seconds, 0) }
	for _, test := range []struct {
		what, secret, timestamp, signature string
		now                                int64
		want                               bool
	}{
		{"now", "secret", "1000", signature, 1000, true},
		{"5 minutes old", "secret", "1000", signature, 1300, true},
		{"older", "secret", "1000", signature, 1301, false},
		{"5 minutes ahead", "secret", "1000", signature, 700, true},
		{"further ahead", "secret", "1000", signature, 699, false},
		{"another secret", "terces", "1000", signature, 1000, false},
		{"another time", "secret", "1001", signature, 1000, false},
		{"another signature", "secret", "1000", strings.Repeat("0", 64), 1000, false},
		{"no signature", "secret", "1000", "", 1000, false},
		{"not hex", "secret", "1000", "é", 1000, false},
	} {
		seconds, _ := strconv.ParseInt(test.timestamp, 10, 64)
		if got := ValidSignature(test.secret, test.timestamp, seconds, test.signature, body, at(test.now)); got != test.want {
			t.Errorf("%s: got %v", test.what, got)
		}
	}
	if ValidSignature("secret", "x", -1<<63, signature, body, at(1000)) {
		t.Error("the age of the smallest number is valid")
	}
}
