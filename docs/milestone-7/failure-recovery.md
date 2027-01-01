# Milestone 7 — Concurrency & Failure Recovery

## 1. Concurrency Mechanisms

1. **Row-level pessimistic locks**: `DecideRequest` locks `approval_requests` (`FOR UPDATE`) and `approval_stages` (`FOR UPDATE`) before inspecting quorums or recording decisions.
2. **Unique constraints**:
   - `UNIQUE (stage_id, approver_id)` in `approval_decisions` blocks double votes within a stage.
   - `UNIQUE (merchant_id, idempotency_key)` in `approval_requests` and `UNIQUE (approval_request_id, idempotency_key)` in `approval_decisions` make retries safe.
3. **Optimistic workflow versioning**: `approval_requests.version` is incremented and checked (`WHERE id = @id AND version = @expected_version`) on state mutations.
4. **Lease + Monotonic Fencing Tokens**: Execution dispatch claims `approval_execution_records` via `FOR UPDATE SKIP LOCKED`, stamps `(lease_owner, lease_expires_at)`, and increments `fencing_token`. Stale crashed workers attempting late commits are fenced out via `WHERE id = @id AND fencing_token = @fencing_token` returning `pgx.ErrNoRows`.
5. **No Open Transactions Across Calls**: `executeClaimedRecord` releases all database transactions prior to invoking `ExecutionAdapter` (`escrow`, `checkout`, `wallet`, `subscription`), preventing DB pool exhaustion or lock convoys during slow PSP calls.

## 2. Failure Scenarios Covered & Tested

| # | Scenario | Recovery Mechanism |
|---|---|---|
| 1 | Two checkers approve simultaneously | `FOR UPDATE` on request/stage + exact quorum check (`applied == required`); third excess request rejected via `ErrInvalidTransition`/`ErrStageNotActive`; max 1 execution record (`UNIQUE approval_request_id`). |
| 2 | Same checker submits identical decision twice | Same `Idempotency-Key` -> returns current state cleanly (`decision_idempotency`); different `Idempotency-Key` on same stage -> `ErrDuplicateApproverStage` (`23505`). |
| 3 | Two requests complete final stage concurrently | `UpdateApprovalRequestState` optimistic version check + `CreateApprovalExecutionRecord` unique constraint guarantee single dispatch. |
| 4 | Approver permission revoked inside 15m JWT TTL | Every decision hits live `merchant_memberships.status = 'active'` and `permissions` in Postgres -> immediate `ErrPermissionDenied`. |
| 5 | Policy updated v1 -> v2 while request open | Open requests point to immutable `policy_version_id` (`v1`); optional explicit `ReevaluateRequest` audits v1->v2 migration. |
| 6 | Underlying escrow/payment cancelled/disputed after approval | `ExecutionAdapter` revalidates live state under lock -> returns `TerminalFailure` (`EXECUTION_FAILED`) with zero money moved. |
| 7 | Request amount/beneficiary modified after approval | `VerifySnapshotIntegrity` (SHA-256 + HMAC) and live `TargetVerifier` block execution and mark `EXECUTION_REQUIRES_REVIEW` + critical metric/alert. |
| 8 | Execution worker crashes while holding lease | `RecoverExpiredApprovalLeases` returns expired `EXECUTING` records to `QUEUED`, bumps `fencing_token`, increments `paynest_approval_lease_recoveries_total`. |
| 9 | Execution succeeds in originating service, ack/commit interrupted | Originating idempotency key (`approval-exec:<req_id>:<digest16>`) replays result cleanly without duplicating ledger postings. |
| 10 | Outbox publication interrupted / delivered twice | Transactional outbox + NATS `MsgID` deduplication + consumer idempotency (`notification.deliveries`, `webhook.deliveries`). |
| 11 | Expiry vs approval race | `DecideRequest` checks `!now.Before(req.ExpiresAt)` inside locked tx and rejects immediately with `ErrApprovalExpired`. |
| 12 | Merchant suspended mid-flight | `merchant_controls.status = 'suspended'` checked before approval decisions AND before execution dispatch (`REQUIRES_REVIEW`). |
