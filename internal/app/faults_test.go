package app_test

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/MAJIIDMN/everything-microservices/internal/cutover"
)

// Random purchases while things break: the provider, the webhooks, the broker, the payments service
// and its answers, and any write of an event. Payments moves between the core and its service, and some of these moves
// die on the way.
// When everything works again, no money and no course may be in the wrong place.
//
// Each run has a number of its own, and a failure prints it. MARKET_FAULT_SEED repeats that run,
// MARKET_FAULT_RUNS sets how many follow each other.
func TestRandomFaultsLeaveNoMismatch(t *testing.T) {
	number := func(variable string, fallback int64) int64 {
		value, err := strconv.ParseInt(cmp.Or(os.Getenv(variable), strconv.FormatInt(fallback, 10)), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	seed, runs := number("MARKET_FAULT_SEED", time.Now().UnixMilli()), number("MARKET_FAULT_RUNS", 16)
	t.Logf("MARKET_FAULT_SEED=%d MARKET_FAULT_RUNS=%d", seed, runs)
	const parts = 8 // that run next to each other, with a database each
	for part := range int64(parts) {
		t.Run(fmt.Sprint("part ", part), func(t *testing.T) {
			for run := seed + part; run < seed+runs; run += parts {
				t.Run(fmt.Sprint("seed ", run), func(t *testing.T) { randomRun(t, uint64(run)) })
			}
		})
	}
}

// trouble breaks things as its random numbers say.
type trouble struct {
	*shop
	random *rand.Rand
	fault  atomic.Int32 // of the provider, for the current step
	works  bool         // everything does
	alone  bool         // the broker is away
	called atomic.Int32 // what happens to calls to the payments service, for the current step
}

func (x *trouble) chance(percent int) bool { return x.random.IntN(100) < percent }

func randomRun(t *testing.T, seed uint64) {
	x := &trouble{shop: newShop(t), random: rand.New(rand.NewPCG(seed, 0))}
	x.eventsWait.Store(true)
	x.providerAnswers(x.answer)
	x.breakable()
	x.move(seed%2 == 1 || inService)
	x.service.answers(x.serviceAnswer)

	courses := []course{x.addCourse(course{}), x.addCourse(course{Price: 900}), x.addCourse(course{Price: 1500})}
	learners := []*client{x.signedIn("ada", "learner"), x.signedIn("bob", "learner")}
	var orders []response // and who placed them
	var owners []*client
	for step := range 60 {
		x.breakWrites()
		x.fault.Store(int32(x.random.IntN(20)))
		x.called.Store(int32(x.random.IntN(20)))
		number := 0
		if len(orders) > 0 {
			number = x.random.IntN(len(orders))
		}
		switch action := x.random.IntN(20); {
		case action < 3 || len(orders) == 0:
			learner := learners[x.random.IntN(2)]
			chosen := courses[x.random.IntN(3)]
			learner.do("PUT", inCart(chosen.ID), nil)
			if x.chance(30) {
				learner.do("PUT", inCart(courses[x.random.IntN(3)].ID), nil)
			}
			total := learner.get("/v1/cart").want(200).at("total")
			placed := learner.do("POST", "/v1/orders", map[string]any{"expected_total": total}, "Idempotency-Key", uuid.NewString())
			if placed.Code == 201 {
				orders, owners = append(orders, placed), append(owners, learner)
			}
		case action < 6:
			tokens := []string{"tok_ok", "tok_ok", "tok_ok", "tok_declined", "tok_slow", "tok_lost_webhook", "tok_unknown"}
			pay(owners[number], orders[number], tokens[x.random.IntN(len(tokens))])
		case action == 6:
			askRefund(owners[number], orders[number])
		case action == 7:
			cancel(owners[number], orders[number])
		case action == 8:
			x.webhooksWork.Store(x.chance(60))
		case action == 9 && x.chance(15):
			x.setStatus(courses[2], "withdrawn")
		case action == 10:
			x.wait(time.Duration(x.random.IntN(180)) * time.Second)
			x.renewAll(learners)
		case action == 11 && x.chance(40):
			// Orders expire while their payments are on the way.
			x.clock.advance(31 * time.Minute)
			_ = x.app.Ordering.ExpireOrders(context.Background())
			x.renewAll(learners)
		case action == 12:
			x.surprise(step)
		case action == 13:
			// Some events wait longer, so that others overtake them.
			x.everywhere("DELETE FROM faults.broken_writes")
			for _, module := range []string{"ordering", "payments", "learning"} {
				if module == "payments" && x.standsStill() {
					continue // the database refuses it, as it should
				}
				x.exec("UPDATE "+module+".outbox SET next_attempt_at = next_attempt_at + $1 * interval '1 second' WHERE published_at IS NULL", x.random.IntN(90))
			}
		case action == 14 && !x.alone:
			x.alone = true
			if x.chance(50) {
				x.broker.Cut()
			} else {
				x.broker.LoseAnswer()
			}
		case action == 14 || x.alone && x.chance(30):
			x.reconnect()
		case action == 15:
			x.service.stopped.Store(!x.service.stopped.Load())
		case action == 16:
			x.moveSomewhere()
		default:
			x.background()
			x.wait(time.Second)
		}
		if x.chance(50) {
			ctx, cancel := context.Background(), func() {}
			if x.alone || x.service.stopped.Load() || x.standsStill() { // some events would be awaited for seconds
				ctx, cancel = context.WithTimeout(ctx, 300*time.Millisecond)
			}
			_ = x.deliverFrom(ctx, []string{"catalog", "ordering", "payments", "learning"}[x.random.IntN(4)])
			cancel()
		}
	}

	x.works = true
	x.fault.Store(noFault)
	x.called.Store(noFault)
	x.service.stopped.Store(false)
	x.everywhere("DELETE FROM faults.broken_writes")
	x.webhooksWork.Store(true)
	x.reconnect()
	x.cutover(x.chance(50))     // whatever the moves before have left behind
	x.wait(31 * 24 * time.Hour) // nothing that the provider did is reported again, but the last recheck is due
	for range 10 {
		x.background()
	}
	report := x.audit()
	for range 60 {
		if len(report.Moving) == 0 && report.Err() == nil {
			break
		}
		x.wait(2 * time.Minute)
		x.background()
		x.replay()
		report = x.audit()
	}
	if len(report.Moving) > 0 || report.Err() != nil {
		t.Errorf("MARKET_FAULT_SEED=%d MARKET_FAULT_RUNS=1 repeats this:\n%s", seed, report)
	}
	x.compareWithProvider(seed)
}

// surprise lets the provider do something that nobody asked for with one of its charges. Its reports
// may get lost: payments may be stopped, moving or unable to write. Then only the rechecks find it.
func (x *trouble) surprise(step int) {
	charges := x.fakepay.Charges()
	if len(charges) == 0 {
		return
	}
	number := x.random.IntN(len(charges))
	charge := charges[number]
	if charge.Status == "processing" {
		x.tell(event(charge.ID, "charge.failed", step))
		x.wait(10 * time.Second)
		if charge = x.fakepay.Charges()[number]; charge.Status == "captured" { // and yet it took the money
			x.tell(event(charge.ID, "charge.captured", 100+step))
		}
		return
	}
	defer x.wait(10 * time.Second)
	// Somebody pays the money back at the provider.
	x.fakepay.Handler().ServeHTTP(discard{}, httptest.NewRequest("POST", "/charges/"+charge.ID+"/refund", nil))
}

func (x *trouble) tell(event map[string]any) {
	if x.webhooksArrive() {
		x.webhook(event)
	}
}

func (x *trouble) reconnect() {
	x.broker.Restore()
	x.awaitBroker()
	x.alone = false
}

func (x *trouble) renewAll(clients []*client) {
	for _, c := range clients {
		x.renew(c)
	}
}

// moveSomewhere starts a cut-over in some direction, and often it dies on its way. An error is fine
// too: a write of an event may fail while it is copied.
func (x *trouble) moveSomewhere() {
	back, stopAt := x.chance(50), x.random.IntN(16)
	reached := 0
	options := x.cutoverOptions(&bytes.Buffer{})
	options.After = func(string) {
		if reached++; reached == stopAt {
			panic("pulled the plug")
		}
	}
	defer func() {
		if cause := recover(); cause != nil && cause != "pulled the plug" {
			panic(cause)
		}
	}()
	_ = cutover.Payments(context.Background(), options, back)
}

// standsStill tells whether a cut-over died while nobody was the owner of payments.
func (x *trouble) standsStill() bool {
	here := 0
	for _, db := range []*pgxpool.Pool{x.db, x.service.db} {
		var one int
		if err := db.QueryRow(context.Background(), "SELECT count(*) FROM payments.ownership WHERE state = 'here'").Scan(&one); err != nil {
			x.t.Fatal(err)
		}
		here += one
	}
	return here == 0
}

// background runs the jobs. They may fail, and the next round goes on.
func (x *trouble) background() {
	ctx := context.Background()
	for _, job := range []func(context.Context) error{x.app.Ordering.ExpireOrders, x.app.Ordering.EndLostAttempts, x.settle} {
		if err := job(ctx); err != nil && x.works {
			x.t.Error(err)
		}
	}
}

// Each database counts its writes of events, and fails at the numbers in broken_writes.
const breakWrite = `CREATE SEQUENCE faults.writes; CREATE TABLE faults.broken_writes (number bigint);
	CREATE FUNCTION faults.break_write() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER AS $$
	BEGIN
		IF EXISTS (SELECT FROM faults.broken_writes WHERE number = nextval('faults.writes')) THEN
			RAISE EXCEPTION 'broken on purpose' USING ERRCODE = 'serialization_failure';
		END IF;
		RETURN NEW;
	END $$;
	DO $$ DECLARE place record;
	BEGIN
		FOR place IN SELECT schemaname, tablename FROM pg_tables WHERE tablename IN ('outbox', 'inbox') LOOP
			EXECUTE format('CREATE TRIGGER break_write BEFORE INSERT OR UPDATE ON %I.%I FOR EACH ROW EXECUTE FUNCTION faults.break_write()',
				place.schemaname, place.tablename);
		END LOOP;
	END $$`

func (x *trouble) breakable() {
	x.everywhere("CREATE SCHEMA faults; GRANT USAGE ON SCHEMA faults TO PUBLIC; " + breakWrite)
	x.t.Cleanup(func() { x.everywhere("DROP SCHEMA faults CASCADE") })
}

func (x *trouble) everywhere(sql string) {
	x.t.Helper()
	for _, db := range []*pgxpool.Pool{x.db, x.service.db} {
		if _, err := db.Exec(context.Background(), sql); err != nil {
			x.t.Fatal(err)
		}
	}
}

// breakWrites lets a few of the next writes of events fail. Their transactions roll back, as if
// the process had died there.
func (x *trouble) breakWrites() {
	x.everywhere("DELETE FROM faults.broken_writes")
	for range x.random.IntN(3) {
		x.everywhere(fmt.Sprintf("INSERT INTO faults.broken_writes SELECT last_value + %d FROM faults.writes", 1+x.random.IntN(8)))
	}
}

const noFault = 19

// answer is the provider with faults. The most dangerous one comes last: it does what it was
// asked for, and nobody hears about it.
func (x *trouble) answer(w http.ResponseWriter, r *http.Request) {
	switch x.fault.Load() {
	default:
		x.fakepay.Handler().ServeHTTP(w, r)
	case 0:
		w.WriteHeader(http.StatusInternalServerError)
	case 1:
		panic(http.ErrAbortHandler)
	case 2, 3:
		x.fakepay.Handler().ServeHTTP(discard{}, r)
		panic(http.ErrAbortHandler)
	}
}

// serviceAnswer is the payments service with faults. The core hears nothing about a call that did
// not arrive, nor about one that did its work.
func (x *trouble) serviceAnswer(w http.ResponseWriter, r *http.Request) {
	switch x.called.Load() {
	default:
		x.service.handler.ServeHTTP(w, r)
	case 0:
		panic(http.ErrAbortHandler)
	case 1:
		w.WriteHeader(http.StatusBadGateway)
	case 2, 3:
		x.service.handler.ServeHTTP(discard{}, r)
		panic(http.ErrAbortHandler)
	}
}

// compareWithProvider looks at the real money: it is kept for completed orders only.
func (x *trouble) compareWithProvider(seed uint64) {
	kept := 0
	for _, charge := range x.fakepay.Charges() {
		if charge.Status != "captured" {
			continue
		}
		kept++
		if x.count("SELECT count(*) FROM payments WHERE id = $1", charge.Reference) != 1 ||
			x.count("SELECT count(*) FROM orders WHERE payment_id = $1 AND status = 'completed'", charge.Reference) != 1 {
			x.t.Errorf("seed %d: the provider keeps money for payment %s", seed, charge.Reference)
		}
	}
	if completed := x.count("SELECT count(*) FROM orders WHERE status = 'completed'"); completed != kept {
		x.t.Errorf("seed %d: %d completed orders and %d charges", seed, completed, kept)
	}
}

type discard struct{}

func (discard) Header() http.Header         { return http.Header{} }
func (discard) Write(b []byte) (int, error) { return len(b), nil }
func (discard) WriteHeader(int)             {}
