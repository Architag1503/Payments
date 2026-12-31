# Milestone 6 — Double-Entry & Operational Reconciliation

Implemented directly inside [reconcile.go](file:///A:/GolangProjects/Payments/payments/internal/wallet/reconcile.go) (`wallet.Store.Reconcile`) and exposed to authorized ops roles via `POST /v1/admin/escrow/reconcile` (`escrow.Service.TriggerReconciliation`) as well as scheduled daily/periodic `reconcile` leader jobs.

---

## 1. Existing Payment Invariant Adaptation
Previously, `payment_ledger_mismatch` required every `SUCCEEDED` row in `payments` to credit `merchant_wallet_id`. In Milestone 6, escrow-funded payments (`p.escrow_id IS NOT NULL`) settle directly into the system `escrow_clearing` liability (and `escrow_holds` when `auto_hold=true`).
`reconcile.go` now evaluates:
```sql
SELECT count(e.id) FILTER (
    WHERE e.direction = 'credit' AND e.amount = p.amount AND e.currency = p.currency
      AND ((p.escrow_id IS NULL AND e.account_id = p.merchant_wallet_id)
        OR (p.escrow_id IS NOT NULL AND a.kind = 'system' AND a.name = 'escrow_clearing'))
)
```
ensuring zero false positives on escrow settlements while detecting any unposted or mis-directed payment ledger entry.

---

## 2. Milestone 6 Financial & State Invariants

Every reconciliation run checks all 7 escrow/split/payout invariants cleanly in one consistent database snapshot alongside Milestones 1–5 checks:

1. **`escrow_clearing_balance`**:
   - Per currency, net credit balance of system account `escrow_clearing` **must equal** `SUM(funded_amount - released_amount - refunded_amount - pending_refund_amount)` across escrows in `FUNDED` state (or `DISPUTED` when `pre_dispute_status = 'FUNDED'` / unheld).
2. **`escrow_holds_balance`**:
   - Per currency, net credit balance of system account `escrow_holds` **must equal** `SUM(remaining_amount)` across open rows in `escrow_holds` (`status IN ('HELD', 'PARTIALLY_SETTLED')`).
3. **`refund_liability_balance`**:
   - Per currency, net credit balance of system account `refund_liability` **must equal** `SUM(amount)` across external provider `escrow_refunds` rows still in flight (`status IN ('PENDING', 'PROCESSING', 'UNKNOWN', 'REQUIRES_RECONCILIATION')`).
4. **`beneficiary_payable_balance`**:
   - Per currency, net credit balance of system account `beneficiary_payable` **must equal** `SUM(amount)` across `provider_payout` rows in `payout_instructions` not yet finalized (`status IN ('NOT_STARTED', 'QUEUED', 'PROCESSING', 'PENDING', 'FAILED', 'UNKNOWN', 'REQUIRES_RECONCILIATION', 'REVERSED')`). Note that a reversed payout restores `beneficiary_payable`, keeping this invariant exact even after reversals.
5. **`escrow_conservation_invariant`**:
   - For every escrow arrangement: `funded_amount - released_amount - refunded_amount - pending_release_amount - pending_refund_amount >= 0`, and once `RELEASED` or `REFUNDED` remaining balance must be `0`.
6. **`split_allocation_release_mismatch`**:
   - For every `escrow_releases` row (`SUCCEEDED`), `SUM(split_allocations.amount)` grouped by `escrow_release_id` **must equal** `escrow_releases.amount` (when split allocations exist).
7. **`stale_unknown_payout`**:
   - Detects any `provider_payout` stuck in `PROCESSING`, `UNKNOWN`, or `REQUIRES_RECONCILIATION` for longer than 15 minutes (`updated_at < now() - interval '15 minutes'`), flagging manual provider settlement statement verification.

---

## 3. Handling Provider Statement Mismatches
1. When an automated `LookupPayoutStatus` indicates `Found == true` with a different status than local state (e.g., local `FAILED`/`UNKNOWN`, provider `SUCCEEDED` or `REVERSED`), Paynest posts balanced settlement or compensating entries inside `RunTx` gated by the row `fencing_token` — never deleting or overwriting prior ledger rows.
2. When `LookupPayoutStatus` is unsupported (`SupportsPayoutStatusLookup = false`), returns `Found = false` unexpectedly after prior acceptance, or mismatches amount/currency, the payout enters `REQUIRES_RECONCILIATION`, triggers alert `EscrowReconciliationMismatches`, and awaits manual operator verification with compensating ledger entries.
