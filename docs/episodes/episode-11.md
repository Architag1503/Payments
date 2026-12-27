# Episode 11 — NATS JetStream and Transactional Outbox

1. **What was implemented**: Added `000004_outbox` migration, `internal/platform/events`, `internal/platform/natsx`, `internal/platform/outbox/relay.go` (polling outbox relay with JetStream `Nats-Msg-Id` deduplication), `internal/wallet/events.go` & `walletevents`, transactional event publishing on deposits/transfers, and `cmd/eventlog` durable consumer CLI.
2. **Why the feature is required**: Guarantees at-least-once event delivery without dual-write inconsistencies between PostgreSQL commits and NATS publishing.
3. **Architecture & design decisions**: Events are inserted into `outbox` inside the same PostgreSQL transaction as ledger `entries`. `outbox.Relay` polls unpublished rows and publishes with `jetstream.WithMsgID(event_id)` so crashes before marking `published_at` are deduplicated cleanly by JetStream.
4. **Important files**:
   - `db/wallet/migrations/000004_outbox.up.sql` & `db/wallet/queries/outbox.sql`
   - `internal/platform/{events/events,natsx/natsx,outbox/relay}.go` & `relay_test.go`
   - `internal/wallet/{events,events_test}.go`, `walletevents/events.go`, `cmd/eventlog/main.go`
5. **Important Go concepts**: `jetstream.JetStream`, `jetstream.StreamConfig` duplicate window, `jetstream.MsgIDHeader`, durable consumer `Ack`/`Term` handling.
6. **Commands executed**:
   - `git merge --ff-only origin/ep11`, `go mod download`, `make migrate-up` (wallet v4), `go vet ./...`, `make test REDIS_TEST_URL="redis://localhost:6380/1" TESTFLAGS="-v"`
7. **Tests performed**: `TestRelay` (verifies batch publishing and JetStream deduplication after resetting `published_at = NULL`) and `TestEventsCommitWithTheMoney` passed against Postgres + NATS JetStream.
8. **Common errors & solutions**: None; JetStream (`nats:2.11-alpine -js`) accepted stream creation and deduplication immediately.
9. **Relevant interview questions**: Why is the transactional outbox pattern safer than publishing to NATS right after `tx.Commit()`? How does `Nats-Msg-Id` prevent duplicate events on relay crashes?
10. **Git commit hash**: `7cb8a1e` (`7cb8a1ed406a82c01161a232e4fad078f2d26c54`)
