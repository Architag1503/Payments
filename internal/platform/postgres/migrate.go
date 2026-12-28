package postgres

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"strings"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/pgx/v5" // the pgx5:// driver
	"github.com/golang-migrate/migrate/v4/source/iofs"
)

// Migrate applies the migrations that the database at dsn doesn't have yet,
// and returns its version. Many instances can run it at once: golang-migrate
// holds a Postgres advisory lock while it works, so only one of them does.
func Migrate(dsn string, migrations fs.FS) (uint, error) {
	if strings.TrimSpace(dsn) == "" {
		return 0, errors.New("migrate: database URL is required")
	}
	if err := validateDSN(dsn); err != nil {
		return 0, fmt.Errorf("migrate: parse dsn (%s): %w", RedactDSN(dsn), err)
	}
	if IsPooledNeonDSN(dsn) {
		return 0, fmt.Errorf("migrate: %s targets a pooled -pooler endpoint; use a direct connection URL for migrations", RedactDSN(dsn))
	}
	src, err := iofs.New(migrations, ".")
	if err != nil {
		return 0, fmt.Errorf("migrate: read migrations: %w", err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		return 0, fmt.Errorf("migrate: parse dsn (%s): invalid URL", RedactDSN(dsn))
	}
	u.Scheme = "pgx5" // golang-migrate picks its driver by the URL's scheme
	pgx5DSN := u.String()
	m, err := migrate.NewWithSourceInstance("iofs", src, pgx5DSN)
	if err != nil {
		return 0, fmt.Errorf("migrate (%s): %w", RedactDSN(dsn), sanitizeErr(sanitizeErr(err, pgx5DSN), dsn))
	}
	defer m.Close()

	// Up is a no-op when there's nothing new: running it twice is safe.
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return 0, fmt.Errorf("migrate (%s): %w", RedactDSN(dsn), sanitizeErr(sanitizeErr(err, pgx5DSN), dsn))
	}
	version, _, err := m.Version()
	if err != nil {
		return 0, fmt.Errorf("migrate version (%s): %w", RedactDSN(dsn), sanitizeErr(sanitizeErr(err, pgx5DSN), dsn))
	}
	return version, nil
}
