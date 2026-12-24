// Command payments is the payments service: one module of the shop with its own process and its
// own database. It needs neither the core nor anything from the database of the core.
//
//	payments          serve
//	payments migrate  bring its database up to date
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/MAJIIDMN/everything-microservices/internal/app/paymentsapp"
	"github.com/MAJIIDMN/everything-microservices/internal/config"
	"github.com/MAJIIDMN/everything-microservices/internal/database"
	"github.com/MAJIIDMN/everything-microservices/internal/logging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/provider"
	"github.com/MAJIIDMN/everything-microservices/internal/serve"
	"github.com/MAJIIDMN/everything-microservices/internal/telemetry"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "payments:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, getenv func(string) string, logs io.Writer) error {
	cfg, err := config.LoadPayments(getenv)
	if err != nil {
		return err
	}
	switch strings.Join(args, " ") {
	case "":
	case "migrate":
		return database.MigratePayments(ctx, cfg.DatabaseURL)
	default:
		return fmt.Errorf("unknown arguments %q", args)
	}
	log := logging.New(logs)
	service, err := paymentsapp.New(paymentsapp.Options{
		DatabaseURL:   cfg.DatabaseURL,
		PoolSize:      cfg.DBPoolSize,
		BrokerURL:     cfg.BrokerURL,
		Stream:        cfg.Stream,
		Log:           log,
		ServiceSecret: cfg.ServiceSecret,
		Provider:      provider.New(cfg.ProviderURL),
		WebhookSecret: cfg.WebhookSecret,
		CheckAfter:    cfg.CheckAfter,
	})
	if err != nil {
		return err
	}
	defer service.Close()
	stop, err := telemetry.Start(ctx, "payments", getenv, log)
	if err != nil {
		return err
	}
	defer stop()
	if err := service.Observe(telemetry.Meter); err != nil {
		return err
	}
	return serve.Run(ctx, log, cfg.Address, service.Handler(), service.Jobs()...)
}
