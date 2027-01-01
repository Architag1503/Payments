# Analytics Read-Model Reconciliation

Implemented in [reconciliation.go](file:///A:/GolangProjects/Payments/payments/internal/intelligence/reconciliation.go).

## 1. Reconciliation Philosophy
Analytics projections can lag or experience out-of-order edge cases or missing historical backfills. Paynest **never silently modifies authoritative ledger entries** to fix analytics; instead, `RunReconciliation` compares read models (`analytics_transaction_facts` and `analytics_daily_metrics`) against authoritative transactional tables on `s.store.Reports()` and records itemized discrepancies in `analytics_reconciliation_exceptions`.

## 2. Verification Checks Executed per Run
1. **`payments` (`status = 'SUCCEEDED'`)** vs `analytics_transaction_facts (fact_key = 'payment:<id>:merchant')`:
   Flags `missing_fact`, `currency_mismatch`, `amount_mismatch`, or `status_mismatch`.
2. **`payment_refunds` (`status = 'SUCCEEDED'`)** vs `analytics_transaction_facts (fact_key = 'refund:<id>:merchant')`:
   Flags `missing_fact` or `amount_mismatch`.
3. **`payout_instructions`** vs `analytics_transaction_facts (fact_key = 'payout:<id>:merchant')`:
   Asserts failed or reversed payouts never report as `completed` in analytics.
4. **Daily Rollup Consistency (`analytics_daily_metrics` vs `analytics_transaction_facts`)**:
   Verifies `sum(incoming_funds_minor)` and `sum(outgoing_funds_minor)` match raw completed fact sums per `(tenant_id, actor_role, currency)`, surfacing any `metric_drift`.

## 3. Exception Lifecycle & Repair Workflow
- Exceptions open with `status = 'OPEN'` and severity `low`/`medium`/`high`/`critical`, incrementing `paynest_analytics_reconciliation_exceptions_total`.
- Authorized operators trigger safe idempotent catch-up via `POST /v1/admin/analytics/backfill` and resolve audited exceptions via `POST /v1/admin/analytics/reconciliation/exceptions/{id}/resolve` (`ACKNOWLEDGED`, `RESOLVED`, `IGNORED`) storing actor & resolution notes.
