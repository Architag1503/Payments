package postgres_test

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fiston-user/payments/internal/platform/config"
	"github.com/fiston-user/payments/internal/platform/postgres"
)

func mapEnv(vars map[string]string) *config.Env {
	return config.New(func(key string) (string, bool) {
		v, ok := vars[key]
		return v, ok
	})
}

func TestDirectDSN(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "neon pooled url",
			in:   "postgres://wallet_app:secret@ep-example-123456-pooler.c-1.us-east-2.aws.neon.tech/wallet?sslmode=require&channel_binding=require",
			want: "postgres://wallet_app:secret@ep-example-123456.c-1.us-east-2.aws.neon.tech/wallet?sslmode=require&channel_binding=require",
		},
		{
			name: "neon pooled url with port",
			in:   "postgresql://wallet_app:secret@ep-cool-rain-123456-pooler.us-east-2.aws.neon.tech:5432/wallet?sslmode=require",
			want: "postgresql://wallet_app:secret@ep-cool-rain-123456.us-east-2.aws.neon.tech:5432/wallet?sslmode=require",
		},
		{
			name: "neon already direct",
			in:   "postgres://wallet_owner:secret@ep-example-123456.c-1.us-east-2.aws.neon.tech/wallet?sslmode=require",
			want: "postgres://wallet_owner:secret@ep-example-123456.c-1.us-east-2.aws.neon.tech/wallet?sslmode=require",
		},
		{
			name: "local postgres unchanged",
			in:   "postgres://wallet_app:wallet_app@localhost:5432/wallet?sslmode=disable",
			want: "postgres://wallet_app:wallet_app@localhost:5432/wallet?sslmode=disable",
		},
		{
			name: "docker service unchanged",
			in:   "postgres://wallet_app:wallet_app@postgres:5432/wallet?sslmode=disable",
			want: "postgres://wallet_app:wallet_app@postgres:5432/wallet?sslmode=disable",
		},
		{
			name: "non-neon pooler host unchanged",
			in:   "postgres://user:pass@db-pooler.example.internal:5432/wallet",
			want: "postgres://user:pass@db-pooler.example.internal:5432/wallet",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := postgres.DirectDSN(tt.in); got != tt.want {
				t.Errorf("DirectDSN(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestRedactDSN(t *testing.T) {
	t.Parallel()

	secret := "p@ss:secret#123"
	raw := "postgres://wallet_app:" + url.QueryEscape(secret) + "@ep-example-123456-pooler.c-11.us-east-2.aws.neon.tech/wallet?sslmode=require"
	redacted := postgres.RedactDSN(raw)
	if strings.Contains(redacted, secret) || strings.Contains(redacted, url.QueryEscape(secret)) {
		t.Fatalf("RedactDSN leaked secret: %s", redacted)
	}
	if !strings.Contains(redacted, "wallet_app:") || !strings.Contains(redacted, "/wallet") {
		t.Fatalf("RedactDSN stripped useful non-secret context: %s", redacted)
	}
	if got := postgres.RedactDSN("://invalid"); got != "<redacted-database-url>" {
		t.Fatalf("RedactDSN invalid = %q", got)
	}
}

func TestBuildNeonURLAndWithDatabase(t *testing.T) {
	t.Parallel()

	specialPass := "p@ss:w/rd?#&%+! "
	q := url.Values{"sslmode": {"require"}, "channel_binding": {"require"}}
	built, err := postgres.BuildNeonURL(
		"ep-example-123456-pooler.c-11.us-east-2.aws.neon.tech",
		"wallet",
		"neondb_owner",
		specialPass,
		q,
	)
	if err != nil {
		t.Fatalf("BuildNeonURL: %v", err)
	}

	u, err := url.Parse(built)
	if err != nil {
		t.Fatalf("url.Parse(built): %v", err)
	}
	gotPass, ok := u.User.Password()
	if !ok || gotPass != specialPass {
		t.Fatalf("password round-trip = %q, want %q", gotPass, specialPass)
	}
	if u.Path != "/wallet" || u.Query().Get("sslmode") != "require" || u.Query().Get("channel_binding") != "require" {
		t.Fatalf("unexpected built URL parts: path=%q query=%q", u.Path, u.RawQuery)
	}

	rewritten, err := postgres.WithDatabase(
		built,
		"ep-example-123456.c-11.us-east-2.aws.neon.tech",
		"transfer",
	)
	if err != nil {
		t.Fatalf("WithDatabase: %v", err)
	}
	ru, _ := url.Parse(rewritten)
	if ru.Host != "ep-example-123456.c-11.us-east-2.aws.neon.tech" || ru.Path != "/transfer" {
		t.Fatalf("WithDatabase host/path = %q %q", ru.Host, ru.Path)
	}

	if _, err := postgres.BuildNeonURL("ep-example.c-11.us-east-2.aws.neon.tech", "auth", "user", "CHANGE_ME", nil); err == nil {
		t.Fatal("expected error for CHANGE_ME password")
	}
	if _, err := postgres.BuildNeonURL("ep-example.c-11.us-east-2.aws.neon.tech", "auth", "user", "secret", url.Values{"sslmode": {"disable"}}); err == nil {
		t.Fatal("expected error for sslmode=disable")
	}
}

func TestResolveServiceDSNs(t *testing.T) {
	t.Parallel()

	t.Run("default unspecified preserves compose service URL", func(t *testing.T) {
		t.Parallel()
		env := mapEnv(map[string]string{
			"WALLET_DATABASE_URL": "postgres://wallet_app:wallet_app@postgres:5432/wallet?sslmode=disable",
		})
		dsns := postgres.ResolveServiceDSNs(env, "wallet", false)
		if err := env.Err(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if dsns.RuntimeURL != "postgres://wallet_app:wallet_app@postgres:5432/wallet?sslmode=disable" {
			t.Fatalf("got runtime %q", dsns.RuntimeURL)
		}
		if dsns.MigrationURL != dsns.RuntimeURL {
			t.Fatalf("got migration %q", dsns.MigrationURL)
		}
	})

	t.Run("provider local ignores neon host leftovers and picks local", func(t *testing.T) {
		t.Parallel()
		env := mapEnv(map[string]string{
			"DATABASE_PROVIDER":           "local",
			"AUTH_DATABASE_URL":           "postgres://auth_app:secret@ep-example-pooler.c-11.us-east-2.aws.neon.tech/auth?sslmode=require",
			"AUTH_MIGRATION_DATABASE_URL": "postgres://auth_owner:secret@ep-example.c-11.us-east-2.aws.neon.tech/auth?sslmode=require",
			"NEON_POOLER_HOST":            "ep-example-pooler.c-11.us-east-2.aws.neon.tech",
			"PGUSER":                      "neondb_owner",
			"PGPASSWORD":                  "secret",
		})
		dsns := postgres.ResolveServiceDSNs(env, "auth", false)
		if err := env.Err(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if dsns.RuntimeURL != "postgres://auth_app:auth_app@localhost:5432/auth?sslmode=disable" {
			t.Fatalf("got runtime %q", dsns.RuntimeURL)
		}
		if dsns.MigrationURL != "postgres://auth_owner:auth_owner@localhost:5432/auth?sslmode=disable" {
			t.Fatalf("got migration %q", dsns.MigrationURL)
		}
	})

	t.Run("provider neon derives per-service URLs from shared host and credentials over localhost defaults", func(t *testing.T) {
		t.Parallel()
		env := mapEnv(map[string]string{
			"DATABASE_PROVIDER":     "neon",
			"TRANSFER_DATABASE_URL": "postgres://transfer_app:transfer_app@localhost:5432/transfer?sslmode=disable",
			"PGUSER":                "neondb_owner",
			"PGPASSWORD":            "p@ss:word#1",
			"NEON_POOLER_HOST":      "ep-example-123456-pooler.c-11.us-east-2.aws.neon.tech",
			"NEON_DIRECT_HOST":      "ep-example-123456.c-11.us-east-2.aws.neon.tech",
			"DATABASE_URL":          "postgres://neondb_owner:old@ep-example-123456-pooler.c-11.us-east-2.aws.neon.tech/neondb?sslmode=require&channel_binding=require",
		})
		dsns := postgres.ResolveServiceDSNs(env, "transfer", false)
		if err := env.Err(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		ru, _ := url.Parse(dsns.RuntimeURL)
		mu, _ := url.Parse(dsns.MigrationURL)
		du, _ := url.Parse(dsns.DirectURL)
		if ru.Host != "ep-example-123456-pooler.c-11.us-east-2.aws.neon.tech" || ru.Path != "/transfer" {
			t.Fatalf("runtime URL = %s", postgres.RedactDSN(dsns.RuntimeURL))
		}
		if pw, _ := ru.User.Password(); pw != "p@ss:word#1" {
			t.Fatalf("runtime password = %q, want p@ss:word#1", pw)
		}
		if mu.Host != "ep-example-123456.c-11.us-east-2.aws.neon.tech" || mu.Path != "/transfer" {
			t.Fatalf("migration URL = %s", postgres.RedactDSN(dsns.MigrationURL))
		}
		if du.Host != "ep-example-123456.c-11.us-east-2.aws.neon.tech" || du.Path != "/transfer" {
			t.Fatalf("direct URL = %s", postgres.RedactDSN(dsns.DirectURL))
		}
	})

	t.Run("provider neon prefers explicit least-privilege service URLs", func(t *testing.T) {
		t.Parallel()
		env := mapEnv(map[string]string{
			"DATABASE_PROVIDER":             "neon",
			"WALLET_DATABASE_URL":           "postgres://wallet_app:appsec@ep-example-123456-pooler.c-11.us-east-2.aws.neon.tech/wallet?sslmode=require",
			"WALLET_MIGRATION_DATABASE_URL": "postgres://wallet_owner:ownsec@ep-example-123456.c-11.us-east-2.aws.neon.tech/wallet?sslmode=require",
			"PGUSER":                        "neondb_owner",
			"PGPASSWORD":                    "other",
		})
		dsns := postgres.ResolveServiceDSNs(env, "wallet", true)
		if err := env.Err(); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !strings.Contains(dsns.RuntimeURL, "wallet_app:") || !strings.Contains(dsns.MigrationURL, "wallet_owner:") {
			t.Fatalf("expected least-privilege roles to win: runtime=%s migrate=%s",
				postgres.RedactDSN(dsns.RuntimeURL), postgres.RedactDSN(dsns.MigrationURL))
		}
	})

	t.Run("rejects pooled endpoint for migrations", func(t *testing.T) {
		t.Parallel()
		env := mapEnv(map[string]string{
			"DATABASE_PROVIDER":           "neon",
			"AUTH_MIGRATION_DATABASE_URL": "postgres://auth_owner:sec@ep-example-123456-pooler.c-11.us-east-2.aws.neon.tech/auth?sslmode=require",
		})
		_ = postgres.ResolveServiceDSNs(env, "auth", true)
		if err := env.Err(); err == nil || !strings.Contains(err.Error(), "-pooler") {
			t.Fatalf("expected -pooler migration error, got %v", err)
		}
	})
}

func TestLoadPoolConfig(t *testing.T) {
	t.Parallel()

	env := mapEnv(map[string]string{
		"WALLET_DB_MAX_CONNS":        "8",
		"DB_POOL_MAX_CONN_IDLE_TIME": "3m",
		"DB_CONNECT_TIMEOUT":         "7s",
	})
	cfg := postgres.LoadPoolConfig(env, "WALLET_", postgres.ProviderNeon, "", 10)
	if err := env.Err(); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.MaxConns != 8 || cfg.MinConns != 0 || cfg.MaxConnIdleTime != 3*time.Minute || cfg.ConnectTimeout != 7*time.Second {
		t.Fatalf("unexpected pool cfg: %+v", cfg)
	}

	localEnv := mapEnv(nil)
	localCfg := postgres.LoadPoolConfig(localEnv, "AUTH_", postgres.ProviderLocal, "", 10)
	if localCfg.MaxConns != 10 || localCfg.MinConns != 2 {
		t.Fatalf("unexpected local pool cfg: %+v", localCfg)
	}
}

func TestNewPoolWithConfigErrorsAndTimeouts(t *testing.T) {
	t.Parallel()

	// 1. Missing database URL.
	if _, err := postgres.NewPoolWithConfig(t.Context(), postgres.Config{}); err == nil {
		t.Fatal("expected error for missing database URL")
	}

	// 2. Invalid database URL (must not leak password).
	secret := "TopSecretPass99!"
	badURL := "http://user:" + secret + "@localhost:5432/wallet"
	if _, err := postgres.NewPoolWithConfig(t.Context(), postgres.Config{URL: badURL}); err == nil {
		t.Fatal("expected error for invalid URL scheme")
	} else if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaked password: %v", err)
	}

	// 3. Invalid pool bounds.
	if _, err := postgres.NewPoolWithConfig(t.Context(), postgres.Config{
		URL:      "postgres://user:pass@localhost:5432/wallet?sslmode=disable",
		MaxConns: 2,
		MinConns: 5,
	}); err == nil {
		t.Fatal("expected error when minConns > maxConns")
	}

	// 4. Connection refusal / closed port (pool init failure).
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := closedLn.Addr().String()
	closedLn.Close()

	if _, err := postgres.NewPoolWithConfig(t.Context(), postgres.Config{
		URL:            "postgres://wallet_app:" + secret + "@" + closedAddr + "/wallet?sslmode=disable",
		MaxConns:       2,
		ConnectTimeout: time.Second,
	}); err == nil {
		t.Fatal("expected error connecting to closed port")
	} else if strings.Contains(err.Error(), secret) {
		t.Fatalf("ping error leaked password: %v", err)
	}

	// 5. Connection timeout against stalled TCP listener.
	stallLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer stallLn.Close()
	go func() {
		for {
			c, err := stallLn.Accept()
			if err != nil {
				return
			}
			// Keep connection open until server closes on test exit.
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(io.Discard, conn)
			}(c)
		}
	}()

	start := time.Now()
	_, err = postgres.NewPoolWithConfig(t.Context(), postgres.Config{
		URL:            "postgres://wallet_app:pass@" + stallLn.Addr().String() + "/wallet?sslmode=disable",
		MaxConns:       2,
		ConnectTimeout: 120 * time.Millisecond,
	})
	if err == nil {
		t.Fatal("expected timeout connecting to stalled socket")
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("connect timeout took too long: %s", time.Since(start))
	}

	// 6. Context cancellation before pool init.
	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := postgres.NewPoolWithConfig(canceledCtx, postgres.Config{
		URL: "postgres://wallet_app:pass@127.0.0.1:5432/wallet?sslmode=disable",
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestVerifyConnectionAndGracefulShutdownFakeWire(t *testing.T) {
	t.Parallel()

	// Unit test with an in-process minimal PGv3 wire responder (not a real Neon test).
	srv := startFakePGServer(t, "wallet", "wallet_app", "PostgreSQL 18.0 (unit-test)")
	cfg := postgres.Config{
		URL:            "postgres://wallet_app:wallet_app@" + srv + "/wallet?sslmode=disable",
		MaxConns:       2,
		MinConns:       0,
		ConnectTimeout: 2 * time.Second,
	}

	res, err := postgres.VerifyConnection(t.Context(), cfg, "wallet")
	if err != nil {
		t.Fatalf("VerifyConnection: %v", err)
	}
	if res.Database != "wallet" || res.User != "wallet_app" || !strings.Contains(res.Version, "18.0") || res.InRecovery {
		t.Fatalf("unexpected VerifyResult: %+v", res)
	}

	if _, err := postgres.VerifyConnection(t.Context(), cfg, "auth"); err == nil {
		t.Fatal("expected error when connected database mismatches expectedDB")
	}

	pool, err := postgres.NewPoolWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatalf("NewPoolWithConfig: %v", err)
	}
	pool.Close()
	if _, err := pool.Acquire(t.Context()); err == nil {
		t.Fatal("expected Acquire to fail after graceful pool.Close()")
	}
}

func startFakePGServer(t *testing.T, dbName, userName, pgVersion string) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveFakePGConn(conn, dbName, userName, pgVersion)
		}
	}()
	return ln.Addr().String()
}

func serveFakePGConn(conn net.Conn, dbName, userName, pgVersion string) {
	defer conn.Close()
	r := bufio.NewReader(conn)

	// Read StartupMessage (or SSLRequest).
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return
	}
	msgLen := int(binary.BigEndian.Uint32(lenBuf[:]))
	if msgLen < 8 || msgLen > 4096 {
		return
	}
	startup := make([]byte, msgLen-4)
	if _, err := io.ReadFull(r, startup); err != nil {
		return
	}
	if binary.BigEndian.Uint32(startup[:4]) == 80877103 { // SSLRequest
		_, _ = conn.Write([]byte{'N'})
		if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
			return
		}
		msgLen = int(binary.BigEndian.Uint32(lenBuf[:]))
		startup = make([]byte, msgLen-4)
		if _, err := io.ReadFull(r, startup); err != nil {
			return
		}
	}

	// Send AuthenticationOk, ParameterStatus, BackendKeyData, ReadyForQuery.
	writePGMsg(conn, 'R', []byte{0, 0, 0, 0})
	writeParam := func(k, v string) {
		var b []byte
		b = append(b, k...)
		b = append(b, 0)
		b = append(b, v...)
		b = append(b, 0)
		writePGMsg(conn, 'S', b)
	}
	writeParam("server_version", "18.0")
	writeParam("client_encoding", "UTF8")
	writeParam("DateStyle", "ISO, MDY")
	writeParam("integer_datetimes", "on")
	writeParam("standard_conforming_strings", "on")
	writePGMsg(conn, 'K', []byte{0, 0, 0, 1, 0, 0, 0, 1})
	writePGMsg(conn, 'Z', []byte{'I'})

	var lastSQL string
	for {
		tbyte, err := r.ReadByte()
		if err != nil {
			return
		}
		if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
			return
		}
		plen := int(binary.BigEndian.Uint32(lenBuf[:])) - 4
		if plen < 0 || plen > 65536 {
			return
		}
		payload := make([]byte, plen)
		if _, err := io.ReadFull(r, payload); err != nil {
			return
		}

		switch tbyte {
		case 'X': // Terminate
			return
		case 'Q': // Simple query (used by pgx Ping: ";")
			sqlText := strings.TrimSpace(strings.TrimSuffix(string(payload), "\x00"))
			if sqlText == "" || sqlText == ";" {
				writePGMsg(conn, 'I', nil)
			} else {
				sendQueryRows(conn, sqlText, dbName, userName, pgVersion)
			}
			writePGMsg(conn, 'Z', []byte{'I'})
		case 'P': // Parse
			if idx := strings.IndexByte(string(payload), 0); idx >= 0 {
				rest := payload[idx+1:]
				if qend := strings.IndexByte(string(rest), 0); qend >= 0 {
					lastSQL = string(rest[:qend])
				}
			}
			writePGMsg(conn, '1', nil) // ParseComplete
		case 'D': // Describe
			writePGMsg(conn, 't', []byte{0, 0}) // ParameterDescription (0 params)
			sendRowDesc(conn, lastSQL)
		case 'B': // Bind
			writePGMsg(conn, '2', nil) // BindComplete
		case 'E': // Execute
			sendDataRowAndComplete(conn, lastSQL, dbName, userName, pgVersion)
		case 'C': // Close
			writePGMsg(conn, '3', nil)
		case 'S': // Sync
			writePGMsg(conn, 'Z', []byte{'I'})
		}
	}
}

func writePGMsg(w io.Writer, typ byte, payload []byte) {
	hdr := make([]byte, 5+len(payload))
	hdr[0] = typ
	binary.BigEndian.PutUint32(hdr[1:5], uint32(4+len(payload)))
	copy(hdr[5:], payload)
	_, _ = w.Write(hdr)
}

type fakeCol struct {
	name string
	oid  uint32
	val  string
}

func columnsForSQL(sqlText, dbName, userName, pgVersion string) []fakeCol {
	if strings.Contains(sqlText, "pg_stat_ssl") {
		return []fakeCol{
			{"ssl", 16, "f"},
			{"version", 25, ""},
		}
	}
	return []fakeCol{
		{"current_database", 25, dbName},
		{"current_user", 25, userName},
		{"version", 25, pgVersion},
		{"pg_is_in_recovery", 16, "f"},
	}
}

func sendRowDesc(w io.Writer, sqlText string) {
	cols := columnsForSQL(sqlText, "", "", "")
	var b []byte
	var cnt [2]byte
	binary.BigEndian.PutUint16(cnt[:], uint16(len(cols)))
	b = append(b, cnt[:]...)
	for _, c := range cols {
		b = append(b, c.name...)
		b = append(b, 0)
		var meta [18]byte
		binary.BigEndian.PutUint32(meta[6:10], c.oid)
		binary.BigEndian.PutUint16(meta[10:12], 0xffff) // varlen
		binary.BigEndian.PutUint32(meta[12:16], 0xffffffff)
		b = append(b, meta[:]...)
	}
	writePGMsg(w, 'T', b)
}

func sendDataRowAndComplete(w io.Writer, sqlText, dbName, userName, pgVersion string) {
	cols := columnsForSQL(sqlText, dbName, userName, pgVersion)
	var b []byte
	var cnt [2]byte
	binary.BigEndian.PutUint16(cnt[:], uint16(len(cols)))
	b = append(b, cnt[:]...)
	for _, c := range cols {
		var l [4]byte
		binary.BigEndian.PutUint32(l[:], uint32(len(c.val)))
		b = append(b, l[:]...)
		b = append(b, c.val...)
	}
	writePGMsg(w, 'D', b)
	writePGMsg(w, 'C', append([]byte("SELECT 1"), 0))
}

func sendQueryRows(w io.Writer, sqlText, dbName, userName, pgVersion string) {
	sendRowDesc(w, sqlText)
	sendDataRowAndComplete(w, sqlText, dbName, userName, pgVersion)
}
