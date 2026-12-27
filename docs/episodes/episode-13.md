# Episode 13 — Notification Service

1. **What was implemented**: Built the `notification` microservice (`cmd/notification`, `db/notification/migrations/000001_notifications`), added `mailpit` (`:1025` SMTP, `:8025` Web/API) to `docker-compose.yml`, added internal user email lookup on `auth`, and implemented idempotent consumer handling, backoff retries (`MaxDeliver=5`), PostgreSQL `dead_letters`, and `-replay-dead-letters` recovery.
2. **Why the feature is required**: Decouples customer email alerts from critical-path transfers while ensuring duplicate NATS redeliveries never spam users and unrecoverable failures are captured for inspection/replay rather than blocking consumers.
3. **Architecture & design decisions**:
   - Records `event_id` in `notifications` inside a DB transaction; if `SMTP.Send` fails, the transaction rolls back so retries can reprocess it.
   - Distinguishes permanent errors (e.g. `550 no such mailbox` via `notification.Permanent`) to dead-letter immediately vs transient errors retried up to `5` deliveries via `msg.NakWithDelay`.
4. **Important files**:
   - `cmd/notification/{main,config}.go`, `db/notification/migrations/000001_notifications.up.sql`
   - `internal/notification/{consume,notifier,sender,store,message,users,notifier_test}.go`
5. **Important Go concepts**: Sentinel/wrapped error classification (`errors.As` for `Permanent`), `net/smtp` client, durable JetStream pull/consume loop.
6. **Commands executed**:
   - `git merge --ff-only origin/ep13`, `docker compose up -d --wait` (Mailpit), created `notification` DB, `make SERVICE=notification migrate-up`, `go vet ./...`, `make test REDIS_TEST_URL="redis://localhost:6380/1" TESTFLAGS="-v"`
7. **Tests performed**: `TestNotifyOnce` (failure leaves no trace; 3 duplicate deliveries send 1 email) and `TestConsume` (`sends`, `retries_until_it_works`, `dead_letter_at_once_when_permanent`, `dead_letter_after_five_deliveries` + `Replay`) passed.
8. **Common errors & solutions**: `notification` DB wasn't in the Ep 02 Postgres init volume, so we created it explicitly in `payments-postgres` before running `migrate-up`.
9. **Relevant interview questions**: Why wrap `notifications` insert and `SMTP.Send` carefully so failed sends don't prevent retries? When should a consumer dead-letter immediately vs retry with backoff?
10. **Git commit hash**: `21391f6` (`21391f6e1bd62e52e29eb9867f5d679fcf7922fa`)
