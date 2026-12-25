package messaging

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Sent events and the notes of the inboxes are deleted when they are old. An event can come again
// after its note is gone: from the dead letters, or from a backup. Then nobody can tell whether it
// was handled. So a listener refuses every event that is older than its notes are kept.
//
// The order of these three times matters. A listener refuses before the first note goes, also when
// the clocks of two processes differ. And an event leaves the outbox before its notes, because
// `market audit` takes an event without a note for one that is still on its way.
const (
	tooOld    = 90 * 24 * time.Hour // longer than anything in the shop waits for an event
	keepSent  = tooOld + 24*time.Hour
	keepNotes = keepSent + 24*time.Hour

	cleaningPause = 10 * time.Minute
	cleaningBatch = 1000 // rows in one transaction, which takes some milliseconds
)

// ErrTooOld means that nobody can tell any more whether an event was handled.
var ErrTooOld = errors.New("the event is too old to tell whether it was handled")

func (b *Bus) tooOld(event Event) bool { return b.now().Sub(event.OccurredAt) > tooOld }

// DeleteSent deletes old events from the outbox. One that the broker has not got stays, however old.
func (m *Module) DeleteSent(ctx context.Context) error {
	return m.deleteOld(ctx, "outbox", "id", "AND published_at IS NOT NULL", keepSent)
}

// DeleteNotes deletes old notes from the inbox.
func (m *Module) DeleteNotes(ctx context.Context) error {
	return m.deleteOld(ctx, "inbox", "event_id", "", keepNotes)
}

// deleteOld goes along the primary key: the id of an event begins with its time. It locks only rows
// that nobody else needs, and skips those that another process is deleting.
func (m *Module) deleteOld(ctx context.Context, table, id, condition string, keep time.Duration) error {
	if here, err := m.here(ctx); err != nil || !here {
		return err
	}
	sql := fmt.Sprintf(`DELETE FROM %[1]s.%[2]s WHERE %[3]s IN (
		SELECT %[3]s FROM %[1]s.%[2]s WHERE %[3]s < $1 %[4]s ORDER BY %[3]s LIMIT $2 FOR UPDATE SKIP LOCKED)`, m.Name, table, id, condition)
	for started := time.Now(); time.Since(started) < 10*time.Second; { // the next round goes on
		tag, err := m.DB.Exec(ctx, sql, firstID(m.Now().Add(-keep)), cleaningBatch)
		if err != nil && m.gone(ctx) {
			return nil
		}
		if err != nil || tag.RowsAffected() < cleaningBatch {
			return err
		}
	}
	return nil
}

// firstID is smaller than every id that NewID made at that time or later.
func firstID(at time.Time) (id uuid.UUID) {
	binary.BigEndian.PutUint64(id[:8], uint64(at.UnixMilli())<<16)
	return id
}
