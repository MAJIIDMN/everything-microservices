package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"path"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/MAJIIDMN/everything-microservices/contracts"
	"github.com/MAJIIDMN/everything-microservices/internal/app"
	"github.com/MAJIIDMN/everything-microservices/internal/messaging"
)

// eventSchemas checks what the modules send and what they expect against contracts/events/.
type eventSchemas struct {
	byName map[string]*jsonschema.Schema // "OrderPaid.v1"

	mu   sync.Mutex
	seen map[string]bool // what tests have sent
}

var events = mustLoadEvents()

func mustLoadEvents() *eventSchemas {
	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	compiler.AssertFormat()
	names, err := fs.Glob(contracts.Events, "events/*.json")
	if err != nil {
		panic(err)
	}
	for _, name := range names {
		content, _ := contracts.Events.ReadFile(name)
		parsed, err := jsonschema.UnmarshalJSON(bytes.NewReader(content))
		if err != nil {
			panic(name + ": " + err.Error())
		}
		if err := compiler.AddResource(path.Base(name), parsed); err != nil {
			panic(err)
		}
	}
	loaded := &eventSchemas{byName: map[string]*jsonschema.Schema{}, seen: map[string]bool{}}
	for _, name := range names {
		if file := path.Base(name); file != "envelope.json" {
			loaded.byName[strings.TrimSuffix(file, ".json")] = compiler.MustCompile(file)
		}
	}
	return loaded
}

func (s *eventSchemas) check(payload []byte) error {
	var event messaging.Event
	if err := json.Unmarshal(payload, &event); err != nil {
		return err
	}
	name := fmt.Sprintf("%s.v%d", event.Type, event.Version)
	schema := s.byName[name]
	if schema == nil {
		return fmt.Errorf("%s has no schema", name)
	}
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(payload))
	if err != nil {
		return err
	}
	if err := schema.Validate(value); err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, payload)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seen[name] = true
	return nil
}

// checkEvents looks at every event that a test has caused.
func (s *shop) checkEvents() {
	s.t.Helper()
	var payloads [][]byte
	for _, table := range []string{"catalog.outbox", "ordering.outbox", "payments.outbox", "learning.outbox"} {
		rows, err := s.dbOf(table).Query(context.Background(), "SELECT payload FROM "+table)
		if err != nil {
			s.t.Fatal(err)
		}
		found, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
		if err != nil {
			s.t.Fatal(err)
		}
		payloads = append(payloads, found...)
	}
	for _, payload := range payloads {
		if err := events.check(payload); err != nil {
			s.t.Error(err)
		}
	}
}

// unsentEvents returns the types of events that no test has caused. It only means something
// after all tests ran.
func unsentEvents() error {
	if !hasDatabase || flag.Lookup("test.run").Value.String() != "" {
		return nil
	}
	var errs []error
	for name := range events.byName {
		if !events.seen[name] {
			errs = append(errs, fmt.Errorf("no test has sent %s", name))
		}
	}
	return errors.Join(errs...)
}

// example returns the data of the example in a schema.
func (s *eventSchemas) example(t *testing.T, name string) map[string]any {
	t.Helper()
	schema := s.byName[name]
	if schema == nil || len(schema.Examples) == 0 {
		t.Fatalf("%s has no schema with an example", name)
	}
	if err := schema.Validate(schema.Examples[0]); err != nil {
		t.Errorf("%s: its own example is wrong: %v", name, err)
	}
	return schema.Examples[0].(map[string]any)["data"].(map[string]any)
}

// A listener has its own idea of an event. Each field of it must be in the schema, with the same
// type. The example goes through the type of the listener and has to come out unchanged.
func TestListenersReadWhatTheSchemasPromise(t *testing.T) {
	application, err := app.New(app.Options{DatabaseURL: "postgres://nobody@127.0.0.1:1/none", PoolSize: 1, BrokerURL: "nats://127.0.0.1:1", Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()
	heard := map[string]bool{}
	for _, subscription := range application.Bus.Subscriptions() {
		name := subscription.EventType + ".v1"
		heard[name] = true
		sent := events.example(t, name)
		for _, difference := range misread(t, subscription.Data, sent) {
			t.Errorf("%s in %s: %s", name, subscription.Consumer, difference)
		}
	}
	var ignored []string
	for name := range events.byName {
		events.example(t, name)
		if !heard[name] {
			ignored = append(ignored, name)
		}
	}
	slices.Sort(ignored)
	equal(t, ignored, []string{"OrderCancelled.v1", "OrderPlaced.v1"})
}

// misread sends data through the type of target and returns what changes.
func misread(t *testing.T, target reflect.Type, sent map[string]any) []string {
	t.Helper()
	content, err := json.Marshal(sent)
	if err != nil {
		t.Fatal(err)
	}
	read := reflect.New(target).Interface()
	if err := json.Unmarshal(content, read); err != nil {
		return []string{err.Error()}
	}
	again, err := json.Marshal(read)
	if err != nil {
		t.Fatal(err)
	}
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(again))
	if err != nil {
		t.Fatal(err)
	}
	var differences []string
	for field, got := range value.(map[string]any) {
		if want, ok := sent[field]; !ok || !reflect.DeepEqual(got, want) {
			differences = append(differences, fmt.Sprintf("%s is %v, the schema has %v", field, got, want))
		}
	}
	return differences
}

// These prove that the checks notice a difference.
func TestADifferentEventIsReported(t *testing.T) {
	sent := events.example(t, "OrderPaid.v1")
	type renamed struct {
		Order string `json:"order"`
	}
	type otherType struct {
		CourseIDs string `json:"course_ids"`
	}
	for _, wrong := range []any{renamed{}, otherType{}} {
		if len(misread(t, reflect.TypeOf(wrong), sent)) == 0 {
			t.Errorf("%T was accepted", wrong)
		}
	}
	good := `{"id": "0193f0c2-7c1e-7b7e-9a57-0f7f6b1f2a11", "type": "OrderCancelled", "version": 1, "occurred_at": "2027-01-05T10:15:30Z",
		"source": "ordering", "subject": "order:0193f0c2-6a10-7d52-8f1e-2a9d3c4b5e6f", "data": {"order_id": "0193f0c2-6a10-7d52-8f1e-2a9d3c4b5e6f", "reason": "expired"}}`
	if err := (&eventSchemas{byName: events.byName, seen: map[string]bool{}}).check([]byte(good)); err != nil {
		t.Errorf("a correct event is refused: %v", err)
	}
	for name, change := range map[string][2]string{
		"unknown type":   {`"OrderCancelled"`, `"OrderLost"`},
		"next version":   {`"version": 1`, `"version": 2`},
		"other source":   {`"ordering"`, `"payments"`},
		"unknown reason": {`"expired"`, `"bored"`},
		"extra field":    {`"reason"`, `"extra": 1, "reason"`},
		"no uuid":        {`"order_id": "0193`, `"order_id": "x193`},
		"no date":        {`2027-01-05T`, `yesterday`},
	} {
		if err := events.check([]byte(strings.Replace(good, change[0], change[1], 1))); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
