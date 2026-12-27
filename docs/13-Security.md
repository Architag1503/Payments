# 13 — Security

## Defense-in-Depth Controls
1. **Authentication (`cmd/auth`, `internal/platform/authn`)**:
   - Passwords hashed with Argon2id (`golang.org/x/crypto/argon2`).
   - Short-lived `EdDSA` (Ed25519) JWT access tokens signed by `auth` (`auth_ed25519.pem`), verified offline by `gateway`, `wallet`, `transfer`, and `webhook` using `auth_ed25519.pub.pem`.
   - Opaque rotating refresh tokens stored hashed in PostgreSQL; reuse of any rotated token revokes its entire token family (`TestRefreshReuse`).
2. **Service-to-Service mTLS (`internal/platform/mtls`)**:
   - `cmd/devca` generates a development CA (private key discarded immediately after signing) and per-service certificates (`gateway`, `wallet`, `auth`, `transfer`, `notification`, `ops`).
   - SAN-based authorization (`mtls.Allow(...)`) restricts internal routes: `auth:9082` only allows `notification`, `transfer:9083` (`approve`/`reject`) and `:9091`/`:9088` only allow `ops`, and `wallet:9081` gRPC verifies peer certificates (`gateway`, `transfer`).
3. **RBAC & Audit Logging**:
   - Transfer review endpoints verify both `ops` mTLS client cert AND the reviewer's signed-in JWT containing `"reviewer"` in `roles` (`auth.users.roles`, non-updatable by `auth_app`).
   - Approvals/rejections write immutable rows to `transfer.audit_log` (append-only `INSERT` only for `transfer_app`).
4. **Least-Privilege PostgreSQL Roles (`00-roles.sql`, `000009_append_only`)**:
   - Runtime `*_app` roles cannot alter schemas (`*_owner` only), cannot connect to other services' DBs, and cannot `UPDATE`/`DELETE` ledger `transactions`/`entries`, `transfer_steps`, or `risk_decisions`.
5. **Edge, Webhook & Container Hardening**:
   - Gateway enforces security headers (`nosniff`, `DENY`, CSP `default-src 'none'`, `HSTS`), CORS allowlists, `64 KiB` body limit, slowloris/read/write timeouts, and Redis rate limiting.
   - Outbound webhooks sign bodies with `HMAC-SHA256` + replay timestamp and defend against SSRF via custom `net.Dialer.Control` blocking loopback/private/link-local (`169.254.169.254`) post-DNS in production (`internal/webhook/client.go`).
   - Containers run Distroless `nonroot`, read-only rootfs, `cap_drop: [ALL]`, `no-new-privileges:true`.
6. **Vulnerability Scanning (`govulncheck`)**:
   - Verified `go tool govulncheck ./...` on Episode 21 (`c4f7eef`): flagged `GO-2026-7051` in `golang.org/x/net@v0.62.0` (fixed in `v0.64.0`); documented without deviating from pinned `go.mod` dependencies.
