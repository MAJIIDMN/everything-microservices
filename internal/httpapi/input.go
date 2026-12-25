package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/mail"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/internal/money"
	"github.com/MAJIIDMN/everything-microservices/internal/problem"
)

// SmallBody is the largest request body in bytes, except where a handler allows more.
const SmallBody = 64 << 10

// Input is a JSON object from a request, or an object inside of it. A handler takes the fields
// out one by one. Mistakes are collected, so that Check can report all of them at once.
//
// Decoding into a struct would be shorter, but encoding/json stops at the first mistake, takes
// null for a missing value and does not say which field was missing.
type Input struct {
	values   map[string]json.RawMessage
	path     string           // "" or for example "lessons.0."
	mistakes *[]problem.Field // of the whole request
	inner    []*Input
}

// ReadBody reads the JSON object in the body of a request.
func ReadBody(w http.ResponseWriter, r *http.Request, limit int64) (*Input, error) {
	content, err := ReadContent(w, r, limit)
	if err != nil {
		return nil, err
	}
	return ParseBody(content)
}

func ReadContent(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, error) {
	content, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return nil, Invalid("", "too_large")
	}
	if err != nil {
		return nil, Invalid("", "invalid_json") // the client stopped in the middle of the body
	}
	return content, nil
}

func ParseBody(content []byte) (*Input, error) {
	if !utf8.Valid(content) || !json.Valid(content) {
		return nil, Invalid("", "invalid_json")
	}
	in := &Input{mistakes: &[]problem.Field{}}
	if err := json.Unmarshal(content, &in.values); err != nil || in.values == nil {
		return nil, Invalid("", "invalid_format")
	}
	return in, nil
}

func Invalid(field, code string) error {
	return problem.Invalid(problem.Field{Field: field, Code: code})
}

// The answer to a mistake leaves after the handler, so no Gate limits how many of them wait in memory for
// a slow reader. These two keep it small. A course with nothing right in it has fewer mistakes.
const (
	mostMistakes = 500
	longestName  = 64 // in bytes, of a field that we do not know
)

func (in *Input) mistake(name, code string) {
	if len(*in.mistakes) == mostMistakes {
		return
	}
	*in.mistakes = append(*in.mistakes, problem.Field{Field: in.path + name, Code: code})
}

// Check returns the collected mistakes. A field that nobody took out is one too.
func (in *Input) Check() error {
	in.reportUnknown()
	if len(*in.mistakes) > 0 {
		return problem.Invalid(*in.mistakes...)
	}
	return nil
}

// IgnoreOthers accepts the fields that are left. The contract refuses unknown fields almost
// everywhere, so that a typing error does not stay unnoticed.
func (in *Input) IgnoreOthers() { clear(in.values) }

func (in *Input) reportUnknown() {
	for _, name := range slices.Sorted(maps.Keys(in.values)) {
		if len(name) > longestName {
			name = strings.ToValidUTF8(name[:longestName], "") + "…"
		}
		in.mistake(name, "unknown_field")
	}
	for _, inner := range in.inner {
		inner.reportUnknown()
	}
}

// take removes a required field and returns its JSON.
func (in *Input) take(name string) (json.RawMessage, bool) {
	value, ok := in.values[name]
	if !ok {
		in.mistake(name, "required")
	}
	delete(in.values, name)
	return value, ok
}

// string takes a string and checks its length in characters.
func (in *Input) string(name string, shortest, longest int) (string, bool) {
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

// Text takes a string that will be stored. PostgreSQL cannot store a NUL character.
func (in *Input) Text(name string, shortest, longest int) string {
	text, _ := in.string(name, shortest, longest)
	if strings.ContainsRune(text, 0) {
		in.mistake(name, "invalid_format")
	}
	return text
}

// OptionalText takes a string that may be missing or null.
func (in *Input) OptionalText(name string) *string {
	if value, ok := in.values[name]; !ok || string(value) == "null" {
		delete(in.values, name)
		return nil
	}
	text := in.Text(name, 0, NoLimit)
	return &text
}

func (in *Input) Time(name string) time.Time {
	text, ok := in.string(name, 0, NoLimit)
	at, err := time.Parse(time.RFC3339, text)
	if ok && err != nil {
		in.mistake(name, "invalid_format")
	}
	return at
}

// Secret takes a string that is never stored as it is, so every character is fine.
func (in *Input) Secret(name string, shortest, longest int) string {
	text, _ := in.string(name, shortest, longest)
	return text
}

// Email takes an address and returns it in lower case.
func (in *Input) Email(name string) string {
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

func (in *Input) OneOf(name string, allowed ...string) string {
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

// Integer takes a whole number. 1.0 and "1" are none.
func (in *Input) Integer(name string, smallest, largest int64) int64 {
	value, ok := in.take(name)
	if !ok {
		return 0
	}
	number, code := ParseInteger(string(value), smallest, largest)
	if code != "" {
		in.mistake(name, code)
	}
	return number
}

// ID takes an id.
func (in *Input) ID(name string) uuid.UUID {
	text, ok := in.string(name, 0, NoLimit)
	id, err := ParseID(text)
	if ok && err != nil {
		in.mistake(name, "invalid_format")
	}
	return id
}

// IDs takes a list of ids.
func (in *Input) IDs(name string, longest int) []uuid.UUID {
	value, ok := in.take(name)
	if !ok {
		return nil
	}
	var texts []string
	if json.Unmarshal(value, &texts) != nil || texts == nil || len(texts) > longest {
		in.mistake(name, "invalid_format")
		return nil
	}
	ids := make([]uuid.UUID, len(texts))
	for i, text := range texts {
		id, err := ParseID(text)
		if err != nil {
			in.mistake(fmt.Sprintf("%s.%d", name, i), "invalid_format")
		}
		ids[i] = id
	}
	return ids
}

// OptionalID takes an id. It returns nil when there is none, but null is a mistake.
func (in *Input) OptionalID(name string) *uuid.UUID {
	if _, ok := in.values[name]; !ok {
		return nil
	}
	id := in.ID(name)
	return &id
}

func (in *Input) List(name string, longest int) []*Input {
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
	var objects []*Input
	for i, item := range items {
		if object, ok := in.object(fmt.Sprintf("%s.%d", name, i), item); ok {
			objects = append(objects, object)
		}
	}
	return objects
}

func (in *Input) object(name string, value json.RawMessage) (*Input, bool) {
	object := &Input{path: in.path + name + ".", mistakes: in.mistakes}
	if json.Unmarshal(value, &object.values) != nil || object.values == nil {
		in.mistake(name, "invalid_format")
		return nil, false
	}
	in.inner = append(in.inner, object)
	return object, true
}

// ParseID reads the usual form of a UUID. uuid.Parse alone also accepts others, and it ignores
// the first and the last character of a text with 38.
func ParseID(text string) (uuid.UUID, error) {
	if len(text) != 36 {
		return uuid.UUID{}, errors.New("not a UUID")
	}
	return uuid.Parse(text)
}

func RequiredHeader(r *http.Request, name string) (string, error) {
	value := r.Header.Get(name)
	if value == "" {
		return "", Invalid(name, "required")
	}
	return value, nil
}

// PathID reads an id from the path of a request.
func PathID(r *http.Request, name string) (uuid.UUID, error) {
	id, err := ParseID(r.PathValue(name))
	if err != nil {
		return id, Invalid(name, "invalid_format")
	}
	return id, nil
}

// ParseInteger returns the number, or the code of the mistake. A number that does not fit into
// 64 bits becomes the nearest one that does, because the contract sets no limit for some fields.
func ParseInteger(text string, smallest, largest int64) (int64, string) {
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

const NoLimit = math.MaxInt64

var currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)

// Money takes an amount. Unlike other objects it may have more fields than the contract names.
func (in *Input) Money(name string) money.Money {
	value, ok := in.take(name)
	if !ok {
		return money.Money{}
	}
	object, ok := in.object(name, value)
	if !ok {
		return money.Money{}
	}
	amount := money.Money{AmountMinor: object.Integer("amount_minor", 0, NoLimit)}
	if text, ok := object.string("currency", 0, NoLimit); ok {
		if !currencyCode.MatchString(text) {
			object.mistake("currency", "invalid_format")
		}
		amount.Currency = text
	}
	object.IgnoreOthers()
	return amount
}
