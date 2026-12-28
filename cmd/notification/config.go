package main

import (
	"log/slog"
	"time"

	"github.com/fiston-user/payments/internal/platform/config"
	"github.com/fiston-user/payments/internal/platform/logging"
	"github.com/fiston-user/payments/internal/platform/postgres"
)

// Config is everything the notification service reads from its environment.
type Config struct {
	Env             string // development or production
	HTTPAddr        string
	ShutdownTimeout time.Duration
	DrainDelay      time.Duration // how long readiness fails before we stop
	LogLevel        slog.Level
	LogFormat       string
	DB              postgres.ServiceDSNs
	DBPool          postgres.Config
	NATSURL         string
	AuthURL         string // the auth service, which knows email addresses
	SMTPAddr        string // where email goes: Mailpit, in development
	TLSDir          string // our certificate and key, and our CA's: for mTLS
}

// loadConfig reads the configuration. Everything has a sensible default except
// secrets, and every missing or invalid variable is reported at once.
func loadConfig(env *config.Env, migrateOnly, verifyOnly bool) (Config, error) {
	_ = verifyOnly
	dsns := postgres.ResolveServiceDSNs(env, "notification", migrateOnly)

	c := Config{
		Env:             env.OneOf("APP_ENV", "development", "development", "production"),
		HTTPAddr:        env.String("NOTIFICATION_HTTP_ADDR", ":8084"),
		ShutdownTimeout: env.Duration("NOTIFICATION_SHUTDOWN_TIMEOUT", 10*time.Second),
		DrainDelay:      env.Duration("NOTIFICATION_DRAIN_DELAY", 0),
		LogLevel:        config.Parse(env, "LOG_LEVEL", slog.LevelInfo, logging.ParseLevel),
		DB:              dsns,
		DBPool:          postgres.LoadPoolConfig(env, "NOTIFICATION_", dsns.Provider, dsns.RuntimeURL, 10),
		NATSURL:         env.String("NOTIFICATION_NATS_URL", "nats://localhost:4222"),
		AuthURL:         env.String("NOTIFICATION_AUTH_URL", "https://localhost:9082"),
		SMTPAddr:        env.String("NOTIFICATION_SMTP_ADDR", "localhost:1025"),
		TLSDir:          env.String("NOTIFICATION_TLS_DIR", "secrets/tls/notification"),
	}

	// Text logs for humans in development, JSON for log collectors in production.
	format := "text"
	if c.Env == "production" {
		format = "json"
	}
	c.LogFormat = env.OneOf("LOG_FORMAT", format, "text", "json")

	return c, env.Err()
}
