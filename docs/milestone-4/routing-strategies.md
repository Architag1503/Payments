# Routing Strategies Reference (`internal/routing/strategies.go`)

All seven routing strategies run **after** hard capability, circuit-breaker, capacity, and platform-safety eligibility filters. Ineligible providers can never be selected regardless of score.

---

## 1. Priority (`priority`)

- Effective priority resolves in order: `policy.config.provider_priorities[code]` → `account.priority_override` → `capabilities.priority` (lower integer = higher priority, `1` is highest).
- Normalized score: `max(0.05, 1.0 - (priority - 1) / maxPriority)`.
- Healthy `CLOSED` providers receive a `1.0x` multiplier while recovering `HALF_OPEN` providers receive a `0.85x` preference penalty so steady `CLOSED` providers of equal priority win.
- Deterministic tie-break: higher score -> lower priority number -> alphabetical `provider_code`.

## 2. Weighted (`weighted`)

- Distributes eligible traffic proportionally using positive integer weights (`policy.config.provider_weights`).
- Validation rejects non-positive weights and sums `!= 100` unless `normalize_weights: true` is explicitly configured.
- **Unbiased Deterministic Allocation:** Hashes `merchant_id + ":" + payment_id` (or `idempotency_key` when `payment_id` is nil) with SHA-256, extracts a 53-bit uniform mantissa `u`, and computes `bucket = (u * totalWeight) >> 53`, eliminating modulo bias and guaranteeing identical replay behavior.
- Failover ordering sorts remaining candidates by descending weight, then priority.
- Actual routed distribution is tracked via `paynest_routing_decisions_total` and queried via `GET /v1/routing/policies/{id}/distribution` and `GET /v1/routing/analytics`.

## 3. Cost-Aware (`cost`)

- Computes exact minor-unit routing fee from explicitly configured `provider_fee_schedules`:
  $$\text{estimated\_cost} = \left\lceil \frac{\text{amount} \times \text{percentage\_bps}}{10000} \right\rceil + \text{fixed\_fee}$$
- **Zero Fabricated Fees:** Candidates lacking an active `(provider, currency, payment_method)` fee schedule are excluded with `missing_fee_schedule`. If no eligible provider has a configured fee schedule, `ErrNoEligibleProvider` is returned.
- Normalized score: `1.0` when all priced providers tie, otherwise `max(0.05, 1.0 - (cost - minCost) / (maxCost - minCost + 1))`.
- *Note:* `estimated_cost_minor` is strictly used for routing comparison and is never posted as an actual settlement fee.

## 4. Success-Rate-Aware (`success_rate`)

- Separates infrastructure health from customer behavior:
  - `infraSamples = succeeded_attempts + failed_attempts` (excludes `customer_declined` and `invalid_request`).
  - Uses scoped `(provider, env, method, currency)` metrics when `>= 5` samples exist in window, falling back to `(provider, env)` rolling metrics or cached DB snapshots.
- **Bayesian Smoothing (Minimum Sample Guard):**
  $$\text{reliability} = \frac{\text{succeeded} + \alpha \cdot \text{prior}}{\text{infraSamples} + \alpha}$$
  with default $\alpha = \text{min\_samples\_success} = 20$ and $\text{prior} = 0.85$.
  A brand-new provider with `1/1` (`100%` raw) scores `(1 + 20*0.85)/(1 + 20) = 0.857`, whereas an established provider with `495/500` scores `(495 + 17)/(500 + 20) = 0.985`, preventing noisy low-sample providers from hijacking traffic.

## 5. Latency-Aware (`latency`)

- Blends recent percentiles: `latBlend = 0.7 * P95 + 0.3 * P50` (and records `P99` in diagnostics).
- **Minimum Sample Guard:** When `total_attempts < min_samples_latency` (default `10`), `latBlend` is linearly shrunk toward conservative `0.80 * target_latency_ms` (`target_latency_ms` default `2500 ms`), preventing a 1-sample `5 ms` provider from artificially outranking established low-latency providers.
- Penalizes elevated timeout/unknown rates: `latencyScore = max(0.05, (1.0 - min(1.0, latBlend / target)) * (1.0 - 0.5 * timeoutRate))`.

## 6. Health-Aware (`health`)

- Composite real-time operational health score:
  $$\text{health\_score} = \text{circuitMult} \times \text{reliability} \times (1 - 0.4 \cdot \text{timeoutRate} - 0.3 \cdot \text{rateLimitRate}) \times \text{capHeadroom}$$
  where `circuitMult` is `1.0` (`CLOSED`), `0.45` (`HALF_OPEN`), or `0.0` (`OPEN`), and `capHeadroom = max(0.1, 1.0 - 0.5 * min(1.0, currentRPM / capacityPerMinute))`.

## 7. Hybrid (`hybrid`)

- Weighted linear combination across normalized `[0, 1]` component scores:
  $$\text{score} = w_{\text{cost}} S_{\text{cost}} + w_{\text{success}} S_{\text{reliability}} + w_{\text{latency}} S_{\text{latency}} + w_{\text{health}} S_{\text{health}} + w_{\text{priority}} S_{\text{priority}}$$
- `HybridWeights.Normalized()` validates all weights are finite and `>= 0`, scaling them to sum to `1.0` (defaults: `cost=0.20, success=0.35, latency=0.20, health=0.15, priority=0.10`).
- Setting `require_explicit_fees: true` enforces strict fee-schedule presence during hybrid evaluation instead of using the `0.5` neutral fee prior.
