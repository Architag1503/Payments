# Milestone 7 — Approval Request Integrity & Cryptographic Snapshots

## 1. Immutable Snapshot Architecture

When an `approval_requests` row is created, the exact financial parameters approved by checkers are persisted into `approval_request_snapshots` (`SELECT, INSERT` only; `REVOKE UPDATE, DELETE` from `wallet_app`):
- `merchant_id` (UUID)
- `initiated_by` (server-verified user UUID)
- `operation_type` (lowercase normalized)
- `target_type` & `target_id` (e.g., `escrow`, `payment`, `payout`, `split_config`, `subscription`, `wallet`, `approval_policy`)
- `amount_minor` (`int64`), `currency` (uppercase ISO 4217)
- `recipient_ref` & `recipient_user_id` (non-sensitive reference only — raw bank details/PANs/secrets forbidden)
- `policy_id` & `policy_version` (`int32`)
- `canonical_params` (`jsonb` deterministic sorted-key JSON serialization of operation parameters)
- `canonical_payload` (`text` exact serialized canonical string)
- `digest_sha256` (`text` lowercase hex SHA-256 of `canonical_payload`)
- `digest_hmac` (`text` HMAC-SHA256 keyed by server signing secret so direct DB row mutation without app key is detected)
- `created_at` & `expires_at` (RFC3339Nano UTC)

---

## 2. Deterministic Canonical Serialization Format

Fields are normalized identically at creation, decision review, and pre-execution verification:
- `operation_type`, `target_type`: lower-case trimmed ASCII
- `currency`: upper-case ISO 4217 (`INR`, `USD`, `EUR`, `GBP`, `JPY`)
- `operation_params`: serialized via Go `encoding/json` map key lexicographic ordering (`canonicalParamsJSON`), excluding volatile UI hints (`correlation_id`, `request_id`, HTTP headers)
- **Canonical Payload String**:
```text
paynest:approval:v1|merchant=<uuid>|maker=<uuid>|op=<type>|target_type=<tt>|target=<tid>|amount=<int64>|currency=<CUR>|recipient=<ref>|policy=<pid>:<ver>|params=<canonical_json>
```
- **Cryptographic Digest**: `SHA256(canonical_payload)` hex-encoded + server-keyed `HMAC-SHA256(integrityKey, canonical_payload)`.

---

## 3. Pre-Decision & Pre-Execution Verification Rules

1. **Before Every Approval Decision**: Verify live `approval_request_snapshots` recomputed SHA-256 + HMAC matches `approval_requests.request_digest`.
2. **Before Execution Dispatch**:
   - Recompute canonical payload from `approval_request_snapshots` and confirm byte-for-byte equality with `request_digest` AND `digest_hmac`.
   - Re-fetch live originating target row (`escrow_arrangements`, `payments`, `payout_instructions`, `split_configurations`, `subscriptions`, `accounts`) and verify currency, merchant ownership, amount eligibility, and recipient match.
3. **Tamper Response**: On any mismatch (`ErrDigestMismatch`):
   - Abort financial execution immediately (0 ledger mutations).
   - Transition execution record & request to `EXECUTION_REQUIRES_REVIEW` (or mark `EXPIRED`/`INVALIDATED` if still open).
   - Emit `integrity_validation_failed` into `approval_audit_events` and `wallet.audit_log`, increment `paynest_approval_integrity_failures_total`, and fire Prometheus alert `ApprovalIntegrityMismatch`.

> **Defense-in-Depth Note**: Cryptographic digests protect application/workflow integrity against parameter swap and payload mutation attacks, while PostgreSQL `REVOKE UPDATE, DELETE` permissions protect snapshot rows against runtime role (`wallet_app`) tampering. Hash digests complement — and never replace — RBAC, tenant isolation, or originating service revalidation.
