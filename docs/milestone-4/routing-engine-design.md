# Smart Routing Engine Design (`internal/routing`)

## 1. Synchronous 12-Stage Routing Pipeline

```mermaid
flowchart TD
    S1["1. Validate RoutingRequest\n(merchant_id, amount > 0, currency, method)"] --> S2["2. Resolve Policy\n(Merchant+Method > Merchant+Currency > Merchant > Region > Method > Currency > Platform Default)"]
    S2 --> S3["3. Load Enabled Providers &\nMerchant Account Bindings"]
    S3 --> S4["4. Evaluate ProviderCapabilities\n(currency, method, region, min/max amount, env)"]
    S4 --> S5["5. Filter Ineligible Providers\n(record deterministic IneligibleRecord reasons)"]
    S5 --> S6["6. Exclude OPEN Circuits,\nExhausted HALF_OPEN Probes & Exceeded RPM Capacity"]
    S6 --> S7["7. Apply Platform Safety Constraints\n(platform exclusions/allowlist + high-risk amount caps)"]
    S7 --> S8["8. Compute Factor Breakdown & Strategy Score\n(priority | weighted | cost | success_rate | latency | health | hybrid)"]
    S8 --> S9["9. Select Winner +\nGenerate Human-Readable SelectionReason & MetricsSnapshot"]
    S9 --> S10["10. Persist Immutable routing_decisions Row\n(inside payment creation DB transaction)"]
    S10 --> S11["11. Create provider_attempts Row\n(with provider-scoped idempotency key)"]
    S11 --> S12["12. Execute Provider Call & Hand Result to Checkout / Ledger Workflow"]
```

---

## 2. Provider Selection Sequence

```mermaid
sequenceDiagram
    autonumber
    participant Client
    participant Checkout as internal/checkout
    participant Router as internal/routing.Service
    participant Engine as internal/routing.Engine
    participant Circuit as CircuitManager (Redis/PG)
    participant Metrics as MetricsTracker (Memory/DB)
    participant DB as wallet Postgres
    participant PSP as Selected PaymentProvider

    Client->>Checkout: POST /v1/checkout/sessions/{id}/pay (method, region, Idempotency-Key)
    Checkout->>Router: SelectProviders(RoutingRequest)
    Router->>DB: Load active policies & active fee schedules
    Router->>Circuit: Snapshot(provider) for each registered provider
    Router->>Metrics: SnapshotForScoped(provider, env, method, currency, window)
    Router->>Engine: Evaluate(Request, Policies, Candidates, Now)
    Engine-->>Router: Decision (SelectedProvider, OrderedProviders, Scores, Ineligible, Snapshot)
    Router-->>Checkout: Decision + Effective PolicyConfig

    Checkout->>DB: BEGIN TX -> Lock session/link -> Insert Payment (PROCESSING) + Insert routing_decisions -> COMMIT
    Checkout->>Circuit: AllowRequest(selected_provider)
    Circuit-->>Checkout: permitted (CLOSED or HALF_OPEN probe permit)
    Checkout->>Metrics: ReserveRPM(selected_provider, capacity_per_minute)
    Checkout->>PSP: CreateCheckoutSession(payment_id, provider_scoped_idempotency_key)
    PSP-->>Checkout: CheckoutResult / ProviderError
    Checkout->>Router: RecordOutcome(provider, method, currency, AttemptRecord)
    Checkout->>DB: BEGIN TX -> Insert provider_attempts -> Settle/Pending/Failover/Hold UNKNOWN -> COMMIT
    Checkout-->>Client: 200 OK / 202 Accepted / Error
```

---

## 3. Performance & Determinism Guarantees

- **Zero Historical Table Scans on Hot Path:** `MetricsTracker` maintains bounded 15-minute in-memory rings (`<= 5000` observations per provider) with cached `provider_health_snapshots` fallback (`LoadSnapshotsFromDB`), avoiding SQL aggregations during synchronous checkout.
- **Deterministic Outputs:** Given the same `RoutingRequest`, `Policies`, `Candidates`, and `Now` timestamp, `Engine.Evaluate` produces bit-for-bit deterministic selections and score breakdowns, including weighted traffic splitting via 53-bit SHA-256 uniform bucket mapping (`MerchantID:PaymentID`).
- **Stale/Cold Analytics Fallback:** If historical metrics are cold (0 samples), `SuccessRate` defaults smoothly via its Bayesian prior (`0.85`), `Latency` uses a conservative neutral prior (`0.80 * target_latency_ms`), and hard capability/circuit checks remain strictly enforced.
- **No Ledger Access in Routing:** `internal/routing` has zero dependencies on `internal/wallet` ledger posting functions (`insertTransaction`, `SettleProviderCheckout`).
