package cutover

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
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

// analyze collects the statistics of a table that was just filled. PostgreSQL chooses its plans by them, and does
// this by itself only once a minute. Until then a query may read the whole table, see docs/adr/0030.
func (s *side) analyze(ctx context.Context, table string) error {
	if _, err := s.conn.Exec(ctx, "ANALYZE "+table); err != nil {
		return fmt.Errorf("the statistics of %s in the %s: %w", table, s.name, err)
	}
	return nil
}

// digest is what sum returns for a table with these checksums, without another look at the table.
func digest(checksums map[string]string) sum {
	all := md5.New()
	for _, key := range slices.Sorted(maps.Keys(checksums)) {
		all.Write([]byte(checksums[key]))
	}
	return sum{int64(len(checksums)), hex.EncodeToString(all.Sum(nil))}
}

// compared is what both sides hold of a table after a copy.
type compared struct {
	name     string
	from, to sum
}

// copy makes the tables of to the same as those of from. It only touches rows that differ. All tables
// of from are read as they were at one moment.
func (m *move) copy(ctx context.Context) (all []compared, err error) {
	err = pgx.BeginTxFunc(ctx, m.from.conn, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(pgx.Tx) error {
		for _, t := range tables {
			from, to, err := m.copyTable(ctx, t)
			if err != nil {
				return fmt.Errorf("copy %s: %w", t.name, err)
			}
			all = append(all, compared{t.name, from, to})
		}
		return nil
	})
	return all, err
}

const batch = 1000 // rows

// shortcut: a checksum of every row is in memory. The operator container has room for about 400,000
// payments. Compare ranges of keys after that.
//
// Payments may stand still meanwhile, so each side reads its rows once, both at the same time. What the
// copy has written is read again, because only that can differ from what was compared.
func (m *move) copyTable(ctx context.Context, t table) (from, to sum, err error) {
	var want, have map[string]string
	var wantErr, haveErr error
	var reads sync.WaitGroup
	reads.Go(func() { want, wantErr = m.from.checksums(ctx, t, nil) })
	reads.Go(func() { have, haveErr = m.to.checksums(ctx, t, nil) })
	reads.Wait()
	if err := errors.Join(wantErr, haveErr); err != nil {
		return from, to, err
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
		return digest(want), digest(have), nil
	}
	err = pgx.BeginFunc(ctx, m.to.conn, func(tx pgx.Tx) error {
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
	if err != nil {
		return from, to, err
	}
	for _, key := range wrong {
		delete(have, key)
	}
	for keys := range slices.Chunk(slices.Concat(wrong, missing), batch) {
		written, err := m.to.checksums(ctx, t, keys)
		if err != nil {
			return from, to, err
		}
		maps.Copy(have, written)
	}
	return digest(want), digest(have), nil
}

// checksums returns one for each row. keys limits them to some rows, nil means all.
func (s *side) checksums(ctx context.Context, t table, keys []string) (map[string]string, error) {
	rows, err := s.conn.Query(ctx, fmt.Sprintf("SELECT %[1]s::text, md5(t::text) FROM payments.%[2]s AS t WHERE $1::text[] IS NULL OR %[1]s = ANY($1::text[]::%[3]s[])",
		t.key, t.name, t.keyType), keys)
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
