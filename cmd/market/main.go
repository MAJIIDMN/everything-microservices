// Command market is the application: the HTTP API and its background work in one process.
// `market help` lists what else it can do.
package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/MAJIIDMN/everything-microservices/internal/app"
	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/config"
	"github.com/MAJIIDMN/everything-microservices/internal/cutover"
	"github.com/MAJIIDMN/everything-microservices/internal/database"
	"github.com/MAJIIDMN/everything-microservices/internal/logging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/client"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/provider"
	payments "github.com/MAJIIDMN/everything-microservices/internal/modules/payments/public"
	"github.com/MAJIIDMN/everything-microservices/internal/serve"
	"github.com/MAJIIDMN/everything-microservices/internal/telemetry"
	"github.com/MAJIIDMN/everything-microservices/internal/web"
)

const usage = `market                                    serve
market migrate                            bring the database up to date
market migrate expand                     only what can run while the stage before still serves
market audit                              compare what the modules know about orders, payments and courses
market events                             list the events that a listener failed on five times
market events replay                      send them again
market cutover payments                   move payments into its service
market cutover payments rollback          and back into the core
market cutover recommendations 10         send 10 % of these requests to the service, 0 brings them back
market retire payments                    see whether the core can give up its old tables, or those of recommendations
market retire payments for good           and remove them. Nothing can move back afterwards
market watch-cores /routes/cores.yaml     tell the gateway which cores run, until it is stopped
market token-key                          print the public key that checks access tokens, from MARKET_TOKEN_SECRET
`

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
	switch command {
	case "help", "-h", "--help":
		fmt.Print(usage)
		return nil
	}
	log := logging.New(logs)
	if file, ok := strings.CutPrefix(command, "watch-cores "); ok { // it knows no secret
		cutover.WatchCores(ctx, log, file)
		return nil
	}
	if !isCommand(command) { // before the settings, which may be missing too
		return fmt.Errorf("unknown arguments %q. These are the commands:\n\n%s", args, usage)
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
		options, err := recommendationsMove(cfg)
		if err != nil {
			return err
		}
		return cutover.Recommendations(ctx, options, percent)
	}
	if module, ok := strings.CutPrefix(command, "retire "); ok {
		module, forGood := strings.CutSuffix(module, " for good")
		return retire(ctx, cfg, module, forGood, log)
	}
	switch command {
	case "cutover payments", "cutover payments rollback":
		options, err := paymentsMove(cfg)
		if err != nil {
			return err
		}
		return cutover.Payments(ctx, options, command == "cutover payments rollback")
	case "migrate":
		return database.Migrate(ctx, cfg.DatabaseURL)
	case "migrate expand":
		return database.Expand(ctx, cfg.DatabaseURL)
	}
	shop, err := newShop(cfg, log)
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

func isCommand(command string) bool {
	switch command {
	case "", "audit", "events", "events replay", "migrate", "migrate expand", "cutover payments", "cutover payments rollback":
		return true
	}
	return strings.HasPrefix(command, "cutover recommendations ") || strings.HasPrefix(command, "retire ")
}

func newShop(cfg config.Config, log *slog.Logger) (*app.App, error) {
	var service payments.Payments
	if cfg.PaymentsURL != "" {
		service = client.New(cfg.PaymentsURL, auth.ServiceTokens{Secret: []byte(cfg.PaymentsSecret), Now: time.Now})
	}
	return app.New(app.Options{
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
}
