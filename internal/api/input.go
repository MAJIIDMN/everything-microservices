package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/problem"
)

// smallBody is the largest request body in bytes, except where a handler allows more.
const smallBody = 64 << 10

// input is a JSON object from a request, or an object inside of it. A handler takes the fields
// out one by one. Mistakes are collected, so that check can report all of them at once.
//
// Decoding into a struct would be shorter, but encoding/json stops at the first mistake, takes
// null for a missing value and does not say which field was missing.
type input struct {
	values   map[string]json.RawMessage
	path     string           // "" or for example "lessons.0."
	mistakes *[]problem.Field // of the whole request
	inner    []*input
}

// readBody reads the JSON object in the body of a request.
func readBody(w http.ResponseWriter, r *http.Request, limit int64) (*input, error) {
	content, err := readContent(w, r, limit)
	if err != nil {
		return nil, err
	}
	return parseBody(content)
}

func readContent(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, error) {
	content, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return nil, invalid("", "too_large")
	}
	if err != nil {
		return nil, invalid("", "invalid_json") // the client stopped in the middle of the body
	}
	return content, nil
}

func parseBody(content []byte) (*input, error) {
	if !utf8.Valid(content) || !json.Valid(content) {
		return nil, invalid("", "invalid_json")
	}
	in := &input{mistakes: &[]problem.Field{}}
	if err := json.Unmarshal(content, &in.values); err != nil || in.values == nil {
		return nil, invalid("", "invalid_format")
	}
	return in, nil
}

func invalid(field, code string) error {
	return problem.Invalid(problem.Field{Field: field, Code: code})
}

func (in *input) mistake(name, code string) {
	*in.mistakes = append(*in.mistakes, problem.Field{Field: in.path + name, Code: code})
}

// check returns the collected mistakes. A field that nobody took out is one too.
func (in *input) check() error {
	in.reportUnknown()
	if len(*in.mistakes) > 0 {
		return problem.Invalid(*in.mistakes...)
	}
	return nil
}

// ignoreOthers accepts the fields that are left. The contract refuses unknown fields almost
// everywhere, so that a typing error does not stay unnoticed.
func (in *input) ignoreOthers() { clear(in.values) }

func (in *input) reportUnknown() {
	for _, name := range slices.Sorted(maps.Keys(in.values)) {
		in.mistake(name, "unknown_field")
	}
	for _, inner := range in.inner {
		inner.reportUnknown()
	}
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

// optionalText takes a string that may be missing or null.
func (in *input) optionalText(name string) *string {
	if value, ok := in.values[name]; !ok || string(value) == "null" {
		delete(in.values, name)
		return nil
	}
	text := in.text(name, 0, noLimit)
	return &text
}

func (in *input) time(name string) time.Time {
	text, ok := in.string(name, 0, noLimit)
	at, err := time.Parse(time.RFC3339, text)
	if ok && err != nil {
		in.mistake(name, "invalid_format")
	}
	return at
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

// integer takes a whole number. 1.0 and "1" are none.
func (in *input) integer(name string, smallest, largest int64) int64 {
	value, ok := in.take(name)
	if !ok {
		return 0
	}
	number, code := parseInteger(string(value), smallest, largest)
	if code != "" {
		in.mistake(name, code)
	}
	return number
}

// optionalID takes an id. It returns nil when there is none, but null is a mistake.
func (in *input) optionalID(name string) *uuid.UUID {
	if _, ok := in.values[name]; !ok {
		return nil
	}
	text, ok := in.string(name, 0, noLimit)
	id, err := parseID(text)
	if ok && err != nil {
		in.mistake(name, "invalid_format")
	}
	return &id
}

func (in *input) list(name string, longest int) []*input {
	value, ok := in.take(name)
	if !ok {
		return nil
	}
	var items []json.RawMessage
	if json.Unmarshal(value, &items) != nil || items == nil {
		in.mistake(name, "invalid_format")
		return nil
	}
	if len(items) > longest {
		in.mistake(name, "too_long")
		return nil
	}
	var objects []*input
	for i, item := range items {
		if object, ok := in.object(fmt.Sprintf("%s.%d", name, i), item); ok {
			objects = append(objects, object)
		}
	}
	return objects
}

func (in *input) object(name string, value json.RawMessage) (*input, bool) {
	object := &input{path: in.path + name + ".", mistakes: in.mistakes}
	if json.Unmarshal(value, &object.values) != nil || object.values == nil {
		in.mistake(name, "invalid_format")
		return nil, false
	}
	in.inner = append(in.inner, object)
	return object, true
}

// parseID reads the usual form of a UUID. uuid.Parse alone also accepts others, and it ignores
// the first and the last character of a text with 38.
func parseID(text string) (uuid.UUID, error) {
	if len(text) != 36 {
		return uuid.UUID{}, errors.New("not a UUID")
	}
	return uuid.Parse(text)
}

func requiredHeader(r *http.Request, name string) (string, error) {
	value := r.Header.Get(name)
	if value == "" {
		return "", invalid(name, "required")
	}
	return value, nil
}

// pathID reads an id from the path of a request.
func pathID(r *http.Request, name string) (uuid.UUID, error) {
	id, err := parseID(r.PathValue(name))
	if err != nil {
		return id, invalid(name, "invalid_format")
	}
	return id, nil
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
