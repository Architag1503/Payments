# 04 — Database Design

Each microservice owns a dedicated PostgreSQL 17 database (`wallet`, `auth`, `transfer`, `notification`, `webhook`) initialized by `deploy/postgres/00-roles.sql`, `01-create-databases.sql`, and `02-extensions.sql`.

## Role Separation & Least Privilege
- **`<service>_owner`**: Owns the database, schema, and tables; used exclusively by `-migrate` jobs/containers to apply DDL.
- **`<service>_app`**: Runtime role with `CONNECT` on its own database only (`PUBLIC` revoked) and `SELECT, INSERT, UPDATE, DELETE` defaults, further restricted on append-only tables.

## Schema Summary Across All 5 Databases

### 1. `wallet` (10 migrations: `000001` – `000010`)
- `accounts`: `id (uuid PK)`, `owner_id (uuid)`, `kind ('wallet' | 'system')`, `name`, `currency (^[A-Z]{3}$)`, `normal_balance ('debit' | 'credit')`, unique constraints for `(owner_id, currency)` on wallets and `(name, currency)` on system accounts (`settlement`, `fx_clearing`, `fx_fees`).
- `transactions` & `entries`: Double-entry journal.
  - `check_transaction_balanced()` (`DEFERRABLE INITIALLY DEFERRED` constraint trigger) enforces at `COMMIT` that every transaction has entries and `sum(debit - credit) = 0` per currency.
  - `forbid_ledger_changes()` trigger + `REVOKE UPDATE, DELETE ON transactions, entries FROM wallet_app` (`000009`) guarantees immutability.
- `account_balances` (view): Aggregates `entries` per `account_id` signed by `normal_balance`.
- `entries_account_id_created_at_idx` (`000010`): Covering index `CREATE INDEX CONCURRENTLY ... ON entries (account_id, created_at, id) INCLUDE (direction, amount)` enabling index-only scans for CSV statements and historical balances.
- `idempotency_keys`: `(scope, key)` composite PK, `fingerprint` SHA-256 hash, `status`, `response_body`, `expires_at`.
- `outbox`: `id`, `event_id (UNIQUE)`, `subject`, `payload`, `trace_context`, `published_at`.
- `holds`: Transfer reservation lifecycle (`held -> captured | released`), `settled_to`, `tx_id`.
- `fx_quotes`: Expiring FX quotes (`rate numeric(20,10)`, `fee_bps`, `expires_at`, `used_at`).
- `job_runs`: Reconciliation job execution history and JSONB discrepancy summaries.

### 2. `auth` (3 migrations: `000001` – `000003`)
- `users`: `id`, normalized `email (UNIQUE)`, Argon2id `password_hash`, `roles text[]` (`CHECK (roles <@ ARRAY['reviewer'])`; `UPDATE` revoked from `auth_app`).
- `refresh_tokens`: Rotating refresh token hash (`token_hash UNIQUE`), `family_id`, `replaced_by`, `revoked_at`, `expires_at` for reuse detection and family revocation.

### 3. `transfer` (5 migrations: `000001` – `000005`)
- `transfers`: Saga record (`id`, `user_id`, `from_wallet_id`, `to_wallet_id`, `amount`, `currency`, `idempotency_key`, `state`, `review_reason`, `trace_context`).
- `transfer_steps`: Append-only step audit history (`UPDATE, DELETE` revoked from `transfer_app`).
- `outbox`: Transactional event outbox with `trace_context`.
- `risk_decisions`: Append-only risk rule & velocity scoring outputs (`UPDATE, DELETE` revoked from `transfer_app`).
- `audit_log`: Sensitive action trail (`REVOKE ALL` then `GRANT INSERT` to `transfer_app` — write-only at runtime).

### 4. `notification` (1 migration: `000001`)
- `notifications`: Deduplication table (`event_id PK`) ensuring at-most-once email delivery.
- `dead_letters`: Failed NATS deliveries (`stream`, `seq`, `subject`, `payload`, `deliveries`, `error`, `replayed_at`).

### 5. `webhook` (1 migration: `000001`)
- `endpoints`: Per-user subscribed webhook URLs, `event_types`, HMAC signing `secret`.
- `deliveries`: Outbound delivery attempts, exponential backoff scheduling (`next_attempt_at`), HTTP status, `state` (`pending | succeeded | failed`), and manual replay support.
