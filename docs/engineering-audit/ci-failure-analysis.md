# Paynest — CI/CD Failure Analysis & Repair Report (`docs/engineering-audit/ci-failure-analysis.md`)

**Audit Date:** 2027-01-02  
**Target PRs:** PR #1 (`feature/milestone-8-disputes` at `3b09101`) & PR #2 (`feature/milestone-9-financial-intelligence` at `c8fc921`)

## 1. Original Failing CI Jobs & Root Causes

| Original CI Job / Area | Failure Mode | Actual Root Cause | Fix Applied & Status |
|---|---|---|---|
| `lint` -> `go tool govulncheck ./...` | Exited non-zero on both PR #1 & PR #2 | `go.mod` targeted Go `1.26.11` and `golang.org/x/net v0.62.0`, tripping advisories `GO-2026-7052`, `GO-2026-7051`, `GO-2026-7049`, `GO-2026-7039`, `GO-2026-7037`. Builder image in `Dockerfile` was also `golang:1.26.11-alpine`. | **Fixed**: Upgraded `go.mod` to `go 1.26.12`, `golang.org/x/net v0.64.0`, `golang.org/x/crypto v0.60.0`; updated `Dockerfile` & `README.md` to `1.26.12`. `go tool govulncheck ./...` now reports `No vulnerabilities found.` |
| `integration` -> `TestCircuitBreakerDistributedRedisCoordination` | `distributed half-open probes admitted = 3, want strictly 2` | `internal/routing/circuit.go` coordinated distributed state via non-atomic `loadRedis` -> `clearRedisProbes` -> `claimRedisProbe` -> `saveRedis` roundtrips. Two managers noticing expired `open_until` concurrently each cleared/reset probe state and overwrote shared keys. | **Fixed**: Replaced with atomic single-roundtrip Redis Lua scripts (`cbHydrateScript`, `cbAllowScript`, `cbSuccessScript`, `cbFailureScript`, `cbResetScript`), monotonic `epoch`, and expiring lease key. Verified `50/50` under Linux `-race`. |
| `loadtest` coverage gap | `loadtest/intelligence.js` never executed in CI or `Makefile` | `Makefile` only exposed `loadtest:` (`loadtest/transfers.js`), and `.github/workflows/ci.yml` had only one load-test job without `GATEWAY_USER_LIMIT`. | **Fixed**: Added `make loadtest-intelligence`, wired `GATEWAY_USER_LIMIT=1000`, added `loadtest-intelligence` CI job, and added per-endpoint p95/p99 latency assertions in `loadtest/intelligence.js`. |
| Prometheus config parity in Compose | Dispute & intelligence alert rules referenced in `prometheus.yml` but unmounted in `docker-compose.yml` | `prometheus` service mounted only routing, billing, escrow, and approval rule files. Also `alerts-escrow.yml` used missing label `{{ $labels.check }}` and `alerts-intelligence.yml` lacked `exported_job` vs `job` fallback symmetry. | **Fixed**: Mounted both files in `docker-compose.yml`; fixed alert label (`operation`) and expression symmetry; validated via `promtool check config` (`6 rule files`, `43 rules`) and live `Prometheus v3.15.1` API. |
| **Discovered Issue**: `sqlc` Go version & drift | `sqlc@v1.32.0` requires Go `>= 1.27.0`, failing `GOTOOLCHAIN=local` under Go `1.26.12`, while `authdb`/`notificationdb`/`transferdb` (`v1.31.1`) differed from `walletdb`/`webhookdb` (`v1.32.0`). | Pinned CI tool installation to `github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1` (verified `go 1.26.0` in module metadata) and regenerated all 5 packages deterministically with `sqlc v1.31.1`. | **Fixed**: `sqlc generation: PASS`, `generated-code drift: NONE`. |
| **Discovered Issue**: Pre-existing `gofmt` drift | Clean Linux LF checkout failed `gofmt -l .` on 26 pre-existing files | Several M4–M9 files had struct field alignment / spacing drift. | **Fixed**: Ran `gofmt -w` on all unformatted `.go` files cleanly in commit `0588ec0`. |
| **Discovered Issue**: Repeat-run integration flakiness | `-count=5` / `-count=10` failures in `dispute`, `intelligence`, and `approval` | 1) Fixed idempotency/token-hash keys collided in shared Testcontainers DBs; 2) `\b\d{12,19}\b` falsely flagged random UUIDs ending in 12 decimal digits (~0.35% chance/UUID) as raw card PANs; 3) New HTTP test called `/v1/escrows/{id}/release` with non-owner `makerTok`. | **Fixed**: Randomized test keys, excluded canonical RFC UUIDs in `approval.ContainsSensitiveCredentials`, verified ownership in `TestApprovalHTTPHandlersAndMakerCheckerIsolation`. All `-race -count=10` / `-count=50` suites pass. |

## 2. Repaired GitHub Actions Workflow Topology (`.github/workflows/ci.yml`)

All actions remain pinned to full commit SHAs (`actions/checkout@3d3c42e...`, `actions/setup-go@b7ad1da...`, `bufbuild/buf-action@37ac33d...`, `docker/*`):
1. `format-and-lint` (`gofmt -l .`, `go vet ./...`, `go tool staticcheck ./...`)
2. `security-scan` (`go mod verify`, `go tool govulncheck ./...`)
3. `proto-contracts` (`buf lint` + breaking check)
4. `migrations-and-sqlc` (`sqlc@v1.31.1` determinism & drift check + non-superuser `${svc}_owner` `migrate@v4.20.1` `up` -> `down 1` -> `up` + `${svc}_app` least-privilege check across `auth`, `wallet`, `transfer`, `notification`, `webhook` on `postgres:17-alpine`)
5. `unit-tests` (`make test`)
6. `integration-tests` (`make test-integration`)
7. `race-tests` (`make test-race` + `go test -race -count=50 ./internal/routing` + `go test -race -count=10 ./internal/dispute` + `go test -race -count=10 ./internal/intelligence`)
8. `deployment-validation` (`go build ./cmd/...`, `docker compose config -q`, `promtool check config`, `helm lint` & `helm template` with `--set image.tag=ci`)
9. `images` (gated on jobs 1–8)
10. `loadtest-transfers` (`make loadtest`)
11. `loadtest-intelligence` (`make loadtest-intelligence`)
