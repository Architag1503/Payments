# Episode 19 — Fraud and Risk Checks

1. **What was implemented**: Added `internal/transfer/risk` (atomic Redis sliding-window velocity counters in `velocity.lua`, deterministic rules engine `rules.go`, `risk.go`), `000004_risk` migration (`in_review` state, `risk_decisions` table), `screen.go` saga screening integration, manual review endpoints (`approve`/`reject`), `GetAccountOwner` RPC on `wallet`, and `api/risk.http`.
2. **Why the feature is required**: Prevents automated drain attacks via per-wallet velocity limits and holds high-risk transfers for human review while preserving saga atomicity.
3. **Architecture & design decisions**:
   - `velocity.lua` records count and amount sliding windows atomically in Redis; if Redis is unavailable, risk falls back cleanly (evaluated in `TestEngine/redis_down`).
   - Screening runs **after** `wallet.Hold` so risky funds are safely reserved during `in_review` and cleanly released via compensation if rejected or timed out.
   - `deny` always dominates `review` when multiple rules fire, preserving all triggered reasons in `risk_decisions`.
4. **Important files**:
   - `internal/transfer/risk/{risk,rules,velocity,risk_test,velocity_test}.go` & `velocity.lua`
   - `internal/transfer/{screen,review_test,saga,store,http}.go`, `db/transfer/migrations/000004_risk.up.sql`
5. **Important Go concepts**: Redis sorted-set/window Lua scripting (`//go:embed velocity.lua`), multi-rule verdict aggregation, context-aware saga pausing/resuming.
6. **Commands executed**:
   - `git merge --ff-only origin/ep19`, `make SERVICE=transfer migrate-up` (transfer v4), `buf lint`, `go vet ./...`, `make test`, `go test -race -count=1 -v ./internal/transfer/...`
7. **Tests performed**: `TestEngine` (12 rule scenarios), `TestVelocity`, `TestVelocityIsAtomic`, `TestReview` (`approved`, `rejected`, `nobody_decides`), `TestDenied`, `TestCreateValidation` all passed under `-race`.
8. **Common errors & solutions**: None.
9. **Relevant interview questions**: Why perform risk screening after placing the wallet hold rather than before? How does `velocity.lua` avoid race conditions under concurrent requests?
10. **Git commit hash**: `60fd6cd` (`60fd6cd93400d797883de44890e84653be54b6d6`)
