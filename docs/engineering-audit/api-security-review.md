# Paynest — API Security & Authorization Review (`docs/engineering-audit/api-security-review.md`)

**Audit Date:** 2027-01-02  
**Scope:** Authentication, JWT verification, RBAC (`merchant_memberships`), tenant isolation, gateway protections, internal mTLS, and live HTTP boundary testing.

## 1. Authentication & Service-to-Service Trust

| Control | Implementation Reviewed | Status | Verification Evidence |
|---|---|---|---|
| Password hashing | Argon2id in `internal/auth/password.go` | **Verified** | `internal/auth` (`-race` & `-short` PASS) |
| Access & refresh tokens | Ed25519 asymmetric JWTs (`internal/auth/tokens.go`, `internal/platform/authn`), short-lived access + revocable refresh tokens | **Verified** | Tested in `internal/auth`, `internal/gateway`, and live HTTP login/API calls |
| Service-to-service mTLS | Internal gRPC (`wallet:9081`) & internal listeners using devca/TLS certs (`internal/platform/mtls`) | **Verified** | `internal/platform/mtls` passes under Linux `-race` (`1.066s`). *(Host note: Windows Winsock loopback occasionally hit transient `WSAECONNABORTED` under high parallelism in earlier runs; Linux/container tests pass deterministically.)* |
| Gateway edge security | CSP (`default-src 'none'` for API, form-action `'self'` for hosted checkout), HSTS, `Referrer-Policy: no-referrer`, Redis token-bucket rate limits (`ratelimit.lua`) | **Verified** | `internal/gateway` (`76.8%` coverage, `-race` PASS) |

## 2. Multi-Tenant Authorization & RBAC Controls (M3–M9)

1. **Server-Side Identity & Non-Escalation**:
   - All authenticated handlers derive `Actor` strictly from verified JWT claims (`authn.UserID`, `authn.User`) and ignore untrusted client-supplied role/status/maker-count overrides.
   - `approval`, `dispute`, and `intelligence` explicitly reject service accounts (`IsServiceAccount`) from impersonating human approvers or reviewers (`internal/approval/service.go`, `internal/dispute/rbac.go`, `internal/intelligence/rbac.go`).
   - `UpsertMembership` prevents non-admin users from granting themselves `approval.request.approve`, `approval.request.reject`, or `approval.admin.override` (`internal/approval/rbac.go:81`).
2. **Live `merchant_memberships` Revocation**:
   - `approval`, `dispute`, and `intelligence` check active `merchant_memberships` rows inside the database transaction rather than relying on stale JWT role claims; revoking a member blocks access immediately (`TestRevokedMemberAndSuspendedMerchantAndDelegation` & `internal/intelligence` tests).
3. **Maker-Checker & Cross-Tenant Isolation**:
   - `RoleMerchantOwner`, `RoleFinanceMaker`, `RolePlatformAdmin`, and `RoleReadOnlyAuditor` exclude `PermRequestApprove` by default (`internal/approval/state.go:180`).
   - Initiating makers who also hold approval roles (e.g. `RoleFinanceManager`) hit `422 maker_checker_violation` on self-approval.
   - Live HTTP verification via `http://localhost:8080`:
     - Non-admin merchant calling `GET /v1/providers` returned **`403`**.
     - `merchant_owner` attempting to self-approve own gated refund (`POST /v1/approval-requests/{id}/approve`) returned **`403`**.
     - Cross-tenant outsider GET/approve tested in `TestApprovalHTTPHandlersAndMakerCheckerIsolation` returned **`403`**.
     - `.exe` multipart upload to `POST /v1/disputes/{id}/evidence` rejected with **`422`**.
     - Download responses checked for `X-Content-Type-Options: nosniff`, `Cache-Control: private, no-store`, and sanitized `Content-Disposition` (`TestHTTPHandlersAndEvidenceDownload`).

## 4. Open API Security Findings (`Not fixed`)

1. **Inconsistent Tenant Delegation on M3–M6 Originating Endpoints (`Medium`)**: M3 (`checkout/refund.go`) and M6 (`escrow/service.go`) enforce strict owner equality (`MerchantID == callerID || isAdmin`) rather than querying M7's `merchant_memberships`. Consequently, a team user with `finance_maker` role cannot trigger `POST /v1/escrows/{id}/release` via HTTP (only the merchant owner or ops admin can initiate it; makers can submit `POST /v1/approval-requests` directly).
2. **Dev Fallback Cryptographic Keys in `APP_ENV=production` (`High`)**: Omitting `WALLET_APPROVAL_HMAC_KEY` or `WALLET_CHECKOUT_CSRF_KEY` does not fail closed at boot (`cmd/wallet/config.go`); see `security-vulnerability-report.md` and `production-readiness-checklist.md`.
3. **Gateway Rate Limiter Fail-Open Policy (`Informational / Intentional`)**: `internal/gateway/ratelimit.go:64` allows requests through if Redis is unavailable to prioritize API uptime over strict quota enforcement.
