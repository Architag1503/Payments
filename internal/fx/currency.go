package fx

import (
	"fmt"
	"strings"
)

// CurrencySpec describes integer minor-unit rules and safe payment limits for an
// ISO 4217 currency.
type CurrencySpec struct {
	Code      string
	Symbol    string
	Decimals  int
	MinAmount int64
	MaxAmount int64
}

var supportedCurrencies = map[string]CurrencySpec{
	"USD": {Code: "USD", Symbol: "$", Decimals: 2, MinAmount: 50, MaxAmount: 100_000_000},
	"EUR": {Code: "EUR", Symbol: "EUR ", Decimals: 2, MinAmount: 50, MaxAmount: 100_000_000},
	"GBP": {Code: "GBP", Symbol: "GBP ", Decimals: 2, MinAmount: 50, MaxAmount: 100_000_000},
	"INR": {Code: "INR", Symbol: "INR ", Decimals: 2, MinAmount: 100, MaxAmount: 100_000_000},
	"JPY": {Code: "JPY", Symbol: "JPY ", Decimals: 0, MinAmount: 100, MaxAmount: 10_000_000},
}

// Currency returns the CurrencySpec for code if supported for wallets and checkout.
func Currency(code string) (CurrencySpec, bool) {
	spec, ok := supportedCurrencies[strings.ToUpper(strings.TrimSpace(code))]
	return spec, ok
}

// SupportedCurrencyCodes returns the canonical supported currency codes.
func SupportedCurrencyCodes() []string {
	return []string{"EUR", "GBP", "INR", "JPY", "USD"}
}

// ValidatePaymentAmount checks currency support and per-currency integer minor-unit bounds.
func ValidatePaymentAmount(currency string, amount int64) error {
	spec, ok := Currency(currency)
	if !ok {
		return fmt.Errorf("unsupported currency %q", currency)
	}
	if amount < spec.MinAmount {
		return fmt.Errorf("amount must be at least %d minor units (%s)", spec.MinAmount, spec.Code)
	}
	if amount > spec.MaxAmount {
		return fmt.Errorf("amount must be at most %d minor units (%s)", spec.MaxAmount, spec.Code)
	}
	return nil
}
