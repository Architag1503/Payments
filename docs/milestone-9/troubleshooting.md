# Financial Intelligence Troubleshooting Runbook

## 1. Dead-Letter Events (`paynest_analytics_events_processed_total{status="dead_letter"} > 0`)
- Inspect failing rows directly in read pool:
  `SELECT source_stream, event_id, event_type, error_message, processed_at FROM analytics_processed_events WHERE status = 'dead_letter' ORDER BY processed_at DESC LIMIT 50;`
- Root cause is typically a malformed/unknown event schema (`ErrMalformedEvent`) or exhausted transient retries (`NumDelivered >= 5`). Once fixed, clear the dead-letter row or trigger historical backfill (`POST /v1/admin/analytics/backfill`) for the missed source stream (`payments`, `payment_refunds`, `payouts`, etc.) and run `POST /v1/admin/analytics/reconcile`.

## 2. High Consumer Lag (`paynest_analytics_consumer_lag_seconds > 60`)
- Check PostgreSQL lock/IO health and NATS consumer info (`financial-intelligence-wallet`, `financial-intelligence-transfer`).
- Verify `wallet` is connected to NATS (`connected to nats` log) and JetStream streams `WALLET` / `TRANSFER` exist. Note `transfer` stream may start slightly after `wallet` during cold boot; if only `wallet` attached initially, restart `wallet` once `transfer` stream is ready or run backfill for `transfers_entries`.

## 3. Reconciliation Exceptions (`analytics_reconciliation_exceptions`)
- Query open items: `GET /v1/admin/analytics/reconciliation/exceptions?status=OPEN`.
- For `missing_fact`, run non-destructive catch-up backfill (`POST /v1/admin/analytics/backfill`) for the specific `tenant_id` and stream, re-run `POST /v1/admin/analytics/reconcile`, and mark the exception `RESOLVED` via `POST /v1/admin/analytics/reconciliation/exceptions/{id}/resolve`.
- For `amount_mismatch` or `metric_drift`, inspect both `analytics_transaction_facts` and authoritative `payments`/`entries` before manual remediation; never mutate ledger `entries`.

## 4. Savings Goal Contribution Conflicts (`409 Conflict` / `422`)
- HTTP `422 idempotency_key_reused` indicates reuse of the same `Idempotency-Key` with a changed JSON request body on `/v1/budgets`, `/v1/savings-goals`, or `/contributions`. Issue a fresh UUID `Idempotency-Key` for distinct contributions.
- `422 linked_wallet_required` means `wallet_transfer` mode requires both `goal.linked_wallet_id` and a matching-currency `source_wallet_id`.
