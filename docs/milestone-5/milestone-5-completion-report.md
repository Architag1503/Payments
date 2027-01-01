# Milestone 5 Completion Report: Subscriptions & Recurring Billing

## 1. Executive Summary

Milestone 5 implemented a production-oriented **Subscription Management & Automated Recurring Billing Engine** natively inside Paynest's `cmd/wallet` service (`internal/subscription`, `internal/checkout/recurring.go`), integrated end-to-end with Milestone 3 payment settlement/webhooks, Milestone 4 smart routing & circuit breakers, double-entry ledger accounting, transactional outbox notifications (`cmd/notification`), gateway RBAC (`cmd/gateway`), Prometheus alerting, and Neon/Docker PostgreSQL migrations (`schema_version=16`).

No parallel payment processor, parallel ledger, or Milestone 2 frontend was introduced.

## 2. Verification Against Acceptance Criteria

| Requirement | Implementation Reference | Verification Status |
|---|---|---|
| Subscription plans & immutable price snapshots | [plans.go](file:///a:/GolangProjects/Payments/payments/internal/subscription/plans.go), `subscription_plans`, `subscription_prices` | **Verified** (unit, integration & Compose) |
| Formal subscription lifecycle state machine | [types.go](file:///a:/GolangProjects/Payments/payments/internal/subscription/types.go), [service.go](file:///a:/GolangProjects/Payments/payments/internal/subscription/service.go) | **Verified** |
| Calendar-aware billing intervals & deterministic anchors | [calendar.go](file:///a:/GolangProjects/Payments/payments/internal/subscription/calendar.go) (`ClampDay`, `PeriodAt`, `NextPeriodEnd`) | **Verified** (`TestCalendarBoundariesAndLeapYears`) |
| Durable multi-instance scheduler (`SKIP LOCKED`, leases, fencing) | [scheduler.go](file:///a:/GolangProjects/Payments/payments/internal/subscription/scheduler.go), `billing_jobs` | **Verified** (`-race` 8-worker concurrency & crash recovery) |
| Canonical billing-cycle identity & effectively-once execution | `CycleIdentity`, `billing_cycles`, `payments_cycle_active_or_succeeded_idx`, [recurring.go](file:///a:/GolangProjects/Payments/payments/internal/checkout/recurring.go) | **Verified** (Scenario C, D & stale-fence tests) |
| Immutable invoices, concurrency-safe numbering & tax interface | [invoice.go](file:///a:/GolangProjects/Payments/payments/internal/subscription/invoice.go), [tax.go](file:///a:/GolangProjects/Payments/payments/internal/subscription/tax.go), DB trigger + `42501` grants | **Verified** (`TestNeonIntegration` + Compose) |
| Explicit recurring authorization validation & secret rejection | `payment_authorizations`, `rejectRawCredentials`, mandate re-check | **Verified** |
| Smart routing & circuit breaker integration (`RequiresRecurring`) | [engine.go](file:///a:/GolangProjects/Payments/payments/internal/routing/engine.go), [sandbox.go](file:///a:/GolangProjects/Payments/payments/internal/provider/sandbox/sandbox.go) | **Verified** (`sandbox_c` excluded; safe failover `sandbox_a -> sandbox_b`) |
| Configurable retry/dunning & ambiguous outcome guard | [retry.go](file:///a:/GolangProjects/Payments/payments/internal/subscription/retry.go), [collector.go](file:///a:/GolangProjects/Payments/payments/internal/subscription/collector.go) | **Verified** (`ambiguous_timeout` held until webhook verification) |
| Cancellation, pause/resume & exact minor-unit proration | `CancelSubscription`, `Pause`/`Resume`, `ChangePlan`, [proration.go](file:///a:/GolangProjects/Payments/payments/internal/subscription/proration.go) | **Verified** (Scenario G, H & live Compose upgrade) |
| Local Docker PG 17 & Neon PostgreSQL (TLS 1.3) compatibility | Migrations `000015` & `000016`, `internal/neone2e` | **Verified** (`TestNeonIntegration` `59.896s` + `go test -p 1 ./...`) |
| Gateway RBAC, Prometheus metrics, alerts & OpenAPI | [gateway.go](file:///a:/GolangProjects/Payments/payments/internal/gateway/gateway.go), [alerts-billing.yml](file:///a:/GolangProjects/Payments/payments/deploy/prometheus/alerts-billing.yml), [openapi-milestone5.yaml](file:///a:/GolangProjects/Payments/payments/api/openapi-milestone5.yaml) | **Verified** (all 8 rules `health=ok` in Compose Prometheus) |

## 3. Commit History (`feature/milestone-5-subscriptions`)

- `e197472` — `docs: add subscription billing architecture`
- `725a20d` — `feat: extend provider capabilities and subscription billing schema`
- `b20d182` — `feat: implement subscription plans, calendar, durable scheduler, invoices, and dunning`
- `2ec3966` — `feat: wire subscription gateway routes, notifications, webhooks, and billing alerts`
- `75b1d3c` — `test: add recurring billing concurrency, recovery, and Neon E2E tests`
- Documentation suite completed cleanly in `docs/milestone-5/` (22 documents covering architecture, security, testing, scenarios, operations, and deployment).
