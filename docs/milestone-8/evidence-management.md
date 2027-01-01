# Milestone 8 — Evidence Management & Data Protection

## 1. Storage Reuse & Multi-Actor Access Control

Evidence files reuse Paynest's private S3-compatible object storage abstraction ([internal/platform/storage/storage.go](file:///A:/GolangProjects/Payments/payments/internal/platform/storage/storage.go)) under object prefix `disputes/{dispute_id}/{evidence_version_id}{ext}` inside the private `payment-assets` bucket.
- Large binary evidence bytes are NEVER stored in PostgreSQL (`dispute_evidence` and `dispute_evidence_versions` store metadata, storage key, MIME, byte length, and cryptographic `sha256`).
- Unlike Milestone 1's single-owner `payment_assets` endpoint, dispute evidence authorizes authenticated **merchant members** (active `merchant_memberships` with dispute read/upload rights for `dispute.merchant_id`) and internal **ops reviewers**, recording every upload, version replacement, presigned URL issuance, download, validation, deletion, and submission access in immutable `dispute_evidence_access_log`.

## 2. Content Validation, Security & Immutability

- **Strict Allowlist & Magic-Byte Sniffing**: Validates lowercase extensions against MIME types and `http.DetectContentType` signatures via `storage.ValidateAsset` (`application/pdf`, `image/png`, `image/jpeg`, `image/webp`, `text/plain`, `text/csv`, `application/json`). Rejects executables, scripts, HTML, SVGs, path traversal (`..`, `/`, `\`), and oversized files (`STORAGE_MAX_BYTES`, default 5 MiB).
- **Cryptographic Hash**: Every direct upload calculates SHA-256 server-side and verifies consistency on presigned upload completion.
- **Version History & Submission Immutability**: Updating a draft evidence item appends a new `dispute_evidence_versions` row (`version = N+1`). Once an evidence version is bound into a submitted `dispute_submission_packages` snapshot (`locked_at IS NOT NULL`), replacement/deletion of that submitted version is strictly rejected (`ErrEvidenceLocked`).
- **Malware Scanning Honesty**: `MalwareScanner` abstraction supports optional integration (`DISPUTE_CLAMAV_ADDR` when deployed in infrastructure). In deployments without a scanner sidecar, `scan_status` explicitly records `skipped_unavailable` rather than fabricating a clean AV scan result.
- **Credential Scrubbing**: Filenames, descriptions, and metadata are rejected (`ErrCredentialsRejected`) if PANs, CVVs, banking account/routing numbers, or secret keys appear.
