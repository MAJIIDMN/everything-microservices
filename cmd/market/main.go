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
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/MAJIIDMN/everything-microservices/internal/app"
	"github.com/MAJIIDMN/everything-microservices/internal/audit"
	"github.com/MAJIIDMN/everything-microservices/internal/config"
	"github.com/MAJIIDMN/everything-microservices/internal/database"
	"github.com/MAJIIDMN/everything-microservices/internal/logging"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/provider"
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
	shop, err := app.New(app.Options{
		DatabaseURL:             cfg.DatabaseURL,
		PoolSize:                cfg.DBPoolSize,
		BrokerURL:               cfg.BrokerURL,
		Stream:                  cfg.Stream,
		Log:                     log,
		TokenSecret:             cfg.TokenSecret,
		RegistrationsPerAddress: cfg.RegistrationsPerAddress,
		TimeToPay:               cfg.TimeToPay,
		Provider:                provider.New(cfg.ProviderURL),
		WebhookSecret:           cfg.WebhookSecret,
		CheckPaymentsAfter:      cfg.CheckPaymentsAfter,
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

	background := worker.Start(log, shop.Jobs()...)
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
		report, err := audit.Run(ctx, cfg.DatabaseURL, shop.Bus)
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
