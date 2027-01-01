# Performance Testing, Profiling & Measured Benchmarks

## 1. Benchmark Methodology & Environments
- **Load Test Workload (k6)**: [loadtest/intelligence.js](file:///A:/GolangProjects/Payments/payments/loadtest/intelligence.js) defines a ramping arrival-rate scenario (`10 -> 40 req/s`) across `/v1/analytics/overview`, `/v1/analytics/categories`, `/v1/budgets/{id}/progress`, and `/v1/savings-goals/{id}` against gateway thresholds (`p95 < 200ms`, `p99 < 400ms`, `< 1%` failures). *(Full multi-container k6 run against local Docker Compose is staged via `loadtest/intelligence.js` and not yet executed against multi-node production traffic.)*
- **Measured Go Microbenchmarks & Live PostgreSQL 17 HTTP Profiles**: Executed on `windows/amd64`, 12th Gen Intel Core i5-12500H, 16 vCPU, against live PostgreSQL 17 + Redis 8 containers ([benchmark_test.go](file:///A:/GolangProjects/Payments/payments/internal/intelligence/benchmark_test.go), [integration_test.go](file:///A:/GolangProjects/Payments/payments/internal/intelligence/integration_test.go)).

## 2. Profiled Optimization (Before vs After `tzCache`)
Profiling `ResolveReportingWindow` revealed `time.LoadLocation` parsed TZ data on every analytics request (`175,499 ns/op`, `41,880 B/op`, `17 allocs/op`). Adding `tzCache` (`sync.Map` location cache in [periods.go](file:///A:/GolangProjects/Payments/payments/internal/intelligence/periods.go)) yielded a **778x speedup**:

| Benchmark | Iterations | Latency | Allocations |
|---|---:|---:|---:|
| `ResolveReportingWindow` (before cache) | 7,968 | `175,499 ns/op` | `41,880 B/op`, `17 allocs/op` |
| `ResolveReportingWindow` (after `tzCache`) | 6,389,486 | `225.6 ns/op` | `64 B/op`, `2 allocs/op` |
| `ConvertMinorWithRate` (`math/big` FX) | 2,874,802 | `378.7 ns/op` | `352 B/op`, `10 allocs/op` |
| `DeterministicRuleMatch` | 9,847,284 | `121.5 ns/op` | `32 B/op`, `1 alloc/op` |

## 3. Measured Live PostgreSQL 17 + HTTP Latencies (`n=50` per route)
| Endpoint | RPS (1 worker) | p50 | p95 | p99 | Initial Production SLO Target |
|---|---:|---:|---:|---:|---|
| `GET /v1/analytics/overview` | `413.0/s` | `2.35 ms` | `3.23 ms` | `4.17 ms` | `p95 < 100 ms` |
| `GET /v1/analytics/categories` | `431.2/s` | `2.24 ms` | `3.87 ms` | `4.52 ms` | `p95 < 100 ms` |
| `GET /v1/analytics/trends` | `362.2/s` | `2.58 ms` | `4.49 ms` | `5.46 ms` | `p95 < 150 ms` |
| `GET /v1/budgets/{id}/progress` | `183.7/s` | `5.03 ms` | `8.39 ms` | `9.64 ms` | `p95 < 150 ms` |
| `GET /v1/savings-goals/{id}` | `539.6/s` | `1.82 ms` | `2.47 ms` | `2.62 ms` | `p95 < 75 ms` |
