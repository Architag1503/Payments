package subscription

import (
	"testing"
	"time"

	"github.com/fiston-user/payments/internal/provider"
)

func BenchmarkCalendarPeriodAt(b *testing.B) {
	anchor := time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC)
	b.ResetTimer()
	for i := range b.N {
		_ = PeriodAt(anchor, 31, IntervalMonthly, 1, i%24+1)
	}
}

func BenchmarkProrationCalculation(b *testing.B) {
	ps := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	pe := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	ch := ps.Add(15 * 24 * time.Hour)
	b.ResetTimer()
	for range b.N {
		_, _ = CalculateProration(ProrationInput{
			PeriodStart:    ps,
			PeriodEnd:      pe,
			ChangeAt:       ch,
			OldAmountMinor: 49900,
			NewAmountMinor: 199900,
			Currency:       "INR",
		})
	}
}

func BenchmarkRetryDecisionEvaluation(b *testing.B) {
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	pol := DefaultRetryPolicy()
	b.ResetTimer()
	for range b.N {
		_ = EvaluateRetryDecision(now, pol, 1, provider.FailureCustomerDecline, provider.OutcomeConfirmedFailure, "insufficient_funds", "declined")
	}
}
