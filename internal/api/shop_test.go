package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MAJIIDMN/everything-microservices/internal/api"
	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/logging"
	"github.com/MAJIIDMN/everything-microservices/internal/service"
)

const (
	password    = "correct horse battery"
	tokenSecret = "only for tests, 32 bytes or more"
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
	db      *pgxpool.Pool
	clock   *clock
	service *service.Service
	handler http.Handler
}

func newShop(t *testing.T) *shop {
	t.Helper()
	needsPostgres(t)
	s := &shop{t: t, db: openPool(t, databaseURL, 20), clock: &clock{}}
	s.exec(`DO $$ BEGIN
		EXECUTE (SELECT 'TRUNCATE ' || string_agg(quote_ident(tablename), ', ') FROM pg_tables
			WHERE schemaname = 'public' AND tablename NOT IN ('schema_migrations', 'categories'));
	END $$`)
	s.service = service.New(s.db, service.Options{
		Now:                     s.clock.Now,
		RegistrationsPerAddress: 20,
		TimeToPay:               30 * time.Minute,
	})
	s.start(io.Discard)
	return s
}

// start builds the application. Its log goes to the writer.
func (s *shop) start(logs io.Writer) {
	app := &api.API{
		Service: s.service,
		Tokens:  auth.Tokens{Secret: []byte(tokenSecret), Now: s.clock.Now},
		Log:     logging.New(logs),
	}
	s.handler = app.Handler()
}

// exec changes the database directly, for what the API cannot do.
func (s *shop) exec(sql string, args ...any) {
	s.t.Helper()
	if _, err := s.db.Exec(context.Background(), sql, args...); err != nil {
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
	c.identity = auth.Identity{UserID: uuid.Must(uuid.NewV7()), Role: role}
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
	if err := served.check(request.Method, request.URL.Path, recorder); err != nil {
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
