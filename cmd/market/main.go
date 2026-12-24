// Command market is the application: the HTTP API and its background work in one process.
//
//	market          serve
//	market migrate  bring the database up to date
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/MAJIIDMN/everything-microservices/internal/api"
	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/config"
	"github.com/MAJIIDMN/everything-microservices/internal/logging"
	"github.com/MAJIIDMN/everything-microservices/internal/provider"
	"github.com/MAJIIDMN/everything-microservices/internal/service"
	"github.com/MAJIIDMN/everything-microservices/internal/store"
	"github.com/MAJIIDMN/everything-microservices/internal/web"
	"github.com/MAJIIDMN/everything-microservices/internal/worker"
)

// How long a stop waits for work that has begun.
const shutdownTimeout = 20 * time.Second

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
	if len(args) > 0 {
		if len(args) > 1 || args[0] != "migrate" {
			return fmt.Errorf("unknown arguments %q", args)
		}
		return store.Migrate(ctx, cfg.DatabaseURL)
	}
	log := logging.New(logs)
	db, err := store.Open(cfg.DatabaseURL, cfg.DBPoolSize)
	if err != nil {
		return err
	}
	defer db.Close()

	shop := service.New(db, service.Options{
		RegistrationsPerAddress: cfg.RegistrationsPerAddress,
		TimeToPay:               cfg.TimeToPay,
		Provider:                provider.New(cfg.ProviderURL),
		WebhookSecret:           cfg.WebhookSecret,
		CheckPaymentsAfter:      cfg.CheckPaymentsAfter,
		Log:                     log,
	})
	app := &api.API{
		Service: shop,
		Tokens:  auth.Tokens{Secret: []byte(cfg.TokenSecret), Now: time.Now},
		Log:     log,
	}
	handler := app.Handler()
	if cfg.WebDir != "" {
		if _, err := os.Stat(filepath.Join(cfg.WebDir, "index.html")); err != nil {
			return fmt.Errorf("MARKET_WEB_DIR holds no build of the frontend: %w", err)
		}
		handler = web.Handler(os.DirFS(cfg.WebDir), handler)
	}
	server := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       time.Minute,
	}
	listener, err := net.Listen("tcp", cfg.Address)
	if err != nil {
		return err
	}
	log.Info("listening", "address", listener.Addr().String())

	background := worker.Start(log,
		worker.Job{Name: "expire orders", Pause: time.Second, Run: shop.ExpireOrders},
		worker.Job{Name: "settle payments", Pause: time.Second, Run: shop.SettlePayments},
		worker.Job{Name: "delete expired rows", Pause: 10 * time.Minute, Run: shop.DeleteExpired},
	)
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	select {
	case err = <-served: // the server failed, nobody asked it to stop
	case <-ctx.Done():
	}

	log.Info("stopping")
	grace, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	rounds := make(chan error, 1)
	go func() { rounds <- background.Stop(grace) }()
	err = errors.Join(err, server.Shutdown(grace), <-rounds)
	log.Info("stopped")
	return err
}
