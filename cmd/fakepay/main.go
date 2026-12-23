// Command fakepay runs the fake payment provider next to the application.
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/MAJIIDMN/everything-microservices/internal/fakepay"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "fakepay:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	address, url, secret := os.Getenv("FAKEPAY_ADDRESS"), os.Getenv("FAKEPAY_WEBHOOK_URL"), os.Getenv("FAKEPAY_WEBHOOK_SECRET")
	if address == "" {
		address = "127.0.0.1:18081"
	}
	if url == "" || len(secret) < 32 {
		return errors.New("FAKEPAY_WEBHOOK_URL and FAKEPAY_WEBHOOK_SECRET (32 characters or more) are needed")
	}
	provider := fakepay.New(url, secret, time.Now)
	go provider.Run(ctx)
	server := &http.Server{Addr: address, Handler: provider.Handler(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		_ = server.Close() // nothing here is worth waiting for
	}()
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
