package routing_test

import (
	"testing"
	"time"

	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/routing"
	"github.com/google/uuid"
)

func benchmarkInput(strategy routing.Strategy) routing.EvaluationInput {
	merchantID := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	cands := []routing.ProviderCandidate{
		{
			Capabilities: provider.ProviderCapabilities{
				ProviderCode: "sandbox_a", SupportedCurrencies: []string{"INR", "USD"}, SupportedMethods: []string{"card", "upi"},
				SupportedRegions: []string{"GLOBAL", "IN"}, MinAmount: 50, MaxAmount: 100_000_000, Environment: "sandbox", Enabled: true, Priority: 1, CapacityPerMinute: 1000,
			},
			Circuit: routing.CircuitSnapshot{ProviderCode: "sandbox_a", State: routing.CircuitClosed},
			Metrics: routing.ProviderMetricsSnapshot{ProviderCode: "sandbox_a", TotalAttempts: 200, SucceededAttempts: 196, FailedAttempts: 4, P50LatencyMs: 65, P95LatencyMs: 140, CurrentRPM: 120},
			Fee:     &routing.FeeSchedule{ProviderCode: "sandbox_a", Currency: "INR", PaymentMethod: "card", PercentageBps: 200, FixedFee: 300},
		},
		{
			Capabilities: provider.ProviderCapabilities{
				ProviderCode: "sandbox_b", SupportedCurrencies: []string{"INR", "USD"}, SupportedMethods: []string{"card", "upi"},
				SupportedRegions: []string{"GLOBAL", "IN"}, MinAmount: 50, MaxAmount: 100_000_000, Environment: "sandbox", Enabled: true, Priority: 2, CapacityPerMinute: 1000,
			},
			Circuit: routing.CircuitSnapshot{ProviderCode: "sandbox_b", State: routing.CircuitClosed},
			Metrics: routing.ProviderMetricsSnapshot{ProviderCode: "sandbox_b", TotalAttempts: 200, SucceededAttempts: 190, FailedAttempts: 10, P50LatencyMs: 95, P95LatencyMs: 210, CurrentRPM: 80},
			Fee:     &routing.FeeSchedule{ProviderCode: "sandbox_b", Currency: "INR", PaymentMethod: "card", PercentageBps: 150, FixedFee: 200},
		},
		{
			Capabilities: provider.ProviderCapabilities{
				ProviderCode: "sandbox_c", SupportedCurrencies: []string{"USD", "EUR"}, SupportedMethods: []string{"card"},
				SupportedRegions: []string{"US", "EU"}, MinAmount: 100, MaxAmount: 50_000_000, Environment: "sandbox", Enabled: true, Priority: 3, CapacityPerMinute: 500,
			},
			Circuit: routing.CircuitSnapshot{ProviderCode: "sandbox_c", State: routing.CircuitClosed},
		},
		{
			Capabilities: provider.ProviderCapabilities{
				ProviderCode: "sandbox_d", SupportedCurrencies: []string{"INR", "USD"}, SupportedMethods: []string{"card", "upi"},
				SupportedRegions: []string{"GLOBAL", "IN"}, MinAmount: 50, MaxAmount: 100_000_000, Environment: "sandbox", Enabled: true, Priority: 4, CapacityPerMinute: 1000,
			},
			Circuit: routing.CircuitSnapshot{ProviderCode: "sandbox_d", State: routing.CircuitOpen},
		},
		{
			Capabilities: provider.ProviderCapabilities{
				ProviderCode: "sandbox", SupportedCurrencies: []string{"INR", "USD"}, SupportedMethods: []string{"card", "upi"},
				SupportedRegions: []string{"GLOBAL", "IN"}, MinAmount: 50, MaxAmount: 100_000_000, Environment: "sandbox", Enabled: true, Priority: 5, CapacityPerMinute: 1000,
			},
			Circuit: routing.CircuitSnapshot{ProviderCode: "sandbox", State: routing.CircuitClosed},
			Metrics: routing.ProviderMetricsSnapshot{ProviderCode: "sandbox", TotalAttempts: 100, SucceededAttempts: 99, FailedAttempts: 1, P50LatencyMs: 110, P95LatencyMs: 250, CurrentRPM: 30},
			Fee:     &routing.FeeSchedule{ProviderCode: "sandbox", Currency: "INR", PaymentMethod: "card", PercentageBps: 180, FixedFee: 250},
		},
	}
	pol := routing.Policy{
		ID: uuid.MustParse("22222222-2222-2222-2222-222222222222"), Name: "bench-" + string(strategy), Scope: routing.ScopePlatformDefault,
		Strategy: strategy, Active: true, Version: 1,
		Config: routing.PolicyConfig{
			ProviderWeights: map[string]int{"sandbox_a": 60, "sandbox_b": 30, "sandbox": 10},
			HybridWeights:   routing.HybridWeights{Cost: 0.25, Success: 0.35, Latency: 0.20, Health: 0.15, Priority: 0.05},
		},
	}
	return routing.EvaluationInput{
		Request: routing.RoutingRequest{
			PaymentID: uuid.New(), MerchantID: merchantID, Amount: 250_000, Currency: "INR",
			PaymentMethod: "card", Region: "IN", Environment: "sandbox", CorrelationID: "bench",
		},
		Policies:   []routing.Policy{pol},
		Candidates: cands,
		Now:        now,
	}
}

func BenchmarkEngineEvaluatePriority(b *testing.B) {
	eng := routing.NewEngine()
	in := benchmarkInput(routing.StrategyPriority)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := eng.Evaluate(b.Context(), in); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEngineEvaluateWeighted(b *testing.B) {
	eng := routing.NewEngine()
	in := benchmarkInput(routing.StrategyWeighted)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := eng.Evaluate(b.Context(), in); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEngineEvaluateHybrid(b *testing.B) {
	eng := routing.NewEngine()
	in := benchmarkInput(routing.StrategyHybrid)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := eng.Evaluate(b.Context(), in); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkEngineEvaluateConcurrentHybrid(b *testing.B) {
	eng := routing.NewEngine()
	in := benchmarkInput(routing.StrategyHybrid)
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := eng.Evaluate(b.Context(), in); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkMetricsSnapshotForScoped(b *testing.B) {
	mt := routing.NewMetricsTracker(nil)
	for i := range 200 {
		mt.ObserveAttempt("sandbox_a", "sandbox", "card", "INR", "succeeded", provider.FailureNone, 40+i%100)
	}
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			snap := mt.SnapshotForScoped("sandbox_a", "sandbox", "card", "INR", "15m", 5)
			if snap.TotalAttempts == 0 {
				b.Fatal("expected samples")
			}
		}
	})
}
