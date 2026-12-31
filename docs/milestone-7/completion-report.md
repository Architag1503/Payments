# Milestone 7 — Completion Report: Approval Workflow & Maker-Checker Controls

## 1. Implementation Summary

Milestone 7 delivers a configurable, multi-level enterprise financial approval system and maker-checker separation-of-duties layer integrated natively inside `cmd/wallet` ([internal/approval](file:///A:/GolangProjects/Payments/payments/internal/approval/service.go)) with zero additional microservices, zero duplicate ledgers, zero frontend changes, and zero external dependencies added to `go.mod`.

## 2. Key Architecture & Design Decisions

1. **Separated Approval vs Financial Execution**: `internal/approval` manages policies, requests, snapshots, stages, decisions, delegations, and execution queues (`approval_execution_records`). Approvals never directly post ledger entries; approved requests enqueue execution instructions dispatched asynchronously (with leases & monotonic `fencing_token`s) back into `checkout`, `escrow`, `subscription`, and `wallet` via `approval.BypassApprovalContext(ctx)`.
2. **Server-Side Live RBAC & Instant Revocation**: Static 15-minute Ed25519 JWT roles (`reviewer`, `admin`) never implicitly grant merchant approver permissions. `merchant_memberships` and `merchant_controls` are checked live against PostgreSQL inside every decision and execution dispatch so revoked or suspended members fail immediately (`ErrPermissionDenied` / `ErrMerchantSuspended`).
3. **Cryptographic Request Integrity**: Every request snapshots canonical payload parameters (`paynest:approval:v1|...`), strips volatile transport fields (`idempotency_key`, `correlation_id`, `request_id`), blocks raw PAN/CVV/account/secret credentials (`ErrCredentialsRejected`), and binds `approval_requests` and `approval_request_snapshots` via SHA-256 + `WALLET_APPROVAL_HMAC_KEY`. Pre-execution verification checks header consistency, SHA-256/HMAC integrity, and optional live `TargetVerifier` callbacks before allowing funds to move.
4. **Non-Bypassable Maker-Checker & Delegations**: Makers cannot approve their own requests (`ErrMakerCannotApprove`), beneficiary/recipient users cannot approve their own settlements (`ErrBeneficiarySelfApproval`), policy authors cannot self-approve policy activation when dual control is enabled (`ErrPolicyCreatorApproval`), service accounts cannot record human approvals (`ErrServiceAccountDenied`), and delegations inherit maker-checker exclusions for both delegator and delegate.
5. **Rollback-Safe Gating Pattern**: Originating `RunTx` transactions capture `*approval.ApprovalRequiredError` and return `nil` inside `RunTx` so PostgreSQL commits the newly created `approval_requests` row and transactional outbox event cleanly before returning HTTP `202 Accepted` (`APPROVAL_REQUIRED`).
6. **Zero Breaking Changes to Milestones 1–6**: Merchants without active matching policies bypass gating and retain synchronous Milestone 1–6 behavior. Standalone checkout payment refunds (`payment_refunds` & `POST /v1/payments/{id}/refund`) reuse `refund_liability` and `provider_clearing` double-entry accounting and are verified by [reconcile.go](file:///A:/GolangProjects/Payments/payments/internal/wallet/reconcile.go).

## 3. Database Schema & Migrations

- Applied [000018_approval_workflow.up.sql](file:///A:/GolangProjects/Payments/payments/db/wallet/migrations/000018_approval_workflow.up.sql) / reversible [000018_approval_workflow.down.sql](file:///A:/GolangProjects/Payments/payments/db/wallet/migrations/000018_approval_workflow.down.sql).
- Verified schema version `18` (`dirty=false`) on both Docker PostgreSQL 17 and Neon PostgreSQL 18.7, including least-privilege `REVOKE UPDATE, DELETE` from `wallet_app` on `approval_policy_versions`, `approval_policy_stages`, `approval_request_snapshots`, `approval_decisions`, and `approval_audit_events`.

## 4. API & Observability Surface

- **OpenAPI & Examples**: [api/openapi-milestone7.yaml](file:///A:/GolangProjects/Payments/payments/api/openapi-milestone7.yaml), [api/approvals.http](file:///A:/GolangProjects/Payments/payments/api/approvals.http).
- **Gateway & Wallet Routes**: Versioned policies (`/v1/approval-policies*`), request lifecycle & checker actions (`/v1/approval-requests*`), RBAC memberships & merchant controls (`/v1/merchants/{id}/memberships*`, `/v1/admin/merchants/{id}/control`), bounded delegations (`/v1/approval-delegations*`), payment refunds (`POST /v1/payments/{id}/refund`), metrics & audit (`/v1/approvals/metrics`, `/v1/approvals/audit`), and admin worker/override controls (`/v1/admin/approval-*`).
- **Observability & Events**: 15 low-cardinality Prometheus metrics, 8 alert rules ([alerts-approval.yml](file:///A:/GolangProjects/Payments/payments/deploy/prometheus/alerts-approval.yml)), transactional outbox events (`walletevents.Approval*`), NATS notification email composition, and outbound merchant webhook fan-out.

## 5. Verification Summary

- `go vet ./...`: passed cleanly across the entire repository.
- `buf lint`: passed with zero findings.
- `docker compose config --quiet`: passed exit 0.
- **Full `-race` Docker Testcontainers suite** (`go test -race -p 4 -count=1 ./internal/approval/... ./internal/escrow/... ./internal/checkout/... ./internal/subscription/... ./internal/routing/... ./internal/wallet/... ./internal/transfer/... ./internal/gateway/... ./internal/webhook/... ./internal/notification/... ./internal/auth/...`): all 11 tested packages passed, including post-test double-entry ledger reconciliation (`Store.Reconcile`) with zero discrepancies.
- **Live Neon E2E verification** (`cmd/wallet -migrate`, `cmd/wallet -verify-db`, `NEON_E2E=1 go test -v -count=1 ./internal/neone2e -run TestNeonIntegration`): passed against Neon PostgreSQL 18.7 (`schema_version=18`, 13 Milestone 7 tables verified, 8 new append-only `42501` privilege denials verified).
