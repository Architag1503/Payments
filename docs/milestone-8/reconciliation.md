# Milestone 8 — Reconciliation & Discrepancy Handling (`internal/dispute/reconciliation.go`, `internal/wallet/reconcile.go`)

## 1. Automated Provider-vs-Internal Reconciliation
`RunProviderReconciliation` requires `ops`/`admin` role and an adapter declaring `supports_dispute_reconciliation = true`:
- Calls `DisputeProvider.ListDisputeReconciliations(ctx, from, to)`.
- Creates explicit `dispute_reconciliation_records` (`OPEN`) without silently altering ledger entries for:
  - `missing_internal_dispute` (provider dispute not present locally)
  - `status_mismatch` (provider status disagrees with internal status; flags dispute `REQUIRES_RECONCILIATION`)
  - `fee_mismatch` (provider fee != recorded fee)
  - `settlement_mismatch` (`WON` dispute with returned funds missing `RETURNED` posting)
  - `submission_mismatch` / syncing confirmed `SubmissionRef` onto local non-submitted records
  - `missing_provider_event` (active internal provider dispute absent from provider statement)
- Financial safeguards in `ledger_ops.go` also emit `insufficient_merchant_balance` and `duplicate_adjustment` exceptions rather than driving wallets negative or double-debiting merchants.

## 2. Ledger Conservation Invariants (`internal/wallet/reconcile.go`)
Paynest's continuous `ReconcileJob` includes 4 dispute-specific repeatable-read invariants:
1. `dispute_withheld_negative`: Ensures `dispute_withheld` system liability never drops below zero.
2. `dispute_withheld_balance`: Cross-checks net unreversed `WITHHOLD` minus settled `WON_RETURN`/`LOSS_DEBIT` (`uses_withheld = true`) plus `COMPENSATING_REVERSAL` adjustments per currency against `account_balances.balance` of `dispute_withheld`.
3. `dispute_duplicate_loss_debit`: Flags any dispute where posted `LOSS_DEBIT` exceeds `disputes.amount`.
4. `stale_dispute_submission`: Flags submissions stuck in `SUBMITTING` longer than 15 minutes.
