# Circuit Breaker Design (`internal/routing/circuit.go`)

## 1. Three-State Machine & Provider Recovery

```mermaid
stateDiagram-v2
    [*] --> CLOSED
    CLOSED --> OPEN : Infra failures in FailureWindow >= FailureThreshold
    OPEN --> HALF_OPEN : now >= OpenUntil (OpenDuration elapsed)
    HALF_OPEN --> CLOSED : Consecutive probe successes >= RecoverySuccessThreshold
    HALF_OPEN --> OPEN : Any probe fails with infra error
    OPEN --> CLOSED : Admin manual reset (logged to audit_log & circuit_breaker_events)
```

### Provider Recovery Sequence

```mermaid
sequenceDiagram
    autonumber
    participant CB as CircuitManager (Redis + PG)
    participant Router as Smart Routing Engine
    participant PSP as Provider A

    Note over CB: Provider A OPEN until T + 30s
    Router->>CB: Snapshot("sandbox_a") at T + 31s
    CB->>CB: OpenUntil elapsed -> transition OPEN -> HALF_OPEN, clear probe counter
    CB-->>Router: State = HALF_OPEN (MaxProbes = 2)
    Router->>PSP: Route Payment #1 (probe permit 1/2 claimed atomically in Redis)
    PSP-->>Router: SUCCEEDED
    Router->>CB: RecordSuccess("sandbox_a") (1/2 recovery successes)
    Router->>PSP: Route Payment #2 (probe permit 2/2 claimed atomically in Redis)
    PSP-->>Router: SUCCEEDED
    Router->>CB: RecordSuccess("sandbox_a") (2/2 reached -> HALF_OPEN -> CLOSED)
    CB->>CB: Persist CLOSED + Insert circuit_breaker_events
```

---

## 2. Configuration & Anti-Flapping Bounds

| Parameter | Programmatic Default | Admin HTTP API Allowed Range | Purpose |
|---|---|---|---|
| `failure_threshold` | `5` | `2 .. 100` | Infra failures in window before opening circuit |
| `failure_window` | `60s` | `5s .. 24h` | Sliding timestamp window for infra failures |
| `open_duration` | `30s` | `5s .. 1h` | Cooldown duration before entering `HALF_OPEN` |
| `half_open_max_probes` | `2` | `1 .. 10` | Max concurrent recovery probe calls allowed |
| `recovery_success_threshold` | `2` | `1 .. half_open_max_probes` | Probe successes required to close circuit |

Enforcing minimums (`failure_threshold >= 2`, `open_duration >= 5s`, `half_open_max_probes <= 10`) on the Admin API prevents misconfiguration that would cause immediate circuit flapping or unbounded probe floods during recovery.

---

## 3. Failure Classification Policy

| `FailureClass` | Examples | Trips Circuit? |
|---|---|---|
| `provider_timeout` | Context deadline exceeded, socket read/write timeout | **Yes** |
| `provider_unavailable` | HTTP 502/503/504, service down | **Yes** |
| `provider_internal_error` | HTTP 500, malformed upstream response | **Yes** |
| `connection_failure` | Dial error, connection refused, TLS handshake error | **Yes** |
| `rate_limited` | HTTP 429 from PSP | **Yes** |
| `auth_config_error` | Invalid/expired PSP API credentials (`401`/`403` upstream) | **Yes** |
| `customer_declined` | Insufficient funds, card expired, user cancelled | **No** |
| `invalid_request` | Caller currency/amount/validation mismatch | **No** |

Customer declines are isolated in `declined_attempts` and **never** mark a provider unhealthy or trigger circuit opening.

---

## 4. Distributed Multi-Instance Coordination

- Multiple `wallet` replicas coordinate state via Redis keys `paynest:routing:cb:<code>` (serialized state payload) and `paynest:routing:cb:probes:<code>` (atomic `INCR` probe permit lease).
- `AllowRequest`, `Snapshot`, `RecordSuccess`, and `RecordFailure` reload latest state from Redis prior to state updates so one replica's `OPEN` transition is respected across all replicas.
- Every state transition (`CLOSED->OPEN`, `OPEN->HALF_OPEN`, `HALF_OPEN->CLOSED`, `HALF_OPEN->OPEN`, and manual admin resets) persists to `provider_circuit_states` and appends an immutable row in `circuit_breaker_events`.
- If Redis is temporarily unreachable, `CircuitManager` falls back cleanly to local state + PostgreSQL `provider_circuit_states` without crashing or flooding unhealthy providers.
- Provider-level isolation (`provider_code`) is used as the primary breaker scope because PSP outages affect shared upstream endpoints/credentials; per-merchant account failures are isolated via `provider_accounts.status` (`active`/`disabled`/`suspended`).
