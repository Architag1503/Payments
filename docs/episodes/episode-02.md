# Episode 02 — Double-Entry Ledger

1. **What was implemented**: Added PostgreSQL double-entry ledger schema (`000001_init_ledger`), per-service database initialization (`deploy/postgres/01-create-databases.sql`), and `Makefile` migration targets (`migrate-up`, `migrate-down`, `migrate-version`, `migrate-new`).
2. **Why the feature is required**: Financial ledgers cannot rely on mutable balance columns that lose auditability or allow money creation/loss; double-entry bookkeeping guarantees every cent has an origin and destination.
3. **Architecture & design decisions**:
   - `entries` references `accounts (id, currency)` via composite FK to enforce matching currency.
   - `DEFERRABLE INITIALLY DEFERRED` constraint triggers (`check_transaction_balanced`) validate debits == credits per currency at `COMMIT`.
   - `forbid_ledger_changes` triggers block `UPDATE`/`DELETE` on `transactions` and `entries`.
   - `account_balances` view derives balances dynamically using `normal_balance` (`debit` vs `credit`).
4. **Important files**:
   - `db/wallet/migrations/000001_init_ledger.up.sql` & `.down.sql` — Schema, triggers, view.
   - `deploy/postgres/01-create-databases.sql` — Creates `wallet`, `auth`, `transfer` DBs.
   - `Makefile` — `golang-migrate` CLI targets.
5. **Important Go concepts**: Clean separation of schema evolution (`golang-migrate` versioned up/down SQL) before database access code generation.
6. **Commands executed**:
   - `git merge --ff-only origin/ep02`
   - `docker compose up -d --wait` + applied `01-create-databases.sql`
   - `make migrate-up`, `make migrate-version`, `make migrate-down`, `make migrate-up`
   - `psql` verification of balanced commit, unbalanced rejection, and `UPDATE` rejection.
7. **Tests performed**: Verified migration up/down/up round-trip (`version=1`); proved balanced deposit yields `alice=1000, bank=1000`, unbalanced insert fails with `check_violation`, and `UPDATE entries` raises append-only `restrict_violation`.
8. **Common errors & solutions**: `pgdata` created in Ep 01 skips `/docker-entrypoint-initdb.d`, so `01-create-databases.sql` must be applied explicitly when advancing incrementally.
9. **Relevant interview questions**: Why must `check_transaction_balanced` be `DEFERRABLE INITIALLY DEFERRED`? Why derive balances from `entries` rather than storing a mutable `balance` column?
10. **Git commit hash**: `28eeb85` (`28eeb85e7088e3e2a835e8516818628e9267f2e1`)
