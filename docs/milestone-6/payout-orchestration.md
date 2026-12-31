# Milestone 6: Beneficiary Settlement & Payout Orchestration

## 1. Payout State Machine

Every external beneficiary payout instruction (`payout_instructions`) transitions strictly through:

- `NOT_STARTED` -> `QUEUED` -> `PROCESSING` -> `PENDING` | `SUCCEEDED` | `FAILED` | `UNKNOWN` | `REQUIRES_RECONCILIATION`
- `FAILED` -> `QUEUED` (only via safe scheduled retry or operator retry when eligible)
- `UNKNOWN` / `REQUIRES_RECONCILIATION` / `PENDING` -> `SUCCEEDED` | `FAILED` | `QUEUED` (ONLY after `LookupPayoutStatus` or verified webhook resolves upstream state!)
- `SUCCEEDED` -> `REVERSED` (only via verified reversal webhook or supported reversal workflow, with compensating ledger entry `DR provider_clearing -> CR beneficiary_payable`)
- `NOT_STARTED` / `QUEUED` / `FAILED` -> `CANCELLED` (operator reversal/void when un-settled)

---

## 2. Core Payout Guarantees

1. **Stable Idempotency Key**: Each payout instruction uses deterministic `idempotency_key = "payout:" + split_allocation_id` across every attempt and retry.
2. **Never Hold DB Locks Over Provider HTTP Calls**:
   - Step 1 Tx: Claim row (`FOR UPDATE SKIP LOCKED`), increment `fencing_token`, set `lease_expires_at`, commit `PROCESSING`.
   - Step 2 (No Tx): Check `SupportsPayouts`, invoke `CreatePayout(idempotency_key)`.
   - Step 3 Tx: Verify `fencing_token` still matches, append `payout_attempts`, update state + ledger (`DR beneficiary_payable -> CR provider_clearing` ONLY on `SUCCEEDED`).
3. **Timeout / Ambiguous Outcome Safety**:
   - On `OutcomeUnknownTimeout` (`ErrAmbiguousOutcome`), set `payout_instructions.status = 'UNKNOWN'` (and after repeated lookup failures, `REQUIRES_RECONCILIATION`).
   - **Never** execute a second `CreatePayout` while in `UNKNOWN` / `PENDING` / `REQUIRES_RECONCILIATION`.
   - The recovery worker must call `LookupPayoutStatus(provider_code, provider_payout_ref, idempotency_key)` first. Only if the provider definitively reports `not_found` or `failed` is a new attempt allowed.
4. **Webhook Verification & Deduplication**:
   - `POST /v1/webhooks/providers/{provider}` verifies HMAC-SHA256 signatures and deduplicates via `provider_webhook_events` (`UNIQUE (provider, provider_event_id)`), forwarding `payout.succeeded`, `payout.failed`, `payout.reversed`, and `refund.*` events to `escrow.Service.HandleProviderEvent`.
5. **Beneficiary KYC & Credential Safety**:
   - Only `kyc_status = 'verified'` and `status = 'active'` beneficiaries are eligible for external payouts (unless explicitly `wallet` internal transfer within Paynest).
   - Raw bank account numbers, IFSC/routing secrets, or card numbers are rejected at API input validation; only tokenized `provider_beneficiary_ref` values are stored.
