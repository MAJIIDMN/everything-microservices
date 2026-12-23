// Package config reads the settings of the application from environment variables.
package config

import (
	"errors"
	"fmt"
	"strconv"
)

type Config struct {
	Address     string
	DatabaseURL string
	DBPoolSize  int32
	TokenSecret string // signs the access tokens

	RegistrationsPerAddress int // in 15 minutes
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

	config := Config{
		Address:     optional("MARKET_ADDRESS", "127.0.0.1:18080"),
		DatabaseURL: required("MARKET_DATABASE_URL"),
		DBPoolSize:  positive("MARKET_DB_POOL_SIZE", "20"),
		TokenSecret: secret("MARKET_TOKEN_SECRET"),

		RegistrationsPerAddress: int(positive("MARKET_REGISTRATIONS_PER_ADDRESS", "20")),
	}
	return config, errors.Join(errs...)
}
