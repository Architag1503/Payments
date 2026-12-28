package postgres

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strings"

	"github.com/fiston-user/payments/internal/platform/config"
)

const (
	// ProviderLocal selects local PostgreSQL (Docker Compose / localhost).
	ProviderLocal = "local"
	// ProviderNeon selects managed Neon PostgreSQL.
	ProviderNeon = "neon"
	// DefaultLocalHost is the host:port used when synthesizing local DSNs.
	DefaultLocalHost = "localhost:5432"
)

// ServiceDSNs holds the resolved connection strings for one microservice.
type ServiceDSNs struct {
	Provider     string // "", "local", or "neon"
	RuntimeURL   string
	MigrationURL string
	DirectURL    string
}

// RedactDSN returns dsn with any password replaced by a redaction mask so it
// can be safely included in error messages or diagnostics.
func RedactDSN(dsn string) string {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "<redacted-database-url>"
	}
	return u.Redacted()
}

// IsNeonHost reports whether dsn targets a Neon hostname (*.neon.tech).
func IsNeonHost(dsn string) bool {
	u, err := url.Parse(strings.TrimSpace(dsn))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "neon.tech" || strings.HasSuffix(host, ".neon.tech")
}

// IsPooledNeonDSN reports whether dsn targets a Neon PgBouncer pooler endpoint
// (first DNS label ending in "-pooler" under ".neon.tech").
func IsPooledNeonDSN(dsn string) bool {
	u, err := url.Parse(strings.TrimSpace(dsn))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if !strings.HasSuffix(host, ".neon.tech") {
		return false
	}
	first, _, ok := strings.Cut(host, ".")
	return ok && strings.HasSuffix(first, "-pooler")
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

// BuildNeonURL safely constructs a SSL-enabled PostgreSQL connection URL using
// net/url so passwords with special characters are properly percent-encoded.
func BuildNeonURL(host, database, user, password string, query url.Values) (string, error) {
	host = strings.TrimSpace(host)
	database = strings.TrimPrefix(strings.TrimSpace(database), "/")
	user = strings.TrimSpace(user)

	switch {
	case isUnset(host):
		return "", errors.New("neon host is required")
	case strings.ContainsAny(host, "/?#@ \t\r\n") || strings.Contains(host, "://"):
		return "", fmt.Errorf("invalid neon host %q", host)
	case isUnset(database) || strings.ContainsAny(database, "/?# \t\r\n"):
		return "", fmt.Errorf("invalid database name %q", database)
	case isUnset(user):
		return "", errors.New("database user is required")
	case isUnset(password):
		return "", errors.New("database password is required")
	}

	q := cloneValues(query)
	if err := ensureNeonSSL(q); err != nil {
		return "", err
	}

	u := &url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(user, password),
		Host:     host,
		Path:     "/" + database,
		RawQuery: q.Encode(),
	}
	return u.String(), nil
}

// WithDatabase rewrites baseDSN to target database (and optionally hostOverride)
// using net/url, preserving credentials, escaping, and query parameters.
func WithDatabase(baseDSN, hostOverride, database string) (string, error) {
	trimmed := strings.TrimSpace(baseDSN)
	if isUnset(trimmed) {
		return "", errors.New("base database URL is required")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", errors.New("invalid base database URL syntax")
	}
	scheme := strings.ToLower(u.Scheme)
	if (scheme != "postgres" && scheme != "postgresql") || u.Host == "" {
		return "", errors.New("base database URL must use postgres:// or postgresql:// with a host")
	}
	database = strings.TrimPrefix(strings.TrimSpace(database), "/")
	if database == "" || strings.ContainsAny(database, "/?# \t\r\n") {
		return "", fmt.Errorf("invalid database name %q", database)
	}
	if u.User != nil {
		if pw, ok := u.User.Password(); ok && strings.EqualFold(strings.TrimSpace(pw), "CHANGE_ME") {
			return "", errors.New("base database URL contains placeholder password")
		}
	}
	if h := strings.TrimSpace(hostOverride); h != "" && !strings.EqualFold(h, "CHANGE_ME") {
		if strings.ContainsAny(h, "/?#@ \t\r\n") || strings.Contains(h, "://") {
			return "", fmt.Errorf("invalid host override %q", h)
		}
		u.Host = h
	}
	u.Scheme = "postgres"
	u.Path = "/" + database
	if IsNeonHost(u.String()) {
		q := u.Query()
		if err := ensureNeonSSL(q); err != nil {
			return "", err
		}
		u.RawQuery = q.Encode()
	}
	return u.String(), nil
}

// ResolveServiceDSNs resolves runtime, migration, and direct PostgreSQL URLs
// for service while preserving local Docker Compose / Helm compatibility and
// optional DATABASE_PROVIDER ("local" or "neon") selection.
func ResolveServiceDSNs(env *config.Env, service string, migrateOnly bool) ServiceDSNs {
	prefix := strings.ToUpper(service) + "_"
	provider := env.OneOf("DATABASE_PROVIDER", "", "", ProviderLocal, ProviderNeon)

	runtimeKey := prefix + "DATABASE_URL"
	migrateKey := prefix + "MIGRATION_DATABASE_URL"
	directKey := prefix + "DIRECT_DATABASE_URL"

	runtimeRaw := env.String(runtimeKey, "")
	migrateRaw := env.String(migrateKey, "")
	directRaw := env.String(directKey, "")

	pgUser := env.String("PGUSER", "")
	pgPass := env.String("PGPASSWORD", "")
	poolerHost := env.String("NEON_POOLER_HOST", "")
	directHost := env.String("NEON_DIRECT_HOST", "")
	baseURL := env.String("DATABASE_URL", "")
	baseUnpooledURL := env.String("DATABASE_URL_UNPOOLED", "")

	out := ServiceDSNs{Provider: provider}

	switch provider {
	case ProviderLocal:
		if !isUnset(runtimeRaw) && !IsNeonHost(runtimeRaw) {
			out.RuntimeURL = runtimeRaw
		} else {
			out.RuntimeURL = localServiceDSN(service, service+"_app")
		}

		if !isUnset(migrateRaw) && !IsNeonHost(migrateRaw) {
			out.MigrationURL = migrateRaw
		} else if !isUnset(runtimeRaw) && !IsNeonHost(runtimeRaw) {
			out.MigrationURL = runtimeRaw
		} else {
			out.MigrationURL = localServiceDSN(service, service+"_owner")
		}

		if !isUnset(directRaw) && !IsNeonHost(directRaw) {
			out.DirectURL = directRaw
		} else {
			out.DirectURL = out.RuntimeURL
		}

	case ProviderNeon:
		if !isUnset(runtimeRaw) && IsNeonHost(runtimeRaw) {
			out.RuntimeURL = runtimeRaw
		} else {
			derived, ok, err := deriveNeonServiceDSN(service, poolerHost, pgUser, pgPass, baseURL)
			if err != nil {
				if !migrateOnly {
					env.Invalid(runtimeKey, err.Error())
				}
			} else if ok {
				out.RuntimeURL = derived
			}
		}

		if !isUnset(migrateRaw) && IsNeonHost(migrateRaw) {
			out.MigrationURL = migrateRaw
		} else if derived, ok, err := deriveNeonServiceDSN(service, directHost, pgUser, pgPass, baseUnpooledURL, baseURL); err != nil {
			if migrateOnly {
				env.Invalid(migrateKey, err.Error())
			}
		} else if ok {
			out.MigrationURL = DirectDSN(derived)
		} else if out.RuntimeURL != "" {
			out.MigrationURL = DirectDSN(out.RuntimeURL)
		}

		if !isUnset(directRaw) && IsNeonHost(directRaw) {
			out.DirectURL = directRaw
		} else if !isUnset(directHost) && out.RuntimeURL != "" {
			if u, err := WithDatabase(out.RuntimeURL, directHost, service); err == nil {
				out.DirectURL = DirectDSN(u)
			} else {
				out.DirectURL = DirectDSN(out.RuntimeURL)
			}
		} else if out.RuntimeURL != "" {
			out.DirectURL = DirectDSN(out.RuntimeURL)
		}

		if !migrateOnly && out.RuntimeURL == "" {
			env.Invalid(runtimeKey, "required for DATABASE_PROVIDER=neon (set "+runtimeKey+", NEON_POOLER_HOST/PGUSER/PGPASSWORD, or DATABASE_URL)")
		}
		if migrateOnly && out.MigrationURL == "" {
			env.Invalid(migrateKey, "required for migrations under DATABASE_PROVIDER=neon (set "+migrateKey+", NEON_DIRECT_HOST/PGUSER/PGPASSWORD, or DATABASE_URL_UNPOOLED)")
		}

	default:
		if !isUnset(runtimeRaw) {
			out.RuntimeURL = runtimeRaw
		} else if derived, ok, err := deriveNeonServiceDSN(service, poolerHost, pgUser, pgPass, baseURL); err == nil && ok {
			out.RuntimeURL = derived
		}

		if !isUnset(migrateRaw) {
			out.MigrationURL = migrateRaw
		} else if derived, ok, err := deriveNeonServiceDSN(service, directHost, pgUser, pgPass, baseUnpooledURL); err == nil && ok && (!isUnset(directHost) || !isUnset(baseUnpooledURL)) {
			out.MigrationURL = DirectDSN(derived)
		} else if out.RuntimeURL != "" {
			out.MigrationURL = DirectDSN(out.RuntimeURL)
		}

		if !isUnset(directRaw) {
			out.DirectURL = directRaw
		} else if !isUnset(directHost) && out.RuntimeURL != "" {
			if u, err := WithDatabase(out.RuntimeURL, directHost, service); err == nil {
				out.DirectURL = DirectDSN(u)
			} else {
				out.DirectURL = DirectDSN(out.RuntimeURL)
			}
		} else if out.RuntimeURL != "" {
			out.DirectURL = DirectDSN(out.RuntimeURL)
		}

		if !migrateOnly && out.RuntimeURL == "" {
			if strings.EqualFold(runtimeRaw, "CHANGE_ME") {
				env.Invalid(runtimeKey, "contains placeholder CHANGE_ME")
			} else {
				env.Invalid(runtimeKey, "required, but not set")
			}
		}
		if migrateOnly && out.MigrationURL == "" {
			if strings.EqualFold(migrateRaw, "CHANGE_ME") {
				env.Invalid(migrateKey, "contains placeholder CHANGE_ME")
			} else {
				env.Invalid(migrateKey, "required when "+runtimeKey+" is not set")
			}
		}
	}

	if !migrateOnly && out.RuntimeURL != "" {
		if err := validateDSN(out.RuntimeURL); err != nil {
			env.Invalid(runtimeKey, err.Error())
		}
	}
	if out.MigrationURL != "" && (migrateOnly || !isUnset(migrateRaw)) {
		if err := validateDSN(out.MigrationURL); err != nil {
			env.Invalid(migrateKey, err.Error())
		} else if IsPooledNeonDSN(out.MigrationURL) {
			env.Invalid(migrateKey, "migrations require a direct (unpooled) endpoint, not a -pooler host")
		}
	}
	if out.DirectURL != "" && !isUnset(directRaw) {
		if err := validateDSN(out.DirectURL); err != nil {
			env.Invalid(directKey, err.Error())
		}
	}
	return out
}

func deriveNeonServiceDSN(service, hostOverride, pgUser, pgPass string, fallbacks ...string) (string, bool, error) {
	query := firstQuery(fallbacks...)

	// When shared Neon host/user/password are configured, build via net/url.
	if !isUnset(hostOverride) && !isUnset(pgUser) && !isUnset(pgPass) {
		u, err := BuildNeonURL(hostOverride, service, pgUser, pgPass, query)
		return u, err == nil, err
	}

	for _, candidate := range fallbacks {
		if isUnset(candidate) {
			continue
		}
		rewritten, err := WithDatabase(candidate, hostOverride, service)
		if err != nil {
			return "", false, err
		}
		// Apply shared PGUSER / PGPASSWORD overrides cleanly when supplied.
		if !isUnset(pgUser) || !isUnset(pgPass) {
			u, _ := url.Parse(rewritten)
			user := ""
			pass := ""
			if u.User != nil {
				user = u.User.Username()
				pass, _ = u.User.Password()
			}
			if !isUnset(pgUser) {
				user = strings.TrimSpace(pgUser)
			}
			if !isUnset(pgPass) {
				pass = strings.TrimSpace(pgPass)
			}
			if user != "" {
				u.User = url.UserPassword(user, pass)
				rewritten = u.String()
			}
		}
		return rewritten, true, nil
	}

	// Shared partial config without fallback URL: report exact missing piece cleanly.
	if !isUnset(hostOverride) || !isUnset(pgUser) || !isUnset(pgPass) {
		if isUnset(hostOverride) {
			return "", false, errors.New("NEON_POOLER_HOST or NEON_DIRECT_HOST is required")
		}
		if isUnset(pgUser) {
			return "", false, errors.New("PGUSER is required")
		}
		return "", false, errors.New("PGPASSWORD is required")
	}
	return "", false, nil
}

func localServiceDSN(service, role string) string {
	u := &url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(role, role),
		Host:     DefaultLocalHost,
		Path:     "/" + service,
		RawQuery: "sslmode=disable",
	}
	return u.String()
}

func validateDSN(dsn string) error {
	u, err := url.Parse(strings.TrimSpace(dsn))
	if err != nil {
		return errors.New("invalid database URL syntax")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "postgres" && scheme != "postgresql" {
		return fmt.Errorf("unsupported URL scheme %q (expected postgres or postgresql)", u.Scheme)
	}
	if u.Host == "" {
		return errors.New("database host is required")
	}
	if strings.TrimPrefix(u.Path, "/") == "" {
		return errors.New("database name is required in URL path")
	}
	if strings.Contains(strings.ToUpper(u.Host), "CHANGE_ME") {
		return errors.New("contains placeholder host CHANGE_ME")
	}
	if u.User != nil {
		if strings.EqualFold(strings.TrimSpace(u.User.Username()), "CHANGE_ME") {
			return errors.New("contains placeholder user CHANGE_ME")
		}
		if pw, ok := u.User.Password(); ok && strings.EqualFold(strings.TrimSpace(pw), "CHANGE_ME") {
			return errors.New("contains placeholder password CHANGE_ME")
		}
	}
	if IsNeonHost(dsn) {
		sslmode := strings.ToLower(u.Query().Get("sslmode"))
		if sslmode == "disable" || sslmode == "allow" {
			return fmt.Errorf("neon connections require SSL (got sslmode=%q)", sslmode)
		}
	}
	return nil
}

func ensureNeonSSL(q url.Values) error {
	sslmode := strings.ToLower(q.Get("sslmode"))
	if sslmode == "" {
		q.Set("sslmode", "require")
		return nil
	}
	if sslmode == "disable" || sslmode == "allow" {
		return fmt.Errorf("neon requires SSL (sslmode=%q is not allowed)", sslmode)
	}
	return nil
}

func sslRequired(dsn string) bool {
	u, err := url.Parse(strings.TrimSpace(dsn))
	if err != nil {
		return false
	}
	mode := strings.ToLower(u.Query().Get("sslmode"))
	return slices.Contains([]string{"require", "verify-ca", "verify-full"}, mode)
}

func firstQuery(dsns ...string) url.Values {
	for _, raw := range dsns {
		if isUnset(raw) {
			continue
		}
		if u, err := url.Parse(strings.TrimSpace(raw)); err == nil && u.RawQuery != "" {
			return u.Query()
		}
	}
	return nil
}

func cloneValues(in url.Values) url.Values {
	out := url.Values{}
	for k, vs := range in {
		out[k] = append([]string(nil), vs...)
	}
	return out
}

func isUnset(v string) bool {
	t := strings.TrimSpace(v)
	return t == "" || strings.EqualFold(t, "CHANGE_ME")
}

func sanitizeErr(err error, dsn string) error {
	if err == nil || dsn == "" {
		return err
	}
	msg := err.Error()
	redacted := RedactDSN(dsn)
	if redacted != "" && strings.Contains(msg, dsn) {
		msg = strings.ReplaceAll(msg, dsn, redacted)
	}
	if u, parseErr := url.Parse(strings.TrimSpace(dsn)); parseErr == nil && u.User != nil {
		if pw, ok := u.User.Password(); ok && pw != "" {
			escaped := url.QueryEscape(pw)
			if strings.Contains(msg, pw) {
				msg = strings.ReplaceAll(msg, pw, "***")
			}
			if escaped != pw && strings.Contains(msg, escaped) {
				msg = strings.ReplaceAll(msg, escaped, "***")
			}
		}
	}
	if msg == err.Error() {
		return err
	}
	return errors.New(msg)
}
