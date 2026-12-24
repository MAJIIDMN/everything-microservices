// Package stage3 checks what only the running stage 3 can show: the gateway, the networks, the rights
// at the broker, and a service that is away. `make test-stage3` starts one.
package stage3

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
)

// gateway returns the address of the running stage, or skips the test.
func gateway(t *testing.T) string {
	t.Helper()
	if os.Getenv("COMPOSE_FILE") == "" {
		t.Skip("needs a running stage 3, see `make test-stage3`")
	}
	return os.Getenv("BASE_URL")
}

func compose(t *testing.T, args ...string) string {
	t.Helper()
	command := exec.Command("docker", append([]string{"compose"}, args...)...)
	var problems strings.Builder
	command.Stderr = &problems
	output, err := command.Output()
	if err != nil {
		t.Fatalf("docker compose %v: %v\n%s", args, err, problems.String())
	}
	return string(output)
}

// ask sends a request as a client from outside. headers are pairs of a name and a value.
func ask(t *testing.T, method, url, body string, headers ...string) (status int, answer map[string]any) {
	t.Helper()
	request, err := http.NewRequest(method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	for i := 0; i < len(headers); i += 2 {
		request.Header.Set(headers[i], headers[i+1])
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	content, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal(content, &answer) // not everything is JSON
	return response.StatusCode, answer
}

func TestOnlyTheGatewayIsPublished(t *testing.T) {
	gateway(t)
	published := map[string]bool{}
	for line := range strings.Lines(compose(t, "ps", "--format", "json")) {
		var container struct {
			Service    string
			Publishers []struct {
				URL           string
				PublishedPort int
			}
		}
		if err := json.Unmarshal([]byte(line), &container); err != nil {
			t.Fatal(err)
		}
		for _, port := range container.Publishers {
			if port.PublishedPort == 0 {
				continue
			}
			published[container.Service] = true
			if port.URL != "127.0.0.1" {
				t.Errorf("%s listens on %s", container.Service, port.URL)
			}
		}
	}
	// fakepay plays the outside world, and the other two are for whoever looks after the shop.
	if fmt.Sprint(published) != "map[fakepay:true gateway:true jaeger:true prometheus:true]" {
		t.Errorf("published are %v", published)
	}
}

func TestInternalCallsAreNotReachableFromOutside(t *testing.T) {
	base := gateway(t)
	for _, path := range []string{"/internal/v1/payments", "/internal/v1/payments/known", "/v1/payments/../../internal/v1/payments", "/v1/payments/%2e%2e/%2e%2e/internal/v1/payments"} {
		request, err := http.NewRequest("POST", base, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		request.URL.Opaque = path // sent as it is, without cleaning it first
		response, err := http.DefaultTransport.RoundTrip(request)
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		if response.StatusCode < 300 || response.StatusCode == 401 || response.StatusCode == 422 {
			t.Errorf("%s answers %d", path, response.StatusCode)
		}
	}
}

// Five wrong passwords per account and address. A client that invents an address does not get more,
// and somebody else at another address still gets their own five.
func TestNobodyForgesTheirAddress(t *testing.T) {
	base := gateway(t)
	guess := fmt.Sprintf(`{"email": "%s@example.com", "password": "a wrong password"}`, uuid.NewString())
	for try := 1; try <= 6; try++ {
		forged := fmt.Sprintf("203.0.113.%d", try)
		status, _ := ask(t, "POST", base+"/v1/auth/login", guess, "X-Forwarded-For", forged, "X-Real-Ip", forged, "Forwarded", "for="+forged)
		if want := map[bool]int{true: 401, false: 429}[try <= 5]; status != want {
			t.Errorf("try %d answers %d, want %d", try, status, want)
		}
	}
	// From another container: through the gateway, and past it with a header that only the gateway may send.
	fromInside := func(url, address string) string {
		return compose(t, "exec", "-T", "payments", "sh", "-c", fmt.Sprintf(
			`wget -qO- -S --header 'Content-Type: application/json' --header 'X-Forwarded-For: %s' --post-data '%s' %s 2>&1 | grep -o 'HTTP/1.1 [0-9]*' || true`,
			address, guess, url+"/v1/auth/login"))
	}
	if got := fromInside("http://gateway:8080", os.Getenv("STAGE3_SUBNET")+".1"); !strings.Contains(got, " 401") {
		t.Errorf("another client is blocked as well: %q", got)
	}
	for try := 2; try <= 6; try++ { // the first one was above
		got := fromInside("http://core:8080", fmt.Sprintf("203.0.113.%d", try))
		if want := map[bool]string{true: " 401", false: " 429"}[try <= 5]; !strings.Contains(got, want) {
			t.Errorf("try %d past the gateway answers %q, want%s", try, got, want)
		}
	}
}

// A service that is broken into cannot pretend that somebody has paid for an order, and it cannot take
// events away from others.
func TestAServiceSendsOnlyItsOwnEvents(t *testing.T) {
	gateway(t)
	others := []string{"market.ordering.OrderPaid.v1", "market.learning.EnrolmentGranted.v1", "market-dead.learning",
		"$JS.API.CONSUMER.MSG.NEXT.market.learning", "$JS.API.CONSUMER.DELETE.market.learning",
		"$JS.API.STREAM.CREATE.market", "$JS.API.STREAM.UPDATE.market", "$JS.API.STREAM.UPDATE.market-dead",
		"$JS.API.STREAM.DELETE.market-dead", "$JS.API.STREAM.PURGE.market-dead", "$JS.API.STREAM.MSG.DELETE.market-dead"}
	t.Run("payments", func(t *testing.T) { refusesToSend(t, "payments", others) })
	t.Run("recommendations", func(t *testing.T) {
		refusesToSend(t, "recommendations", append(others, "market.payments.PaymentCaptured.v1", "market.catalog.CourseUpdated.v1",
			"market-dead.payments", "$JS.API.CONSUMER.MSG.NEXT.market.recommendations",
			"$JS.API.STREAM.CREATE.other", "$JS.API.STREAM.DELETE.market", "$JS.API.STREAM.MSG.GET.market"))
	})
}

// refusesToSend tries to send to these subjects with the password of a service.
func refusesToSend(t *testing.T, service string, subjects []string) {
	t.Helper()
	address := strings.TrimSpace(compose(t, "exec", "-T", "nats", "hostname", "-i"))
	password := ""
	secrets, err := os.ReadFile(os.Getenv("COMPOSE_ENV_FILES"))
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(secrets)) {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), "NATS_"+strings.ToUpper(service)+"_PASSWORD="); ok {
			password = value
		}
	}
	refused := make(chan error, 20)
	conn, err := nats.Connect("nats://"+address+":4222", nats.UserInfo(service, password), nats.Timeout(5*time.Second),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) { refused <- err }))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for _, subject := range subjects {
		if err := conn.Publish(subject, []byte("{}")); err != nil {
			t.Fatal(err)
		}
		if err := conn.FlushWithContext(ctx); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-refused:
			if !strings.Contains(strings.ToLower(err.Error()), "permissions violation") {
				t.Errorf("%s: %v", subject, err)
			}
		case <-time.After(2 * time.Second):
			t.Errorf("%s may send to %s", service, subject)
		}
	}
	if _, err := nats.Connect("nats://"+address+":4222", nats.Timeout(5*time.Second)); err == nil {
		t.Error("the broker lets anybody in")
	}
}

// A program reaches its own database and no other one, not even when it knows the address.
func TestNoServiceReachesAnotherDatabase(t *testing.T) {
	gateway(t)
	reaches := func(program, host string) bool {
		answer := compose(t, "exec", "-T", program, "sh", "-c", "nc -z -w 1 "+host+" 5432 && echo yes || echo no")
		return strings.TrimSpace(answer) == "yes"
	}
	databases := map[string]string{"core": "core-db", "payments": "payments-db", "recommendations": "recommendations-db"}
	for program, own := range databases {
		for _, database := range databases {
			address := strings.TrimSpace(compose(t, "exec", "-T", database, "hostname", "-i"))
			if got := reaches(program, address); got != (database == own) {
				t.Errorf("%s reaches %s: %v", program, database, got)
			}
		}
	}
}
