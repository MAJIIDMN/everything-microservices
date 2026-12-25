package cutover

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/MAJIIDMN/everything-microservices/internal/database"
)

// RetirePayments removes the old tables of payments from the core. Until then a rollback finds its
// place there, and afterwards there is none. So it only looks and tells, unless forGood is set.
//
// It cannot know whether anybody still wants to go back. ADR 0027 says how an operator decides that.
func RetirePayments(ctx context.Context, options Options, forGood bool) error {
	core, service, err := bothSides(ctx, options)
	if err != nil {
		return err
	}
	defer core.close()
	defer service.close()
	retired, err := core.retired(ctx, "payments.payments")
	if err != nil {
		return err
	}
	if retired {
		options.say(isRetired, "payments")
		return nil
	}
	left, err := core.state(ctx)
	if err != nil {
		return err
	}
	works, err := service.state(ctx)
	if err != nil {
		return err
	}
	if left != "away" || works != "here" {
		return fmt.Errorf("nothing has changed: the core says %q and the service says %q. Finish `market cutover payments` first", left, works)
	}
	if err := options.routeIs(route); err != nil {
		return err
	}
	// The service has gone on since the move, so its rows may say more by now. But none may be missing.
	for _, t := range tables[:2] { // the other two only tell which events are done, and the service cleans them up
		old, err := core.checksums(ctx, t, nil)
		if err != nil {
			return err
		}
		now, err := service.checksums(ctx, t, nil)
		if err != nil {
			return err
		}
		missing := 0
		for key := range old {
			if _, ok := now[key]; !ok {
				missing++
			}
		}
		if missing > 0 {
			return fmt.Errorf("nothing has changed: the service lacks %d rows of payments.%s that the core has", missing, t.name)
		}
		options.say("  payments.%-16s %6d rows in the core, all of them are in the service, which has %d", t.name, len(old), len(now))
	}
	if !forGood {
		options.say(onlyLooked, "payments")
		return nil
	}
	if options.After != nil {
		options.After("the service has everything")
	}
	if err := database.Retire(ctx, core.conn, "payments"); err != nil {
		return fmt.Errorf("nothing has changed: %w", err)
	}
	options.say(isRetired, "payments")
	return nil
}

const (
	onlyLooked = "nothing has changed. `market retire %s for good` removes the tables from the core, and there is no way back"
	isRetired  = "done, the core has no tables of %s any more"
)

// RetireRecommendations removes the copy of the core. The service then has the only one, and views
// over catalog and learning can make a new one.
func RetireRecommendations(ctx context.Context, options Options, forGood bool) error {
	core, service, err := bothSides(ctx, options)
	if err != nil {
		return err
	}
	defer core.close()
	defer service.close()
	retired, err := core.retired(ctx, "recommendations.courses")
	if err != nil {
		return err
	}
	if !retired {
		if err := options.Check(ctx); err != nil {
			return fmt.Errorf("nothing has changed, the service is not ready: %w", err)
		}
		var filled bool
		if err := service.conn.QueryRow(ctx, "SELECT EXISTS (SELECT FROM recommendations.filled)").Scan(&filled); err != nil {
			return err
		}
		if !filled {
			return errors.New("nothing has changed: the service has no copy. Run `market cutover recommendations 100` first")
		}
		if err := options.routeIs(fmt.Appendf(nil, shareRoute, 0, 100)); err != nil {
			return err
		}
		if !forGood {
			options.say(onlyLooked, "recommendations")
			return nil
		}
		if err := database.Retire(ctx, core.conn, "recommendations"); err != nil {
			return fmt.Errorf("nothing has changed: %w", err)
		}
	}
	// Also when the tables are gone already: the last command may have died here.
	if err := options.StopKeeping(ctx); err != nil {
		return fmt.Errorf("the tables are gone, but the broker still keeps events for the core, run the command again: %w", err)
	}
	options.say(isRetired, "recommendations")
	return nil
}

func bothSides(ctx context.Context, options Options) (core, service *side, err error) {
	core, err = connect(ctx, "core", options.CoreURL)
	if err != nil {
		return nil, nil, err
	}
	service, err = connect(ctx, "service", options.ServiceURL)
	if err != nil {
		core.close()
		return nil, nil, err
	}
	return core, service, nil
}

// retired tells whether the core has given up a table. A view may have its name now.
func (s *side) retired(ctx context.Context, table string) (retired bool, err error) {
	err = s.conn.QueryRow(ctx, "SELECT NOT EXISTS (SELECT FROM pg_class WHERE oid = to_regclass($1) AND relkind = 'r')", table).Scan(&retired)
	return retired, err
}

func (o Options) say(format string, args ...any) { _, _ = fmt.Fprintf(o.Log, format+"\n", args...) }

// routeIs compares the file of the gateway with what a finished cut-over writes.
func (o Options) routeIs(want []byte) error {
	if o.RouteFile == "" {
		o.say("no route file is set, so make sure that the gateway sends all requests to the service")
		return nil
	}
	if got, err := os.ReadFile(o.RouteFile); err != nil || !bytes.Equal(got, want) {
		return fmt.Errorf("nothing has changed: the gateway does not send all requests to the service, see %s", o.RouteFile)
	}
	return nil
}
