# Episode 16 — Docker, CI and Deployment

1. **What was implemented**: Added multi-stage `Dockerfile` (`golang:1.26.11-alpine` -> `gcr.io/distroless/static-debian12:nonroot`), `.dockerignore`, embedded SQL migrations (`db/migrations.go`, `internal/platform/postgres/migrate.go`), `internal/platform/health` (`-healthcheck` flag + shutdown readiness draining), `staticcheck.conf`, `.github/workflows/ci.yml`, and full `app` Compose profile (`docker-compose.yml`).
2. **Why the feature is required**: Ships minimal, non-root, shell-less production containers with deterministic embedded schema migrations and an automated CI pipeline enforcing lint, race tests, image builds, and load thresholds.
3. **Architecture & design decisions**: Single parameterized `Dockerfile` builds any service via `--build-arg SERVICE=...`; `-migrate` runs as an explicit pre-start container (`*-migrate`) before service containers start with `read_only: true` and `cap_drop: [ALL]`.
4. **Important files**:
   - `Dockerfile`, `.dockerignore`, `docker-compose.yml`, `.github/workflows/ci.yml`, `staticcheck.conf`
   - `db/migrations.go`, `internal/platform/postgres/migrate.go`, `internal/platform/health/health.go` & `health_test.go`
5. **Important Go concepts**: `//go:embed */migrations/*.sql`, `io/fs.Sub`, `golang-migrate` `iofs` driver, `go:tool` (`staticcheck`), self-probing binary `-healthcheck`.
6. **Commands executed**:
   - `git merge --ff-only origin/ep16`, `go mod download`, `go vet ./...`, `go tool staticcheck ./...`, `make test`
   - `GATEWAY_IP_LIMIT=1000 docker compose --profile app up -d --build --wait`
   - `docker run --rm --add-host=host.docker.internal:host-gateway -v "${PWD}/loadtest:/loadtest" -e BASE_URL=http://host.docker.internal:8080 grafana/k6:2.4.0 run /loadtest/transfers.js`
7. **Tests performed**: `staticcheck` and `make test` passed; all 5 services built, migrated, and became healthy; `k6` load test passed all thresholds (`2,774` transfers, `0.00%` failed, `med 8 ms`, `p95 39 ms`, `p99 92 ms`, `max 185 ms`).
8. **Common errors & solutions**: `make loadtest` passes `-t` which fails in non-TTY background runners; invoking `docker run --rm ... grafana/k6:2.4.0` without `-t` worked cleanly.
9. **Relevant interview questions**: Why use a `-healthcheck` flag in a Distroless image? Why run `-migrate` as a separate step rather than inside service startup when scaling horizontally?
10. **Git commit hash**: `f5016dd` (`f5016ddc15c45e51997f15d387d71846b39c3f57`)
