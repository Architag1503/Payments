# Milestone 8 — Provider Dispute Integration & Capabilities

## 1. Explicit Capability Matrix (`provider.ProviderCapabilities`)

Ten dispute capabilities govern all interactions cleanly via `CapabilitiesFor(ctx, providerCode)` (`DEFAULT false` on real gateways until verified and configured):
- `SupportsDisputeNotifications`
- `SupportsDisputeRetrieval`
- `SupportsDisputeStatusLookup`
- `SupportsEvidenceSubmission`
- `SupportsEvidenceFileUpload`
- `SupportsEvidenceUpdates`
- `SupportsDisputeWithdrawal`
- `SupportsDisputeOutcomeNotifications`
- `SupportsDisputeFeeInfo`
- `SupportsDisputeReconciliation`

## 2. Vendor-Neutral `DisputeProvider` Interface (`internal/provider/provider.go`)

Adapters supporting active dispute APIs implement optional `provider.DisputeProvider`:
- `GetDispute(ctx, providerDisputeID)`
- `UploadEvidenceFile(ctx, EvidenceFileUploadRequest)`
- `SubmitDisputeEvidence(ctx, SubmitEvidenceRequest)`
- `UpdateDisputeEvidence(ctx, SubmitEvidenceRequest)`
- `WithdrawDispute(ctx, WithdrawDisputeRequest)`
- `ListDisputeReconciliations(ctx, since, until)`

## 3. Sandbox Simulation & Webhook Normalization (`internal/provider/sandbox`)

- `sandbox` / `sandbox_a` / `sandbox_b` enable deterministic dispute simulation (`Simulated: true` stamped on every result and webhook payload, never mislabeled as real settlement), while unsupported configurations explicitly reject operations (`ErrDisputeNotSupported`, `ErrEvidenceSubmissionNotSupported`, `ErrDisputeWithdrawalNotSupported`) instead of faking success.
- Normalized inbound webhook event types (`VerifyWebhookSignature`):
  - `dispute.created` / `chargeback.created`
  - `dispute.needs_evidence` / `dispute.updated`
  - `dispute.under_review` / `dispute.submitted`
  - `dispute.won` / `chargeback.won`
  - `dispute.lost` / `chargeback.lost`
  - `dispute.partially_won`
  - `dispute.withdrawn`
  - `dispute.funds_withheld` / `dispute.funds_returned` / `dispute.fee_charged`
- Out-of-order protection: `dispute_provider_events` persists every verified signed webhook idempotently by `(provider_code, provider_event_id)` with `provider_sequence` / `occurred_at`. If an out-of-order transition conflicts (e.g., `dispute.won` arrives before `dispute.created` or conflicting terminal update), Paynest marks `REQUIRES_RECONCILIATION` and queries `GetDispute` when supported before applying terminal mutations.
