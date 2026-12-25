package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/app"
	"github.com/MAJIIDMN/everything-microservices/internal/audit"
	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/config"
	"github.com/MAJIIDMN/everything-microservices/internal/cutover"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/client"
	payments "github.com/MAJIIDMN/everything-microservices/internal/modules/payments/public"
)

// The commands for the people who look after the shop. Each of them ends by itself.

// paymentsMove says where the two sides of payments are. No running core is needed.
func paymentsMove(cfg config.Config) (cutover.Options, error) {
	if cfg.PaymentsURL == "" || cfg.PaymentsDatabaseURL == "" {
		return cutover.Options{}, errors.New("MARKET_PAYMENTS_URL and MARKET_PAYMENTS_DATABASE_URL are needed")
	}
	service := client.New(cfg.PaymentsURL, auth.ServiceTokens{Secret: []byte(cfg.PaymentsSecret), Now: time.Now})
	return cutover.Options{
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
	}, nil
}

func recommendationsMove(cfg config.Config) (cutover.Options, error) {
	if cfg.RecommendationsURL == "" || cfg.RecommendationsDatabaseURL == "" {
		return cutover.Options{}, errors.New("MARKET_RECOMMENDATIONS_URL and MARKET_RECOMMENDATIONS_DATABASE_URL are needed")
	}
	return cutover.Options{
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
	}, nil
}

// retire removes the old tables of a module that has moved for good, or only looks whether it could.
func retire(ctx context.Context, cfg config.Config, module string, forGood bool, log *slog.Logger) error {
	switch module {
	case "payments":
		options, err := paymentsMove(cfg)
		if err != nil {
			return err
		}
		return cutover.RetirePayments(ctx, options, forGood)
	case "recommendations":
		options, err := recommendationsMove(cfg)
		if err != nil {
			return err
		}
		broker, err := messaging.Connect(cfg.BrokerURL, cfg.Stream, log)
		if err != nil {
			return err
		}
		defer broker.Close()
		if err := waitFor(ctx, broker); err != nil {
			return err
		}
		options.StopKeeping = func(ctx context.Context) error { return broker.StopKeeping(ctx, "recommendations") }
		return cutover.RetireRecommendations(ctx, options, forGood)
	}
	return fmt.Errorf("only payments and recommendations can leave the core, not %q", module)
}

// waitFor gives the connection to the broker a moment. It is made in the background.
func waitFor(ctx context.Context, broker interface{ Ready(context.Context) error }) error {
	for started := time.Now(); broker.Ready(ctx) != nil; time.Sleep(50 * time.Millisecond) {
		if time.Since(started) > 5*time.Second {
			return messaging.ErrNoBroker
		}
	}
	return nil
}

// operate runs a command for the people who look after the shop.
func operate(ctx context.Context, command string, cfg config.Config, shop *app.App) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	err := waitFor(ctx, shop.Bus)
	if command == "audit" { // it says by itself what it misses without the broker
		report, err := audit.Run(ctx, audit.Sources{DatabaseURL: cfg.DatabaseURL, PaymentsDatabaseURL: cfg.PaymentsDatabaseURL,
			RecommendationsDatabaseURL: cfg.RecommendationsDatabaseURL, Bus: shop.Bus})
		if err != nil {
			return err
		}
		fmt.Print(report)
		return report.Err()
	}
	if err != nil {
		return err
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
