package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/httpapi"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/domain"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/public"
	"github.com/MAJIIDMN/everything-microservices/internal/problem"
)

const startTimeout = 10 * time.Second

// InternalRoutes lists what the payments service answers the core. The contract is
// contracts/payments-internal.yaml. Inside of the core nobody serves these: there ordering calls
// the module directly.
func InternalRoutes(service *domain.Service, tokens auth.ServiceTokens) httpapi.Routes {
	a := &api{service: service}
	onlyCore := func(next httpapi.HandlerFunc) httpapi.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) error {
			token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok || !tokens.Valid(token, "core", "payments") {
				return problem.New(problem.Unauthenticated)
			}
			return next(w, r)
		}
	}
	return httpapi.Routes{
		"POST /internal/v1/payments":       onlyCore(a.start),
		"POST /internal/v1/payments/known": onlyCore(a.known),
	}
}

func (a *api) start(w http.ResponseWriter, r *http.Request) error {
	// The core passes on what a learner sent. JSON can make that text up to six times as long.
	in, err := httpapi.ReadBody(w, r, 8*httpapi.SmallBody)
	if err != nil {
		return err
	}
	start := public.Start{
		PaymentID:   in.ID("payment_id"),
		OrderID:     in.ID("order_id"),
		AmountMinor: in.Integer("amount_minor", 1, httpapi.NoLimit),
		Currency:    in.OneOf("currency", "USD"),
		Token:       in.Secret("token", 0, httpapi.NoLimit),
	}
	if err := in.Check(); err != nil {
		return err
	}
	// It is carried through even when the core is gone. Otherwise the payment would stay without a
	// charge until the worker asks.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), startTimeout)
	defer cancel()
	if err := a.service.Start(ctx, start); err != nil {
		return explain(err)
	}
	w.WriteHeader(http.StatusAccepted)
	return nil
}

func (a *api) known(w http.ResponseWriter, r *http.Request) error {
	in, err := httpapi.ReadBody(w, r, httpapi.SmallBody)
	if err != nil {
		return err
	}
	ids := in.IDs("payment_ids", 100)
	if err := in.Check(); err != nil {
		return err
	}
	known, err := a.service.Known(r.Context(), ids)
	if err != nil {
		return explain(err)
	}
	return httpapi.Reply(w, http.StatusOK, map[string]any{"payment_ids": known})
}

// explain turns the answers that ordering understands into problem documents. Every other error
// keeps its meaning: the caller cannot know what happened.
func explain(err error) error {
	switch {
	case errors.Is(err, public.ErrUnknownToken):
		return httpapi.Invalid("token", "unknown")
	case errors.Is(err, public.ErrUnavailable):
		return &problem.Error{Code: problem.PaymentsUnavailable, RetryAfter: 30 * time.Second}
	case errors.Is(err, public.ErrInProgress):
		return problem.New(problem.PaymentInProgress)
	case errors.Is(err, public.ErrMoved):
		return &problem.Error{Code: problem.PaymentsMoved, RetryAfter: time.Second}
	}
	return err
}
