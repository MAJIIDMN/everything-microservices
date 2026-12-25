package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MAJIIDMN/everything-microservices/contracts"
	"github.com/MAJIIDMN/everything-microservices/internal/app/paymentsapp"
	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/contracttest"
	"github.com/MAJIIDMN/everything-microservices/internal/fakepay"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	paymentsclient "github.com/MAJIIDMN/everything-microservices/internal/modules/payments/client"
	paymentsdomain "github.com/MAJIIDMN/everything-microservices/internal/modules/payments/domain"
	payments "github.com/MAJIIDMN/everything-microservices/internal/modules/payments/public"
)

const serviceSecret = "for calls between services in tests, 32 bytes or more"

// service is the payments service next to a shop, with a database of its own and a real connection
// between the two.
type service struct {
	app    *paymentsapp.App
	db     *pgxpool.Pool // of the test
	client *paymentsClient
	route  string // the file of the gateway. While it exists, the webhooks go to the service

	handler http.Handler
	stopped atomic.Bool // no process runs: it answers nobody, and its background work rests
	// answer replaces how the service answers the core, nil for the real thing.
	answer atomic.Pointer[http.HandlerFunc]
}

// internalContract is the one of the calls between the core and the service.
var internalContract = contracttest.MustLoad(contracts.PaymentsInternal)

func (p *service) start(s *shop) {
	s.t.Helper()
	p.route = filepath.Join(s.t.TempDir(), "payments.yaml")
	var err error
	p.app, err = paymentsapp.New(paymentsapp.Options{
		DatabaseURL: s.urls.payments, PoolSize: 10, BrokerURL: s.broker.URL, Stream: s.stream,
		Now: s.clock.Now, Log: slog.New(slog.DiscardHandler), ServiceSecret: serviceSecret,
		Provider: s.provider, WebhookSecret: webhookSecret, CheckAfter: 2 * time.Minute,
	})
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(p.app.Close)
	p.app.Bus.Retry, p.app.Bus.AckWait = time.Millisecond, time.Second
	inner := p.app.Handler()
	p.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer := httptest.NewRecorder()
		inner.ServeHTTP(answer, r)
		if strings.HasPrefix(r.URL.Path, "/internal/") {
			if err := internalContract.Check(r.Method, r.URL.Path, answer); err != nil {
				s.t.Errorf("internal contract: %v", err)
			}
		}
		maps.Copy(w.Header(), answer.Header())
		w.WriteHeader(answer.Code)
		_, _ = w.Write(answer.Body.Bytes())
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if answer := p.answer.Load(); answer != nil {
			(*answer)(w, r)
			return
		}
		p.handler.ServeHTTP(w, r)
	}))
	s.t.Cleanup(server.Close)
	tokens := auth.ServiceTokens{Secret: []byte(serviceSecret), Now: s.clock.Now}
	p.client = &paymentsClient{stopped: &p.stopped, online: paymentsclient.New(server.URL, tokens), offline: paymentsclient.New("http://127.0.0.1:1", tokens)}
}

func (p *service) answers(answer http.HandlerFunc) {
	if answer == nil {
		p.answer.Store(nil)
		return
	}
	p.answer.Store(&answer)
}

// paymentsClient is how the core reaches the service, or finds nobody while it is stopped.
type paymentsClient struct {
	online, offline *paymentsclient.Client
	stopped         *atomic.Bool
}

func (c *paymentsClient) now() *paymentsclient.Client {
	if c.stopped.Load() {
		return c.offline
	}
	return c.online
}

func (c *paymentsClient) Start(ctx context.Context, start payments.Start) error {
	return c.now().Start(ctx, start)
}

func (c *paymentsClient) Known(ctx context.Context, ids []uuid.UUID) ([]uuid.UUID, error) {
	return c.now().Known(ctx, ids)
}

// isMoved tells whether the rows of payments that count are in the service. During a move it is the
// side that was the last to write.
func (s *shop) isMoved() bool {
	s.t.Helper()
	state := func(db *pgxpool.Pool) (state string) {
		if err := db.QueryRow(context.Background(), "SELECT state FROM payments.ownership").Scan(&state); err != nil {
			s.t.Error(err)
		}
		return state
	}
	return state(s.db) == "away" || state(s.service.db) == "here"
}

// move changes the place of payments without its rows, for a shop that has none yet.
func (s *shop) move(intoService bool) {
	s.t.Helper()
	core, service := "here", "away"
	_ = os.Remove(s.service.route)
	if intoService {
		core, service = "away", "here"
		if err := os.WriteFile(s.service.route, nil, 0o600); err != nil {
			s.t.Fatal(err)
		}
	}
	for db, state := range map[*pgxpool.Pool]string{s.db: core, s.service.db: service} {
		if _, err := db.Exec(context.Background(), "UPDATE payments.ownership SET state = $1", state); err != nil {
			s.t.Fatal(err)
		}
	}
}

var aboutPayments = regexp.MustCompile(`\b(payments|provider_events)\b`)

// dbOf returns the database where payments works for a statement about its tables, and the one of
// the core for all others.
func (s *shop) dbOf(sql string) *pgxpool.Pool {
	if aboutPayments.MatchString(sql) && s.isMoved() {
		return s.service.db
	}
	return s.db
}

func newServiceShop(t *testing.T) *shop {
	s := newShop(t)
	s.move(true)
	return s
}

// The next tests are about a call to the service that goes wrong. The learner may be charged once
// at most, and the order may not stay open for ever.

func TestAStoppedServiceTakesNoPayment(t *testing.T) {
	s := newServiceShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	s.service.stopped.Store(true)
	answer := pay(ada, order, "tok_ok").wantProblem(503, "payments_unavailable")
	equal(t, answer.Header().Get("Retry-After"), "30")
	wantState(ada, order, "pending_payment", "failed") // nobody was asked, so it is certain
	s.service.stopped.Store(false)
	pay(ada, order, "tok_ok").want(202)
	s.wait(time.Second)
	wantState(ada, order, "completed", "captured")
	equal(t, len(s.fakepay.Charges()), 1)
}

// The connection dies, so the same call arrives a second time while the first one still runs. The copy may
// not hear that the order has another payment, or ordering gives up an attempt that is going on.
func TestTwoCopiesOfACallAreOnePayment(t *testing.T) {
	s := newServiceShop(t)
	for range 100 {
		start := payments.Start{PaymentID: uuid.New(), OrderID: uuid.New(), AmountMinor: 100, Currency: "USD", Token: "tok_ok"}
		answers := make(chan error)
		for range 2 {
			go func() { answers <- s.service.app.Payments.Start(t.Context(), start) }()
		}
		if err := errors.Join(<-answers, <-answers); err != nil {
			t.Fatal(err)
		}
		other := start
		other.PaymentID = uuid.New()
		if err := s.service.app.Payments.Start(t.Context(), other); !errors.Is(err, payments.ErrInProgress) {
			t.Fatalf("another payment for the order: %v", err)
		}
	}
	equal(t, len(s.fakepay.Charges()), 100)
	equal(t, s.count("SELECT count(*) FROM payments"), 100)
}

// The order has an active payment, which may be this one. When the database goes away before payments can look,
// nobody may say that nothing is stored, or the learner pays a second time.
func TestADatabaseThatIsGoneInBetweenLeavesThePaymentOpen(t *testing.T) {
	s := newServiceShop(t)
	start := payments.Start{PaymentID: uuid.New(), OrderID: uuid.New(), AmountMinor: 100, Currency: "USD", Token: "tok_ok"}
	if err := s.service.app.Payments.Start(t.Context(), start); err != nil {
		t.Fatal(err)
	}
	config, err := pgxpool.ParseConfig(s.urls.payments)
	if err != nil {
		t.Fatal(err)
	}
	config.AfterRelease = func(*pgx.Conn) bool { return false } // a new connection for each query
	connections := 0
	config.BeforeConnect = func(_ context.Context, config *pgx.ConnConfig) error {
		if connections++; connections > 1 {
			config.Host, config.Port, config.Fallbacks = "127.0.0.1", 1, nil // nobody is there
		}
		return nil
	}
	db, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	log := slog.New(slog.DiscardHandler)
	service := paymentsdomain.New(messaging.NewBus(nil, s.clock.Now, log).Module("payments", db), paymentsdomain.Options{Log: log})
	start.PaymentID = uuid.New()
	err = service.Start(t.Context(), start)
	if err == nil || errors.Is(err, payments.ErrUnavailable) || errors.Is(err, payments.ErrInProgress) || connections < 2 {
		t.Errorf("got %v after %d connections", err, connections)
	}
}

func lost(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }

func TestAQuestionThatGotLostCanBeAskedAgain(t *testing.T) {
	s := newServiceShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	s.service.answers(lost)
	pay(ada, order, "tok_ok").want(202)
	wantState(ada, order, "pending_payment", "processing")
	s.service.answers(nil)
	s.work()
	wantState(ada, order, "pending_payment", "processing") // it may still be on its way
	s.wait(61 * time.Second)
	s.work()
	wantState(ada, order, "pending_payment", "failed")
	pay(ada, order, "tok_ok").want(202)
	s.wait(time.Second)
	wantState(ada, order, "completed", "captured")
	equal(t, len(s.fakepay.Charges()), 1)
}

// Payments that take long are asked about again and again. They must not stand in front of a lost one.
func TestALostAttemptIsFoundBehindManyOthers(t *testing.T) {
	s := newServiceShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	s.service.answers(lost)
	pay(ada, order, "tok_ok").want(202)
	s.exec(`INSERT INTO ordering.orders (id, user_id, status, total_minor, currency, idempotency_key, request_hash,
			created_at, expires_at, payment_id, payment_status, payment_started_at)
		SELECT gen_random_uuid(), user_id, status, total_minor, currency, gen_random_uuid(), request_hash,
			created_at, expires_at, gen_random_uuid(), payment_status, payment_started_at - interval '1 minute'
		FROM ordering.orders, generate_series(1, 250)`)
	s.service.answers(func(w http.ResponseWriter, r *http.Request) { // knows all but the one of the order
		var ids struct {
			List []string `json:"payment_ids"`
		}
		_ = json.NewDecoder(r.Body).Decode(&ids)
		ids.List = slices.DeleteFunc(ids.List, func(id string) bool {
			return s.count("SELECT count(*) FROM ordering.orders WHERE id = $1 AND payment_id = $2", order.JSON["id"], id) == 1
		})
		_ = json.NewEncoder(w).Encode(ids)
	})
	s.wait(61 * time.Second)
	if err := s.app.Ordering.EndLostAttempts(t.Context()); err != nil {
		t.Fatal(err)
	}
	wantState(ada, order, "pending_payment", "failed")
	equal(t, s.count("SELECT count(*) FROM ordering.orders WHERE payment_status = 'processing'"), 250)
}

func TestALostAnswerDoesNotLoseThePayment(t *testing.T) {
	s := newServiceShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	s.webhooksWork.Store(false)
	s.service.answers(func(w http.ResponseWriter, r *http.Request) {
		s.service.handler.ServeHTTP(discard{}, r)
		lost(w, r)
	})
	pay(ada, order, "tok_ok").want(202)
	pay(ada, order, "tok_ok").wantProblem(409, "payment_in_progress")
	s.service.answers(nil)
	s.wait(61 * time.Second)
	s.work()
	wantState(ada, order, "pending_payment", "processing") // payments knows it
	s.wait(time.Minute)
	s.work()
	wantState(ada, order, "completed", "captured")
	equal(t, len(s.fakepay.Charges()), 1)
}

// The answer got lost, and then nobody answers whether the payment exists. It does.
func TestAnAttemptStaysOpenWhileNobodyKnows(t *testing.T) {
	s := newServiceShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	s.webhooksWork.Store(false)
	s.service.answers(func(w http.ResponseWriter, r *http.Request) {
		s.service.handler.ServeHTTP(discard{}, r)
		lost(w, r)
	})
	pay(ada, order, "tok_ok").want(202)
	unclear := map[string]http.HandlerFunc{
		"no answer": lost,
		"error":     func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) },
		"no list":   func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{}")) },
		"a proxy":   func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) },
	}
	s.wait(90 * time.Second)
	ask := func(name string) {
		if err := s.app.Ordering.EndLostAttempts(context.Background()); err == nil {
			t.Errorf("%s: no error", name)
		}
		wantState(ada, order, "pending_payment", "processing")
		pay(ada, order, "tok_ok").wantProblem(409, "payment_in_progress")
		cancel(ada, order).wantProblem(409, "payment_in_progress")
	}
	for name, answer := range unclear {
		s.service.answers(answer)
		ask(name)
	}
	s.service.stopped.Store(true)
	ask("stopped")
	s.service.stopped.Store(false)
	s.service.answers(nil)
	s.wait(time.Minute)
	s.work()
	wantState(ada, order, "completed", "captured")
	equal(t, len(s.fakepay.Charges()), 1)
}

func TestAnUnclearAnswerIsNotAFailure(t *testing.T) {
	for name, answer := range map[string]http.HandlerFunc{
		"error": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) },
		"overloaded": func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, `{"code": "service_unavailable"}`, http.StatusServiceUnavailable)
		},
		"other": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) },
		"redirect": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/healthz", http.StatusTemporaryRedirect)
		},
		"cut off": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			w.WriteHeader(422)
			_, _ = w.Write([]byte(`{"code":`))
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newServiceShop(t)
			ada := s.signedIn("ada", "learner")
			order := buy(ada, s.addCourse(course{}))
			s.service.answers(answer)
			pay(ada, order, "tok_ok").want(202)
			wantState(ada, order, "pending_payment", "processing")
		})
	}
}

// A call may be stuck in the network until ordering has given its attempt up. It must not start
// anything then, because the learner may pay a second time.
func TestACallThatArrivesTooLateStartsNothing(t *testing.T) {
	s := newServiceShop(t)
	ada := s.signedIn("ada", "learner")
	order := buy(ada, s.addCourse(course{}))
	var stuck *http.Request
	s.service.answers(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		stuck = httptest.NewRequest(r.Method, r.URL.Path, bytes.NewReader(body))
		stuck.Header = r.Header.Clone()
		lost(w, r)
	})
	pay(ada, order, "tok_ok").want(202)
	s.service.answers(nil)
	s.wait(61 * time.Second)
	s.work()
	wantState(ada, order, "pending_payment", "failed")
	answer := httptest.NewRecorder()
	s.service.handler.ServeHTTP(answer, stuck)
	equal(t, answer.Code, 401)
	equal(t, s.count("SELECT count(*) FROM payments"), 0)
	equal(t, len(s.fakepay.Charges()), 0)
}

func TestOnlyTheCoreMayCallTheService(t *testing.T) {
	s := newServiceShop(t)
	ada := s.signedIn("ada", "instructor")
	issue := func(secret, from, audience string, age time.Duration) string {
		token, err := auth.ServiceTokens{Secret: []byte(secret), Now: func() time.Time { return s.clock.Now().Add(-age) }}.Issue(from, audience)
		if err != nil {
			t.Fatal(err)
		}
		return "Bearer " + token
	}
	unsigned, err := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.MapClaims{"iss": "core", "aud": "payments",
		"exp": s.clock.Now().Add(time.Minute).Unix()}).SignedString(jwt.UnsafeAllowNoneSignatureType)
	if err != nil {
		t.Fatal(err)
	}
	const known, start = "/internal/v1/payments/known", "/internal/v1/payments"
	ask := func(path, authorization string) int {
		request := httptest.NewRequest("POST", path, strings.NewReader(`{"payment_ids": []}`))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", authorization)
		answer := httptest.NewRecorder()
		s.service.handler.ServeHTTP(answer, request)
		return answer.Code
	}
	for name, authorization := range map[string]string{
		"nothing":          "",
		"a learner":        "Bearer " + ada.token,
		"another secret":   issue(tokenSecret, "core", "payments", 0),
		"another audience": issue(serviceSecret, "core", "recommendations", 0),
		"another caller":   issue(serviceSecret, "payments", "payments", 0),
		"too old":          issue(serviceSecret, "core", "payments", 31*time.Second),
		"no signature":     "Bearer " + unsigned,
	} {
		for _, path := range []string{known, start} {
			if got := ask(path, authorization); got != 401 {
				t.Errorf("%s: %s answers %d", name, path, got)
			}
		}
	}
	equal(t, ask(known, issue(serviceSecret, "core", "payments", 0)), 200)
	equal(t, ask(start, issue(serviceSecret, "core", "payments", 0)), 422) // it holds no payment

	// And the token of a service opens nothing in the core.
	core := s.guest()
	core.token = strings.TrimPrefix(issue(serviceSecret, "core", "payments", 0), "Bearer ")
	core.get("/v1/cart").wantProblem(401, "unauthenticated")
	// Nor does the core answer the calls that are meant for the service.
	core.do("POST", known, map[string]any{"payment_ids": []string{}}).want(404)
}

func TestTheServiceHasTheRoutesOfItsContract(t *testing.T) {
	want := []string{"POST " + webhookPath, "GET /healthz", "GET /readyz"} // from the public contract
	want = slices.AppendSeq(want, maps.Keys(internalContract.Operations))
	got := (&paymentsapp.App{}).Patterns()
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("routes\n%s\ncontract\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Two places have the code of payments. Only the one that owns the rows may use it.
func TestThePlaceThatPaymentsHasLeftDoesNothing(t *testing.T) {
	for _, inService := range []bool{true, false} {
		t.Run(fmt.Sprint("in the service: ", inService), func(t *testing.T) {
			s := newShop(t)
			s.move(inService)
			ada := s.signedIn("ada", "learner")
			order := buy(ada, s.addCourse(course{}))
			pay(ada, order, "tok_slow").want(202)
			here, away, left := s.service.app.Payments, s.app.Payments, s.app.Handler()
			if !inService {
				here, away, left = away, here, s.service.app.Handler()
			}
			id := s.charge(order).Reference
			known, err := here.Known(context.Background(), []uuid.UUID{uuid.MustParse(id)})
			if err != nil || len(known) != 1 {
				t.Errorf("the place of payments knows %v, %v", known, err)
			}
			if _, err := away.Known(context.Background(), []uuid.UUID{uuid.MustParse(id)}); !errors.Is(err, payments.ErrMoved) {
				t.Errorf("the other place answers %v", err)
			}
			start := payments.Start{PaymentID: uuid.New(), OrderID: uuid.New(), AmountMinor: 1, Currency: "USD", Token: "tok_ok"}
			if err := away.Start(context.Background(), start); !errors.Is(err, payments.ErrMoved) {
				t.Errorf("the other place starts: %v", err)
			}
			// The provider asks again later, and then it finds the right place.
			gateway := &client{t: t, handler: left}
			timestamp := strconv.FormatInt(s.clock.Now().Unix(), 10)
			body, err := json.Marshal(event(s.charge(order).ID, "charge.captured", 1))
			if err != nil {
				t.Fatal(err)
			}
			gateway.do("POST", webhookPath, body, "X-Provider-Timestamp", timestamp,
				"X-Provider-Signature", fakepay.Sign(webhookSecret, timestamp, body)).wantProblem(503, "service_unavailable")
			equal(t, len(s.fakepay.Charges()), 1)
			s.wait(10 * time.Minute)
			s.work()
			wantState(ada, order, "completed", "captured")
		})
	}
}
