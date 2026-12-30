package subscription

import (
	"context"
	"testing"
	"time"

	"github.com/fiston-user/payments/internal/provider"
)

func TestCalendarBoundariesAndLeapYears(t *testing.T) {
	// Jan 31 monthly anchor must clamp to Feb 28 (non-leap), then restore Mar 31, then clamp Apr 30.
	anchor := time.Date(2026, 1, 31, 14, 30, 0, 0, time.UTC)
	anchorDay := 31

	p1 := NextPeriodEnd(anchor, anchorDay, anchor, IntervalMonthly, 1)
	if want := time.Date(2026, 2, 28, 14, 30, 0, 0, time.UTC); !p1.Equal(want) {
		t.Fatalf("period 1 end = %s, want %s", p1, want)
	}
	p2 := NextPeriodEnd(anchor, anchorDay, p1, IntervalMonthly, 1)
	if want := time.Date(2026, 3, 31, 14, 30, 0, 0, time.UTC); !p2.Equal(want) {
		t.Fatalf("period 2 end = %s, want %s (anchor should restore to 31st)", p2, want)
	}
	p3 := NextPeriodEnd(anchor, anchorDay, p2, IntervalMonthly, 1)
	if want := time.Date(2026, 4, 30, 14, 30, 0, 0, time.UTC); !p3.Equal(want) {
		t.Fatalf("period 3 end = %s, want %s", p3, want)
	}

	// Leap year Feb 29 annual anchor: clamps to Feb 28 in non-leap years, restores Feb 29 in 2028.
	leapAnchor := time.Date(2024, 2, 29, 9, 0, 0, 0, time.UTC)
	y1 := NextPeriodEnd(leapAnchor, 29, leapAnchor, IntervalAnnually, 1)
	if want := time.Date(2025, 2, 28, 9, 0, 0, 0, time.UTC); !y1.Equal(want) {
		t.Fatalf("leap year+1 = %s, want %s", y1, want)
	}
	y2 := NextPeriodEnd(leapAnchor, 29, y1, IntervalAnnually, 1)
	y3 := NextPeriodEnd(leapAnchor, 29, y2, IntervalAnnually, 1)
	y4 := NextPeriodEnd(leapAnchor, 29, y3, IntervalAnnually, 1)
	if want := time.Date(2028, 2, 29, 9, 0, 0, 0, time.UTC); !y4.Equal(want) {
		t.Fatalf("leap year+4 = %s, want %s", y4, want)
	}

	// Quarterly and semi-annual calendar boundaries must use exact months, NOT fixed 30 days.
	qAnchor := time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)
	q1 := NextPeriodEnd(qAnchor, 15, qAnchor, IntervalQuarterly, 1)
	if want := time.Date(2026, 4, 15, 0, 0, 0, 0, time.UTC); !q1.Equal(want) {
		t.Fatalf("quarterly = %s, want %s", q1, want)
	}
	s1 := NextPeriodEnd(qAnchor, 15, qAnchor, IntervalSemiAnnually, 1)
	if want := time.Date(2026, 7, 15, 0, 0, 0, 0, time.UTC); !s1.Equal(want) {
		t.Fatalf("semi_annually = %s, want %s", s1, want)
	}
}

func TestProrationExactMinorUnitArithmetic(t *testing.T) {
	ps := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	pe := time.Date(2026, 1, 31, 0, 0, 0, 0, time.UTC)
	mid := time.Date(2026, 1, 16, 0, 0, 0, 0, time.UTC) // exactly half of 30 days

	res, err := CalculateProration(ProrationInput{
		PeriodStart:    ps,
		PeriodEnd:      pe,
		ChangeAt:       mid,
		OldAmountMinor: 10000, // 100.00
		NewAmountMinor: 20000, // 200.00
		Currency:       "INR",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.UnusedCreditMinor != 5000 || res.NewChargeMinor != 10000 || res.NetAmountMinor != 5000 {
		t.Fatalf("unexpected half-period upgrade proration: %+v", res)
	}

	// Same price mid-cycle must yield zero net delta cleanly.
	sameRes, err := CalculateProration(ProrationInput{
		PeriodStart:    ps,
		PeriodEnd:      pe,
		ChangeAt:       ps.Add(10*24*time.Hour + 7*time.Hour),
		OldAmountMinor: 49900,
		NewAmountMinor: 49900,
		Currency:       "INR",
	})
	if err != nil {
		t.Fatal(err)
	}
	if sameRes.NetAmountMinor != 0 {
		t.Fatalf("expected zero net delta on identical plan amounts, got %+v", sameRes)
	}
}

func TestTaxAndRetryEvaluation(t *testing.T) {
	res, err := (NoTaxCalculator{}).CalculateTax(context.Background(), TaxInput{SubtotalMinor: 49900})
	if err != nil || res.TaxMinor != 0 {
		t.Fatalf("NoTaxCalculator failed: %+v err=%v", res, err)
	}
	if _, err := (ConfiguredTaxCalculator{}).CalculateTax(context.Background(), TaxInput{
		SubtotalMinor: 49900, TaxMode: "exclusive",
	}); err == nil {
		t.Fatal("expected ConfiguredTaxCalculator to reject unconfigured exclusive tax rate")
	}
	exTax, err := (ConfiguredTaxCalculator{}).CalculateTax(context.Background(), TaxInput{
		SubtotalMinor: 10000, TaxMode: "exclusive", TaxConfigRef: "MERCH_TAX_REF_1", TaxRateBps: 1800,
	})
	if err != nil || exTax.TaxMinor != 1800 {
		t.Fatalf("expected 1800 minor tax for explicit configured rule, got %+v err=%v", exTax, err)
	}

	now := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	pol := DefaultRetryPolicy()

	// Retry 1 scheduled +1d for customer decline / insufficient funds.
	r1 := EvaluateRetryDecision(now, pol, 1, provider.FailureCustomerDecline, provider.OutcomeConfirmedFailure, "insufficient_funds", "insufficient balance")
	if !r1.Retryable || r1.NextRetryAt == nil || !r1.NextRetryAt.Equal(now.Add(24*time.Hour)) {
		t.Fatalf("expected retry 1 in 24h, got %+v", r1)
	}

	// Revoked mandate MUST NOT retry blindly.
	rRev := EvaluateRetryDecision(now, pol, 1, provider.FailureCustomerDecline, provider.OutcomeConfirmedFailure, "revoked_mandate", "mandate revoked")
	if rRev.Retryable || rRev.RequiresReconcile {
		t.Fatalf("revoked_mandate must never schedule retry: %+v", rRev)
	}

	// Ambiguous timeout MUST demand upstream verification before retrying.
	rAmb := EvaluateRetryDecision(now, pol, 1, provider.FailureTimeout, provider.OutcomeUnknownTimeout, "ambiguous_timeout", "timed out")
	if rAmb.Retryable || !rAmb.RequiresReconcile {
		t.Fatalf("ambiguous_timeout must require reconcile and block retry: %+v", rAmb)
	}
}
