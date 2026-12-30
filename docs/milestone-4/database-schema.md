# Milestone 4 Database Schema (`wallet` & `auth`)

## 1. Migrations Added

1. **`db/wallet/migrations/000014_smart_routing.up.sql`** (owner: `wallet_owner`)
2. **`db/auth/migrations/000004_admin_role.up.sql`** (owner: `auth_owner`)

Both migrations execute through `<SVC>_MIGRATION_DATABASE_URL` (direct unpooled DSN on Neon or owner DSN locally) and preserve all historical migrations unaltered.

---

## 2. Entity Summary (`wallet` Database)

| Table | Purpose | Key Constraints & Indexes | `wallet_app` Grants |
|---|---|---|---|
| `providers` | Provider catalog & capability metadata | `provider_code` UNIQUE regex check, `min_amount <= max_amount`, `environment IN ('sandbox','production')` | `SELECT, INSERT, UPDATE, DELETE` |
| `provider_accounts` | Merchant sub-account bindings (refs only; no raw secrets) | Unique `(provider_id, coalesce(merchant_id, nil), environment)` | `SELECT, INSERT, UPDATE, DELETE` |
| `provider_fee_schedules` | Explicit versioned fee schedules (bps + minor fixed fee) | `UNIQUE (provider_id, currency, payment_method, version)`, active partial index | `SELECT, INSERT, UPDATE, DELETE` |
| `routing_policies` | Active/inactive scoped routing policies | Partial unique index `routing_policies_active_scope_idx`, scope/merchant check constraint | `SELECT, INSERT, UPDATE, DELETE` |
| `routing_policy_versions` | Immutable snapshot of every policy version & activation | `UNIQUE (policy_id, version)` | `SELECT, INSERT` (**append-only**) |
| `routing_decisions` | Immutable audit snapshot of routing evaluation & failover | Indexed by `(payment_id, created_at)`, `(merchant_id, created_at DESC)`, `(selected_provider_code, created_at DESC)` | `SELECT, INSERT` (**append-only**) |
| `provider_circuit_states` | Durable circuit breaker state backing Redis | PK `provider_code`, `state IN ('CLOSED','OPEN','HALF_OPEN')` | `SELECT, INSERT, UPDATE, DELETE` |
| `circuit_breaker_events` | Immutable circuit transition & admin reset log | Indexed `(provider_code, id DESC)` | `SELECT, INSERT` (**append-only**) |
| `provider_health_snapshots` | Materialized `5m/15m/1h/24h/7d` health & latency percentiles | PK `(provider_code, environment, payment_method, currency, window_label)` | `SELECT, INSERT, UPDATE, DELETE` |
| `audit_log` | Administrative & operator control audit trail | Matches `internal/platform/audit` schema | `SELECT, INSERT` (**append-only**) |

### Additive Extensions to Existing Milestone 3 Tables
- **`payments`:** Relaxed `payment_method` check to `^[a-z][a-z0-9_]{1,63}$` for extensible PSP methods; added `region`, `routing_decision_id`, `attempt_count`.
- **`provider_attempts`:** Added `'unknown'` to `status` check constraint; added `routing_decision_id`, `provider_account_id`, `idempotency_key`, `request_fingerprint`, `error_classification`, `response_metadata`, `started_at`, `completed_at`, plus indexes `(provider, created_at DESC, id DESC)` and partial index on `status IN ('timeout','unknown','failed')`.

### `auth` Database (`000004_admin_role`)
- Relaxes `users.roles` constraint from `ARRAY['reviewer']` to `ARRAY['reviewer', 'admin']` while preserving `REVOKE UPDATE ON users FROM auth_app`.
