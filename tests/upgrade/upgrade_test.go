// Package upgrade moves a running shop from stage 1 to the modules of this code. It builds the real stage 1 from
// its tag, so nothing here depends on what we remember of the old code.
package upgrade

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MAJIIDMN/everything-microservices/internal/fakepay"
	"github.com/MAJIIDMN/everything-microservices/internal/testdb"
	"github.com/MAJIIDMN/everything-microservices/internal/testnats"
)

const (
	oldStage = "stage-1-monolith"
	secret   = "only for tests, 32 bytes or more"
)

// Which module owns the tables of stage 1 now.
var owner = map[string]string{
	"users": "identity", "refresh_tokens": "identity", "rate_limit_hits": "identity",
	"categories": "catalog", "courses": "catalog", "lessons": "catalog",
	"cart_items": "ordering", "orders": "ordering", "order_lines": "ordering",
	"payments": "payments", "provider_events": "payments",
	"enrolments": "learning", "progress": "learning", "reviews": "learning",
}

func TestStage1BecomesStage2WhileItServes(t *testing.T) {
	if os.Getenv("MARKET_UPGRADE") == "" {
		t.Skip("takes a while, see `make test-upgrade`")
	}
	u := prepare(t)

	stop := u.serve(u.old)
	u.fill()
	stop()

	// First without traffic: every row of stage 1 has to be there afterwards, unchanged.
	copied := u.copyDatabase()
	before := checksums(t, copied, nil)
	u.run(u.new, copied, "migrate")
	after := checksums(t, copied, before)
	for table, want := range before {
		if got := after[table]; got.rows != want.rows || got.sum != want.sum {
			t.Errorf("%s had %d rows, now it has %d, or they differ", table, want.rows, got.rows)
		}
		if want.rows == 0 {
			t.Errorf("stage 1 wrote nothing into %s, so nothing was tested", table)
		}
	}
	checkCopies(t, copied)

	// Then under traffic.
	stop = u.serve(u.old)
	keys := u.keys()
	traffic := u.traffic()
	time.Sleep(time.Second)
	u.run(u.new, u.url, "migrate", "expand")
	time.Sleep(2 * time.Second)
	served := traffic()
	t.Logf("stage 1 answered %d requests around the first half", served)

	// A payment that stage 1 starts and stage 2 finishes.
	late := u.shopper("late")
	unfinished := late.buy(u.courses[0], "tok_slow")
	early := u.shopper("early")
	refunded := early.buy(u.courses[1], "tok_ok")
	early.await(refunded, "completed")
	stop()

	stop = u.serve(u.new)
	traffic = u.traffic()
	time.Sleep(time.Second)
	u.run(u.new, u.url, "migrate")
	time.Sleep(2 * time.Second)
	served = traffic()
	t.Logf("stage 2 answered %d requests around the second half", served)

	late.await(unfinished, "completed")
	early.do("POST", "/orders/"+refunded+"/refund", map[string]any{"reason": "Not for me"})
	early.await(refunded, "refunded")
	u.awaitEvents()
	stop()
	u.run(u.new, u.url, "audit")

	for table, want := range keys {
		var missing int
		u.scan(&missing, "SELECT count(*) FROM unnest($1::text[]) AS key WHERE key NOT IN (SELECT "+keyOf[table]+
			"::text FROM "+owner[table]+"."+table+")", want)
		if missing > 0 {
			t.Errorf("%d of %d rows of %s got lost", missing, len(want), table)
		}
	}
	checkCopies(t, u.url)
}

// upgrade holds what all steps share.
type upgrade struct {
	*testing.T
	old, new string // the programs
	address  string
	url      string // of the database
	db       *pgxpool.Pool
	provider string
	stream   string // at the broker

	shoppers atomic.Int64
	courses  []string
	author   *client
}

func prepare(t *testing.T) *upgrade {
	ctx := t.Context()
	url, drop, err := testdb.Create(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(drop)
	if url == "" {
		t.Fatal("needs PostgreSQL, see `make db-up`")
	}
	dir := t.TempDir()
	u := &upgrade{T: t, url: url, stream: testnats.Name(t, testnats.URL(t)), old: filepath.Join(dir, "old"), new: filepath.Join(dir, "new")}
	source := filepath.Join(dir, "source")
	if err := os.Mkdir(source, 0o700); err != nil {
		t.Fatal(err)
	}
	script := `git -C ../.. archive --format=tar "$1" | tar -x -C "$2" && go build -C "$2" -o "$3" ./cmd/market`
	builds := map[string]*exec.Cmd{
		"stage 1 (is its tag here?)": exec.CommandContext(ctx, "bash", "-o", "pipefail", "-c", script, "-", oldStage, source, u.old),
		"stage 2":                    exec.CommandContext(ctx, "go", "build", "-o", u.new, "../../cmd/market"),
	}
	for name, build := range builds {
		if output, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build %s: %v\n%s", name, err, output)
		}
	}
	if u.db, err = pgxpool.New(ctx, url); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(u.db.Close)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	u.address = listener.Addr().String()
	_ = listener.Close() // both stages take this address, one after the other
	provider := fakepay.New("http://"+u.address+"/v1/payments/webhook", secret, time.Now)
	go provider.Run(ctx)
	server := httptest.NewServer(provider.Handler())
	t.Cleanup(server.Close)
	u.provider = server.URL
	u.run(u.old, u.url, "migrate")
	return u
}

func (u *upgrade) command(program, url string, args ...string) *exec.Cmd {
	command := exec.Command(program, args...)
	command.Env = []string{"MARKET_ADDRESS=" + u.address, "MARKET_DATABASE_URL=" + url, "MARKET_TOKEN_SECRET=" + secret,
		"MARKET_BROKER_URL=" + os.Getenv(testnats.Variable), "MARKET_BROKER_STREAM=" + u.stream,
		"MARKET_PROVIDER_URL=" + u.provider, "MARKET_WEBHOOK_SECRET=" + secret, "MARKET_REGISTRATIONS_PER_ADDRESS=100000",
		"MARKET_CHECK_PAYMENTS_AFTER=10s"}
	return command
}

func (u *upgrade) run(program, url string, args ...string) {
	u.Helper()
	if output, err := u.command(program, url, args...).CombinedOutput(); err != nil {
		u.Fatalf("%v: %v\n%s", args, err, output)
	}
}

// serve starts the application and returns a function that stops it. Errors in its log fail the test.
func (u *upgrade) serve(program string) (stop func()) {
	u.Helper()
	command := u.command(program, u.url)
	var logs strings.Builder
	command.Stderr = &logs
	if err := command.Start(); err != nil {
		u.Fatal(err)
	}
	var once sync.Once
	stop = func() {
		once.Do(func() {
			_ = command.Process.Signal(syscall.SIGTERM)
			if err := command.Wait(); err != nil {
				u.Errorf("%s: %v", filepath.Base(program), err)
			}
			for line := range strings.Lines(logs.String()) {
				if strings.Contains(line, `"level":"ERROR"`) {
					u.Errorf("%s: %s", filepath.Base(program), line)
				}
			}
		})
	}
	u.Cleanup(stop)
	for range 100 {
		if answer, err := http.Get("http://" + u.address + "/readyz"); err == nil {
			_ = answer.Body.Close()
			if answer.StatusCode == http.StatusOK {
				return stop
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	u.Fatal("the application did not start")
	return nil
}

// fill makes stage 1 write into each of its tables.
func (u *upgrade) fill() {
	u.author = u.client("author", "instructor")
	for number := range 6 {
		id := u.author.do("POST", "/instructor/courses", course(fmt.Sprint("Course ", number)))["id"].(string)
		u.courses = append(u.courses, id)
		u.author.do("POST", "/instructor/courses/"+id+"/publish", nil)
	}
	u.author.do("POST", "/instructor/courses", course("A draft"))
	var people sync.WaitGroup
	for number := range 8 {
		people.Go(func() { u.firstPurchase(number) })
	}
	people.Wait()
	withdrawn := u.courses[5]
	u.courses = u.courses[:5]
	owner := u.shopper("owner")
	owner.await(owner.buy(withdrawn, "tok_ok"), "completed")
	u.author.do("POST", "/instructor/courses/"+withdrawn+"/withdraw", nil)
}

func (u *upgrade) firstPurchase(number int) {
	c := u.shopper("first")
	bought := u.courses[number%4]
	order := c.buy(bought, "tok_declined")
	c.await(order, "pending_payment")
	c.pay(order, "tok_ok")
	c.await(order, "completed")
	c.study(bought)
	if number%4 == 0 {
		c.do("POST", "/orders/"+order+"/refund", map[string]any{"reason": "Not for me"})
		c.await(order, "refunded")
		c.await(c.buy(bought, "tok_ok"), "completed")
	}
	c.do("PUT", "/cart/items/"+u.courses[4], nil)
}

func course(title string) map[string]any {
	return map[string]any{"title": title, "summary": "Short", "description": "Long", "category": "programming",
		"level": "beginner", "price_minor": 1500, "lessons": []any{
			map[string]any{"title": "One", "body": "Text", "duration_s": 60}, map[string]any{"title": "Two", "body": "Text", "duration_s": 60}}}
}

// traffic lets several people use the shop until the returned function is called, which returns
// the number of requests. A request that fails is an error of the test.
func (u *upgrade) traffic() (stop func() int64) {
	var people sync.WaitGroup
	var requests atomic.Int64
	done := make(chan struct{})
	repeat := func(action func(round int)) {
		people.Go(func() {
			for round := 0; ; round++ {
				select {
				case <-done:
					return
				default:
					action(round)
				}
			}
		})
	}
	for number := range 3 {
		repeat(func(round int) { // buys, studies, gives back
			c := u.shopper("busy")
			c.requests = &requests
			bought := u.courses[(number+round)%5]
			order := c.buy(bought, "tok_ok")
			c.await(order, "completed")
			c.study(bought)
			if round%2 == 0 {
				c.do("POST", "/orders/"+order+"/refund", map[string]any{"reason": "Not for me"})
				c.await(order, "refunded")
			}
		})
	}
	reader := u.shopper("reader")
	reader.requests = &requests
	repeat(func(int) {
		for _, path := range []string{"/courses?q=course", "/courses?sort=rating", "/recommendations", "/library", "/orders", "/cart"} {
			reader.do("GET", path, nil)
		}
	})
	repeat(func(round int) {
		id := u.courses[round%5]
		changed := u.author.do("GET", "/instructor/courses/"+id, nil)
		body := map[string]any{"price_minor": 1500, "summary": fmt.Sprint("Round ", round)}
		for _, name := range []string{"title", "description", "category", "level", "lessons", "version"} {
			body[name] = changed[name]
		}
		u.author.do("PUT", "/instructor/courses/"+id, body)
		time.Sleep(20 * time.Millisecond)
	})
	return func() int64 {
		close(done)
		people.Wait()
		return requests.Load()
	}
}

func (u *upgrade) scan(target any, sql string, args ...any) {
	u.Helper()
	if err := u.db.QueryRow(context.Background(), sql, args...).Scan(target); err != nil {
		u.Fatalf("%s: %v", sql, err)
	}
}

// awaitEvents returns when every listener has every event.
func (u *upgrade) awaitEvents() {
	var output []byte
	for range 100 {
		output, _ = u.command(u.new, u.url, "audit").Output()
		if strings.Contains(string(output), "\n0 events on their way\n") {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	u.Errorf("events did not arrive: %s", output)
}

// What identifies a row. Carts, tokens and login attempts lose rows on purpose.
var keyOf = map[string]string{
	"users": "id", "courses": "id", "lessons": "id", "orders": "id", "order_lines": "(order_id, course_id)", "payments": "id",
	"provider_events": "provider_event_id", "enrolments": "(user_id, course_id)", "progress": "(user_id, lesson_id)", "reviews": "id",
}

func (u *upgrade) keys() map[string][]string {
	keys := map[string][]string{}
	for table, key := range keyOf {
		var found []string
		u.scan(&found, "SELECT array_agg("+key+"::text) FROM "+table)
		keys[table] = found
	}
	return keys
}

// copyDatabase returns the URL of a copy. Nobody may be connected in the meantime.
func (u *upgrade) copyDatabase() string {
	u.db.Reset()
	config := u.db.Config().ConnConfig
	name := config.Database + "_copy"
	admin, err := pgx.Connect(context.Background(), os.Getenv(testdb.Variable))
	if err != nil {
		u.Fatal(err)
	}
	if _, err := admin.Exec(context.Background(), "CREATE DATABASE "+name+" TEMPLATE "+config.Database); err != nil {
		u.Fatal(err)
	}
	u.Cleanup(func() {
		if _, err := admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			u.Error(err)
		}
		_ = admin.Close(context.Background())
	})
	return strings.Replace(u.url, config.Database, name, 1)
}

type checksum struct {
	columns string
	rows    int
	sum     string // of all rows in the columns of stage 1
}

// checksums reads all tables of stage 1. With the checksums of before it looks at the same
// columns, in the schemas of stage 2.
func checksums(t *testing.T, url string, before map[string]checksum) map[string]checksum {
	t.Helper()
	db, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(context.Background())
	sums := map[string]checksum{}
	for _, table := range slices.Sorted(maps.Keys(owner)) {
		found := checksum{columns: before[table].columns}
		from := owner[table] + "." + table
		if before == nil {
			from = "public." + table
			err := db.QueryRow(t.Context(), `SELECT string_agg(quote_ident(column_name), ', ' ORDER BY ordinal_position)
				FROM information_schema.columns WHERE table_schema = 'public' AND table_name = $1`, table).Scan(&found.columns)
			if err != nil {
				t.Fatal(err)
			}
		}
		err := db.QueryRow(t.Context(), `SELECT count(*), coalesce(md5(string_agg(line, '' ORDER BY line)), '')
			FROM (SELECT md5(ROW(`+found.columns+`)::text) AS line FROM `+from+`) AS lines`).Scan(&found.rows, &found.sum)
		if err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		sums[table] = found
	}
	return sums
}

// checkCopies compares what the modules keep of each other with the original.
func checkCopies(t *testing.T, url string) {
	t.Helper()
	db, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(context.Background())
	for name, sql := range map[string]string{
		"orders without their latest payment": `SELECT count(*) FROM ordering.orders
			LEFT JOIN (SELECT DISTINCT ON (order_id) * FROM payments.payments ORDER BY order_id, id DESC) AS latest ON latest.order_id = orders.id
			WHERE (orders.payment_id, orders.payment_status, orders.payment_failure_code)
				IS DISTINCT FROM (latest.id, latest.status, latest.failure_code)`,
		"active enrolments without their payment": `SELECT count(*) FROM learning.enrolments
			LEFT JOIN payments.payments ON payments.id = enrolments.payment_id AND payments.order_id = enrolments.order_id
			WHERE enrolments.status = 'active' AND payments.status IS DISTINCT FROM 'captured'`,
		"names that differ": `SELECT (SELECT count(*) FROM catalog.courses JOIN identity.users ON users.id = instructor_id WHERE display_name <> instructor_name)
			+ (SELECT count(*) FROM learning.reviews JOIN identity.users ON users.id = user_id WHERE display_name <> author_name)`,
		"public courses that recommendations knows differently": `SELECT count(*) FROM catalog.courses
			LEFT JOIN recommendations.courses AS copy ON copy.id = courses.id
			WHERE courses.status <> 'draft' AND (courses.title, courses.summary, courses.status, courses.version, courses.rating_avg, courses.rating_count, courses.sales)
				IS DISTINCT FROM (copy.title, copy.summary, copy.status, copy.version, copy.rating_avg, copy.rating_count, copy.sales)`,
		"purchases that recommendations missed": `SELECT count(*) FROM learning.enrolments
			LEFT JOIN recommendations.purchases USING (order_id, course_id)
			WHERE revoked IS DISTINCT FROM (enrolments.status = 'revoked')`,
	} {
		var count int
		if err := db.QueryRow(t.Context(), sql).Scan(&count); err != nil {
			t.Errorf("%s: %v", name, err)
		} else if count > 0 {
			t.Errorf("%d %s", count, name)
		}
	}
	// The new core reads these tables at once, and PostgreSQL would look at them a minute later.
	var tables int
	err = db.QueryRow(t.Context(), "SELECT count(*) FROM pg_stat_user_tables WHERE schemaname = 'recommendations' AND relname IN ('courses', 'purchases') AND last_analyze IS NOT NULL").Scan(&tables)
	if err != nil || tables != 2 {
		t.Errorf("%d of the 2 tables of recommendations have statistics: %v", tables, err)
	}
}

// discard reads the rest of an answer, so that its connection can be used again.
func discard(body io.ReadCloser) {
	_, _ = io.Copy(io.Discard, body)
	_ = body.Close()
}
