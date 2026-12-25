package messaging

import (
	"context"
	"errors"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/MAJIIDMN/everything-microservices/internal/telemetry"
)

// startSpan goes on with the trace of an event. The gap in front of the span is the time that the
// event has waited.
func startSpan(ctx context.Context, does, who string, event Event, kind trace.SpanKind) (context.Context, trace.Span) {
	return telemetry.Tracer.Start(telemetry.From(ctx, event.Traceparent), does+" "+event.Type,
		trace.WithSpanKind(kind), trace.WithAttributes(
			attribute.String("messaging.system", "nats"),
			attribute.String("market.module", who),
			attribute.String("market.event_id", event.ID.String()),
			attribute.String("market.subject", event.Subject)))
}

// Observe measures how well events flow, each time the metrics leave. senders are the modules of
// this process that have an outbox.
func (b *Bus) Observe(meter metric.Meter, senders []*Module) error {
	age, err1 := meter.Float64ObservableGauge("market.outbox.age", metric.WithUnit("s"),
		metric.WithDescription("How long the oldest event waits for the broker. It grows while the broker is away."))
	lag, err2 := meter.Int64ObservableGauge("market.consumer.lag", metric.WithUnit("{event}"),
		metric.WithDescription("Events at the broker that a listener has not handled yet."))
	dead, err3 := meter.Int64ObservableGauge("market.dead_letters", metric.WithUnit("{event}"),
		metric.WithDescription("Events that a listener failed on five times. Somebody has to look at them."))
	if err := errors.Join(err1, err2, err3); err != nil {
		return err
	}
	_, err := meter.RegisterCallback(func(ctx context.Context, to metric.Observer) error {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		var errs []error
		for _, module := range senders {
			seconds, err := module.OutboxAge(ctx)
			errs = append(errs, err)
			if err == nil {
				to.ObserveFloat64(age, seconds.Seconds(), metric.WithAttributes(attribute.String("module", module.Name)))
			}
		}
		observeLag := func(info *jetstream.ConsumerInfo) {
			to.ObserveInt64(lag, int64(info.NumPending)+int64(info.NumAckPending), metric.WithAttributes(attribute.String("consumer", info.Name)))
		}
		consumers, err := b.consumers(ctx)
		errs = append(errs, err)
		if b.StreamsOfOthers {
			for _, consumer := range consumers {
				info, err := consumer.Info(ctx)
				if errors.Is(err, jetstream.ErrConsumerNotFound) { // the broker has lost its disk
					b.forgetConsumers()
					continue
				}
				errs = append(errs, err)
				if err == nil {
					observeLag(info)
				}
			}
		} else if err == nil {
			errs = append(errs, b.observeStreams(ctx, observeLag, func(letters int64) { to.ObserveInt64(dead, letters) }))
		}
		if err := errors.Join(errs...); err != nil {
			// Not returned: the library would then send none of the numbers. Those that are there count
			// most when something is away.
			otel.Handle(err)
		}
		return nil
	}, age, lag, dead)
	return err
}

// observeStreams looks at both streams, which is up to the core. It sees every consumer, also that of a
// service that is away and cannot tell how much waits for it.
func (b *Bus) observeStreams(ctx context.Context, lag func(*jetstream.ConsumerInfo), dead func(letters int64)) error {
	events, err1 := b.broker.js.Stream(ctx, b.broker.name)
	letters, err2 := b.broker.js.Stream(ctx, b.broker.deadName())
	if err := errors.Join(err1, err2); err != nil {
		if errors.Is(err, jetstream.ErrStreamNotFound) { // the broker has lost its disk
			b.forgetConsumers()
		}
		return err
	}
	dead(int64(letters.CachedInfo().State.Msgs))
	consumers := events.ListConsumers(ctx)
	for info := range consumers.Info() {
		lag(info)
	}
	return consumers.Err()
}

// OutboxAge is how long the oldest event of the module waits for the broker. It is 0 when none waits,
// and in the place that the module has left.
func (m *Module) OutboxAge(ctx context.Context) (time.Duration, error) {
	if here, err := m.here(ctx); err != nil || !here {
		return 0, err
	}
	var oldest *time.Time
	err := m.DB.QueryRow(ctx, "SELECT min(occurred_at) FROM "+m.Name+".outbox WHERE published_at IS NULL").Scan(&oldest)
	if err != nil || oldest == nil {
		return 0, err
	}
	return max(0, m.Now().Sub(*oldest)), nil
}
