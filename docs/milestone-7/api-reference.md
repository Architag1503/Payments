# Milestone 7 — API Reference

All routes are served through the API Gateway (`:8080`) with JWT verification (`authn`), per-user/IP rate limits, correlation `X-Request-ID`, and backed by `cmd/wallet` (`:8081`). Full OpenAPI 3.1 schema: [openapi-milestone7.yaml](file:///A:/GolangProjects/Payments/payments/api/openapi-milestone7.yaml). HTTP scratchpad: [approvals.http](file:///A:/GolangProjects/Payments/payments/api/approvals.http).

## 1. Approval Gating Response on Originating Endpoints (`HTTP 202 Accepted`)

When any governed endpoint (`POST /v1/escrows/{id}/release`, `POST /v1/escrows/{id}/refund`, `PUT /v1/split-configs/{id}`, `POST /v1/payments/{id}/refund`, `POST /v1/transfers`, `POST /v1/subscriptions/{id}/change-plan`, `POST /v1/subscriptions/{id}/cancel`, `POST /v1/approval-policies/{id}/activate`) matches an active approval policy:

```json
HTTP/1.1 202 Accepted
Location: /v1/approval-requests/<uuid>

{
  "status": "APPROVAL_REQUIRED",
  "approval_request_id": "<uuid>",
  "approval_request": {
    "id": "<uuid>",
    "operation_type": "escrow.release",
    "amount_minor": 1000000,
    "currency": "INR",
    "policy_version": 1,
    "current_stage_order": 1,
    "total_stages": 2,
    "request_digest": "<sha256-hex>",
    "status": "PENDING_APPROVAL"
  }
}
```

## 2. Policy Management Endpoints

| Method | Path | Required Permission / Role | Description |
|---|---|---|---|
| `POST` | `/v1/approval-policies` | `approval.policy.create` (+ `activate` if active immediately) | Creates version 1 approval policy & ordered stages. |
| `GET` | `/v1/approval-policies` | Tenant read (`request.read` / `policy.read`) | Lists merchant policies. |
| `GET` | `/v1/approval-policies/{id}` | Tenant read | Retrieves policy header & all historical immutable versions. |
| `PUT` | `/v1/approval-policies/{id}` | `approval.policy.update` | Appends version `N+1` without mutating existing requests. |
| `POST` | `/v1/approval-policies/{id}/activate` | `approval.policy.activate` | Activates version (returns `202` if dual-control `policy.activate` applies). |
| `POST` | `/v1/approval-policies/{id}/deactivate` | `approval.policy.activate` | Deactivates policy for new requests. |
| `POST` | `/v1/approval-policies/preview` | Tenant read | Dry-run match returning active policy version & required stages. |

## 3. Approval Requests, Decisions & Inspection

| Method | Path | Headers / Rules | Description |
|---|---|---|---|
| `POST` | `/v1/approval-requests` | `Idempotency-Key`, `approval.request.create` | Creates standalone approval request matching active policy. |
| `GET` | `/v1/approval-requests` | Cursor paginated | Lists requests filtered by `merchant_id`, `status`, `operation_type`, `initiated_by`. |
| `GET` | `/v1/approval-requests/pending` | Authenticated user | Lists open stage tasks eligible for caller (excluding maker self-tasks). |
| `GET` | `/v1/approval-requests/{id}` | Tenant read | Full request detail, snapshot, stages, decisions, execution record, audit history. |
| `POST` | `/v1/approval-requests/{id}/approve` | `Idempotency-Key`, `approval.request.approve` | Records checker approval; queues durable execution once all stages pass. |
| `POST` | `/v1/approval-requests/{id}/reject` | `Idempotency-Key`, `approval.request.reject` | Rejects request with mandatory `reason`; permanently blocks execution. |
| `POST` | `/v1/approval-requests/{id}/cancel` | `approval.request.cancel` | Cancels pre-execution request (`DRAFT`, `PENDING_APPROVAL`, `IN_REVIEW`, `APPROVED`, `EXECUTION_QUEUED`). |
| `POST` | `/v1/approval-requests/{id}/escalate` | `approval.request.escalate` | Escalates active stage to designated Senior/Escalation role. |
| `POST` | `/v1/approval-requests/{id}/reevaluate` | `approval.policy.activate` | Controlled migration of open request to latest active policy version. |
| `GET` | `/v1/approval-requests/{id}/history` | Tenant read | Immutable decision & audit log. |
| `GET` | `/v1/approval-requests/{id}/stage` | Tenant read | Current & historical stage progress. |
| `GET` | `/v1/approval-requests/{id}/eligible-approvers` | Tenant read | Live eligible user IDs for active stage(s). |
| `GET` | `/v1/approval-requests/{id}/execution` | Tenant read | Durable execution record status, attempts, failure reason, and `ledger_tx_id`. |

## 4. Memberships, Delegations, Payment Refunds & Ops

| Method | Path | Description |
|---|---|---|
| `PUT` / `GET` / `DELETE` | `/v1/merchants/{merchant_id}/memberships` | Assign roles/permissions (`merchant_owner`, `finance_maker`, `finance_checker`, `finance_manager`, `senior_approver`, `compliance_reviewer`, `read_only_auditor`) and revoke immediately. |
| `PUT` | `/v1/admin/merchants/{merchant_id}/control` | Platform `admin` suspends or reactivates merchant approvals (`suspended` / `active`). |
| `POST` / `GET` / `DELETE` | `/v1/approval-delegations` | Time-bounded delegations inheriting maker-checker & role checks. |
| `POST` / `GET` | `/v1/payments/{id}/refund`, `/v1/payments/{id}/refunds` | Standalone checkout payment full/partial refunds with ledger settlement & approval hook. |
| `GET` | `/v1/approvals/metrics`, `/v1/approvals/audit` | Operational metrics summary & filtered immutable audit events. |
| `POST` | `/v1/admin/approval-requests/{id}/override` | Audited admin override (`approval.admin.override`, non-maker only). |
| `POST` | `/v1/admin/approval-requests/{id}/execute` | Deterministic Claim + Dispatch of queued/reviewable execution record. |
| `POST` | `/v1/admin/approval-worker/tick` | Triggers lease recovery, expiry warnings, expirations, escalations, and dispatch sweep (`admin`/`reviewer`). |
