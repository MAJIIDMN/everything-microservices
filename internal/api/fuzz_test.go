package api_test

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/MAJIIDMN/everything-microservices/internal/service"
)

// Schemathesis sends generated requests to the application and checks every answer against the
// contract. It is written in Python and runs with uvx, which `make fuzz` needs. The date keeps
// its dependencies as they were when this version was chosen.
var schemathesis = []string{"uvx", "--exclude-newer", "2026-12-23", "schemathesis@4.36.5", "run", "../../contracts/openapi.yaml",
	"--checks", "not_a_server_error,status_code_conformance,content_type_conformance,response_schema_conformance",
	"--phases", "coverage,fuzzing", "--max-examples", "20", "--workers", "4"}

func TestGeneratedRequestsGetAnswersFromTheContract(t *testing.T) {
	if os.Getenv("MARKET_FUZZ") == "" {
		t.Skip("run it with `make fuzz`")
	}
	s := newShop(t)
	s.service = service.New(s.db, service.Options{
		RegistrationsPerAddress: 100_000,
		TimeToPay:               30 * time.Minute,
		Provider:                s.provider,
		WebhookSecret:           webhookSecret,
		CheckPaymentsAfter:      2 * time.Minute,
	})
	s.start(t.Output())
	server := httptest.NewServer(s.handler)
	defer server.Close()
	grace := s.signUp("grace@example.com", "instructor") // the fuzzer may guess this email, so the hash has to be real

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	args := append(schemathesis[1:], "--url", server.URL, "--header", "Authorization: Bearer "+grace.token)
	command := exec.CommandContext(ctx, schemathesis[0], args...)
	command.Env = append(os.Environ(), "NO_COLOR=1")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	t.Logf("%s", output)
}
