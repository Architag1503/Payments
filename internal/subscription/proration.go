package subscription

import (
	"fmt"
	"math/big"
	"time"
)

// ProrationInput holds inputs for exact integer minor-unit proration over an active period.
type ProrationInput struct {
	PeriodStart    time.Time
	PeriodEnd      time.Time
	ChangeAt       time.Time
	OldAmountMinor int64
	NewAmountMinor int64
	Currency       string
}

// ProrationResult records exact integer proration credits, charges, and audit metadata.
type ProrationResult struct {
	TotalSeconds      int64  `json:"total_seconds"`
	RemainingSeconds  int64  `json:"remaining_seconds"`
	UnusedCreditMinor int64  `json:"unused_credit_minor"`
	NewChargeMinor    int64  `json:"new_charge_minor"`
	NetAmountMinor    int64  `json:"net_amount_minor"` // positive => charge due, negative => credit balance
	Currency          string `json:"currency"`
	RoundingRule      string `json:"rounding_rule"`
}

// CalculateProration computes unused old-plan credit and remaining new-plan charge over
// [PeriodStart, PeriodEnd] at ChangeAt using exact rational half-up integer arithmetic
// (never float64).
func CalculateProration(in ProrationInput) (ProrationResult, error) {
	ps := in.PeriodStart.UTC()
	pe := in.PeriodEnd.UTC()
	ch := in.ChangeAt.UTC()
	if !pe.After(ps) {
		return ProrationResult{}, fmt.Errorf("invalid billing period [%s, %s]", ps, pe)
	}
	if ch.Before(ps) {
		ch = ps
	}
	if ch.After(pe) {
		ch = pe
	}

	totalNs := pe.Sub(ps).Nanoseconds()
	remNs := pe.Sub(ch).Nanoseconds()
	totalSec := int64(pe.Sub(ps).Seconds())
	remSec := int64(pe.Sub(ch).Seconds())

	credit := prorateHalfUp(in.OldAmountMinor, remNs, totalNs)
	charge := prorateHalfUp(in.NewAmountMinor, remNs, totalNs)
	return ProrationResult{
		TotalSeconds:      totalSec,
		RemainingSeconds:  remSec,
		UnusedCreditMinor: credit,
		NewChargeMinor:    charge,
		NetAmountMinor:    charge - credit,
		Currency:          in.Currency,
		RoundingRule:      "half_up_minor_unit_nanosecond_ratio",
	}, nil
}

// prorateHalfUp computes round_half_up(amount * rem / total) using math/big.
func prorateHalfUp(amount, rem, total int64) int64 {
	if amount <= 0 || rem <= 0 || total <= 0 {
		return 0
	}
	if rem >= total {
		return amount
	}
	// floor((2 * amount * rem + total) / (2 * total))
	num := new(big.Int).Mul(big.NewInt(2), big.NewInt(amount))
	num.Mul(num, big.NewInt(rem))
	totBig := big.NewInt(total)
	num.Add(num, totBig)
	den := new(big.Int).Mul(big.NewInt(2), totBig)
	res := new(big.Int).Quo(num, den)
	return res.Int64()
}
