# Milestone 8 — Evidence Review & Submission Workflow

## 1. End-to-End Submission Pipeline

1. **Requirement Resolution**: Dispute creation computes required evidence categories from normalized reason & provider rules.
2. **Upload & Cryptographic Verification**: Authorized merchant member or operator uploads documents (`dispute_evidence_versions`), verified by content sniffing, size bounds, optional malware scan, and SHA-256 digest.
3. **Validation & Internal Review**: `POST /v1/disputes/{id}/evidence/validate` validates every item (`validated` vs `rejected`); reviewers approve items or transition dispute to `NEEDS_INFORMATION` with specific missing-evidence notes.
4. **Immutable Package Assembly**: `POST /v1/disputes/{id}/packages` snapshots approved evidence version IDs + SHA-256 hashes into `dispute_submission_packages` (`package_version`, `package_digest_sha256`, `locked_at`), locking included evidence versions against silent edits (`ErrEvidenceLocked`).
5. **Policy-Driven Maker-Checker Gate (`internal/approval`)**:
   - When configured via Milestone 7 policies for `dispute.submit_evidence`, high-value representments return `202 APPROVAL_REQUIRED` before invoking the PSP adapter.
   - Harmless internal notes and draft evidence uploads bypass approval friction cleanly.
6. **Idempotent Fenced Dispatch (`dispute_submissions`)**:
   - Claimed with `lease_owner`, `lease_expires_at`, and monotonic `fencing_token`; stable `idempotency_key = "dispute-sub:<package_id>"` prevents duplicate representments.
   - Calls `DisputeProvider.SubmitDisputeEvidence` outside any DB transaction.
   - **Timeout Handling (Scenario 9)**: Ambiguous timeouts mark submission `UNKNOWN` + dispute `REQUIRES_RECONCILIATION`. Before retrying, `dispute-worker` queries `DisputeProvider.GetDispute` to check whether the PSP already accepted the representment!
