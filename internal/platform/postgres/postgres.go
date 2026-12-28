// Package postgres connects services to PostgreSQL through a pgx connection pool.
package postgres

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// NewPool creates a connection pool of up to maxConns connections to the
// database at dsn, and checks that the database is reachable before returning it.
func NewPool(ctx context.Context, dsn string, maxConns int32) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("postgres: parse dsn: %w", err)
	}

	// Pool sizing: a few warm connections, and a hard cap well below
	// Postgres's max_connections, so many replicas can share one server.
	cfg.MinConns = min(2, maxConns)
	cfg.MaxConns = maxConns

	// Recycle connections now and then, so load rebalances after a failover.
	// The jitter stops every connection from reconnecting at the same moment.
	cfg.MaxConnLifetime = time.Hour
	cfg.MaxConnLifetimeJitter = 5 * time.Minute
	cfg.MaxConnIdleTime = 15 * time.Minute
	cfg.HealthCheckPeriod = 30 * time.Second
	// Allow enough time for serverless Postgres cold-start compute resume.
	cfg.ConnConfig.ConnectTimeout = 10 * time.Second
	// A span for every query, in the trace that ran it.
	cfg.ConnConfig.Tracer = queryTracer{}

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("postgres: create pool: %w", err)
	}

	// The pool connects lazily. Ping now, so a bad DSN or a database that is
	// down fails at startup, instead of on the first request.
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres: ping: %w", err)
	}
	return pool, nil
}

// DirectDSN returns a direct (unpooled) connection string when dsn targets a
// Neon pooled endpoint (hostname first label ending in "-pooler" under
// ".neon.tech"), preserving credentials, database, port, and query options.
// For non-Neon or already-direct DSNs, dsn is returned unchanged.
func DirectDSN(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil || u.Host == "" {
		return dsn
	}
	host := u.Hostname()
	port := u.Port()
	if !strings.HasSuffix(strings.ToLower(host), ".neon.tech") {
		return dsn
	}
	first, rest, ok := strings.Cut(host, ".")
	if !ok || !strings.HasSuffix(strings.ToLower(first), "-pooler") {
		return dsn
	}
	directHost := first[:len(first)-len("-pooler")] + "." + rest
	if port != "" {
		u.Host = net.JoinHostPort(directHost, port)
	} else {
		u.Host = directHost
	}
	return u.String()
}
