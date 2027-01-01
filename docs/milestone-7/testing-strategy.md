# Milestone 7 — Testing Strategy

## 1. Automated Test Pyramid

1. **Fast Unit Tests (`-short`, `internal/approval/unit_test.go`)**:
   - State-machine legal & illegal transitions (`CanBecome`, terminal guarantees for `REJECTED`, `EXPIRED`, `CANCELLED`, `EXECUTION_SUCCEEDED`, `EXECUTION_FAILED`).
   - Deterministic canonical serialization (`paynest:approval:v1|...`), volatile field stripping (`idempotency_key`, `correlation_id`), raw credential scrubbing (`card_number`, `cvv`, `iban`, `account_number`, 12–19 digit PANs), SHA-256 + HMAC tamper failure verification.
   - Policy stage/amount/TTL/escalation validation and least-privilege role defaults (`merchant_owner`, `finance_maker`, `platform_admin`, `read_only_auditor` excluding `approval.request.approve`).
   - Notification compose tests (`internal/notification/payment_message_test.go`), Webhook event registry tests (`internal/webhook/fanout_escrow_test.go`), Gateway proxy auth tests (`internal/gateway/gateway_test.go`).

2. **Testcontainers Integration, Security, Concurrency & Failure-Injection Tests (`internal/approval/integration_test.go`)**:
   - Runs against real PostgreSQL (migrated cleanly from `000001` through `000018`) and Redis containers via `internal/platform/testkit`.
   - **Scenarios 1–3 & Backward Compatibility**: Ungoverned small refunds execute synchronously without approvals; large payment refund gated with `HTTP 202` -> maker blocked -> checker approves -> executed; 2-level sequential escrow release (`finance_manager` -> `senior_approver`) enforces stage ordering; rejection permanently locks execution.
   - **Security Matrix (Scenarios 5, 6, 7, 9, 10)**: Cross-tenant denial, service account rejection, self-privilege escalation prevention, live membership revocation inside JWT window, policy version v1 snapshot immutability + controlled re-evaluation, post-approval payload tampering detection (`EXECUTION_REQUIRES_REVIEW`), underlying disputed escrow rejection (`EXECUTION_FAILED`), and delegation inheriting maker-checker constraints.
   - **Concurrency & Recovery Matrix (Scenarios 4 & 8)**: 3 simultaneous checker goroutines competing on quorum=2 -> exact quorum=2 recorded & single execution record created; crashed worker expired lease recovered cleanly via `fencing_token` with single ledger settlement; `payout.initiate` gating holding payout in `NOT_STARTED`, blocking manual `/retry`, auto-escalating on simulated clock advance, and settling after approval; expiry-vs-approval race protection.
   - **End-of-Test Invariant Audit**: Every test teardown asserts `wallet.Store.Reconcile(ctx)` returns zero discrepancies across double-entry trial balance, escrow holds, refund liability (both `escrow_refunds` and `payment_refunds`), beneficiary payable, and conservation laws.

3. **Live Neon Verification (`internal/neone2e/neon_e2e_test.go`)**:
   - Verifies `wallet` `schema_version = 18` (`dirty = false`), existence of all 13 Milestone 7 tables, least-privilege `wallet_app` `42501` enforcement against `UPDATE`/`DELETE` on `approval_policy_versions`, `approval_policy_stages`, `approval_request_snapshots`, `approval_decisions`, and `approval_audit_events`, and isolated transactional CRUD.
