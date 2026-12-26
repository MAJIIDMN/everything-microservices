// Package cutover moves payments between the core and its service, with all of its rows and while
// the shop goes on. It uses the rights of both database owners. Only an operator runs it.
//
// The row payments.ownership in each database says what that side is: here, moving or away. Each
// step changes one of the two rows, so the pair always tells how far a move has come. A command that
// died needs no repair: the next one looks at the pair and goes on from there, in either direction.
//
//	from    to
//	here    away   copy what is there, while from works on. Then close from
//	moving  away   nobody writes. Copy the rest, compare, then open to
//	moving  here   to works. Tell from that it has nothing to do any more
//	away    here   move the routes of the gateway. Done
//
// The other direction has the same four pairs with the sides swapped, so a move can also meet one
// that was going the other way:
//
//	here    moving  that move had opened from already. Close to, and start at the top
//	away    moving  that move had copied nothing that counts. Open to again
package cutover

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"
)

// Every writer of payments shares this lock, see the trigger in the migrations. A change of the
// owner takes it alone.
const writersLock = 7_201_225

// One command at a time. It is held in both databases: a command that has lost one connection cannot
// change anything over the other one while a second command works.
const commandLock = 7_201_226

// While payments stands still, new payments wait for 5 seconds at most.
const copyTimeout = 30 * time.Second

//go:embed route.yaml
var route []byte

type Options struct {
	CoreURL    string // of the owner of each database
	ServiceURL string
	RouteFile  string // in the folder of the gateway, "" without a gateway

	// Check asks the service whether it is ready, before anything changes.
	Check func(ctx context.Context) error
	// StopKeeping makes the broker forget what waits for the core. Only RetireRecommendations needs it.
	StopKeeping func(ctx context.Context) error
	Log         io.Writer // tells the operator what happens

	After func(step string) // nil outside of tests, which stop here
}

// Payments moves payments into its service, or back into the core. It can always be run again.
func Payments(ctx context.Context, options Options, back bool) (err error) {
	core, service, err := bothSides(ctx, options)
	if err != nil {
		return err
	}
	defer core.close()
	defer service.close()
	if back {
		if retired, err := core.retired(ctx, "payments.payments"); err != nil {
			return err
		} else if retired {
			return errors.New("nothing has changed: the core has given up its tables of payments, so payments cannot come back")
		}
	}
	m := &move{Options: options, from: core, to: service, back: back}
	if back {
		m.from, m.to = service, core
	}
	for range 10 { // 6 steps are the longest way
		done, err := m.step(ctx)
		if err != nil || done {
			return err
		}
	}
	return errors.New("payments does not come to rest, look at payments.ownership in both databases")
}

type move struct {
	Options
	from, to *side
	back     bool
	closed   time.Time // when this command closed from
}

func (m *move) step(ctx context.Context) (done bool, err error) {
	from, err := m.from.state(ctx)
	if err != nil {
		return false, err
	}
	to, err := m.to.state(ctx)
	if err != nil {
		return false, err
	}
	switch from + " " + to {
	case "here away":
		if m.Check != nil && !m.back {
			if err := m.Check(ctx); err != nil {
				return false, fmt.Errorf("the service is not ready, nothing has changed: %w", err)
			}
		}
		m.say("copy the rows, payments works on in the %s", m.from.name)
		if _, err := m.copy(ctx); err != nil {
			return false, fmt.Errorf("nothing has changed: %w", err)
		}
		for _, t := range tables { // now, because nobody can pay while they are closed
			if err := m.to.analyze(ctx, "payments."+t.name); err != nil {
				return false, fmt.Errorf("nothing has changed: %w", err)
			}
		}
		m.reached("copied")
		m.closed = time.Now()
		return false, m.change(ctx, m.from, "here", "moving")

	case "moving away":
		m.say("nobody writes payments now, copy the rest and compare")
		if err := m.finish(ctx); err != nil {
			// The other side was not opened, so this one can go on as if nothing had happened.
			return false, errors.Join(err, m.change(context.WithoutCancel(ctx), m.from, "moving", "here"))
		}
		m.reached("compared")
		// If the answer to this gets lost, it may have worked. Then from has to stay closed, or both
		// would write. The next command sees what is true.
		if err := m.change(ctx, m.to, "away", "here"); err != nil {
			return false, fmt.Errorf("payments may stand still, run the command again: %w", err)
		}
		if !m.closed.IsZero() {
			m.say("payments works in the %s, it stood still for %d ms", m.to.name, time.Since(m.closed).Milliseconds())
		}
		return false, nil

	case "moving here":
		return false, m.change(ctx, m.from, "moving", "away")

	case "away here":
		m.reached("decided the route")
		if err := m.moveRoute(); err != nil {
			return false, fmt.Errorf("payments has moved, but its routes have not, run the command again: %w", err)
		}
		if err := errors.Join(m.from.conn.Ping(ctx), m.to.conn.Ping(ctx)); err != nil {
			return false, repairRoute(ctx, m.fitRoute)
		}
		m.reached("route")
		m.say("done, payments works in the %s", m.to.name)
		return true, nil

	case "here moving":
		m.say("a move in the other direction was not finished")
		return false, m.change(ctx, m.to, "moving", "away")

	case "away moving":
		m.say("a move in the other direction was not finished")
		return false, m.change(ctx, m.to, "moving", "here")
	}
	return false, fmt.Errorf("the %s says %q and the %s says %q, which no move leaves behind", m.from.name, from, m.to.name, to)
}

func (m *move) reached(step string) {
	if m.After != nil {
		m.After(step)
	}
}

// change sets the state of one side. It waits for the transactions that write payments there, and
// those that come later see the new state.
func (m *move) change(ctx context.Context, side *side, old, state string) error {
	err := pgx.BeginFunc(ctx, side.conn, func(tx pgx.Tx) error {
		// All new writers queue behind this lock, so it gives up before anybody waits for too long.
		if _, err := tx.Exec(ctx, "SET LOCAL lock_timeout = '3s'"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", writersLock); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, "UPDATE payments.ownership SET state = $1 WHERE state = $2", state, old)
		if err == nil && tag.RowsAffected() != 1 {
			err = errors.New("somebody else has changed it")
		}
		return err
	})
	if err != nil {
		return fmt.Errorf("change the %s from %s to %s: %w", side.name, old, state, err)
	}
	m.reached(side.name + " " + state)
	return nil
}

// finish copies what is new since the first copy. Then both databases have to hold the same.
func (m *move) finish(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, copyTimeout)
	defer cancel()
	all, err := m.copy(ctx)
	if err != nil {
		return err
	}
	m.reached("copied the rest")
	var errs []error
	for _, table := range all {
		m.say("  %-16s %6d rows, checksum %s", table.name, table.from.rows, table.from.checksum)
		if table.from != table.to {
			errs = append(errs, fmt.Errorf("%s differs: %d rows with checksum %s in the %s, %d rows with checksum %s in the %s",
				table.name, table.from.rows, table.from.checksum, m.from.name, table.to.rows, table.to.checksum, m.to.name))
		}
	}
	return errors.Join(errs...)
}

// moveRoute adds or removes the file that sends the routes of payments to the service. Until the
// gateway has seen it, the old place answers a webhook with 503, and the provider sends it again.
func (m *move) moveRoute() error {
	if m.RouteFile == "" {
		m.say("no MARKET_GATEWAY_ROUTE, so the routes of the gateway stay as they are")
		return nil
	}
	if m.back {
		return removeRoute(m.RouteFile)
	}
	return writeRoute(m.RouteFile, route)
}

// fitRoute reads who works now and sends the routes there.
func (m *move) fitRoute(ctx context.Context) error {
	core, service, err := bothSides(ctx, m.Options)
	if err != nil {
		return err
	}
	defer core.close()
	defer service.close()
	left, err := core.state(ctx)
	if err != nil {
		return err
	}
	right, err := service.state(ctx)
	if err != nil {
		return err
	}
	switch left + " " + right {
	case "away here":
		err = writeRoute(m.RouteFile, route)
	case "here away":
		err = removeRoute(m.RouteFile)
	default:
		err = fmt.Errorf("a move is not finished, the core says %q and the service says %q", left, right)
	}
	return errors.Join(err, core.conn.Ping(ctx), service.conn.Ping(ctx))
}

// repairRoute is for a command whose connection was gone after it had written the route. The lock went with
// the connection, so another command may have worked meanwhile, and the route may be wrong for what it did.
// fit takes the lock again and corrects the route, also after Ctrl+C.
func repairRoute(ctx context.Context, fit func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	const lost = "the connection to a database was lost while the route changed, and another command may have worked meanwhile"
	for {
		err := fit(ctx)
		if err == nil {
			return errors.New(lost + ". The route fits the databases again. Look where the module works now, and run the command again if it is the wrong place")
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%s. The route may be wrong, run the command again: %w", lost, err)
		case <-time.After(500 * time.Millisecond): // the other command still works
		}
	}
}

func removeRoute(file string) error {
	if err := os.Remove(file); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func writeRoute(file string, content []byte) error {
	// Written next to it first, so that the gateway never reads half a file.
	unfinished := filepath.Join(filepath.Dir(file), "."+filepath.Base(file)+".unfinished")
	if err := os.WriteFile(unfinished, content, 0o644); err != nil {
		return err
	}
	return os.Rename(unfinished, file)
}
