# 15 — Chaos Engineering

## Chaos Harness (`cmd/chaos`, `chaos/gameday.sh`, `deploy/chaos/toxiproxy.json`)
Episode 24 tests the live 6-service Docker Compose system (`make chaos-up`) under continuous load (`20` transfers/sec across `20` USD customers + `1` EUR wallet) while injecting controlled infrastructure and service failures:
1. `wallet` hard kill (`SIGKILL`) for 15s and restart.
2. `transfer` hard kill (`SIGKILL`) for 10s and restart (verifies saga crash recovery).
3. `nats` stop for 30s and restart (verifies transactional outbox buffering and replay).
4. `toxiproxy` `2500ms` gRPC latency injection between `transfer` and `wallet` for 20s.
5. `toxiproxy` full TCP timeout/cut to `wallet` gRPC for 15s.
6. `postgres` restart mid-workload.

## Observed Local Game Day Result (`go run ./cmd/chaos -duration 3m -faults chaos/gameday.sh`)
- **Total workload**: `3,600` transfers sent (`1,366` client retries during outages).
- **Outbox peak buffered during NATS outage**: `1,995` events queued safely in PostgreSQL, draining cleanly to `0` after NATS restart.
- **Verified Ledger & Saga Scoreboard**:
  - `every request made one transfer`: `3,600 sent · 3,600 transfers · 3 replayed`
  - `no transfer stuck`: `3,276 completed · 259 failed · 65 reversed`
  - `the ledger agrees with every saga`: `3,276 captured · 65 released · 259 never held · 0 wrong`
  - `every balance matches its transfers`: `21 wallets · 0 off · $1,000.00 in · $1,000.00 now`
  - `every event delivered`: `0 in outboxes · 3 consumers · 0 pending`
  - `the reconciliation finds nothing`: `5 checks · 0 discrepancies`
- **Financial invariant**: Zero money lost, created, or double-counted across all failures and recoveries.
