package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/database"
	"github.com/MAJIIDMN/everything-microservices/internal/testdb"
	"github.com/MAJIIDMN/everything-microservices/internal/testnats"
)

// logBuffer can be read while the application writes.
type logBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *logBuffer) Write(line []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(line)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

// A stop arrives while the provider thinks about two calls: one from a request and one from the
// worker. Both have to finish, or a payment would be left without its result.
func TestAStopFinishesTheOpenRequestAndTheCurrentRound(t *testing.T) {
	ctx := context.Background()
	url, drop, err := testdb.Create(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer drop()
	if url == "" {
		t.Skip("needs PostgreSQL, see `make test-pg`")
	}
	if err := database.Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	db, err := database.Open(testdb.AllTables(url), "", 2)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	learner, instructor, course := uuid.New(), uuid.New(), uuid.New()
	unpaid, forgotten, payment := uuid.New(), uuid.New(), uuid.New()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO users (id, email, password_hash, display_name, role, created_at) VALUES
		($1, 'ada@example.com', '-', 'Ada', 'learner', now()), ($2, 'grace@example.com', '-', 'Grace', 'instructor', now())`,
		learner, instructor)
	exec(`INSERT INTO courses (id, slug, instructor_id, instructor_name, category_id, title, summary, description, level, price_minor,
			currency, status, published_at, updated_at)
		VALUES ($1, 'go', $2, 'Grace', 1, 'Go', 's', 'd', 'beginner', 100, 'USD', 'published', now(), now())`, course, instructor)
	exec(`INSERT INTO orders (id, user_id, status, total_minor, currency, idempotency_key, request_hash, created_at, expires_at)
		SELECT unnest($1::uuid[]), $2, 'pending_payment', 100, 'USD', gen_random_uuid(), '', now(), now() + interval '1 hour'`,
		[]uuid.UUID{unpaid, forgotten}, learner)
	exec(`INSERT INTO order_lines (order_id, course_id, title, price_minor) SELECT unnest($1::uuid[]), $2, 'Go', 100`,
		[]uuid.UUID{unpaid, forgotten}, course)
	exec(`UPDATE orders SET payment_id = $1, payment_status = 'processing' WHERE id = $2`, payment, forgotten)
	exec(`INSERT INTO payments (id, order_id, amount_minor, currency, status, next_check_at, created_at, updated_at)
		VALUES ($1, $2, 100, 'USD', 'processing', now(), now(), now())`, payment, forgotten)

	asked, answer := make(chan string, 2), make(chan struct{})
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked <- r.Method
		<-answer
		_, _ = fmt.Fprintf(w, `{"id": "ch_%s", "status": "failed", "failure_code": "card_declined"}`, r.Method)
	}))
	defer provider.Close()

	env := map[string]string{
		"MARKET_ADDRESS":        "127.0.0.1:0",
		"MARKET_DATABASE_URL":   url,
		"MARKET_BROKER_URL":     testnats.URL(t),
		"MARKET_BROKER_STREAM":  testnats.Name(t, testnats.URL(t)),
		"MARKET_TOKEN_SECRET":   tokenSecret,
		"MARKET_PROVIDER_URL":   provider.URL,
		"MARKET_WEBHOOK_SECRET": "also only for tests, 32 bytes or more",
	}
	logs := &logBuffer{}
	running, stop := context.WithCancel(ctx)
	defer stop()
	stopped := make(chan error, 1)
	go func() { stopped <- run(running, nil, func(name string) string { return env[name] }, logs) }()

	address := regexp.MustCompile(`"address":"([^"]+)"`)
	for address.FindStringSubmatch(logs.String()) == nil {
		time.Sleep(10 * time.Millisecond)
	}
	token, err := auth.Tokens{Secret: []byte(tokenSecret), Now: time.Now}.Issue(auth.Identity{UserID: learner, Role: "learner", Name: "Ada"})
	if err != nil {
		t.Fatal(err)
	}
	request, _ := http.NewRequest("POST", "http://"+address.FindStringSubmatch(logs.String())[1]+"/v1/orders/"+unpaid.String()+"/payment",
		strings.NewReader(`{"payment_token": "tok_ok"}`))
	request.Header.Set("Authorization", "Bearer "+token)
	status := make(chan string, 1)
	go func() {
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			status <- err.Error()
			return
		}
		defer func() { _ = response.Body.Close() }()
		_, _ = io.Copy(io.Discard, response.Body)
		status <- response.Status
	}()

	<-asked
	<-asked
	stop()
	time.Sleep(100 * time.Millisecond)
	close(answer)
	if err := <-stopped; err != nil {
		t.Error(err)
	}
	if got := <-status; got != "202 Accepted" {
		t.Errorf("the open request got %q", got)
	}
	var settled string
	if err := db.QueryRow(ctx, "SELECT status FROM payments WHERE id = $1", payment).Scan(&settled); err != nil || settled != "failed" {
		t.Errorf("the round of the worker was lost: %s %v", settled, err)
	}
	if strings.Contains(logs.String(), `"ERROR"`) {
		t.Errorf("errors in the log: %s", logs)
	}
}
