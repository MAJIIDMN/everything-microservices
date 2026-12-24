package app_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/google/uuid"

	"github.com/MAJIIDMN/everything-microservices/contracts"
	"github.com/MAJIIDMN/everything-microservices/internal/auth"
	"github.com/MAJIIDMN/everything-microservices/internal/fakepay"
)

// This file sends requests that it derives from the schemas of the contract: valid ones, and
// ones with a single mistake. The application has no database here. So 503 means that a request
// passed the checks of the input, and 422 that it did not.

// mistake is a request that differs from a valid one in one field.
type mistake struct {
	what  string
	field string // as the answer should name it
	value any    // the whole body, or the value of a parameter
}

func TestEveryRequestIsCheckedAsTheContractSays(t *testing.T) {
	var document map[string]any
	if err := yaml.Unmarshal(contracts.OpenAPI, &document); err != nil {
		t.Fatal(err)
	}
	document = resolve(document, document).(map[string]any)
	token, err := auth.Tokens{Secret: []byte(tokenSecret), Now: time.Now}.Issue(
		auth.Identity{UserID: uuid.New(), Role: "instructor", Name: "Grace"})
	if err != nil {
		t.Fatal(err)
	}
	c := offlineClient(t)
	c.token = token

	for _, name := range slices.Sorted(maps.Keys(served.Operations)) {
		method, path, _ := strings.Cut(name, " ")
		operation := document["paths"].(map[string]any)[path].(map[string]any)[strings.ToLower(method)].(map[string]any)
		t.Run(operation["operationId"].(string), func(t *testing.T) {
			c.t = t
			request := newValidRequest(method, path, operation)
			if answer := request.send(c); answer.Code == 422 {
				t.Fatalf("a valid request is refused: %s", answer.Body)
			}
			for _, parameter := range request.parameters {
				valid := request.values[parameter.name]
				for _, m := range invalidParameter(parameter) {
					request.values[parameter.name] = m.value
					wantRefused(t, m, request.send(c))
				}
				request.values[parameter.name] = valid
			}
			if request.schema == nil {
				return
			}
			for _, body := range validBodies(request.schema) {
				if answer := request.with(body).send(c); answer.Code == 422 {
					t.Errorf("a valid body is refused: %s", answer.Body)
				}
			}
			for _, m := range invalidBodies(request.schema, "") {
				wantRefused(t, m, request.with(m.value).send(c))
			}
		})
	}
}

func wantRefused(t *testing.T, m mistake, answer response) {
	t.Helper()
	if answer.Code != 422 {
		t.Errorf("%s %s: got %d", m.field, m.what, answer.Code)
		return
	}
	for _, found := range answer.JSON["errors"].([]any) {
		if found.(map[string]any)["field"] == m.field {
			return
		}
	}
	t.Errorf("%s %s: the answer names another field: %s", m.field, m.what, answer.Body)
}

// resolve replaces every "$ref" by what it refers to.
func resolve(node any, document map[string]any) any {
	switch node := node.(type) {
	case map[string]any:
		if ref, ok := node["$ref"].(string); ok {
			var target any = document
			for part := range strings.SplitSeq(strings.TrimPrefix(ref, "#/"), "/") {
				target = target.(map[string]any)[part]
			}
			return resolve(target, document)
		}
		resolved := map[string]any{}
		for key, value := range node {
			resolved[key] = resolve(value, document)
		}
		return resolved
	case []any:
		resolved := make([]any, len(node))
		for i, value := range node {
			resolved[i] = resolve(value, document)
		}
		return resolved
	}
	return node
}

type parameter struct {
	name, in string
	required bool
	schema   map[string]any
}

type request struct {
	method, path string
	parameters   []parameter
	values       map[string]any
	schema       map[string]any // of the body, or nil
	body         any
}

func newValidRequest(method, path string, operation map[string]any) request {
	r := request{method: method, path: path, values: map[string]any{}}
	parameters, _ := operation["parameters"].([]any)
	for _, item := range parameters {
		item := item.(map[string]any)
		p := parameter{name: item["name"].(string), in: item["in"].(string), schema: item["schema"].(map[string]any)}
		p.required, _ = item["required"].(bool)
		r.parameters = append(r.parameters, p)
		if p.required {
			r.values[p.name] = example(p.schema)
		}
	}
	if body, ok := operation["requestBody"].(map[string]any); ok {
		r.schema = body["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)
		r.body = example(r.schema)
	}
	return r
}

func (r request) with(body any) request {
	r.body = body
	return r
}

func (r request) send(c *client) response {
	target, query, headers := r.path, url.Values{}, []string{}
	signed := map[string]string{}
	if r.path == webhookPath { // it only looks at a body with a valid signature
		body, _ := json.Marshal(r.body)
		now := strconv.FormatInt(time.Now().Unix(), 10)
		r.body = body
		signed["X-Provider-Timestamp"], signed["X-Provider-Signature"] = now, fakepay.Sign(webhookSecret, now, body)
	}
	for _, p := range r.parameters {
		value, ok := r.values[p.name]
		if !ok || value == nil {
			continue
		}
		switch text := fmt.Sprint(value); p.in {
		case "path":
			target = strings.ReplaceAll(target, "{"+p.name+"}", url.PathEscape(text))
		case "query":
			query.Set(p.name, text)
		case "header":
			if value == example(p.schema) && signed[p.name] != "" {
				text = signed[p.name]
			}
			headers = append(headers, p.name, text)
		}
	}
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	return c.do(r.method, target, r.body, headers...)
}

// number reads a limit of a schema. The YAML library returns different types of numbers.
func number(schema map[string]any, key string) (int, bool) {
	value, ok := schema[key]
	if !ok {
		return 0, false
	}
	var n int
	_, err := fmt.Sscan(fmt.Sprint(value), &n)
	return n, err == nil
}

// example returns a small valid value.
func example(schema map[string]any) any {
	if options, ok := schema["enum"].([]any); ok {
		return options[0]
	}
	if options, ok := schema["anyOf"].([]any); ok {
		return example(options[0].(map[string]any))
	}
	switch schema["type"] {
	case "string":
		switch {
		case schema["format"] == "email":
			return "ada@example.com"
		case schema["format"] == "uuid":
			return "0193f0c2-7c1e-7b7e-9a57-0f7f6b1f2a11"
		case schema["format"] == "date-time":
			return "2027-01-05T10:15:30Z"
		case schema["pattern"] != nil:
			return "USD" // the only pattern in the contract
		}
		shortest, _ := number(schema, "minLength")
		return strings.Repeat("a", max(1, shortest))
	case "integer":
		smallest, _ := number(schema, "minimum")
		return smallest
	case "array":
		return []any{example(schema["items"].(map[string]any))}
	case "object":
		object := map[string]any{}
		for name, property := range schema["properties"].(map[string]any) {
			object[name] = example(property.(map[string]any))
		}
		return object
	}
	panic(fmt.Sprintf("no example for %v", schema))
}

func required(schema map[string]any) []any {
	names, _ := schema["required"].([]any)
	return names
}

// validBodies returns one body with only the required fields, and one with every field at its limit.
func validBodies(schema map[string]any) []any {
	smallest := example(schema).(map[string]any)
	for name := range smallest {
		if !slices.Contains(required(schema), any(name)) {
			delete(smallest, name)
		}
	}
	return []any{smallest, atLimit(schema)}
}

func atLimit(schema map[string]any) any {
	switch schema["type"] {
	case "string":
		if longest, ok := number(schema, "maxLength"); ok && schema["format"] == nil {
			return strings.Repeat("é", longest)
		}
	case "integer":
		if largest, ok := number(schema, "maximum"); ok {
			return largest
		}
	case "object":
		object := map[string]any{}
		for name, property := range schema["properties"].(map[string]any) {
			object[name] = atLimit(property.(map[string]any))
		}
		return object
	}
	return example(schema)
}

// invalidValues returns wrong values for a schema that is not an object.
func invalidValues(schema map[string]any) map[string]any {
	wrong := map[string]any{"null": nil, "object": map[string]any{}}
	if options, ok := schema["anyOf"].([]any); ok { // here always "something or null"
		wrong = invalidValues(options[0].(map[string]any))
		delete(wrong, "null")
		return wrong
	}
	if schema["enum"] != nil {
		wrong["other value"] = "other"
		return wrong
	}
	switch schema["type"] {
	case "string":
		wrong["number"] = 5
		if format := schema["format"]; format != nil || schema["pattern"] != nil {
			wrong["format"] = "x"
			if format == "uuid" {
				wrong["uuid in brackets"] = "{0193f0c2-7c1e-7b7e-9a57-0f7f6b1f2a11}"
			}
		}
		if shortest, ok := number(schema, "minLength"); ok {
			wrong["too short"] = strings.Repeat("a", shortest-1)
		}
		if longest, ok := number(schema, "maxLength"); ok {
			wrong["too long"] = strings.Repeat("a", longest+1)
		}
	case "integer":
		wrong["text"] = "5"
		wrong["fraction"] = json.RawMessage("1.0")
		wrong["exponent"] = json.RawMessage("1e1")
		if smallest, ok := number(schema, "minimum"); ok {
			wrong["too small"] = smallest - 1
			wrong["far too small"] = json.RawMessage("-1" + strings.Repeat("0", 30))
		}
		if largest, ok := number(schema, "maximum"); ok {
			wrong["too large"] = largest + 1
			wrong["far too large"] = json.RawMessage("1" + strings.Repeat("0", 30))
		}
	case "array":
		wrong["text"] = "x"
		if longest, ok := number(schema, "maxItems"); ok {
			items := make([]any, longest+1)
			for i := range items {
				items[i] = example(schema["items"].(map[string]any))
			}
			wrong["too long"] = items
		}
	}
	return wrong
}

// invalidBodies returns bodies with one mistake, in the object itself or further inside.
func invalidBodies(schema map[string]any, path string) []mistake {
	var mistakes []mistake
	add := func(what, name string, change func(body map[string]any)) {
		body := example(schema).(map[string]any)
		change(body)
		mistakes = append(mistakes, mistake{what: what, field: path + name, value: body})
	}
	if schema["additionalProperties"] == false {
		add("unknown", "surprise", func(body map[string]any) { body["surprise"] = 1 })
	}
	for name, property := range schema["properties"].(map[string]any) {
		property := property.(map[string]any)
		if slices.Contains(required(schema), any(name)) {
			add("missing", name, func(body map[string]any) { delete(body, name) })
		}
		// inner returns the mistakes inside of an object, wrapped again by the caller.
		switch {
		case property["type"] == "object":
			for _, inner := range invalidBodies(property, path+name+".") {
				mistakes = append(mistakes, wrap(schema, name, inner, func(v any) any { return v }))
			}
			add("null", name, func(body map[string]any) { body[name] = nil })
			add("text", name, func(body map[string]any) { body[name] = "x" })
			continue
		case property["type"] == "array":
			for _, inner := range invalidBodies(property["items"].(map[string]any), path+name+".0.") {
				mistakes = append(mistakes, wrap(schema, name, inner, func(v any) any { return []any{v} }))
			}
		}
		for what, value := range invalidValues(property) {
			add(what, name, func(body map[string]any) { body[name] = value })
		}
	}
	return mistakes
}

func wrap(schema map[string]any, name string, inner mistake, around func(any) any) mistake {
	body := example(schema).(map[string]any)
	body[name] = around(inner.value)
	return mistake{what: inner.what, field: inner.field, value: body}
}

// invalidParameter returns wrong texts for a parameter. A value of nil leaves it out.
func invalidParameter(p parameter) []mistake {
	texts := map[string]any{}
	for what, value := range invalidValues(p.schema) {
		switch value := value.(type) {
		case nil, map[string]any:
		case json.RawMessage:
			texts[what] = string(value)
		default:
			// "5" is a valid text and a valid number in a URL.
			if fmt.Sprint(value) != "5" {
				texts[what] = value
			}
		}
	}
	if p.schema["type"] == "string" && p.schema["enum"] == nil && p.in != "header" {
		texts["NUL"] = "a\x00b"
		texts["not UTF-8"] = "a\xffb"
	}
	if p.schema["type"] == "integer" {
		texts["not a number"] = "x"
	}
	var mistakes []mistake
	for what, value := range texts {
		if value == "" && p.in == "path" {
			continue // another route
		}
		mistakes = append(mistakes, mistake{what: what, field: p.name, value: value})
	}
	if p.required && p.in != "path" {
		mistakes = append(mistakes, mistake{what: "missing", field: p.name})
	}
	return mistakes
}
