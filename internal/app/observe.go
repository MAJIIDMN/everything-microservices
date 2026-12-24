package app

import (
	"context"
	"errors"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Observe measures what a request does not show: events that wait and orders that do not move on.
func (a *App) Observe(meter metric.Meter) error {
	stuck, err := meter.Int64ObservableGauge("market.orders.stuck", metric.WithUnit("{order}"),
		metric.WithDescription("Orders that wait in the same state for more than 5 minutes."))
	if err != nil {
		return err
	}
	_, err = meter.RegisterCallback(func(ctx context.Context, to metric.Observer) error {
		numbers, err := a.Ordering.Stuck(ctx)
		for state, number := range numbers {
			to.ObserveInt64(stuck, number, metric.WithAttributes(attribute.String("state", state)))
		}
		return err
	}, stuck)
	return errors.Join(err, a.Bus.Observe(meter, a.Publishers))
}
