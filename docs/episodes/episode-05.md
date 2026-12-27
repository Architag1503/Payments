# Episode 05 — Wallet API

1. **What was implemented**: Added `000002_wallets` migration (distinguishing customer `wallet` vs `system` `settlement` accounts), `internal/wallet/service.go`, HTTP handlers (`internal/wallet/http.go` — `POST /v1/wallets`, `GET /v1/wallets/{id}`, `GET /v1/wallets/{id}/balance`, `POST /v1/wallets/{id}/deposits`, `GET /v1/wallets/{id}/entries` with cursor pagination), `httpx.Handler` adapter, and `http_test.go`.
2. **Why the feature is required**: Exposes validated REST endpoints for customer wallet lifecycle, deposits funded from system settlement accounts, and scalable entry pagination.
3. **Architecture & design decisions**: Keyset cursor pagination on `entries.id` (ordered newest-first via composite index `entries_account_id_id_idx`) avoids `OFFSET` degradation; partial unique indexes guarantee one wallet per `(owner_id, currency)` and one system account per `(name, currency)`.
4. **Important files**:
   - `db/wallet/migrations/000002_wallets.up.sql` & `.down.sql`
   - `internal/wallet/service.go`, `http.go`, `http_test.go`
   - `internal/platform/httpx/handler.go`
5. **Important Go concepts**: `httpx.Handler` returning `error` for centralized error serialization, opaque base64 cursor encoding/decoding, `net/http/httptest` API tests.
6. **Commands executed**:
   - `git merge --ff-only origin/ep05`
   - Reset dirty migration after Ep 03 test rows: `migrate force 1`, `make migrate-down`, `make migrate-up`
   - `go vet ./...`, `make test TESTFLAGS="-v"`
7. **Tests performed**: `TestCreateWallet` (7 subtests), `TestDeposit` (9 subtests), `TestEntriesPagination`, `TestEntriesRejectsBadQueries`, and store tests all passed.
8. **Common errors & solutions**: `000002_wallets` failed initially (`could not create unique index "accounts_system_name_currency_idx"`) because Ep 03/04 `store_test.go` left duplicate `owner_id IS NULL` test rows in the shared local DB; fixed by migrating down/up cleanly.
9. **Relevant interview questions**: Why is keyset pagination superior to `LIMIT/OFFSET` for ledger entries? How do partial unique indexes enforce system vs customer invariants?
10. **Git commit hash**: `b0b2c7f` (`b0b2c7f9b5e41fc4c69933c7e3b009222341c6c3`)
