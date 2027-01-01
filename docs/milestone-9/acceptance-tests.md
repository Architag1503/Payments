# Milestone 9 Acceptance Tests & Verification Matrix

All unit, integration, concurrency, RBAC, backfill, reconciliation, static analysis, and live Neon checks were executed and observed passing cleanly after the final code edit.

## 1. Scenario Coverage in Automated Suites
Verified end-to-end in [unit_test.go](file:///A:/GolangProjects/Payments/payments/internal/intelligence/unit_test.go), [integration_test.go](file:///A:/GolangProjects/Payments/payments/internal/intelligence/integration_test.go), [payment_message_test.go](file:///A:/GolangProjects/Payments/payments/internal/notification/payment_message_test.go), [checkout_routes_test.go](file:///A:/GolangProjects/Payments/payments/internal/gateway/checkout_routes_test.go), [fanout_escrow_test.go](file:///A:/GolangProjects/Payments/payments/internal/webhook/fanout_escrow_test.go), and [neon_e2e_test.go](file:///A:/GolangProjects/Payments/payments/internal/neone2e/neon_e2e_test.go):

1. **Completed vs Pending/Failed Semantics**: `PENDING` payment event leaves `spent_minor == 0`; subsequent `PaymentSucceeded` atomically promotes to completed spend.
2. **Duplicate & Out-of-Order Events**: Duplicate `PaymentSucceeded` (`event_id` replay) and late out-of-order `PaymentCreated` produce zero double-counting.
3. **Refunds & Budget Offset**: `PaymentRefunded` (`₹2,000`) reduces net budget spend from `₹12,000` (`60%`) to `₹10,000` (`50%`) without inflating earned income.
4. **Deduplicated Threshold Alerts**: `budget_alert_history` emits exactly one `50%` outbox event (`wallet.events.budget.threshold_reached.v1`) even across concurrent transactions and refund offsets.
5. **Categorization Precedence & Sticky Overrides**: Tenant rule wins over system rules; explicit manual override (`PUT /v1/transactions/{id}/category`) marks `user_overridden = true` and remains untouched when payment backfill re-runs.
6. **Multi-Currency Separation & Point-in-Time FX**: `INR` and `USD` remain separated across analytics metrics; `?reporting_currency=USD` converts deterministically via `analytics_fx_rates` & `fx.Convert` (`math/big`).
7. **Period Comparisons & Timezone/Leap/DST Math**: `2024-02` (29d), `2023-02` (28d), `America/New_York` 23h DST transitions, `Asia/Kolkata`, FY April boundaries, and zero-denominator comparisons return valid JSON without `NaN` or `Infinity`.
8. **Savings Goals Concurrency & Segregation**: 5 concurrent duplicate tracking contributions with identical `Idempotency-Key` increment balance once (`35%`, `segregated_funds_in_ledger: false`); valid `wallet_transfer` goal executes real balanced double-entry transfer and records `ledger_transaction_id`.
9. **Backfill & Reconciliation**: Unprojected `SUCCEEDED` payment triggers `EXCEPTIONS_FOUND` (`missing_fact`); running `POST /v1/admin/analytics/backfill` heals missing fact cleanly; subsequent `POST /v1/admin/analytics/reconcile` returns `MATCHED`.
10. **Security, RBAC, Revocation & CSV Hygiene**: Cross-tenant read blocked (`403`), `read_only_auditor` blocked from writes (`403`), revoked membership blocked immediately (`403`), raw PAN strings rejected (`422`), CSV exports prefix `=`/`+`/`-`/`@` cells safely.

## 2. Commands Verified (Zero Failures)
- `sqlc generate` + `buf lint` + `go build ./...` + `go vet ./...`
- `go tool staticcheck ./...` (0 warnings)
- `go test -short ./...` (all packages pass)
- `go test -v -count=1 ./internal/intelligence/...` (`0.44s` / `1.74s` E2E against Postgres 17 + Redis 8)
- `go test -count=1 -p 1 ./internal/webhook/... ./internal/gateway/... ./internal/wallet/... ./internal/checkout/... ./internal/dispute/... ./internal/notification/... ./internal/approval/... ./internal/escrow/... ./internal/subscription/... ./internal/routing/... ./internal/transfer/... ./internal/auth/...` (all pass)
- `go run ./cmd/wallet -migrate` & `go run ./cmd/wallet -verify-db` (`schema_version=20` on Neon PostgreSQL 18.7)
- `NEON_E2E=1 go test -v -count=1 ./internal/neone2e/...` (all 20 M9 tables, 19 default categories, and append-only `wallet_app` grants verified live on Neon)
- `docker compose config --quiet` (`COMPOSE_VALID=0`)
