# Milestone 8 — Security, Access Control & Data Protection (`internal/dispute/rbac.go`, `evidence.go`)

## 1. Access Control & Tenant Isolation
- **Identity Derivation**: Acting user identity (`ActorFromUser`) comes solely from verified server-side EdDSA JWT claims (`authn.UserFromContext`). Client-supplied `merchant_id` is verified against the transaction resolved inside PostgreSQL (`ErrCrossTenantDenied` on mismatch).
- **Live Membership Enforcement**: `authorizeMerchantScopeTx` checks `merchant_memberships` (`status == 'active'`) on every read/mutation; revoked members lose access instantaneously.
- **Role Restrictions**: `read_only_auditor` is restricted strictly to `scopeRead`; service accounts cannot trigger interactive user dispute mutations; `internal_only` notes are filtered from merchant and customer detail responses.

## 2. Evidence Storage & Content Security
- **Private Storage Outside Postgres**: Files are written to private object storage (`STORAGE_BUCKET`, prefix `disputes/{dispute_id}/{version_id}{ext}`). Access URLs are short-lived signed URLs (`PresignGet` with `STORAGE_URL_TTL`, default `5m`).
- **Magic-Byte & Executable Rejection**: `validateEvidenceFile` verifies actual binary magic bytes (`%PDF-`, PNG, JPEG, WEBP) and text/JSON/CSV payloads, blocking PE `MZ`, `ELF`, Mach-O, shebang scripts, and active `<script`/`<svg`/`<html` payloads.
- **Cryptographic Digests & Immutability**: Every upload computes SHA-256 and checks client-supplied `expected_sha256` if provided. Submitted evidence (`locked = true`) cannot be replaced or soft-deleted.
- **Malware Scanning Honesty**: When `DISPUTE_CLAMAV_ADDR` is configured, `ClamAVScanner` streams bytes to `clamd` (`zINSTREAM`). When unconfigured, `UnavailableScanner` honestly records `malware_scan_status = 'skipped_unavailable'` rather than claiming files were virus-scanned.
- **Raw Credential Filtering**: `ValidateNoSensitiveCardData` rejects 12–19 digit raw PAN patterns and `cvv`/`pan`/`iban`/`sk_live` secret keys from descriptions, notes, and evidence metadata (`ErrCredentialsRejected`).

## 3. Compliance Boundaries (Non-Automated Requirements)
Technical controls here enforce tenant isolation, audit logging, and data minimization; formal PCI DSS attestation, regional evidence retention/erasure legal hold periods, card-network representment agreements, and privacy notices require legal and QSA sign-off prior to live production rollout.
