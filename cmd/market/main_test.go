package main

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/app"
	"github.com/MAJIIDMN/everything-microservices/internal/database"
	"github.com/MAJIIDMN/everything-microservices/internal/testdb"
	"github.com/MAJIIDMN/everything-microservices/internal/testnats"
)

const tokenSecret = "only for tests, 32 bytes or more"

func TestAStopEndsTheProcessWithoutAnError(t *testing.T) {
	env := map[string]string{
		"MARKET_ADDRESS":        "127.0.0.1:0",
		"MARKET_DATABASE_URL":   "postgres://nobody@127.0.0.1:1/none",
		"MARKET_BROKER_URL":     "nats://127.0.0.1:1",
		"MARKET_TOKEN_SECRET":   tokenSecret,
		"MARKET_PROVIDER_URL":   "http://127.0.0.1:1",
		"MARKET_WEBHOOK_SECRET": "also only for tests, 32 bytes or more",
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx, nil, func(name string) string { return env[name] }, io.Discard) }()
	time.Sleep(50 * time.Millisecond)
	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Error(err)
		}
	case <-time.After(5 * time.Second):
		t.Error("still running 5 seconds after the stop")
	}
}

// An event that nobody can handle: its order does not exist. The commands find it at the broker.
func TestTheCommandsForDeadLetters(t *testing.T) {
	ctx := t.Context()
	url, drop, err := testdb.Create(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer drop()
	if url == "" {
		t.Skip("needs PostgreSQL, see `make test-pg`")
	}
	stream := testnats.Name(t, testnats.URL(t))
	env := map[string]string{
		"MARKET_ADDRESS":        "127.0.0.1:0",
		"MARKET_DATABASE_URL":   url,
		"MARKET_BROKER_URL":     testnats.URL(t),
		"MARKET_BROKER_STREAM":  stream,
		"MARKET_TOKEN_SECRET":   tokenSecret,
		"MARKET_PROVIDER_URL":   "http://127.0.0.1:1",
		"MARKET_WEBHOOK_SECRET": "also only for tests, 32 bytes or more",
	}
	market := func(args ...string) error {
		return run(ctx, args, func(name string) string { return env[name] }, io.Discard)
	}
	if err := market("migrate"); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	shop, err := app.New(app.Options{DatabaseURL: url, PoolSize: 2, BrokerURL: env["MARKET_BROKER_URL"], Stream: stream, Log: log})
	if err != nil {
		t.Fatal(err)
	}
	defer shop.Close()
	shop.Bus.Retry = time.Millisecond
	for shop.Bus.Ready(ctx) != nil {
		time.Sleep(time.Millisecond)
	}
	db, err := database.Open(url, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id := uuid.New()
	_, err = db.Exec(ctx, `INSERT INTO payments.outbox (id, type, payload, occurred_at, next_attempt_at) VALUES ($1::uuid, 'PaymentFailed',
		jsonb_build_object('id', $1::uuid, 'type', 'PaymentFailed', 'version', 1, 'occurred_at', now(), 'source', 'payments', 'subject', 'order:' || $1::uuid,
			'data', jsonb_build_object('order_id', $1::uuid, 'payment_id', $1::uuid, 'failure_code', null)), now(), now())`, id)
	if err != nil {
		t.Fatal(err)
	}
	deadLetters := func() int {
		t.Helper()
		if _, err := testnats.Deliver(ctx, shop.Publishers, shop.Listeners); err != nil {
			t.Fatal(err)
		}
		letters, err := shop.Bus.DeadLetters(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return len(letters)
	}
	if got := deadLetters(); got != 1 {
		t.Fatalf("%d dead letters, want 1", got)
	}
	if err := market("audit"); err == nil || err.Error() != "1 mismatches" {
		t.Errorf("the audit says %v", err)
	}
	if err := market("events"); err != nil {
		t.Error(err)
	}
	_, err = db.Exec(ctx, `INSERT INTO ordering.orders (id, user_id, status, total_minor, currency, idempotency_key, request_hash, created_at, expires_at)
		VALUES ($1, $1, 'cancelled', 1, 'USD', $1, '', now(), now())`, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := market("events", "replay"); err != nil {
		t.Error(err)
	}
	if got := deadLetters(); got != 0 {
		t.Errorf("%d dead letters after the replay", got)
	}
	if _, err := db.Exec(ctx, "DELETE FROM ordering.orders"); err != nil { // it has no lines, which is another mistake
		t.Fatal(err)
	}
	if err := market("audit"); err != nil {
		t.Errorf("the audit after the replay: %v", err)
	}
}

// Whoever looks for the right command may not have the settings yet.
func TestHelpNeedsNoSettings(t *testing.T) {
	market := func(args ...string) error {
		return run(t.Context(), args, func(string) string { return "" }, io.Discard)
	}
	if err := market("help"); err != nil {
		t.Error(err)
	}
	for _, args := range [][]string{{"events", "lost"}, {"cutover", "recommendations"}, {"cutover", "payments", "rolback"}, {"retire"}} {
		if err := market(args...); err == nil || !strings.Contains(err.Error(), "market cutover payments rollback ") {
			t.Errorf("%v does not name the commands: %v", args, err)
		}
	}
	for line := range strings.Lines(usage) {
		command, _, _ := strings.Cut(strings.TrimPrefix(line, "market"), "   ")
		args := strings.Fields(command)
		if len(args) > 0 && (args[0] == "token-key" || args[0] == "watch-cores") {
			continue // they need no settings and would run
		}
		if err := market(args...); err == nil || strings.Contains(err.Error(), "unknown arguments") {
			t.Errorf("market%s is in the list and is no command: %v", command, err)
		}
	}
}
