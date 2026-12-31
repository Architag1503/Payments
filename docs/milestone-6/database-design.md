# Milestone 6 — Database Design & Migrations

## 1. Overview & Compatibility
All Milestone 6 schema changes live in a single additive, transactional migration inside the `wallet` service migration stream:
- Up migration: [000017_escrow_split_payments.up.sql](file:///A:/GolangProjects/Payments/payments/db/wallet/migrations/000017_escrow_split_payments.up.sql)
- Down migration: [000017_escrow_split_payments.down.sql](file:///A:/GolangProjects/Payments/payments/db/wallet/migrations/000017_escrow_split_payments.down.sql)
- `sqlc` queries: [escrow.sql](file:///A:/GolangProjects/Payments/payments/db/wallet/queries/escrow.sql) & [routing.sql](file:///A:/GolangProjects/Payments/payments/db/wallet/queries/routing.sql)

Tested cleanly on both **local Docker PostgreSQL 17-alpine** and **Neon Serverless PostgreSQL 18.7** (`wallet_owner` for DDL migrations; least-privilege `wallet_app` at runtime).

---

## 2. Schema Additions & Reuse Strategy

### A. System Ledger Accounts (Per Currency: `USD`, `EUR`, `GBP`, `JPY`, `INR`)
Added `ON CONFLICT (name, currency) DO NOTHING` into the existing `accounts` table (`kind = 'system'`):
- `escrow_clearing` — transient escrow collection liability prior to placing or releasing a hold.
- `escrow_holds` — active internal escrow fund liability backing un-released/un-refunded escrow balances.
- `refund_liability` — funds reserved for in-flight external PSP refunds.
- `beneficiary_payable` — funds owed to external beneficiaries after release prior to confirmed payout settlement.
- `escrow_fees` — platform fee revenue earned on split releases.

### B. Extended Existing Tables
1. `providers`: Added 9 capability booleans (`supports_partial_refunds`, `supports_delayed_capture`, `supports_partial_capture`, `supports_authorization`, `supports_split_settlement`, `supports_managed_beneficiaries`, `supports_payouts`, `supports_payout_status_lookup`, `supports_payout_reversal`).
2. `payment_links`: Added nullable `split_config_id` (FK to `split_configurations`) and `split_config_version`.
3. `payments`: Added nullable `escrow_id` (FK to `escrow_arrangements`) plus partial unique index `payments_escrow_open_unique` forcing at most one active/succeeded payment per escrow (`WHERE escrow_id IS NOT NULL AND status IN ('CREATED','PROCESSING','PENDING','SUCCEEDED')`).

### C. New Tables
1. **`beneficiaries`**:
   - Stores merchant-scoped recipient metadata (`beneficiary_type`, `settlement_mode` `wallet|provider_payout`, `wallet_id`, `currency`, `provider_code`, `provider_beneficiary_ref`, `payout_method`, `kyc_status`, `status`).
   - Enforces check constraint that wallet mode has `wallet_id IS NOT NULL` and provider payout mode has `provider_code <> '' AND provider_beneficiary_ref <> ''`. Raw card PANs, CVVs, IFSC/IBANs, and secrets are rejected at the application layer before insert.
2. **`split_configurations`, `split_configuration_versions`, `split_configuration_rules`**:
   - Versioned parent configuration + append-only immutable version rows + rule lines (`allocation_type IN ('percentage', 'fixed', 'remainder')`, `percentage_bps`, `percentage_exact`, `fixed_amount_minor`, `priority`).
   - Historical escrows and payment links pin `(split_config_id, split_config_version)`, guaranteeing subsequent edits cannot mutate historic splits.
3. **`escrow_arrangements`**:
   - Central escrow state machine table tracking `expected_amount`, `funded_amount`, `held_amount`, `released_amount`, `refunded_amount`, `pending_release_amount`, `pending_refund_amount`, funding/settlement models, delayed authorization metadata (`provider_auth_ref`, `auth_status`, `auth_expires_at`), dispute columns, and `version` optimistic lock.
   - Conservation CHECK constraints guarantee `funded_amount >= released_amount + refunded_amount + pending_release_amount + pending_refund_amount`.
4. **`escrow_holds`**:
   - Tracks ledger-backed holds (`hold_tx_id` referencing `transactions`) with `remaining_amount` (`HELD`, `PARTIALLY_SETTLED`, `SETTLED`, `RELEASED`) and `UNIQUE (escrow_id, idempotency_key)`.
5. **`escrow_releases` & `escrow_refunds`**:
   - Immutable operation journals with unique `(escrow_id, idempotency_key)`, linking `ledger_tx_id` / `reserve_tx_id` / `settle_tx_id` and actor audit metadata.
6. **`split_allocations`** (append-only):
   - Immutable snapshotted per-recipient amounts and serialized rule snapshots linked to `escrow_id`, `escrow_release_id`, and `payment_id`.
7. **`payout_instructions` & `payout_attempts`**:
   - `payout_instructions` tracks `NOT_STARTED -> QUEUED -> PROCESSING -> PENDING/SUCCEEDED/FAILED/UNKNOWN/REQUIRES_RECONCILIATION/REVERSED`, unique `idempotency_key`, unique `(provider_code, provider_payout_ref)` when non-empty, `lease_owner`, `lease_expires_at`, `fencing_token`, CHECK constraint `((status <> 'SUCCEEDED' OR settlement_tx_id IS NOT NULL) AND (status IN ('SUCCEEDED', 'REVERSED') OR settlement_tx_id IS NULL))`, and CHECK `status <> 'REVERSED' OR (reversal_tx_id IS NOT NULL AND settlement_tx_id IS NOT NULL)`.
   - `payout_attempts` is an append-only execution & lookup trace.
8. **`escrow_events`** (append-only):
   - Full state transition audit history with correlation IDs and actors.

---

## 3. Least-Privilege Permissions & Append-Only Guarantees
`wallet_app` is granted `SELECT, INSERT, UPDATE` on operational state tables and strictly `SELECT, INSERT` (`REVOKE UPDATE, DELETE`) on immutable historical tables:
- `split_configuration_versions`
- `split_allocations`
- `payout_attempts`
- `escrow_events`

Attempts by `wallet_app` to `UPDATE` or `DELETE` these tables fail at PostgreSQL privilege enforcement with `SQLSTATE 42501`.
