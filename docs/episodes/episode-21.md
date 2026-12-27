# Episode 21 — Security Hardening

1. **What was implemented**: Added `internal/platform/mtls` & `cmd/devca` (CA + per-service TLS certs & SAN-based `mtls.Allow` middleware), `deploy/postgres/00-roles.sql` & `01-create-databases.sql` (least-privilege `*_owner` and `*_app` DB roles), `000009_append_only` (`REVOKE UPDATE, DELETE` on ledger tables), `000003_roles` (reviewer role on `auth.users`), `000005_audit_log` & `internal/platform/audit`, reviewer JWT identity on `/internal/transfers/{id}/approve|reject`, and `govulncheck` in CI.
2. **Why the feature is required**: Hardens east-west internal traffic with mTLS + caller identity checks, prevents stolen app DB credentials from mutating ledgers/audit logs, and ensures manual review attribution comes from signed JWTs.
3. **Architecture & design decisions**:
   - Each service runs internal routes on a dedicated mTLS listener (`auth:9082`, `transfer:9083`, `wallet:9091`, `gateway:9088`) plus mTLS on `wallet:9081` gRPC (`certs.Client("wallet")`).
   - `TestRuntimeRole` proves `wallet_app` fails with SQLSTATE `42501` (`insufficient_privilege`) on `UPDATE`, `DELETE`, `SET session_replication_role = replica`, and `CREATE TABLE`.
4. **Important files**:
   - `internal/platform/mtls/{mtls,authz,mtls_test}.go`, `devca/devca.go`, `cmd/devca/main.go`
   - `internal/platform/audit/audit.go`, `deploy/postgres/00-roles.sql`, `internal/wallet/role_test.go`
   - `db/wallet/migrations/000009_append_only.up.sql`, `db/auth/migrations/000003_roles.up.sql`, `db/transfer/migrations/000005_audit_log.up.sql`
5. **Important Go concepts**: `crypto/tls.Config` (`VerifyPeerCertificate` / `RequireAndVerifyClientCert`), `x509` SAN DNS matching, `govulncheck`.
6. **Commands executed**:
   - `git merge --ff-only origin/ep21`, `go mod download`, applied `00-roles.sql` and object ownership/grants on `payments-postgres`, migrated `wallet` (v9), `auth` (v3), `transfer` (v5) as `*_owner` roles, `make certs`, `go vet ./...`, `go tool govulncheck ./...`, `make test`, `go test -race -count=1 -v ./internal/platform/mtls/... ./internal/wallet/... ./internal/transfer/...`
7. **Tests performed**: `TestAllow` (mTLS authz), `TestRuntimeRole`, `TestReviewAudited`, and all unit/integration tests passed. `govulncheck` reported `GO-2026-7051` in `golang.org/x/net@v0.62.0` (fixed in `v0.64.0`), recorded accurately without unrequested dependency upgrades.
8. **Common errors & solutions**: Pre-existing `payments-postgres` DB objects created in earlier episodes were owned by `payments`; altered DB/schema/table/sequence/view/type/function ownership to `*_owner` roles before running `*_owner` migrations.
9. **Relevant interview questions**: Why combine mTLS service identity with user JWT verification for reviewer approvals? How does least-privilege DB role separation complement append-only triggers?
10. **Git commit hash**: `c4f7eef` (`c4f7eef740f2b21ff74d87cabcc0876670019ee4`)
