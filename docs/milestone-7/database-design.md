# Milestone 7 — Database Design & Migrations

## 1. Migration Overview

- Forward migration: [000018_approval_workflow.up.sql](file:///A:/GolangProjects/Payments/payments/db/wallet/migrations/000018_approval_workflow.up.sql)
- Reverse migration: [000018_approval_workflow.down.sql](file:///A:/GolangProjects/Payments/payments/db/wallet/migrations/000018_approval_workflow.down.sql)
- Generated queries: [approval.sql](file:///A:/GolangProjects/Payments/payments/db/wallet/queries/approval.sql), [escrow.sql](file:///A:/GolangProjects/Payments/payments/db/wallet/queries/escrow.sql) -> `internal/wallet/walletdb/`

All DDL uses standard PostgreSQL 15/16/17 features supported identically on local Docker PostgreSQL and Neon (`wallet_owner` executes migrations; `wallet_app` holds least-privilege DML permissions).

## 2. Schema Inventory (13 New / Extended Objects)

| Object | Type | Mutability | Purpose |
|---|---|---|---|
| `merchant_controls` | Table | `UPDATE` allowed | Explicit `active` vs `suspended` merchant approval/execution kill-switch. |
| `merchant_memberships` | Table | Versioned state | Per-merchant RBAC role + permissions + instant revocation (`status`, `revoked_at`). |
| `payment_refunds` | Table | State machine | Standalone checkout payment refunds (`wallet` or `provider_refund`) reconciled into `refund_liability`. |
| `payout_instructions.approval_request_id` | Column + FK | Nullable | Links `NOT_STARTED` external payouts gated by `payout.initiate` policies until approved. |
| `approval_policies` | Table | Pointers updated | Policy header (`operation_type`, `currency`, `active`, `current_version`, `active_version`). |
| `approval_policy_versions` | Table | **Append-only** | Immutable policy thresholds, stage mode, separation flags, TTL, notice & escalation bounds. |
| `approval_policy_stages` | Table | **Append-only** | Immutable ordered stages (`stage_order`, `allowed_roles`, `excluded_roles`, `min_approvals`). |
| `approval_requests` | Table | Optimistic `version` | Strict 12-state approval workflow header + `(merchant_id, idempotency_key)` uniqueness. |
| `approval_request_snapshots` | Table | **Append-only** | Canonical payload, sanitized params JSONB, `digest_sha256`, and `digest_hmac`. |
| `approval_stages` | Table | Locked progress | Runtime stage activation & quorum counters (`ACTIVE` / `PENDING` / `COMPLETED` / `REJECTED`). |
| `approval_decisions` | Table | **Append-only** | Checker decisions with unique `(stage_id, approver_id)` and `(approval_request_id, idempotency_key)`. |
| `approval_execution_records` | Table | Lease + `fencing_token` | Durable execution queue/recovery record (`QUEUED`, `EXECUTING`, `SUCCEEDED`, `FAILED`, `REQUIRES_REVIEW`, `CANCELLED`). |
| `approval_delegations` | Table | Status `active`/`revoked` | Time-bounded operational delegations scoped to merchant + operation types. |
| `approval_audit_events` | Table | **Append-only** | Immutable sequence of approval, stage, integrity, override, and execution transitions. |

## 3. Concurrency, Idempotency & Security Constraints

- **Uniqueness against double voting**: `UNIQUE (stage_id, approver_id)` on `approval_decisions` + `FOR UPDATE` locks on `approval_requests` and `approval_stages` make simultaneous duplicate stage votes impossible even across parallel workers.
- **Uniqueness against replay**: `UNIQUE (merchant_id, idempotency_key)` on `approval_requests`, `UNIQUE (approval_request_id, idempotency_key)` on `approval_decisions`, and partial index on active requests per `(merchant_id, operation_type, target_id, request_digest)`.
- **Fencing against zombie workers**: `approval_execution_records.fencing_token BIGINT` increments monotonically on claim & lease recovery; all outcome commits check `WHERE id = @id AND fencing_token = @fencing_token`.
- **Append-only least privilege**: `REVOKE UPDATE, DELETE` from `wallet_app` enforced on `approval_policy_versions`, `approval_policy_stages`, `approval_request_snapshots`, `approval_decisions`, and `approval_audit_events`.
