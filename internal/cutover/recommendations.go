package cutover

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/jackc/pgx/v5"
)

// Recommendations sends a share of its requests, in percent, to the recommendations service. The
// other ones stay in the core, and 0 brings all of them back.
//
// This is much simpler than payments. Both places only listen, and each gets all events. So both can
// work at the same time, nobody has to be the owner, and there is nothing to bring back.
//
// Before the first request goes there, the service needs the data that is older than its first
// event. It is copied from the core, together with the list of the events that are in it.
func Recommendations(ctx context.Context, options Options, share int) error {
	if share < 0 || share > 100 {
		return errors.New("the share is a number from 0 to 100")
	}
	if share < 100 {
		if err := coreCanAnswer(ctx, options.CoreURL); err != nil {
			return err
		}
	}
	if share > 0 {
		if err := options.Check(ctx); err != nil {
			return fmt.Errorf("the service is not ready, nothing has changed: %w", err)
		}
		if err := fill(ctx, options); err != nil {
			return fmt.Errorf("nothing has changed: %w", err)
		}
	}
	switch {
	case options.RouteFile == "":
		options.say("no MARKET_RECOMMENDATIONS_GATEWAY_ROUTE, so the routes of the gateway stay as they are")
		return nil
	case share == 0:
		if err := removeRoute(options.RouteFile); err != nil {
			return err
		}
	default:
		if err := writeRoute(options.RouteFile, fmt.Appendf(nil, shareRoute, 100-share, share)); err != nil {
			return err
		}
	}
	options.say("done, the service answers %d %% of the requests", share)
	return nil
}

func coreCanAnswer(ctx context.Context, url string) error {
	core, err := connect(ctx, "core", url)
	if err != nil {
		return err
	}
	defer core.close()
	retired, err := core.retired(ctx, "recommendations.courses")
	if err == nil && retired {
		err = errors.New("nothing has changed: the core has given up its copy, so the service has to answer 100 %")
	}
	return err
}

const shareRoute = `# A cut-over writes this file into the folder of the gateway. It shares the requests for recommendations.
# A request that found nobody is tried again, like in core.yaml, but nobody waits long for recommendations.
http:
  routers:
    recommendations:
      rule: Path(` + "`/v1/recommendations`" + `)
      priority: 10
      service: recommendations-shared
      middlewares: [recommendations-again]
  middlewares:
    recommendations-again:
      retry: { attempts: 20, timeout: 300ms }
  services:
    recommendations-shared:
      weighted:
        services:
          - { name: core, weight: %d }
          - { name: recommendations, weight: %d }
`

var recommendationTables = []table{
	{"courses", "id", ""},
	{"purchases", "(order_id, course_id)", ""},
	{"inbox", "event_id", ""},
}

// fill copies the tables of the core, once. The service handles no event before, so nothing of its
// own can get lost. Afterwards it gets all events that wait at the broker, and the copied inbox
// tells it which of them are in the copy.
func fill(ctx context.Context, options Options) error {
	core, service, err := bothSides(ctx, options)
	if err != nil {
		return err
	}
	defer core.close()
	defer service.close()
	var filled bool
	if err := service.conn.QueryRow(ctx, "SELECT EXISTS (SELECT FROM recommendations.filled)").Scan(&filled); err != nil || filled {
		return err
	}
	snapshot := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	return pgx.BeginTxFunc(ctx, core.conn, snapshot, func(pgx.Tx) error {
		return pgx.BeginFunc(ctx, service.conn, func(tx pgx.Tx) error {
			for _, t := range recommendationTables {
				name := "recommendations." + t.name
				if err := pipe(ctx, core.conn, service.conn, name); err != nil {
					return fmt.Errorf("copy %s: %w", name, err)
				}
				if options.After != nil {
					options.After(name)
				}
				left, err := core.sum(ctx, name, t.key)
				if err != nil {
					return err
				}
				right, err := service.sum(ctx, name, t.key)
				if err != nil {
					return err
				}
				if left != right {
					return fmt.Errorf("%s differs: %d rows with checksum %s in the core, %d rows with checksum %s in the service",
						name, left.rows, left.checksum, right.rows, right.checksum)
				}
				options.say("  %-25s %6d rows, checksum %s", name, left.rows, left.checksum)
			}
			_, err := tx.Exec(ctx, "INSERT INTO recommendations.filled DEFAULT VALUES")
			return err
		})
	})
}

// pipe streams a table, or a view after `market retire`, from one database into the other, without holding it in memory.
func pipe(ctx context.Context, from, to *pgx.Conn, table string) error {
	reader, writer := io.Pipe()
	read := make(chan struct{})
	go func() {
		defer close(read)
		_, err := from.PgConn().CopyTo(ctx, writer, "COPY (SELECT * FROM "+table+") TO STDOUT")
		_ = writer.CloseWithError(err)
	}()
	_, err := to.PgConn().CopyFrom(ctx, reader, "COPY "+table+" FROM STDIN")
	_ = reader.CloseWithError(err) // ends the other side when this one has failed
	<-read                         // the connection is free again
	return err
}
