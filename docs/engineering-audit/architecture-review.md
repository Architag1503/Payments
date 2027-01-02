# Paynest — System Architecture Review (`docs/engineering-audit/architecture-review.md`)

**Audit Date:** 2027-01-02  
**Scope:** End-to-end backend microservices (`gateway`, `auth`, `wallet`, `transfer`, `notification`, `webhook`) after Milestones 1–9.

## 1. High-Level Service & Storage Topology

```
                        +-----------------------+
   Client / k6 / Web -->|  gateway (:8080 HTTP) |<-- Redis (rate limit)
                        +-----+-----+-----+-----+
                              |     |     |
         +--------------------+     |     +--------------------+
         | gRPC + mTLS              | HTTP/JSON                | HTTP/JSON
         v                          v                          v
  +--------------+           +-------------+            +--------------+
  | wallet       |           | auth        |            | transfer     |
  | :8081 HTTP   |           | :8082 HTTP  |            | :8083 HTTP   |
  | :9081 gRPC   |<--mTLS----|             |            | saga + risk  |
  | :9091 Int    |  gRPC     +------+------+            +------+-------+
  +--+----+------+                  |                          |
     |    |                         | Postgres `auth`          | Postgres `transfer`
     |    +---> Postgres `wallet`   |                          |
     |          (v20: ledger +      |                          |
     |           M3..M9 domains)    |                          |
     |                              |                          |
     +---> NATS JetStream <---------+--------------------------+ (Outbox Relay)
                |                               |
                +----> analytics consumer       +----> notification / webhook services
```

## 2. Synchronous vs Asynchronous Boundaries

1. **Money Movement & Financial State Transitions (Synchronous ACIDS)**:
   - Wallet ledger transactions (`internal/wallet/ledger.go`), holds, FX conversions, Checkout & Payment Links (`internal/checkout`), Subscriptions (`internal/subscription`), Escrow & Splits (`internal/escrow`), Approval Policies & Decisions (`internal/approval`), and Disputes (`internal/dispute`) commit state transitions, double-entry journal rows (`transactions` + `entries`), idempotency records, and `outbox` rows atomically in a single PostgreSQL `READ COMMITTED` transaction (using `FOR UPDATE` row locks).
2. **Asynchronous Event Propagation (At-Least-Once via Outbox + NATS JetStream)**:
   - Wallet and Transfer services write `outbox` records transactionally (`db/wallet/migrations/000004_outbox.up.sql`, `db/transfer/migrations/...`).
   - Background relays publish events to NATS JetStream (`WALLET`, `TRANSFER`).
   - Downstream consumers (`notification`, `webhook`, `intelligence`) deduplicate via persistent consumer tables (`analytics_processed_events` PK `(source_stream, event_id)` in `wallet`, `notification`, `webhook`).
3. **Background Workers & HA Fencing**:
   - Durable background workers (`reconcile`, `routing-snapshots`, `billing-scheduler`, `escrow-worker`, `approval-worker`, `dispute-worker`, `intelligence-worker`) run via `internal/platform/jobs` and PostgreSQL lease tokens / advisory locks to prevent overlapping split-brain execution across replicas.

## 3. Architectural Findings Discovered & Verified

| Finding | Severity | Status | Evidence / Impact |
|---|---|---|---|
| **Proxy `ResponseHeaderTimeout` (`10s`) truncated `reportTimeout` (`60s`) routes** | High | **Fixed** | `internal/gateway/proxy.go` set `Transport.ResponseHeaderTimeout = 10s` while `internal/gateway/gateway.go` allocated `reportTimeout = 60s` for `/v1/analytics/*`, `/v1/payments/report.csv`, and `/v1/wallets/{id}/statement.csv`. Raised proxy header timeout to `time.Minute`. |
| **M8 `DisputeCreated` event projection crashed M9 `transaction_categories` INSERT** | High | **Fixed** | Live stack log caught `SQLSTATE 23514` (`transaction_categories_transaction_ref_type_check`) on JetStream sequence `WALLET:144` because migration `000020` omitted `'dispute'` in `transaction_categories`. Fixed cleanly in `internal/intelligence/categorization.go` (`normalizeCategoryRefType`); see `database-migration-audit.md` for schema upgrade path. |
| **Optional S3 object storage disables live Compose evidence/asset upload** | Medium | **Verified** (fail-closed) | `cmd/wallet/main.go` leaves `objectStore` nil unless `AWS_ENDPOINT_URL_S3` & AWS credentials are set. Docker Compose does not bundle MinIO/S3, so `POST /v1/assets` & `POST /v1/disputes/{id}/evidence` fail closed with HTTP `422 evidence_storage_unavailable`. |
| **M3–M6 single-owner tenancy vs M7–M9 `merchant_memberships` RBAC boundary** | Medium | **Not fixed** (documented) | M7 (`approval`), M8 (`dispute`), and M9 (`intelligence`) enforce multi-user role permissions from `merchant_memberships`. M3 (`checkout/refund.go`) and M6 (`escrow/service.go`) still check `MerchantID == callerID` directly, so a `finance_maker` sub-user cannot call `POST /v1/escrows/{id}/release` via HTTP (only the `merchant_owner` identity or `isAdmin` can). Wait: intentionally preserved API semantics; document clearly for M10/frontend integration. |
| **Hardcoded dev HMAC fallback & per-pod CSRF key in `APP_ENV=production`** | High | **Not fixed** (pre-prod blocker) | `cmd/wallet/config.go` & `internal/approval/service.go:139` fall back to `sha256("paynest-dev-approval-snapshot-key")` if `WALLET_APPROVAL_HMAC_KEY` is empty, and `CheckoutCSRFKey` uses per-process ephemeral bytes when unset. Helm `values.yaml` (`APP_ENV: production`, `replicas: 2`) does not wire Secret refs for either key. |
| **Gateway rate limiter fails open when Redis is unreachable** | Low/Design | **Verified** | `internal/gateway/ratelimit.go:64` explicitly logs a warning and allows traffic on Redis error (`fail open` for API availability), while `internal/routing/circuit.go` fails closed on Redis interruption during distributed `OPEN`/`HALF_OPEN` states (`fail closed` to uphold external provider safety). |
