// Command market is the application: the HTTP API and its background work in one process.
//
//	market          serve
//	market migrate  bring the database up to date
//	market migrate expand  only what can run while the stage before still serves
//	market audit    compare what the modules know about orders, payments and courses
//	market events   list the events that a listener failed on five times
//	market events replay  send them again
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/MAJIIDMN/everything-microservices/internal/app"
	"github.com/MAJIIDMN/everything-microservices/internal/audit"
	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/config"
	"github.com/MAJIIDMN/everything-microservices/internal/database"
	"github.com/MAJIIDMN/everything-microservices/internal/logging"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/client"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/provider"
	payments "github.com/MAJIIDMN/everything-microservices/internal/modules/payments/public"
	"github.com/MAJIIDMN/everything-microservices/internal/serve"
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
	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}
	command := strings.Join(args, " ")
	switch command {
	case "", "audit", "events", "events replay":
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
	handler := shop.Handler()
	if cfg.WebDir != "" {
		if _, err := os.Stat(filepath.Join(cfg.WebDir, "index.html")); err != nil {
			return fmt.Errorf("MARKET_WEB_DIR holds no build of the frontend: %w", err)
		}
		handler = web.Handler(os.DirFS(cfg.WebDir), handler)
	}
	return serve.Run(ctx, log, cfg.Address, handler, shop.Jobs()...)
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
		report, err := audit.Run(ctx, audit.Sources{DatabaseURL: cfg.DatabaseURL, PaymentsDatabaseURL: cfg.PaymentsDatabaseURL, Bus: shop.Bus})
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
