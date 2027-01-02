# Paynest — Financial Correctness & Double-Entry Ledger Review (`docs/engineering-audit/financial-correctness-review.md`)

**Audit Date:** 2027-01-02  
**Primary Authoritative Ledger Package:** `internal/wallet/`  
**Derived Domain Consumers:** `internal/checkout`, `internal/subscription`, `internal/escrow`, `internal/approval`, `internal/dispute`, `internal/intelligence`

## 1. Double-Entry Accounting & Invariant Controls

- **Single Authoritative Ledger**: All financial state mutations commit to Postgres `transactions` and `entries` atomically via `internal/wallet/ledger.go` using `pgx.ReadCommitted` with explicit `FOR UPDATE` locks ordered deterministically (`internal/wallet/transfer.go`). No parallel ledger was introduced across Milestones 3–9.
- **Integer Minor Units & Multi-Currency Separation**: Monetary values use `int64` minor units strictly (`internal/fx`), preventing floating-point rounding drift and preventing implicit cross-currency mixing.
- **Append-Only Journal Discipline**: Posted entries are never updated or deleted; reversals, refunds, and chargeback recoveries post compensating debit/credit entries.
- **Hold Separation**: Wallet transfers and holds isolate spendable vs held balances (`holds`, `escrow_holds`) so reserved balances cannot be spent twice.

## 2. Continuous Reconciliation Checks (`internal/wallet/reconcile.go`)

Verified live (`reconciliation_discrepancies 0` on Compose `/metrics` after full M1–M9 E2E + k6 traffic):

1. `trial_balance` — sum(`debits - credits`) == `0` per currency across all ledger entries.
2. `unbalanced_transaction` — sum(`debits - credits`) == `0` per `(transaction_id, currency)`.
3. `overdrawn_wallet` — zero customer/merchant `wallet` accounts have negative balance.
4. `holds_account` — `system/holds` balance equals sum of open `holds.amount` per currency.
5. `outbox_lag` — no unpublished `outbox` event older than 300s.
6. `payment_ledger_mismatch` — every `SUCCEEDED` checkout payment equals its ledger credit on `merchant_wallet_id` or `escrow_clearing`.
7. `payment_non_succeeded_settled` — non-`SUCCEEDED` payments never link to a settled ledger transaction.
8. `stale_processing_payment` — alerts on payments stuck in `PROCESSING` > 15m.
9. `escrow_clearing_balance` — `system/escrow_clearing` matches unheld escrow balances across `FUNDED`/`DISPUTED`/`REFUND_PENDING`.
10. `escrow_holds_balance` — `system/escrow_holds` matches remaining held amounts (`escrow_holds.remaining_amount > 0`).
11. `refund_liability_balance` — `system/refund_liability` matches active/unknown external `escrow_refunds` and `payment_refunds`.
12. `beneficiary_payable_balance` — `system/beneficiary_payable` matches unsettled/reversed external `payout_instructions`.
13. `escrow_conservation_invariant` — `released + refunded + pending_release + pending_refund <= funded_amount`.
14. `split_allocation_release_mismatch` — succeeded release distributable amount equals non-fee `split_allocations`.
15. `stale_unknown_payout` — flags `PROCESSING`/`UNKNOWN`/`REQUIRES_RECONCILIATION` payouts > 15m.
16. `payment_refund_over_limit` — sum of active/settled `payment_refunds` <= `payments.amount`.
17. `stale_approval_execution` — flags `QUEUED`/`EXECUTING`/`REQUIRES_REVIEW` approval instructions > 15m.

Domain-specific reconciliations (`internal/dispute/reconciliation.go`, `internal/intelligence/reconciliation.go`, `internal/subscription/reporting.go`) additionally verify provider dispute/chargeback parity, subscription billing-cycle uniqueness, and analytics read-model totals without ever mutating the authoritative ledger.

## 3. Domain-Specific Financial Controls Audited

| Domain | Verified Behavior | Live / `-race` Status |
|---|---|---|
| **Checkout & Routing** | Idempotent payment session billing, explicit capability checks, `UNKNOWN` provider outcome handling | **Verified** (`internal/checkout` & `internal/routing` `-race` PASS; E2E payment replay PASS) |
| **Subscriptions** | Unique billing cycles, calendar-aware dates, retry/dunning policies, lease recovery | **Verified** (`internal/subscription` `-race` PASS; E2E plan + mandate + cycle PASS) |
| **Escrow & Splits** | Rational `math/big` split calculation (`internal/escrow/split.go`), immutable split version snapshots, `HELD -> PARTIALLY_RELEASED -> RELEASED` transitions | **Verified** (`internal/escrow` `-race` PASS; E2E split + partial + full release PASS) |
| **Approvals** | Immutable canonical SHA-256 + HMAC snapshot digest verified pre-execution; execution runs via originating service adapters | **Verified** (`internal/approval` `-race` PASS; E2E 202 gate -> 403 block -> checker approve -> worker `SUCCEEDED`) |
| **Disputes** | No automatic ledger refund on open; external `WON`/`LOST` requires provider/recon provenance; `dispute_withheld` vs confirmed loss | **Verified** (`internal/dispute` 10x `-race` PASS; E2E dispute workflow & resolve PASS) |
| **Financial Intelligence** | Multi-currency separation, pending/failed excluded from settled spend, refund offsets, idempotent savings contributions (`k6` & E2E zero duplicate debit), non-mutating analytics reconciliation | **Verified** (`internal/intelligence` 10x `-race` PASS; live `13,814` facts projected; `0` dead letters post-fix) |
