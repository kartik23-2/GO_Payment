package config

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds runtime configuration for API, workers, and simulator binaries.
type Config struct {
	AppEnv                    string
	HTTPAddr                  string
	ProviderSimAddr           string
	DatabaseURL               string
	APIDatabaseURL            string
	LedgerDatabaseURL         string
	RiskDatabaseURL           string
	ReconcilerDatabaseURL     string
	RedisAddr                 string
	RedisPassword             string
	RedisFailOpen             bool
	JWTIssuer                 string
	JWTAudience               string
	JWTSecret                 string
	ProviderWebhookSecret     string
	ProviderSimURL            string
	RazorpayKeyID             string
	RazorpayKeySecret         string
	RazorpayWebhookSecret     string
	RazorpayBaseURL           string
	RazorpayAllowLive         bool
	IdempotencyRetentionHours int
	OutboxPollInterval        time.Duration
	ReconciliationInterval    time.Duration
	LogLevel                  string
}

// Load reads configuration from environment variables (and optional local .env file) with safe development defaults.
func Load() (Config, error) {
	loadDotEnv(".env")
	dbURL := envOrDefault("DATABASE_URL", "postgres://postgres:postgres@localhost:5434/finance?sslmode=disable")

	cfg := Config{
		AppEnv:                    envOrDefault("APP_ENV", "development"),
		HTTPAddr:                  envOrDefault("HTTP_ADDR", ":8080"),
		ProviderSimAddr:           envOrDefault("PROVIDER_SIM_ADDR", ":8090"),
		DatabaseURL:               dbURL,
		APIDatabaseURL:            envOrDefault("API_DATABASE_URL", dbURL),
		LedgerDatabaseURL:         envOrDefault("LEDGER_DATABASE_URL", dbURL),
		RiskDatabaseURL:           envOrDefault("RISK_DATABASE_URL", dbURL),
		ReconcilerDatabaseURL:     envOrDefault("RECONCILER_DATABASE_URL", dbURL),
		RedisAddr:                 envOrDefault("REDIS_ADDR", "localhost:6380"),
		RedisPassword:             os.Getenv("REDIS_PASSWORD"),
		RedisFailOpen:             envBoolOrDefault("REDIS_FAIL_OPEN", true),
		JWTIssuer:                 envOrDefault("JWT_ISSUER", "financial-infrastructure-local"),
		JWTAudience:               envOrDefault("JWT_AUDIENCE", "financial-api"),
		JWTSecret:                 envOrDefault("JWT_SECRET", "development-only-change-me-32bytes-min"),
		ProviderWebhookSecret:     envOrDefault("PROVIDER_WEBHOOK_SECRET", "development-provider-secret"),
		ProviderSimURL:            envOrDefault("PROVIDER_SIM_URL", "http://localhost:8090"),
		RazorpayKeyID:             os.Getenv("RAZORPAY_KEY_ID"),
		RazorpayKeySecret:         os.Getenv("RAZORPAY_KEY_SECRET"),
		RazorpayWebhookSecret:     os.Getenv("RAZORPAY_WEBHOOK_SECRET"),
		RazorpayBaseURL:           envOrDefault("RAZORPAY_BASE_URL", "https://api.razorpay.com/v1"),
		RazorpayAllowLive:         envBoolOrDefault("RAZORPAY_ALLOW_LIVE", false),
		IdempotencyRetentionHours: envIntOrDefault("IDEMPOTENCY_RETENTION_HOURS", 0),
		OutboxPollInterval:        time.Duration(envIntOrDefault("OUTBOX_POLL_INTERVAL_MS", 250)) * time.Millisecond,
		ReconciliationInterval:    time.Duration(envIntOrDefault("RECONCILIATION_INTERVAL_SEC", 60)) * time.Second,
		LogLevel:                  envOrDefault("LOG_LEVEL", "debug"),
	}

	if cfg.AppEnv == "production" && cfg.JWTSecret == "development-only-change-me-32bytes-min" {
		return Config{}, fmt.Errorf("JWT_SECRET must be set explicitly in production")
	}

	return cfg, nil
}

func envOrDefault(key, fallback string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return fallback
}

func envIntOrDefault(key string, fallback int) int {
	val := os.Getenv(key)
	if val == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(val)
	if err != nil {
		return fallback
	}
	return parsed
}

func envBoolOrDefault(key string, fallback bool) bool {
	val := os.Getenv(key)
	if val == "" {
		return fallback
	}
	parsed, err := strconv.ParseBool(val)
	if err != nil {
		return fallback
	}
	return parsed
}

func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		if key == "" {
			continue
		}
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		val := strings.TrimSpace(v)
		val = strings.Trim(val, `"'`)
		_ = os.Setenv(key, val)
	}
}
