package api

import (
	"math"
	"net/http"

	"github.com/MAJIIDMN/everything-microservices/internal/service"
)

// webhook takes the reports of the payment provider. Nothing in the body counts before the
// signature is checked.
func (a *API) webhook(w http.ResponseWriter, r *http.Request) error {
	timestamp, err := requiredHeader(r, "X-Provider-Timestamp")
	if err != nil {
		return err
	}
	seconds, code := parseInteger(timestamp, math.MinInt64, noLimit)
	if code != "" {
		return invalid("X-Provider-Timestamp", code)
	}
	signature, err := requiredHeader(r, "X-Provider-Signature")
	if err != nil {
		return err
	}
	content, err := readContent(w, r, smallBody)
	if err != nil {
		return err
	}
	if err := a.Service.CheckSignature(timestamp, seconds, signature, content); err != nil {
		return err
	}
	in, err := parseBody(content)
	if err != nil {
		return err
	}
	event := service.ProviderEvent{
		ID:          in.text("id", 0, noLimit),
		Type:        in.oneOf("type", "charge.captured", "charge.failed", "charge.refunded"),
		ChargeID:    in.text("charge_id", 0, noLimit),
		FailureCode: in.optionalText("failure_code"),
		CreatedAt:   in.time("created_at"),
	}
	in.ignoreOthers()
	if err := in.check(); err != nil {
		return err
	}
	if err := a.Service.HandleEvent(r.Context(), event); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
