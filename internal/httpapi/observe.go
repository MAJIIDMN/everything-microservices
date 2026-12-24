package httpapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/MAJIIDMN/everything-microservices/internal/telemetry"
)

// The library only refuses a name or a unit that it cannot use, and this one is fine.
var duration, _ = telemetry.Meter.Float64Histogram("http.server.request.duration", metric.WithUnit("s"),
	metric.WithDescription("How long a request took."),
	metric.WithExplicitBucketBoundaries(.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10))

// observe starts the span of a request, in the trace that the gateway or another service has begun.
// done ends it and measures the time.
//
// Both carry the pattern of the route, "GET /v1/orders/{order_id}", and not the path: a path holds
// ids, and a query holds what somebody searches for.
func observe(r *http.Request, pattern string) (ctx context.Context, done func(status int, took time.Duration)) {
	if strings.HasSuffix(pattern, "/healthz") || strings.HasSuffix(pattern, "/readyz") {
		return r.Context(), func(int, time.Duration) {} // every two seconds, and nobody looks for them
	}
	if pattern == "" {
		pattern = "no route"
	}
	route := attribute.String("http.route", pattern)
	ctx, span := telemetry.Tracer.Start(telemetry.From(r.Context(), r.Header.Get(telemetry.Header)), pattern,
		trace.WithSpanKind(trace.SpanKindServer), trace.WithAttributes(route))
	return ctx, func(status int, took time.Duration) {
		code := attribute.Int("http.response.status_code", status)
		span.SetAttributes(code)
		if status >= 500 {
			span.SetStatus(codes.Error, "")
		}
		span.End()
		duration.Record(ctx, took.Seconds(), metric.WithAttributes(route, code))
	}
}
