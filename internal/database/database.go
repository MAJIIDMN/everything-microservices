// Package database holds what all modules need of PostgreSQL: connection pools and the migrations.
package database

import (
	"context"
	"errors"
	"io"
	"net"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgconn/ctxwatch"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Open prepares a pool. It connects on first use, so the application starts without a database.
//
// Every connection takes the role of the module, which may use the tables of that module only.
// Without a module it keeps the user of the URL and sees everything, for tests and reports.
func Open(url, module string, size int32) (*pgxpool.Pool, error) {
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, err
	}
	config.MaxConns = size
	config.ConnConfig.ConnectTimeout = 5 * time.Second
	if module != "" {
		config.ConnConfig.RuntimeParams["role"] = "market_" + module
	}
	// Plan each query for its actual values. A plan for any value could not use the indexes of the
	// course list, because its filters are optional.
	config.ConnConfig.RuntimeParams["plan_cache_mode"] = "force_custom_plan"
	// When a request ends early, pgx would close its connection, and a new one costs more than most
	// queries. So a query gets a moment to end, then PostgreSQL is asked to stop it, and only when
	// nothing helps the connection is lost.
	config.ConnConfig.BuildContextWatcherHandler = func(conn *pgconn.PgConn) ctxwatch.Handler {
		return &pgconn.CancelRequestContextWatcherHandler{Conn: conn, CancelRequestDelay: 100 * time.Millisecond, DeadlineDelay: time.Second}
	}
	config.AfterConnect = func(_ context.Context, conn *pgx.Conn) error {
		// All times are UTC. Without this they come back in the time zone of the machine.
		conn.TypeMap().RegisterType(&pgtype.Type{
			Name:  "timestamptz",
			OID:   pgtype.TimestamptzOID,
			Codec: &pgtype.TimestamptzCodec{ScanLocation: time.UTC},
		})
		return nil
	}
	return pgxpool.NewWithConfig(context.Background(), config)
}

// Unavailable tells whether the database could not be reached or is overloaded. The same request
// may work a moment later.
func Unavailable(err error) bool {
	var connect *pgconn.ConnectError
	var network net.Error
	var pg *pgconn.PgError
	switch {
	case errors.As(err, &connect), errors.As(err, &network):
		return true
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, pgconn.ErrConnClosed):
		return true
	case errors.As(err, &pg):
		// Classes of SQLSTATE: connection, rollback such as a deadlock, insufficient resources,
		// operator intervention.
		class := pg.Code[:2]
		return class == "08" || class == "40" || class == "53" || class == "57"
	}
	return false
}
