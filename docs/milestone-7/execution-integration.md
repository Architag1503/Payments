# Milestone 7 — Execution Integration

## 1. Design Principle: Separation of Approval and Financial Execution

Approval components (`internal/approval`) NEVER write debit/credit ledger postings directly. Instead:
1. Originating services invoke `CheckOrGateTx` inside their initial validating transaction before any money moves.
2. When a policy matches, `CheckOrGateTx` persists `approval_requests` + `approval_request_snapshots` + `approval_stages` + outbox events and exits without mutating ledger balances or target financial state (`HTTP 202`).
3. Once all stages satisfy their quorums, `DecideRequest` enqueues an `approval_execution_records` row (`QUEUED`) transactionally.
4. `RunWorkerTick` (or `ExecuteRequestNow`) acquires a lease + monotonic `fencing_token`, re-verifies SHA-256 + HMAC integrity + optional live `TargetVerifier`, drops the DB transaction, and calls the originating service adapter with `approval.BypassApprovalContext(ctx)`.
5. The originating service re-checks live eligibility, balances, KYC, disputes, and status before posting double-entry ledger entries.

## 2. Integrated Operation Matrix

| Operation Type | Originating Package | Pre-Execution Gate | Live Revalidation at Execution | Terminal Ineligibility Condition |
|---|---|---|---|---|
| `payment.refund` | `internal/checkout` ([refund.go](file:///A:/GolangProjects/Payments/payments/internal/checkout/refund.go)) | Before reserving `refund_liability` or debiting merchant wallet | Verifies payment `SUCCEEDED`, remaining refundable >= amount, merchant wallet sufficient funds | Payment disputed/already refunded / insufficient merchant wallet funds -> `EXECUTION_FAILED` |
| `escrow.release` | `internal/escrow` ([service.go](file:///A:/GolangProjects/Payments/payments/internal/escrow/service.go), [approvals.go](file:///A:/GolangProjects/Payments/payments/internal/escrow/approvals.go)) | Inside `executeRelease` after `RemainingEligible` check | Locks escrow, checks not `DISPUTED`/`CANCELLED`, verifies active/KYC beneficiaries, calculates deterministic split | Escrow disputed, cancelled, expired, or beneficiary unverified -> `EXECUTION_FAILED` |
| `escrow.refund` | `internal/escrow` ([service.go](file:///A:/GolangProjects/Payments/payments/internal/escrow/service.go)) | Inside `executeRefund` before hold consumption or PSP call | Locks escrow, checks not `DISPUTED`/`RELEASED`, verifies `RemainingEligible` | Insufficient held / disputed -> `EXECUTION_FAILED` |
| `payout.initiate` | `internal/escrow` (`executeRelease` + `approvals.go`) | After `CreatePayoutInstruction`: uses `WithoutApprovalBypass` so payout policy still gates even if `escrow.release` already bypassed! Sets `NOT_STARTED` + FK `approval_request_id` | Verifies payout `NOT_STARTED`, matching amount/ref/currency, beneficiary still `active` + `kyc_status='verified'`, releases to `QUEUED`, invokes `ProcessPayoutInstruction` | Beneficiary suspended / unverified KYC -> `EXECUTION_FAILED`; timeout -> `EXECUTION_REQUIRES_REVIEW` |
| `split_config.change` | `internal/escrow` | Inside `UpdateSplitConfiguration` | Validates proposed rules, creates immutable new `split_configuration_versions` row | Config removed / invalid rules -> `EXECUTION_FAILED` |
| `wallet.transfer` | `internal/wallet` + `internal/approval/wallet_bridge.go` | Via `TransferApprovalGate` interface (zero import cycles) | Re-locks both wallets in UUID order, verifies `balance >= amount`, currency, unfrozen status | Insufficient balance / frozen wallet -> `EXECUTION_FAILED` |
| `subscription.plan_change` | `internal/subscription` ([service.go](file:///A:/GolangProjects/Payments/payments/internal/subscription/service.go), [approvals.go](file:///A:/GolangProjects/Payments/payments/internal/subscription/approvals.go)) | Inside `ChangePlan` after validating target plan/price | Locks subscription, confirms plan active & non-final status | Subscription cancelled / plan deactivated -> `EXECUTION_FAILED` |
| `subscription.cancel` | `internal/subscription` | Inside `CancelSubscription` | Locks subscription, confirms cancellable state | Already final -> `EXECUTION_FAILED` |
| `policy.activate` | `internal/approval` ([policy.go](file:///A:/GolangProjects/Payments/payments/internal/approval/policy.go)) | Inside `ActivatePolicyVersion` (`require_activation_approval=true`) | Locks policy header, verifies target version matches snapshot, updates `active_version` | Policy deleted / mismatched -> `EXECUTION_FAILED` |
