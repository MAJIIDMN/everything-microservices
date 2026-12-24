package app_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/app"
	"github.com/MAJIIDMN/everything-microservices/internal/cutover"
	payments "github.com/MAJIIDMN/everything-microservices/internal/modules/payments/public"
)

// Payments moves between two databases while the shop goes on. No money may be lost or taken twice,
// wherever the command stops.

func (s *shop) cutoverOptions(log *bytes.Buffer) cutover.Options {
	return cutover.Options{CoreURL: s.urls.core, ServiceURL: s.urls.payments, RouteFile: s.service.route, Log: log,
		Check: func(ctx context.Context) error {
			if _, err := s.service.client.Known(ctx, []uuid.UUID{}); !errors.Is(err, payments.ErrMoved) {
				return fmt.Errorf("not ready: %w", err)
			}
			return nil
		}}
}

func (s *shop) cutover(back bool) {
	s.t.Helper()
	var log bytes.Buffer
	if err := cutover.Payments(context.Background(), s.cutoverOptions(&log), back); err != nil {
		s.t.Fatalf("%v\n%s", err, &log)
	}
}

// dieAt runs a cut-over that ends at a step as if somebody had pulled the plug: its connections
// close, and nothing else happens. It returns false when the command never came there.
func (s *shop) dieAt(back bool, number int, during func(step string)) (step string, died bool) {
	s.t.Helper()
	defer func() {
		if cause := recover(); cause != nil {
			if cause != "pulled the plug" {
				panic(cause)
			}
			died = true
		}
	}()
	options := s.cutoverOptions(&bytes.Buffer{})
	reached := 0
	options.After = func(name string) {
		step = name
		if during != nil {
			during(name)
		}
		if reached++; reached == number {
			panic("pulled the plug")
		}
	}
	if err := cutover.Payments(context.Background(), options, back); err != nil {
		s.t.Errorf("dying at step %d: %v", number, err)
	}
	return step, false
}

// history makes payments in every state that a move can meet.
func (s *shop) history(c *client) (open response) {
	s.t.Helper()
	s.own(c, s.addCourse(course{}))
	askRefund(c, s.own(c, s.addCourse(course{}))).want(202) // nobody has sent it to the provider yet
	declined := buy(c, s.addCourse(course{}))
	pay(c, declined, "tok_declined").want(202)
	s.wait(time.Second)
	open = buy(c, s.addCourse(course{}))
	pay(c, open, "tok_slow").want(202)
	return open
}

// settled brings everything to rest and compares the shop with the money at the provider.
func (s *shop) settled() {
	s.t.Helper()
	s.work()
	s.wait(3 * time.Minute)
	s.work()
	s.wait(time.Second)
	s.work()
	if report := s.audit(); report.Err() != nil || len(report.Moving) > 0 {
		s.t.Errorf("after the move: %s", report)
	}
	kept := 0
	for _, charge := range s.fakepay.Charges() {
		if charge.Status == "captured" {
			kept++
		}
	}
	equal(s.t, s.count("SELECT count(*) FROM orders WHERE status = 'completed'"), kept)
	equal(s.t, s.count("SELECT count(*) FROM payments"), len(s.fakepay.Charges()))
}

func TestPaymentsMovesThereAndBack(t *testing.T) {
	s := newShop(t)
	s.move(false)
	ada := s.signedIn("ada", "learner")
	open := s.history(ada)
	unsent := buy(ada, s.addCourse(course{}))
	pay(ada, unsent, "tok_ok").want(202)
	s.eventsWait.Store(true) // the core notes the capture, and moves before it tells anybody
	s.wait(time.Second)
	wantState(ada, unsent, "pending_payment", "processing")
	before := s.count("SELECT count(*) FROM payments")
	s.cutover(false)
	if !s.isMoved() || !s.webhooksMoved() {
		t.Fatal("payments has not moved")
	}
	s.eventsWait.Store(false)
	s.deliver()
	wantState(ada, unsent, "completed", "captured")
	equal(t, s.count("SELECT count(*) FROM payments"), before)
	s.wait(10 * time.Minute) // the open payment is captured, and the service hears of it
	wantState(ada, open, "completed", "captured")
	s.own(ada, s.addCourse(course{}))
	s.cutover(false) // once more changes nothing
	s.cutover(true)
	if s.isMoved() || s.webhooksMoved() {
		t.Fatal("payments has not moved back")
	}
	equal(t, s.count("SELECT count(*) FROM payments"), before+1)
	s.cutover(true)
	s.own(ada, s.addCourse(course{}))
	s.settled()
}

// The command dies after each of its steps, in both directions. Then it runs again, or the operator
// turns around. In the meantime a report of the provider arrives, and somebody pays.
func TestACutoverThatDiesCanBeFinishedOrTakenBack(t *testing.T) {
	for _, back := range []bool{false, true} {
		for _, turnAround := range []bool{false, true} {
			t.Run(fmt.Sprintf("back %v, turn around %v", back, turnAround), func(t *testing.T) {
				s := newShop(t)
				ada := s.signedIn("ada", "learner")
				s.move(back)
				steps := map[string]bool{}
				for number := 1; ; number++ {
					open := s.history(ada)
					step, died := s.dieAt(back, number, nil)
					if !died {
						break
					}
					steps[step] = true
					// While payments stands still, the provider is asked to come again, and a payment
					// is either started for certain or not at all.
					s.wait(9 * time.Minute)
					late := buy(ada, s.addCourse(course{}))
					s.eventsWait.Store(true)
					answer := pay(ada, late, "tok_ok")
					s.eventsWait.Store(false)
					if answer.Code != 202 {
						answer.wantProblem(503, "payments_unavailable")
						wantState(ada, late, "pending_payment", "failed")
					}
					s.renew(ada)
					s.cutover(back != turnAround)
					equal(t, s.isMoved(), !back != turnAround)
					if answer.Code != 202 {
						pay(ada, late, "tok_ok").want(202)
					}
					s.settled()
					wantState(ada, open, "completed", "captured")
					wantState(ada, late, "completed", "captured")
					s.renew(ada)
					s.cutover(back) // to where the next round starts
					s.cutover(!back)
				}
				if len(steps) < 7 {
					t.Errorf("only died at %v", steps)
				}
				s.settled()
			})
		}
	}
}

// Fifty payments in the service, and then everybody goes back.
func TestARollbackKeepsAllNewPayments(t *testing.T) {
	s := newShop(t)
	s.move(false)
	ada := s.signedIn("ada", "learner")
	s.history(ada)
	s.cutover(false)
	before := s.count("SELECT count(*) FROM payments")
	learners := make([]*client, 10)
	for i := range learners {
		learners[i] = s.signedIn(fmt.Sprint("learner", i), "learner")
	}
	s.eventsWait.Store(true) // all at the end, which is quicker
	orders := make([]response, 50)
	tokens := []string{"tok_ok", "tok_declined", "tok_slow", "tok_ok", "tok_lost_webhook"}
	for i := range orders {
		orders[i] = buy(learners[i%10], s.addCourse(course{}))
		pay(learners[i%10], orders[i], tokens[i%5]).want(202)
	}
	s.wait(time.Second)
	s.eventsWait.Store(false)
	s.deliver()
	equal(t, s.count("SELECT count(*) FROM payments"), before+50)
	s.cutover(true)
	equal(t, s.count("SELECT count(*) FROM payments"), before+50)
	s.settled()
	s.wait(10 * time.Minute)
	s.settled()
	for i, order := range orders {
		if s.renew(learners[i%10]); i%5 == 1 {
			wantState(learners[i%10], order, "pending_payment", "failed")
		} else {
			wantState(learners[i%10], order, "completed", "captured")
		}
	}
	equal(t, len(s.fakepay.Charges()), before+50)
}

// Learners pay without a pause while payments moves back and forth. Each payment works at once: it
// waits for the new place.
func TestPaymentsMovesWhileLearnersPay(t *testing.T) {
	s := newShop(t)
	s.start(app.Options{RegistrationsPerAddress: 20, WaitForMove: 5 * time.Second}) // as in the running shop
	s.move(false)
	courses := make([]course, 12)
	for i := range courses {
		courses[i] = s.addCourse(course{})
	}
	var stop atomic.Bool
	var paid atomic.Int64
	var learners sync.WaitGroup
	for i := range 4 {
		learner := s.signedIn(fmt.Sprint("learner", i), "learner")
		learners.Go(func() {
			for _, course := range courses {
				if stop.Load() {
					return
				}
				pay(learner, buy(learner, course), "tok_ok").want(202)
				paid.Add(1)
			}
		})
	}
	for _, back := range []bool{false, true, false} {
		s.cutover(back)
	}
	stop.Store(true)
	learners.Wait()
	if paid.Load() < 4 {
		t.Errorf("only %d payments met the move", paid.Load())
	}
	s.wait(time.Second)
	s.settled()
	equal(t, len(s.fakepay.Charges()), int(paid.Load()))
}

func TestADifferenceStopsTheCutover(t *testing.T) {
	for _, back := range []bool{false, true} {
		t.Run(fmt.Sprint("back ", back), func(t *testing.T) {
			s := newShop(t)
			s.move(back)
			ada := s.signedIn("ada", "learner")
			open := s.history(ada)
			target := s.service.db
			if back {
				target = s.db
			}
			// Something in the target changes an amount on its way in.
			_, err := target.Exec(context.Background(), `CREATE FUNCTION payments.cheaper() RETURNS trigger LANGUAGE plpgsql AS
				$$ BEGIN NEW.amount_minor = NEW.amount_minor - 1; RETURN NEW; END $$;
				CREATE TRIGGER cheaper BEFORE INSERT ON payments.payments FOR EACH ROW EXECUTE FUNCTION payments.cheaper()`)
			if err != nil {
				t.Fatal(err)
			}
			repair := func() {
				if _, err := target.Exec(context.Background(), "DROP FUNCTION IF EXISTS payments.cheaper CASCADE"); err != nil {
					t.Error(err)
				}
			}
			defer repair()
			err = cutover.Payments(context.Background(), s.cutoverOptions(&bytes.Buffer{}), back)
			if err == nil || !strings.Contains(err.Error(), "payments differs: 4 rows with checksum ") {
				t.Errorf("the difference was reported as %v", err)
			}
			if s.isMoved() != back || s.webhooksMoved() != back {
				t.Error("payments moved in spite of the difference")
			}
			s.wait(10 * time.Minute) // the old place works on
			wantState(ada, open, "completed", "captured")
			repair()
			s.cutover(back)
			s.settled()
		})
	}
}

// A transaction writes payments while the command wants to close the core. Its row has to come along,
// so the command waits for it. If that takes too long, everything stays as it was.
func TestACutoverWaitsForAWriteThatHasBegun(t *testing.T) {
	s := newShop(t)
	s.move(false)
	event := uuid.New()
	writing, err := s.db.Begin(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writing.Exec(context.Background(), "INSERT INTO payments.inbox VALUES ($1, now())", event); err != nil {
		t.Fatal(err)
	}
	err = cutover.Payments(context.Background(), s.cutoverOptions(&bytes.Buffer{}), false)
	if err == nil || !strings.Contains(err.Error(), "lock timeout") || s.isMoved() {
		t.Errorf("without waiting: %v", err)
	}
	moved := make(chan error, 1)
	go func() { moved <- cutover.Payments(context.Background(), s.cutoverOptions(&bytes.Buffer{}), false) }()
	time.Sleep(300 * time.Millisecond)
	if err := writing.Commit(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := <-moved; err != nil {
		t.Fatal(err)
	}
	equal(t, s.count("SELECT count(*) FROM payments.inbox WHERE event_id = $1", event), 1)
}

func TestTwoCutoversAtOnceAreRefused(t *testing.T) {
	s := newShop(t)
	s.move(false)
	s.history(s.signedIn("ada", "learner"))
	refused := 0
	_, died := s.dieAt(false, 0, func(step string) { // at every step of the first one
		for _, back := range []bool{false, true} {
			err := cutover.Payments(context.Background(), s.cutoverOptions(&bytes.Buffer{}), back)
			if err == nil || !strings.Contains(err.Error(), "another cut-over is running") {
				t.Errorf("at %s a second command answers %v", step, err)
			}
			refused++
		}
	})
	if died || refused < 14 || !s.isMoved() {
		t.Errorf("died %v, %d refused, moved %v", died, refused, s.isMoved())
	}
	s.settled()
}

// The first command loses its connection to the core and does not know it yet. It could still open the
// service, while a second command opens the core again.
func TestACommandThatLostOneConnectionKeepsOthersOut(t *testing.T) {
	s := newShop(t)
	s.move(false)
	s.history(s.signedIn("ada", "learner"))
	options, tried := s.cutoverOptions(&bytes.Buffer{}), false
	options.After = func(step string) {
		if step != "compared" {
			return
		}
		tried = true
		equal(t, s.count("SELECT count(pg_terminate_backend(pid, 1000)) FROM pg_locks WHERE locktype = 'advisory' AND objid = 7201226 AND database = (SELECT oid FROM pg_database WHERE datname = current_database())"), 1)
		err := cutover.Payments(context.Background(), s.cutoverOptions(&bytes.Buffer{}), true)
		if err == nil || !strings.Contains(err.Error(), "another cut-over is running") {
			t.Errorf("the second command answers %v", err)
		}
	}
	if err := cutover.Payments(context.Background(), options, false); err == nil || !tried {
		t.Errorf("the first command: %v, tried %v", err, tried)
	}
	s.cutover(false)
	s.settled()
}

func TestACutoverNeedsAServiceThatAnswers(t *testing.T) {
	s := newShop(t)
	s.move(false)
	s.service.stopped.Store(true)
	err := cutover.Payments(context.Background(), s.cutoverOptions(&bytes.Buffer{}), false)
	if err == nil || !strings.Contains(err.Error(), "the service is not ready, nothing has changed") || s.isMoved() {
		t.Errorf("a move to nowhere: %v", err)
	}
	// The way back has to work without it, because its failure may be the reason.
	s.service.stopped.Store(false)
	s.cutover(false)
	s.service.stopped.Store(true)
	s.cutover(true)
	s.own(s.signedIn("ada", "learner"), s.addCourse(course{}))
	s.settled()
}

func TestTheAuditDoesNotJudgeDuringAMove(t *testing.T) {
	s := newShop(t)
	s.move(false)
	s.history(s.signedIn("ada", "learner"))
	_, died := s.dieAt(false, 2, nil)
	if _, err := s.runAudit(); !died || err == nil || !strings.Contains(err.Error(), "moving") {
		t.Errorf("the audit says %v", err)
	}
	s.cutover(false)
	if _, err := s.db.Exec(context.Background(), "UPDATE payments.ownership SET state = 'here'"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.runAudit(); err == nil || !strings.Contains(err.Error(), "two places") {
		t.Errorf("with two owners the audit says %v", err)
	}
	s.move(true)
	s.settled()
}
