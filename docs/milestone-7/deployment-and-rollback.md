# Milestone 7 — Deployment & Rollback Guide

## 1. Safe Migration & Rollout Sequence

1. **Database Migration (`wallet_owner`)**:
   - Apply [000018_approval_workflow.up.sql](file:///A:/GolangProjects/Payments/payments/db/wallet/migrations/000018_approval_workflow.up.sql):
     ```powershell
     go run ./cmd/wallet -migrate
     ```
   - All new tables (`merchant_controls`, `merchant_memberships`, `payment_refunds`, `approval_*`) and nullable FK `payout_instructions.approval_request_id` are additive and 100% online-safe with zero locking of historical `entries`/`transactions`/`escrow_arrangements` rows.
2. **Database Verification (`wallet_app`)**:
   ```powershell
   go run ./cmd/wallet -verify-db
   ```
3. **Rolling Service Upgrade**:
   - Set `WALLET_APPROVAL_HMAC_KEY` in production Secrets Manager / K8s Secret.
   - Deploy updated `cmd/wallet` replicas (backward-compatible API + background leader-elected `approval-worker`).
   - Deploy updated `cmd/gateway`, `cmd/notification`, and `cmd/webhook` pods.
4. **Prometheus Rule Reload**:
   - Deploy [alerts-approval.yml](file:///A:/GolangProjects/Payments/payments/deploy/prometheus/alerts-approval.yml) alongside updated `prometheus.yml`.

## 2. Rollback Procedure

- **Application Rollback**: Re-deploy previous Milestone 6 binaries if needed while zero open `approval_execution_records` depend on new adapters (new tables are isolated from M1–M6 queries when ignored by M6 code).
- **Schema Rollback (only before production approval records exist or after archiving)**:
  - Apply [000018_approval_workflow.down.sql](file:///A:/GolangProjects/Payments/payments/db/wallet/migrations/000018_approval_workflow.down.sql) cleanly (`DROP TABLE IF EXISTS ...`) after ensuring no pending `NOT_STARTED` payouts or unrefunded `payment_refunds` remain unresolved in `refund_liability`.
