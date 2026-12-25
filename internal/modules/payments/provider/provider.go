// Package provider is the client of the payment provider.
package provider

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/MAJIIDMN/everything-microservices/internal/telemetry"
)

var (
	// ErrUnknownToken means that the provider refused the token. There is no charge.
	ErrUnknownToken = errors.New("the provider does not know this token")
	// ErrNotReached means that the request was never sent. There is no charge.
	ErrNotReached = errors.New("the provider was not reached")
	// ErrNoAnswer means that the request may have arrived. Only the provider knows whether there
	// is a charge.
	ErrNoAnswer = errors.New("no clear answer from the provider")
	// ErrNoCharge means that the provider has no charge with this reference.
	ErrNoCharge = errors.New("the provider has no such charge")
)

// LongestID is how many characters the id of a charge or an event has at most. Both are in an index,
// and PostgreSQL refuses to index much longer texts.
const LongestID = 255

// Charge is processing, captured, failed or refunded.
type Charge struct {
	ID          string  `json:"id"`
	Status      string  `json:"status"`
	FailureCode *string `json:"failure_code"`
}

type Client struct {
	URL  string
	http *http.Client
}

func New(url string) *Client {
	return &Client{URL: url, http: &http.Client{
		Timeout: 5 * time.Second, // of the whole call
		Transport: &http.Transport{
			DialContext:         (&net.Dialer{Timeout: 2 * time.Second}).DialContext,
			MaxIdleConnsPerHost: 10,
			IdleConnTimeout:     30 * time.Second,
		},
		// A redirect is no answer, and following it would send the token somewhere else.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// CreateCharge starts to take the money. The provider makes one charge for a reference, also
// when the call is repeated.
func (c *Client) CreateCharge(ctx context.Context, reference string, amountMinor int64, currency, token string) (Charge, error) {
	body, err := json.Marshal(map[string]any{
		"reference": reference, "amount_minor": amountMinor, "currency": currency, "token": token})
	if err != nil {
		return Charge{}, err
	}
	status, answer, err := c.call(ctx, "create a charge", "POST", "/charges", body)
	if err != nil {
		return Charge{}, err
	}
	if status == http.StatusUnprocessableEntity {
		return Charge{}, ErrUnknownToken
	}
	return readCharge(status, answer)
}

// FindCharge returns ErrNoCharge when nothing arrived under this reference.
func (c *Client) FindCharge(ctx context.Context, reference string) (Charge, error) {
	status, answer, err := c.call(ctx, "find a charge", "GET", "/charges?reference="+url.QueryEscape(reference), nil)
	if err != nil {
		return Charge{}, err
	}
	if status == http.StatusNotFound {
		return Charge{}, ErrNoCharge
	}
	return readCharge(status, answer)
}

// Refund does not pay back twice when it is repeated.
func (c *Client) Refund(ctx context.Context, chargeID string) (Charge, error) {
	status, answer, err := c.call(ctx, "refund a charge", "POST", "/charges/"+url.PathEscape(chargeID)+"/refund", nil)
	if err != nil {
		return Charge{}, err
	}
	return readCharge(status, answer)
}

// call does not tell the provider about the trace. It is another company, and our ids mean nothing there.
func (c *Client) call(ctx context.Context, does, method, path string, body []byte) (status int, answer []byte, err error) {
	ctx, span := telemetry.Tracer.Start(ctx, does, trace.WithSpanKind(trace.SpanKindClient))
	defer func() {
		span.SetAttributes(attribute.Int("http.response.status_code", status))
		if err != nil {
			span.SetStatus(codes.Error, "") // the log has the reason
		}
		span.End()
	}()
	tries := 0 // each of them got a connection, so the request may have arrived
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { tries++ }})
	request, err := http.NewRequestWithContext(ctx, method, c.URL+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	// Never sent. It lets net/http ask once more when a connection that waited here turns out to be dead.
	// The provider makes no second charge and no second refund for it.
	request.Header["Idempotency-Key"] = nil
	response, err := c.http.Do(request)
	var network *net.OpError
	if errors.As(err, &network) && network.Op == "dial" && tries == 0 {
		return 0, nil, fmt.Errorf("%w: %w", ErrNotReached, err)
	}
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %w", ErrNoAnswer, err)
	}
	defer func() { _ = response.Body.Close() }()
	answer, err = io.ReadAll(io.LimitReader(response.Body, 64<<10))
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %w", ErrNoAnswer, err)
	}
	if tries > 1 && response.StatusCode == http.StatusUnprocessableEntity {
		// It refuses the last try, and says nothing about the one before.
		return response.StatusCode, nil, fmt.Errorf("%w: status 422 for a repeated request", ErrNoAnswer)
	}
	return response.StatusCode, answer, nil
}

func readCharge(status int, answer []byte) (Charge, error) {
	if status < 200 || status > 299 {
		return Charge{}, fmt.Errorf("%w: status %d", ErrNoAnswer, status)
	}
	var charge Charge
	if err := json.Unmarshal(answer, &charge); err != nil {
		return Charge{}, fmt.Errorf("%w: %w", ErrNoAnswer, err)
	}
	known := []string{"processing", "captured", "failed", "refunded"}
	if charge.ID == "" || len(charge.ID) > LongestID || !slices.Contains(known, charge.Status) {
		return Charge{}, fmt.Errorf("%w: a charge with a missing or too long id, or with an unknown status", ErrNoAnswer)
	}
	return charge, nil
}

// signatureLife is in seconds. An older signature may be a copy that somebody sends again.
const signatureLife = 300

// ValidSignature tells whether a webhook comes from the provider and is fresh. The signature is
// the HMAC-SHA256 of the timestamp as it was sent, a dot and the raw body.
func ValidSignature(secret, timestamp string, seconds int64, signature string, body []byte, now time.Time) bool {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(body)
	expected := hex.EncodeToString(mac.Sum(nil))
	// Two comparisons, because now - seconds could overflow.
	fresh := seconds >= now.Unix()-signatureLife && seconds <= now.Unix()+signatureLife
	return hmac.Equal([]byte(expected), []byte(signature)) && fresh
}
