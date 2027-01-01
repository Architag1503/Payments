# Milestone 6: Escrow & Split Payments Financial Architecture

## 1. Architectural Placement Within the Six-Service Platform

Milestone 6 preserves Paynest's six-service architecture (`gateway`, `wallet`, `auth`, `transfer`, `notification`, `webhook`) without adding a 7th service, a second ledger, or a second message broker:

- **`cmd/gateway` (`:8080`)**: Authenticates Ed25519 JWTs, enforces per-IP and per-user Redis rate limits, and proxies `/v1/escrows*`, `/v1/split-configs*`, `/v1/beneficiaries*`, `/v1/payouts*`, and `/v1/admin/escrow/*` to `cmd/wallet`.
- **`cmd/wallet` (`:8081` / `:9081`)**: Hosts `internal/escrow` alongside `internal/wallet`, `internal/checkout`, `internal/routing`, and `internal/subscription`. All escrow arrangements, holds, releases, refunds, split configurations, allocation snapshots, payout instructions, and double-entry postings execute inside ACID PostgreSQL transactions in the `wallet` database (`schema_version=17`).
- **`cmd/webhook` (`:8085`)**: Verifies signed inbound provider payment/refund/payout webhooks (`POST /v1/webhooks/providers/{provider}`), deduplicates via `provider_webhook_events`, dispatches over NATS RPC (`wallet.internal.provider_events.v1`), and fans out `wallet.escrow.*`, `wallet.split.*`, and `wallet.payout.*` outbox events to merchant webhook endpoints.
- **`cmd/notification` (`:8084`)**: Consumes `wallet.events.escrow.>` and `wallet.events.payout.>` from the `WALLET` JetStream stream for idempotent customer/merchant notifications.

```mermaid
flowchart TB
    Client["Merchant / Customer / Ops Clients"] -->|HTTPS + Ed25519 JWT| GW["cmd/gateway (:8080)"]
    PSP["External PSPs (Sandbox / Adapter Registry)"] -->|Signed Webhooks| WH["cmd/webhook (:8085)"]
    GW -->|/v1/escrows, /v1/split-configs, /v1/beneficiaries, /v1/payouts| WAL["cmd/wallet (:8081)"]

    subgraph WalletService["cmd/wallet Process"]
        direction TB
        ESC["internal/escrow<br/>Escrow State Machine, Split Engine, Payout Orchestrator"]
        CHK["internal/checkout<br/>Payment Links, Hosted Checkout, Payments, Hooks"]
        RTR["internal/routing<br/>Smart Provider Routing & Circuit Breakers"]
        PROV["internal/provider<br/>Capability Registry (Auth, Delayed Capture, Refund, Payout, Split)"]
        LED["internal/wallet<br/>Double-Entry Ledger + Reconciliation"]
        OUT["platform/outbox<br/>Transactional Outbox"]
        ESC --> CHK
        CHK --> ESC
        ESC --> RTR
        RTR --> PROV
        ESC --> PROV
        ESC --> LED
        CHK --> LED
        ESC --> OUT
    end

    WH -->|NATS RPC wallet.internal.provider_events.v1| CHK
    OUT -->|NATS WALLET Stream| NOTIF["cmd/notification (:8084)"]
    OUT -->|NATS WALLET Stream| WH
    WalletService <-->|ACID Transactions + Row Locks| PG[("PostgreSQL (wallet DB)")]
    RTR <-->|Circuits & Rate Limits| REDIS[("Redis")]
```

---

## 2. End-to-End Escrow & Split Payment Flow

1. **Configuration & Setup**: Merchant registers beneficiaries (wallet or external provider reference, KYC status tracked) and creates a versioned split configuration (`split_configurations` + immutable `split_configuration_versions` + `split_configuration_rules`), optionally linking it to a `payment_link` or `escrow_arrangement`.
2. **Escrow Arrangement Creation**: Merchant creates an `escrow_arrangement` (`CREATED`) specifying amount, currency, funding mode (`internal_ledger_hold` or `provider_auth_hold`), release policy, expiration, and optional split config snapshot.
3. **Payment Initiation**: Customer initiates payment via an attached Payment Link / Hosted Checkout session or `POST /v1/escrows/{id}/pay` (`AWAITING_PAYMENT`).
4. **Provider Authorization / Collection**:
   - Under `internal_ledger_hold`, `checkout.Service` collects via `paynest_wallet` or a routed `PaymentProvider` (`SupportsAuthorization`).
   - Under `provider_auth_hold`, the provider must explicitly support `SupportsAuthorization` and `SupportsDelayedCapture`. Funds remain authorized only (`auth_status = 'AUTHORIZED'`, `payments.status = 'PENDING'`) and are **not** posted as settled ledger funds until capture.
5. **Verification & Ledger Funding**: Paynest verifies payment settlement server-side (sync result, `VerifyPayment`, or signed webhook). Inside a single DB transaction, funds post to `escrow_clearing` (state `FUNDED`) and, when `auto_hold=true`, immediately into `escrow_holds` (state `HELD`).
6. **Hold Isolation**: Held funds reside in the `escrow_holds` system liability account—never in the merchant's spendable `account_balances.balance`. Ordinary `Transfer`, `Hold`, `Convert`, and `SettleWalletCheckout` cannot spend held funds.
7. **Release / Partial Release**: Authorized merchant/admin triggers full or partial release (`idempotency_key` required). Remaining held balance is verified under `FOR UPDATE` lock and DB `CHECK` constraints.
8. **Deterministic Split Allocation**: `escrow.SplitEngine` calculates exact integer minor-unit allocations from the immutable `split_configuration_versions` snapshot, writes immutable `split_allocations` rows, and posts balanced ledger entries (`escrow_holds` -> `escrow_fees`, `wallet` accounts for wallet beneficiaries, and `beneficiary_payable` for external payout beneficiaries).
9. **Beneficiary Payout Orchestration**: External payout beneficiaries get `payout_instructions` (`QUEUED`). A lease-fenced worker (and immediate post-commit trigger) checks `SupportsPayouts`, invokes `PayoutProvider.CreatePayout` outside DB transactions with stable idempotency keys, records `payout_attempts`, handles timeouts as `UNKNOWN` / `REQUIRES_RECONCILIATION`, and queries `LookupPayoutStatus` before retrying.
10. **Settlement Confirmation & Reconciliation**: Only verified `SUCCEEDED` payouts clear `beneficiary_payable -> provider_clearing`. Daily/periodic `wallet.Reconcile` verifies all ledger accounts, escrow conservation invariants, allocation sums, and pending payouts.

---

## 3. Financial Model Distinctions (Non-Negotiable Boundaries)

| Model | Representation in Paynest | Spendability | Expiration / Settlement Rules |
|---|---|---|---|
| **A. Provider-Side Authorization / Delayed Capture** | `funding_mode = 'provider_auth_hold'`, `auth_status = 'AUTHORIZED'`, `payments.status = 'PENDING'`, `internal_transaction_id = NULL` | Zero ledger balance; NOT represented as settled wallet or escrow funds | Enforces `auth_expires_at`; explicit `CaptureAuthorization` required via `SupportsDelayedCapture` before `FUNDED`/`HELD` |
| **B. Paynest Internal Ledger Hold** | `escrow_holds` ledger account (`credit` normal balance) + `escrow_holds` domain row | Excluded from `account_balances` of merchant wallet; ordinary transfers fail with `insufficient_funds` | Released or refunded strictly via double-entry postings (`escrow_holds` debit) |
| **C. Provider-Managed Split Settlement** | `settlement_mode = 'provider_split'`; allowed **only** if `ProviderCapabilities.SupportsSplitSettlement == true` | Tracked in `split_allocations` and `provider_attempts` | Fails closed (`ErrSplitSettlementNotSupported`) when provider lacks native capability |
| **D. Paynest-Managed Allocation & Payout Orchestration** | `split_allocations` + `beneficiary_payable` ledger liability + `payout_instructions` state machine | Allocation creates an obligation (`beneficiary_payable`), **never** implies payout completion | Cleared from `beneficiary_payable` only upon verified `SUCCEEDED` payout confirmation |

---

## 4. Trust Boundaries & Sequence Diagrams

### 4.1 Escrow Funding & Hold Sequence

```mermaid
sequenceDiagram
    autonumber
    participant Merchant
    participant Customer
    participant Gateway as cmd/gateway
    participant Escrow as internal/escrow
    participant Checkout as internal/checkout
    participant PSP as Provider Adapter
    participant Ledger as wallet DB (PG)

    Merchant->>Gateway: POST /v1/escrows (Idempotency-Key)
    Gateway->>Escrow: CreateEscrow (status=CREATED)
    Customer->>Gateway: POST /v1/escrows/{id}/pay (Idempotency-Key)
    Gateway->>Escrow: InitiateEscrowPayment
    Escrow->>Ledger: Tx1: Lock escrow -> AWAITING_PAYMENT, create payment (PROCESSING)
    Escrow->>PSP: CreateCheckoutSession (outside DB tx)
    PSP-->>Escrow: SUCCEEDED (ref) or PENDING or UNKNOWN_TIMEOUT
    alt Verified SUCCEEDED
        Escrow->>Ledger: Tx2: Lock payment & escrow -> DR provider_clearing CR escrow_clearing (FUNDED) -> DR escrow_clearing CR escrow_holds (HELD) + Outbox
    else PENDING / UNKNOWN_TIMEOUT
        Escrow->>Ledger: Keep payment PROCESSING/PENDING; resolve via VerifyPayment or Webhook
    end
```

### 4.2 Partial Release, Split Allocation & Payout Sequence

```mermaid
sequenceDiagram
    autonumber
    participant Merchant
    participant Gateway as cmd/gateway
    participant Escrow as internal/escrow
    participant Ledger as wallet DB (PG)
    participant Worker as Payout Worker (Lease + Fence)
    participant PSP as PayoutProvider

    Merchant->>Gateway: POST /v1/escrows/{id}/release (amount=4000, Idempotency-Key)
    Gateway->>Escrow: ReleaseEscrow
    Escrow->>Ledger: Tx1: Lock escrow FOR UPDATE, verify status & balance, calculate split allocations
    Escrow->>Ledger: Tx1: Insert escrow_releases, split_allocations, payout_instructions (QUEUED)
    Escrow->>Ledger: Tx1: DR escrow_holds 4000 / CR merchant_wallet + CR beneficiary_payable + CR escrow_fees + Outbox
    Escrow-->>Merchant: 200 OK (PARTIALLY_RELEASED, remaining=6000)

    Worker->>Ledger: Claim payout_instructions (FOR UPDATE SKIP LOCKED, lease_expires_at, fencing_token++)
    Worker->>PSP: CreatePayout(idempotency_key) [outside DB tx]
    alt Provider SUCCEEDED
        Worker->>Ledger: Tx2: Verify fencing_token -> DR beneficiary_payable / CR provider_clearing; status=SUCCEEDED
    else Provider Timeout (UNKNOWN)
        Worker->>Ledger: Tx2: status=UNKNOWN (keep beneficiary_payable intact; block duplicate create)
        Worker->>PSP: LookupPayoutStatus(idempotency_key)
    else Provider Definitive Failure
        Worker->>Ledger: Tx2: status=FAILED (keep beneficiary_payable intact; schedule safe retry)
    end
```

---

## 5. Failure Scenarios Summary

1. **Payment succeeds but funding worker crashes**: Payment remains `PROCESSING`/`PENDING` until `VerifyPayment`, `ExpirationJob`, or webhook executes `OnEscrowPaymentSettled` idempotently.
2. **Duplicate funding webhook**: `provider_webhook_events` `UNIQUE (provider, provider_event_id)` + `LockPaymentByID` + `escrow` state guard ensures 0 duplicate ledger postings.
3. **Concurrent releases or release + refund race**: `SELECT ... FOR UPDATE` on `escrow_arrangements` + `CHECK (released_amount + refunded_amount + pending_release_amount + pending_refund_amount <= funded_amount)` serializes operations and enforces conservation.
4. **Provider payout timeout**: `payout_instructions` transitions to `UNKNOWN`, `beneficiary_payable` stays credited, duplicate `CreatePayout` is blocked until `LookupPayoutStatus` confirms non-existence.
5. **Worker crash mid-lease**: `lease_expires_at` expires -> `RecoverExpiredPayoutLeases` reclaims row and increments `fencing_token`, causing stale writers to fail fence verification cleanly.
