# Milestone 3: Database Schema Design

Milestone 3 extends **two** existing microservice databases (`wallet` and `webhook`) strictly along service ownership boundaries. Historical migrations (`wallet` `000001`–`000011`, `webhook` `000001`) remain completely untouched.

---

## 1. Entity Relationship Overview

```mermaid
erDiagram
    WALLET_ACCOUNTS ||--o{ PAYMENT_LINKS : "receives funds into"
    PAYMENT_LINKS ||--o{ CHECKOUT_SESSIONS : "opens"
    PAYMENT_LINKS ||--o{ PAYMENTS : "collects"
    CHECKOUT_SESSIONS ||--o{ PAYMENTS : "attempts"
    WALLET_TRANSACTIONS ||--o| PAYMENTS : "settles in ledger"
    PAYMENTS ||--o{ PAYMENT_STATE_EVENTS : "audits transitions"
    PAYMENTS ||--o{ PROVIDER_ATTEMPTS : "records calls"
    PAYMENT_ASSETS ||--o| PAYMENTS : "optional receipt PDF/object"

    PROVIDER_WEBHOOK_EVENTS {
        uuid id PK
        text provider
        text provider_event_id "UNIQUE(provider, provider_event_id)"
        text event_type
        boolean signature_verified
        text status "received|processing|retry|processed|dead_letter"
        int retry_count
    }
```

---

## 2. `wallet` Database Extensions (`000012` – `000013`)

### Migration `000012_inr_currency.up.sql`
Seeds required system accounts for `INR` (`settlement`, `holds`, `fx`, `fx_fees`) and introduces `provider_clearing` debit system accounts (`INR`, `USD`, `EUR`, `GBP`, `JPY`) to fund external provider settlements with balanced double-entry accounting.

### Migration `000013_payment_links_checkout.up.sql`
Creates core Payment Links & Checkout schema:

1. **`payment_links`**
   - `id uuid PRIMARY KEY DEFAULT gen_random_uuid()`
   - `public_id text NOT NULL UNIQUE` — unpredictable `pl_<token>` used in public shareable URLs.
   - `merchant_id uuid NOT NULL` — authenticated Paynest user owning the link.
   - `merchant_wallet_id uuid NOT NULL REFERENCES accounts (id)` — receiving merchant wallet in matching currency.
   - `title text NOT NULL DEFAULT ''`, `description text NOT NULL DEFAULT ''`
   - `amount bigint NOT NULL CHECK (amount > 0)` — minor units (`int64`).
   - `currency text NOT NULL CHECK (currency ~ '^[A-Z]{3}$')`
   - `allowed_methods text[] NOT NULL DEFAULT ARRAY['paynest_wallet', 'sandbox_card', 'sandbox_upi']`
   - `reusable boolean NOT NULL DEFAULT false` — controls whether single successful payment completes the link or keeps it active for multiple customers.
   - `status text NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'completed', 'expired', 'deactivated'))`
   - `customer_email text NOT NULL DEFAULT ''`, `customer_name text NOT NULL DEFAULT ''`
   - `metadata jsonb NOT NULL DEFAULT '{}'::jsonb`
   - `expires_at timestamptz NOT NULL`
   - `deactivated_at timestamptz`, `created_at timestamptz NOT NULL DEFAULT now()`, `updated_at timestamptz NOT NULL DEFAULT now()`
   - Composite index: `(merchant_id, status, created_at DESC)`, partial expiration index `(expires_at) WHERE status = 'active'`.

2. **`checkout_sessions`**
   - `id uuid PRIMARY KEY DEFAULT gen_random_uuid()`
   - `payment_link_id uuid NOT NULL REFERENCES payment_links (id)`
   - `merchant_id uuid NOT NULL`
   - `token_hash text NOT NULL UNIQUE` — hex SHA-256 of raw 256-bit random `cs_<token>`; raw session token is never stored in DB.
   - `status text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'processing', 'completed', 'expired', 'cancelled'))`
   - `customer_id uuid` — optional authenticated payer user ID.
   - `customer_email text NOT NULL DEFAULT ''`, `customer_name text NOT NULL DEFAULT ''`
   - `selected_method text NOT NULL DEFAULT ''`
   - `currency text NOT NULL CHECK (currency ~ '^[A-Z]{3}$')`, `amount bigint NOT NULL CHECK (amount > 0)`
   - `expires_at timestamptz NOT NULL`
   - `completed_at timestamptz`, `created_at timestamptz NOT NULL DEFAULT now()`, `updated_at timestamptz NOT NULL DEFAULT now()`
   - Partial expiration sweep index: `(expires_at) WHERE status IN ('open', 'processing')`.

3. **`payments`**
   - `id uuid PRIMARY KEY DEFAULT gen_random_uuid()`
   - `payment_link_id uuid NOT NULL REFERENCES payment_links (id)`
   - `checkout_session_id uuid NOT NULL REFERENCES checkout_sessions (id)`
   - `merchant_id uuid NOT NULL`
   - `merchant_wallet_id uuid NOT NULL REFERENCES accounts (id)`
   - `customer_id uuid` — nullable for guest external payments; non-null for `paynest_wallet`.
   - `payer_wallet_id uuid REFERENCES accounts (id)` — non-null for `paynest_wallet`.
   - `amount bigint NOT NULL CHECK (amount > 0)`, `currency text NOT NULL CHECK (currency ~ '^[A-Z]{3}$')`
   - `payment_method text NOT NULL CHECK (payment_method IN ('paynest_wallet', 'sandbox_card', 'sandbox_upi'))`
   - `provider text NOT NULL` — `'wallet'` or registered provider name (`'sandbox'`, etc.).
   - `provider_reference text NOT NULL DEFAULT ''`
   - `provider_action_url text NOT NULL DEFAULT ''`
   - `internal_transaction_id uuid UNIQUE REFERENCES transactions (id)` — enforces one-to-one ledger posting on `SUCCEEDED`!
   - `receipt_asset_id uuid REFERENCES payment_assets (id)` — optional generated/linked receipt object in private Neon bucket `payment-assets`.
   - `status text NOT NULL DEFAULT 'CREATED' CHECK (status IN ('CREATED', 'PENDING', 'PROCESSING', 'SUCCEEDED', 'FAILED', 'EXPIRED', 'CANCELLED'))`
   - `failure_code text NOT NULL DEFAULT ''`, `failure_reason text NOT NULL DEFAULT ''`
   - `idempotency_key text NOT NULL DEFAULT ''`
   - `trace_context jsonb NOT NULL DEFAULT '{}'::jsonb`
   - `created_at timestamptz NOT NULL DEFAULT now()`, `updated_at timestamptz NOT NULL DEFAULT now()`, `settled_at timestamptz`
   - Partial unique index enforcing at most ONE `SUCCEEDED` payment per non-reusable payment link or session:
     - `CREATE UNIQUE INDEX payments_session_succeeded_idx ON payments (checkout_session_id) WHERE status = 'SUCCEEDED'`
   - Unique provider reference index: `CREATE UNIQUE INDEX payments_provider_ref_idx ON payments (provider, provider_reference) WHERE provider_reference <> ''`.
   - Check invariant: `CHECK ((status = 'SUCCEEDED') = (internal_transaction_id IS NOT NULL))` — guarantees PostgreSQL itself forbids a payment marked `SUCCEEDED` without an atomic ledger transaction!
   - Check invariant: `CHECK ((status = 'SUCCEEDED') = (settled_at IS NOT NULL))`.

4. **`payment_state_events`** *(append-only audit log)*
   - `id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY`
   - `payment_id uuid NOT NULL REFERENCES payments (id)`
   - `from_state text NOT NULL DEFAULT ''`, `to_state text NOT NULL`
   - `actor_type text NOT NULL` (`customer`, `merchant`, `provider_webhook`, `system_job`, `api`)
   - `actor_id text NOT NULL DEFAULT ''`, `reason text NOT NULL DEFAULT ''`
   - `metadata jsonb NOT NULL DEFAULT '{}'::jsonb`
   - `created_at timestamptz NOT NULL DEFAULT now()`
   - `REVOKE UPDATE, DELETE ON payment_state_events FROM wallet_app;`

5. **`provider_attempts`** *(append-only provider HTTP/adapter audit log)*
   - `id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY`
   - `payment_id uuid NOT NULL REFERENCES payments (id)`
   - `provider text NOT NULL`, `operation text NOT NULL`
   - `attempt_number integer NOT NULL CHECK (attempt_number > 0)`
   - `request_reference text NOT NULL DEFAULT ''`, `response_reference text NOT NULL DEFAULT ''`
   - `status text NOT NULL CHECK (status IN ('succeeded', 'pending', 'failed', 'timeout'))`
   - `error_code text NOT NULL DEFAULT ''`, `error_message text NOT NULL DEFAULT ''`
   - `latency_ms integer NOT NULL DEFAULT 0`
   - `created_at timestamptz NOT NULL DEFAULT now()`
   - `REVOKE UPDATE, DELETE ON provider_attempts FROM wallet_app;`

---

## 3. `webhook` Database Extensions (`000002`)

### Migration `000002_provider_webhooks.up.sql`
Adds `provider_webhook_events` to persist and deduplicate inbound webhooks from payment providers:

- `id uuid PRIMARY KEY DEFAULT gen_random_uuid()`
- `provider text NOT NULL`
- `provider_event_id text NOT NULL`
- `event_type text NOT NULL`
- `provider_reference text NOT NULL DEFAULT ''`
- `signature_verified boolean NOT NULL`
- `payload jsonb NOT NULL`
- `status text NOT NULL DEFAULT 'received' CHECK (status IN ('received', 'processing', 'retry', 'processed', 'dead_letter'))`
- `retry_count integer NOT NULL DEFAULT 0`
- `max_retries integer NOT NULL DEFAULT 5`
- `next_attempt_at timestamptz NOT NULL DEFAULT now()`
- `last_error text NOT NULL DEFAULT ''`
- `received_at timestamptz NOT NULL DEFAULT now()`
- `processed_at timestamptz`
- `UNIQUE (provider, provider_event_id)` — strict event deduplication constraint.
- Index for worker leasing: `CREATE INDEX provider_webhook_events_due_idx ON provider_webhook_events (next_attempt_at) WHERE status IN ('received', 'retry')`.

---

## 4. Locking & Transactionality Rules

- **Payment Settlement Transaction (`wallet` DB):**
  1. `SELECT ... FOR UPDATE` on `payment_links`, `checkout_sessions`, and `payments` in fixed hierarchy order (`payment_links` -> `checkout_sessions` -> `payments`).
  2. For `paynest_wallet`: `LockAccount` on `payer_wallet_id` and `merchant_wallet_id` in sorted UUID order (`bytes.Compare`), preventing deadlocks under simultaneous A->B and B->A checkouts.
  3. Verify payer wallet balance >= `amount`, wallet not frozen, currency match, link still `active` (for single-use), session `open`/`processing` & unexpired.
  4. Insert balanced double-entry `transactions` + `entries`, update `payments` (`status = 'SUCCEEDED'`, `internal_transaction_id = tx.ID`, `settled_at = now()`), update `checkout_sessions`, conditionally complete single-use `payment_links`, insert `payment_state_events`, and insert `outbox` event — **all in one ACID commit**.
- **Migrations Policy:** All `CREATE INDEX` statements run cleanly through `migrate` via direct unpooled PostgreSQL connections (`*_MIGRATION_DATABASE_URL`). If adding non-blocking indexes on hot existing tables later, `CREATE INDEX CONCURRENTLY` runs outside `BEGIN/COMMIT` blocks.
