// Package telemetry sends traces and metrics to somebody who shows them, over OpenTelemetry.
//
// It is off unless the environment names a receiver. The rest of the code does not have to know:
// without a receiver the library hands out spans and counters that do nothing.
//
// What goes into a span or a metric leaves the shop. So there are no emails, names, tokens, search
// words or bodies in them. Metrics carry the pattern of a route and never an id, because each new
// value of a label is one more series that the receiver has to keep.
package telemetry

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"github.com/MAJIIDMN/everything-microservices/internal/logging"
)

// The receivers. Both names are standard, and the library reads them by itself, as well as
// OTEL_TRACES_SAMPLER and OTEL_METRIC_EXPORT_INTERVAL.
const (
	tracesEndpoint  = "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"
	metricsEndpoint = "OTEL_EXPORTER_OTLP_METRICS_ENDPOINT"
)

// Tracer makes the spans of the shop. It does nothing until Start has found a receiver.
var Tracer = otel.Tracer("market")

// Meter makes the metrics of the shop. Without a receiver nobody asks its gauges for their values.
var Meter = otel.Meter("market")

// Start connects this program with the receivers that the environment names. stop sends what is
// left, and gives up after a moment: nobody waits for a receiver that is away.
func Start(ctx context.Context, service string, getenv func(string) string, log *slog.Logger) (stop func(), err error) {
	about := resource.NewSchemaless(attribute.String("service.name", service))
	var stops []func(context.Context) error
	if getenv(tracesEndpoint) != "" {
		exporter, err := otlptracehttp.New(ctx)
		if err != nil {
			return nil, err
		}
		// Spans wait in memory and leave in the background. When the queue is full they are dropped,
		// so a slow receiver costs traces and never a sale.
		provider := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exporter), sdktrace.WithResource(about))
		otel.SetTracerProvider(provider)
		stops = append(stops, provider.Shutdown)
	}
	if getenv(metricsEndpoint) != "" {
		exporter, err := otlpmetrichttp.New(ctx)
		if err != nil {
			return nil, err
		}
		provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(sdkmetric.NewPeriodicReader(exporter)), sdkmetric.WithResource(about))
		otel.SetMeterProvider(provider)
		stops = append(stops, provider.Shutdown)
	}
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) { log.Warn("telemetry", logging.Error(err)) }))
	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		var errs []error
		for _, stop := range stops {
			errs = append(errs, stop(ctx))
		}
		if err := errors.Join(errs...); err != nil {
			log.Warn("telemetry", logging.Error(err))
		}
	}, nil
}

// A trace crosses a border as one short text, the header traceparent of the W3C: the id of the
// trace, the id of the span that comes before, and whether somebody records it.
const Header = "traceparent"

var format propagation.TraceContext

// Traceparent returns the text for the current span, or "" without one.
func Traceparent(ctx context.Context) string {
	carrier := propagation.MapCarrier{}
	format.Inject(ctx, carrier)
	return carrier[Header]
}

// From returns a context that goes on with the trace that the text names. Everything else is
// ignored, because it may come from outside.
func From(ctx context.Context, traceparent string) context.Context {
	return format.Extract(ctx, propagation.MapCarrier{Header: traceparent})
}

// Resume starts a span in the trace of an earlier step that somebody has stored. The request that
// runs now belongs to another trace, such as a report of the payment provider. The two get a link.
func Resume(ctx context.Context, traceparent, name string) (context.Context, trace.Span) {
	now := trace.SpanContextFromContext(ctx)
	earlier := trace.SpanContextFromContext(From(context.Background(), traceparent))
	if !earlier.IsValid() || earlier.TraceID() == now.TraceID() {
		return Tracer.Start(ctx, name)
	}
	return Tracer.Start(trace.ContextWithRemoteSpanContext(ctx, earlier), name, trace.WithLinks(trace.Link{SpanContext: now}))
}
