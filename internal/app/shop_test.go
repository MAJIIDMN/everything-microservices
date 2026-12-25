package app_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MAJIIDMN/everything-microservices/internal/app"
	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/fakepay"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
	"github.com/MAJIIDMN/everything-microservices/internal/modules/payments/provider"
	"github.com/MAJIIDMN/everything-microservices/internal/testnats"
)

const (
	password      = "correct horse battery"
	tokenSecret   = "only for tests, 32 bytes or more"
	webhookSecret = "also only for tests, 32 bytes or more"
)

// clock is the real time plus what the test added.
type clock struct {
	mu     sync.Mutex
	offset time.Duration
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Add(c.offset)
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.offset += d
}

// shop is the whole application for one test, with an empty database.
type shop struct {
	t       *testing.T
	urls    databaseSet
	broker  *testnats.Proxy
	stream  string        // at the broker
	db      *pgxpool.Pool // of the test, it sees everything
	clock   *clock
	app     *app.App
	handler http.Handler

	service service // of payments. It waits until payments has moved there
	copy    copied  // the recommendations service, for the tests that start it

	fakepay  *fakepay.Provider
	provider *provider.Client // how the application reaches fakepay

	webhooksWork atomic.Bool
	eventsWait   atomic.Bool // a test delivers them by itself
}

func newShop(t *testing.T) *shop {
	t.Helper()
	s := &shop{t: t, urls: takeDatabase(t), clock: &clock{}}
	s.db = openPool(t, s.urls.core, 4)
	s.service.db = openPool(t, s.urls.payments, 4)
	s.broker = testnats.NewProxy(t, testnats.URL(t))
	s.stream = testnats.Name(t, testnats.URL(t))
	s.copy.db = openPool(t, s.urls.recommendations, 4)
	for _, db := range []*pgxpool.Pool{s.db, s.service.db, s.copy.db} {
		// TRUNCATE makes new files for every table and index, and takes three times as long for a few rows.
		_, err := db.Exec(context.Background(), `DO $$ DECLARE place record;
		BEGIN
			SET LOCAL session_replication_role = replica; -- in any order, without foreign keys and triggers
			FOR place IN SELECT schemaname, tablename FROM pg_tables
				WHERE schemaname = ANY(current_schemas(false)) AND tablename NOT IN ('schema_migrations', 'categories', 'ownership') LOOP
				EXECUTE format('DELETE FROM %I.%I', place.schemaname, place.tablename);
			END LOOP;
		END $$`)
		if err != nil {
			t.Fatal(err)
		}
	}
	// Both sides talk over real connections. The provider only works while the test waits.
	webhooks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.webhooksArrive() {
			w.WriteHeader(500)
			return
		}
		s.webhooks().ServeHTTP(w, r)
	}))
	s.webhooksWork.Store(true)
	t.Cleanup(webhooks.Close)
	s.fakepay = fakepay.New(webhooks.URL+webhookPath, webhookSecret, s.clock.Now)
	s.provider = provider.New("")
	s.providerAnswers(s.fakepay.Handler().ServeHTTP)
	s.service.start(s)
	s.move(inService)
	s.start(app.Options{RegistrationsPerAddress: 20})
	if inService {
		s.startCopy()
		s.fillCopy()
	}
	t.Cleanup(s.checkEvents)
	return s
}

// deliver brings all events to their listeners, and those that follow from them. In the running
// application the relays and listeners do it.
func (s *shop) deliver() {
	s.t.Helper()
	for sent := 1; sent > 0; {
		var err error
		if sent, err = testnats.Deliver(context.Background(), s.publishers(), s.listeners()); err != nil {
			s.t.Error(err)
			return
		}
	}
}

// deliverFrom brings the events of these modules to their listeners, one module after the other.
func (s *shop) deliverFrom(ctx context.Context, names ...string) error {
	for _, name := range names {
		from := slices.DeleteFunc(s.publishers(), func(m *messaging.Module) bool { return m.Name != name })
		if _, err := testnats.Deliver(ctx, from, s.listeners()); err != nil {
			return err
		}
	}
	return nil
}

// Both places of payments take part. The one that payments has left does nothing.
func (s *shop) publishers() []*messaging.Module { return s.andService(s.app.Publishers) }

func (s *shop) listeners() []*messaging.Module {
	listeners := s.andService(s.app.Listeners)
	if s.copy.app != nil {
		listeners = append(listeners, s.copy.app.Module)
	}
	return listeners
}

func (s *shop) andService(modules []*messaging.Module) []*messaging.Module {
	if s.service.stopped.Load() {
		return slices.Clone(modules)
	}
	return append(slices.Clone(modules), s.service.app.Module)
}

// replay sends the dead letters again, as `market events replay` does.
func (s *shop) replay() {
	s.t.Helper()
	letters, err := s.app.Bus.DeadLetters(context.Background())
	if err != nil {
		s.t.Fatal(err)
	}
	for _, letter := range letters {
		if err := s.app.Bus.Replay(context.Background(), letter); err != nil {
			s.t.Error(err)
		}
	}
	s.deliver() // to those that failed on them
	s.deliver() // and what follows
}

// providerAnswers replaces the provider by one that answers like this.
func (s *shop) providerAnswers(answer http.HandlerFunc) {
	server := httptest.NewServer(answer)
	s.t.Cleanup(server.Close)
	s.provider.URL = server.URL
}

// wait lets time pass. The webhooks that become due arrive before it returns.
func (s *shop) wait(d time.Duration) {
	s.clock.advance(d)
	s.fakepay.RunDue(context.Background())
}

// charge returns what the provider knows about the latest payment of an order.
func (s *shop) charge(order response) fakepay.Charge {
	s.t.Helper()
	var paymentID string
	err := s.dbOf("payments").QueryRow(context.Background(), "SELECT id FROM payments WHERE order_id = $1 ORDER BY id DESC LIMIT 1",
		order.at("id")).Scan(&paymentID)
	if err != nil {
		s.t.Fatal(err)
	}
	answer := httptest.NewRecorder()
	s.fakepay.Handler().ServeHTTP(answer, httptest.NewRequest("GET", "/charges?reference="+paymentID, nil))
	var charge fakepay.Charge
	if err := json.Unmarshal(answer.Body.Bytes(), &charge); err != nil || charge.ID == "" {
		s.t.Fatalf("no charge: %d %s", answer.Code, answer.Body)
	}
	return charge
}

// count returns the number that a query selects.
func (s *shop) count(sql string, args ...any) int {
	s.t.Helper()
	var number int
	if err := s.dbOf(sql).QueryRow(context.Background(), sql, args...).Scan(&number); err != nil {
		s.t.Fatal(err)
	}
	return number
}

func (s *shop) sales(course course) int {
	s.t.Helper()
	return s.count("SELECT sales FROM courses WHERE id = $1", course.ID)
}

// start builds the application. A test may set a log and the limit of registrations.
func (s *shop) start(options app.Options) {
	s.t.Helper()
	options.DatabaseURL, options.PoolSize = s.urls.core, 10
	options.PaymentsService = s.service.client
	options.WaitForMove = cmp.Or(options.WaitForMove, 300*time.Millisecond)
	options.BrokerURL, options.Stream = s.broker.URL, s.stream
	options.Now = s.clock.Now
	options.TimeToPay = 30 * time.Minute
	options.Provider = s.provider
	options.CheckPaymentsAfter = 2 * time.Minute
	s.app = build(s.t, options)
	s.awaitBroker()
	handler := s.app.Handler()
	s.handler = s.andDeliver(handler)
}

// andDeliver is for most tests, which look at the state after all events have arrived.
func (s *shop) andDeliver(handler http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.copy.routed && r.URL.Path == "/v1/recommendations" {
			s.copy.app.Handler().ServeHTTP(w, r)
			return
		}
		handler.ServeHTTP(w, r)
		if r.Method != http.MethodGet && !s.eventsWait.Load() {
			s.deliver()
		}
	})
}

// webhooks is where the provider sends its reports, as the gateway routes them.
func (s *shop) webhooks() http.Handler {
	if s.webhooksMoved() {
		return s.andDeliver(s.service.handler)
	}
	return s.handler
}

// webhooksArrive tells whether a report reaches a program at all.
func (s *shop) webhooksArrive() bool {
	return s.webhooksWork.Load() && !(s.webhooksMoved() && s.service.stopped.Load())
}

func (s *shop) webhooksMoved() bool {
	_, err := os.Stat(s.service.route)
	return err == nil
}

func (s *shop) awaitBroker() {
	s.t.Helper()
	for started := time.Now(); errors.Join(s.app.Bus.Ready(context.Background()), s.service.app.Bus.Ready(context.Background())) != nil; time.Sleep(time.Millisecond) {
		if time.Since(started) > 10*time.Second {
			s.t.Fatal("no connection to the broker")
		}
	}
}

// exec changes the database directly, for what the API cannot do.
func (s *shop) exec(sql string, args ...any) {
	s.t.Helper()
	if _, err := s.dbOf(sql).Exec(context.Background(), sql, args...); err != nil {
		s.t.Fatal(err)
	}
}

// client is one browser: it keeps its access token and its refresh cookie.
type client struct {
	t       *testing.T
	handler http.Handler

	mu     sync.Mutex
	token  string
	cookie string // the refresh token

	identity auth.Identity // for signedIn
}

func (s *shop) guest() *client { return &client{t: s.t, handler: s.handler} }

func account(email, role string) map[string]any {
	name, _, _ := strings.Cut(email, "@")
	return map[string]any{"email": email, "password": password, "display_name": name, "role": role}
}

// signUp returns a signed-in client for a new account.
func (s *shop) signUp(email, role string) *client {
	s.t.Helper()
	c := s.guest()
	c.do("POST", "/v1/auth/register", account(email, role)).want(201)
	return c
}

// signedIn returns a client with a new account. It skips the registration, because hashing a
// password is slow.
func (s *shop) signedIn(name, role string) *client {
	s.t.Helper()
	c := s.guest()
	c.identity = auth.Identity{UserID: uuid.Must(uuid.NewV7()), Role: role, Name: name}
	s.exec(`INSERT INTO users (id, email, password_hash, display_name, role, created_at)
		VALUES ($1, $2, '-', $3, $4, now())`, c.identity.UserID, name+"@example.com", name, role)
	s.renew(c)
	return c
}

// renew gives a client a new access token. They last only 15 minutes.
func (s *shop) renew(c *client) {
	s.t.Helper()
	token, err := auth.Tokens{Secret: []byte(tokenSecret), Now: s.clock.Now}.Issue(c.identity)
	if err != nil {
		s.t.Fatal(err)
	}
	c.token = token
}

// do sends a request, with a body unless it is nil, and checks the answer against the contract.
// headers are pairs of a name and a value. It is safe for parallel use.
func (c *client) do(method, target string, body any, headers ...string) response {
	c.t.Helper()
	content, isRaw := body.([]byte)
	if body != nil && !isRaw {
		var err error
		if content, err = json.Marshal(body); err != nil {
			c.t.Fatal(err)
		}
	}
	request := httptest.NewRequest(method, target, bytes.NewReader(content))
	c.mu.Lock()
	if c.token != "" {
		request.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.cookie != "" && strings.HasPrefix(target, "/v1/auth/") {
		request.AddCookie(&http.Cookie{Name: "refresh_token", Value: c.cookie})
	}
	c.mu.Unlock()
	for i := 0; i < len(headers); i += 2 {
		request.Header.Set(headers[i], headers[i+1])
	}

	answer := send(c.t, c.handler, request)
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, cookie := range answer.Result().Cookies() {
		if cookie.Name == "refresh_token" {
			c.cookie = cookie.Value
		}
	}
	if token, ok := answer.JSON["access_token"].(string); ok {
		c.token = token
	}
	return answer
}

func (c *client) get(target string) response {
	c.t.Helper()
	return c.do("GET", target, nil)
}

// send runs one request and checks the answer against the contract.
func send(t *testing.T, app http.Handler, request *http.Request) response {
	t.Helper()
	recorder := httptest.NewRecorder()
	app.ServeHTTP(recorder, request)
	if err := served.Check(request.Method, request.URL.Path, recorder); err != nil {
		t.Errorf("contract: %v", err)
	}
	answer := response{ResponseRecorder: recorder, t: t}
	if recorder.Body.Len() > 0 {
		if err := json.Unmarshal(recorder.Body.Bytes(), &answer.JSON); err != nil {
			t.Fatalf("%s %s: body is not JSON: %v", request.Method, request.URL, err)
		}
	}
	return answer
}

// response is an answer of the application with its decoded body.
type response struct {
	*httptest.ResponseRecorder
	JSON map[string]any
	t    *testing.T
}

// want stops the test unless the answer has this status.
func (r response) want(status int) response {
	r.t.Helper()
	if r.Code != status {
		r.t.Fatalf("got %d, want %d: %s", r.Code, status, r.Body)
	}
	return r
}

// wantProblem checks the status and the code of an error.
func (r response) wantProblem(status int, code string) response {
	r.t.Helper()
	if r.Code != status || r.JSON["code"] != code {
		r.t.Errorf("got %d %v, want %d %s: %s", r.Code, r.JSON["code"], status, code, r.Body)
	}
	return r
}

// wantFields checks which fields an error names, as pairs of a field and a code.
func (r response) wantFields(pairs ...string) {
	r.t.Helper()
	want := []any{}
	for i := 0; i < len(pairs); i += 2 {
		want = append(want, map[string]any{"field": pairs[i], "code": pairs[i+1]})
	}
	equal(r.t, r.JSON["errors"], any(want))
}

// at finds a value in the body: at("items.0.title").
func (r response) at(path string) any {
	r.t.Helper()
	return dig(r.t, r.JSON, path)
}

func dig(t *testing.T, value any, path string) any {
	t.Helper()
	for part := range strings.SplitSeq(path, ".") {
		switch node := value.(type) {
		case map[string]any:
			child, ok := node[part]
			if !ok {
				t.Fatalf("%s: no %q in %v", path, part, node)
			}
			value = child
		case []any:
			index, err := strconv.Atoi(part)
			if err != nil || index >= len(node) {
				t.Fatalf("%s: no %q in a list of %d", path, part, len(node))
			}
			value = node[index]
		default:
			t.Fatalf("%s: %v has no parts", path, node)
		}
	}
	return value
}

// each collects one value from every item of a list: each("items", "title").
func (r response) each(list, path string) []any {
	r.t.Helper()
	values := []any{}
	for _, item := range r.at(list).([]any) {
		values = append(values, dig(r.t, item, path))
	}
	return values
}

func equal(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

// parallel runs the function n times at once and counts the results.
func parallel(n int, run func(number int) int) map[int]int {
	results := make(chan int, n)
	for number := range n {
		go func() { results <- run(number) }()
	}
	counts := map[int]int{}
	for range n {
		counts[<-results]++
	}
	return counts
}
