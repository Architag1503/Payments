# Milestone 6 — Escrow & Split Payments: Completion Report

## 1. Executive Summary
Milestone 6 extends Paynest's six-service Go payment platform with **ledger-backed escrow arrangements**, **delayed provider authorization & capture**, **deterministic rational split allocation (`math/big`)**, **verified beneficiary registry**, **fault-tolerant beneficiary payout orchestration with fencing leases**, **disputes & partial/full refunds**, and **end-to-end double-entry ledger reconciliation** inside the existing `cmd/wallet` (`internal/escrow`) service and shared outbox/NATS/webhook/notification/gateway pipeline.

Zero extra microservices, zero parallel accounting systems, zero frontend code, and zero external Go module dependencies (`go.mod` / `go.sum` unchanged) were introduced.

---

## 2. What Was Implemented (Phase-by-Phase)

1. **Database Schema & `sqlc` Layer (`wallet` migration `000017`)**:
   - Added 5 system ledger accounts per currency (`escrow_clearing`, `escrow_holds`, `refund_liability`, `beneficiary_payable`, `escrow_fees`) across `USD`, `EUR`, `GBP`, `JPY`, `INR`.
   - Extended `providers` (9 capability booleans), `payment_links` (`split_config_id`, `split_config_version`), and `payments` (`escrow_id`, unique open/succeeded escrow payment constraint).
   - Added 12 core tables: `beneficiaries`, `split_configurations`, `split_configuration_versions`, `split_configuration_rules`, `escrow_arrangements`, `escrow_holds`, `escrow_releases`, `escrow_refunds`, `split_allocations`, `payout_instructions`, `payout_attempts`, and `escrow_events` with least-privilege `wallet_app` SQL grants (`REVOKE UPDATE, DELETE` on immutable audit/version/allocation tables).
   - Files: [000017_escrow_split_payments.up.sql](file:///A:/GolangProjects/Payments/payments/db/wallet/migrations/000017_escrow_split_payments.up.sql), [.down.sql](file:///A:/GolangProjects/Payments/payments/db/wallet/migrations/000017_escrow_split_payments.down.sql), [escrow.sql](file:///A:/GolangProjects/Payments/payments/db/wallet/queries/escrow.sql), [routing.sql](file:///A:/GolangProjects/Payments/payments/db/wallet/queries/routing.sql), [walletdb/](file:///A:/GolangProjects/Payments/payments/internal/wallet/walletdb/escrow.sql.go).

2. **Double-Entry Escrow Ledger Integration**:
   - Integrated balanced ledger postings in [escrow_ledger.go](file:///A:/GolangProjects/Payments/payments/internal/wallet/escrow_ledger.go): `SettleEscrowFundingFromProvider`, `SettleEscrowFundingFromWallet`, `PlaceEscrowHoldFromClearing`, `PlaceEscrowHoldFromWallet`, `PlaceEscrowHoldAndFundFromWallet`, `PostEscrowRelease`, `PostEscrowWalletRefund`, `ReserveEscrowRefund`, `SettleEscrowProviderRefund`, `CompensateEscrowRefundFailure`, `SettleBeneficiaryPayout`, `CompensateReversedPayout`, and `BalanceBreakdown`.
   - Updated [wallet/http.go](file:///A:/GolangProjects/Payments/payments/internal/wallet/http.go) (`GET /v1/wallets/{id}/balance` and `/escrow-balance`) so spendable `available_balance` excludes held balances while exposing `held_balance`, `pending_payout_balance`, and `total_balance`.
   - Updated [reconcile.go](file:///A:/GolangProjects/Payments/payments/internal/wallet/reconcile.go) (`payment_ledger_mismatch` for `escrow_id IS NOT NULL`) and added 7 Milestone 6 conservation & ledger-balance reconciliation checks.

3. **Escrow State Machine, Lifecycle & Checkout Bridge**:
   - Implemented state transitions (`CREATED` through `FAILED`, `EXPIRED`, `CANCELLED`) in [state.go](file:///A:/GolangProjects/Payments/payments/internal/escrow/state.go) and business operations in [service.go](file:///A:/GolangProjects/Payments/payments/internal/escrow/service.go) (create, pay, capture, confirm funding, place hold, partial/full release, partial/full refund, cancel, dispute, ops-only resolve dispute, expiry).
   - Connected Hosted Checkout & Payment Links via `EscrowPaymentHook` in [checkout/service.go](file:///A:/GolangProjects/Payments/payments/internal/checkout/service.go) so escrow-linked payment links fund escrow clearing/holds atomically inside `RunTx` and webhooks route cleanly across `"payment"`, `"payout"`, and `"refund"`.

4. **Deterministic Split Allocation Engine ([split.go](file:///A:/GolangProjects/Payments/payments/internal/escrow/split.go))**:
   - Pure rational `math/big` arithmetic supporting percentage (`bps` & exact percentages), fixed minor-unit rules, mixed rules (fee -> fixed -> percentage -> remainder), 5 remainder policies (`first_priority`, `largest_share`, `designated_beneficiary`, `merchant`, `exact_match`), floor vs half-up rounding, immutable configuration versions, and snapshotted `split_allocations`.

5. **Capability-Checked Provider Adapters & Payout Orchestration**:
   - Extended [provider.go](file:///A:/GolangProjects/Payments/payments/internal/provider/provider.go), [sandbox.go](file:///A:/GolangProjects/Payments/payments/internal/provider/sandbox/sandbox.go), [presets.go](file:///A:/GolangProjects/Payments/payments/internal/provider/sandbox/presets.go), and [routing](file:///A:/GolangProjects/Payments/payments/internal/routing/service.go) with delayed capture, split settlement, payouts, status lookup, and reversal capabilities (`sandbox_c` explicitly disables payouts & delayed capture).
   - Implemented [payouts.go](file:///A:/GolangProjects/Payments/payments/internal/escrow/payouts.go) with `UNKNOWN`-outcome pre-retry `LookupPayoutStatus` protection, exponential retry schedule, worker lease recovery with `fencing_token` CAS updates, webhook deduplication, and reversal compensation.

6. **APIs, Gateway, Webhooks, Notifications & Observability**:
   - Exposed `/v1/escrows/*`, `/v1/split-configs/*`, `/v1/payment-links/{id}/split-config`, `/v1/payments/{id}/allocations`, `/v1/beneficiaries/*`, `/v1/payouts/*`, `/v1/escrow/summary`, `/v1/admin/escrow/*` in [escrow/http.go](file:///A:/GolangProjects/Payments/payments/internal/escrow/http.go) and [gateway.go](file:///A:/GolangProjects/Payments/payments/internal/gateway/gateway.go).
   - Wired NATS JetStream subjects `wallet.events.escrow.>`, `wallet.events.split.>`, `wallet.events.payout.>` across [webhook/fanout.go](file:///A:/GolangProjects/Payments/payments/internal/webhook/fanout.go), [webhook/api.go](file:///A:/GolangProjects/Payments/payments/internal/webhook/api.go), [notification/message.go](file:///A:/GolangProjects/Payments/payments/internal/notification/message.go), and [cmd/notification/main.go](file:///A:/GolangProjects/Payments/payments/cmd/notification/main.go).
   - Added low-cardinality Prometheus metrics in [observability.go](file:///A:/GolangProjects/Payments/payments/internal/escrow/observability.go) and alert rules in [alerts-escrow.yml](file:///A:/GolangProjects/Payments/payments/deploy/prometheus/alerts-escrow.yml).

---

## 3. Architecture Decisions & Trade-Offs
- **Native Extension inside `cmd/wallet`**: Escrow & Split Payments live in `internal/escrow` inside the `wallet` binary so hold placement, release splits, ledger postings, and `outbox` writes execute in single ACID PostgreSQL transactions without distributed 2PC overhead.
- **Standard-Library `math/big.Rat` over External Decimal Crates**: Preserves exact fractional percentage calculation and deterministic integer minor-unit rounding with zero additions to `go.mod`.
- **Single-Ledger Liability Accounts**: Using `escrow_clearing`, `escrow_holds`, `refund_liability`, `beneficiary_payable`, and `escrow_fees` keeps `entries` + `account_balances` as the sole system of record while preventing held funds from appearing in `available_balance`.

---

## 4. Verification Summary (Observed Tool Runs)
- **Static Analysis & Lint (after final edit)**:
  - `go vet ./...` -> Passed (`exit 0`).
  - `buf lint` -> Passed (`exit 0`).
  - `go tool staticcheck ./internal/escrow ./internal/wallet ./internal/checkout ./internal/routing ./internal/gateway ./internal/webhook ./internal/notification ./internal/provider/... ./cmd/wallet ./cmd/notification` -> Passed (`exit 0`, 0 warnings).
  - `docker compose config -q` -> Passed (`exit 0`).
- **Unit & Package Tests (after final edit)**:
  - `go test -short -count=1 ./...` -> Passed across all packages (`auth`, `checkout`, `escrow`, `fx`, `gateway`, `neone2e`, `notification`, `platform/*`, `provider/sandbox`, `routing`, `subscription`, `transfer`, `transfer/risk`, `wallet`, `webhook`, `webhook/signature`; Docker/Neon integration tests skipped cleanly under `-short`).
- **Docker Integration, Concurrency & Race Suite (after final edit, PostgreSQL 17 + Redis 8)**:
  - `go test -race -p 4 -count=1 ./internal/escrow ./internal/wallet ./internal/checkout ./internal/gateway ./internal/webhook` -> All 5 packages passed with zero races (`escrow 19.933s`, `wallet 13.093s`, `checkout 20.339s`, `gateway 6.928s`, `webhook 8.697s`).
  - Covers Scenarios 1–9 (`internal_ledger_hold`, `provider_auth_hold`, partial releases, immutable v1 split snapshots across v2 edits, payment link split inheritance, mixed fixed+fee allocations, payout failure/reversal, ambiguous timeout + `LookupPayoutStatus`, concurrent 2-goroutine release race, dispute RBAC & freeze, expired job lease recovery, controllable test-clock expiration, HTTP IDOR/RBAC/credential checks, and `store.Reconcile` with 0 discrepancies).
  - Remaining service packages (`./internal/routing`, `./internal/subscription`, `./internal/auth`, `./internal/fx`, `./internal/notification`, `./internal/transfer`, `./internal/provider/sandbox`) also passed `-race -count=1` against Docker Testcontainers cleanly prior to removing 3 unused helpers in `internal/escrow/{service,types}.go`.
- **Live Neon Serverless PostgreSQL Verification**:
  - `go run ./cmd/wallet -migrate` -> Migrated live Neon `wallet` database to `schema_version=17`.
  - `go run ./cmd/wallet -verify-db` -> Verified `wallet_app` connected to Neon `PostgreSQL 18.7` over `TLS 1.3`.
  - `NEON_E2E=1 go test -v -count=1 ./internal/neone2e -run TestNeonIntegration` -> Passed (`64.497s`): verified `schema_version=17`, 34 system accounts, all 12 Milestone 6 tables, and `SQLSTATE 42501` append-only protections on `split_configuration_versions`, `split_allocations`, `payout_attempts`, and `escrow_events`.

---

## 5. Known Limitations & Remaining Work Before Real-Money Production
1. **No Live PSP Production Credentials Wired Yet**: Delayed capture, native splits, and external payouts execute exclusively via deterministic `sandbox` adapters (`sandbox_a`/`sandbox_b`/`sandbox_c`). Real provider adapters (e.g., Razorpay Route / Stripe Connect) must be implemented behind `provider.DelayedCaptureProvider` / `provider.PayoutProvider` / `provider.SplitSettlementProvider` after PSP underwriting.
2. **Legal, Custody & KYC Sign-Off Required**: Paynest ledger holds track internal accounting balances only; live regulated escrow custody, nodal/FBO accounts, automated KYC verification webhooks, tax withholding rules, and customer disclosure terms require compliance/legal approval prior to handling real customer money (see [security-and-compliance-readiness.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-6/security-and-compliance-readiness.md)).
3. **Frontend Deferred**: Next.js merchant/customer UI remains out of scope until Milestones 1–9 backend completion.
4. **Live Docker Compose Script**: `scripts/milestone6-demo.ps1` and `api/escrow-split.http` are provided for full 6-container HTTP walkthroughs; end-to-end automated HTTP validation in CI runs directly via `internal/escrow/integration_test.go` + `internal/gateway/gateway_test.go`.

---

## 6. Documentation Index (`docs/milestone-6/`)
All 18 Milestone 6 documentation deliverables are present:
1. [prerequisite-audit.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-6/prerequisite-audit.md)
2. [architecture.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-6/architecture.md)
3. [escrow-lifecycle.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-6/escrow-lifecycle.md)
4. [ledger-accounting.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-6/ledger-accounting.md)
5. [split-allocation-rules.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-6/split-allocation-rules.md)
6. [provider-capabilities.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-6/provider-capabilities.md)
7. [payout-orchestration.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-6/payout-orchestration.md)
8. [saga-and-recovery.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-6/saga-and-recovery.md)
9. [database-design.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-6/database-design.md)
10. [api-reference.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-6/api-reference.md)
11. [security-and-compliance-readiness.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-6/security-and-compliance-readiness.md)
12. [observability-and-alerts.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-6/observability-and-alerts.md)
13. [reconciliation.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-6/reconciliation.md)
14. [manual-configuration.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-6/manual-configuration.md)
15. [testing-strategy.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-6/testing-strategy.md)
16. [sandbox-e2e-guide.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-6/sandbox-e2e-guide.md)
17. [deployment-and-rollback.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-6/deployment-and-rollback.md)
18. [completion-report.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-6/completion-report.md)
