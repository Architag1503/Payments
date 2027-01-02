# Paynest — Complete Repository Audit (`docs/engineering-audit/repository-audit.md`)

**Audit Date:** 2027-01-02  
**Repository:** `https://github.com/Architag1503/Payments` (local Go module `github.com/fiston-user/payments`)  
**Audited Base Branches & Commits:**
- `main`: `de42b9b5e8bd23569d36ba0e23fd860f951f7634`
- `feature/milestone-8-disputes` (PR #1): `3b0910113793a070b667ee28bfae954849c67369` (`306` files changed vs `main`)
- `feature/milestone-9-financial-intelligence` (PR #2): `c8fc9214889b0a17e6dad3219b3bb13ca8074c60` (`65` files changed vs Milestone 8)
- `fix/ci-production-readiness` (repair branch): branched from `c8fc9214889b0a17e6dad3219b3bb13ca8074c60`, preserving all episode commits (`ep01`–`ep24`) and Milestone 3–9 history without history rewriting.

## 1. Repository & Service Inventory

The existing six-service backend architecture was verified and preserved without introducing extra microservices or parallel financial infrastructure:

| Service | Entrypoint | Database Schema Version | Core Responsibilities |
|---|---|---|---|
| `gateway` | `cmd/gateway/main.go` | Redis rate limiter (stateless SQL) | JWT enforcement, IP/user token-bucket limiting, gRPC wallet proxy, reverse proxy with body/timeout guardrails |
| `auth` | `cmd/auth/main.go` | `auth` (`v4`) | Registration, Argon2id password hashing, Ed25519 JWT signing, refresh token rotation, internal user lookup |
| `wallet` | `cmd/wallet/main.go` | `wallet` (`v20`) | Authoritative double-entry ledger, holds, FX, assets, Checkout/Links (M3), Smart Routing (M4), Subscriptions (M5), Escrow/Splits/Payouts (M6), Approvals (M7), Disputes (M8), Financial Intelligence (M9), ledger reconciliation & background workers |
| `transfer` | `cmd/transfer/main.go` | `transfer` (`v5`) | Orchestrated wallet transfer sagas, risk/velocity checks, transactional outbox |
| `notification` | `cmd/notification/main.go` | `notification` (`v1`) | JetStream consumer, Mailpit/SMTP email dispatch, dead-letter tracking & replay |
| `webhook` | `cmd/webhook/main.go` | `webhook` (`v2`) | Merchant webhook fan-out with HMAC signing + inbound provider webhook verification/dedup |

Supporting tools and operational packages:
- `cmd/chaos`, `cmd/devca`, `cmd/eventlog`, `cmd/webhook-receiver`
- `api/openapi-milestone3.yaml` through `api/openapi-milestone9.yaml`, plus `api/*.http` request collections
- `deploy/`: Docker Compose (`docker-compose.yml`), Helm chart (`deploy/helm/payments/`), Kind manifests (`deploy/kind/`), Prometheus rules (`deploy/prometheus/`), Grafana dashboards & provisioning (`deploy/grafana/`), Postgres init scripts (`deploy/postgres/`), Toxiproxy (`deploy/chaos/toxiproxy.json`)
- `loadtest/`: `transfers.js`, `intelligence.js`, `sagas.sql`, `history.sql`, `statement.sql`, `month-end.sh`
- Deferred frontend policy respected: Next.js frontend remains absent/deferred until post-Milestone 9 authorization.

## 2. Module Path Discrepancy & Branch Status

| Item | Finding | Status | Action / Recommendation |
|---|---|---|---|
| Go module path mismatch | `go.mod` and internal imports use `github.com/fiston-user/payments`, while git remote `origin` is `https://github.com/Architag1503/Payments`. | Documented (`Not fixed` intentionally) | Kept unchanged to avoid broad mass-rename diffs across 150+ files/protos during CI repair; obtain explicit maintainer approval before refactoring import path. |
| Working tree & episode history | Cleanly branched `fix/ci-production-readiness` from `c8fc921`. | `Verified` | No force-pushes, no branch merges, no destructive history rewrites. |
| Local `.env` & `secrets/` | `.env` exists locally (gitignored) with Neon DSNs & S3 credentials; `secrets/` holds dev Ed25519 keys and devca mTLS certificates. | `Verified` | Never committed; Docker Compose connects strictly to isolated Compose `postgres` service. |

## 3. Summary of Fixes Applied in `fix/ci-production-readiness`

1. **Go Toolchain & Dependency Patching (`fix(security)`)**: Upgraded `go 1.26.12`, `golang.org/x/net v0.64.0`, `golang.org/x/crypto v0.60.0`, aligned `Dockerfile` (`golang:1.26.12-alpine`), hardened multipart parsing/limits (`internal/dispute/http.go`, `internal/wallet/assets_http.go`, `internal/checkout/html.go`), and eliminated UUID node-suffix false positives in PAN detection (`internal/approval/integrity.go` shared across `approval`, `dispute`, `escrow`, `intelligence`).
2. **Distributed Redis Circuit Breaker (`fix(routing)`, `test(routing)`)**: Replaced read-modify-write Redis probe logic in `internal/routing/circuit.go` with atomic Lua scripts + monotonic `epoch` + expiring lease key (`paynest:routing:cb:probes:<code>`), strict fail-closed Redis interruption behavior in distributed recovery states, and 50x `-race` multi-instance concurrency tests.
3. **Observability Mounts & Rules (`fix(observability)`)**: Mounted `alerts-dispute.yml` and `alerts-intelligence.yml` in `docker-compose.yml`, fixed `alerts-escrow.yml` annotation label (`operation`), fixed Prometheus worker absent/stall expressions, and validated all 6 rule groups (43 rules) via live Prometheus & `promtool`.
4. **Milestone 8/9 Categorization Interop (`fix(intelligence)`)**: Resolved a live NATS JetStream projection crash (`SQLSTATE 23514` on `transaction_categories_transaction_ref_type_check`) when projecting `DisputeCreated` events by normalizing `'dispute'` to `'dispute_adjustment'` in `internal/intelligence/categorization.go` with full regression test coverage.
5. **k6 Load Test Integration (`test(intelligence)`)**: Wired `make loadtest-intelligence`, aligned gateway `ResponseHeaderTimeout` (`60s`), passed `GATEWAY_USER_LIMIT=1000` in Compose/CI, and verified all 9 Milestone 9 latency/error/schema thresholds live.
6. **CI & Repeatability Hardening (`style:`, `ci:`, `test:`)**: Applied `gofmt` to 26 pre-existing unformatted Go files, aligned all 5 `*db` packages on `sqlc v1.31.1` (Go `1.26.12` compatible), expanded `.github/workflows/ci.yml` with pinned SHA actions across 11 specialized jobs (including non-superuser `${svc}_owner` migration & `${svc}_app` privilege checks), and fixed repeat-run (`-count=10`) collision bugs in dispute and intelligence tests.
