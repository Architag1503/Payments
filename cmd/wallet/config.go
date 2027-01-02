package main

import (
	"log/slog"
	"time"

	"github.com/fiston-user/payments/internal/platform/config"
	"github.com/fiston-user/payments/internal/platform/logging"
	"github.com/fiston-user/payments/internal/platform/postgres"
	"github.com/fiston-user/payments/internal/platform/storage"
)

// Config is everything the wallet service reads from its environment.
type Config struct {
	Env                          string // development or production
	HTTPAddr                     string
	GRPCAddr                     string
	ShutdownTimeout              time.Duration
	DrainDelay                   time.Duration // how long readiness fails before we stop
	LogLevel                     slog.Level
	LogFormat                    string
	DB                           postgres.ServiceDSNs
	DBPool                       postgres.Config
	DBReportConns                int // a pool of their own for reports: statements, trial balances
	RedisURL                     string
	PublicKeyFile                string
	NATSURL                      string
	NATSReplicas                 int           // copies of the WALLET stream: 1 locally, 3 in production
	FXQuoteTTL                   time.Duration // how long a quote's price holds
	FXFeeBps                     int           // our fee on conversions, in basis points
	ReconcileEvery               time.Duration // how often the ledger is reconciled
	ReconcileAt                  time.Duration // how far into each period: 2h, with 24h, is 02:00 UTC
	TLSDir                       string        // our certificate and key, and our CA's: for mTLS
	InternalAddr                 string        // the internal routes, over mTLS
	Storage                      storage.Config
	PublicBaseURL                string
	CheckoutSessionTTL           time.Duration
	StalePaymentTimeout          time.Duration
	ExpireEvery                  time.Duration
	SandboxEnabled               bool
	SandboxMultiEnabled          bool
	SandboxWebhookSecret         string
	SandboxAWebhookSecret        string
	SandboxBWebhookSecret        string
	SandboxCWebhookSecret        string
	RoutingAllowMerchantPolicies bool
	RoutingSnapshotEvery         time.Duration
	RoutingWindowLabel           string
	BillingEvery                 time.Duration
	BillingLeaseTTL              time.Duration
	EscrowWorkerEvery            time.Duration
	EscrowLeaseTTL               time.Duration
	ApprovalWorkerEvery          time.Duration
	ApprovalLeaseTTL             time.Duration
	ApprovalHMACKey              string
	DisputeWorkerEvery           time.Duration
	DisputeLeaseTTL              time.Duration
	DisputeClamAVAddr            string
	DisputeHighValueMinor        int64
	IntelligenceWorkerEvery      time.Duration
	AuthURL                      string
	CheckoutCSRFKey              string
}

// loadConfig reads the configuration. Everything has a sensible default except
// secrets, and every missing or invalid variable is reported at once.
func loadConfig(env *config.Env, migrateOnly, verifyOnly bool) (Config, error) {
	skipRuntimeSecrets := migrateOnly || verifyOnly
	dsns := postgres.ResolveServiceDSNs(env, "wallet", migrateOnly)

	publicKeyFile := ""
	if skipRuntimeSecrets {
		publicKeyFile = env.String("WALLET_AUTH_PUBLIC_KEY_FILE", "")
	} else {
		publicKeyFile = env.Required("WALLET_AUTH_PUBLIC_KEY_FILE")
	}

	c := Config{
		Env:                     env.OneOf("APP_ENV", "development", "development", "production"),
		HTTPAddr:                env.String("WALLET_HTTP_ADDR", ":8081"),
		GRPCAddr:                env.String("WALLET_GRPC_ADDR", ":9081"),
		ShutdownTimeout:         env.Duration("WALLET_SHUTDOWN_TIMEOUT", 10*time.Second),
		DrainDelay:              env.Duration("WALLET_DRAIN_DELAY", 0),
		LogLevel:                config.Parse(env, "LOG_LEVEL", slog.LevelInfo, logging.ParseLevel),
		DB:                      dsns,
		DBPool:                  postgres.LoadPoolConfig(env, "WALLET_", dsns.Provider, dsns.RuntimeURL, 10),
		DBReportConns:           env.Int("WALLET_DB_REPORT_CONNS", 2),
		RedisURL:                env.String("WALLET_REDIS_URL", "redis://localhost:6379/0"),
		PublicKeyFile:           publicKeyFile,
		NATSURL:                 env.String("WALLET_NATS_URL", "nats://localhost:4222"),
		NATSReplicas:            env.Int("WALLET_NATS_REPLICAS", 1),
		FXQuoteTTL:              env.Duration("WALLET_FX_QUOTE_TTL", 30*time.Second),
		FXFeeBps:                env.Int("WALLET_FX_FEE_BPS", 50),
		ReconcileEvery:          env.Duration("WALLET_RECONCILE_EVERY", 24*time.Hour),
		ReconcileAt:             env.Duration("WALLET_RECONCILE_AT", 2*time.Hour),
		TLSDir:                  env.String("WALLET_TLS_DIR", "secrets/tls/wallet"),
		InternalAddr:            env.String("WALLET_INTERNAL_ADDR", ":9091"),
		PublicBaseURL:           env.String("WALLET_PUBLIC_BASE_URL", "http://localhost:8080"),
		CheckoutSessionTTL:      env.Duration("WALLET_CHECKOUT_SESSION_TTL", 30*time.Minute),
		StalePaymentTimeout:     env.Duration("WALLET_STALE_PAYMENT_TIMEOUT", 15*time.Minute),
		ExpireEvery:             env.Duration("WALLET_CHECKOUT_EXPIRE_EVERY", time.Minute),
		SandboxWebhookSecret:    env.String("SANDBOX_WEBHOOK_SECRET", ""),
		SandboxAWebhookSecret:   env.String("SANDBOX_A_WEBHOOK_SECRET", ""),
		SandboxBWebhookSecret:   env.String("SANDBOX_B_WEBHOOK_SECRET", ""),
		SandboxCWebhookSecret:   env.String("SANDBOX_C_WEBHOOK_SECRET", ""),
		RoutingSnapshotEvery:    env.Duration("WALLET_ROUTING_SNAPSHOT_EVERY", time.Minute),
		RoutingWindowLabel:      env.OneOf("WALLET_ROUTING_WINDOW", "15m", "5m", "15m", "1h"),
		BillingEvery:            env.Duration("WALLET_BILLING_SCHEDULER_EVERY", time.Minute),
		BillingLeaseTTL:         env.Duration("WALLET_BILLING_LEASE_TTL", 30*time.Second),
		EscrowWorkerEvery:       env.Duration("WALLET_ESCROW_WORKER_EVERY", time.Minute),
		EscrowLeaseTTL:          env.Duration("WALLET_ESCROW_LEASE_TTL", 30*time.Second),
		ApprovalWorkerEvery:     env.Duration("WALLET_APPROVAL_WORKER_EVERY", 15*time.Second),
		ApprovalLeaseTTL:        env.Duration("WALLET_APPROVAL_LEASE_TTL", 30*time.Second),
		ApprovalHMACKey:         env.String("WALLET_APPROVAL_HMAC_KEY", ""),
		DisputeWorkerEvery:      env.Duration("WALLET_DISPUTE_WORKER_EVERY", 15*time.Second),
		DisputeLeaseTTL:         env.Duration("WALLET_DISPUTE_LEASE_TTL", 30*time.Second),
		DisputeClamAVAddr:       env.String("DISPUTE_CLAMAV_ADDR", ""),
		DisputeHighValueMinor:   int64(env.Int("DISPUTE_HIGH_VALUE_THRESHOLD_MINOR", 10000000)),
		IntelligenceWorkerEvery: env.Duration("WALLET_INTELLIGENCE_WORKER_EVERY", time.Minute),
		AuthURL:                 env.String("WALLET_AUTH_URL", ""),
		CheckoutCSRFKey:         env.String("WALLET_CHECKOUT_CSRF_KEY", ""),
		Storage: storage.Config{
			Endpoint:        env.String("AWS_ENDPOINT_URL_S3", ""),
			Region:          env.String("AWS_REGION", ""),
			AccessKeyID:     env.String("AWS_ACCESS_KEY_ID", ""),
			SecretAccessKey: env.String("AWS_SECRET_ACCESS_KEY", ""),
			Bucket:          env.String("STORAGE_BUCKET", storage.DefaultBucket),
			MaxBytes:        int64(env.Int("STORAGE_MAX_BYTES", int(storage.DefaultMaxBytes))),
			PresignTTL:      env.Duration("STORAGE_URL_TTL", storage.DefaultPresignTTL),
		},
	}
	if !skipRuntimeSecrets {
		if err := c.Storage.Validate(); err != nil {
			env.Invalid("AWS_ENDPOINT_URL_S3", err.Error())
		}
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
	c.RoutingAllowMerchantPolicies = env.OneOf("ROUTING_ALLOW_MERCHANT_POLICIES", "true", "true", "false") == "true"

	if c.DBReportConns < 1 || c.DBReportConns > int(c.DBPool.MaxConns) {
		env.Invalid("WALLET_DB_REPORT_CONNS", "must be between 1 and WALLET_DB_MAX_CONNS")
	}
	if c.NATSReplicas < 1 || c.NATSReplicas > 5 {
		env.Invalid("WALLET_NATS_REPLICAS", "must be between 1 and 5")
	}
	if c.FXFeeBps < 0 || c.FXFeeBps > 1000 {
		env.Invalid("WALLET_FX_FEE_BPS", "must be between 0 and 1000: ten percent")
	}
	if c.ReconcileEvery < time.Second {
		env.Invalid("WALLET_RECONCILE_EVERY", "must be at least 1s")
	}
	if c.CheckoutSessionTTL < time.Minute {
		env.Invalid("WALLET_CHECKOUT_SESSION_TTL", "must be at least 1m")
	}
	if c.ExpireEvery < 5*time.Second {
		env.Invalid("WALLET_CHECKOUT_EXPIRE_EVERY", "must be at least 5s")
	}
	if c.RoutingSnapshotEvery < 5*time.Second {
		env.Invalid("WALLET_ROUTING_SNAPSHOT_EVERY", "must be at least 5s")
	}
	if c.BillingEvery < 5*time.Second {
		env.Invalid("WALLET_BILLING_SCHEDULER_EVERY", "must be at least 5s")
	}
	if c.BillingLeaseTTL < 5*time.Second {
		env.Invalid("WALLET_BILLING_LEASE_TTL", "must be at least 5s")
	}
	if c.EscrowWorkerEvery < 5*time.Second {
		env.Invalid("WALLET_ESCROW_WORKER_EVERY", "must be at least 5s")
	}
	if c.EscrowLeaseTTL < 5*time.Second {
		env.Invalid("WALLET_ESCROW_LEASE_TTL", "must be at least 5s")
	}
	if c.ApprovalWorkerEvery < 2*time.Second {
		env.Invalid("WALLET_APPROVAL_WORKER_EVERY", "must be at least 2s")
	}
	if c.ApprovalLeaseTTL < 5*time.Second {
		env.Invalid("WALLET_APPROVAL_LEASE_TTL", "must be at least 5s")
	}
	if c.DisputeWorkerEvery < 2*time.Second {
		env.Invalid("WALLET_DISPUTE_WORKER_EVERY", "must be at least 2s")
	}
	if c.DisputeLeaseTTL < 5*time.Second {
		env.Invalid("WALLET_DISPUTE_LEASE_TTL", "must be at least 5s")
	}
	if c.IntelligenceWorkerEvery < 5*time.Second {
		env.Invalid("WALLET_INTELLIGENCE_WORKER_EVERY", "must be at least 5s")
	}
	return c, env.Err()
}
