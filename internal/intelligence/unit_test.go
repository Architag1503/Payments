package intelligence

import (
	"math"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestResolveReportingWindow_LeapYearsMonthsDSTAndFiscalYear(t *testing.T) {
	// 1. Leap year Feb 2024 vs Non-leap Feb 2023.
	leapNow := time.Date(2024, 3, 15, 10, 0, 0, 0, time.UTC)
	wLeap, err := ResolveReportingWindow(leapNow, PeriodPreviousMonth, "UTC", 1, nil, nil)
	if err != nil {
		t.Fatalf("leap prev month err = %v", err)
	}
	if wLeap.DaysCount != 29 || wLeap.StartUTC != time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC) || wLeap.EndUTC != time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC) {
		t.Fatalf("unexpected leap feb window: %+v", wLeap)
	}

	nonLeapNow := time.Date(2023, 3, 31, 23, 0, 0, 0, time.UTC)
	wNonLeap, err := ResolveReportingWindow(nonLeapNow, PeriodPreviousMonth, "UTC", 1, nil, nil)
	if err != nil {
		t.Fatalf("non-leap prev month err = %v", err)
	}
	if wNonLeap.DaysCount != 28 {
		t.Fatalf("non-leap prev month days = %d, want 28", wNonLeap.DaysCount)
	}

	// 2. DST spring-forward day in America/New_York (2026-03-08 is 23h long, 2026-03-08T05:00Z -> 2026-03-09T04:00Z).
	dstDay := time.Date(2026, 3, 8, 18, 0, 0, 0, time.UTC)
	wDST, err := ResolveReportingWindow(dstDay, PeriodToday, "America/New_York", 1, nil, nil)
	if err != nil {
		t.Fatalf("dst today err = %v", err)
	}
	if dur := wDST.EndUTC.Sub(wDST.StartUTC); dur != 23*time.Hour {
		t.Fatalf("DST spring-forward day duration = %v, want 23h", dur)
	}

	// 3. Asia/Kolkata midnight boundary (+05:30).
	istInstant := time.Date(2026, 6, 1, 20, 0, 0, 0, time.UTC) // 2026-06-02 01:30 IST
	wIST, err := ResolveReportingWindow(istInstant, PeriodToday, "Asia/Kolkata", 4, nil, nil)
	if err != nil {
		t.Fatalf("ist today err = %v", err)
	}
	wantISTStart := time.Date(2026, 6, 1, 18, 30, 0, 0, time.UTC) // 2026-06-02 00:00 IST
	if !wIST.StartUTC.Equal(wantISTStart) {
		t.Fatalf("IST startUTC = %s, want %s", wIST.StartUTC, wantISTStart)
	}

	// 4. Indian Fiscal Year boundary (April start): Jan 2026 belongs to FY starting April 1, 2025.
	fyJan := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC)
	wFY, err := ResolveReportingWindow(fyJan, PeriodCurrentYear, "UTC", 4, nil, nil)
	if err != nil {
		t.Fatalf("fiscal year err = %v", err)
	}
	if wFY.StartUTC != time.Date(2025, 4, 1, 0, 0, 0, 0, time.UTC) || wFY.EndUTC != time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC) {
		t.Fatalf("fiscal year window mismatch: %+v", wFY)
	}

	// 5. Invalid timezone & oversized custom range rejected cleanly.
	if _, err := ResolveReportingWindow(leapNow, PeriodToday, "Mars/Phobos", 1, nil, nil); err == nil {
		t.Fatal("expected invalid timezone error")
	}
	from := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	to := from.Add(400 * 24 * time.Hour)
	if _, err := ResolveReportingWindow(leapNow, PeriodCustom, "UTC", 1, &from, &to); err == nil {
		t.Fatal("expected oversized range rejection")
	}
}

func TestComputeComparison_ZeroAndInsufficientDataSafety(t *testing.T) {
	cZero := ComputeComparison(12500, 0, true)
	if !cZero.InsufficientData || cZero.TrendDirection != "insufficient_data" || cZero.PercentageDiff != nil || cZero.PercentageDiffBps != nil {
		t.Fatalf("zero denominator must report insufficient_data without pct: %+v", cZero)
	}
	cNoHist := ComputeComparison(12500, 5000, false)
	if !cNoHist.InsufficientData || cNoHist.TrendDirection != "insufficient_data" {
		t.Fatalf("expected insufficient_data when history missing: %+v", cNoHist)
	}
	cUp := ComputeComparison(15000, 10000, true)
	if cUp.TrendDirection != "up" || cUp.AbsoluteDiffMinor != 5000 || cUp.PercentageDiff == nil || *cUp.PercentageDiff != 50.0 || math.IsNaN(*cUp.PercentageDiff) || math.IsInf(*cUp.PercentageDiff, 0) {
		t.Fatalf("unexpected up comparison: %+v", cUp)
	}
	cDown := ComputeComparison(5000, 10000, true)
	if cDown.TrendDirection != "down" || cDown.AbsoluteDiffMinor != -5000 || cDown.PercentageDiff == nil || *cDown.PercentageDiff != -50.0 {
		t.Fatalf("unexpected down comparison: %+v", cDown)
	}
}

func TestMultiCurrencyConversionAndSanitizers(t *testing.T) {
	// 100.00 USD (10000 cents) -> INR at exact rate 85.5000 (855000000000 scaled 10 decimals) = 8550.00 INR (855000 paise).
	inrMinor, err := ConvertMinorWithRate(10000, "USD", "INR", 855_000_000_000)
	if err != nil || inrMinor != 855000 {
		t.Fatalf("USD->INR conversion = %d err=%v, want 855000", inrMinor, err)
	}
	negMinor, err := ConvertMinorWithRate(-10000, "USD", "INR", 855_000_000_000)
	if err != nil || negMinor != -855000 {
		t.Fatalf("negative conversion = %d err=%v, want -855000", negMinor, err)
	}
	if _, err := ConvertMinorWithRate(100, "USD", "INR", 0); err == nil {
		t.Fatal("expected error for zero rate")
	}

	// Sensitive data guards.
	if err := ValidateNoSensitiveData("Monthly Groceries Budget ₹20,000"); err != nil {
		t.Fatalf("clean string rejected: %v", err)
	}
	for _, bad := range []string{"card 4111111111111111 paid", "cvv=456", "sk_live=secret123"} {
		if err := ValidateNoSensitiveData(bad); err == nil {
			t.Fatalf("expected rejection for %q", bad)
		}
	}

	// CSV formula injection defense.
	if got := safeCSVCell("=cmd|'/C calc'!A0"); got != "'=cmd|'/C calc'!A0" {
		t.Fatalf("CSV formula not neutralized: %q", got)
	}
	if got := safeCSVCell("+1+2"); got != "'+1+2" {
		t.Fatalf("CSV plus formula not neutralized: %q", got)
	}

	// Budget threshold deduplication & sorting.
	ths, err := normalizeAlertThresholds([]int32{90, 50, 90, 75})
	if err != nil || len(ths) != 3 || ths[0] != 50 || ths[1] != 75 || ths[2] != 90 {
		t.Fatalf("unexpected thresholds: %v err=%v", ths, err)
	}

	// Fact state transitions.
	if !shouldTransitionFact("pending", "completed") || shouldTransitionFact("completed", "pending") || shouldTransitionFact("completed", "failed") {
		t.Fatal("fact state transition matrix violated")
	}

	// Rule matcher check.
	mid := uuid.New()
	rule := CategorizationRuleDTO{
		MatchMerchantID:          &mid,
		MatchSourceType:          "payment",
		MatchDescriptionContains: "supermarket",
	}
	if !ruleMatches(rule, SanitizedClassifyInput{
		MerchantID:  mid,
		SourceType:  "payment",
		Description: "Organic Supermarket Order",
	}, nil) {
		t.Fatal("expected deterministic rule to match")
	}
}
