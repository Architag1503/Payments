# Milestone 6: Durable Saga, Concurrency & Failure Recovery

## 1. Concurrency & Recovery Architecture

Milestone 6 combines database row locks, deterministic constraints, fencing tokens, leased workers, transactional outbox events, and periodic reconciliation:

- **Escrow State Mutations**: `SELECT ... FOR UPDATE` on `escrow_arrangements` inside `READ COMMITTED` retrying transactions (`postgres.Retry` for `40001`/`40P01`).
- **Monetary Conservation Constraints**: PostgreSQL `CHECK (released_amount + refunded_amount + pending_release_amount + pending_refund_amount <= funded_amount)` prevents concurrent releases or release+refund races from ever overspending held funds, even under application bugs.
- **Worker Leases & Fencing Tokens**: `payout_instructions` and `escrow_refunds` track `lease_owner`, `lease_expires_at`, and monotonically increasing `fencing_token`. Stale workers whose leases expired fail `WHERE id = $1 AND fencing_token = $2` checks cleanly.
- **Transactional Outbox**: Every escrow, split, refund, and payout state transition writes `wallet.outbox` inside the same PostgreSQL transaction so NATS JetStream delivery never diverges from committed financial state.

---

## 2. Failure Scenario Recovery Matrix (15 Required Scenarios)

| # | Scenario | Protection & Recovery Mechanism |
|---|---|---|
| 1 | Payment succeeds but funding worker crashes | Payment remains `PROCESSING`/`PENDING`; `VerifyPayment`, `ExpirationJob`, or webhook invokes `OnEscrowPaymentSettled` idempotently using `payments` row lock + unique `internal_transaction_id`. |
| 2 | Funding event delivered twice | `provider_webhook_events` `UNIQUE (provider, provider_event_id)` + `payments.status` terminal check + `escrow` state guard prevent duplicate ledger entries. |
| 3 | Hold creation retried | `idempotency_keys` + `escrow_holds` unique constraint (`escrow_id, idempotency_key`) + state check (`FUNDED -> HELD`) return existing hold without double-debiting. |
| 4 | Two release requests arrive concurrently | `FOR UPDATE` lock on `escrow_arrangements` serializes requests; second sees updated `released_amount` and fails with `insufficient_held_funds` (`422`) or replays if same `Idempotency-Key`. |
| 5 | Two workers claim same payout | `ClaimDuePayouts` uses `FOR UPDATE SKIP LOCKED` + `lease_expires_at` + `fencing_token`. Only one worker holds the active lease. |
| 6 | Provider accepts payout then client times out | `OutcomeUnknownTimeout` marks payout `UNKNOWN` (`beneficiary_payable` untouched); blocks blind `CreatePayout` retries until `LookupPayoutStatus` runs. |
| 7 | Payout succeeds but webhook delayed | `LookupPayoutStatus` reconciliation worker discovers `SUCCEEDED` and settles `DR beneficiary_payable -> CR provider_clearing`; late webhook sees terminal `SUCCEEDED` and no-ops safely. |
| 8 | Webhook arrives multiple times | `provider_webhook_events` deduplicates by `(provider, provider_event_id)` and returns HTTP 200 `{duplicate: true}`. |
| 9 | Payout fails after allocation recorded | `escrow_releases` and `split_allocations` remain valid; `beneficiary_payable` keeps liability; `payout_instructions` moves to `FAILED` for safe retry or operator handling. |
| 10 | Partial release succeeds then another fails | First partial release (`4000`) stays committed and reconciled; failed second attempt rolls back cleanly without corrupting `remaining = 6000`. |
| 11 | Refund requested while payout pending | Funds already released (`pending_release` / `released_amount`) are excluded from `RemainingHeld()`. Refunds can only touch un-released held funds! |
| 12 | Dispute occurs while funds held | `OpenDispute` saves `pre_dispute_status`, moves escrow to `DISPUTED`; ordinary release and refund APIs return `422 escrow_disputed` until `ResolveDispute`. |
| 13 | Worker crashes holding job lease | `RecoverExpiredPayoutLeases` / `RecoverExpiredRefundLeases` detects `lease_expires_at <= now()`, returns job to `QUEUED` (or `UNKNOWN` lookup if attempt in flight), and bumps `fencing_token`. |
| 14 | DB commits but event publish interrupted | Event sits in `wallet.outbox` (`published_at IS NULL`) and is relayed to NATS JetStream on recovery with `Nats-Msg-Id` deduplication. |
| 15 | Provider settlement disagrees with internal records | `Reconcile` invariant checks detect `beneficiary_payable_mismatch`, `refund_liability_mismatch`, `escrow_holds_mismatch`, `stale_unknown_payout`, raising Prometheus `reconciliation_discrepancies > 0` alerts. |
