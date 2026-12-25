// Package client calls the payments service. It answers ordering in the same words as the module
// itself does inside of the core. The interface is contracts/payments-internal.yaml.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/public"
	"github.com/MAJIIDMN/everything-microservices/internal/telemetry"
)

const (
	// Both programs run next to each other. Who does not take a connection within a second is not
	// there, and a learner should hear that quickly.
	dialTimeout = time.Second
	// Payments waits up to 5 seconds for the provider. This has to be longer, or a slow provider
	// would look like a lost answer. It has to be shorter than the 10 seconds of the request around it.
	callTimeout = 8 * time.Second
)

// Client is a public.Payments in another process.
type Client struct {
	url    string
	tokens auth.ServiceTokens
	http   *http.Client
}

func New(url string, tokens auth.ServiceTokens) *Client {
	return &Client{url: url, tokens: tokens, http: &http.Client{
		Timeout: callTimeout,
		Transport: &http.Transport{
			DialContext:         (&net.Dialer{Timeout: dialTimeout}).DialContext,
			MaxIdleConnsPerHost: 20,
			IdleConnTimeout:     30 * time.Second,
		},
		// A redirect is no answer, and following it would send the tokens somewhere else.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Start is not repeated here after a call that failed on a new connection. After a lost answer only Known can tell more.
func (c *Client) Start(ctx context.Context, start public.Start) error {
	_, err := c.call(ctx, "/internal/v1/payments", map[string]any{
		"payment_id": start.PaymentID, "order_id": start.OrderID,
		"amount_minor": start.AmountMinor, "currency": start.Currency, "token": start.Token,
	}, http.StatusAccepted)
	return err
}

func (c *Client) Known(ctx context.Context, ids []uuid.UUID) ([]uuid.UUID, error) {
	answer, err := c.call(ctx, "/internal/v1/payments/known", map[string]any{"payment_ids": ids}, http.StatusOK)
	if err != nil {
		return nil, err
	}
	var known struct {
		IDs *[]uuid.UUID `json:"payment_ids"`
	}
	if err := json.Unmarshal(answer, &known); err != nil || known.IDs == nil {
		return nil, fmt.Errorf("%w: a list was expected: %w", public.ErrNoAnswer, err)
	}
	return *known.IDs, nil
}

// call sends a question and returns the body of the expected answer. Everything that does not say
// clearly that nothing happened is ErrNoAnswer.
func (c *Client) call(ctx context.Context, path string, question any, expected int) (_ []byte, err error) {
	ctx, span := telemetry.Tracer.Start(ctx, "ask payments "+path, trace.WithSpanKind(trace.SpanKindClient))
	defer func() {
		if err != nil {
			span.SetStatus(codes.Error, "") // the log has the reason
		}
		span.End()
	}()
	body, err := json.Marshal(question)
	if err != nil {
		return nil, errors.Join(public.ErrUnavailable, err)
	}
	token, err := c.tokens.Issue("core", "payments")
	if err != nil {
		return nil, errors.Join(public.ErrUnavailable, err)
	}
	tries := 0 // each of them got a connection, so the question may have arrived
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { tries++ }})
	request, err := http.NewRequestWithContext(ctx, "POST", c.url+path, bytes.NewReader(body))
	if err != nil {
		return nil, errors.Join(public.ErrUnavailable, err)
	}
	request.Header.Set("Content-Type", "application/json")
	// Payments may have closed a connection that waited here, after a restart for example. This entry
	// is never sent. It tells net/http that it may ask once more on a new connection: the same
	// payment does not start twice.
	request.Header["Idempotency-Key"] = nil
	request.Header.Set("Authorization", "Bearer "+token)
	if traceparent := telemetry.Traceparent(ctx); traceparent != "" {
		request.Header.Set(telemetry.Header, traceparent)
	}
	response, err := c.http.Do(request)
	var network *net.OpError
	if errors.As(err, &network) && network.Op == "dial" && tries == 0 {
		return nil, fmt.Errorf("%w: %w", public.ErrUnavailable, err) // the question never left
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", public.ErrNoAnswer, err)
	}
	defer func() { _ = response.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", public.ErrNoAnswer, err)
	}
	if response.StatusCode == expected {
		return answer, nil
	}
	code, meaning := refusal(answer)
	if tries > 1 {
		meaning = public.ErrNoAnswer // it says what the last try did, and nothing about the one before
	}
	return nil, fmt.Errorf("%w: payments answered %d %s", meaning, response.StatusCode, code)
}

// refusal translates the answer of a call that did not work. Without a code that is known here,
// nobody knows what happened.
func refusal(answer []byte) (code string, meaning error) {
	var problem struct {
		Code   string `json:"code"`
		Errors []struct {
			Field, Code string
		} `json:"errors"`
	}
	_ = json.Unmarshal(answer, &problem)
	switch problem.Code {
	case "payments_unavailable", "unauthenticated":
		return problem.Code, public.ErrUnavailable
	case "payments_moved":
		return problem.Code, public.ErrMoved
	case "payment_in_progress":
		return problem.Code, public.ErrInProgress
	case "validation_failed":
		if len(problem.Errors) == 1 && problem.Errors[0].Field == "token" && problem.Errors[0].Code == "unknown" {
			return problem.Code, public.ErrUnknownToken
		}
		return problem.Code, public.ErrUnavailable // a mistake in this code, and nothing was started
	}
	return problem.Code, public.ErrNoAnswer
}
