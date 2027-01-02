# Paynest — Complete Test & Verification Results (`docs/engineering-audit/test-results.md`)

**Audit Date:** 2027-01-02  
**Target Branch:** `fix/ci-production-readiness` (all results below captured strictly *after* the final Go and k6 code edits).

## 1. Go Toolchain, Security, Lint & Test Suite (`golang:1.26.12-bookworm`)

| Check | Exact Command | Scope / Count | Result |
|---|---|---|---|
| Toolchain version | `go version` | Linux amd64 | `go version go1.26.12 linux/amd64` |
| Dependency integrity | `go mod verify` | All module graph entries | `all modules verified` |
| Vulnerability scan | `go tool govulncheck ./...` | Complete codebase + deps | `No vulnerabilities found.` |
| Static analysis | `go vet ./...` | All packages | Exit `0` (0 warnings) |
| Staticcheck | `go tool staticcheck ./...` | All packages (`v0.8.2`) | Exit `0` (0 findings) |
| Binary builds | `go build ./cmd/...` | All 10 commands (`wallet`, `auth`, `transfer`, `notification`, `gateway`, `webhook`, `webhook-receiver`, `chaos`, `devca`, `eventlog`) | Exit `0` |
| Unit tests | `go test -short -count=1 ./...` | All 28 tested packages (Testcontainers skipped cleanly via `-short`) | **28/28 PASS** (`100%`) |
| Full integration + `-race` | `go test -race -count=1 -p 2 ./...` | All 28 tested packages (with live Docker Postgres 17, Redis 8, NATS JetStream containers; note `internal/neone2e` skips external Neon writes unless `-verify-db`/Neon URLs set) | **28/28 PASS** (`100%`) |
| Statement coverage | `go test -count=1 -p 2 -coverprofile=/tmp/cover.out` | All 27 code-bearing tested packages | **`total: (statements) 45.1%`** |
| Routing circuit race stress | `go test -race -count=50 ./internal/routing` | `50` consecutive full `-race` runs | **50/50 PASS** (`107.437s`) |
| Dispute race repeatability | `go test -race -count=10 ./internal/dispute` | `10` consecutive `-race` runs (multipart hardening + integration) | **10/10 PASS** (`25.709s`) |
| Intelligence race repeatability | `go test -race -count=10 ./internal/intelligence` | `10` consecutive `-race` runs (incl. `TestDisputeCreatedProjectionAndCategory`) | **10/10 PASS** (`19.183s`) |

## 2. Host Environment & Contract Verification

| Check | Exact Scope / Notes | Result |
|---|---|---|
| Host formatting (`gofmt`) | Ran `gofmt -w` on Linux over all 26 pre-existing unformatted Go files + newly edited files (`style: apply gofmt alignment` & `gofmt -w`). On Windows host, `git config core.autocrlf=true` converts untouched LF files to CRLF locally, while Linux LF checkout verification passes cleanly (`verify_ci` post-commit Linux archive check). | **PASS** (Linux LF) |
| Buf Proto Lint | `buf lint` | Exit `0` (**PASS**) |
| Buf Breaking Check | `buf breaking --against '.git#branch=feature/milestone-8-disputes'` and `'.git#branch=main'` (verified unsandboxed; Windows sandbox blocks MSYS `sh.exe` `NtCreateDirectoryObject`) | **PASS** (`M8=0`, `MAIN=0`) |
| `sqlc` codegen sync | `sqlc version` (`v1.31.1` on Go `1.26.12` `GOTOOLCHAIN=local`) + 2x `sqlc generate` & `git diff --exit-code` across `auth`, `wallet`, `transfer`, `notification`, `webhook` | Exit `0` (**PASS**, 0 drift) |
| Compose & Prometheus rules | `docker compose config --quiet`, `promtool check config /etc/prometheus/prometheus.yml` (`prom/prometheus:v3.15.1`) | Exit `0` (`6` rule files, `43` rules, **PASS**) |
| Helm chart validation | `helm lint deploy/helm/payments --set image.tag=ci` + `helm template` | `1 chart(s) linted, 0 failed` (**PASS**) |
| Grafana dashboards | JSON validation (`financial-intelligence.json`, `payments.json`) + live UI provisioning API check | **PASS** |
| Database migrations | `postgres:17-alpine` `up -> down 1 -> up` across `auth` (`4`), `wallet` (`20`), `transfer` (`5`), `notification` (`1`), `webhook` (`2`) | **ALL PASS** (executed earlier on identical migration files) |
| Neon live PostgreSQL | Read-only `-verify-db` across `auth`, `wallet`, `transfer`, `notification`, `webhook` (`PostgreSQL 18.7`, TLS 1.3) | **ALL 5 PASS** (read-only verified, untouched migrations) |
| Live M1–M9 HTTP E2E | `e2e_audit.ps1` against Compose `--profile app` (`http://localhost:8080`) exercising Auth, Wallets, Saga Transfer, Payment Link/Checkout, Subscriptions, Escrow/Splits/Release, Approval Gate/Worker, Disputes, Analytics/Budgets/Goals | **PASS** (`FULL M1-M9 HTTP E2E AUDIT PASSED`; note Compose S3 env omitted so evidence binary upload returned expected fail-closed `422 evidence_storage_unavailable`) |
| k6 Load Tests | `loadtest/transfers.js` (`2,775` iters, `0.00%` err) & `loadtest/intelligence.js` (`1,610` iters, `10,164` reqs, `165.2/s`, `0.00%` err, `100.00%` checks) | **ALL THRESHOLDS PASS** |

## 3. Windows Host Toolchain Limitations Documented

1. Local Windows host Go is `go1.27.5 windows/amd64` with 32-bit MinGW (`gcc.exe` lacks 64-bit `-race` support); all authoritative `go1.26.12` security and `-race` tests ran in Linux container `golang:1.26.12-bookworm`.
2. Windows Winsock loopback occasionally raised transient `WSAECONNABORTED` in `internal/platform/mtls` under parallel host runs; isolated Windows runs (`-count=5`) and Linux `-race` runs passed deterministically.
