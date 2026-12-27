# Episode 20 — Reconciliation and Reporting

1. **What was implemented**: Added `internal/platform/jobs` (scheduled runner + PostgreSQL advisory-lock leader election), `internal/wallet/reconcile.go` (nightly ledger reconciliation checking unbalanced transactions, entry/account currency mismatches, active hold sums, and `job_runs` persistence), `000008_job_runs`, `internal/wallet/report.go` (CSV statement & internal trial balance streaming with CSV formula-injection escaping), and `api/reports.http`.
2. **Why the feature is required**: Proves continuous financial integrity across multiple service replicas without duplicate scheduled jobs and provides auditable CSV statements & trial balances.
3. **Architecture & design decisions**:
   - Leader election uses a dedicated connection holding a PostgreSQL session advisory lock (`pg_try_advisory_lock`) so only one `wallet` replica executes scheduled reconciliation (`TestOneLeader`).
   - CSV writer prefixes leading `=`, `+`, `-`, `@`, `\t`, `\r` characters to neutralize spreadsheet formula injection (`TestStatementRecord`).
4. **Important files**:
   - `internal/platform/jobs/{jobs,leader,jobs_test,leader_test}.go`
   - `internal/wallet/{reconcile,reconcile_test,report,report_test}.go`
   - `db/wallet/migrations/000008_job_runs.up.sql`, `api/reports.http`
5. **Important Go concepts**: `iter.Seq2` streaming iterators for memory-bounded CSV generation, PostgreSQL session advisory locks, `encoding/csv` sanitization.
6. **Commands executed**:
   - `git merge --ff-only origin/ep20`, `make migrate-up` (wallet v8), `go vet ./...`, `make test`, `go test -race -count=1 -v ./internal/platform/jobs/... ./internal/wallet/...`
7. **Tests performed**: `TestNext`, `TestOneLeader`, `TestReconcileFindsTampering` (detects forced imbalance when trigger bypassed), `TestStatementRecord` (10 formatting & injection cases) all passed under `-race`.
8. **Common errors & solutions**: None.
9. **Relevant interview questions**: Why must a PostgreSQL advisory lock stay pinned to one physical connection rather than a `pgxpool` query? How do you prevent CSV formula injection?
10. **Git commit hash**: `fbc3c25` (`fbc3c254090555f647888fb8df79ad0e22a6f449`)
