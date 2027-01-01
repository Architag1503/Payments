# Milestone 8 — Deployment, Migration & Rollback Runbook

## 1. Deployment Sequence
1. Apply database migration `000019_disputes_chargebacks.up.sql` using `wallet_owner` (`WALLET_MIGRATION_DATABASE_URL`):
   `go run ./cmd/wallet -migrate`
2. Verify connectivity & schema version (`19`):
   `go run ./cmd/wallet -verify-db`
3. Deploy updated binaries/containers (`wallet`, `webhook`, `notification`, `gateway`) and reload Prometheus alert rules (`deploy/prometheus/alerts-dispute.yml`).

## 2. Backward Compatibility & Additive Guarantees
- Existing APIs, payment links, checkout sessions, routing, subscriptions, escrow workflows, and approvals remain unchanged when no dispute policies or dispute records exist.
- `approval_policies` CHECK constraint extension preserves all 9 existing operation types while adding 4 `dispute.*` types.
- `providers` adds 11 boolean columns defaulting to `false`, preserving fail-closed capability checks for unconfigured adapters.

## 3. Rollback Procedure
- Note: Any production dispute records or ledger postings already created cannot be destructively deleted from an immutable ledger (`entries` / `transactions`).
- To revert code to Milestone 7 without schema loss: redeploy previous M7 images (all M8 tables sit unused safely and new provider webhook dispute events will fail safely until handled).
- In non-production / pre-traffic environments only, schema rollback is supported via `000019_disputes_chargebacks.down.sql` (`migrate -path db/wallet/migrations -database ... down 1`).
