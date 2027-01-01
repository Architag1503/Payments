# Milestone 8 — Repeatable Sandbox & Live E2E Guide

## 1. Automated Verification Commands (No External Production Credentials Needed)
From `payments/`:
- Unit tests: `go test -short -count=1 ./...`
- Full Testcontainers integration, concurrency, and failure-injection suite:
  `go test -race -p 4 -count=1 ./internal/dispute/... ./internal/gateway/... ./internal/webhook/... ./internal/notification/... ./internal/wallet/...`

## 2. Live Docker Compose E2E Script (`scripts/milestone8-demo.ps1`)
1. Ensure stack is running: `docker compose up -d --build` (migrates `wallet` to `schema_version = 19` via `000019_disputes_chargebacks.up.sql`).
2. Run repeatable script:
   `.\scripts\milestone8-demo.ps1`
3. What the script verifies end-to-end through the API Gateway (`http://localhost:8080`):
   - Registers merchant, customer, and ops reviewer users (assigning ops role in `auth`).
   - Funds INR customer wallet and settles an INR 5,000 hosted checkout payment.
   - Opens an internal customer dispute (`POST /v1/disputes` with `Idempotency-Key`), transitions to review (`PATCH /v1/disputes/{id}/workflow`), appends a merchant-visible note, resolves internally (`POST /v1/disputes/{id}/resolve`), and queries aggregated operational metrics (`GET /v1/disputes/metrics`).
4. Sample HTTP requests for interactive testing are provided in `api/disputes.http`.
