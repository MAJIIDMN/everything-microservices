package httpapi

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/page"
	"github.com/MAJIIDMN/everything-microservices/internal/problem"
)

// Query reads the parameters after the "?" of a URL. Its methods return nil for a parameter that
// is not there, and collect mistakes for Check.
type Query struct {
	values   url.Values
	mistakes []problem.Field
}

func ReadQuery(r *http.Request) (*Query, error) {
	// r.URL.Query() would leave out what it cannot read. That hides a mistake of the client.
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, Invalid("", "invalid_format")
	}
	return &Query{values: values}, nil
}

func (q *Query) mistake(name, code string) {
	q.mistakes = append(q.mistakes, problem.Field{Field: name, Code: code})
}

func (q *Query) Check() error {
	if len(q.mistakes) > 0 {
		return problem.Invalid(q.mistakes...)
	}
	return nil
}

func (q *Query) Text(name string, shortest, longest int) *string {
	if !q.values.Has(name) {
		return nil
	}
	value := q.values.Get(name)
	switch length := utf8.RuneCountInString(value); {
	case !IsText(value):
		q.mistake(name, "invalid_format")
	case length < shortest:
		q.mistake(name, "too_short")
	case length > longest:
		q.mistake(name, "too_long")
	}
	return &value
}

func (q *Query) OneOf(name string, allowed ...string) *string {
	if !q.values.Has(name) {
		return nil
	}
	value := q.values.Get(name)
	if !slices.Contains(allowed, value) {
		q.mistake(name, "not_allowed")
	}
	return &value
}

func (q *Query) Integer(name string, smallest, largest int64) *int64 {
	if !q.values.Has(name) {
		return nil
	}
	number, code := ParseInteger(q.values.Get(name), smallest, largest)
	if code != "" {
		q.mistake(name, code)
	}
	return &number
}

func (q *Query) ID(name string) *uuid.UUID {
	if !q.values.Has(name) {
		return nil
	}
	id, err := ParseID(q.values.Get(name))
	if err != nil {
		q.mistake(name, "invalid_format")
	}
	return &id
}

// Page reads what all lists have in common.
func (q *Query) Page() page.Query {
	query := page.Query{Cursor: q.Text("cursor", 0, NoLimit), Limit: 20}
	if limit := q.Integer("limit", 1, 50); limit != nil {
		query.Limit = int(*limit)
	}
	return query
}

// IsText tells whether PostgreSQL can store the text.
func IsText(text string) bool {
	return utf8.ValidString(text) && !strings.ContainsRune(text, 0)
}
