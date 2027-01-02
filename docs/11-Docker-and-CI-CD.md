# 11 — Docker and CI/CD

## Multi-Stage Distroless Dockerfile (`Dockerfile`)
One parameterized `Dockerfile` builds all 6 services (`--build-arg SERVICE=<svc> --build-arg VERSION=<tag>`):
1. **Build stage (`golang:1.26.12-alpine`)**: Downloads Go modules first in a cached layer (`--mount=type=cache,target=/go/pkg/mod`), then compiles static binaries (`CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.version=${VERSION}"`).
2. **Runtime stage (`gcr.io/distroless/static-debian12:nonroot`)**: Runs as `nonroot:nonroot` (`65532`), zero shell/package manager, with built-in binary health probe `CMD ["/service", "-healthcheck"]`.

## Docker Compose (`docker-compose.yml`)
- **Default profile (infra)**: `postgres` (`postgres:17-alpine` with `shared_preload_libraries=pg_stat_statements`), `redis` (`redis:8-alpine`), `nats` (`nats:2.11-alpine`), `mailpit`, `jaeger`, `prometheus`, `grafana`.
- **`app` profile**: Adds one-shot `*-migrate` containers running `-migrate` as `*_owner` before starting hardened service containers (`read_only: true`, `cap_drop: [ALL]`, `no-new-privileges:true`, runtime `*_app` DB roles, `/run/secrets/*`).
- **`chaos` profile**: Adds `toxiproxy` (`ghcr.io/shopify/toxiproxy:2.12.0`).

## GitHub Actions CI (`.github/workflows/ci.yml`)
Pinned third-party actions by commit SHA running across PRs and pushes to `main` (plus daily `06:00 UTC` schedule):
1. **Validation gates**: `format-and-lint` (`gofmt`, `go vet`, `staticcheck`), `security-scan` (`go mod verify`, `govulncheck`), `proto-contracts` (`buf`), `migrations-and-sqlc` (`sqlc@v1.31.1` determinism + owner/app `migrate@v4.20.1` cycle across all 5 DBs), `unit-tests`, `integration-tests` (Testcontainers), `race-tests` (`-race` + repeated concurrency checks), and `deployment-validation` (`go build ./cmd/...`, Compose, Prometheus `promtool`, Helm `lint`/`template`).
2. **`images`**: Matrix-builds all 6 service images (`wallet`, `auth`, `transfer`, `notification`, `gateway`, `webhook`) under normalized lowercase GHCR paths (`ghcr.io/architag1503/payments/<service>:<sha>`), pushing only on `refs/heads/main`.
3. **Load gates**: `loadtest-transfers` (`make loadtest`) and `loadtest-intelligence` (`make loadtest-intelligence`) against the Compose `app` stack.
