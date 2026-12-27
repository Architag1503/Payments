# 00 — Project Overview

## Summary
**Payments** is a production-grade, 6-microservice payments backend written in Go (`github.com/fiston-user/payments`, Go `1.26.11` module) covering 24 incremental episodes from basic service skeleton to chaos-tested, Kubernetes-deployed distributed financial infrastructure.

## Core Financial Invariants
1. **Integer minor-unit accounting**: All monetary amounts are stored and calculated as `int64` minor units (e.g., USD cents, JPY yen, KWD fils), never `float64`. FX conversions use fixed-point `fx.Rate` (`int64` scaled by `10^10`) and `math/big.Int` rational arithmetic.
2. **Double-entry, append-only ledger**: Every monetary movement creates balanced `debit` and `credit` rows in `entries` referencing a `transactions` row. Deferred constraint triggers (`check_transaction_balanced`) verify debits equal credits per currency at `COMMIT`, while `forbid_ledger_changes` triggers plus database role `REVOKE UPDATE, DELETE` prevent updates or deletes.
3. **Derived balances**: Account balances are always derived from ledger entries via `account_balances` rather than stored as mutable counter columns.
4. **Idempotent writes and outbox events**: Money-moving writes enforce request-fingerprint idempotency (`idempotency_keys` in PostgreSQL with a Redis cache fast path), and domain events are committed atomically alongside business state in an `outbox` table before relay to NATS JetStream.

## Microservices Inventory

| Service | Binary / Entrypoint | Responsibility | Ports | Health & Readiness |
|---|---|---|---|---|
| **gateway** | `cmd/gateway` | Edge REST API, EdDSA JWT verification, Redis rate limits, CORS, timeouts, reverse proxy & gRPC translation | Public HTTP `8080`, Metrics/Probes `9080`, Internal mTLS pprof `9088` | `GET :9080/healthz`, `GET :9080/readyz` |
| **wallet** | `cmd/wallet` | Double-entry ledger, accounts/wallets, deposits, holds/capture/release, FX quotes & conversion, reconciliation, CSV reports | HTTP `8081`, gRPC (mTLS) `9081`, Internal mTLS `9091` | `GET :8081/healthz`, `GET :8081/readyz`, gRPC `grpc.health.v1.Health` |
| **auth** | `cmd/auth` | User accounts, Argon2id password hashing, Ed25519 JWT access tokens, rotating refresh tokens, RBAC roles | HTTP `8082`, Internal mTLS `9082` | `GET :8082/healthz`, `GET :8082/readyz` |
| **transfer** | `cmd/transfer` | Transfer sagas (`pending -> screening -> funds_held -> completed/compensating/reversed/failed`), Redis velocity checks, risk rules, manual review & audit log | HTTP `8083`, Internal mTLS `9083` | `GET :8083/healthz`, `GET :8083/readyz` |
| **notification** | `cmd/notification` | Idempotent NATS JetStream consumer (`WALLET` & `TRANSFER`), mTLS lookup to `auth`, SMTP email delivery (Mailpit), PostgreSQL dead-letter queue & replay | HTTP `8084` | `GET :8084/healthz`, `GET :8084/readyz` |
| **webhook** | `cmd/webhook` | Webhook endpoint registration, NATS fanout, HMAC-SHA256 signed deliveries (`Webhook-Id`, `Webhook-Timestamp`, `Webhook-Signature`), SSRF-safe HTTP client, retry worker & replay | HTTP `8085` | `GET :8085/healthz`, `GET :8085/readyz` |

Supporting CLI tools in `cmd/`:
- `cmd/devca`: Development Certificate Authority generator for mTLS (`secrets/tls/<service>`).
- `cmd/eventlog`: Durable NATS JetStream consumer printing `wallet.events.>` for local debugging.
- `cmd/webhook-receiver`: Example merchant webhook server verifying signatures and deduplicating deliveries.
- `cmd/chaos`: Automated chaos game-day runner and financial invariant verifier.

## Repository Layout
- `cmd/` — Service main entrypoints and `config.go` loaders.
- `internal/` — Domain packages (`wallet`, `auth`, `transfer`, `notification`, `webhook`, `gateway`, `fx`) and shared `internal/platform/*` packages (`apperr`, `audit`, `authn`, `config`, `debug`, `events`, `grpcx`, `health`, `httpx`, `idempotency`, `jobs`, `logging`, `mtls`, `natsx`, `outbox`, `postgres`, `redis`, `telemetry`, `testkit`).
- `db/` — Embedded migration loader (`db/migrations.go`), per-service SQL migrations (`db/<svc>/migrations/`), and `sqlc` query files (`db/<svc>/queries/`).
- `proto/` & `gen/` — Protobuf contracts (`wallet/v1/wallet.proto`) and generated Go/gRPC stubs.
- `deploy/` — Postgres init SQL (`00-roles.sql`, `01-create-databases.sql`, `02-extensions.sql`), Prometheus, Grafana, Toxiproxy, `kind` cluster manifests, and Helm chart (`deploy/helm/payments`).
- `loadtest/` & `chaos/` — k6 load test, month-end SQL/scripts, and chaos game-day fault script.
- `api/` — VS Code REST Client `.http` scenarios.
- `docs/` — Architecture guides and episode-by-episode study notes (`docs/episodes/episode-01.md` .. `episode-24.md`).
