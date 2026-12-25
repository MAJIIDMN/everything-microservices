// Package app puts the application together: it gives each module its connections and the modules
// it may call. Only this package and the commands know all modules.
package app

import (
	"cmp"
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
	paymentspublic "github.com/MAJIIDMN/everything-microservices/internal/modules/payments/public"
	recommendationsapi "github.com/MAJIIDMN/everything-microservices/internal/modules/recommendations/api"
	recommendations "github.com/MAJIIDMN/everything-microservices/internal/modules/recommendations/domain"
	"github.com/MAJIIDMN/everything-microservices/internal/worker"
)

type Options struct {
	DatabaseURL string
	PoolSize    int32 // connections of each module
	BrokerURL   string
	Stream      string // the name of this shop at the broker

	Now            func() time.Time // time.Now when it is nil
	Log            *slog.Logger
	TokenSecret    string        // signs the access tokens
	RequestTimeout time.Duration // 10 seconds when it is 0
	Gateway        string        // the address of the proxy in front, "" without one

	RegistrationsPerAddress int           // in 15 minutes
	TimeToPay               time.Duration // an order without a payment is cancelled after it
	Provider                *provider.Client
	WebhookSecret           string        // shared with the provider
	CheckPaymentsAfter      time.Duration // without a report the provider is asked after this time

	WaitForMove     time.Duration           // a payment waits this long for a cut-over, 5 seconds when it is 0
	PaymentsService paymentspublic.Payments // for the time after payments has moved, nil without a service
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
	broker     *messaging.Broker
	Bus        *messaging.Bus
	Publishers []*messaging.Module // the modules that send events
	Listeners  []*messaging.Module // the modules that handle them
}

// New connects the modules. The pools connect on first use and the broker in the background, so it
// works without either.
func New(options Options) (*App, error) {
	if options.Now == nil {
		options.Now = time.Now
	}
	broker, err := messaging.Connect(options.BrokerURL, options.Stream, options.Log)
	if err != nil {
		return nil, err
	}
	bus := messaging.NewBus(broker, options.Now, options.Log)
	a := &App{options: options, broker: broker, Bus: bus}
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
		a.Publishers = append(a.Publishers, modules[name])
	}
	for _, name := range []string{"catalog", "ordering", "payments", "learning", "recommendations"} {
		a.Listeners = append(a.Listeners, modules[name])
	}
	a.Identity = identity.New(modules["identity"], identity.Options{RegistrationsPerAddress: options.RegistrationsPerAddress})
	a.Catalog = catalog.New(modules["catalog"])
	a.Payments = payments.New(modules["payments"], payments.Options{
		Provider:      options.Provider,
		WebhookSecret: options.WebhookSecret,
		CheckAfter:    options.CheckPaymentsAfter,
		Log:           options.Log,
	})
	place := paymentsPlace{module: a.Payments, service: options.PaymentsService, wait: cmp.Or(options.WaitForMove, 5*time.Second)}
	a.Ordering = ordering.New(modules["ordering"], a.Catalog, place, ordering.Options{TimeToPay: options.TimeToPay, Log: options.Log})
	a.Learning = learning.New(modules["learning"], a.Catalog)
	a.Recommendations = recommendations.New(modules["recommendations"])
	modules["recommendations"].AloneAtBroker = true // the service listens under a name of its own
	modules["recommendations"].Here = a.Recommendations.Here
	return a, nil
}

func (a *App) Close() {
	for _, pool := range a.pools {
		pool.Close()
	}
	a.broker.Close()
}

// Ready returns an error when a module cannot reach its data, or when the broker does not answer.
// Nothing may stop sending requests because of it: they work without the broker.
func (a *App) Ready(ctx context.Context) error {
	errs := []error{a.broker.Ready(ctx)}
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
	for _, module := range a.Publishers {
		jobs = append(jobs, module.Relays()...)
	}
	for _, module := range a.Listeners {
		jobs = append(jobs, module.Listeners()...)
	}
	return jobs
}

func (a *App) routes() httpapi.Routes {
	tokens := auth.Tokens{Secret: []byte(a.options.TokenSecret), Now: a.options.Now}
	callers := httpapi.Callers{Tokens: tokens.Reader()}
	routes := httpapi.HealthRoutes(a.Ready)
	routes["GET /openapi.yaml"] = a.contract
	maps.Copy(routes, identityapi.Routes(a.Identity, callers, tokens))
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
	server := httpapi.Server{Routes: a.routes(), Log: a.options.Log, Timeout: a.options.RequestTimeout, Gateway: a.options.Gateway}
	return server.Handler()
}
