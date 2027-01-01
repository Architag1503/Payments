# Failure Scenarios & Recovery Runbook

Milestone 9 preserves financial correctness across every asynchronous, concurrency, and failure mode:

| Scenario | Protection Mechanism | Recovery Path |
|---|---|---|
| Duplicate NATS delivery | `analytics_processed_events` PK `(source_stream, event_id)` + `fact_key` unique constraint | Redeliveries short-circuit cleanly with zero counter inflation |
| Event processed twice concurrently / event + backfill race | `SELECT ... FOR UPDATE` on `fact_key` inside `projectFactsFromSpecs` + `UNIQUE (fact_key)` | Second writer sees existing fact and skips |
| Out-of-order `payment.created` after `payment.succeeded` | `shouldTransitionFact` rejects `completed -> pending` backward transition | Stale pending event is recorded and ignored cleanly |
| Worker crashes mid-backfill | Keyset cursor `(created_at, id)` committed after each bounded batch in `analytics_backfill_jobs` | `POST /v1/admin/analytics/backfill/{id}/resume` resumes cleanly |
| Notification service or email down during budget alert | `budget_alert_history` & `outbox` commit in one tx; payment & projection never block on SMTP | `outbox` relay retries to NATS; `notification` retries/dead-letters cleanly |
| Refund reduces net spend below alert threshold then spend rises again | `UNIQUE (budget_period_id, threshold_pct)` prevents notification spam | Net spend adjusts downward cleanly without duplicate period alerts |
| Duplicate concurrent savings contributions | `idempotency.Store` + `UNIQUE (goal_id, idempotency_key)` + `LockSavingsGoal` | Exact replay returns `200`; differing amount returns `409 Conflict` |
| Missing/unconvertible historical FX pair | `analytics_fx_rates` lookup + explicit `missing_currencies` + `complete: false` | Never silently mixes distinct currencies or invents rates |
| Unexplained analytics vs ledger drift | `RunReconciliation` logs itemized `analytics_reconciliation_exceptions` without altering ledger | Trigger targeted backfill (`dry_run` then live) + resolve exception auditably |
