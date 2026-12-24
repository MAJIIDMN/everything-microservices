// Command market is the application: the HTTP API and its background work in one process.
//
//	market          serve
//	market migrate  bring the database up to date
//	market migrate expand  only what can run while the stage before still serves
//	market audit    compare what the modules know about orders, payments and courses
//	market events   list the events that a listener failed on five times
//	market events replay  send them again
//	market cutover payments           move payments into its service
//	market cutover payments rollback  and back into the core
//	market cutover recommendations 10   send 10 % of these requests to the service, 0 brings them back
//	market token-key          print the public key that checks access tokens, from MARKET_TOKEN_SECRET
package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/app"
	"github.com/MAJIIDMN/everything-microservices/internal/audit"
	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/config"
	"github.com/MAJIIDMN/everything-microservices/internal/cutover"
	"github.com/MAJIIDMN/everything-microservices/internal/database"
	"github.com/MAJIIDMN/everything-microservices/internal/logging"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/client"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/provider"
	payments "github.com/MAJIIDMN/everything-microservices/internal/modules/payments/public"
	"github.com/MAJIIDMN/everything-microservices/internal/serve"
	"github.com/MAJIIDMN/everything-microservices/internal/telemetry"
	"github.com/MAJIIDMN/everything-microservices/internal/web"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "market:", err)
		os.Exit(1)
	}
}

// run serves until ctx ends, then finishes the open requests and the rounds of the worker.
func run(ctx context.Context, args []string, getenv func(string) string, logs io.Writer) error {
	command := strings.Join(args, " ")
	if command == "token-key" { // it needs no other setting, so it can run before there are any
		fmt.Println(base64.StdEncoding.EncodeToString(auth.Tokens{Secret: []byte(getenv("MARKET_TOKEN_SECRET"))}.PublicKey()))
		return nil
	}
	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}
	if share, ok := strings.CutPrefix(command, "cutover recommendations "); ok {
		percent, err := strconv.Atoi(share)
		if err != nil {
			return fmt.Errorf("%q is not a share in percent", share)
		}
		return moveRecommendations(ctx, cfg, percent)
	}
	switch command {
	case "", "audit", "events", "events replay":
	case "cutover payments", "cutover payments rollback":
		return movePayments(ctx, cfg, command == "cutover payments rollback")
	case "migrate":
		return database.Migrate(ctx, cfg.DatabaseURL)
	case "migrate expand":
		return database.Expand(ctx, cfg.DatabaseURL)
	default:
		return fmt.Errorf("unknown arguments %q", args)
	}
	log := logging.New(logs)
	var service payments.Payments
	if cfg.PaymentsURL != "" {
		service = client.New(cfg.PaymentsURL, auth.ServiceTokens{Secret: []byte(cfg.PaymentsSecret), Now: time.Now})
	}
	shop, err := app.New(app.Options{
		DatabaseURL:             cfg.DatabaseURL,
		PoolSize:                cfg.DBPoolSize,
		BrokerURL:               cfg.BrokerURL,
		Stream:                  cfg.Stream,
		Log:                     log,
		Gateway:                 cfg.Gateway,
		TokenSecret:             cfg.TokenSecret,
		RegistrationsPerAddress: cfg.RegistrationsPerAddress,
		TimeToPay:               cfg.TimeToPay,
		Provider:                provider.New(cfg.ProviderURL),
		WebhookSecret:           cfg.WebhookSecret,
		CheckPaymentsAfter:      cfg.CheckPaymentsAfter,
		PaymentsService:         service,
	})
	if err != nil {
		return err
	}
	defer shop.Close()
	if command != "" {
		return operate(ctx, command, cfg, shop)
	}
	stop, err := telemetry.Start(ctx, "core", getenv, log)
	if err != nil {
		return err
	}
	defer stop()
	if err := shop.Observe(telemetry.Meter); err != nil {
		return err
	}
	handler := shop.Handler()
	if cfg.WebDir != "" {
		if _, err := os.Stat(filepath.Join(cfg.WebDir, "index.html")); err != nil {
			return fmt.Errorf("MARKET_WEB_DIR holds no build of the frontend: %w", err)
		}
		handler = web.Handler(os.DirFS(cfg.WebDir), handler)
	}
	return serve.Run(ctx, log, cfg.Address, handler, shop.Jobs()...)
}

// movePayments needs no running core. It works with the two databases.
func movePayments(ctx context.Context, cfg config.Config, back bool) error {
	if cfg.PaymentsURL == "" || cfg.PaymentsDatabaseURL == "" {
		return errors.New("MARKET_PAYMENTS_URL and MARKET_PAYMENTS_DATABASE_URL are needed")
	}
	service := client.New(cfg.PaymentsURL, auth.ServiceTokens{Secret: []byte(cfg.PaymentsSecret), Now: time.Now})
	return cutover.Payments(ctx, cutover.Options{
		CoreURL:    cfg.DatabaseURL,
		ServiceURL: cfg.PaymentsDatabaseURL,
		RouteFile:  cfg.GatewayRoute,
		Log:        os.Stdout,
		// It reads the token of the core and its database, and says that it is not its turn yet.
		Check: func(ctx context.Context) error {
			if _, err := service.Known(ctx, []uuid.UUID{}); !errors.Is(err, payments.ErrMoved) {
				return fmt.Errorf("%s: %w", cfg.PaymentsURL, err)
			}
			return nil
		},
	}, back)
}

func moveRecommendations(ctx context.Context, cfg config.Config, share int) error {
	if cfg.RecommendationsURL == "" || cfg.RecommendationsDatabaseURL == "" {
		return errors.New("MARKET_RECOMMENDATIONS_URL and MARKET_RECOMMENDATIONS_DATABASE_URL are needed")
	}
	return cutover.Recommendations(ctx, cutover.Options{
		CoreURL:    cfg.DatabaseURL,
		ServiceURL: cfg.RecommendationsDatabaseURL,
		RouteFile:  cfg.RecommendationsGatewayRoute,
		Log:        os.Stdout,
		Check: func(ctx context.Context) error {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			request, err := http.NewRequestWithContext(ctx, "GET", cfg.RecommendationsURL+"/readyz", nil)
			if err != nil {
				return err
			}
			answer, err := http.DefaultClient.Do(request)
			if err != nil {
				return err
			}
			defer func() { _ = answer.Body.Close() }()
			if answer.StatusCode != http.StatusOK {
				return fmt.Errorf("%s answers %d", request.URL, answer.StatusCode)
			}
			return nil
		},
	}, share)
}

// operate runs a command for the people who look after the shop.
func operate(ctx context.Context, command string, cfg config.Config, shop *app.App) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	// The connection to the broker is made in the background.
	for started := time.Now(); shop.Bus.Ready(ctx) != nil; time.Sleep(50 * time.Millisecond) {
		if time.Since(started) > 5*time.Second {
			return messaging.ErrNoBroker
		}
	}
	if command == "audit" {
		report, err := audit.Run(ctx, audit.Sources{DatabaseURL: cfg.DatabaseURL, PaymentsDatabaseURL: cfg.PaymentsDatabaseURL,
			RecommendationsDatabaseURL: cfg.RecommendationsDatabaseURL, Bus: shop.Bus})
		if err != nil {
			return err
		}
		fmt.Print(report)
		return report.Err()
	}
	letters, err := shop.Bus.DeadLetters(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, letter := range letters {
		fmt.Printf("%s failed on %s %s: %s\n", letter.Listener, letter.Event.Type, letter.Event.ID, letter.Reason)
		if command == "events replay" {
			errs = append(errs, shop.Bus.Replay(ctx, letter))
		}
	}
	fmt.Printf("%d dead letters\n", len(letters))
	return errors.Join(errs...)
}
