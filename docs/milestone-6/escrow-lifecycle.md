# Milestone 6: Escrow Lifecycle & State Machine

## 1. Formal Escrow States

Every `escrow_arrangements` row tracks an explicit `status` constrained by PostgreSQL `CHECK` rules and validated in `internal/escrow/state.go`:

| State | Meaning | Held Funds Location | Terminal? |
|---|---|---|---|
| `CREATED` | Arrangement created; no payment or funding attached yet | None (`0`) | No |
| `AWAITING_PAYMENT` | Payment link/session, direct payment, or uncaptured provider auth attached | None in ledger (`0`) | No |
| `FUNDED` | Verified funds collected into `escrow_clearing`, awaiting explicit hold (`auto_hold=false`) | `escrow_clearing` | No |
| `HELD` | Funds reserved in `escrow_holds`; restricted from ordinary wallet spending | `escrow_holds` | No |
| `RELEASE_PENDING` | Release requested and awaiting asynchronous completion / confirmation | `escrow_holds` / `beneficiary_payable` | No |
| `PARTIALLY_RELEASED` | Part of funded balance released (`0 < released < eligible`); remainder still held | `escrow_holds` | No |
| `RELEASED` | Remaining held balance reached `0` via release (all funds released/refunded) | Cleared from `escrow_holds` | **Yes** |
| `REFUND_PENDING` | External refund initiated (`pending_refund_amount > 0`), awaiting provider confirmation | `refund_liability` | No |
| `PARTIALLY_REFUNDED` | Part of funded balance refunded; remainder still held | `escrow_holds` | No |
| `REFUNDED` | Remaining held balance reached `0` via refund | Cleared from `escrow_holds` | **Yes** |
| `DISPUTED` | Restricted hold due to active dispute (`pre_dispute_status` preserved); releases/refunds frozen until resolution | `escrow_holds` / `escrow_clearing` | No |
| `EXPIRED` | Unfunded arrangement or uncaptured provider authorization expired past policy deadline | None (`0`) | **Yes** |
| `CANCELLED` | Unfunded arrangement cancelled before payment settlement | None (`0`) | **Yes** |
| `FAILED` | Attached payment permanently failed during initial collection | None (`0`) | **Yes** |

---

## 2. State Transition Diagram

```mermaid
stateDiagram-v2
    [*] --> CREATED : CreateEscrow
    CREATED --> AWAITING_PAYMENT : AttachPayment / InitiatePay
    CREATED --> FUNDED : ConfirmFunding (auto_hold=false)
    CREATED --> HELD : ConfirmFunding / HoldFromWallet
    CREATED --> CANCELLED : CancelEscrow
    CREATED --> EXPIRED : ExpireEscrow
    CREATED --> FAILED : FundingFailed

    AWAITING_PAYMENT --> FUNDED : PaymentSucceeded (auto_hold=false)
    AWAITING_PAYMENT --> HELD : PaymentSucceeded (auto_hold=true)
    AWAITING_PAYMENT --> CANCELLED : CancelEscrow (unfunded)
    AWAITING_PAYMENT --> EXPIRED : ExpireEscrow / AuthExpired
    AWAITING_PAYMENT --> FAILED : PaymentFailed

    FUNDED --> HELD : PlaceHold
    FUNDED --> DISPUTED : OpenDispute
    FUNDED --> REFUND_PENDING : Refund (external PSP)
    FUNDED --> PARTIALLY_REFUNDED : PartialRefund (wallet)
    FUNDED --> REFUNDED : FullRefund (wallet)

    HELD --> RELEASE_PENDING : StartAsyncRelease
    HELD --> PARTIALLY_RELEASED : PartialRelease
    HELD --> RELEASED : FullRelease
    HELD --> REFUND_PENDING : Refund (external PSP)
    HELD --> PARTIALLY_REFUNDED : PartialRefund (wallet)
    HELD --> REFUNDED : FullRefund (wallet)
    HELD --> DISPUTED : OpenDispute

    RELEASE_PENDING --> PARTIALLY_RELEASED : ReleaseSettled (partial)
    RELEASE_PENDING --> RELEASED : ReleaseSettled (full)
    RELEASE_PENDING --> HELD : ReleaseRolledBack
    RELEASE_PENDING --> DISPUTED : OpenDispute

    PARTIALLY_RELEASED --> RELEASE_PENDING : StartAsyncRelease
    PARTIALLY_RELEASED --> PARTIALLY_RELEASED : PartialRelease
    PARTIALLY_RELEASED --> RELEASED : ReleaseRemaining
    PARTIALLY_RELEASED --> REFUND_PENDING : RefundRemaining (external)
    PARTIALLY_RELEASED --> PARTIALLY_REFUNDED : PartialRefund
    PARTIALLY_RELEASED --> REFUNDED : RefundRemaining (wallet)
    PARTIALLY_RELEASED --> DISPUTED : OpenDispute

    REFUND_PENDING --> PARTIALLY_REFUNDED : ProviderRefundSucceeded (partial)
    REFUND_PENDING --> REFUNDED : ProviderRefundSucceeded (full)
    REFUND_PENDING --> HELD : ProviderRefundFailed (from HELD)
    REFUND_PENDING --> PARTIALLY_RELEASED : ProviderRefundFailed (from PARTIALLY_RELEASED)
    REFUND_PENDING --> PARTIALLY_REFUNDED : ProviderRefundFailed (from PARTIALLY_REFUNDED)
    REFUND_PENDING --> DISPUTED : OpenDispute

    PARTIALLY_REFUNDED --> RELEASE_PENDING : StartAsyncRelease
    PARTIALLY_REFUNDED --> PARTIALLY_RELEASED : PartialRelease
    PARTIALLY_REFUNDED --> RELEASED : ReleaseRemaining
    PARTIALLY_REFUNDED --> REFUND_PENDING : PartialRefund (external)
    PARTIALLY_REFUNDED --> PARTIALLY_REFUNDED : PartialRefund (wallet)
    PARTIALLY_REFUNDED --> REFUNDED : RefundRemaining (wallet)
    PARTIALLY_REFUNDED --> DISPUTED : OpenDispute

    DISPUTED --> HELD : ResumeDispute (pre=HELD)
    DISPUTED --> FUNDED : ResumeDispute (pre=FUNDED)
    DISPUTED --> PARTIALLY_RELEASED : ResumeDispute / ResolvePartialRelease
    DISPUTED --> PARTIALLY_REFUNDED : ResumeDispute / ResolvePartialRefund
    DISPUTED --> RELEASED : ResolveReleaseRemaining
    DISPUTED --> REFUND_PENDING : ResolveExternalRefund
    DISPUTED --> REFUNDED : ResolveRefundRemaining

    RELEASED --> [*]
    REFUNDED --> [*]
    EXPIRED --> [*]
    CANCELLED --> [*]
    FAILED --> [*]
```

---

## 3. Supported Operations & Guards

Every operation enforces:
1. State transition validity (`EscrowState.CanBecome(next)`).
2. Merchant tenant isolation (`merchant_id == callerID`) or explicit role (`admin`/`reviewer`) where authorized.
3. Currency and positive `int64` minor-unit validation (`amount <= RemainingEligible()`).
4. Required `Idempotency-Key` on financially significant mutations (`create`, `pay`, `confirm-funding`, `hold`, `release`, `refund`, `capture`, `cancel`, `dispute`, `resolve-dispute`), rejecting mismatched payload reuse with `409 Conflict`.
5. Atomic DB transaction + outbox event + immutable `escrow_events` audit entry (actor, role, reason, timestamp, correlation ID).

| Operation | Allowed From States | Authorization | Key Guardrails |
|---|---|---|---|
| `CreateEscrow` | `[*]` | Authenticated merchant | Validates currency (`EUR/GBP/INR/JPY/USD`), merchant wallet ownership, optional split config ownership |
| `AttachPayment` / `InitiateEscrowPayment` | `CREATED`, `AWAITING_PAYMENT` | Merchant or payer | Rejects mismatched currency/amount; verifies provider capability if `provider_auth_hold` |
| `CaptureProviderAuth` | `AWAITING_PAYMENT` | Merchant or admin | Checks `auth_status == 'AUTHORIZED'`, `!expired`, `SupportsDelayedCapture`; settles into `FUNDED`/`HELD` |
| `ConfirmFunding` | `CREATED`, `AWAITING_PAYMENT` | Verified payment/system | Verifies `payment.Status == 'SUCCEEDED'`, matching amount/currency/merchant |
| `PlaceHold` | `FUNDED` (or `CREATED` via `HoldFromWallet`) | Merchant or admin | Ensures `amount <= available`, creates `escrow_holds` ledger posting (`DR escrow_clearing/wallet -> CR escrow_holds`) |
| `ReleaseFunds` (full/partial) | `HELD`, `PARTIALLY_RELEASED`, `PARTIALLY_REFUNDED` | Merchant owner or `admin` | Rejects `DISPUTED`, `RELEASED`, `REFUNDED`; verifies `0 < amount <= RemainingHeld()` |
| `RefundFunds` (full/partial) | `FUNDED`, `HELD`, `PARTIALLY_RELEASED`, `PARTIALLY_REFUNDED` | Merchant owner or `admin` | Rejects `DISPUTED`; reserves in `refund_liability` before calling external `RefundPayment` |
| `CancelEscrow` | `CREATED`, `AWAITING_PAYMENT` | Merchant owner or `admin` | Refuses cancellation once `funded_amount > 0` or payment already `SUCCEEDED` |
| `ExpireEscrow` | `CREATED`, `AWAITING_PAYMENT` | Leader job or `admin` | Expires past `expires_at` / `auth_expires_at` if no settled funding |
| `OpenDispute` | `FUNDED`, `HELD`, `RELEASE_PENDING`, `PARTIALLY_RELEASED`, `REFUND_PENDING`, `PARTIALLY_REFUNDED` | Merchant, customer on escrow, `reviewer`, `admin` | Saves `pre_dispute_status`; blocks ordinary releases/refunds |
| `ResolveDispute` | `DISPUTED` | **`reviewer` or `admin` ONLY** | Actions: `resume` (restore `pre_dispute_status`), `release_to_merchant` / `release_split`, `refund_to_payer` |
