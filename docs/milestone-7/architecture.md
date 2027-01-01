# Milestone 7 — Approval Workflow & Maker-Checker Architecture

## 1. Component Architecture

Milestone 7 embeds an independent approval & maker-checker domain package (`internal/approval`) inside `cmd/wallet` so policy evaluation, immutable snapshotting, atomic decision quorum tracking, durable execution dispatch, and ledger execution occur on shared PostgreSQL ACID boundaries without creating a 7th service or parallel ledger.

```text
  Authenticated Caller (Maker / Checker / Admin / Auditor)
           │  HTTPS + Ed25519 JWT
           ▼
  ┌─────────────────────────┐
  │    cmd/gateway (:8080)  │  Rate limiting + JWT Signature + Timeouts
  └────────────┬────────────┘
               ▼  /v1/*
  ┌─────────────────────────────────────────────────────────────────────┐
  │                       cmd/wallet (:8081)                            │
  │                                                                     │
  │  Originating Services                   Approval Engine             │
  │  ┌─────────────────────┐   gating    ┌──────────────────────────┐  │
  │  │ escrow.Service      │────────────►│  internal/approval       │  │
  │  │ checkout.Service    │             │  - Policy Engine (v1..N) │  │
  │  │ subscription.Service│◄────────────│  - Canonical Digest/HMAC │  │
  │  │ wallet.Service      │   dispatch  │  - Live Membership RBAC  │  │
  │  └──────────┬──────────┘ (BypassCtx) │  - Sequential / Parallel │  │
  │             │                        │  - Durable Exec Worker   │  │
  │             ▼                        └────────────┬─────────────┘  │
  │     double-entry ledger                           │                 │
  │     (entries, account_balances)                   ▼                 │
  │             │                         approval_* & audit_log tables │
  │             └──────────────► wallet.outbox ◄──────────────────────┘ │
  └──────────────────────────────────┬──────────────────────────────────┘
                                     ▼  NATS JetStream (WALLET)
                 ┌───────────────────┴───────────────────┐
                 ▼                                       ▼
         cmd/webhook (:8085)                    cmd/notification (:8084)
     (signed merchant webhooks)             (deduped user email notices)
```

---

## 2. Explicit Separation of Entities

| Concept | Responsibility | Mutability |
|---|---|---|
| **Approval Policy** | Merchant-scoped ruleset indexed by operation & currency | Versioned parent + immutable versions (`approval_policy_versions`, `approval_policy_stages`) |
| **Approval Request** | Stateful workflow instance tracking status, current stage, expiry, escalation | Optimistic `version` & row lock (`FOR UPDATE`) |
| **Request Snapshot** | Exact normalized operation parameters + SHA-256 digest + HMAC tag | **Immutable** (`REVOKE UPDATE, DELETE`) |
| **Approval Stage** | Sequential (`stage_order`) or parallel quorum slot (`min_approvals`, `allowed_roles`) | State `PENDING` -> `ACTIVE` -> `COMPLETED` / `REJECTED` / `CANCELLED` |
| **Approval Decision** | Authenticated approver vote (`approve` / `reject` / `override`), actor roles, reason | **Immutable** (`UNIQUE(stage_id, approver_id)`) |
| **Execution Instruction** | Durable outbox-backed job (`approval_execution_records`) with worker lease & `fencing_token` | Leased `QUEUED -> EXECUTING -> SUCCEEDED/FAILED/REQUIRES_REVIEW` |
| **Execution Result** | Outcome returned by originating financial service (`result_ref`, `ledger_tx_id`, failure info) | Separate from `APPROVED` state |
| **Audit Event** | `approval_audit_events` + `wallet.audit_log` chronological trace | **Append-only** (`REVOKE UPDATE, DELETE`) |

---

## 3. Sequence Diagram (Intercepted Financial Mutation + Execution)

```text
Maker                 Originating Svc          Approval Svc               Postgres              Exec Worker           Outbox/Notify
  │  POST /release           │                      │                        │                      │                     │
  ├─────────────────────────►│  Validate state/bal  │                        │                      │                     │
  │                          ├─────────────────────►│ Lookup Policy v1       │                      │                     │
  │                          │                      │ Create Request +       │                      │                     │
  │                          │                      │ Immutable Snapshot +   │                      │                     │
  │                          │                      │ SHA256 Digest + Audit  │                      │                     │
  │  202 Approval Required   │◄─────────────────────┼───────────────────────►│  (0 ledger entries!) │                     │
  │◄─────────────────────────┤                      │                        │                      │  wallet.approval.*  │
                                                                                                                          ▼
Checker 1..N          Approval API                  │                        │
  │  POST /approve           │                      │                        │
  ├─────────────────────────►│ Validate live RBAC,  │                        │
  │                          │ Maker != Checker,    │                        │
  │                          │ Digest intact        │                        │
  │                          ├─────────────────────►│ INSERT Decision,       │
  │                          │                      │ Stage Done? -> Next /  │
  │                          │                      │ APPROVED -> QUEUED exec│
  │  200 Stage/Approved      │◄─────────────────────┼───────────────────────►│
                                                                             │ Claim (SKIP LOCKED,  │
                                                                             │ Lease, FencingToken) │
                                                                             ◄──────────────────────┤
                                                                             │                      │ Revalidate Digest,
                                                                             │                      │ Revalidate Origin State
                                                    ┌────────────────────────┼──────────────────────┤ BypassApprovalCtx
                                                    │  Originating Svc executes ledger tx           │
                                                    │◄───────────────────────┴──────────────────────┤
                                                    │  Record EXECUTION_SUCCEEDED / FAILED + Event  │
```

---

## 4. Trust Boundaries & Database Transaction Rules

1. **Identity & Permission Trust Boundary**: Caller UUID comes exclusively from verified Ed25519 JWT (`authn.UserID`), rejecting service accounts (`service_account` claim/role) and internal mTLS paths. Live authorization verifies active status in `merchant_memberships` & `merchant_controls` inside Postgres rather than trusting cached JWT role strings.
2. **Originating Integrity Boundary**: Neither `POST /v1/approval-requests/{id}/approve` nor `admin override` ever calls `wallet.insertTransaction`. Execution occurs exclusively inside originating services (`escrow`, `checkout`, `subscription`, `wallet`), which re-check current financial state, balance, currency, and payload digest before mutating balances.
3. **Transaction Boundary Discipline**:
   - **Tx 1 (Policy Gating / Request Creation)**: Atomic creation of `approval_requests`, `approval_request_snapshots`, `approval_stages`, `approval_audit_events`, and `outbox`.
   - **Tx 2..K (Decision Submission)**: Row lock on `approval_requests` (`FOR UPDATE`), live membership & maker-checker check, digest check, `approval_decisions` insert, stage/request transition, optional `approval_execution_records` insert, `audit_log` + `outbox`.
   - **Execution Step (No Long DB Locks Across Provider HTTP)**: Claim execution record with lease + `fencing_token` -> release claim lock -> execute originating service (which manages its own ACID transaction / non-blocking provider calls) -> fenced update recording final `EXECUTION_SUCCEEDED` / `EXECUTION_FAILED` / `EXECUTION_REQUIRES_REVIEW`.

---

## 5. Failure & Recovery Scenarios

- **Simultaneous Approvers / Duplicate Decision Clicks**: `UNIQUE (stage_id, approver_id)` + `SELECT ... FOR UPDATE` serializes decisions; duplicates return `idempotent` error (`409` / replay via `Idempotency-Key`), preventing double counting.
- **Permission Revoked Mid-Workflow**: Live `merchant_memberships` query denies revoked/suspended members (`403 Forbidden`) regardless of valid JWT expiry.
- **Policy Updated Mid-Workflow**: Existing request remains pinned to `approval_policy_versions(policy_id, version)` until completed/expired unless explicitly re-evaluated while no stage has completed.
- **Payload Tamper / Underlying Target Modified or Cancelled**: Execution-time SHA-256 verification catches snapshot divergence (`EXECUTION_REQUIRES_REVIEW`), and originating revalidation catches cancelled/insufficient targets (`EXECUTION_FAILED`).
- **Execution Worker Crash After Claim / Lost Ack**: Expired leases (`lease_expires_at <= now()`) are reclaimed with incremented `fencing_token` by `RecoverExpiredApprovalLeases`, and stable `idempotency_key = "exec:" + request_id` ensures originating services replay prior execution without duplicate financial effects.
- **Notification Failure**: Outbox -> NATS -> `notification` DB delivery/DLQ is completely decoupled; SMTP outages never block or roll back approvals.
