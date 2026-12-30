# Milestone 5 Database Schema & Ownership

All subscription and recurring billing tables reside cleanly inside the **`wallet` PostgreSQL database**, co-located with `accounts`, `transactions`, `entries`, `payments`, `providers`, and `outbox` so ACID invariants require zero distributed two-phase commit.

Migrations applied cleanly in both **Local Docker PostgreSQL 17** and **Neon PostgreSQL**:
- [000015_subscriptions_recurring_billing.up.sql](file:///a:/GolangProjects/Payments/payments/db/wallet/migrations/000015_subscriptions_recurring_billing.up.sql) / `.down.sql`
- [000016_provider_recurring_defaults.up.sql](file:///a:/GolangProjects/Payments/payments/db/wallet/migrations/000016_provider_recurring_defaults.up.sql) / `.down.sql`

## 1. Entity Relationship Diagram

```mermaid
erDiagram
    subscription_plans ||--o{ subscription_prices : "immutable versions"
    subscription_plans ||--o{ subscriptions : "subscribes to"
    subscription_prices ||--o{ subscriptions : "locks contracted price"
    payment_authorizations ||--o{ subscriptions : "authorizes recurring debit"
    retry_policies ||--o{ subscriptions : "governs dunning"
    subscriptions ||--o{ billing_cycles : "1 cycle per period"
    subscriptions ||--o{ subscription_events : "append-only history"
    billing_cycles ||--|| billing_jobs : "1 durable job per cycle"
    billing_cycles ||--|| invoices : "at most 1 invoice"
    billing_cycles ||--o{ billing_attempts : "collection attempts"
    invoices ||--o{ invoice_line_items : "append-only lines"
    billing_cycles ||--o{ payments : "UNIQUE active/succeeded index"
    invoices ||--o{ payments : "settles invoice"
```

## 2. Table Summary & Key Constraints

| Table | Purpose | Key Constraints / Protection |
|---|---|---|
| `subscription_plans` | Merchant plan catalog & currency | FK `(merchant_wallet_id, currency)` -> `accounts`, `CHECK (amount_minor > 0)` |
| `subscription_prices` | Immutable price versions per plan | `UNIQUE (plan_id, version)` |
| `payment_authorizations` | Non-secret mandate & wallet consent | Checks PAN/CVV exclusion in Go layer + consent checks |
| `retry_policies` | Platform & merchant dunning rules | Seeded `default-dunning-schedule` (`[86400, 259200, 432000]`) |
| `subscriptions` | Customer subscription state machine | Partial `UNIQUE` `subscriptions_active_customer_plan_idx`, merchant idem index `subscriptions_merchant_idem_idx` |
| `billing_cycles` | Canonical billing cycle identity | `UNIQUE (cycle_key)` and `UNIQUE (subscription_id, period_start, period_end, billing_type)` |
| `billing_jobs` | Durable lease & fence queue | `UNIQUE (billing_cycle_id)`, `fencing_token bigint`, composite index `(status, available_at)` |
| `invoice_sequences` | Concurrency-safe invoice numbering | Per-merchant atomic sequence counter (`last_sequence`) |
| `invoices` | Immutable financial statements | `UNIQUE (billing_cycle_id)`, `UNIQUE (merchant_id, invoice_number)`, DB trigger `enforce_invoice_immutability` |
| `invoice_line_items` | Line items inside invoice | `wallet_app` has `SELECT, INSERT` only (`UPDATE, DELETE` revoked) |
| `billing_attempts` | Collection attempt trace & classification | `UNIQUE (billing_cycle_id, attempt_number)`, `wallet_app` has `SELECT, INSERT` only |
| `subscription_events` | Immutable lifecycle audit stream | `wallet_app` has `SELECT, INSERT` only |

## 3. Existing Table Extensions (`providers` & `payments`)

- `providers`: Added `supports_recurring boolean NOT NULL DEFAULT false` (`000015`) and backfilled `sandbox`, `sandbox_a`, `sandbox_b` to `true` (`000016`) while leaving `sandbox_c = false` for capability filtering.
- `payments`:
  - Made `payment_link_id` and `checkout_session_id` nullable and added `subscription_id`, `billing_cycle_id`, `invoice_id`, `authorization_id` with `payments_origin_check` (`payment_link_id IS NOT NULL OR checkout_session_id IS NOT NULL OR subscription_id IS NOT NULL`).
  - Added partial unique index `payments_cycle_active_or_succeeded_idx ON payments (billing_cycle_id) WHERE billing_cycle_id IS NOT NULL AND status IN ('CREATED','PENDING','PROCESSING','SUCCEEDED')`.
