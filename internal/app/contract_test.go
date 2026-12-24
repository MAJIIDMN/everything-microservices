package app_test

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"maps"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/MAJIIDMN/everything-microservices/contracts"
	"github.com/MAJIIDMN/everything-microservices/internal/app"
	"github.com/MAJIIDMN/everything-microservices/internal/contracttest"
)

// served is the contract of the application under test.
var served = contracttest.MustLoad(contracts.OpenAPI)

func TestTheRoutesAreTheOperationsOfTheContract(t *testing.T) {
	const contractItself = "GET /openapi.yaml"
	want := []string{contractItself}
	for operation := range served.Operations {
		want = append(want, operation)
	}
	got := (&app.App{}).Patterns()
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("routes\n%s\ncontract\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestProtectedOperationsRefuseGuests(t *testing.T) {
	c, protected := offlineClient(t), 0
	for name, operation := range served.Operations {
		if _, public := operation["security"]; public { // an empty list, or the refresh cookie
			continue
		}
		protected++
		method, path, _ := strings.Cut(name, " ")
		path = strings.NewReplacer("{", "", "}", "").Replace(path) // even the id does not matter
		c.do(method, path, nil).wantProblem(401, "unauthenticated")
	}
	equal(t, protected, 21)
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
	if err := served.Check("GET", "/v1/cart", answerWith(200, cart)); err != nil {
		t.Errorf("a correct answer is refused: %v", err)
	}
	renamed := contracttest.MustLoad(bytes.ReplaceAll(contracts.OpenAPI, []byte("amount_minor"), []byte("amount")))
	err := renamed.Check("GET", "/v1/cart", answerWith(200, cart))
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
		if err := served.Check("GET", "/v1/cart", answerWith(200, body)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := served.Check("GET", "/v1/cart", answerWith(201, `{}`)); err == nil {
		t.Error("an undocumented status was accepted")
	}
	const order = `{"id": "x", "status": "paid", "lines": [], "total": {"amount_minor": 1, "currency": "USD"},
		"payment": null, "created_at": "yesterday", "expires_at": null, "refundable_until": null}`
	err := served.Check("GET", "/v1/orders/1", answerWith(200, order))
	if err == nil || !strings.Contains(err.Error(), "uuid") || !strings.Contains(err.Error(), "date-time") {
		t.Errorf("formats are not checked: %v", err)
	}
}

// uncheckedAnswers returns the operations whose success no test has seen. It only means
// something after all tests ran.
func uncheckedAnswers() error {
	if !hasDatabase || flag.Lookup("test.run").Value.String() != "" {
		return nil
	}
	var errs []error
	for _, contract := range []*contracttest.Contract{served, internalContract} {
		for _, name := range slices.Sorted(maps.Keys(contract.Operations)) {
			for status := range contract.Operations[name]["responses"].(map[string]any) {
				if strings.HasPrefix(status, "2") && !contract.Seen(name+" "+status) {
					errs = append(errs, fmt.Errorf("no test checked %s %s against the contract", name, status))
				}
			}
		}
	}
	return errors.Join(errs...)
}
