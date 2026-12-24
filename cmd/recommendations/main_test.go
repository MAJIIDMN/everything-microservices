package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/MAJIIDMN/everything-microservices/contracts"
	"github.com/MAJIIDMN/everything-microservices/internal/database"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/testdb"
	"github.com/MAJIIDMN/everything-microservices/internal/testnats"
)

// example returns the event that contracts/events shows, about this course.
func example(t *testing.T, eventType string, course uuid.UUID) (event messaging.Event) {
	t.Helper()
	content, err := contracts.Events.ReadFile("events/" + eventType + ".v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct{ Examples []json.RawMessage }
	if err := json.Unmarshal(content, &schema); err != nil || len(schema.Examples) == 0 {
		t.Fatalf("no example of %s: %v", eventType, err)
	}
	if err := json.Unmarshal(schema.Examples[0], &event); err != nil {
		t.Fatal(err)
	}
	var data map[string]any
	if err := json.Unmarshal(event.Data, &data); err != nil {
		t.Fatal(err)
	}
	data["course_id"] = course
	event.ID = uuid.New()
	if event.Data, err = json.Marshal(data); err != nil {
		t.Fatal(err)
	}
	return event
}

// The service answers and listens while no core exists: no process, no database.
func TestRecommendationsNeedNoCore(t *testing.T) {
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
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	public, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	stream := testnats.Name(t, testnats.URL(t))
	env := map[string]string{
		"RECOMMENDATIONS_ADDRESS":       address,
		"RECOMMENDATIONS_DATABASE_URL":  url,
		"RECOMMENDATIONS_BROKER_URL":    testnats.URL(t),
		"RECOMMENDATIONS_BROKER_STREAM": stream,
		"RECOMMENDATIONS_TOKEN_KEY":     base64.StdEncoding.EncodeToString(public),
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
	if _, err := db.Exec(ctx, "INSERT INTO recommendations.filled DEFAULT VALUES"); err != nil { // a new shop, with nothing to copy
		t.Fatal(err)
	}
	running, end := context.WithCancel(ctx)
	defer end()
	ended := make(chan error, 1)
	go func() { ended <- program(running) }()

	ask := func(path string) (int, string) {
		answer, err := http.Get("http://" + address + path)
		if err != nil {
			return 0, err.Error()
		}
		defer func() { _ = answer.Body.Close() }()
		body, _ := io.ReadAll(answer.Body)
		return answer.StatusCode, string(body)
	}
	await := func(what string, reached func() bool) {
		t.Helper()
		for !reached() {
			if ctx.Err() != nil {
				t.Fatal(what)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	await("the service does not start", func() bool { status, _ := ask("/healthz"); return status == 200 })
	if status, _ := ask("/readyz"); status != 503 {
		t.Errorf("without the streams it is ready: %d", status) // it may not make them, that is up to the core
	}

	// Somebody else makes the stream, as the core would.
	broker, err := messaging.Connect(testnats.URL(t), stream, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer broker.Close()
	bus := messaging.NewBus(broker, time.Now, slog.New(slog.DiscardHandler))
	await("no connection to the broker", func() bool { return bus.Subscribed(ctx) == nil })
	await("the service does not get ready", func() bool { status, _ := ask("/readyz"); return status == 200 })

	course := uuid.New()
	event := example(t, "CoursePublished", course)
	payload, err := json.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := nats.Connect(testnats.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	js, err := jetstream.New(conn)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := js.Publish(ctx, stream+".catalog.CoursePublished.v1", payload, jetstream.WithMsgID(event.ID.String())); err != nil {
		t.Fatal(err)
	}
	var recommended struct {
		Strategy string
		Items    []struct{ ID uuid.UUID }
	}
	await("the event did not arrive", func() bool {
		status, body := ask("/v1/recommendations")
		return status == 200 && json.Unmarshal([]byte(body), &recommended) == nil && len(recommended.Items) == 1
	})
	if got := fmt.Sprint(recommended.Strategy, recommended.Items[0].ID); got != "popular"+course.String() {
		t.Errorf("got %s", got)
	}
	end()
	if err := <-ended; err != nil {
		t.Error(err)
	}
}
