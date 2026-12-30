# Milestone 4 Testing & Verification Report

All checks below were executed after final implementation edits against real Go toolchains, Docker Testcontainers (PostgreSQL 17, Redis 8, NATS 2.11), live Neon Lakebase PostgreSQL 18.7 (`production` branch), Neon Object Storage (`payment-assets`), and the running 6-service Docker Compose stack.

---

## 1. Static Validation, Formatting & Linting

- `go build ./...` -> exit `0`
- `go vet ./...` -> exit `0`
- `buf lint` -> exit `0`
- `docker compose config --quiet` -> exit `0`
- `helm lint deploy/helm/payments -f deploy/helm/payments/values-kind.yaml --set image.tag=dev` -> `1 chart(s) linted, 0 chart(s) failed`

---

## 2. Full Integration Test Suite (Docker PostgreSQL 17, Redis 8, NATS 2.11)

Command: `$env:DOCKER_HOST='npipe:////./pipe/dockerDesktopLinuxEngine'; go test -p 1 -count=1 ./...` -> **exit `0` (all 19 test packages passed)**:

- `internal/provider/sandbox` (`2.407s`): Deterministic scenarios, strict capability & registry validation, `SetEnabled` with overrides, exponential backoff + jitter + `Retry-After`, secret redaction.
- `internal/routing` (`2.064s`): All 7 strategies, capability/region/amount/risk/capacity exclusions, policy scope precedence, Bayesian smoothing, latency sample guards, scoped metrics snapshots, `CLOSED -> OPEN -> HALF_OPEN -> CLOSED`, customer decline isolation, and **Redis-coordinated distributed circuit breakers (`TestCircuitBreakerDistributedRedisCoordination`)**.
- `internal/checkout` (`6.874s`): All Milestone 3 tests (`TestPaymentLinkINRAndAtomicWalletCheckout`, `TestWalletCheckoutConcurrencyAndFailureSafety`, `TestSandboxProviderLifecycleCallbacksAndExpiration`) plus Milestone 4 `TestMilestone4SandboxScenariosAtoG`, `TestMilestone4CustomerDeclineIsolationAndRBAC`, and `TestMilestone4ConcurrencyAndFinancialInvariants` (concurrent payments, concurrent policy updates, duplicate idempotency-key race, ledger reconciliation with 0 discrepancies).
- `internal/gateway` (`1.708s`): Auth checks & upstream routing across `/v1/providers`, `/v1/providers/{id}/health`, `/v1/routing/policies`, `/v1/routing/decisions`, `/v1/routing/analytics`, `/v1/payments/{id}/routing`, plus Milestone 3 routes and atomic Redis rate limiter.
- `internal/webhook` (`4.335s`): Inbound webhook signature verification, deduplication, retry, DLQ, and outbound fan-out.
- `internal/wallet` (`5.627s`), `internal/auth` (`5.448s`), `internal/transfer` (`4.502s`), `internal/transfer/risk` (`1.975s`), `internal/notification` (`5.063s`), `internal/fx` (`1.501s`), `internal/platform/*` (all passed, including `mtls` `0.700s`).
  *(Note: In an earlier Windows unit-test run under `-short`, `internal/platform/mtls` `TestAllow` experienced one intermittent Winsock `WSAECONNRESET` timing race during TLS 1.3 post-handshake client-cert rejection on Windows loopback; it passed in full sequential runs and `-short` reruns without code changes to Milestone 0/1 packages.)*

---

## 3. Go Race Detector Run (`CGO_ENABLED=1 go test -p 1 -race -count=1`)

Using 64-bit UCRT64 GCC:
- `internal/provider/sandbox` -> **PASS** (`2.137s`)
- `internal/routing` -> **PASS** (`6.390s`)
- `internal/checkout` -> **PASS** (`12.634s`)
- `internal/gateway` -> **PASS** (`9.432s`)
- `internal/webhook` -> **PASS** (`11.939s`)

---

## 4. Dual-Database Migration & Live Neon Verification

- **Neon PostgreSQL Migrations & Connectivity:**
  - `go run ./cmd/auth -migrate` -> `schema_version=4`
  - `go run ./cmd/wallet -migrate` -> `schema_version=14`
  - `NEON_E2E=1 go test -v -count=1 ./internal/neone2e -run TestNeonIntegration` -> **PASS (`58.33s`)**:
    - Verified all 5 DBs over TLS 1.3 (`wallet` v14, `auth` v4, `transfer` v5, `notification` v1, `webhook` v2, `dirty=false`).
    - Verified `wallet_app` `SQLSTATE 42501` denial on `UPDATE`/`DELETE` across `entries`, `transactions`, `payment_state_events`, `provider_attempts`, `routing_decisions`, `routing_policy_versions`, `circuit_breaker_events`, and `audit_log`.
    - Verified all 10 Milestone 4 tables exist on Neon, cross-DB connect denied, `jobs.Elector` advisory locks over direct connection, and full Neon Object Storage upload/head/download/presign/delete lifecycle.
- **Local Docker PostgreSQL 17.12 (`DATABASE_PROVIDER=local`):**
  - Automated Compose migration containers (`auth-migrate`, `wallet-migrate`, `transfer-migrate`, `notification-migrate`, `webhook-migrate`) exited `0` (`wallet` v14, `auth` v4).
  - Verified `-verify-db` across all 5 DB-backed binaries (`wallet`, `auth`, `transfer`, `notification`, `webhook`) against local PostgreSQL 17.12.

---

## 5. Live 6-Service Compose & Financial Invariants Verification

- Executed `docker compose --profile app up -d --build --wait`: all 6 services (`auth`, `wallet`, `transfer`, `notification`, `webhook`, `gateway`) and infra (`postgres`, `redis`, `nats`, `mailpit`, `prometheus`, `grafana`, `jaeger`) reached `Healthy`.
- Executed [`scripts/milestone4-demo.ps1`](../../scripts/milestone4-demo.ps1) against `http://localhost:8080`: Scenarios A–G passed end-to-end (`Final merchant balance: 900000 INR`, `Total routing decisions: 12`, `Failover decisions: 3`).
- Executed live signed `sandbox_a` webhook (`POST /v1/webhooks/providers/sandbox_a`) -> NATS RPC -> ledger settlement (`SUCCEEDED`, `wallet_balance=150000 INR`).
- Verified `job_runs` (`reconcile`: `{"checks": 8, "discrepancies": []}`, `routing-snapshots`: `{"snapshots_upserted": 11}`), `provider_health_snapshots`, and Prometheus `/api/v1/rules` loading all 7 alert rules in [`alerts-routing.yml`](../../deploy/prometheus/alerts-routing.yml).
