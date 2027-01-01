# Event-Driven Analytics & Stream Processing

Implemented in [consumer.go](file:///A:/GolangProjects/Payments/payments/internal/intelligence/consumer.go) and [projection.go](file:///A:/GolangProjects/Payments/payments/internal/intelligence/projection.go).

## 1. JetStream Consumers
`StartConsumers` registers two durable pull consumers:
1. **`financial-intelligence-wallet`** on `WALLET` (`wallet.events.>`) with `DeliverAllPolicy`, `AckExplicitPolicy`, `AckWait = 30s`, `MaxDeliver = 5`.
2. **`financial-intelligence-transfer`** on `TRANSFER` (`transfer.events.>`) with identical durability policies.

## 2. Effectively-Once Financial Aggregation Guarantees
NATS JetStream provides at-least-once delivery. Paynest guarantees **effectively-once financial projection** through three defense layers inside a single PostgreSQL `READ COMMITTED` retrying transaction:
1. **Stream Event Dedup**: `INSERT INTO analytics_processed_events (source_stream, event_id, ...) ON CONFLICT DO NOTHING` atomically short-circuits redelivered events (`0` rows affected -> immediate ack without modifying facts or counters).
2. **Canonical Fact Uniqueness**: Every business perspective owns a deterministic `fact_key` (e.g., `payment:<id>:merchant`, `payment:<id>:customer`, `refund:<id>:merchant`, `wtransfer:<tx_id>:sender`, `saga_transfer:<id>:sender`). Even if both live consumer and backfill process the same record, `UNIQUE (fact_key)` + `FOR UPDATE` guarantees zero duplicate aggregation.
3. **Out-of-Order State Guards**: `shouldTransitionFact` permits forward transitions (`initiated|pending|authorized -> completed|failed|reversed`) and ignores late stale events (e.g., `PaymentCreated` arriving after `PaymentSucceeded`), decrementing `pending_count` atomically from the old bucket before crediting `completed_count` and volume in the settled bucket.

## 3. Backoff & Dead-Letter Handling
- Transient DB errors return NACK with quadratic backoff (`attempt^2` seconds capped at `30s`).
- Permanent decode errors (`ErrMalformedEvent`) or exhausted retries (`NumDelivered >= 5`) record `status = 'dead_letter'` in `analytics_processed_events`, increment `paynest_analytics_events_processed_total{status="dead_letter"}`, and `Term()` the message cleanly so healthy events never head-of-line block.
