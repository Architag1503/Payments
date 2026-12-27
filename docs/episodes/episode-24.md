# Episode 24 — Chaos Engineering and Final System Verification

1. **What was implemented**: Added `cmd/chaos` (`main.go`, `client.go`, `load.go`, `status.go`, `check.go`), `chaos/gameday.sh`, `chaos/saga.sql`, `deploy/chaos/toxiproxy.json`, and `chaos` Toxiproxy profile in `docker-compose.yml` + `Makefile chaos-up`.
2. **Why the feature is required**: Proves empirically under continuous traffic and realistic failures (process kills, NATS outage, Toxiproxy latency/disconnects, Postgres restart) that sagas finish, outboxes drain, and zero money is lost or created.
3. **Architecture & design decisions**:
   - `toxiproxy` proxies `gateway -> transfer:18083` and `transfer -> wallet:19081` gRPC so network faults can be injected dynamically via HTTP (`:8474`).
   - `cmd/chaos/check.go` verifies 6 independent invariants after settling: request-to-transfer 1:1 mapping, terminal saga states, hold-to-saga parity, exact per-wallet & global balances, outbox/consumer zero backlog, and clean reconciliation run.
4. **Important files**:
   - `cmd/chaos/{main,client,load,status,check}.go`
   - `chaos/{gameday.sh,saga.sql}`, `deploy/chaos/toxiproxy.json`, `docker-compose.yml`
5. **Important Go concepts**: Idempotent HTTP client retries with backoff, concurrent load generation, post-chaos PostgreSQL & NATS JetStream invariant verification.
6. **Commands executed**:
   - `git cherry-pick origin/ep24` (`350d188`)
   - Normalized `chaos/gameday.sh` to Unix LF endings
   - `make chaos-up` (all 6 services + `toxiproxy` + 7 infra containers)
   - `go run ./cmd/chaos -duration 3m -faults chaos/gameday.sh`
7. **Tests performed**: Game Day run completed in `3m28s` with all 6 verdicts passing:
   - `3,600 sent · 3,600 transfers · 3 replayed` (`1,366` client retries)
   - `3,276 completed · 259 failed · 65 reversed` (`0` stuck)
   - `3,276 captured · 65 released · 259 never held · 0 wrong`
   - `21 wallets · 0 off · $1,000.00 in · $1,000.00 now`
   - `0 in outboxes · 3 consumers · 0 pending`
   - `5 checks · 0 discrepancies`
8. **Common errors & solutions**: Windows Git `core.autocrlf=true` converted `chaos/gameday.sh` to CRLF, which breaks `sh` (`set -eu`); fixed by converting to LF and adding `.gitattributes` (`*.sh text eol=lf`).
9. **Relevant interview questions**: How does the system guarantee zero lost events during a 30-second NATS outage? How do you mathematically prove a distributed saga system never creates or destroys money under partial failures?
10. **Git commit hash**: `350d188` (cherry-picked from `origin/ep24` `b40bcba` after Ep 23 fix `57c0c8c`)
