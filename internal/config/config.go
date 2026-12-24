// Package config reads the settings of the application from environment variables.
package config

import (
	"errors"
	"fmt"
	"strconv"
	"time"
)

type Config struct {
	Address     string
	DatabaseURL string
	DBPoolSize  int32  // connections of each module
	BrokerURL   string // with the user and the password
	Stream      string // the name of this shop at the broker
	TokenSecret string // signs the access tokens
	WebDir      string // the build of the frontend, "" serves the API alone

	RegistrationsPerAddress int           // in 15 minutes
	TimeToPay               time.Duration // an order without a payment is cancelled after it

	ProviderURL        string
	WebhookSecret      string        // signs what the provider sends
	CheckPaymentsAfter time.Duration // without a report the provider is asked after this time
}

// Load reports everything that is wrong at once. getenv is os.Getenv outside of tests.
func Load(getenv func(string) string) (Config, error) {
	var errs []error
	required := func(name string) string {
		value := getenv(name)
		if value == "" {
			errs = append(errs, fmt.Errorf("%s is not set", name))
		}
		return value
	}
	secret := func(name string) string {
		value := getenv(name)
		if len(value) < 32 {
			errs = append(errs, fmt.Errorf("%s needs at least 32 characters", name))
		}
		return value
	}
	optional := func(name, fallback string) string {
		if value := getenv(name); value != "" {
			return value
		}
		return fallback
	}
	positive := func(name, fallback string) int32 {
		number, err := strconv.ParseInt(optional(name, fallback), 10, 32)
		if err != nil || number < 1 {
			errs = append(errs, fmt.Errorf("%s has to be a whole number above 0", name))
		}
		return int32(number)
	}

	duration := func(name, fallback string, shortest time.Duration) time.Duration {
		value, err := time.ParseDuration(optional(name, fallback))
		if err != nil || value < shortest {
			errs = append(errs, fmt.Errorf("%s has to be a duration such as 90s or 30m, and at least %s", name, shortest))
		}
		return value
	}

	config := Config{
		Address:     optional("MARKET_ADDRESS", "127.0.0.1:18080"),
		DatabaseURL: required("MARKET_DATABASE_URL"),
		DBPoolSize:  positive("MARKET_DB_POOL_SIZE", "10"),
		BrokerURL:   required("MARKET_BROKER_URL"),
		Stream:      optional("MARKET_BROKER_STREAM", "market"),
		TokenSecret: secret("MARKET_TOKEN_SECRET"),
		WebDir:      getenv("MARKET_WEB_DIR"),

		RegistrationsPerAddress: int(positive("MARKET_REGISTRATIONS_PER_ADDRESS", "20")),
		TimeToPay:               duration("MARKET_TIME_TO_PAY", "30m", time.Second),

		ProviderURL:   required("MARKET_PROVIDER_URL"),
		WebhookSecret: secret("MARKET_WEBHOOK_SECRET"),
		// Not shorter than a call to the provider may take.
		CheckPaymentsAfter: duration("MARKET_CHECK_PAYMENTS_AFTER", "2m", 10*time.Second),
	}
	return config, errors.Join(errs...)
}
