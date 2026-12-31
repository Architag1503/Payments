package escrow

import (
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestSplitEngine_PercentageExactAndRemainderPolicies(t *testing.T) {
	t.Parallel()
	benA := uuid.MustParse("00000000-0000-0000-0000-00000000000a")
	benB := uuid.MustParse("00000000-0000-0000-0000-00000000000b")
	benM := uuid.MustParse("00000000-0000-0000-0000-00000000000c")

	// Scenario 3: INR 10,000.00 (1,000,000 paise) split 50% / 30% / 20%.
	spec503020 := SplitSpec{
		Currency:        "INR",
		RoundingMode:    RoundingFloorWithRemainder,
		RemainderPolicy: RemainderFirstPriority,
		Rules: []SplitSpecRule{
			{BeneficiaryID: benA, BeneficiaryType: "vendor", SettlementMode: "wallet", Currency: "INR", AllocationType: "percentage", PercentageBps: 5000, Priority: 1},
			{BeneficiaryID: benB, BeneficiaryType: "partner", SettlementMode: "provider_payout", Currency: "INR", AllocationType: "percentage", PercentageBps: 3000, Priority: 2},
			{BeneficiaryID: benM, BeneficiaryType: "merchant", SettlementMode: "wallet", Currency: "INR", AllocationType: "percentage", PercentageBps: 2000, Priority: 3},
		},
	}
	res, err := CalculateSplit(spec503020, 1000000)
	if err != nil {
		t.Fatalf("CalculateSplit 50/30/20: %v", err)
	}
	if res.DistributableAmount != 1000000 || res.RemainderMinorUnits != 0 || len(res.Allocations) != 3 {
		t.Fatalf("unexpected summary: %+v", res)
	}
	if res.Allocations[0].Amount != 500000 || res.Allocations[1].Amount != 300000 || res.Allocations[2].Amount != 200000 {
		t.Fatalf("unexpected 50/30/20 amounts: %+v", res.Allocations)
	}

	// Deterministic 3-way split on 100 minor units (INR 1.00) with rounding dust -> first_priority vs largest_share.
	thirds := SplitSpec{
		Currency:        "USD",
		RoundingMode:    RoundingFloorWithRemainder,
		RemainderPolicy: RemainderFirstPriority,
		Rules: []SplitSpecRule{
			{BeneficiaryID: benA, BeneficiaryType: "vendor", SettlementMode: "wallet", Currency: "USD", AllocationType: "percentage", PercentageExact: "33.3333", Priority: 1},
			{BeneficiaryID: benB, BeneficiaryType: "vendor", SettlementMode: "wallet", Currency: "USD", AllocationType: "percentage", PercentageExact: "33.3333", Priority: 2},
			{BeneficiaryID: benM, BeneficiaryType: "merchant", SettlementMode: "wallet", Currency: "USD", AllocationType: "remainder", Priority: 3},
		},
	}
	r3, err := CalculateSplit(thirds, 100)
	if err != nil {
		t.Fatalf("CalculateSplit thirds: %v", err)
	}
	var sum int64
	for _, a := range r3.Allocations {
		sum += a.Amount
	}
	if sum != 100 {
		t.Fatalf("sum = %d, want 100", sum)
	}
	if r3.Allocations[0].Amount != 33 || r3.Allocations[1].Amount != 33 || r3.Allocations[2].Amount != 34 {
		t.Fatalf("unexpected thirds remainder allocation: %+v", r3.Allocations)
	}

	// RemainderLargestShare ties broken deterministically by (fractional remainder DESC, share DESC, priority ASC, ID ASC).
	largestSpec := SplitSpec{
		Currency:        "USD",
		RoundingMode:    RoundingFloorWithRemainder,
		RemainderPolicy: RemainderLargestShare,
		Rules: []SplitSpecRule{
			{BeneficiaryID: benB, BeneficiaryType: "vendor", SettlementMode: "wallet", Currency: "USD", AllocationType: "percentage", PercentageBps: 5000, Priority: 2},
			{BeneficiaryID: benA, BeneficiaryType: "vendor", SettlementMode: "wallet", Currency: "USD", AllocationType: "percentage", PercentageBps: 5000, Priority: 1},
		},
	}
	rl, err := CalculateSplit(largestSpec, 101)
	if err != nil {
		t.Fatalf("CalculateSplit largest share: %v", err)
	}
	if rl.Allocations[0].BeneficiaryID == nil || *rl.Allocations[0].BeneficiaryID != benA {
		t.Fatalf("expected benA priority 1 first: %+v", rl.Allocations)
	}
	if rl.Allocations[0].Amount != 51 || rl.Allocations[1].Amount != 50 {
		t.Fatalf("largest_share tiebreak want 51/50, got %d/%d", rl.Allocations[0].Amount, rl.Allocations[1].Amount)
	}
}

func TestSplitEngine_FixedMixedFeesAndZeroDecimalCurrency(t *testing.T) {
	t.Parallel()
	benA := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	benB := uuid.MustParse("00000000-0000-0000-0000-000000000002")
	benM := uuid.MustParse("00000000-0000-0000-0000-000000000003")

	// Platform fee 250 bps (2.5%) + fixed 1000 minor + fixed 20000 + percentage 60% of remaining + remainder.
	mixed := SplitSpec{
		Currency:               "INR",
		PlatformFeeBps:         250,
		PlatformFeeFixedMinor:  1000,
		PlatformFeeMode:        PlatformFeeDeductBeforeSplit,
		RoundingMode:           RoundingFloorWithRemainder,
		RemainderPolicy:        RemainderDesignatedBeneficiary,
		RemainderBeneficiaryID: &benM,
		Rules: []SplitSpecRule{
			{BeneficiaryID: benA, BeneficiaryType: "vendor", SettlementMode: "wallet", AllocationType: "fixed", FixedAmountMinor: 20000, Priority: 1},
			{BeneficiaryID: benB, BeneficiaryType: "partner", SettlementMode: "provider_payout", AllocationType: "percentage", PercentageBps: 6000, Priority: 2},
			{BeneficiaryID: benM, BeneficiaryType: "merchant", SettlementMode: "wallet", AllocationType: "remainder", Priority: 3},
		},
	}
	res, err := CalculateSplit(mixed, 100000)
	if err != nil {
		t.Fatalf("mixed split failed: %v", err)
	}
	// Fee: 2.5% of 100000 = 2500 + 1000 = 3500. Distributable = 96500.
	// Fixed benA = 20000. Percentage base = 76500. 60% = 45900. Remainder benM = 30600.
	if res.PlatformFeeAmount != 3500 || res.DistributableAmount != 96500 {
		t.Fatalf("unexpected fee/distributable: %+v", res)
	}
	var sum int64
	for _, a := range res.Allocations {
		sum += a.Amount
	}
	if sum != 100000 {
		t.Fatalf("conservation invariant failed: sum=%d != gross=100000", sum)
	}
	if res.Allocations[0].Amount != 20000 || res.Allocations[1].Amount != 45900 || res.Allocations[2].Amount != 30600 || res.Allocations[3].Amount != 3500 {
		t.Fatalf("unexpected mixed amounts: %+v", res.Allocations)
	}

	// Zero-decimal currency (JPY) minor-unit arithmetic check.
	jpy := SplitSpec{
		Currency:        "JPY",
		RoundingMode:    RoundingHalfUpWithRemainder,
		RemainderPolicy: RemainderMerchant,
		Rules: []SplitSpecRule{
			{BeneficiaryID: benA, BeneficiaryType: "vendor", SettlementMode: "wallet", AllocationType: "percentage", PercentageBps: 3333, Priority: 1},
			{BeneficiaryID: benB, BeneficiaryType: "vendor", SettlementMode: "wallet", AllocationType: "percentage", PercentageBps: 3333, Priority: 2},
			{BeneficiaryID: benM, BeneficiaryType: "merchant", SettlementMode: "wallet", AllocationType: "remainder", Priority: 3},
		},
	}
	rj, err := CalculateSplit(jpy, 1001)
	if err != nil {
		t.Fatalf("JPY split failed: %v", err)
	}
	var jSum int64
	for _, a := range rj.Allocations {
		jSum += a.Amount
	}
	if jSum != 1001 {
		t.Fatalf("JPY conservation sum = %d, want 1001", jSum)
	}
}

func TestSplitEngine_InvalidAndOverAllocationRejected(t *testing.T) {
	t.Parallel()
	benA := uuid.New()
	benB := uuid.New()

	cases := []struct {
		name  string
		spec  SplitSpec
		gross int64
		want  error
	}{
		{
			name:  "empty rules",
			gross: 1000,
			spec:  SplitSpec{Currency: "INR"},
			want:  ErrInvalidSplitConfig,
		},
		{
			name:  "percentage sum exceeds 100%",
			gross: 1000,
			spec: SplitSpec{
				Currency: "INR",
				Rules: []SplitSpecRule{
					{BeneficiaryID: benA, AllocationType: "percentage", PercentageBps: 6000},
					{BeneficiaryID: benB, AllocationType: "percentage", PercentageBps: 5000},
				},
			},
			want: ErrInvalidSplitConfig,
		},
		{
			name:  "percentage sum under 100% without remainder policy",
			gross: 1000,
			spec: SplitSpec{
				Currency:        "INR",
				RemainderPolicy: RemainderFirstPriority,
				Rules: []SplitSpecRule{
					{BeneficiaryID: benA, AllocationType: "percentage", PercentageBps: 4000},
					{BeneficiaryID: benB, AllocationType: "percentage", PercentageBps: 4000},
				},
			},
			want: ErrInvalidSplitConfig,
		},
		{
			name:  "duplicate beneficiary",
			gross: 1000,
			spec: SplitSpec{
				Currency: "INR",
				Rules: []SplitSpecRule{
					{BeneficiaryID: benA, AllocationType: "percentage", PercentageBps: 5000},
					{BeneficiaryID: benA, AllocationType: "percentage", PercentageBps: 5000},
				},
			},
			want: ErrInvalidSplitConfig,
		},
		{
			name:  "fixed over-allocation",
			gross: 5000,
			spec: SplitSpec{
				Currency: "INR",
				Rules: []SplitSpecRule{
					{BeneficiaryID: benA, AllocationType: "fixed", FixedAmountMinor: 3000},
					{BeneficiaryID: benB, AllocationType: "fixed", FixedAmountMinor: 2500},
				},
			},
			want: ErrOverAllocation,
		},
		{
			name:  "exact_match under-allocation",
			gross: 5000,
			spec: SplitSpec{
				Currency:        "INR",
				RemainderPolicy: RemainderExactMatch,
				Rules: []SplitSpecRule{
					{BeneficiaryID: benA, AllocationType: "fixed", FixedAmountMinor: 4000},
				},
			},
			want: ErrUnderAllocation,
		},
		{
			name:  "currency mismatch",
			gross: 5000,
			spec: SplitSpec{
				Currency: "INR",
				Rules: []SplitSpecRule{
					{BeneficiaryID: benA, Currency: "USD", AllocationType: "remainder"},
				},
			},
			want: ErrInvalidSplitConfig,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := CalculateSplit(tc.spec, tc.gross)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got err = %v, want %v", err, tc.want)
			}
		})
	}
}
