package page

import (
	"testing"

	"github.com/google/uuid"
)

// A client can send anything as a cursor. What is accepted has to be safe to hand to PostgreSQL.
func FuzzCursor(f *testing.F) {
	id := uuid.MustParse("01890000-0000-7000-8000-000000000000")
	for _, value := range []string{"", "4900", "4.5", "2026-01-01T00:00:00Z", "NaN", "1e999", "-1"} {
		f.Add(EncodeCursor("newest", value, id))
	}
	f.Add("")
	f.Add("bnVsbA") // null
	f.Fuzz(func(t *testing.T, cursor string) {
		place, err := DecodeCursor(&cursor, "newest")
		if (place == nil) == (err == nil) {
			t.Fatalf("place %v and error %v", place, err)
		}
		if err != nil {
			return
		}
		again := EncodeCursor("newest", place.value, place.ID)
		same, err := DecodeCursor(&again, "newest")
		if err != nil || *same != *place {
			t.Errorf("%v comes back as %v, %v", place, same, err)
		}
		if _, err := DecodeCursor(&cursor, "id"); err == nil {
			t.Error("the cursor of one order is good for another one")
		}
		if number, err := place.Float(5); err == nil && !(*number >= 0 && *number <= 5) {
			t.Errorf("%v is no rating", *number)
		}
		if moment, err := place.Time(); err == nil && (moment.Year() < 0 || moment.Year() > 9999) {
			t.Errorf("PostgreSQL has no %v", moment)
		}
		_, _ = place.Price()
	})
}
