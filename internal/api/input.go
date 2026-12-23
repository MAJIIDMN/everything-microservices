package api

import (
	"encoding/json"
	"errors"
	"io"
	"maps"
	"math"
	"net/http"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/MAJIIDMN/everything-microservices/internal/problem"
)

// smallBody is the largest request body in bytes, except where a handler allows more.
const smallBody = 64 << 10

// input is a JSON object from a request. A handler takes the fields out one by one. Mistakes
// are collected, so that check can report all of them at once.
//
// Decoding into a struct would be shorter, but encoding/json stops at the first mistake, takes
// null for a missing value and does not say which field was missing.
type input struct {
	values   map[string]json.RawMessage
	path     string // "" or for example "lessons.0."
	mistakes []problem.Field
}

// readBody reads the JSON object in the body of a request.
func readBody(w http.ResponseWriter, r *http.Request, limit int64) (*input, error) {
	content, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return nil, invalid("", "too_large")
	}
	if err != nil || !utf8.Valid(content) || !json.Valid(content) {
		return nil, invalid("", "invalid_json")
	}
	in := &input{}
	if err := json.Unmarshal(content, &in.values); err != nil || in.values == nil {
		return nil, invalid("", "invalid_format")
	}
	return in, nil
}

func invalid(field, code string) error {
	return problem.Invalid(problem.Field{Field: field, Code: code})
}

func (in *input) mistake(name, code string) {
	in.mistakes = append(in.mistakes, problem.Field{Field: in.path + name, Code: code})
}

// check returns the collected mistakes. A field that nobody took out is one too.
func (in *input) check() error {
	for _, name := range slices.Sorted(maps.Keys(in.values)) {
		in.mistake(name, "unknown_field")
	}
	if len(in.mistakes) > 0 {
		return problem.Invalid(in.mistakes...)
	}
	return nil
}

// take removes a required field and returns its JSON.
func (in *input) take(name string) (json.RawMessage, bool) {
	value, ok := in.values[name]
	if !ok {
		in.mistake(name, "required")
	}
	delete(in.values, name)
	return value, ok
}

// string takes a string and checks its length in characters.
func (in *input) string(name string, shortest, longest int) (string, bool) {
	value, ok := in.take(name)
	if !ok {
		return "", false
	}
	var text string
	// The first character matters: null would become "" without an error.
	if value[0] != '"' || json.Unmarshal(value, &text) != nil {
		in.mistake(name, "invalid_format")
		return "", false
	}
	switch length := utf8.RuneCountInString(text); {
	case length < shortest:
		in.mistake(name, "too_short")
	case length > longest:
		in.mistake(name, "too_long")
	default:
		return text, true
	}
	return "", false
}

// text takes a string that will be stored. PostgreSQL cannot store a NUL character.
func (in *input) text(name string, shortest, longest int) string {
	text, _ := in.string(name, shortest, longest)
	if strings.ContainsRune(text, 0) {
		in.mistake(name, "invalid_format")
	}
	return text
}

// secret takes a string that is never stored as it is, so every character is fine.
func (in *input) secret(name string, shortest, longest int) string {
	text, _ := in.string(name, shortest, longest)
	return text
}

// email takes an address and returns it in lower case.
func (in *input) email(name string) string {
	text, ok := in.string(name, 0, 254)
	if ok && !isEmail(text) {
		in.mistake(name, "invalid_format")
	}
	return strings.ToLower(text)
}

// isEmail accepts a plain ASCII address with a domain name that has a dot.
func isEmail(text string) bool {
	parsed, err := mail.ParseAddress(text)
	if err != nil || parsed.Address != text { // "Ada <ada@example.com>" is an address too
		return false
	}
	for _, char := range text {
		if char <= ' ' || char > '~' {
			return false
		}
	}
	_, domain, _ := strings.Cut(text, "@")
	return strings.Contains(domain, ".") && !strings.ContainsAny(domain, "[@")
}

func (in *input) oneOf(name string, allowed ...string) string {
	value, ok := in.take(name)
	if !ok {
		return ""
	}
	var text string
	if json.Unmarshal(value, &text) != nil || !slices.Contains(allowed, text) {
		in.mistake(name, "not_allowed")
	}
	return text
}

// parseInteger returns the number, or the code of the mistake. A number that does not fit into
// 64 bits becomes the nearest one that does, because the contract sets no limit for some fields.
func parseInteger(text string, smallest, largest int64) (int64, string) {
	number, err := strconv.ParseInt(text, 10, 64)
	switch {
	case err != nil && !errors.Is(err, strconv.ErrRange):
		return 0, "invalid_format"
	case number < smallest:
		return 0, "too_small"
	case number > largest:
		return 0, "too_large"
	}
	return number, ""
}

const noLimit = math.MaxInt64
