package service

import (
	"encoding/base64"
	"encoding/json"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/problem"
)

// Page is one part of a list. NextCursor leads to the next part and is nil at the end.
type Page[Item any] struct {
	Items      []Item  `json:"items"`
	NextCursor *string `json:"next_cursor"`
}

// PageQuery asks for a part of a list. Cursor is nil for the first one.
type PageQuery struct {
	Cursor *string
	Limit  int
}

// rows is how many rows a query has to fetch: one more than the page holds. The extra one only
// tells that there is a next page.
func (q PageQuery) rows() int32 { return int32(q.Limit) + 1 }

// newPage cuts the extra row off. show makes an item from a row, cursor marks the place of a row.
func newPage[Row, Item any](q PageQuery, rows []Row, show func(Row) Item, cursor func(Row) string) Page[Item] {
	page := Page[Item]{Items: []Item{}}
	if len(rows) > q.Limit {
		rows = rows[:q.Limit]
		next := cursor(rows[q.Limit-1])
		page.NextCursor = &next
	}
	for _, row := range rows {
		page.Items = append(page.Items, show(row))
	}
	return page
}

// place is where a page starts: after the row with this sort value and id. A cursor is a place
// as text, together with the name of the order that it belongs to.
type place struct {
	value string
	id    uuid.UUID
}

func encodeCursor(order, value string, id uuid.UUID) string {
	text, _ := json.Marshal([]string{order, value, id.String()}) // strings always work
	return base64.RawURLEncoding.EncodeToString(text)
}

// decodeCursor returns nil without a cursor. A client can send anything here.
func decodeCursor(cursor *string, order string) (*place, error) {
	if cursor == nil {
		return nil, nil
	}
	text, err := base64.RawURLEncoding.DecodeString(*cursor)
	if err != nil {
		return nil, errCursor
	}
	var parts []string
	if json.Unmarshal(text, &parts) != nil || len(parts) != 3 || parts[0] != order {
		return nil, errCursor
	}
	id, err := uuid.Parse(parts[2])
	if err != nil {
		return nil, errCursor
	}
	return &place{value: parts[1], id: id}, nil
}

var errCursor = problem.Invalid(problem.Field{Field: "cursor", Code: "invalid_format"})

// The methods below read the sort value of a place. They return nil when there is no place, which
// means the first page.

func (p *place) time() (*time.Time, error) {
	if p == nil {
		return nil, nil
	}
	value, err := time.Parse(time.RFC3339Nano, p.value)
	if err != nil {
		return nil, errCursor
	}
	return &value, nil
}

// float reads a number from 0 to largest.
func (p *place) float(largest float64) (*float64, error) {
	if p == nil {
		return nil, nil
	}
	value, err := strconv.ParseFloat(p.value, 64)
	if err != nil || !(value >= 0 && value <= largest) { // written like this, it refuses NaN too
		return nil, errCursor
	}
	return &value, nil
}

func (p *place) price() (*int32, error) {
	if p == nil {
		return nil, nil
	}
	value, err := strconv.ParseInt(p.value, 10, 32)
	if err != nil {
		return nil, errCursor
	}
	price := int32(value)
	return &price, nil
}

// formatFloat writes as many digits as it takes to read the same number back.
func formatFloat(value float64) string { return strconv.FormatFloat(value, 'g', -1, 64) }

// Many lists are in the order of their ids: a UUIDv7 sorts by the time it was made.

func idCursor(id uuid.UUID) string { return encodeCursor("id", "", id) }

// beforeID returns the id of the last row of the page before, or nil for the first page.
func (q PageQuery) beforeID() (*uuid.UUID, error) {
	last, err := decodeCursor(q.Cursor, "id")
	if last == nil || err != nil {
		return nil, err
	}
	return &last.id, nil
}
