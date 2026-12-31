# Milestone 7 — Expiration, Escalation, and Delegation

## 1. Durable Time-Based Expiration (`approval-worker`)

Rather than relying on ephemeral in-memory timers:
- Every `approval_requests` row persists `expires_at` computed from `policy_version.approval_ttl_seconds` at creation.
- **Expiring Soon Notification**: When `expiring_notice_seconds > 0` and `now >= expires_at - expiring_notice_seconds`, `RunWorkerTick` atomically claims rows via `ListRequestsDueForExpiringNotice` (`FOR UPDATE SKIP LOCKED`), sets `expiring_notified_at`, and enqueues `walletevents.ApprovalExpiringSoon` via transactional outbox.
- **Hard Race-Safe Expiry Boundary**:
  1. `DecideRequest` checks `!now.Before(req.ExpiresAt)` inside the locked transaction and rejects with `ErrApprovalExpired` even before the worker sweeps.
  2. `RunWorkerTick` (`ClaimDueExpiredApprovalRequests`) transitions due `PENDING_APPROVAL`, `IN_REVIEW`, and unqueued `APPROVED` rows to `EXPIRED`, marks remaining open stages `EXPIRED`, and emits `walletevents.ApprovalExpired`.
  3. `executeClaimedRecord` refuses execution if `req.Status` is `EXPIRED`, `REJECTED`, or `CANCELLED`, or if an `APPROVED` request passed `ExpiresAt`.

## 2. Controlled Escalation

- Policies specify `escalation_after_seconds` and `escalation_role` (validated via `ValidRole`).
- Requests store `escalate_at = created_at + escalation_after_seconds`.
- **Automatic Escalation**: `ClaimDueEscalationRequests` (`FOR UPDATE SKIP LOCKED`) sets `escalated_at`, `escalated_to_role`, flips active `approval_stages.escalated = true`, records `request.escalated_auto` audit event, and emits `walletevents.ApprovalEscalated`.
- **Manual Escalation**: Authorized callers with `approval.request.escalate` can invoke `POST /v1/approval-requests/{id}/escalate`.
- Active stage eligibility (`resolveStageEligibilityTx` and `ListPendingApprovalsForMember`) unlocks approvers holding `escalated_to_role` while continuing to enforce all maker-checker, revoked-membership, and exclusion rules.

## 3. Bounded Delegation (`approval_delegations`)

- **Creation**: An active member holding `approval.request.approve` delegates authority to another distinct active member holding `approval.request.approve` for explicit `operation_types` (or all if empty) within `[starts_at, expires_at]`.
- **Non-Bypassable Maker-Checker Inheritance**: In `resolveStageEligibilityTx`, when a delegate votes on behalf of `delegator_id`, maker-checker checks reject if EITHER `delegate_id == req.InitiatedBy` OR `delegator_id == req.InitiatedBy`. Delegations cannot launder self-approvals.
- **Instant Revocation**: Calling `DELETE /v1/approval-delegations/{id}` (callable by delegator, merchant owner, or admin) sets `status = 'revoked'` immediately and creates a `delegation.revoked` audit record.
