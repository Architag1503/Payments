package routing_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/routing"
	"github.com/google/uuid"
)

func baseCandidate(code string, pri int) routing.ProviderCandidate {
	return routing.ProviderCandidate{
		Capabilities: provider.ProviderCapabilities{
			ProviderCode:        code,
			DisplayName:         "Provider " + code,
			SupportedCurrencies: []string{"INR", "USD", "EUR"},
			SupportedMethods:    []string{"card", "upi"},
			SupportedRegions:    []string{"GLOBAL", "IN", "US"},
			MinAmount:           100,
			MaxAmount:           10_000_000,
			Environment:         provider.EnvironmentSandbox,
			Enabled:             true,
			Priority:            pri,
			CapacityPerMinute:   1000,
		},
		Circuit: routing.CircuitSnapshot{
			ProviderCode:      code,
			State:             routing.CircuitClosed,
			HalfOpenMaxProbes: 2,
		},
		Metrics: routing.ProviderMetricsSnapshot{
			ProviderCode: code,
			Environment:  provider.EnvironmentSandbox,
			WindowLabel:  "15m",
		},
	}
}

func TestEngineStrategiesAndHardEligibility(t *testing.T) {
	eng := routing.NewEngine()
	merchantID := uuid.New()
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)

	req := routing.RoutingRequest{
		PaymentID:     uuid.New(),
		MerchantID:    merchantID,
		Amount:        250_000,
		Currency:      "INR",
		PaymentMethod: "card",
		Region:        "IN",
		Environment:   provider.EnvironmentSandbox,
		CorrelationID: "req-1",
	}

	// 1. Priority strategy with hard capability + circuit filtering.
	cA := baseCandidate("psp_a", 1)
	cA.Circuit.State = routing.CircuitOpen // excluded
	cB := baseCandidate("psp_b", 2)
	cC := baseCandidate("psp_c", 3)
	cD := baseCandidate("psp_d", 1)
	cD.Capabilities.Enabled = false // excluded

	dec, err := eng.Evaluate(t.Context(), routing.EvaluationInput{
		Request:    req,
		Candidates: []routing.ProviderCandidate{cA, cB, cC, cD},
		Now:        now,
	})
	if err != nil {
		t.Fatalf("priority evaluate: %v", err)
	}
	if dec.SelectedProvider != "psp_b" {
		t.Fatalf("selected = %s, want psp_b (%s)", dec.SelectedProvider, dec.SelectionReason)
	}
	if len(dec.Ineligible) != 2 || len(dec.Eligible) != 2 {
		t.Fatalf("unexpected eligibility partition: eligible=%d ineligible=%d", len(dec.Eligible), len(dec.Ineligible))
	}

	// 2. Policy precedence + platform safety exclusion prevents merchant overriding platform exclusion.
	platID := uuid.New()
	merchID := uuid.New()
	policies := []routing.Policy{
		{
			ID: platID, Name: "platform-safe", Scope: routing.ScopePlatformDefault, Strategy: routing.StrategyPriority,
			Config: routing.PolicyConfig{ExcludedProviders: []string{"psp_b"}}, Version: 1, Active: true,
		},
		{
			ID: merchID, Name: "merchant-prefer-b", Scope: routing.ScopeMerchantMethod, MerchantID: &merchantID,
			PaymentMethod: "card", Strategy: routing.StrategyPriority,
			Config: routing.PolicyConfig{ProviderPriorities: map[string]int{"psp_b": 1, "psp_c": 2}}, Version: 2, Active: true,
		},
	}
	decSafe, err := eng.Evaluate(t.Context(), routing.EvaluationInput{
		Request:    req,
		Policies:   policies,
		Candidates: []routing.ProviderCandidate{baseCandidate("psp_b", 1), cC},
		Now:        now,
	})
	if err != nil {
		t.Fatalf("platform safety eval: %v", err)
	}
	if decSafe.SelectedProvider != "psp_c" {
		t.Fatalf("merchant bypassed platform exclusion: selected=%s", decSafe.SelectedProvider)
	}

	// 3. Weighted strategy: deterministic + matches ~60/30/10 distribution across 1000 payments.
	if err := (routing.PolicyConfig{ProviderWeights: map[string]int{"a": 60, "b": 30}}).Validate(routing.StrategyWeighted); !errors.Is(err, routing.ErrInvalidPolicy) {
		t.Fatalf("expected ErrInvalidPolicy when weights != 100 without NormalizeWeights, got %v", err)
	}
	wPolicy := routing.Policy{
		ID: uuid.New(), Name: "weighted-60-30-10", Scope: routing.ScopeMerchant, MerchantID: &merchantID,
		Strategy: routing.StrategyWeighted, Active: true, Version: 1,
		Config: routing.PolicyConfig{
			ProviderWeights: map[string]int{"psp_a": 60, "psp_b": 30, "psp_c": 10},
		},
	}
	counts := map[string]int{}
	wCands := []routing.ProviderCandidate{baseCandidate("psp_a", 1), cB, cC}
	var firstChoice string
	for i := range 1000 {
		r := req
		r.PaymentID = uuid.New()
		d, err := eng.Evaluate(t.Context(), routing.EvaluationInput{
			Request: r, Policies: []routing.Policy{wPolicy}, Candidates: wCands, Now: now,
		})
		if err != nil {
			t.Fatal(err)
		}
		counts[d.SelectedProvider]++
		if i == 0 {
			firstChoice = d.SelectedProvider
			// Re-evaluating the exact same input must be 100% deterministic.
			dRepeat, _ := eng.Evaluate(t.Context(), routing.EvaluationInput{
				Request: r, Policies: []routing.Policy{wPolicy}, Candidates: wCands, Now: now,
			})
			if dRepeat.SelectedProvider != firstChoice {
				t.Fatalf("weighted routing not deterministic: %s != %s", dRepeat.SelectedProvider, firstChoice)
			}
		}
	}
	if math.Abs(float64(counts["psp_a"])-600) > 65 || math.Abs(float64(counts["psp_b"])-300) > 65 || math.Abs(float64(counts["psp_c"])-100) > 45 {
		t.Fatalf("weighted distribution skewed out of tolerance: %v", counts)
	}

	// 4. Cost-aware strategy using exact configured integer fees; excludes unpriced providers.
	cFeeA := baseCandidate("psp_a", 1)
	cFeeA.Fee = &routing.FeeSchedule{ProviderCode: "psp_a", Currency: "INR", PaymentMethod: "card", PercentageBps: 200, FixedFee: 300} // 5000 + 300 = 5300
	cFeeB := baseCandidate("psp_b", 2)
	cFeeB.Fee = &routing.FeeSchedule{ProviderCode: "psp_b", Currency: "INR", PaymentMethod: "card", PercentageBps: 150, FixedFee: 200} // 3750 + 200 = 3950
	cUnpriced := baseCandidate("psp_c", 1)

	costPolicy := routing.Policy{
		ID: uuid.New(), Name: "cost", Scope: routing.ScopePlatformDefault,
		Strategy: routing.StrategyCost, Active: true, Version: 1,
	}
	decCost, err := eng.Evaluate(t.Context(), routing.EvaluationInput{
		Request: req, Policies: []routing.Policy{costPolicy},
		Candidates: []routing.ProviderCandidate{cFeeA, cFeeB, cUnpriced}, Now: now,
	})
	if err != nil {
		t.Fatalf("cost eval: %v", err)
	}
	if decCost.SelectedProvider != "psp_b" {
		t.Fatalf("cost strategy selected %s, want psp_b", decCost.SelectedProvider)
	}
	// If NO providers have configured fees, cost strategy refuses to fabricate fees.
	if _, err := eng.Evaluate(t.Context(), routing.EvaluationInput{
		Request: req, Policies: []routing.Policy{costPolicy},
		Candidates: []routing.ProviderCandidate{baseCandidate("psp_c", 1)}, Now: now,
	}); !errors.Is(err, routing.ErrNoEligibleProvider) {
		t.Fatalf("expected ErrNoEligibleProvider when all fees absent under cost strategy, got %v", err)
	}

	// 5. Success-rate strategy: Bayesian smoothing prevents 1/1 newcomer beating 495/500 veteran,
	// and customer declines do not penalize infra reliability.
	cVet := baseCandidate("psp_vet", 2)
	cVet.Metrics = routing.ProviderMetricsSnapshot{ProviderCode: "psp_vet", TotalAttempts: 600, SucceededAttempts: 495, FailedAttempts: 5, DeclinedAttempts: 100}
	cNew := baseCandidate("psp_new", 1)
	cNew.Metrics = routing.ProviderMetricsSnapshot{ProviderCode: "psp_new", TotalAttempts: 1, SucceededAttempts: 1, FailedAttempts: 0}
	succPolicy := routing.Policy{
		ID: uuid.New(), Name: "reliability", Scope: routing.ScopePlatformDefault,
		Strategy: routing.StrategySuccessRate, Active: true, Version: 1,
		Config: routing.PolicyConfig{MinSamplesSuccess: 20, PriorSuccessRate: 0.85},
	}
	decSucc, err := eng.Evaluate(t.Context(), routing.EvaluationInput{
		Request: req, Policies: []routing.Policy{succPolicy},
		Candidates: []routing.ProviderCandidate{cVet, cNew}, Now: now,
	})
	if err != nil || decSucc.SelectedProvider != "psp_vet" {
		t.Fatalf("expected veteran psp_vet to beat low-sample 1/1 newcomer, got %s err=%v", decSucc.SelectedProvider, err)
	}

	// 6. Latency strategy: respects minimum sample guard against tiny noisy sample.
	cFastLowSample := baseCandidate("psp_noisy", 1)
	cFastLowSample.Metrics = routing.ProviderMetricsSnapshot{ProviderCode: "psp_noisy", TotalAttempts: 1, P50LatencyMs: 5, P95LatencyMs: 5}
	cEstablished := baseCandidate("psp_steady", 2)
	cEstablished.Metrics = routing.ProviderMetricsSnapshot{ProviderCode: "psp_steady", TotalAttempts: 50, P50LatencyMs: 120, P95LatencyMs: 200}
	latPolicy := routing.Policy{
		ID: uuid.New(), Name: "latency", Scope: routing.ScopePlatformDefault,
		Strategy: routing.StrategyLatency, Active: true, Version: 1,
		Config: routing.PolicyConfig{MinSamplesLatency: 10, TargetLatencyMs: 2500},
	}
	decLat, err := eng.Evaluate(t.Context(), routing.EvaluationInput{
		Request: req, Policies: []routing.Policy{latPolicy},
		Candidates: []routing.ProviderCandidate{cFastLowSample, cEstablished}, Now: now,
	})
	if err != nil || decLat.SelectedProvider != "psp_steady" {
		t.Fatalf("expected steady 200ms established provider to beat 1-sample newcomer, got %s err=%v", decLat.SelectedProvider, err)
	}

	// 7. Hybrid strategy combines multiple signals cleanly.
	cFeeA.Metrics = routing.ProviderMetricsSnapshot{ProviderCode: "psp_a", TotalAttempts: 100, SucceededAttempts: 98, FailedAttempts: 2, P50LatencyMs: 120, P95LatencyMs: 220}
	cFeeB.Metrics = routing.ProviderMetricsSnapshot{ProviderCode: "psp_b", TotalAttempts: 100, SucceededAttempts: 75, FailedAttempts: 25, P50LatencyMs: 600, P95LatencyMs: 1500}
	hybPolicy := routing.Policy{
		ID: uuid.New(), Name: "hybrid", Scope: routing.ScopePlatformDefault,
		Strategy: routing.StrategyHybrid, Active: true, Version: 1,
		Config: routing.PolicyConfig{
			HybridWeights: routing.HybridWeights{Cost: 0.1, Success: 0.5, Latency: 0.2, Health: 0.1, Priority: 0.1},
		},
	}
	decHyb, err := eng.Evaluate(t.Context(), routing.EvaluationInput{
		Request: req, Policies: []routing.Policy{hybPolicy},
		Candidates: []routing.ProviderCandidate{cFeeA, cFeeB}, Now: now,
	})
	if err != nil || decHyb.SelectedProvider != "psp_a" {
		t.Fatalf("expected reliable fast psp_a to win hybrid score, got %s err=%v (%s)", decHyb.SelectedProvider, err, decHyb.SelectionReason)
	}

	// 8. No eligible provider when currency or region unsupported.
	badReq := req
	badReq.Currency = "BRL"
	if _, err := eng.Evaluate(t.Context(), routing.EvaluationInput{
		Request: badReq, Candidates: []routing.ProviderCandidate{cB, cC}, Now: now,
	}); !errors.Is(err, routing.ErrNoEligibleProvider) {
		t.Fatalf("expected ErrNoEligibleProvider for unsupported currency, got %v", err)
	}

	// 9. Region, amount bounds, missing merchant account, high-risk restriction, and capacity filtering.
	cRestricted := baseCandidate("psp_reg", 1)
	cRestricted.Capabilities.SupportedRegions = []string{"US"}
	cRestricted.Capabilities.MinAmount = 500_000
	cRestricted.Capabilities.MaxAmount = 900_000
	cRestricted.Capabilities.MerchantAccountRequired = true
	cRestricted.Capabilities.Restrictions = map[string]any{"max_amount_high_risk": float64(100_000)}
	decRestr, err := eng.Evaluate(t.Context(), routing.EvaluationInput{
		Request:    req,
		Candidates: []routing.ProviderCandidate{cRestricted, cB},
		Now:        now,
	})
	if err != nil || decRestr.SelectedProvider != "psp_b" || len(decRestr.Ineligible) != 1 {
		t.Fatalf("expected cRestricted excluded and psp_b chosen, got %+v err=%v", decRestr, err)
	}

	// High risk amount cap exclusion
	cRisk := baseCandidate("psp_risk", 1)
	cRisk.Capabilities.Restrictions = map[string]any{"max_amount_high_risk": int64(50_000)}
	highRiskReq := req
	highRiskReq.RiskClassification = "high"
	decRisk, err := eng.Evaluate(t.Context(), routing.EvaluationInput{
		Request:    highRiskReq,
		Candidates: []routing.ProviderCandidate{cRisk, cB},
		Now:        now,
	})
	if err != nil || decRisk.SelectedProvider != "psp_b" || decRisk.Ineligible[0].Code != "risk_limit_exceeded" {
		t.Fatalf("expected risk_limit_exceeded exclusion, got %+v err=%v", decRisk, err)
	}

	// Capacity RPM exhaustion exclusion
	cCap := baseCandidate("psp_cap", 1)
	cCap.Capabilities.CapacityPerMinute = 100
	cCap.Metrics.CurrentRPM = 100
	decCap, err := eng.Evaluate(t.Context(), routing.EvaluationInput{
		Request:    req,
		Candidates: []routing.ProviderCandidate{cCap, cB},
		Now:        now,
	})
	if err != nil || decCap.SelectedProvider != "psp_b" || decCap.Ineligible[0].Code != "capacity_exceeded" {
		t.Fatalf("expected capacity_exceeded exclusion, got %+v err=%v", decCap, err)
	}

	// Hybrid with RequireExplicitFees=true excludes unpriced providers.
	hybStrict := routing.Policy{
		ID: uuid.New(), Name: "hybrid-strict", Scope: routing.ScopePlatformDefault,
		Strategy: routing.StrategyHybrid, Active: true, Version: 1,
		Config: routing.PolicyConfig{
			RequireExplicitFees: true,
			HybridWeights:       routing.HybridWeights{Cost: 0.5, Success: 0.5},
		},
	}
	if _, err := eng.Evaluate(t.Context(), routing.EvaluationInput{
		Request: req, Policies: []routing.Policy{hybStrict},
		Candidates: []routing.ProviderCandidate{baseCandidate("psp_unpriced", 1)}, Now: now,
	}); !errors.Is(err, routing.ErrNoEligibleProvider) {
		t.Fatalf("expected ErrNoEligibleProvider when RequireExplicitFees=true and no fees exist, got %v", err)
	}

	// NormalizeWeights=true accepts weights not summing to 100.
	if err := (routing.PolicyConfig{ProviderWeights: map[string]int{"a": 3, "b": 1}, NormalizeWeights: true}).Validate(routing.StrategyWeighted); err != nil {
		t.Fatalf("expected NormalizeWeights=true to validate, got %v", err)
	}
}

func TestMetricsTrackerScopedSnapshotsAndRPM(t *testing.T) {
	mt := routing.NewMetricsTracker(nil)
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	mt.SetClock(func() time.Time { return now })

	// 6 card/INR successes + 2 upi/INR infra failures.
	for range 6 {
		mt.ObserveAttempt("psp_a", provider.EnvironmentSandbox, "card", "INR", "succeeded", provider.FailureNone, 80)
	}
	for range 2 {
		mt.ObserveAttempt("psp_a", provider.EnvironmentSandbox, "upi", "INR", "failed", provider.FailureUnavailable, 400)
	}
	// Customer decline must NOT increment FailedAttempts.
	mt.ObserveAttempt("psp_a", provider.EnvironmentSandbox, "card", "INR", "failed", provider.FailureCustomerDecline, 90)

	cardSnap := mt.SnapshotForScoped("psp_a", provider.EnvironmentSandbox, "card", "INR", "15m", 5)
	if cardSnap.PaymentMethod != "card" || cardSnap.SucceededAttempts != 6 || cardSnap.FailedAttempts != 0 || cardSnap.DeclinedAttempts != 1 {
		t.Fatalf("unexpected scoped card snapshot: %+v", cardSnap)
	}
	// Sparse method (upi has only 2 < 5) falls back to broad provider snapshot.
	upiSnap := mt.SnapshotForScoped("psp_a", provider.EnvironmentSandbox, "upi", "INR", "15m", 5)
	if upiSnap.PaymentMethod != "" || upiSnap.TotalAttempts != 9 || upiSnap.FailedAttempts != 2 {
		t.Fatalf("expected broad fallback snapshot for sparse upi, got %+v", upiSnap)
	}
}

func TestEngineRequiresRecurringCapabilityFiltering(t *testing.T) {
	eng := routing.NewEngine()
	cNonRec := baseCandidate("psp_no_rec", 1)
	cNonRec.Capabilities.SupportsRecurring = false
	cRec := baseCandidate("psp_rec", 2)
	cRec.Capabilities.SupportsRecurring = true

	dec, err := eng.Evaluate(t.Context(), routing.EvaluationInput{
		Request: routing.RoutingRequest{
			PaymentID:         uuid.New(),
			MerchantID:        uuid.New(),
			Amount:            49900,
			Currency:          "INR",
			PaymentMethod:     "card",
			Environment:       provider.EnvironmentSandbox,
			RequiresRecurring: true,
		},
		Candidates: []routing.ProviderCandidate{cNonRec, cRec},
		Now:        time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("recurring evaluate: %v", err)
	}
	if dec.SelectedProvider != "psp_rec" {
		t.Fatalf("selected = %s, want psp_rec", dec.SelectedProvider)
	}
	if len(dec.Ineligible) != 1 || dec.Ineligible[0].Code != "recurring_not_supported" {
		t.Fatalf("expected psp_no_rec excluded for recurring_not_supported, got %+v", dec.Ineligible)
	}
}
