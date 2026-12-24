// Package app puts the application together: it gives each module its connections and the modules
// it may call. Only this package and the commands know all modules.
package app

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
	catalogapi "github.com/MAJIIDMN/everything-microservices/internal/modules/catalog/api"
	catalog "github.com/MAJIIDMN/everything-microservices/internal/modules/catalog/domain"
	identityapi "github.com/MAJIIDMN/everything-microservices/internal/modules/identity/api"
	identity "github.com/MAJIIDMN/everything-microservices/internal/modules/identity/domain"
	learningapi "github.com/MAJIIDMN/everything-microservices/internal/modules/learning/api"
	learning "github.com/MAJIIDMN/everything-microservices/internal/modules/learning/domain"
	orderingapi "github.com/MAJIIDMN/everything-microservices/internal/modules/ordering/api"
	ordering "github.com/MAJIIDMN/everything-microservices/internal/modules/ordering/domain"
	paymentsapi "github.com/MAJIIDMN/everything-microservices/internal/modules/payments/api"
	payments "github.com/MAJIIDMN/everything-microservices/internal/modules/payments/domain"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/provider"
	recommendationsapi "github.com/MAJIIDMN/everything-microservices/internal/modules/recommendations/api"
	recommendations "github.com/MAJIIDMN/everything-microservices/internal/modules/recommendations/domain"
	"github.com/MAJIIDMN/everything-microservices/internal/worker"
)

type Options struct {
	DatabaseURL string
	PoolSize    int32 // connections of each module

	Now            func() time.Time // time.Now when it is nil
	Log            *slog.Logger
	TokenSecret    string        // signs the access tokens
	RequestTimeout time.Duration // 10 seconds when it is 0

	RegistrationsPerAddress int           // in 15 minutes
	TimeToPay               time.Duration // an order without a payment is cancelled after it
	Provider                *provider.Client
	WebhookSecret           string        // shared with the provider
	CheckPaymentsAfter      time.Duration // without a report the provider is asked after this time
}

type App struct {
	Identity        *identity.Service
	Catalog         *catalog.Service
	Ordering        *ordering.Service
	Payments        *payments.Service
	Learning        *learning.Service
	Recommendations *recommendations.Service

	options    Options
	pools      []*pgxpool.Pool
	bus        *messaging.Bus
	publishers []*messaging.Module
}

// New connects the modules. The pools connect on first use, so it works without a database.
func New(options Options) (*App, error) {
	if options.Now == nil {
		options.Now = time.Now
	}
	bus := messaging.NewBus(options.Now, options.Log)
	a := &App{options: options, bus: bus}
	modules := map[string]*messaging.Module{}
	for _, name := range []string{"identity", "catalog", "ordering", "payments", "learning", "recommendations"} {
		pool, err := database.Open(options.DatabaseURL, name, options.PoolSize)
		if err != nil {
			a.Close()
			return nil, err
		}
		a.pools = append(a.pools, pool)
		modules[name] = bus.Module(name, pool)
	}
	for _, name := range []string{"catalog", "ordering", "payments", "learning"} {
		a.publishers = append(a.publishers, modules[name])
	}
	a.Identity = identity.New(modules["identity"], identity.Options{RegistrationsPerAddress: options.RegistrationsPerAddress})
	a.Catalog = catalog.New(modules["catalog"])
	a.Payments = payments.New(modules["payments"], payments.Options{
		Provider:      options.Provider,
		WebhookSecret: options.WebhookSecret,
		CheckAfter:    options.CheckPaymentsAfter,
		Log:           options.Log,
	})
	a.Ordering = ordering.New(modules["ordering"], a.Catalog, a.Payments, ordering.Options{TimeToPay: options.TimeToPay, Log: options.Log})
	a.Learning = learning.New(modules["learning"], a.Catalog)
	a.Recommendations = recommendations.New(modules["recommendations"])
	return a, nil
}

func (a *App) Close() {
	for _, pool := range a.pools {
		pool.Close()
	}
}

// Ready returns an error when a module cannot reach its data.
func (a *App) Ready(ctx context.Context) error {
	var errs []error
	for _, pool := range a.pools {
		errs = append(errs, pool.Ping(ctx))
	}
	return errors.Join(errs...)
}

// Jobs is the background work. Every process runs it.
func (a *App) Jobs() []worker.Job {
	jobs := []worker.Job{
		{Name: "expire orders", Pause: time.Second, Run: a.Ordering.ExpireOrders},
		{Name: "end lost attempts", Pause: 10 * time.Second, Run: a.Ordering.EndLostAttempts},
		{Name: "settle payments", Pause: time.Second, Run: a.Payments.Settle},
		{Name: "delete expired rows", Pause: 10 * time.Minute, Run: a.Identity.DeleteExpired},
	}
	for _, module := range a.publishers {
		jobs = append(jobs, module.Jobs()...)
	}
	return jobs
}

// Deliver sends events in place of the relay, for tests. With names it empties the outbox of
// these modules once, in this order. Without names it goes on until no module has an event that
// is due.
func (a *App) Deliver(ctx context.Context, names ...string) error {
	publishers := a.publishers
	if names != nil {
		publishers = nil
		for _, name := range names {
			i := slices.IndexFunc(a.publishers, func(m *messaging.Module) bool { return m.Name == name })
			publishers = append(publishers, a.publishers[i])
		}
	}
	for busy := true; busy; {
		busy = false
		for _, module := range publishers {
			for {
				found, err := module.Deliver(ctx)
				if err != nil {
					return err
				}
				if !found {
					break
				}
				busy = names == nil
			}
		}
	}
	return nil
}

// Subscriptions lists who listens to which event.
func (a *App) Subscriptions() []messaging.Subscription { return a.bus.Subscriptions() }

func (a *App) routes() httpapi.Routes {
	callers := httpapi.Callers{Tokens: auth.Tokens{Secret: []byte(a.options.TokenSecret), Now: a.options.Now}}
	routes := httpapi.Routes{
		"GET /healthz":      a.health,
		"GET /readyz":       a.ready,
		"GET /openapi.yaml": a.contract,
	}
	maps.Copy(routes, identityapi.Routes(a.Identity, callers))
	maps.Copy(routes, catalogapi.Routes(a.Catalog, callers))
	maps.Copy(routes, orderingapi.Routes(a.Ordering, callers))
	maps.Copy(routes, paymentsapi.Routes(a.Payments))
	maps.Copy(routes, learningapi.Routes(a.Learning, callers))
	maps.Copy(routes, recommendationsapi.Routes(a.Recommendations, callers))
	return routes
}

// Patterns lists the routes, for the comparison with the contract.
func (a *App) Patterns() []string {
	return slices.Sorted(maps.Keys(a.routes()))
}

// Handler returns the whole API as one http.Handler.
func (a *App) Handler() http.Handler {
	server := httpapi.Server{Routes: a.routes(), Log: a.options.Log, Timeout: a.options.RequestTimeout}
	return server.Handler()
}
