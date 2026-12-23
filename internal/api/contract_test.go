package api_test

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"maps"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/MAJIIDMN/everything-microservices/contracts"
	"github.com/MAJIIDMN/everything-microservices/internal/api"
)

// contract checks answers against an OpenAPI 3.1 document. The schemas of OpenAPI 3.1 are plain
// JSON Schema 2020-12, so a JSON Schema library is all it takes.
type contract struct {
	document   map[string]any
	compiler   *jsonschema.Compiler
	operations map[string]map[string]any // "GET /v1/cart" -> operation

	mu   sync.Mutex
	seen map[string]bool // "GET /v1/cart 200", for the answers that were checked
}

const contractURL = "openapi.json"

// served is the contract of the application under test.
var served = mustLoad(contracts.OpenAPI)

func mustLoad(source []byte) *contract {
	c, err := loadContract(source)
	if err != nil {
		panic(err)
	}
	return c
}

func loadContract(source []byte) (*contract, error) {
	asJSON, err := yaml.YAMLToJSON(source)
	if err != nil {
		return nil, err
	}
	parsed, err := jsonschema.UnmarshalJSON(bytes.NewReader(asJSON))
	if err != nil {
		return nil, err
	}
	refuseUnknownFields(parsed)
	c := &contract{
		document:   parsed.(map[string]any),
		compiler:   jsonschema.NewCompiler(),
		operations: map[string]map[string]any{},
		seen:       map[string]bool{},
	}
	c.compiler.DefaultDraft(jsonschema.Draft2020)
	c.compiler.AssertFormat()
	if err := c.compiler.AddResource(contractURL, parsed); err != nil {
		return nil, err
	}
	for path, item := range c.document["paths"].(map[string]any) {
		for method, operation := range item.(map[string]any) {
			c.operations[strings.ToUpper(method)+" "+path] = operation.(map[string]any)
		}
	}
	return c, nil
}

// refuseUnknownFields closes every object schema. A client ignores fields it does not know, but
// here an answer with an extra field means that the code and the contract differ.
func refuseUnknownFields(node any) {
	switch node := node.(type) {
	case map[string]any:
		if _, isObject := node["properties"].(map[string]any); isObject && node["type"] == "object" {
			node["additionalProperties"] = false
		}
		for _, child := range node {
			refuseUnknownFields(child)
		}
	case []any:
		for _, child := range node {
			refuseUnknownFields(child)
		}
	}
}

// operation finds the operation of a request, for example "GET /v1/orders/{order_id}", or "".
func (c *contract) operation(method, path string) string {
	segments := strings.Split(path, "/")
	found := ""
	for name := range c.operations {
		operationMethod, template, _ := strings.Cut(name, " ")
		parts := strings.Split(template, "/")
		if operationMethod != method || len(parts) != len(segments) {
			continue
		}
		matches := true
		for i, part := range parts {
			matches = matches && (strings.HasPrefix(part, "{") || part == segments[i])
		}
		if matches {
			found = name
		}
	}
	return found
}

// check compares an answer with what the contract promises for the operation.
func (c *contract) check(method, path string, answer *httptest.ResponseRecorder) error {
	const problem = contractURL + "#/components/schemas/Problem"
	status := strconv.Itoa(answer.Code)
	operation := c.operation(method, path)
	if operation == "" {
		if answer.Code != 404 && answer.Code != 405 {
			return fmt.Errorf("%s %s is not in the contract, but answered %s", method, path, status)
		}
		return c.validate(problem, answer.Body.Bytes())
	}
	c.mu.Lock()
	c.seen[operation+" "+status] = true
	c.mu.Unlock()

	responses := c.operations[operation]["responses"].(map[string]any)
	documented, ok := responses[status].(map[string]any)
	if !ok {
		if answer.Code == 503 { // allowed everywhere by API_CONTRACT.md
			return c.validate(problem, answer.Body.Bytes())
		}
		return fmt.Errorf("%s: status %s is not in the contract: %s", operation, status, answer.Body)
	}
	where := fmt.Sprintf("%s#/paths/%s/responses/%s", contractURL, pointer(operation), status)
	if ref, ok := documented["$ref"].(string); ok {
		where = contractURL + ref
		documented = c.document["components"].(map[string]any)["responses"].(map[string]any)[ref[strings.LastIndex(ref, "/")+1:]].(map[string]any)
	}
	content, hasBody := documented["content"].(map[string]any)
	if !hasBody {
		if answer.Body.Len() > 0 {
			return fmt.Errorf("%s: %s has no body in the contract: %s", operation, status, answer.Body)
		}
		return nil
	}
	mediaType := answer.Header().Get("Content-Type")
	if _, ok := content[mediaType]; !ok {
		return fmt.Errorf("%s: %s with content type %q", operation, status, mediaType)
	}
	where += "/content/" + strings.ReplaceAll(mediaType, "/", "~1") + "/schema"
	if err := c.validate(where, answer.Body.Bytes()); err != nil {
		return fmt.Errorf("%s: %s: %w: %s", operation, status, err, answer.Body)
	}
	return nil
}

// pointer turns "GET /v1/cart" into "~1v1~1cart/get", as part of a JSON pointer in a URL.
func pointer(operation string) string {
	method, path, _ := strings.Cut(operation, " ")
	path = strings.NewReplacer("/", "~1", "{", "%7B", "}", "%7D").Replace(path)
	return path + "/" + strings.ToLower(method)
}

func (c *contract) validate(schemaURL string, body []byte) error {
	c.mu.Lock() // the compiler keeps what it compiled and is not safe for parallel use
	schema, err := c.compiler.Compile(schemaURL)
	c.mu.Unlock()
	if err != nil {
		return err
	}
	value, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		return err
	}
	return schema.Validate(value)
}

// notBuiltYet lists the operations of later features. A test fails when one of them exists.
var notBuiltYet = []string{
	"POST /v1/auth/register", "POST /v1/auth/login", "POST /v1/auth/refresh", "POST /v1/auth/logout", "GET /v1/me",
	"GET /v1/categories", "GET /v1/courses", "GET /v1/courses/{slug}",
	"GET /v1/instructor/courses", "POST /v1/instructor/courses", "GET /v1/instructor/courses/{course_id}",
	"PUT /v1/instructor/courses/{course_id}", "POST /v1/instructor/courses/{course_id}/publish",
	"POST /v1/instructor/courses/{course_id}/withdraw",
	"GET /v1/cart", "PUT /v1/cart/items/{course_id}", "DELETE /v1/cart/items/{course_id}",
	"GET /v1/orders", "POST /v1/orders", "GET /v1/orders/{order_id}",
	"POST /v1/orders/{order_id}/payment", "POST /v1/payments/webhook",
	"POST /v1/orders/{order_id}/cancel", "POST /v1/orders/{order_id}/refund",
	"GET /v1/courses/{course_id}/reviews", "POST /v1/courses/{course_id}/reviews", "GET /v1/library",
	"GET /v1/library/{course_id}", "PUT /v1/library/{course_id}/lessons/{lesson_id}/completion",
	"DELETE /v1/library/{course_id}/lessons/{lesson_id}/completion",
	"GET /v1/recommendations",
}

func TestTheRoutesAreTheOperationsOfTheContract(t *testing.T) {
	const contractItself = "GET /openapi.yaml"
	want := []string{contractItself}
	for operation := range served.operations {
		if !slices.Contains(notBuiltYet, operation) {
			want = append(want, operation)
		}
	}
	got := (&api.API{}).Patterns()
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("routes\n%s\ncontract\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestTheContractIsServedAsItIs(t *testing.T) {
	recorder := httptest.NewRecorder()
	offline(t).ServeHTTP(recorder, httptest.NewRequest("GET", "/openapi.yaml", nil))
	if !bytes.Equal(recorder.Body.Bytes(), contracts.OpenAPI) {
		t.Error("the served document differs from contracts/openapi.yaml")
	}
}

// The next two tests prove that the check notices a difference.

func answerWith(status int, body string) *httptest.ResponseRecorder {
	answer := httptest.NewRecorder()
	answer.Header().Set("Content-Type", "application/json")
	answer.WriteHeader(status)
	answer.Body.WriteString(body)
	return answer
}

func TestARenamedFieldIsReported(t *testing.T) {
	const cart = `{"items": [], "total": {"amount_minor": 1000, "currency": "USD"}}`
	if err := served.check("GET", "/v1/cart", answerWith(200, cart)); err != nil {
		t.Errorf("a correct answer is refused: %v", err)
	}
	renamed := mustLoad(bytes.ReplaceAll(contracts.OpenAPI, []byte("amount_minor"), []byte("amount")))
	err := renamed.check("GET", "/v1/cart", answerWith(200, cart))
	if err == nil || !strings.Contains(err.Error(), "amount") {
		t.Errorf("the renamed field was not reported: %v", err)
	}
}

func TestOtherDifferencesAreReported(t *testing.T) {
	for name, body := range map[string]string{
		"extra field": `{"items": [], "total": {"amount_minor": 1, "currency": "USD"}, "extra": 1}`,
		"null list":   `{"items": null, "total": {"amount_minor": 1, "currency": "USD"}}`,
		"below 0":     `{"items": [], "total": {"amount_minor": -1, "currency": "USD"}}`,
		"pattern":     `{"items": [], "total": {"amount_minor": 1, "currency": "usd"}}`,
	} {
		if err := served.check("GET", "/v1/cart", answerWith(200, body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := served.check("GET", "/v1/cart", answerWith(201, `{}`)); err == nil {
		t.Error("an undocumented status was accepted")
	}
	const order = `{"id": "x", "status": "paid", "lines": [], "total": {"amount_minor": 1, "currency": "USD"},
		"payment": null, "created_at": "yesterday", "expires_at": null, "refundable_until": null}`
	err := served.check("GET", "/v1/orders/1", answerWith(200, order))
	if err == nil || !strings.Contains(err.Error(), "uuid") || !strings.Contains(err.Error(), "date-time") {
		t.Errorf("formats are not checked: %v", err)
	}
}

// uncheckedAnswers returns the operations whose success no test has seen. It only means
// something after all tests ran.
func uncheckedAnswers() error {
	if databaseURL == "" || flag.Lookup("test.run").Value.String() != "" {
		return nil
	}
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(served.operations)) {
		if slices.Contains(notBuiltYet, name) {
			continue
		}
		for status := range served.operations[name]["responses"].(map[string]any) {
			if strings.HasPrefix(status, "2") && !served.seen[name+" "+status] {
				errs = append(errs, fmt.Errorf("no test checked %s %s against the contract", name, status))
			}
		}
	}
	return errors.Join(errs...)
}
