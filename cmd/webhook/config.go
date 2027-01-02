package main

import (
	"log/slog"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/platform/config"
	"github.com/fiston-user/payments/internal/platform/logging"
	"github.com/fiston-user/payments/internal/platform/postgres"
	"github.com/fiston-user/payments/internal/webhook"
)

// Config is everything the webhook service reads from its environment.
type Config struct {
	Env                   string // development or production
	HTTPAddr              string
	ShutdownTimeout       time.Duration
	DrainDelay            time.Duration // how long readiness fails before we stop
	LogLevel              slog.Level
	LogFormat             string
	DB                    postgres.ServiceDSNs
	DBPool                postgres.Config
	NATSURL               string
	PublicKeyFile         string
	RetrySchedule         []time.Duration // the wait before each retry
	SandboxEnabled        bool
	SandboxMultiEnabled   bool
	SandboxWebhookSecret  string
	SandboxAWebhookSecret string
	SandboxBWebhookSecret string
	SandboxCWebhookSecret string
}

// loadConfig reads the configuration. Everything has a sensible default except
// secrets, and every missing or invalid variable is reported at once.
func loadConfig(env *config.Env, migrateOnly, verifyOnly bool) (Config, error) {
	skipRuntimeSecrets := migrateOnly || verifyOnly
	dsns := postgres.ResolveServiceDSNs(env, "webhook", migrateOnly)

	publicKeyFile := ""
	if skipRuntimeSecrets {
		publicKeyFile = env.String("WEBHOOK_AUTH_PUBLIC_KEY_FILE", "")
	} else {
		publicKeyFile = env.Required("WEBHOOK_AUTH_PUBLIC_KEY_FILE")
	}

	c := Config{
		Env:                   env.OneOf("APP_ENV", "development", "development", "production"),
		HTTPAddr:              env.String("WEBHOOK_HTTP_ADDR", ":8085"),
		ShutdownTimeout:       env.Duration("WEBHOOK_SHUTDOWN_TIMEOUT", 10*time.Second),
		DrainDelay:            env.Duration("WEBHOOK_DRAIN_DELAY", 0),
		LogLevel:              config.Parse(env, "LOG_LEVEL", slog.LevelInfo, logging.ParseLevel),
		DB:                    dsns,
		DBPool:                postgres.LoadPoolConfig(env, "WEBHOOK_", dsns.Provider, dsns.RuntimeURL, 10),
		NATSURL:               env.String("WEBHOOK_NATS_URL", "nats://localhost:4222"),
		PublicKeyFile:         publicKeyFile,
		RetrySchedule:         config.Parse(env, "WEBHOOK_RETRY_SCHEDULE", webhook.Schedule, parseDurations),
		SandboxWebhookSecret:  env.String("SANDBOX_WEBHOOK_SECRET", ""),
		SandboxAWebhookSecret: env.String("SANDBOX_A_WEBHOOK_SECRET", ""),
		SandboxBWebhookSecret: env.String("SANDBOX_B_WEBHOOK_SECRET", ""),
		SandboxCWebhookSecret: env.String("SANDBOX_C_WEBHOOK_SECRET", ""),
	}

	// Text logs for humans in development, JSON for log collectors in production.
	format := "text"
	if c.Env == "production" {
		format = "json"
	}
	c.LogFormat = env.OneOf("LOG_FORMAT", format, "text", "json")

	defaultSandbox := "true"
	if c.Env == "production" {
		defaultSandbox = "false"
	}
	c.SandboxEnabled = env.OneOf("SANDBOX_PROVIDER_ENABLED", defaultSandbox, "true", "false") == "true"
	c.SandboxMultiEnabled = env.OneOf("SANDBOX_MULTI_PROVIDER_ENABLED", defaultSandbox, "true", "false") == "true"

	return c, env.Err()
}

// parseDurations reads a list of durations, like 5s,1m,1h.
func parseDurations(s string) ([]time.Duration, error) {
	var ds []time.Duration
	for f := range strings.SplitSeq(s, ",") {
		d, err := time.ParseDuration(strings.TrimSpace(f))
		if err != nil {
			return nil, err
		}
		ds = append(ds, d)
	}
	return ds, nil
}
