// Package recommendationsapp puts the recommendations service together: the module recommendations
// with a copy of its data in a database of its own. It only listens. It sends no events, calls
// nobody, and nobody in the shop waits for it.
package recommendationsapp

import (
	"context"
	"crypto/ed25519"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/metric"

	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/database"
	"github.com/MAJIIDMN/everything-microservices/internal/httpapi"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/recommendations/api"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/recommendations/domain"
	"github.com/MAJIIDMN/everything-microservices/internal/worker"
)

// Consumer is the name of the service at the broker. The module in the core listens to the same
// events under its own name, and each of the two gets all of them.
const Consumer = "recommendations-service"

type Options struct {
	DatabaseURL string
	PoolSize    int32
	BrokerURL   string
	Stream      string // the name of the shop at the broker

	Now      func() time.Time // time.Now when it is nil
	Log      *slog.Logger
	TokenKey ed25519.PublicKey // tells who is calling
}

type App struct {
	Bus    *messaging.Bus
	Module *messaging.Module

	service *domain.Service
	options Options
	pool    *pgxpool.Pool
	broker  *messaging.Broker
}

// New works without a database and without a broker. Both are connected in the background.
func New(options Options) (*App, error) {
	if options.Now == nil {
		options.Now = time.Now
	}
	pool, err := database.Open(options.DatabaseURL, "recommendations", options.PoolSize)
	if err != nil {
		return nil, err
	}
	broker, err := messaging.Connect(options.BrokerURL, options.Stream, options.Log)
	if err != nil {
		pool.Close()
		return nil, err
	}
	bus := messaging.NewBus(broker, options.Now, options.Log)
	bus.StreamsOfOthers = true
	module := bus.Module("recommendations", pool)
	module.Consumer = Consumer
	a := &App{Bus: bus, Module: module, options: options, pool: pool, broker: broker}
	module.Here = a.filled
	a.service = domain.New(module)
	return a, nil
}

// filled tells whether the copy from the core is complete. Before that the events wait at the broker.
func (a *App) filled(ctx context.Context) (filled bool, err error) {
	err = a.pool.QueryRow(ctx, "SELECT EXISTS (SELECT FROM recommendations.filled)").Scan(&filled)
	return filled, err
}

func (a *App) Close() {
	a.pool.Close()
	a.broker.Close()
}

// Jobs is the background work.
func (a *App) Jobs() []worker.Job { return a.Module.Listeners() }

// Ready returns an error when the database or the broker does not answer, or when the broker does not
// keep events for this service yet. The copy from the core may only be made after that.
func (a *App) Ready(ctx context.Context) error {
	return errors.Join(a.pool.Ping(ctx), a.broker.Ready(ctx), a.Bus.Subscribed(ctx))
}

// Observe measures the events that wait for this service. It sends none.
func (a *App) Observe(meter metric.Meter) error { return a.Bus.Observe(meter, nil) }

// Handler returns the public route as one http.Handler.
func (a *App) Handler() http.Handler {
	server := httpapi.Server{Routes: a.routes(), Log: a.options.Log}
	return server.Handler()
}

func (a *App) routes() httpapi.Routes {
	routes := httpapi.HealthRoutes(a.Ready)
	maps.Copy(routes, api.Routes(a.service, httpapi.Callers{Tokens: auth.Reader{Key: a.options.TokenKey, Now: a.options.Now}}))
	return routes
}

// Patterns lists the method and path of every route.
func (a *App) Patterns() []string { return slices.Sorted(maps.Keys(a.routes())) }
