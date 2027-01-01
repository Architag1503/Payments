# Milestone 9 — Repository Audit & Financial Intelligence Architecture

## 1. Phase A Audit Summary (Milestones 1–8)
An exhaustive inspection of the repository prior to coding established the following facts:

1. **Authoritative Ledger & Database Ownership**:
   - `wallet` DB owns `accounts`, `transactions`, `entries`, `holds`, `fx_quotes`, `outbox`, `idempotency_keys`, `payment_links`, `checkout_sessions`, `payments`, `payment_refunds`, `subscriptions`, `invoices`, `billing_cycles`, `escrow_arrangements`, `escrow_releases`, `payout_instructions`, `disputes`, `dispute_financial_adjustments`, and `merchant_memberships`.
   - `wallet.Store` already enforces connection isolation via `s.reports` (`WALLET_DB_REPORT_CONNS` bulkhead pool) in [store.go](file:///A:/GolangProjects/Payments/payments/internal/wallet/store.go).
2. **Existing Analytics Endpoints Preserved**:
   - `GET /v1/analytics/payments` ([checkout/reporting.go](file:///A:/GolangProjects/Payments/payments/internal/checkout/reporting.go)) and `GET /v1/routing/analytics` ([gateway.go](file:///A:/GolangProjects/Payments/payments/internal/gateway/gateway.go)) were already active and left untouched.
   - All existing endpoints follow `/v1/...` gateway conventions; Milestone 9 mounts `/v1/analytics/*`, `/v1/categories*`, `/v1/transactions/{id}/category`, `/v1/categorization/*`, `/v1/budgets*`, `/v1/savings-goals*`, and `/v1/admin/analytics/*` without colliding with `GET /v1/analytics/payments`.
3. **Identified Missing Event Gap (Resolved Cleanly)**:
   - Checkout payment refunds in [checkout/refund.go](file:///A:/GolangProjects/Payments/payments/internal/checkout/refund.go) committed `payment_refunds` and `audit_log` without emitting an outbox domain event. Added versioned `walletevents.PaymentRefunded` (`wallet.payment.refunded.v1`) inside both wallet and provider refund commit transactions so analytics projections and budget refund offsets stay real-time without polling.
4. **Dual Transfer Paths**:
   - Direct wallet transfers emit `wallet.transfer.completed.v1` on `WALLET`; saga transfers routed through `cmd/transfer` use wallet holds + emit `transfer.completed.v1` / `transfer.failed.v1` / `transfer.review_required.v1` on `TRANSFER` without emitting `wallet.transfer.completed.v1`. Consuming both `WALLET` and `TRANSFER` with distinct canonical `fact_key` namespaces (`wtransfer:` vs `saga_transfer:`) eliminates both blind spots and double counting.

## 2. System Topology & Service Boundaries

```mermaid
flowchart LR
    GW["API Gateway (/v1/analytics, /categories, /budgets, /savings-goals)"] -->|"JWT + Rate Limit"| WAPI["Wallet Service (internal/intelligence)"]
    WAPI -->|"Read Queries (Bulkhead)"| RDB[("Neon / PG Reports Pool\nanalytics_* read models")]
    WAPI -->|"Budget / Goal / Override Tx"| PDB[("Neon / PG Primary Pool")]
    PDB -->|"Transactional Outbox"| OB["Outbox Relay"]
    OB -->|"WALLET stream"| JS["NATS JetStream\n(WALLET + TRANSFER)"]
    JS -->|"Durable Pull Consumers"| CONS["intelligence.StartConsumers"]
    CONS -->|"Idempotent Project + Categorize + Budget Check"| PDB
    OB -->|"BudgetThresholdReached & SavingsGoalCompleted"| NOTIF["Notification Service"]
    OB -->|"Webhook Events"| WH["Webhook Service"]
```

## 3. Data & Trust Boundaries
- **Ledger Mutability Guarantee**: `analytics_transaction_facts`, `analytics_daily_metrics`, `analytics_monthly_metrics`, and `analytics_category_spending` are strictly derived read models. Analytics queries and backfill workers NEVER execute `INSERT`/`UPDATE`/`DELETE` on `transactions`, `entries`, or `accounts` (except real explicit `wallet_transfer` savings goal contributions delegated to `wallet.Service.Transfer`).
- **Tenant Isolation**: Authenticated callers have identity derived solely from Ed25519 JWT claims (`authn.UserFromContext`). Cross-tenant `?tenant_id=` access is denied (`403`) unless backed by an active `merchant_memberships` row or `admin`/`reviewer` platform role.
- **Read-Pool Isolation**: Heavy analytics aggregations (`overview`, `cash-flow`, `trends`, `comparison`, `export`, backfill source scans, reconciliation scans) execute strictly on `s.store.Reports()` (`WALLET_DB_REPORT_CONNS`).
