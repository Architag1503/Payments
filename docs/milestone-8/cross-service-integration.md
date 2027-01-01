# Milestone 8 — Cross-Service Integration (Milestones 3–7)

## 1. Checkout & Standalone Refunds (`internal/checkout`, `internal/dispute/ledger_ops.go`)
- **Inbound Provider Webhooks**: `webhook` (`internal/webhook/provider_inbound.go`) verifies signatures via `PaymentProvider.VerifyWebhookSignature` and relays normalized `provider.WebhookEvent` (`ObjectType == "dispute"`) over NATS RPC (`SubjectProviderEventRPC`) to `checkout.Service.HandleProviderEvent`, which invokes `DisputeWebhookHook.HandleProviderWebhook` (`cmd/wallet/main.go`).
- **Discretionary Dispute Refunds**: `Service.TriggerDiscretionaryRefund` checks existing `payment_refunds` totals (`status IN ('PENDING', 'PROCESSING', 'SUCCEEDED')`) first to prevent duplicate refunds (`ErrRefundAlreadyExists`), enforces Milestone 7 `approval.OpDisputeRefund` maker-checker policies when configured, and delegates execution through `CheckoutRefundHook.ExecuteDisputeRefund` (`cmd/wallet/dispute_bridge.go` -> `checkout.Service.RefundPayment`). Never auto-refunds upon dispute creation.

## 2. Escrow & Split Payments (`internal/escrow`, `cmd/wallet/dispute_bridge.go`)
- **Restriction on Open/Provider Disputes**: When `RestrictEscrow` is true or an external `provider_dispute`/`card_chargeback` targets a payment with an `escrow_id`, `dispute` calls `EscrowRestrictionHook.RestrictEscrowForDispute` (`escrow.Service.OpenDispute`), placing the escrow into `DISPUTED` with `pre_dispute_status` preserved and blocking ordinary releases while never automatically seizing or refunding held funds.
- **Unlock on Verified Resolution**: Upon `ResolveInternalDispute`, `CloseDispute`, or verified `WON` webhook outcome, `EscrowRestrictionHook.ReleaseEscrowRestriction` (`escrow.Service.ResolveDispute`) transitions the escrow safely back through escrow governance.
- **Payout & Split References**: Disputes record immutable snapshots of linked `split_allocations` and `payout_instructions` (`dispute_references`) without automatically clawing back completed payouts on dispute open.

## 3. Approval Workflow & RBAC (`internal/approval`)
- **Operation Types Registered**: `dispute.submit_evidence`, `dispute.withdraw`, `dispute.financial_adjustment`, and `dispute.discretionary_refund` are enforced in `approval_policies` (`000019_disputes_chargebacks.up.sql`).
- **Execution Separation**: `dispute.SetApprovalService` registers target verifiers and idempotent execution adapters on `*approval.Service`. Approved requests bypass only the inner re-gate via `approval.BypassApprovalContext` while revalidating live dispute deadlines, evidence review/scan status, refundable amounts, and ledger balances before posting.
- **RBAC Reuse**: `internal/dispute/rbac.go` enforces `merchant_memberships` live status (`active` vs `revoked`/`suspended`) and role capabilities without auto-granting permissions.
