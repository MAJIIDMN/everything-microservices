// Package paymentsapp puts the payments service together: the module payments with a database of
// its own, and nothing of the other modules. The same module works inside of the core until a
// cut-over moves it here.
package paymentsapp

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/database"
	"github.com/MAJIIDMN/everything-microservices/internal/httpapi"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/api"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/domain"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/provider"
	"github.com/MAJIIDMN/everything-microservices/internal/worker"
)

type Options struct {
	DatabaseURL string
	PoolSize    int32
	BrokerURL   string
	Stream      string // the name of the shop at the broker

	Now           func() time.Time // time.Now when it is nil
	Log           *slog.Logger
	ServiceSecret string // signs the calls of the core

	Provider      *provider.Client
	WebhookSecret string        // shared with the provider
	CheckAfter    time.Duration // without a report the provider is asked after this time
}

type App struct {
	Payments *domain.Service
	Bus      *messaging.Bus
	Module   *messaging.Module

	options Options
	pool    *pgxpool.Pool
	broker  *messaging.Broker
}

// New works without a database and without a broker. Both are connected in the background.
func New(options Options) (*App, error) {
	if options.Now == nil {
		options.Now = time.Now
	}
	pool, err := database.Open(options.DatabaseURL, "payments", options.PoolSize)
	if err != nil {
		return nil, err
	}
	broker, err := messaging.Connect(options.BrokerURL, options.Stream, options.Log)
	if err != nil {
		pool.Close()
		return nil, err
	}
	bus := messaging.NewBus(broker, options.Now, options.Log)
	module := bus.Module("payments", pool)
	service := domain.New(module, domain.Options{
		Provider:      options.Provider,
		WebhookSecret: options.WebhookSecret,
		CheckAfter:    options.CheckAfter,
		Log:           options.Log,
	})
	return &App{Payments: service, Bus: bus, Module: module, options: options, pool: pool, broker: broker}, nil
}

func (a *App) Close() {
	a.pool.Close()
	a.broker.Close()
}

// Jobs is the background work. Until payments has moved here, all of it waits.
func (a *App) Jobs() []worker.Job {
	jobs := []worker.Job{{Name: "settle payments", Pause: time.Second, Run: a.Payments.Settle}}
	return slices.Concat(jobs, a.Module.Relays(), a.Module.Listeners())
}

func (a *App) routes() httpapi.Routes {
	ok := func(w http.ResponseWriter) error {
		return httpapi.Reply(w, http.StatusOK, map[string]string{"status": "ok"})
	}
	routes := httpapi.Routes{
		"GET /healthz": func(w http.ResponseWriter, _ *http.Request) error { return ok(w) },
		"GET /readyz": func(w http.ResponseWriter, r *http.Request) error {
			if err := a.Ready(r.Context()); err != nil {
				return err
			}
			return ok(w)
		},
	}
	maps.Copy(routes, api.Routes(a.Payments))
	maps.Copy(routes, api.InternalRoutes(a.Payments, auth.ServiceTokens{Secret: []byte(a.options.ServiceSecret), Now: a.options.Now}))
	return routes
}

// Patterns lists the method and path of every route.
func (a *App) Patterns() []string { return slices.Collect(maps.Keys(a.routes())) }

// Ready returns an error when the database or the broker does not answer.
func (a *App) Ready(ctx context.Context) error {
	return errors.Join(a.pool.Ping(ctx), a.broker.Ready(ctx))
}

// Handler returns the public webhook and the internal calls as one http.Handler.
func (a *App) Handler() http.Handler {
	server := httpapi.Server{Routes: a.routes(), Log: a.options.Log}
	return server.Handler()
}
