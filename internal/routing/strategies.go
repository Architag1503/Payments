package routing

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"sort"
	"strings"
)

type scoredCandidate struct {
	candidate ProviderCandidate
	breakdown ProviderScoreBreakdown
}

// scoreAndOrder evaluates eligible candidates under strategy & cfg deterministically.
func scoreAndOrder(
	req RoutingRequest,
	strategy Strategy,
	cfg PolicyConfig,
	candidates []ProviderCandidate,
) ([]scoredCandidate, []IneligibleRecord, error) {
	cfg = cfg.WithDefaults()
	var rejected []IneligibleRecord

	// Precompute normalization denominators across eligible candidates.
	var maxPriority int = 1
	var minCost, maxCost int64 = math.MaxInt64, -1
	priced := make([]ProviderCandidate, 0, len(candidates))

	for _, c := range candidates {
		p := effectivePriority(c, cfg)
		if p > maxPriority {
			maxPriority = p
		}
		if c.Fee != nil {
			cost := c.Fee.EstimatedCostMinor(req.Amount)
			if cost < minCost {
				minCost = cost
			}
			if cost > maxCost {
				maxCost = cost
			}
			priced = append(priced, c)
		}
	}

	if strategy == StrategyCost || (strategy == StrategyHybrid && cfg.RequireExplicitFees) {
		if len(priced) == 0 {
			for _, c := range candidates {
				rejected = append(rejected, IneligibleRecord{
					ProviderCode: c.Capabilities.ProviderCode,
					Code:         "missing_fee_schedule",
					Reason:       "no configured fee schedule for currency and payment method",
				})
			}
			return nil, rejected, fmt.Errorf("%w: no candidates with configured fee schedule", ErrNoEligibleProvider)
		}
		// Only score candidates that actually have verified/configured fee schedules.
		var filtered []ProviderCandidate
		for _, c := range candidates {
			if c.Fee == nil {
				rejected = append(rejected, IneligibleRecord{
					ProviderCode: c.Capabilities.ProviderCode,
					Code:         "missing_fee_schedule",
					Reason:       "excluded: missing configured fee schedule",
				})
				continue
			}
			filtered = append(filtered, c)
		}
		candidates = filtered
	}

	var hybridWeights HybridWeights
	if strategy == StrategyHybrid {
		var err error
		hybridWeights, err = cfg.HybridWeights.Normalized()
		if err != nil {
			return nil, rejected, err
		}
	}

	scored := make([]scoredCandidate, 0, len(candidates))
	for _, c := range candidates {
		b := computeFactors(req, cfg, c, maxPriority, minCost, maxCost)
		switch strategy {
		case StrategyPriority:
			b.FinalScore = b.PriorityScore
			if c.Circuit.State == CircuitHalfOpen {
				// Prefer healthy CLOSED providers over HALF_OPEN probes when equivalent priority exists.
				b.FinalScore *= 0.85
			}
			b.Reason = fmt.Sprintf("priority=%d health=%.2f", effectivePriority(c, cfg), b.HealthScore)
		case StrategyWeighted:
			w := cfg.ProviderWeights[c.Capabilities.ProviderCode]
			b.Weight = w
			b.FinalScore = float64(w)
			b.Reason = fmt.Sprintf("configured_weight=%d", w)
		case StrategyCost:
			b.FinalScore = b.CostScore
			if b.EstimatedCostMinor != nil {
				b.Reason = fmt.Sprintf("estimated_fee_minor=%d cost_score=%.3f", *b.EstimatedCostMinor, b.CostScore)
			}
		case StrategySuccessRate:
			b.FinalScore = b.ReliabilityScore
			b.Reason = fmt.Sprintf("bayesian_reliability=%.3f samples=%d low_sample=%t", b.ReliabilityScore, b.SampleCount, b.LowSampleConfidence)
		case StrategyLatency:
			b.FinalScore = b.LatencyScore
			b.Reason = fmt.Sprintf("latency_score=%.3f p95=%.0fms p99=%.0fms p50=%.0fms samples=%d", b.LatencyScore, c.Metrics.P95LatencyMs, c.Metrics.P99LatencyMs, c.Metrics.P50LatencyMs, b.SampleCount)
		case StrategyHealth:
			b.FinalScore = b.HealthScore
			b.Reason = fmt.Sprintf("health_score=%.3f circuit=%s rpm=%d/%d", b.HealthScore, c.Circuit.State, c.Metrics.CurrentRPM, c.Capabilities.CapacityPerMinute)
		case StrategyHybrid:
			b.FinalScore = round4(
				hybridWeights.Cost*b.CostScore +
					hybridWeights.Success*b.ReliabilityScore +
					hybridWeights.Latency*b.LatencyScore +
					hybridWeights.Health*b.HealthScore +
					hybridWeights.Priority*b.PriorityScore,
			)
			b.Reason = fmt.Sprintf("hybrid=%.4f (cost=%.2f succ=%.2f lat=%.2f health=%.2f pri=%.2f)",
				b.FinalScore, b.CostScore, b.ReliabilityScore, b.LatencyScore, b.HealthScore, b.PriorityScore)
		default:
			b.FinalScore = b.PriorityScore
		}
		b.FinalScore = round4(b.FinalScore)
		scored = append(scored, scoredCandidate{candidate: c, breakdown: b})
	}

	if strategy == StrategyWeighted {
		if err := applyWeightedSelection(req, cfg, scored); err != nil {
			return nil, rejected, err
		}
		return scored, rejected, nil
	}

	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].breakdown.FinalScore != scored[j].breakdown.FinalScore {
			return scored[i].breakdown.FinalScore > scored[j].breakdown.FinalScore
		}
		pi := effectivePriority(scored[i].candidate, cfg)
		pj := effectivePriority(scored[j].candidate, cfg)
		if pi != pj {
			return pi < pj
		}
		return scored[i].candidate.Capabilities.ProviderCode < scored[j].candidate.Capabilities.ProviderCode
	})
	return scored, rejected, nil
}

// applyWeightedSelection performs deterministic, unbiased weighted selection scoped to
// merchant & payment identity, then moves the selected provider to index 0 while sorting
// failover alternatives deterministically by remaining weight then priority.
func applyWeightedSelection(req RoutingRequest, cfg PolicyConfig, scored []scoredCandidate) error {
	var weighted []scoredCandidate
	totalWeight := 0
	for i := range scored {
		w := cfg.ProviderWeights[scored[i].candidate.Capabilities.ProviderCode]
		if w > 0 {
			scored[i].breakdown.Weight = w
			totalWeight += w
			weighted = append(weighted, scored[i])
		}
	}
	if totalWeight <= 0 || len(weighted) == 0 {
		// Fallback gracefully when active weighted candidates are excluded by circuit/eligibility.
		sort.SliceStable(scored, func(i, j int) bool {
			return effectivePriority(scored[i].candidate, cfg) < effectivePriority(scored[j].candidate, cfg)
		})
		return nil
	}

	// Sort deterministically first so bucket mapping is independent of Go map iteration order.
	sort.SliceStable(scored, func(i, j int) bool {
		return scored[i].candidate.Capabilities.ProviderCode < scored[j].candidate.Capabilities.ProviderCode
	})

	bucket := deterministicUniformBucket(req, totalWeight)
	cum := 0
	winnerIdx := -1
	for i := range scored {
		w := scored[i].breakdown.Weight
		if w <= 0 {
			continue
		}
		cum += w
		if bucket < cum {
			winnerIdx = i
			scored[i].breakdown.Reason = fmt.Sprintf("weighted_bucket=%d/%d weight=%d", bucket, totalWeight, w)
			break
		}
	}
	if winnerIdx < 0 {
		winnerIdx = 0
	}

	winner := scored[winnerIdx]
	rest := make([]scoredCandidate, 0, len(scored)-1)
	for i := range scored {
		if i != winnerIdx {
			rest = append(rest, scored[i])
		}
	}
	sort.SliceStable(rest, func(i, j int) bool {
		if rest[i].breakdown.Weight != rest[j].breakdown.Weight {
			return rest[i].breakdown.Weight > rest[j].breakdown.Weight
		}
		return effectivePriority(rest[i].candidate, cfg) < effectivePriority(rest[j].candidate, cfg)
	})
	scored[0] = winner
	copy(scored[1:], rest)
	return nil
}

// deterministicUniformBucket hashes merchant_id + payment_id (or idempotency fallback)
// using SHA-256 and scales a uniform 53-bit fraction cleanly without modulo bias.
func deterministicUniformBucket(req RoutingRequest, totalWeight int) int {
	key := req.MerchantID.String() + ":" + req.PaymentID.String()
	if req.PaymentID.String() == "00000000-0000-0000-0000-000000000000" && req.IdempotencyKey != "" {
		key = req.MerchantID.String() + ":" + req.IdempotencyKey
	}
	sum := sha256.Sum256([]byte(key))
	u := binary.BigEndian.Uint64(sum[:8]) >> 11 // 53-bit uniform mantissa
	bucket := int((u * uint64(totalWeight)) >> 53)
	if bucket >= totalWeight {
		bucket = totalWeight - 1
	}
	return bucket
}

func computeFactors(
	req RoutingRequest,
	cfg PolicyConfig,
	c ProviderCandidate,
	maxPriority int,
	minCost, maxCost int64,
) ProviderScoreBreakdown {
	code := c.Capabilities.ProviderCode
	pri := effectivePriority(c, cfg)
	priScore := 1.0
	if maxPriority > 1 {
		priScore = 1.0 - (float64(pri-1) / float64(maxPriority))
	}
	if priScore < 0.05 {
		priScore = 0.05
	}

	var estCostPtr *int64
	costScore := 0.5 // neutral prior when fee schedule absent under non-cost hybrid mode
	if c.Fee != nil {
		cost := c.Fee.EstimatedCostMinor(req.Amount)
		estCostPtr = &cost
		if maxCost == minCost {
			costScore = 1.0
		} else {
			costScore = 1.0 - (float64(cost-minCost) / float64(maxCost-minCost+1))
			if costScore < 0.05 {
				costScore = 0.05
			}
		}
	}

	// Bayesian smoothed infrastructure success rate:
	// customer declines do NOT count against infrastructure reliability.
	infraSamples := c.Metrics.SucceededAttempts + c.Metrics.FailedAttempts
	minSamplesSucc := cfg.MinSamplesSuccess
	alpha := float64(minSamplesSucc)
	prior := cfg.PriorSuccessRate
	reliability := (float64(c.Metrics.SucceededAttempts) + alpha*prior) / (float64(infraSamples) + alpha)
	lowSample := infraSamples < minSamplesSucc

	// Smoothed latency score adjusted for timeout pressure & minimum sample guard.
	totSamples := c.Metrics.TotalAttempts
	latBlend := 0.7*c.Metrics.P95LatencyMs + 0.3*c.Metrics.P50LatencyMs
	if totSamples < cfg.MinSamplesLatency {
		weightActual := float64(totSamples) / float64(cfg.MinSamplesLatency)
		neutralLat := cfg.TargetLatencyMs * 0.80
		latBlend = weightActual*latBlend + (1.0-weightActual)*neutralLat
		lowSample = true
	}
	latencyScore := 1.0 - math.Min(1.0, latBlend/cfg.TargetLatencyMs)
	if latencyScore < 0.05 {
		latencyScore = 0.05
	}
	timeoutRate := 0.0
	if totSamples > 0 {
		timeoutRate = float64(c.Metrics.TimeoutAttempts+c.Metrics.UnknownOutcomes) / float64(totSamples)
	}
	latencyScore = math.Max(0.05, latencyScore*(1.0-0.5*timeoutRate))

	// Composite health score: circuit state + infra reliability + timeout & rate-limit headroom.
	circuitMult := 1.0
	if c.Circuit.State == CircuitHalfOpen {
		circuitMult = 0.45
	} else if c.Circuit.State == CircuitOpen {
		circuitMult = 0.0
	}
	rlRate := 0.0
	if totSamples > 0 {
		rlRate = float64(c.Metrics.RateLimitedAttempts) / float64(totSamples)
	}
	capHeadroom := 1.0
	if c.Capabilities.CapacityPerMinute > 0 && c.Metrics.CurrentRPM > 0 {
		util := float64(c.Metrics.CurrentRPM) / float64(c.Capabilities.CapacityPerMinute)
		capHeadroom = math.Max(0.1, 1.0-0.5*math.Min(1.0, util))
	}
	healthScore := math.Max(0.0, circuitMult*reliability*(1.0-0.4*timeoutRate-0.3*rlRate)*capHeadroom)

	return ProviderScoreBreakdown{
		ProviderCode:        code,
		PriorityScore:       round4(priScore),
		EstimatedCostMinor:  estCostPtr,
		CostScore:           round4(costScore),
		ReliabilityScore:    round4(reliability),
		LatencyScore:        round4(latencyScore),
		HealthScore:         round4(healthScore),
		SampleCount:         totSamples,
		LowSampleConfidence: lowSample,
	}
}

func effectivePriority(c ProviderCandidate, cfg PolicyConfig) int {
	if p, ok := cfg.ProviderPriorities[strings.ToLower(c.Capabilities.ProviderCode)]; ok && p > 0 {
		return p
	}
	if c.Account != nil && c.Account.PriorityOverride != nil && *c.Account.PriorityOverride > 0 {
		return *c.Account.PriorityOverride
	}
	p := c.Capabilities.Priority
	if p <= 0 {
		p = 100
	}
	return p
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}
