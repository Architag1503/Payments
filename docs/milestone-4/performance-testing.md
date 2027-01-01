# Milestone 4 Performance Testing Report

## 1. Test Hardware & Assumptions

- **Platform:** Windows (`windows/amd64`), Intel 12th Gen Core i5-12500H (16 logical CPUs)
- **Go Toolchain:** `go1.27.5 windows/amd64`
- **Workload Model (`internal/routing/benchmark_test.go`):**
  - 5 registered provider candidates (`sandbox_a`, `sandbox_b`, `sandbox_c`, `sandbox_d` with `OPEN` circuit, and `sandbox`), evaluating region/currency/method/amount capabilities, circuit snapshots, metrics snapshots, fee schedules, policy resolution, scoring, and immutable decision explanation + JSON snapshot generation on every call.
  - Metrics snapshot benchmark (`BenchmarkMetricsSnapshotForScoped`) runs concurrently (`b.RunParallel`) over 200 chronological observations per provider.

---

## 2. Observed Go Benchmark Results (`go test -short '-bench=.' -benchmem ./internal/routing`)

| Benchmark | Iterations | Latency (`ns/op`) | Throughput (single/parallel) | Memory (`B/op`) | Allocations (`allocs/op`) |
|---|---|---|---|---|---|
| `BenchmarkEngineEvaluatePriority-16` | 44,946 | `29,291 ns/op` (~29.3 µs) | ~34,140 ops/sec | 21,199 B/op | 169 |
| `BenchmarkEngineEvaluateWeighted-16` | 38,199 | `34,240 ns/op` (~34.2 µs) | ~29,205 ops/sec | 28,157 B/op | 179 |
| `BenchmarkEngineEvaluateHybrid-16` | 40,614 | `32,059 ns/op` (~32.1 µs) | ~31,192 ops/sec | 21,543 B/op | 184 |
| `BenchmarkEngineEvaluateConcurrentHybrid-16` | 43,441 | `35,685 ns/op` (~35.7 µs) | Parallel across 16 cores | 22,435 B/op | 188 |
| `BenchmarkMetricsSnapshotForScoped-16` | 292,240 | `4,271 ns/op` (~4.27 µs) | ~234,137 reads/sec | 6,592 B/op | 201 |

---

## 3. Architectural Scaling Notes

1. **Sub-40 µs Synchronous Evaluation:** Routing decision evaluation adds <0.04 ms to checkout latency and does not query `provider_attempts` synchronously.
2. **Metrics Snapshot Memory Efficiency:** Pre-counting matching window entries inside `MetricsTracker.SnapshotForScoped` (avoiding copying `attemptObservation` slices under `RLock`) reduced snapshot lookup from `53,321 ns/op` (`137,191 B/op`) to `4,271 ns/op` (`6,592 B/op`) — a **12.5x speedup** and **20.8x allocation reduction**.
3. **Bounded Rings & Bulkhead Isolation:** In-memory observation rings cap at 5,000 samples / 15m per provider, background SQL aggregations (`routing-snapshots`) run only on the single leader replica, and merchant payment analytics continue using the isolated `WALLET_DB_REPORT_CONNS` pool.
