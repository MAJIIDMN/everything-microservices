package config_test

import (
	"strings"
	"testing"
	"time"

	"github.com/MAJIIDMN/everything-microservices/internal/config"
)

func getenv(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestDefaults(t *testing.T) {
	loaded, err := config.Load(getenv(map[string]string{
		"MARKET_DATABASE_URL":   "postgres://db",
		"MARKET_BROKER_URL":     "nats://broker",
		"MARKET_TOKEN_SECRET":   strings.Repeat("s", 32),
		"MARKET_PROVIDER_URL":   "http://provider",
		"MARKET_WEBHOOK_SECRET": strings.Repeat("w", 32),
	}))
	if err != nil {
		t.Fatal(err)
	}
	if loaded.TimeToPay != 30*time.Minute || loaded.CheckPaymentsAfter != 2*time.Minute || loaded.DBPoolSize != 10 || loaded.Stream != "market" || loaded.Address != "127.0.0.1:18080" {
		t.Errorf("unexpected defaults: %+v", loaded)
	}
}

func TestEveryMistakeIsReportedAtOnce(t *testing.T) {
	_, err := config.Load(getenv(map[string]string{"MARKET_DB_POOL_SIZE": "0", "MARKET_TOKEN_SECRET": "short", "MARKET_TIME_TO_PAY": "30", "MARKET_CHECK_PAYMENTS_AFTER": "9s", "MARKET_GATEWAY_ADDRESS": "gateway"}))
	if err == nil {
		t.Fatal("a broken configuration was accepted")
	}
	for _, name := range []string{"MARKET_DATABASE_URL", "MARKET_BROKER_URL", "MARKET_DB_POOL_SIZE", "MARKET_TOKEN_SECRET", "MARKET_TIME_TO_PAY",
		"MARKET_PROVIDER_URL", "MARKET_WEBHOOK_SECRET", "MARKET_CHECK_PAYMENTS_AFTER", "MARKET_GATEWAY_ADDRESS"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("%s is missing in %q", name, err)
		}
	}
}

func TestTheSettingsOfThePaymentsService(t *testing.T) {
	values := map[string]string{
		"PAYMENTS_DATABASE_URL":   "postgres://db",
		"PAYMENTS_BROKER_URL":     "nats://broker",
		"PAYMENTS_SERVICE_SECRET": strings.Repeat("s", 32),
		"PAYMENTS_PROVIDER_URL":   "http://provider",
		"PAYMENTS_WEBHOOK_SECRET": strings.Repeat("w", 32),
	}
	loaded, err := config.LoadPayments(getenv(values))
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Address != "127.0.0.1:18084" || loaded.Stream != "market" || loaded.DBPoolSize != 10 || loaded.CheckAfter != 2*time.Minute {
		t.Errorf("unexpected defaults: %+v", loaded)
	}
	_, err = config.LoadPayments(getenv(nil))
	for name := range values {
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s is missing in %v", name, err)
		}
	}
}

// One secret for both would let a token of a learner pass as one of the core.
func TestTheSecretForServicesIsNotTheOneForUsers(t *testing.T) {
	secret := strings.Repeat("s", 32)
	_, err := config.Load(getenv(map[string]string{"MARKET_TOKEN_SECRET": secret, "MARKET_PAYMENTS_URL": "http://payments", "MARKET_PAYMENTS_SECRET": secret}))
	if err == nil || !strings.Contains(err.Error(), "has to differ") {
		t.Errorf("the same secret twice: %v", err)
	}
	_, err = config.Load(getenv(map[string]string{"MARKET_PAYMENTS_URL": "http://payments"}))
	if !strings.Contains(err.Error(), "MARKET_PAYMENTS_SECRET") {
		t.Errorf("no secret for the service: %v", err)
	}
}
