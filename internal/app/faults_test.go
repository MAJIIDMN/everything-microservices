package app_test

import (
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
)

// Random purchases while things break: the provider, the webhooks, the broker, and any write of an
// event.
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
}

func (x *trouble) chance(percent int) bool { return x.random.IntN(100) < percent }

func randomRun(t *testing.T, seed uint64) {
	x := &trouble{shop: newShop(t), random: rand.New(rand.NewPCG(seed, 0))}
	x.eventsWait.Store(true)
	x.providerAnswers(x.answer)
	x.exec(`CREATE SEQUENCE catalog.writes; CREATE TABLE catalog.broken_writes (number bigint);
		CREATE FUNCTION catalog.break_write() RETURNS trigger LANGUAGE plpgsql SECURITY DEFINER AS $$
		BEGIN
			IF EXISTS (SELECT FROM catalog.broken_writes WHERE number = nextval('catalog.writes')) THEN
				RAISE EXCEPTION 'broken on purpose' USING ERRCODE = 'serialization_failure';
			END IF;
			RETURN NEW;
		END $$`)
	defer x.exec("DROP FUNCTION catalog.break_write CASCADE; DROP TABLE catalog.broken_writes; DROP SEQUENCE catalog.writes")
	tables := []string{"catalog.outbox", "ordering.outbox", "payments.outbox", "learning.outbox",
		"catalog.inbox", "ordering.inbox", "payments.inbox", "learning.inbox", "recommendations.inbox"}
	for _, table := range tables {
		x.exec("CREATE TRIGGER break_write BEFORE INSERT OR UPDATE ON " + table + " FOR EACH ROW EXECUTE FUNCTION catalog.break_write()")
	}

	courses := []course{x.addCourse(course{}), x.addCourse(course{Price: 900}), x.addCourse(course{Price: 1500})}
	learners := []*client{x.signedIn("ada", "learner"), x.signedIn("bob", "learner")}
	var orders []response // and who placed them
	var owners []*client
	for step := range 60 {
		x.breakWrites()
		x.fault.Store(int32(x.random.IntN(20)))
		number := 0
		if len(orders) > 0 {
			number = x.random.IntN(len(orders))
		}
		switch action := x.random.IntN(18); {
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
			x.exec("TRUNCATE catalog.broken_writes")
			for _, module := range []string{"ordering", "payments", "learning"} {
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
		default:
			x.background()
			x.wait(time.Second)
		}
		if x.chance(50) {
			ctx, cancel := context.Background(), func() {}
			if x.alone { // an answer that got lost would be awaited for seconds
				ctx, cancel = context.WithTimeout(ctx, 300*time.Millisecond)
			}
			_ = x.deliverFrom(ctx, []string{"catalog", "ordering", "payments", "learning"}[x.random.IntN(4)])
			cancel()
		}
	}

	x.works = true
	x.fault.Store(noFault)
	x.exec("TRUNCATE catalog.broken_writes")
	x.webhooksWork.Store(true)
	x.reconnect()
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

// surprise lets the provider do something that nobody asked for with one of its charges.
func (x *trouble) surprise(step int) {
	charges := x.fakepay.Charges()
	if len(charges) == 0 {
		return
	}
	number := x.random.IntN(len(charges))
	charge := charges[number]
	// What follows has to be heard. Nobody asks again about a payment that has failed or was
	// captured, which is a known limit in docs/DESIGN.md.
	x.exec("TRUNCATE catalog.broken_writes")
	x.webhooksWork.Store(true)
	if charge.Status == "processing" {
		x.webhook(event(charge.ID, "charge.failed", step))
		x.wait(10 * time.Second)
		if charge = x.fakepay.Charges()[number]; charge.Status == "captured" { // and yet it took the money
			x.webhook(event(charge.ID, "charge.captured", 100+step))
		}
		return
	}
	defer x.wait(10 * time.Second)
	// Somebody pays the money back at the provider.
	x.fakepay.Handler().ServeHTTP(discard{}, httptest.NewRequest("POST", "/charges/"+charge.ID+"/refund", nil))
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

// background runs the jobs. They may fail, and the next round goes on.
func (x *trouble) background() {
	ctx := context.Background()
	for _, job := range []func(context.Context) error{x.app.Ordering.ExpireOrders, x.app.Ordering.EndLostAttempts, x.app.Payments.Settle} {
		if err := job(ctx); err != nil && x.works {
			x.t.Error(err)
		}
	}
}

// breakWrites lets a few of the next writes of events fail. Their transactions roll back, as if
// the process had died there.
func (x *trouble) breakWrites() {
	x.exec("TRUNCATE catalog.broken_writes")
	for range x.random.IntN(3) {
		x.exec("INSERT INTO catalog.broken_writes SELECT last_value + $1 FROM catalog.writes", 1+x.random.IntN(8))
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

// compareWithProvider looks at the real money: it is kept for completed orders only.
func (x *trouble) compareWithProvider(seed uint64) {
	kept := 0
	for _, charge := range x.fakepay.Charges() {
		if charge.Status != "captured" {
			continue
		}
		kept++
		if x.count("SELECT count(*) FROM payments JOIN orders ON orders.payment_id = payments.id WHERE payments.id = $1 AND orders.status = 'completed'", charge.Reference) != 1 {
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
