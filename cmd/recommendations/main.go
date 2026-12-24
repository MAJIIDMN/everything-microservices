// Command recommendations is the recommendations service: one module of the shop with its own process
// and its own copy of what it needs. It needs neither the core nor the database of the core.
//
//	recommendations          serve
//	recommendations migrate  bring its database up to date
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/MAJIIDMN/everything-microservices/internal/app/recommendationsapp"
	"github.com/MAJIIDMN/everything-microservices/internal/config"
	"github.com/MAJIIDMN/everything-microservices/internal/database"
	"github.com/MAJIIDMN/everything-microservices/internal/logging"
	"github.com/MAJIIDMN/everything-microservices/internal/serve"
	"github.com/MAJIIDMN/everything-microservices/internal/telemetry"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "recommendations:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, getenv func(string) string, logs io.Writer) error {
	cfg, err := config.LoadRecommendations(getenv)
	if err != nil {
		return err
	}
	switch strings.Join(args, " ") {
	case "":
	case "migrate":
		return database.MigrateRecommendations(ctx, cfg.DatabaseURL)
	default:
		return fmt.Errorf("unknown arguments %q", args)
	}
	log := logging.New(logs)
	service, err := recommendationsapp.New(recommendationsapp.Options{
		DatabaseURL: cfg.DatabaseURL,
		PoolSize:    cfg.DBPoolSize,
		BrokerURL:   cfg.BrokerURL,
		Stream:      cfg.Stream,
		Log:         log,
		TokenKey:    cfg.TokenKey,
	})
	if err != nil {
		return err
	}
	defer service.Close()
	stop, err := telemetry.Start(ctx, "recommendations", getenv, log)
	if err != nil {
		return err
	}
	defer stop()
	if err := service.Observe(telemetry.Meter); err != nil {
		return err
	}
	return serve.Run(ctx, log, cfg.Address, service.Handler(), service.Jobs()...)
}
