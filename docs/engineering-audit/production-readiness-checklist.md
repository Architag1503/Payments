# Paynest — Production Readiness Checklist (`docs/engineering-audit/production-readiness-checklist.md`)

**Audit Date:** 2027-01-02  
**Target State:** Post-Milestone 9 backend readiness prior to branch merging or production cutover.

## 1. Readiness Scorecard

| Category | Item | Status | Notes / Action Required Before Production |
|---|---|---|---|
| **Build & Dependencies** | Patched Go `1.26.12` & `x/net v0.64.0`, 0 `govulncheck` findings | **Verified** | Consistent across `go.mod`, CI, and `Dockerfile`. |
| **Static Analysis & Codegen** | `go vet`, `staticcheck`, `gofmt` (LF), `buf lint`, `sqlc v1.31.1` determinism | **Verified** | Re-run `buf breaking` in GitHub Actions Linux runner on PR push. |
| **Concurrency & Resilience** | Atomic Redis circuit-breaker Lua/epoch coordination (`50x -race`) | **Verified** | Fail-closed when Redis unavailable during distributed `OPEN`/`HALF_OPEN`. |
| **Financial Integrity** | Single double-entry ledger, 17+ continuous reconciliation invariants, idempotency | **Verified** | Live `reconciliation_discrepancies 0` after E2E + k6 traffic. |
| **Observability** | 6 Prometheus rule groups (43 rules), live alerts & 2 Grafana dashboards | **Verified** | Ensure Kubernetes Prometheus/Alertmanager scrapes `PodMonitor`/`ServiceMonitor` & alert routes are configured. |
| **Load & Latency** | k6 `transfers.js` (`p95 59ms`) & `intelligence.js` (`p95 <= 33.4ms`) | **Verified** | Both automated in `.github/workflows/ci.yml`. |
| **Secret Management (Blocker)** | Require external secret injection for `WALLET_APPROVAL_HMAC_KEY` & `WALLET_CHECKOUT_CSRF_KEY` and fail closed in `APP_ENV=production` | **Not fixed** (Blocker) | `internal/approval/service.go` currently uses a hardcoded dev HMAC fallback when unset; wire Kubernetes Secrets & enforce non-empty in `cmd/wallet/config.go` (`APP_ENV=production`). |
| **Object Storage & Malware Scan** | S3/Tigris env configuration & ClamAV sidecar for `/v1/assets` & `/v1/disputes/{id}/evidence` | **Partially fixed** | Fails closed cleanly without S3 (`422 evidence_storage_unavailable`); wire `AWS_ENDPOINT_URL_S3` / Secrets and optional `DISPUTE_CLAMAV_ADDR` in staging/prod overlays. |
| **Tenancy Harmonization** | Align M3–M6 originator RBAC (`checkout`, `escrow`) with M7 `merchant_memberships` | **Not fixed** | Decide whether delegated team roles (`finance_maker`) should initiate M3–M6 HTTP endpoints directly rather than owner-only tokens. |
| **Additive Schema v21 (Neon + Local)** | Add `'dispute'` natively to `transaction_categories.transaction_ref_type` | **Not fixed** (App workaround active) | App normalization handles `DisputeCreated` cleanly on v20; schedule additive v21 migration for next coordinated Neon window. |
| **Repository Module Rename** | Rename `github.com/fiston-user/payments` -> `github.com/Architag1503/Payments` | **Blocked on approval** | Awaiting maintainer authorization before mass import refactoring. |
| **Branch Merge & Neon/Prod Deploy** | Merging PRs / running Neon migrations / production deployment | **Blocked on approval** | Preserved unmerged pending explicit maintainer review & sign-off. |
