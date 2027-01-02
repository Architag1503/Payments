# Paynest — Database & Migration Audit (`docs/engineering-audit/database-migration-audit.md`)

**Audit Date:** 2027-01-02  
**Engine Targets Tested:** Local PostgreSQL 17 (`postgres:17-alpine`) & Live Neon PostgreSQL `18.7` (read-only verification)

## 1. Per-Service Schema & Migration Inventory

| Service DB | Up/Down Migrations | Verified `migrate` Cycle (`up -> down 1 -> up`) | Neon Live Version & State (`-verify-db`) |
|---|---|---|---|
| `auth` | `4` (`000001`–`000004`) | **Verified** on `postgres:17-alpine` (version `4`, clean) | `PostgreSQL 18.7`, `schema_version=4`, `dirty=false`, `ssl_in_use=true` (TLS 1.3), `role=auth_app`, `in_recovery=false` |
| `wallet` | `20` (`000001`–`000020`) | **Verified** on `postgres:17-alpine` (version `20`, clean) | `PostgreSQL 18.7`, `schema_version=20`, `dirty=false`, `ssl_in_use=true`, `role=wallet_app`, `in_recovery=false` |
| `transfer` | `5` (`000001`–`000005`) | **Verified** on `postgres:17-alpine` (version `5`, clean) | `PostgreSQL 18.7`, `schema_version=5`, `dirty=false`, `ssl_in_use=true`, `role=transfer_app`, `in_recovery=false` |
| `notification` | `1` (`000001`) | **Verified** on `postgres:17-alpine` (version `1`, clean) | `PostgreSQL 18.7`, `schema_version=1`, `dirty=false`, `ssl_in_use=true`, `role=notification_app`, `in_recovery=false` |
| `webhook` | `2` (`000001`–`000002`) | **Verified** on `postgres:17-alpine` (version `2`, clean) | `PostgreSQL 18.7`, `schema_version=2`, `dirty=false`, `ssl_in_use=true`, `role=webhook_app`, `in_recovery=false` |

All Neon checks executed read-only via `-verify-db` (`internal/platform/postgres`) plus temp CRUD smoke checks — no destructive migrations or schema mutations were run against the user's live Neon databases.

## 2. Role Separation & Immutability Controls

- **Least-Privilege Application Roles**: Runtime DSNs connect as `*_app` roles (DML only on application tables), while schema DDL runs strictly under `*_owner` via dedicated `-migrate` containers in `docker-compose.yml` and pre-install/pre-upgrade `Job` hooks in `deploy/helm/payments/templates/migrate-job.yaml`.
- **Append-Only Audit & Versioning Guards**: `routing_policy_versions`, `split_configuration_versions`, `approval_policy_versions`, and `dispute_evidence_versions` enforce append-only immutability on `wallet_app` (verified via `internal/neone2e/neon_e2e_test.go` assertions).
- **Neon Compatibility**: `internal/platform/postgres` derives direct/unpooled DSNs cleanly from `-pooler` Neon URLs for `WALLET_MIGRATION_DATABASE_URL` and advisory-lock connections (`MIN_CONNS=0`, `MAX_CONN_IDLE_TIME=5m`).

## 3. Schema Defect Discovered & Repaired

### `transaction_categories_transaction_ref_type_check` Mismatch (M8 <-> M9)
- **Location**: `db/wallet/migrations/000020_financial_intelligence.up.sql:134-138` vs `195-199` and `internal/intelligence/projection.go:770`.
- **Defect**: `analytics_transaction_facts.source_type` permits `'dispute'`, and `projection.go` emits `SourceType: "dispute"` on `walletevents.DisputeCreated`. However, `transaction_categories.transaction_ref_type` omitted `'dispute'` (allowing only `'dispute_adjustment'`). Every live `DisputeCreated` event therefore failed `transaction_categories` insertion with `SQLSTATE 23514`, causing JetStream retries and `dead_letter` alerts (`FinancialIntelligenceConsumerDeadLetters` fired live at `15:32:20`).
- **Non-Breaking Fix Applied**: Mapped `'dispute'` -> `'dispute_adjustment'` at the `transaction_categories` boundary (`normalizeCategoryRefType` in `internal/intelligence/categorization.go`) while preserving `source_type = 'dispute'` in `analytics_transaction_facts`. This preserves binary/schema compatibility with Neon (`wallet` `schema_version=20`) without running an unapproved schema migration on Neon. Added regression test `TestDisputeCreatedProjectionAndCategory` (`-race` PASS) and verified live JetStream projection drained cleanly (`6986` processed, `0` new dead letters).
- **Recommended Follow-up Migration (`Not fixed` intentionally on schema)**: When scheduling the next Neon schema migration window, add an additive migration `000021_transaction_categories_dispute.up.sql` adding `'dispute'` to the `transaction_categories` CHECK constraint.

## 4. `sqlc` Verification

- Pinned CI & regenerated all 5 generated packages (`authdb`, `notificationdb`, `transferdb`, `walletdb`, `webhookdb`) cleanly using `sqlc v1.31.1` (matching Go `1.26.12` + `GOTOOLCHAIN=local`; `v1.32.0` requires Go `>= 1.27.0`).
- Verified two consecutive `sqlc generate` runs produce exit code `0` (`git diff --exit-code` clean, zero drift) across all 5 databases.
