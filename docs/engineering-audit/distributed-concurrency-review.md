# Paynest — Distributed Systems & Concurrency Review (`docs/engineering-audit/distributed-concurrency-review.md`)

**Audit Date:** 2027-01-02  
**Primary Focus:** Distributed Redis circuit-breaker coordination (Fix B), PostgreSQL concurrency & idempotency, Transfer sagas, NATS JetStream consumers, and fenced background workers.

## 1. Fix B: Distributed Redis Circuit-Breaker Coordination

### Root Cause of Failure (`TestCircuitBreakerDistributedRedisCoordination`)
- **Symptom**: `distributed half-open probes admitted = 3, want strictly 2`.
- **Cause**: The prior `internal/routing/circuit.go` implementation split Redis coordination into non-atomic reads and writes (`loadRedis`, `clearRedisProbes`, `claimRedisProbe`, `saveRedis`). Under concurrent `AllowRequest` calls across two or more managers:
  1. Manager A and Manager B both observed `OPEN` with `open_until <= now`.
  2. Both independently reset/saved `HALF_OPEN` state, wiping or racing with each other's probe claims before `INCR` reached `HalfOpenMaxProbes`.
  3. On `RecordSuccess` / `RecordFailure`, a stale manager could also mutate state created after a recovery cycle transition.

### Atomic Design Implemented (`internal/routing/circuit.go`, `internal/routing/types.go`)
1. **Hash State + Monotonic Recovery Epoch (`paynest:routing:cb:<code>`)**:
   - Tracks `state` (`CLOSED`, `HALF_OPEN`, `OPEN`), monotonic integer `epoch`, microsecond sliding failure timestamps `ft`, `cf`, `hp`, `hs`, `oa`, `ou`, `lf`, `ls`, `lr`.
   - Microsecond integers are formatted inside Lua with `string.format('%.0f', math.floor(tonumber(v) or 0))` to avoid Lua's default `tostring` `1e+15` scientific notation bug when parsing epoch timestamps back in Go.
2. **Expiring Probe Lease Key (`paynest:routing:cb:probes:<code>`)**:
   - Stores `<epoch>:<count>` with atomic TTL (`probeTTLSec`) bounded strictly to `epoch`.
   - `cbAllowScript` atomically prunes expired failure timestamps, executes a **single-winner** `OPEN -> HALF_OPEN` transition (bumping `epoch` and clearing any prior lease key), and checks/increments active probes (`activeProbes < maxProbes`) in the same Lua transaction.
   - `cbHydrateScript` populates Redis only if absent (`ensure_hash`) so late cold-starting pods never overwrite newer shared Redis state or zero an active probe counter.
   - `cbSuccessScript` and `cbFailureScript` enforce epoch checks so stale instances from prior epochs cannot corrupt newer recovery cycles.
   - `cbResetScript` atomically resets circuit + deletes lease key.
3. **Fail-Safe Redis Unavailability Policy**:
   - When Redis errors occur while distributed `OPEN` or `HALF_OPEN` state requires coordination, `AllowRequest` fails **closed** (denies admission instead of falling back to independent per-instance probe counters that could exceed the global limit) and increments `paynest_routing_circuit_redis_errors_total{operation=...}`.
4. **Concurrency Test Evidence**:
   - Added `TestCircuitBreakerThreeInstancesGenerationsAndStaleReplicas` (3 instances, 30 goroutines, Gen 1 + Gen 2 transitions, stale-replica protection) and `TestCircuitBreakerRedisExpiryInterruptionAndDurableRestart` (`FlushDB` hydration from Postgres, `PExpire` lease recovery, closed Redis fail-closed verification) in `internal/routing/circuit_test.go`.
   - **Verified after final edit**: `go test -race -count=50 ./internal/routing` passed **50/50** in `107.437s` on Linux Go `1.26.12`.

## 2. Idempotency, Sagas, Outbox & Worker Fencing Review

| Subsystem | Mechanism Reviewed | Status | Verification Evidence |
|---|---|---|---|
| **HTTP Idempotency** | `(scope, idempotency_key)` uniqueness + request payload digest mismatch check -> `idempotency.ErrKeyReused` / `409 Conflict` | **Verified** | Tested in `checkout`, `escrow`, `approval`, `dispute`, `intelligence`, live HTTP E2E, and k6 `intelligence.js` idempotent goal contribution replay. |
| **Transfer Saga** | State machine `pending -> (funds_held | in_review | failed) -> (completed | compensating) -> reversed` with compensating credit on downstream failure (`internal/transfer/state.go`, `saga.go`) | **Verified** | `internal/transfer` (`5.306s` `-race`) and `loadtest/transfers.js` (`2775` iterations, `9453` completed + `65` reversed + `259` failed in Compose). |
| **Background Worker Leases** | `pg_advisory_lock` / DB lease fencing tokens (`billing-scheduler`, `escrow-worker`, `approval-worker`, `dispute-worker`, `reconcile`) | **Verified** | Tested in `internal/platform/jobs` (`6.899s` `-race`) and observed healthy across Compose multi-worker ticks. |
| **JetStream Projection & Retry** | `analytics_processed_events` PK `(source_stream, event_id)`, exponential backoff, and dead-letter persistence (`internal/intelligence/consumer.go`) | **Verified** | `internal/intelligence` 10x `-race` (`19.183s`) + live NATS processing of `6986` events (`13814` facts). |
