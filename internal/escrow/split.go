package escrow

import (
	"fmt"
	"math/big"
	"sort"
	"strings"

	"github.com/fiston-user/payments/internal/fx"
	"github.com/google/uuid"
)

// Platform fee modes.
const (
	PlatformFeeNone              = "none"
	PlatformFeeDeductBeforeSplit = "deduct_before_split"
	PlatformFeeAllocateInSplit   = "allocate_in_split"
)

// Remainder distribution policies.
const (
	RemainderFirstPriority         = "first_priority"
	RemainderLargestShare          = "largest_share"
	RemainderDesignatedBeneficiary = "designated_beneficiary"
	RemainderMerchant              = "merchant"
	RemainderExactMatch            = "exact_match"
)

// Rounding modes for percentage allocations.
const (
	RoundingFloorWithRemainder  = "floor_with_remainder"
	RoundingHalfUpWithRemainder = "half_up_with_remainder"
)

// SplitSpec is the pure domain representation of a versioned split configuration.
type SplitSpec struct {
	SplitConfigID          uuid.UUID       `json:"split_config_id"`
	Version                int32           `json:"version"`
	Currency               string          `json:"currency"`
	PlatformFeeBps         int32           `json:"platform_fee_bps"`
	PlatformFeeFixedMinor  int64           `json:"platform_fee_fixed_minor"`
	PlatformFeeMode        string          `json:"platform_fee_mode"`
	RemainderPolicy        string          `json:"remainder_policy"`
	RemainderBeneficiaryID *uuid.UUID      `json:"remainder_beneficiary_id,omitempty"`
	RoundingMode           string          `json:"rounding_mode"`
	MerchantBeneficiaryID  *uuid.UUID      `json:"merchant_beneficiary_id,omitempty"`
	MerchantWalletID       uuid.UUID       `json:"merchant_wallet_id,omitempty"`
	Rules                  []SplitSpecRule `json:"rules"`
}

// SplitSpecRule represents a single validated beneficiary split rule.
type SplitSpecRule struct {
	BeneficiaryID    uuid.UUID  `json:"beneficiary_id"`
	BeneficiaryType  string     `json:"beneficiary_type"`
	SettlementMode   string     `json:"settlement_mode"`
	TargetWalletID   *uuid.UUID `json:"target_wallet_id,omitempty"`
	Currency         string     `json:"currency"`
	AllocationType   string     `json:"allocation_type"` // percentage | fixed | remainder
	PercentageBps    int32      `json:"percentage_bps,omitempty"`
	PercentageExact  string     `json:"percentage_exact,omitempty"`
	FixedAmountMinor int64      `json:"fixed_amount_minor,omitempty"`
	Priority         int32      `json:"priority"`
}

// CalculatedAllocation is the deterministic output for a single recipient.
type CalculatedAllocation struct {
	BeneficiaryID   *uuid.UUID `json:"beneficiary_id,omitempty"`
	BeneficiaryType string     `json:"beneficiary_type"`
	SettlementMode  string     `json:"settlement_mode"` // wallet | provider_payout | platform_fee
	TargetWalletID  *uuid.UUID `json:"target_wallet_id,omitempty"`
	AllocationType  string     `json:"allocation_type"`
	AllocationValue string     `json:"allocation_value"`
	Amount          int64      `json:"amount"`
	Currency        string     `json:"currency"`
	Priority        int32      `json:"priority"`
	IsRemainder     bool       `json:"is_remainder"`
}

// SplitCalculationResult holds exact deterministic split allocations and verification sums.
type SplitCalculationResult struct {
	GrossAmount         int64                  `json:"gross_amount"`
	PlatformFeeAmount   int64                  `json:"platform_fee_amount"`
	DistributableAmount int64                  `json:"distributable_amount"`
	Currency            string                 `json:"currency"`
	RoundingMode        string                 `json:"rounding_mode"`
	RemainderPolicy     string                 `json:"remainder_policy"`
	RemainderMinorUnits int64                  `json:"remainder_minor_units"`
	Allocations         []CalculatedAllocation `json:"allocations"`
}

var hundredRat = big.NewRat(100, 1)

// ValidateSplitSpec checks structural, percentage, currency, and remainder invariants
// before persisting or executing a split configuration.
func ValidateSplitSpec(spec SplitSpec) error {
	cur := strings.ToUpper(strings.TrimSpace(spec.Currency))
	if _, ok := fx.Currency(cur); !ok {
		return fmt.Errorf("%w: unsupported currency %q", ErrInvalidSplitConfig, spec.Currency)
	}
	feeMode := spec.PlatformFeeMode
	if feeMode == "" {
		feeMode = PlatformFeeNone
	}
	if feeMode != PlatformFeeNone && feeMode != PlatformFeeDeductBeforeSplit && feeMode != PlatformFeeAllocateInSplit {
		return fmt.Errorf("%w: invalid platform_fee_mode %q", ErrInvalidSplitConfig, spec.PlatformFeeMode)
	}
	if spec.PlatformFeeBps < 0 || spec.PlatformFeeBps > 10000 || spec.PlatformFeeFixedMinor < 0 {
		return fmt.Errorf("%w: platform fee bounds invalid", ErrInvalidSplitConfig)
	}
	if feeMode == PlatformFeeNone && (spec.PlatformFeeBps > 0 || spec.PlatformFeeFixedMinor > 0) {
		return fmt.Errorf("%w: platform fee values require platform_fee_mode deduct_before_split or allocate_in_split", ErrInvalidSplitConfig)
	}

	remPolicy := spec.RemainderPolicy
	if remPolicy == "" {
		remPolicy = RemainderFirstPriority
	}
	switch remPolicy {
	case RemainderFirstPriority, RemainderLargestShare, RemainderDesignatedBeneficiary, RemainderMerchant, RemainderExactMatch:
	default:
		return fmt.Errorf("%w: invalid remainder_policy %q", ErrInvalidSplitConfig, remPolicy)
	}
	if remPolicy == RemainderDesignatedBeneficiary && (spec.RemainderBeneficiaryID == nil || *spec.RemainderBeneficiaryID == uuid.Nil) {
		return fmt.Errorf("%w: remainder_beneficiary_id is required when remainder_policy is designated_beneficiary", ErrInvalidSplitConfig)
	}

	rounding := spec.RoundingMode
	if rounding == "" {
		rounding = RoundingFloorWithRemainder
	}
	if rounding != RoundingFloorWithRemainder && rounding != RoundingHalfUpWithRemainder {
		return fmt.Errorf("%w: invalid rounding_mode %q", ErrInvalidSplitConfig, rounding)
	}

	if len(spec.Rules) == 0 {
		return fmt.Errorf("%w: at least one split rule is required", ErrInvalidSplitConfig)
	}

	seen := make(map[uuid.UUID]struct{}, len(spec.Rules))
	remainderCount := 0
	fixedCount := 0
	pctCount := 0
	pctTotal := new(big.Rat)

	for _, r := range spec.Rules {
		if r.BeneficiaryID == uuid.Nil {
			return fmt.Errorf("%w: beneficiary_id is required", ErrInvalidSplitConfig)
		}
		if _, dup := seen[r.BeneficiaryID]; dup {
			return fmt.Errorf("%w: duplicate beneficiary %s in split rules", ErrInvalidSplitConfig, r.BeneficiaryID)
		}
		seen[r.BeneficiaryID] = struct{}{}

		if r.Currency != "" && !strings.EqualFold(r.Currency, cur) {
			return fmt.Errorf("%w: beneficiary %s currency %s does not match split currency %s", ErrInvalidSplitConfig, r.BeneficiaryID, r.Currency, cur)
		}
		switch r.AllocationType {
		case "percentage":
			pctCount++
			frac, err := parseRuleFraction(r)
			if err != nil {
				return err
			}
			if frac.Sign() < 0 || frac.Cmp(big.NewRat(1, 1)) > 0 {
				return fmt.Errorf("%w: percentage for %s must be between 0 and 100", ErrInvalidSplitConfig, r.BeneficiaryID)
			}
			pctTotal.Add(pctTotal, frac)
		case "fixed":
			fixedCount++
			if r.FixedAmountMinor < 0 {
				return fmt.Errorf("%w: fixed_amount_minor for %s must be >= 0", ErrInvalidSplitConfig, r.BeneficiaryID)
			}
		case "remainder":
			remainderCount++
			if remainderCount > 1 {
				return fmt.Errorf("%w: at most one remainder rule is allowed", ErrInvalidSplitConfig)
			}
		default:
			return fmt.Errorf("%w: unsupported allocation_type %q", ErrInvalidSplitConfig, r.AllocationType)
		}
	}

	one := big.NewRat(1, 1)
	if pctTotal.Cmp(one) > 0 {
		return fmt.Errorf("%w: total percentage exceeds 100%%", ErrInvalidSplitConfig)
	}
	if pctCount > 0 && remainderCount == 0 && remPolicy != RemainderDesignatedBeneficiary && remPolicy != RemainderMerchant {
		if pctTotal.Cmp(one) != 0 {
			return fmt.Errorf("%w: percentage rules without a remainder rule must sum to 100%%", ErrInvalidSplitConfig)
		}
	}
	if remainderCount > 0 && pctCount > 0 && pctTotal.Cmp(one) == 0 {
		// Still valid only if fixed rules or rounding dust could leave something, or reject 100% + remainder if zero possible?
		// Allow <= 100%, reject > 100%.
	}
	if fixedCount > 0 && pctCount == 0 && remainderCount == 0 && remPolicy == RemainderExactMatch {
		// Checked dynamically against distributable amount at calculation time.
	}
	if remPolicy == RemainderDesignatedBeneficiary && spec.RemainderBeneficiaryID != nil {
		if _, exists := seen[*spec.RemainderBeneficiaryID]; !exists {
			return fmt.Errorf("%w: remainder_beneficiary_id must reference a beneficiary in rules", ErrInvalidSplitConfig)
		}
	}
	return nil
}

// CalculateSplit deterministically computes minor-unit allocations for grossAmount
// using exact rational arithmetic (math/big) and documented rounding/remainder rules:
//  1. Platform fee (when mode = deduct_before_split) -> distributable = gross - fee.
//  2. Fixed rules in (priority ASC, beneficiary_id ASC) order -> fail if sum(fixed) > distributable.
//  3. Percentage rules over percentageBase = distributable - sum(fixed).
//  4. Remainder rule or remainder_policy absorbs remaining minor units / rounding dust.
func CalculateSplit(spec SplitSpec, grossAmount int64) (SplitCalculationResult, error) {
	if grossAmount <= 0 {
		return SplitCalculationResult{}, fmt.Errorf("%w: gross amount must be positive", ErrInvalidSplitConfig)
	}
	if err := ValidateSplitSpec(spec); err != nil {
		return SplitCalculationResult{}, err
	}
	cur := strings.ToUpper(strings.TrimSpace(spec.Currency))
	feeMode := spec.PlatformFeeMode
	if feeMode == "" {
		feeMode = PlatformFeeNone
	}
	remPolicy := spec.RemainderPolicy
	if remPolicy == "" {
		remPolicy = RemainderFirstPriority
	}
	rounding := spec.RoundingMode
	if rounding == "" {
		rounding = RoundingFloorWithRemainder
	}

	var platformFee int64
	if feeMode == PlatformFeeDeductBeforeSplit || feeMode == PlatformFeeAllocateInSplit {
		pctFee := roundHalfUpBps(grossAmount, int64(spec.PlatformFeeBps))
		platformFee = pctFee + spec.PlatformFeeFixedMinor
		if platformFee > grossAmount {
			return SplitCalculationResult{}, fmt.Errorf("%w: platform fee %d exceeds gross amount %d", ErrOverAllocation, platformFee, grossAmount)
		}
	}
	distributable := grossAmount - platformFee

	rules := append([]SplitSpecRule(nil), spec.Rules...)
	sort.Slice(rules, func(i, j int) bool {
		if rules[i].Priority != rules[j].Priority {
			return rules[i].Priority < rules[j].Priority
		}
		return rules[i].BeneficiaryID.String() < rules[j].BeneficiaryID.String()
	})

	type workItem struct {
		rule      SplitSpecRule
		alloc     CalculatedAllocation
		remainder *big.Rat
		index     int
	}

	items := make([]workItem, len(rules))
	var fixedTotal int64
	var remainderIdx = -1
	var hasPct bool

	for i, r := range rules {
		pri := r.Priority
		if pri <= 0 {
			pri = 100
		}
		bid := r.BeneficiaryID
		alloc := CalculatedAllocation{
			BeneficiaryID:   &bid,
			BeneficiaryType: r.BeneficiaryType,
			SettlementMode:  r.SettlementMode,
			TargetWalletID:  r.TargetWalletID,
			AllocationType:  r.AllocationType,
			Currency:        cur,
			Priority:        pri,
		}
		switch r.AllocationType {
		case "fixed":
			fixedTotal += r.FixedAmountMinor
			if fixedTotal > distributable {
				return SplitCalculationResult{}, fmt.Errorf("%w: fixed allocations (%d) exceed distributable amount (%d)", ErrOverAllocation, fixedTotal, distributable)
			}
			alloc.Amount = r.FixedAmountMinor
			alloc.AllocationValue = fmt.Sprintf("%d_minor", r.FixedAmountMinor)
		case "percentage":
			hasPct = true
			alloc.AllocationValue = formatRulePct(r)
		case "remainder":
			remainderIdx = i
			alloc.IsRemainder = true
			alloc.AllocationValue = "remainder"
		}
		items[i] = workItem{rule: r, alloc: alloc, remainder: new(big.Rat), index: i}
	}

	percentageBase := distributable - fixedTotal
	var allocatedTotal = fixedTotal

	if hasPct && percentageBase > 0 {
		baseBig := big.NewInt(percentageBase)
		for i := range items {
			if items[i].rule.AllocationType != "percentage" {
				continue
			}
			frac, err := parseRuleFraction(items[i].rule)
			if err != nil {
				return SplitCalculationResult{}, err
			}
			exact := new(big.Rat).Mul(new(big.Rat).SetInt(baseBig), frac)
			num := exact.Num()
			den := exact.Denom()
			q, rem := new(big.Int).QuoRem(num, den, new(big.Int))
			share := q.Int64()
			remRat := new(big.Rat).SetFrac(rem, den)

			if rounding == RoundingHalfUpWithRemainder {
				half := new(big.Rat).SetFrac64(1, 2)
				if remRat.Cmp(half) >= 0 && allocatedTotal+share+1 <= distributable {
					share++
					remRat = new(big.Rat) // rounded up cleanly
				}
			}
			items[i].alloc.Amount = share
			items[i].remainder = remRat
			allocatedTotal += share
		}
	}

	if allocatedTotal > distributable {
		return SplitCalculationResult{}, fmt.Errorf("%w: allocated %d exceeds distributable %d", ErrOverAllocation, allocatedTotal, distributable)
	}

	dust := distributable - allocatedTotal
	if dust > 0 {
		switch {
		case remainderIdx >= 0:
			items[remainderIdx].alloc.Amount += dust
			items[remainderIdx].alloc.IsRemainder = true
		case remPolicy == RemainderExactMatch:
			return SplitCalculationResult{}, fmt.Errorf("%w: unallocated remainder %d minor units under exact_match policy", ErrUnderAllocation, dust)
		case remPolicy == RemainderDesignatedBeneficiary && spec.RemainderBeneficiaryID != nil:
			assigned := false
			for i := range items {
				if items[i].rule.BeneficiaryID == *spec.RemainderBeneficiaryID {
					items[i].alloc.Amount += dust
					items[i].alloc.IsRemainder = true
					assigned = true
					break
				}
			}
			if !assigned {
				return SplitCalculationResult{}, fmt.Errorf("%w: designated remainder beneficiary not found", ErrInvalidSplitConfig)
			}
		case remPolicy == RemainderLargestShare:
			order := make([]int, 0, len(items))
			for i := range items {
				order = append(order, i)
			}
			sort.Slice(order, func(a, b int) bool {
				ia, ib := items[order[a]], items[order[b]]
				if cmp := ia.remainder.Cmp(ib.remainder); cmp != 0 {
					return cmp > 0
				}
				if ia.alloc.Amount != ib.alloc.Amount {
					return ia.alloc.Amount > ib.alloc.Amount
				}
				if ia.alloc.Priority != ib.alloc.Priority {
					return ia.alloc.Priority < ib.alloc.Priority
				}
				return ia.rule.BeneficiaryID.String() < ib.rule.BeneficiaryID.String()
			})
			for k := int64(0); k < dust; k++ {
				target := order[int(k)%len(order)]
				items[target].alloc.Amount++
				items[target].alloc.IsRemainder = true
			}
		case remPolicy == RemainderMerchant:
			assigned := false
			if spec.MerchantBeneficiaryID != nil {
				for i := range items {
					if items[i].rule.BeneficiaryID == *spec.MerchantBeneficiaryID {
						items[i].alloc.Amount += dust
						items[i].alloc.IsRemainder = true
						assigned = true
						break
					}
				}
			}
			if !assigned {
				for i := range items {
					if items[i].rule.BeneficiaryType == "merchant" {
						items[i].alloc.Amount += dust
						items[i].alloc.IsRemainder = true
						assigned = true
						break
					}
				}
			}
			if !assigned && spec.MerchantWalletID != uuid.Nil {
				wid := spec.MerchantWalletID
				items = append(items, workItem{
					alloc: CalculatedAllocation{
						BeneficiaryID:   spec.MerchantBeneficiaryID,
						BeneficiaryType: "merchant",
						SettlementMode:  "wallet",
						TargetWalletID:  &wid,
						AllocationType:  "remainder",
						AllocationValue: "merchant_remainder",
						Amount:          dust,
						Currency:        cur,
						Priority:        9999,
						IsRemainder:     true,
					},
				})
				assigned = true
			}
			if !assigned {
				items[0].alloc.Amount += dust
				items[0].alloc.IsRemainder = true
			}
		default: // RemainderFirstPriority
			items[0].alloc.Amount += dust
			items[0].alloc.IsRemainder = true
		}
	}

	outAllocs := make([]CalculatedAllocation, 0, len(items)+1)
	var sum int64
	for _, it := range items {
		outAllocs = append(outAllocs, it.alloc)
		sum += it.alloc.Amount
	}
	if sum != distributable {
		return SplitCalculationResult{}, fmt.Errorf("%w: conservation invariant failed (%d != %d)", ErrInvalidSplitConfig, sum, distributable)
	}
	if platformFee > 0 {
		outAllocs = append(outAllocs, CalculatedAllocation{
			BeneficiaryType: "platform",
			SettlementMode:  "platform_fee",
			AllocationType:  "platform_fee",
			AllocationValue: fmt.Sprintf("%dbps+%d", spec.PlatformFeeBps, spec.PlatformFeeFixedMinor),
			Amount:          platformFee,
			Currency:        cur,
			Priority:        10000,
		})
	}
	return SplitCalculationResult{
		GrossAmount:         grossAmount,
		PlatformFeeAmount:   platformFee,
		DistributableAmount: distributable,
		Currency:            cur,
		RoundingMode:        rounding,
		RemainderPolicy:     remPolicy,
		RemainderMinorUnits: dust,
		Allocations:         outAllocs,
	}, nil
}

func parseRuleFraction(r SplitSpecRule) (*big.Rat, error) {
	if s := strings.TrimSpace(r.PercentageExact); s != "" {
		rat, ok := new(big.Rat).SetString(s)
		if !ok {
			return nil, fmt.Errorf("%w: invalid percentage_exact %q", ErrInvalidSplitConfig, s)
		}
		// Reject excessively tiny scales or negative inputs.
		if rat.Sign() < 0 {
			return nil, fmt.Errorf("%w: percentage_exact %q must be non-negative", ErrInvalidSplitConfig, s)
		}
		return new(big.Rat).Quo(rat, hundredRat), nil
	}
	return big.NewRat(int64(r.PercentageBps), 10000), nil
}

func formatRulePct(r SplitSpecRule) string {
	if s := strings.TrimSpace(r.PercentageExact); s != "" {
		return s + "%"
	}
	return fmt.Sprintf("%dbps", r.PercentageBps)
}

// roundHalfUpBps computes round_half_up(amount * bps / 10000) without float64.
func roundHalfUpBps(amount, bps int64) int64 {
	if amount <= 0 || bps <= 0 {
		return 0
	}
	num := new(big.Int).Mul(big.NewInt(2), big.NewInt(amount))
	num.Mul(num, big.NewInt(bps))
	num.Add(num, big.NewInt(10000))
	den := big.NewInt(20000)
	return new(big.Int).Quo(num, den).Int64()
}
