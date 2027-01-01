# Milestone 3: Payment Links & Hosted Checkout Architecture

## 1. End-to-End Component Topology

```mermaid
flowchart LR
    Customer["Customer Browser / Wallet App"]
    Merchant["Merchant API Client"]
    Sandbox["Sandbox / External Provider Webhook"]

    subgraph Edge["Gateway (:8080)"]
        GW_Pub["Public IP-Limited Routes\n/pay/{public_id}\n/checkout/{token}\n/v1/checkout/sessions\n/v1/webhooks/providers/{provider}"]
        GW_Priv["JWT + User Rate-Limited Routes\n/v1/payment-links*\n/v1/checkout/sessions/{id}/pay (wallet)\n/v1/payments*\n/v1/webhooks/provider-events*"]
    end

    subgraph WalletSvc["Wallet & Checkout Service (:8081 / :9081 / :9091)"]
        PL["Payment Links & Checkout API + HTML"]
        Exec["Payment Execution Engine\n(State Machine + Idempotency)"]
        Ledger["Double-Entry Ledger\n(Hold / Capture / Provider Clearing)"]
        Outbox["Transactional Outbox\n(wallet.outbox)"]
        Jobs["Leader-Elected Jobs\n(Expiry · Stale Recovery · Reconcile)"]
    end

    subgraph ProviderLayer["Provider Adapters (internal/provider)"]
        Reg["Provider Registry\n(Timeout · Error Mapping · Sig Verify)"]
        SBX["Deterministic Sandbox Adapter"]
    end

    subgraph WebhookSvc["Webhook Service (:8085)"]
        WH_In["Inbound Provider Webhook Handler\n(Sig Verify · Timestamp · Dedup)"]
        WH_Work["Retry & Dead-Letter Worker"]
        WH_Fan["Outbound NATS FanOut + Delivery Worker"]
    end

    subgraph Infra["Infrastructure"]
        WDB[("wallet Postgres\n(Neon / Local)")]
        WHDB[("webhook Postgres\n(Neon / Local)")]
        NATS[("NATS JetStream\nWALLET & TRANSFER")]
        NOTIF["Notification Service (:8084)"]
    end

    Merchant --> GW_Priv --> PL
    Customer --> GW_Pub --> PL
    Customer --> GW_Priv --> Exec
    Sandbox --> GW_Pub --> WH_In

    PL --> Exec
    Exec --> Reg --> SBX
    Exec --> Ledger --> WDB
    Exec --> Outbox --> NATS

    WH_In --> WHDB
    WH_Work --> WHDB
    WH_Work -- "NATS Queue RPC\nwallet.internal.provider_events.v1" --> Exec

    NATS --> WH_Fan --> WHDB
    NATS --> NOTIF
    Jobs --> WDB
```

---

## 2. Paynest Wallet Checkout Flow

```mermaid
sequenceDiagram
    autonumber
    actor M as Merchant
    actor C as Customer
    participant GW as Gateway (:8080)
    participant CHK as Wallet/Checkout (:8081)
    participant WDB as wallet DB (Postgres)
    participant NATS as NATS JetStream
    participant WH as Webhook (:8085)

    M->>GW: POST /v1/payment-links (JWT, Idempotency-Key, INR 250000)
    GW->>CHK: Proxy request + caller UUID
    CHK->>WDB: INSERT payment_links (public_id = pl_...) + outbox + idempotency
    CHK-->>GW: 201 Created {id, public_id, checkout_url}

    C->>GW: POST /v1/checkout/sessions {payment_link_public_id}
    GW->>CHK: Proxy request
    CHK->>WDB: Validate link active/unexpired, INSERT checkout_sessions (token_hash = sha256(token))
    CHK-->>GW: 201 Created {session_id, session_token, checkout_url, available_methods}

    C->>GW: GET /checkout/{session_token}
    GW->>CHK: Proxy HTML request
    CHK->>WDB: Lookup sha256(session_token), load link & merchant label
    CHK-->>C: 200 text/html (Paynest hosted checkout page)

    C->>GW: POST /v1/checkout/sessions/{id}/pay (JWT, Idempotency-Key, method=paynest_wallet, wallet_id)
    GW->>CHK: Proxy authenticated request
    CHK->>WDB: BEGIN TX -> Claim idempotency_key -> Lock session & wallets -> Check balance/currency/frozen -> Insert CREATED->PROCESSING->SUCCEEDED + Balanced double-entry TX + payment_state_events + outbox -> COMMIT
    WDB-->>CHK: Commit OK (balance updated atomically)
    CHK-->>C: 200 OK {payment_id, status: SUCCEEDED, transaction_id}

    WDB-->>NATS: Outbox relay publishes wallet.payment.succeeded.v1
    NATS-->>WH: FanOut signs HMAC-SHA256 delivery -> merchant endpoint
```

---

## 3. External Provider (Sandbox) & Webhook Callback Flow

```mermaid
sequenceDiagram
    autonumber
    actor C as Customer
    participant GW as Gateway (:8080)
    participant CHK as Wallet/Checkout (:8081)
    participant SBX as Sandbox Provider
    participant WDB as wallet DB
    participant WH as Webhook (:8085)
    participant WHDB as webhook DB

    C->>GW: POST /v1/checkout/sessions/{id}/pay {payment_method: "sandbox_card", scenario: "pending"}
    GW->>CHK: Forward request
    CHK->>WDB: Create payment (PROCESSING) + provider_attempts + checkout_session (processing)
    CHK->>SBX: CreateCheckoutSession(payment_id, amount, currency, scenario)
    SBX-->>CHK: provider_ref, provider_action_url, initial_state=pending
    CHK-->>C: 202 Accepted {payment_id, status: PENDING, next_action_url}

    Note over C,SBX: Customer completes provider step or simulated callback arrives

    SBX->>GW: POST /v1/webhooks/providers/sandbox (X-Sandbox-Timestamp, X-Sandbox-Signature)
    GW->>WH: Proxy raw body + signature headers
    WH->>WH: Verify HMAC-SHA256 signature & timestamp tolerance (5m)
    WH->>WHDB: INSERT provider_webhook_events ON CONFLICT (provider, provider_event_id) DO NOTHING
    WH-->>SBX: 200 OK {received: true, event_id}

    WH->>WHDB: Claim due event (received/retry)
    WH->>CHK: NATS RPC wallet.internal.provider_events.v1
    CHK->>WDB: BEGIN TX -> Lock payment -> Check terminal invariant -> Mark SUCCEEDED + Debit(provider_clearing) / Credit(merchant_wallet) + audit event + outbox -> COMMIT
    CHK-->>WH: Ack processed
    WH->>WHDB: Mark provider_webhook_events status = processed
```

---

## 4. Security & Isolation Design

1. **Tenant Isolation:** Merchants only see and mutate their own `payment_links`, `payments`, and analytics (ownership enforced against JWT `sub` UUID; cross-tenant access returns `404 not_found` to avoid existence leakage).
2. **Non-Enumerable Public Identifiers & Secretless URLs:** Payment links expose high-entropy `pl_<base64url>` `public_id`s; checkout sessions issue 256-bit random `cs_<base64url>` `session_token`s stored solely as SHA-256 `token_hash` digests in PostgreSQL.
3. **Zero Sensitive Card Handling:** Paynest never accepts, stores, or logs PANs, CVVs, or track data; external card/UPI flows redirect to provider-hosted actions or use tokenized references.
4. **CSRF & XSS Hardening on Hosted HTML:** Server-rendered `html/template` auto-escapes all interpolated fields; gateway sets `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, and `script-src 'none'` CSP on HTML checkout routes; browser form posts include an HMAC-SHA256 CSRF token bound to the session `token_hash`.
5. **Pooled vs. Direct Database Paths:** All runtime OLTP traffic uses `<svc>_DATABASE_URL` (`pgxpool` over Neon PgBouncer `-pooler` with SSL `require`), analytics queries use `WALLET_DB_REPORT_CONNS` bulkhead pool, schema migrations use direct unpooled `<svc>_MIGRATION_DATABASE_URL`, and `jobs.Elector` advisory locks use `DirectURL`.
