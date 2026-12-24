// Package contracttest compares answers of a server with an OpenAPI document, for tests.
package contracttest

import (
	"bytes"
	"fmt"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"

	"github.com/goccy/go-yaml"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// Contract checks answers against an OpenAPI 3.1 document. The schemas of OpenAPI 3.1 are plain
// JSON Schema 2020-12, so a JSON Schema library is all it takes.
type Contract struct {
	document   map[string]any
	compiler   *jsonschema.Compiler
	Operations map[string]map[string]any // "GET /v1/cart" -> operation

	mu   sync.Mutex
	seen map[string]bool // "GET /v1/cart 200", for the answers that were checked
}

const contractURL = "openapi.json"

// MustLoad panics when the document is broken.
func MustLoad(source []byte) *Contract {
	c, err := load(source)
	if err != nil {
		panic(err)
	}
	return c
}

func load(source []byte) (*Contract, error) {
	asJSON, err := yaml.YAMLToJSON(source)
	if err != nil {
		return nil, err
	}
	parsed, err := jsonschema.UnmarshalJSON(bytes.NewReader(asJSON))
	if err != nil {
		return nil, err
	}
	refuseUnknownFields(parsed)
	c := &Contract{
		document:   parsed.(map[string]any),
		compiler:   jsonschema.NewCompiler(),
		Operations: map[string]map[string]any{},
		seen:       map[string]bool{},
	}
	c.compiler.DefaultDraft(jsonschema.Draft2020)
	c.compiler.AssertFormat()
	if err := c.compiler.AddResource(contractURL, parsed); err != nil {
		return nil, err
	}
	for path, item := range c.document["paths"].(map[string]any) {
		for method, operation := range item.(map[string]any) {
			c.Operations[strings.ToUpper(method)+" "+path] = operation.(map[string]any)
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
func (c *Contract) operation(method, path string) string {
	segments := strings.Split(path, "/")
	found := ""
	for name := range c.Operations {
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

// Check compares an answer with what the contract promises for the operation.
func (c *Contract) Check(method, path string, answer *httptest.ResponseRecorder) error {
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

	responses := c.Operations[operation]["responses"].(map[string]any)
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

func (c *Contract) validate(schemaURL string, body []byte) error {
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

// Seen tells whether an answer with this status was checked, for example "GET /v1/cart 200".
func (c *Contract) Seen(answer string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.seen[answer]
}
