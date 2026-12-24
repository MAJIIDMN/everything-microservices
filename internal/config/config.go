// Package config reads the settings of the programs from environment variables.
package config

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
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
	Gateway     string // the address of the proxy in front, "" without one

	RegistrationsPerAddress int           // in 15 minutes
	TimeToPay               time.Duration // an order without a payment is cancelled after it

	ProviderURL        string
	WebhookSecret      string        // signs what the provider sends
	CheckPaymentsAfter time.Duration // without a report the provider is asked after this time

	PaymentsURL    string // of the payments service, "" while there is none
	PaymentsSecret string // signs the calls to it
	// The database of the service, for the commands that compare or move payments. The core that
	// serves requests does not get it.
	PaymentsDatabaseURL string
	GatewayRoute        string // the file that sends payments to the service, "" without a gateway

	// The recommendations service, for the same commands. The core never calls it.
	RecommendationsURL          string
	RecommendationsDatabaseURL  string
	RecommendationsGatewayRoute string
}

// Recommendations holds the settings of the recommendations service.
type Recommendations struct {
	Address     string
	DatabaseURL string // its own, not that of the core
	DBPoolSize  int32
	BrokerURL   string
	Stream      string            // the name of the shop at the broker
	TokenKey    ed25519.PublicKey // checks access tokens, and cannot make any
}

// Payments holds the settings of the payments service.
type Payments struct {
	Address       string
	DatabaseURL   string // its own, not that of the core
	DBPoolSize    int32
	BrokerURL     string
	Stream        string // the name of the shop at the broker
	ServiceSecret string // signs the calls of the core
	ProviderURL   string
	WebhookSecret string
	CheckAfter    time.Duration
}

// reader takes settings from the environment and collects what is wrong with them.
type reader struct {
	getenv func(string) string // os.Getenv outside of tests
	errs   []error
}

func (r *reader) required(name string) string {
	value := r.getenv(name)
	if value == "" {
		r.errs = append(r.errs, fmt.Errorf("%s is not set", name))
	}
	return value
}

func (r *reader) secret(name string) string {
	value := r.getenv(name)
	if len(value) < 32 {
		r.errs = append(r.errs, fmt.Errorf("%s needs at least 32 characters", name))
	}
	return value
}

func (r *reader) optional(name, fallback string) string {
	if value := r.getenv(name); value != "" {
		return value
	}
	return fallback
}

func (r *reader) positive(name, fallback string) int32 {
	number, err := strconv.ParseInt(r.optional(name, fallback), 10, 32)
	if err != nil || number < 1 {
		r.errs = append(r.errs, fmt.Errorf("%s has to be a whole number above 0", name))
	}
	return int32(number)
}

func (r *reader) duration(name, fallback string, shortest time.Duration) time.Duration {
	value, err := time.ParseDuration(r.optional(name, fallback))
	if err != nil || value < shortest {
		r.errs = append(r.errs, fmt.Errorf("%s has to be a duration such as 90s or 30m, and at least %s", name, shortest))
	}
	return value
}

// Not shorter than a call to the provider may take.
const shortestCheck = 10 * time.Second

// Load reads the settings of the core. It reports everything that is wrong at once.
func Load(getenv func(string) string) (Config, error) {
	r := &reader{getenv: getenv}
	config := Config{
		Address:     r.optional("MARKET_ADDRESS", "127.0.0.1:18080"),
		DatabaseURL: r.required("MARKET_DATABASE_URL"),
		DBPoolSize:  r.positive("MARKET_DB_POOL_SIZE", "10"),
		BrokerURL:   r.required("MARKET_BROKER_URL"),
		Stream:      r.optional("MARKET_BROKER_STREAM", "market"),
		TokenSecret: r.secret("MARKET_TOKEN_SECRET"),
		WebDir:      getenv("MARKET_WEB_DIR"),
		Gateway:     getenv("MARKET_GATEWAY_ADDRESS"),

		RegistrationsPerAddress: int(r.positive("MARKET_REGISTRATIONS_PER_ADDRESS", "20")),
		TimeToPay:               r.duration("MARKET_TIME_TO_PAY", "30m", time.Second),

		ProviderURL:        r.required("MARKET_PROVIDER_URL"),
		WebhookSecret:      r.secret("MARKET_WEBHOOK_SECRET"),
		CheckPaymentsAfter: r.duration("MARKET_CHECK_PAYMENTS_AFTER", "2m", shortestCheck),
	}
	if _, err := netip.ParseAddr(config.Gateway); config.Gateway != "" && err != nil {
		r.errs = append(r.errs, errors.New("MARKET_GATEWAY_ADDRESS has to be an IP address"))
	}
	if config.PaymentsURL = getenv("MARKET_PAYMENTS_URL"); config.PaymentsURL != "" {
		config.PaymentsSecret = r.secret("MARKET_PAYMENTS_SECRET")
		if config.PaymentsSecret == config.TokenSecret {
			r.errs = append(r.errs, errors.New("MARKET_PAYMENTS_SECRET has to differ from MARKET_TOKEN_SECRET"))
		}
	}
	config.PaymentsDatabaseURL = getenv("MARKET_PAYMENTS_DATABASE_URL")
	config.GatewayRoute = getenv("MARKET_GATEWAY_ROUTE")
	config.RecommendationsURL = getenv("MARKET_RECOMMENDATIONS_URL")
	config.RecommendationsDatabaseURL = getenv("MARKET_RECOMMENDATIONS_DATABASE_URL")
	config.RecommendationsGatewayRoute = getenv("MARKET_RECOMMENDATIONS_GATEWAY_ROUTE")
	return config, errors.Join(r.errs...)
}

// LoadPayments does the same for the payments service.
func LoadPayments(getenv func(string) string) (Payments, error) {
	r := &reader{getenv: getenv}
	config := Payments{
		Address:       r.optional("PAYMENTS_ADDRESS", "127.0.0.1:18084"),
		DatabaseURL:   r.required("PAYMENTS_DATABASE_URL"),
		DBPoolSize:    r.positive("PAYMENTS_DB_POOL_SIZE", "10"),
		BrokerURL:     r.required("PAYMENTS_BROKER_URL"),
		Stream:        r.optional("PAYMENTS_BROKER_STREAM", "market"),
		ServiceSecret: r.secret("PAYMENTS_SERVICE_SECRET"),
		ProviderURL:   r.required("PAYMENTS_PROVIDER_URL"),
		WebhookSecret: r.secret("PAYMENTS_WEBHOOK_SECRET"),
		CheckAfter:    r.duration("PAYMENTS_CHECK_AFTER", "2m", shortestCheck),
	}
	return config, errors.Join(r.errs...)
}

// LoadRecommendations does the same for the recommendations service.
func LoadRecommendations(getenv func(string) string) (Recommendations, error) {
	r := &reader{getenv: getenv}
	config := Recommendations{
		Address:     r.optional("RECOMMENDATIONS_ADDRESS", "127.0.0.1:18085"),
		DatabaseURL: r.required("RECOMMENDATIONS_DATABASE_URL"),
		DBPoolSize:  r.positive("RECOMMENDATIONS_DB_POOL_SIZE", "10"),
		BrokerURL:   r.required("RECOMMENDATIONS_BROKER_URL"),
		Stream:      r.optional("RECOMMENDATIONS_BROKER_STREAM", "market"),
	}
	key, err := base64.StdEncoding.DecodeString(getenv("RECOMMENDATIONS_TOKEN_KEY"))
	if err != nil || len(key) != ed25519.PublicKeySize {
		r.errs = append(r.errs, errors.New("RECOMMENDATIONS_TOKEN_KEY has to be what `market token-key` prints"))
	}
	config.TokenKey = key
	return config, errors.Join(r.errs...)
}
