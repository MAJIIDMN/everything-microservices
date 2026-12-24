package cutover

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// side is one of the two databases, with the only connection of this command to it.
type side struct {
	name string
	conn *pgx.Conn
}

func connect(ctx context.Context, name, url string) (*side, error) {
	config, err := pgx.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("the database of the %s: %w", name, err)
	}
	config.ConnectTimeout = 5 * time.Second
	// A checksum covers the text of a row. These settings decide how a time looks in it.
	config.RuntimeParams["TimeZone"], config.RuntimeParams["DateStyle"] = "UTC", "ISO"
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("the database of the %s: %w", name, err)
	}
	s := &side{name: name, conn: conn}
	var alone bool
	err = conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", commandLock).Scan(&alone)
	if err == nil && !alone {
		err = errors.New("another cut-over is running")
	}
	if err != nil {
		s.close()
		return nil, fmt.Errorf("the database of the %s: %w", name, err)
	}
	return s, nil
}

// close also gives the lock back.
func (s *side) close() { _ = s.conn.Close(context.Background()) }

func (s *side) state(ctx context.Context) (state string, err error) {
	err = s.conn.QueryRow(ctx, "SELECT state FROM payments.ownership").Scan(&state)
	if err != nil {
		err = fmt.Errorf("the owner in the database of the %s: %w", s.name, err)
	}
	return state, err
}

type table struct{ name, key, keyType string }

var tables = []table{
	{"payments", "id", "uuid"},
	{"provider_events", "provider_event_id", "text"},
	// With the outbox, what was not sent yet leaves from the new place. The broker and the inboxes
	// drop what both places have sent.
	{"outbox", "id", "uuid"},
	// With the inbox, the new place knows what the old one has handled.
	{"inbox", "event_id", "uuid"},
}

type sum struct {
	rows     int64
	checksum string
}

// sum reads a table with its schema. key is what makes a row unique.
func (s *side) sum(ctx context.Context, table, key string) (found sum, err error) {
	err = s.conn.QueryRow(ctx, fmt.Sprintf(`SELECT count(*), md5(coalesce(string_agg(md5(t::text), '' ORDER BY %s::text COLLATE "C"), ''))
		FROM %s AS t`, key, table)).Scan(&found.rows, &found.checksum)
	return found, err
}

// copy makes the tables of to the same as those of from. It only touches rows that differ, so the
// second time is quick. All tables of from are read as they were at one moment.
func (m *move) copy(ctx context.Context) error {
	return pgx.BeginTxFunc(ctx, m.from.conn, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(pgx.Tx) error {
		for _, t := range tables {
			if err := m.copyTable(ctx, t); err != nil {
				return fmt.Errorf("copy %s: %w", t.name, err)
			}
		}
		return nil
	})
}

const batch = 1000 // rows

// shortcut: a checksum of every row is in memory, which is fine for some million payments. Compare
// ranges of keys after that.
func (m *move) copyTable(ctx context.Context, t table) error {
	want, err := m.from.checksums(ctx, t)
	if err != nil {
		return err
	}
	have, err := m.to.checksums(ctx, t)
	if err != nil {
		return err
	}
	var wrong, missing []string
	for key, checksum := range have {
		if want[key] != checksum {
			wrong = append(wrong, key)
		}
	}
	for key, checksum := range want {
		if have[key] != checksum {
			missing = append(missing, key)
		}
	}
	if len(wrong)+len(missing) == 0 {
		return nil
	}
	return pgx.BeginFunc(ctx, m.to.conn, func(tx pgx.Tx) error {
		// The trigger lets nobody else write in a database that is not the owner.
		if _, err := tx.Exec(ctx, "SET LOCAL market.moves_payments = 'yes'"); err != nil {
			return err
		}
		// All old rows go first. A new row of an order could not stand next to its old one.
		for keys := range slices.Chunk(wrong, batch) {
			if _, err := tx.Exec(ctx, fmt.Sprintf("DELETE FROM payments.%s WHERE %s = ANY($1::text[]::%s[])", t.name, t.key, t.keyType), keys); err != nil {
				return err
			}
		}
		for keys := range slices.Chunk(missing, batch) {
			var rows []byte
			err := m.from.conn.QueryRow(ctx, fmt.Sprintf("SELECT coalesce(jsonb_agg(to_jsonb(t)), '[]') FROM payments.%s AS t WHERE %s = ANY($1::text[]::%s[])",
				t.name, t.key, t.keyType), keys).Scan(&rows)
			if err != nil {
				return err
			}
			_, err = tx.Exec(ctx, fmt.Sprintf("INSERT INTO payments.%[1]s SELECT * FROM jsonb_populate_recordset(NULL::payments.%[1]s, $1)", t.name), rows)
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func (s *side) checksums(ctx context.Context, t table) (map[string]string, error) {
	rows, err := s.conn.Query(ctx, fmt.Sprintf("SELECT %s::text, md5(t::text) FROM payments.%s AS t", t.key, t.name))
	if err != nil {
		return nil, err
	}
	found := map[string]string{}
	var key, checksum string
	_, err = pgx.ForEachRow(rows, []any{&key, &checksum}, func() error {
		found[key] = checksum
		return nil
	})
	return found, err
}
