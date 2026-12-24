// Package api is the HTTP side of payments: the webhook of the provider.
package api

import (
	"math"
	"net/http"

	"github.com/MAJIIDMN/everything-microservices/internal/httpapi"

	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/domain"
)

type api struct {
	service *domain.Service
}

// Routes lists what this module answers.
func Routes(service *domain.Service) httpapi.Routes {
	a := &api{service: service}
	return httpapi.Routes{
		"POST /v1/payments/webhook": a.webhook,
	}
}

// webhook takes the reports of the payment provider. Nothing in the body counts before the
// signature is checked.
func (a *api) webhook(w http.ResponseWriter, r *http.Request) error {
	timestamp, err := httpapi.RequiredHeader(r, "X-Provider-Timestamp")
	if err != nil {
		return err
	}
	seconds, code := httpapi.ParseInteger(timestamp, math.MinInt64, httpapi.NoLimit)
	if code != "" {
		return httpapi.Invalid("X-Provider-Timestamp", code)
	}
	signature, err := httpapi.RequiredHeader(r, "X-Provider-Signature")
	if err != nil {
		return err
	}
	content, err := httpapi.ReadContent(w, r, httpapi.SmallBody)
	if err != nil {
		return err
	}
	if err := a.service.CheckSignature(timestamp, seconds, signature, content); err != nil {
		return err
	}
	in, err := httpapi.ParseBody(content)
	if err != nil {
		return err
	}
	event := domain.ProviderEvent{
		ID:          in.Text("id", 0, domain.LongestID),
		Type:        in.OneOf("type", "charge.captured", "charge.failed", "charge.refunded"),
		ChargeID:    in.Text("charge_id", 0, domain.LongestID),
		FailureCode: in.OptionalText("failure_code"),
		CreatedAt:   in.Time("created_at"),
	}
	in.IgnoreOthers()
	if err := in.Check(); err != nil {
		return err
	}
	if err := a.service.HandleEvent(r.Context(), event); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
