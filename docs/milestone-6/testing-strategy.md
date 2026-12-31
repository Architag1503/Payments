# Milestone 6 — Testing Strategy & Coverage Matrix

All automated tests run without external production credentials using pure Go unit tests, Docker Testcontainers (PostgreSQL 17 + Redis 8), gateway HTTP integration tests, and Neon serverless compatibility suites.

---

## 1. Unit Tests (`internal/escrow`, `internal/webhook`, `internal/notification`)
- **Split Engine ([split_test.go](file:///A:/GolangProjects/Payments/payments/internal/escrow/split_test.go))**:
  - Exact percentage allocations (50/30/20, `percentage_exact: "33.3333"`).
  - Fixed + percentage mixed allocations + platform fee deduction (`deduct_before_split`).
  - All 5 remainder policies (`first_priority`, `largest_share`, `designated_beneficiary`, `merchant`, `exact_match`).
  - Floor vs Half-Up rounding & zero-decimal currency precision (`JPY`).
  - Rejection of invalid configs: empty rules, `>100%`, `<100%` without remainder, duplicate beneficiary, currency mismatch, negative amounts, over-allocation (`ErrOverAllocation`), and under-allocation (`ErrUnderAllocation`).
- **State Machines, Credentials & Capabilities ([state_test.go](file:///A:/GolangProjects/Payments/payments/internal/escrow/state_test.go))**:
  - Permitted & forbidden `EscrowState` and `PayoutStatus` transitions.
  - `rejectRawCredentials` catching PAN patterns, `secret_key_live_*`, `ifsc=...`, `iban:...`, `cvv=...`.
  - Explicit capability error verification (`sandbox_c` returning `ErrPayoutNotSupported`, `ErrDelayedCaptureNotSupported`, `ErrSplitSettlementNotSupported`).
- **Webhook & Notifications ([fanout_escrow_test.go](file:///A:/GolangProjects/Payments/payments/internal/webhook/fanout_escrow_test.go), [payment_message_test.go](file:///A:/GolangProjects/Payments/payments/internal/notification/payment_message_test.go))**:
  - Verifies registration of all M6 webhook event contracts (`wallet.escrow.*`, `wallet.split.*`, `wallet.payout.*`) and notification message formatting.

---

## 2. Integration, Concurrency & Failure-Injection Suite ([integration_test.go](file:///A:/GolangProjects/Payments/payments/internal/escrow/integration_test.go))
Uses `testkit.Main` with real PostgreSQL 17 (full migrations `000001..000017`) and Redis 8, asserting `store.Reconcile(ctx)` (`0` discrepancies) after every scenario:
- **Scenarios 1 & 2**: Escrow creation, idempotency replay vs `ErrKeyReused` conflict, Paynest Wallet funding into `escrow_holds`, spend isolation blocking customer/merchant wallet withdrawals on held funds, partial release (`4,000` + `6,000`), over-release rejection, and duplicate release prevention.
- **Scenarios 3 & 4**: Multi-beneficiary split allocation (`50%` wallet / `30%` provider payout / `20%` wallet), immutable version pinning when split config updates to `v2` after escrow creation, `PaymentLink` split attachment inheritance through Hosted Checkout `PaySession`, mixed fixed + fee (`250 bps`) calculations, and `GET /v1/payments/{id}/allocations`.
- **Scenarios 5 & 6**: Scripted payout failure (`FAILED`) preserving `beneficiary_payable` balance -> retry -> scripted ambiguous timeout (`UNKNOWN`) -> mandatory pre-retry `LookupPayoutStatus` recovering `SUCCEEDED` without creating a second payout -> payout reversal webhook posting compensating ledger entries -> `sandbox_c` unsupported capability rejection.
- **Scenarios 7, 8 & 9**: Delayed provider authorization (`FundingProviderAuthHold`) + capture into `escrow_holds`, duplicate provider payment webhook idempotency, 2-goroutine concurrent release race (`sync.WaitGroup` verifying only one INR 7,000 release succeeds out of INR 10,000 held), active dispute restriction blocking release/refund, non-ops `ResolveDispute` rejection (`403` / `ErrUnauthorizedAction`), ops dispute resumption + partial wallet refund, controllable test-clock escrow expiry sweep, crashed worker expired-lease recovery (`fencing_token` bump), HTTP tenant isolation (IDOR `404`), RBAC enforcement (`403` vs `200`), raw credential rejection (`422`), and `/v1/wallets/{id}/escrow-balance`.

---

## 3. Gateway & Neon E2E Coverage
- [gateway_test.go](file:///A:/GolangProjects/Payments/payments/internal/gateway/gateway_test.go): Verifies unauthenticated `401` and authenticated JWT proxy pass-through across all Milestone 6 endpoints.
- [neon_e2e_test.go](file:///A:/GolangProjects/Payments/payments/internal/neone2e/neon_e2e_test.go): Verifies Neon `wallet` schema `version=17`, 34 system ledger accounts, 12 M6 tables, and SQLSTATE `42501` append-only protections on `split_configuration_versions`, `split_allocations`, `payout_attempts`, and `escrow_events`.
