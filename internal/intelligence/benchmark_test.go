package intelligence

import (
	"testing"
	"time"

	"github.com/google/uuid"
)

func BenchmarkResolveReportingWindow(b *testing.B) {
	now := time.Date(2026, 3, 8, 18, 0, 0, 0, time.UTC)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, err := ResolveReportingWindow(now, PeriodCurrentMonth, "Asia/Kolkata", 4, nil, nil)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkConvertMinorWithRate(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_, err := ConvertMinorWithRate(125_000, "USD", "INR", 855_000_000_000)
		if err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDeterministicRuleMatch(b *testing.B) {
	mid := uuid.New()
	rule := CategorizationRuleDTO{
		MatchMerchantID:          &mid,
		MatchSourceType:          "payment",
		MatchPaymentMethod:       "paynest_wallet",
		MatchDescriptionContains: "supermarket",
	}
	in := SanitizedClassifyInput{
		MerchantID:    mid,
		SourceType:    "payment",
		PaymentMethod: "paynest_wallet",
		Description:   "Weekly organic supermarket order",
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if !ruleMatches(rule, in, nil) {
			b.Fatal("expected match")
		}
	}
}
