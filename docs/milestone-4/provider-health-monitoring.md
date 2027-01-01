# Provider Health Monitoring & Performance Metrics (`internal/routing/metrics.go`)

## 1. Passive Real-Traffic Monitoring

Paynest measures provider health **exclusively from real payment and verification attempts** (`provider.AttemptRecord` persisted in `provider_attempts`). No synthetic/fake transactions are ever generated to probe payment APIs.

### Separated Signals
1. **Infrastructure Health (`failed_attempts`, `timeout_attempts`, `unknown_outcomes`, `rate_limited_attempts`):** Reflect upstream availability, latency spikes, rate limits, and timeouts.
2. **Customer Behavior (`declined_attempts`):** `customer_declined` and `invalid_request` outcomes are tracked separately and never degrade a provider's reliability score or trip its circuit breaker.
3. **Environment Isolation:** `sandbox` observations are strictly separated from `production` observations via `environment` dimensions in both memory (`SnapshotForScoped`) and PostgreSQL (`provider_health_snapshots`).

---

## 2. Rolling In-Memory & Scoped Evaluation

- `MetricsTracker` maintains a bounded 15-minute chronological ring per provider (capped at 5,000 observations per provider).
- `SnapshotForScoped(provider, env, method, currency, window, minSamples)` evaluates `(provider, env, method, currency)` when at least `minSamples` (default `5`) exist in the active window; otherwise it gracefully falls back to provider-wide `(provider, env)` live observations.
- On startup (via `SyncFromRegistryAndDB`) and after every `RefreshDBSnapshots` cycle, persisted `provider_health_snapshots` populate an in-memory fallback map (`dbFallback`) so cold restarts do not lose historical stats or hit PostgreSQL synchronously during checkout.
- Percentile calculations sort bounded latency slices per window to compute **P50**, **P95**, and **P99** response latencies in milliseconds.

---

## 3. Time-Windowed Persistence (`provider_health_snapshots`)

The leader-elected background job `routing-snapshots` (`WALLET_ROUTING_SNAPSHOT_EVERY`, default `1m`, `15s` in Compose) executes `AggregateProviderAttemptWindow` across five rolling windows:

| Window Label | Duration | Primary Consumers |
|---|---|---|
| `5m` | 5 minutes | Real-time operational inspection (`/v1/providers/{id}/metrics`) |
| `15m` | 15 minutes | Default routing evaluation window (`WALLET_ROUTING_WINDOW`) |
| `1h` | 1 hour | Trend dashboards & recovery monitoring |
| `24h` | 24 hours | Daily SLA reporting |
| `7d` | 7 days | Weekly provider performance benchmarks |

Note: Zero-sample or low-sample metrics always include `total_attempts` (`sample_count` and `low_sample_confidence` in routing decision breakdowns) so consumers never mistake sparse data for statistically proven 100% reliability.
