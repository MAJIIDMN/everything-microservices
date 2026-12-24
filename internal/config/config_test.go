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
	_, err := config.Load(getenv(map[string]string{"MARKET_DB_POOL_SIZE": "0", "MARKET_TOKEN_SECRET": "short", "MARKET_TIME_TO_PAY": "30", "MARKET_CHECK_PAYMENTS_AFTER": "9s"}))
	if err == nil {
		t.Fatal("a broken configuration was accepted")
	}
	for _, name := range []string{"MARKET_DATABASE_URL", "MARKET_BROKER_URL", "MARKET_DB_POOL_SIZE", "MARKET_TOKEN_SECRET", "MARKET_TIME_TO_PAY",
		"MARKET_PROVIDER_URL", "MARKET_WEBHOOK_SECRET", "MARKET_CHECK_PAYMENTS_AFTER"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("%s is missing in %q", name, err)
		}
	}
}
