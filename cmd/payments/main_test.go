package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/database"
	"github.com/MAJIIDMN/everything-microservices/internal/fakepay"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/client"
	payments "github.com/MAJIIDMN/everything-microservices/internal/modules/payments/public"
	"github.com/MAJIIDMN/everything-microservices/internal/testdb"
	"github.com/MAJIIDMN/everything-microservices/internal/testnats"
)

const (
	serviceSecret = "for calls between services in tests, 32 bytes or more"
	webhookSecret = "also only for tests, 32 bytes or more"
)

// The whole life of a payment while no core exists: no process, no database, no user.
func TestAPaymentNeedsNoCore(t *testing.T) {
	ctx, stop := context.WithTimeout(context.Background(), 30*time.Second)
	defer stop()
	url, drop, err := testdb.Create(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer drop()
	if url == "" {
		t.Skip("needs PostgreSQL, see `make test-pg`")
	}
	address := freeAddress(t)
	provider := fakepay.New("http://"+address+"/v1/payments/webhook", webhookSecret, time.Now)
	outside := httptest.NewServer(provider.Handler())
	defer outside.Close()
	go provider.Run(ctx)

	stream := testnats.Name(t, testnats.URL(t))
	env := map[string]string{
		"PAYMENTS_ADDRESS":        address,
		"PAYMENTS_DATABASE_URL":   url,
		"PAYMENTS_BROKER_URL":     testnats.URL(t),
		"PAYMENTS_BROKER_STREAM":  stream,
		"PAYMENTS_SERVICE_SECRET": serviceSecret,
		"PAYMENTS_PROVIDER_URL":   outside.URL,
		"PAYMENTS_WEBHOOK_SECRET": webhookSecret,
	}
	program := func(ctx context.Context, args ...string) error {
		return run(ctx, args, func(name string) string { return env[name] }, io.Discard)
	}
	if err := program(ctx, "migrate"); err != nil {
		t.Fatal(err)
	}
	if err := program(ctx, "audit"); err == nil {
		t.Error("an unknown command was accepted")
	}
	db, err := database.Open(url, "", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(ctx, "UPDATE payments.ownership SET state = 'here'"); err != nil { // what a cut-over does
		t.Fatal(err)
	}
	coreBroker, err := messaging.Connect(testnats.URL(t), stream, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer coreBroker.Close()
	bus := messaging.NewBus(coreBroker, time.Now, slog.New(slog.DiscardHandler))
	if err := bus.Subscribed(ctx); err != nil { // the core has made the streams once
		t.Fatal(err)
	}
	running, end := context.WithCancel(ctx)
	defer end()
	ended := make(chan error, 1)
	go func() { ended <- program(running) }()
	for ready := false; !ready; time.Sleep(10 * time.Millisecond) {
		if ctx.Err() != nil {
			t.Fatal("the service does not get ready")
		}
		if answer, err := http.Get("http://" + address + "/readyz"); err == nil {
			ready = answer.StatusCode == 200
			_ = answer.Body.Close()
		}
	}

	// Somebody else listens to the result, as the core would.
	broker, err := nats.Connect(testnats.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()
	js, err := jetstream.New(broker)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := js.CreateConsumer(ctx, stream, jetstream.ConsumerConfig{FilterSubject: stream + ".payments.PaymentCaptured.v1"})
	if err != nil {
		t.Fatal(err)
	}

	core := client.New("http://"+address, auth.ServiceTokens{Secret: []byte(serviceSecret), Now: time.Now})
	start := payments.Start{PaymentID: uuid.Must(uuid.NewV7()), OrderID: uuid.New(), AmountMinor: 4900, Currency: "USD", Token: "tok_ok"}
	if err := core.Start(ctx, start); err != nil {
		t.Fatal(err)
	}
	message, err := listener.Next(jetstream.FetchMaxWait(15 * time.Second))
	if err != nil {
		t.Fatal(err)
	}
	var event struct {
		Data struct {
			PaymentID   uuid.UUID `json:"payment_id"`
			AmountMinor int64     `json:"amount_minor"`
		}
	}
	if err := json.Unmarshal(message.Data(), &event); err != nil || event.Data.PaymentID != start.PaymentID || event.Data.AmountMinor != 4900 {
		t.Errorf("the event says %s %v", message.Data(), err)
	}
	again := start
	again.PaymentID = uuid.Must(uuid.NewV7())
	if err := core.Start(ctx, again); !errors.Is(err, payments.ErrInProgress) {
		t.Errorf("a second payment for a paid order: %v", err)
	}
	known, err := core.Known(ctx, []uuid.UUID{start.PaymentID, uuid.New()})
	if fmt.Sprint(known) != fmt.Sprint([]uuid.UUID{start.PaymentID}) || err != nil {
		t.Errorf("known are %v %v", known, err)
	}
	stranger := client.New("http://"+address, auth.ServiceTokens{Secret: []byte(webhookSecret), Now: time.Now})
	if err := stranger.Start(ctx, start); err == nil {
		t.Error("a stranger started a payment")
	}
	end()
	if err := <-ended; err != nil {
		t.Error(err)
	}
}

func freeAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	return listener.Addr().String()
}
