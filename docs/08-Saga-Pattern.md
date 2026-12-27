# 08 — Saga Pattern

The `transfer` service (`internal/transfer/`) coordinates cross-service money movement as an orchestrated saga backed by durable PostgreSQL state (`transfers`, `transfer_steps`, `outbox`) and `wallet` holds.

## State Machine (`internal/transfer/state.go`)
```
pending ──► screening ──► funds_held ──► completed
   │            │             │
   │            ▼             ├──► compensating ──► reversed
   │        in_review ────────┤
   │            │             └──► (retryable wallet outage)
   ▼            ▼
failed       failed
```
Every state transition is validated explicitly (`TestTransitions`) and appended to `transfer_steps`.

## Execution & Compensation Flow (`internal/transfer/saga.go`)
1. **Create (`POST /v1/transfers`)**: Claims idempotency key, stores transfer in `pending`, returns `202 Accepted` immediately with `Location` header, and enqueues saga execution.
2. **Hold**: Calls `wallet.Hold` over gRPC (moving sender funds into a `holds` reservation row and posting a hold debit).
   - Permanent refusal (e.g., insufficient funds / validation) -> transitions to `failed` (never held).
   - Transient network/gRPC error (`Unavailable`, `DeadlineExceeded`) -> retried with backoff; idempotent `Hold` key prevents double-holding.
3. **Risk Screening (`internal/transfer/screen.go`)**: Evaluates Redis velocity counters (`velocity.lua`) and business rules (`risk/rules.go` — high amount, new wallet, daily total, frozen receiver).
   - **Allow**: proceeds to capture.
   - **Review**: moves to `in_review` while funds remain safely held until a reviewer calls `/internal/transfers/{id}/approve` or `/reject` (or `ReviewTimeout` expires).
   - **Deny**: enters `compensating` and calls `wallet.Release` to return funds to sender -> `reversed`.
4. **Capture / Release**:
   - `wallet.Capture` moves held funds to receiver -> `completed` + `transfer.events.completed.v1` outbox event.
   - If receiver rejects (e.g., frozen account), saga transitions `funds_held -> compensating`, calls `wallet.Release` -> `reversed` + `transfer.events.reversed.v1`.
5. **Crash Recovery (`TestSagaResumesAfterCrash`)**: On startup (`cmd/transfer/main.go`), `transfer` sweeps unfinished non-terminal transfers from PostgreSQL and resumes them from their last durable state.
