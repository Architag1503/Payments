# 07 — Event-Driven Architecture

## Transactional Outbox (`internal/platform/outbox`)
Services never publish to NATS inside an HTTP/gRPC handler directly (which risks split-brain if DB commits and NATS fails, or vice versa). Instead:
1. Inside the same PostgreSQL transaction (`pgx.Tx`) that modifies business tables (`entries`, `holds`, `transfers`), the service inserts a row into `outbox (event_id, subject, payload, trace_context)`.
2. A background `outbox.Relay` polls unpublished rows (`WHERE published_at IS NULL ORDER BY id LIMIT batch_size`), injects stored OpenTelemetry `trace_context` into NATS message headers (`natsx` carrier), publishes with `jetstream.WithMsgID(event_id)` for server-side deduplication, and marks `published_at = now()`.
3. On crash after publish but before `published_at` update, JetStream's deduplication window ignores duplicates cleanly (verified by `TestRelay`).

## NATS JetStream Streams & Consumers
- **`WALLET` stream** (`wallet.events.>`): `wallet.events.deposited.v1`, `wallet.events.transferred.v1`, `wallet.events.converted.v1`, `wallet.events.held.v1`, `wallet.events.captured.v1`, `wallet.events.released.v1`.
- **`TRANSFER` stream** (`transfer.events.>`): `transfer.events.completed.v1`, `transfer.events.failed.v1`, `transfer.events.reversed.v1`, `transfer.events.review_requested.v1`.
- **`notification` service**: Creates durable consumers on both `WALLET` and `TRANSFER`. Records `event_id` inside its `notifications` table within a DB transaction around email processing, retries transient SMTP errors with exponential backoff (`MaxDeliver=5`), and parks permanent errors (e.g., `550`) or exhausted retries into `dead_letters` (replayable via `-replay-dead-letters`).
- **`webhook` service**: Consumes `TRANSFER` events, fans out matching rows into `deliveries`, and runs a polling delivery worker with backoff retries (`5s`, `1m`, ...).
