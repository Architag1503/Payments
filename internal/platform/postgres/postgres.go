// Package postgres connects services to PostgreSQL through a pgx connection pool.
package postgres

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/platform/config"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	defaultMaxConns       int32 = 10
	defaultLifetime             = time.Hour
	defaultLifetimeJitter       = 5 * time.Minute
	defaultIdleTime             = 15 * time.Minute
	defaultNeonIdleTime         = 5 * time.Minute
	defaultHealthPeriod         = 30 * time.Second
	defaultConnectTimeout       = 10 * time.Second
)

// Config controls PostgreSQL connection pool initialization and limits.
type Config struct {
	URL                   string
	MaxConns              int32
	MinConns              int32
	MaxConnLifetime       time.Duration
	MaxConnLifetimeJitter time.Duration
	MaxConnIdleTime       time.Duration
	HealthCheckPeriod     time.Duration
	ConnectTimeout        time.Duration
}

// VerifyResult summarizes a safe connection verification check without exposing
// credentials or connection strings.
type VerifyResult struct {
	Database    string
	User        string
	Version     string
	InRecovery  bool
	SSLInUse    bool
	SSLProtocol string
}

// LoadPoolConfig reads environment-driven connection pool settings for a
// service, scaling defaults conservatively when targeting Neon.
func LoadPoolConfig(env *config.Env, prefix, provider, dsn string, defaultMax int) Config {
	maxKey := prefix + "DB_MAX_CONNS"
	minKey := prefix + "DB_MIN_CONNS"

	fallbackMax := env.Int("DB_POOL_MAX_CONNS", defaultMax)
	maxConns := env.Int(maxKey, fallbackMax)
	if maxConns < 1 || maxConns > 100 {
		env.Invalid(maxKey, "must be between 1 and 100")
		maxConns = defaultMax
	}

	neonTarget := provider == ProviderNeon || IsNeonHost(dsn)
	defaultMin := min(2, maxConns)
	defaultIdle := defaultIdleTime
	if neonTarget {
		// Let idle pooled connections close so serverless Neon computes can
		// suspend cleanly and stay well within project connection budgets.
		defaultMin = 0
		defaultIdle = defaultNeonIdleTime
	}

	minConns := env.Int(minKey, env.Int("DB_POOL_MIN_CONNS", defaultMin))
	if minConns < 0 || minConns > maxConns {
		env.Invalid(minKey, fmt.Sprintf("must be between 0 and %d", maxConns))
		minConns = defaultMin
	}

	maxLifetime := env.Duration("DB_POOL_MAX_CONN_LIFETIME", defaultLifetime)
	if maxLifetime <= 0 {
		env.Invalid("DB_POOL_MAX_CONN_LIFETIME", "must be positive")
		maxLifetime = defaultLifetime
	}
	maxIdle := env.Duration("DB_POOL_MAX_CONN_IDLE_TIME", defaultIdle)
	if maxIdle <= 0 {
		env.Invalid("DB_POOL_MAX_CONN_IDLE_TIME", "must be positive")
		maxIdle = defaultIdle
	}
	healthPeriod := env.Duration("DB_POOL_HEALTH_CHECK_PERIOD", defaultHealthPeriod)
	if healthPeriod <= 0 {
		env.Invalid("DB_POOL_HEALTH_CHECK_PERIOD", "must be positive")
		healthPeriod = defaultHealthPeriod
	}
	connectTimeout := env.Duration("DB_CONNECT_TIMEOUT", defaultConnectTimeout)
	if connectTimeout <= 0 {
		env.Invalid("DB_CONNECT_TIMEOUT", "must be positive")
		connectTimeout = defaultConnectTimeout
	}

	return Config{
		URL:                   dsn,
		MaxConns:              int32(maxConns),
		MinConns:              int32(minConns),
		MaxConnLifetime:       maxLifetime,
		MaxConnLifetimeJitter: defaultLifetimeJitter,
		MaxConnIdleTime:       maxIdle,
		HealthCheckPeriod:     healthPeriod,
		ConnectTimeout:        connectTimeout,
	}
}

// NewPool creates a connection pool of up to maxConns connections to the
// database at dsn, and checks that the database is reachable before returning it.
func NewPool(ctx context.Context, dsn string, maxConns int32) (*pgxpool.Pool, error) {
	minConns := min(2, maxConns)
	if IsNeonHost(dsn) {
		minConns = 0
	}
	return NewPoolWithConfig(ctx, Config{
		URL:      dsn,
		MaxConns: maxConns,
		MinConns: minConns,
	})
}

// NewPoolWithConfig creates a pgx connection pool from cfg, verifies initial
// connectivity with Ping, and ensures partial pools are closed on failure.
func NewPoolWithConfig(ctx context.Context, cfg Config) (*pgxpool.Pool, error) {
	if strings.TrimSpace(cfg.URL) == "" {
		return nil, errors.New("postgres: database URL is required")
	}
	if cfg.MaxConns < 0 {
		return nil, fmt.Errorf("postgres: maxConns must be >= 0 (got %d)", cfg.MaxConns)
	}
	maxConns := cmp.Or(cfg.MaxConns, defaultMaxConns)
	if cfg.MinConns < 0 || cfg.MinConns > maxConns {
		return nil, fmt.Errorf("postgres: minConns (%d) must be between 0 and maxConns (%d)", cfg.MinConns, maxConns)
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("postgres: context error: %w", err)
	}
	if err := validateDSN(cfg.URL); err != nil {
		return nil, fmt.Errorf("postgres: parse dsn (%s): %w", RedactDSN(cfg.URL), err)
	}

	poolCfg, err := pgxpool.ParseConfig(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("postgres: parse dsn (%s): %w", RedactDSN(cfg.URL), sanitizeErr(err, cfg.URL))
	}

	connectTimeout := cmp.Or(cfg.ConnectTimeout, defaultConnectTimeout)
	poolCfg.MaxConns = maxConns
	poolCfg.MinConns = cfg.MinConns
	poolCfg.MaxConnLifetime = cmp.Or(cfg.MaxConnLifetime, defaultLifetime)
	poolCfg.MaxConnLifetimeJitter = cmp.Or(cfg.MaxConnLifetimeJitter, defaultLifetimeJitter)
	poolCfg.MaxConnIdleTime = cmp.Or(cfg.MaxConnIdleTime, defaultIdleTime)
	poolCfg.HealthCheckPeriod = cmp.Or(cfg.HealthCheckPeriod, defaultHealthPeriod)
	// Allow enough time for serverless Postgres cold-start compute resume.
	poolCfg.ConnConfig.ConnectTimeout = connectTimeout
	// A span for every query, in the trace that ran it.
	poolCfg.ConnConfig.Tracer = queryTracer{}

	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("postgres: create pool (%s): %w", RedactDSN(cfg.URL), sanitizeErr(err, cfg.URL))
	}

	// The pool connects lazily. Ping now, so a bad DSN or a database that is
	// down fails at startup, instead of on the first request.
	pingCtx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres: ping (%s): %w", RedactDSN(cfg.URL), sanitizeErr(err, cfg.URL))
	}
	return pool, nil
}

// VerifyConnection initializes a pool from cfg, verifies reachability,
// queries database identity/version/recovery/SSL status without exposing
// credentials, validates expectedDB when non-empty, and closes cleanly.
func VerifyConnection(ctx context.Context, cfg Config, expectedDB string) (VerifyResult, error) {
	pool, err := NewPoolWithConfig(ctx, cfg)
	if err != nil {
		return VerifyResult{}, err
	}
	defer pool.Close()

	verifyCtx, cancel := context.WithTimeout(ctx, cmp.Or(cfg.ConnectTimeout, defaultConnectTimeout))
	defer cancel()

	pc, err := pool.Acquire(verifyCtx)
	if err != nil {
		return VerifyResult{}, fmt.Errorf("postgres: acquire (%s): %w", RedactDSN(cfg.URL), sanitizeErr(err, cfg.URL))
	}
	defer pc.Release()

	var res VerifyResult
	if err := pc.QueryRow(verifyCtx, `
		SELECT
			current_database(),
			current_user,
			version(),
			pg_is_in_recovery()`).Scan(&res.Database, &res.User, &res.Version, &res.InRecovery); err != nil {
		return res, fmt.Errorf("postgres: identity check (%s): %w", RedactDSN(cfg.URL), sanitizeErr(err, cfg.URL))
	}

	if expectedDB != "" && res.Database != expectedDB {
		return res, fmt.Errorf("postgres: connected to database %q, want %q", res.Database, expectedDB)
	}

	// Inspect the actual client TLS socket rather than pg_stat_ssl, because
	// PgBouncer (-pooler) terminates client TLS before hopping to the compute.
	if tlsConn, ok := pc.Conn().PgConn().Conn().(*tls.Conn); ok {
		state := tlsConn.ConnectionState()
		res.SSLInUse = state.HandshakeComplete
		if state.Version != 0 {
			res.SSLProtocol = tls.VersionName(state.Version)
		}
	}
	if sslRequired(cfg.URL) && !res.SSLInUse {
		return res, fmt.Errorf("postgres: SSL required by %s, but client transport is not encrypted", RedactDSN(cfg.URL))
	}
	return res, nil
}

// VerifyAndLog runs VerifyConnection and logs safe non-secret diagnostics.
func VerifyAndLog(ctx context.Context, cfg Config, expectedDB, provider string, logger *slog.Logger) error {
	res, err := VerifyConnection(ctx, cfg, expectedDB)
	if err != nil {
		return err
	}
	logger.Info("database verified",
		"provider", cmp.Or(provider, "default"),
		"database", res.Database,
		"user", res.User,
		"version", res.Version,
		"in_recovery", res.InRecovery,
		"ssl_in_use", res.SSLInUse,
		"ssl_protocol", res.SSLProtocol,
	)
	return nil
}
