package api

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/problem"
	"github.com/MAJIIDMN/everything-microservices/internal/service"
)

// query reads the parameters after the "?" of a URL. Its methods return nil for a parameter that
// is not there, and collect mistakes for check.
type query struct {
	values   url.Values
	mistakes []problem.Field
}

func readQuery(r *http.Request) (*query, error) {
	// r.URL.Query() would leave out what it cannot read. That hides a mistake of the client.
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, invalid("", "invalid_format")
	}
	return &query{values: values}, nil
}

func (q *query) mistake(name, code string) {
	q.mistakes = append(q.mistakes, problem.Field{Field: name, Code: code})
}

func (q *query) check() error {
	if len(q.mistakes) > 0 {
		return problem.Invalid(q.mistakes...)
	}
	return nil
}

func (q *query) text(name string, shortest, longest int) *string {
	if !q.values.Has(name) {
		return nil
	}
	value := q.values.Get(name)
	switch length := utf8.RuneCountInString(value); {
	case !isText(value):
		q.mistake(name, "invalid_format")
	case length < shortest:
		q.mistake(name, "too_short")
	case length > longest:
		q.mistake(name, "too_long")
	}
	return &value
}

func (q *query) oneOf(name string, allowed ...string) *string {
	if !q.values.Has(name) {
		return nil
	}
	value := q.values.Get(name)
	if !slices.Contains(allowed, value) {
		q.mistake(name, "not_allowed")
	}
	return &value
}

func (q *query) integer(name string, smallest, largest int64) *int64 {
	if !q.values.Has(name) {
		return nil
	}
	number, code := parseInteger(q.values.Get(name), smallest, largest)
	if code != "" {
		q.mistake(name, code)
	}
	return &number
}

func (q *query) id(name string) *uuid.UUID {
	if !q.values.Has(name) {
		return nil
	}
	id, err := uuid.Parse(q.values.Get(name))
	if err != nil {
		q.mistake(name, "invalid_format")
	}
	return &id
}

// page reads what all lists have in common.
func (q *query) page() service.PageQuery {
	page := service.PageQuery{Cursor: q.text("cursor", 0, noLimit), Limit: 20}
	if limit := q.integer("limit", 1, 50); limit != nil {
		page.Limit = int(*limit)
	}
	return page
}

// isText tells whether PostgreSQL can store the text.
func isText(text string) bool {
	return utf8.ValidString(text) && !strings.ContainsRune(text, 0)
}
