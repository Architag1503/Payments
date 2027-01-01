# Paynest Milestone 9 — Financial Intelligence Overview

## 1. Executive Summary
Milestone 9 delivers Paynest's production-grade **Financial Intelligence, Spending Categorization, Budget Management & Savings Goals** subsystem inside [internal/intelligence](file:///A:/GolangProjects/Payments/payments/internal/intelligence/types.go), hosted within the existing `wallet` microservice ([cmd/wallet/main.go](file:///A:/GolangProjects/Payments/payments/cmd/wallet/main.go)) and exposed through the existing API gateway ([internal/gateway/gateway.go](file:///A:/GolangProjects/Payments/payments/internal/gateway/gateway.go)).

Rather than scanning or mutating the authoritative double-entry ledger on every dashboard request, Milestone 9 introduces **event-driven analytics read models** synchronized idempotently from both the `WALLET` and `TRANSFER` NATS JetStream streams alongside the `reports` connection pool (`WALLET_DB_REPORT_CONNS`).

## 2. Core Principles & Prerequisites Verified (M1–M8)
- **Zero Parallel Ledger**: Authoritative balances, entries, holds, checkout settlements, refunds, escrow releases, payouts, and dispute adjustments remain single-source-of-truth in PostgreSQL schema `wallet` (M1–M8).
- **6-Service Architecture Preserved**: Uses `wallet`, `transfer`, `gateway`, `auth`, `notification`, and `webhook` without extra microservices or brokers.
- **Deferred Frontend**: Next.js frontend (Milestone 2) remains deferred cleanly until Milestones 1–9 are complete.
- **Multi-Currency Precision**: Exact integer minor units (`int64`) and deterministic `math/big` FX rates (`fx.Convert`) ensure distinct currencies are never summed directly without explicit point-in-time valuation snapshots.
- **Additive Schema**: Migration [000020_financial_intelligence.up.sql](file:///A:/GolangProjects/Payments/payments/db/wallet/migrations/000020_financial_intelligence.up.sql) adds 20 tables and least-privilege `wallet_app` grants cleanly compatible with local Docker PostgreSQL 17 and Neon PostgreSQL 18.7.

## 3. Documentation Index (`docs/milestone-9/`)
| # | Document | Focus |
|---|---|---|
| 1 | [README.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-9/README.md) | Overview & navigation |
| 2 | [architecture.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-9/architecture.md) | Audit findings, topology, stream boundaries |
| 3 | [financial-metric-definitions.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-9/financial-metric-definitions.md) | Exact formulas & status rules |
| 4 | [analytics-data-model.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-9/analytics-data-model.md) | Migration `000020` ERD & index rationale |
| 5 | [event-processing.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-9/event-processing.md) | JetStream consumers, dedup, out-of-order safety |
| 6 | [event-contracts.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-9/event-contracts.md) | Consumed & emitted `.v1` NATS envelopes |
| 7 | [historical-backfill.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-9/historical-backfill.md) | Resumable cursor backfill & dry-run |
| 8 | [reconciliation.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-9/reconciliation.md) | Read-model vs ledger discrepancy verification |
| 9 | [transaction-categorization.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-9/transaction-categorization.md) | 19 default categories, 5-tier precedence & overrides |
| 10 | [budget-management.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-9/budget-management.md) | Budgets, refund offsets & deduplicated alerts |
| 11 | [savings-goals.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-9/savings-goals.md) | Tracking vs real ledger wallet transfer goals |
| 12 | [multi-currency-analytics.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-9/multi-currency-analytics.md) | Currency isolation & point-in-time FX rates |
| 13 | [api-reference.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-9/api-reference.md) | Complete REST API & OpenAPI reference |
| 14 | [security-and-privacy.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-9/security-and-privacy.md) | Tenant isolation, RBAC, CSV/PAN hygiene |
| 15 | [observability.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-9/observability.md) | Prometheus metrics, Grafana & alerts |
| 16 | [performance-testing.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-9/performance-testing.md) | Indexed queries, bulkhead pool & k6 harness |
| 17 | [failure-recovery.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-9/failure-recovery.md) | Crash, duplicate, out-of-order & race handling |
| 18 | [configuration.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-9/configuration.md) | Env vars, Helm values & manual production decisions |
| 19 | [deployment.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-9/deployment.md) | Zero-downtime local & Neon rollout/rollback |
| 20 | [troubleshooting.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-9/troubleshooting.md) | Dead letters, consumer lag & recon diagnostics |
| 21 | [acceptance-tests.md](file:///A:/GolangProjects/Payments/payments/docs/milestone-9/acceptance-tests.md) | Complete unit, integration & E2E verification evidence |
