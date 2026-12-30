package subscription

import "context"

// TaxInput carries verified jurisdiction/merchant inputs for invoice tax evaluation.
type TaxInput struct {
	MerchantID     string
	CustomerID     string
	Currency       string
	SubtotalMinor  int64
	DiscountMinor  int64
	TaxMode        string // none | exclusive | inclusive | external
	TaxConfigRef   string
	TaxRateBps     int32 // populated strictly from verified merchant config when configured
	ExternalTax    *int64
}

// TaxResult captures exact integer minor-unit tax and calculation provenance.
type TaxResult struct {
	TaxMinor  int64  `json:"tax_minor"`
	Mode      string `json:"mode"`
	RuleName  string `json:"rule_name"`
	ConfigRef string `json:"config_ref,omitempty"`
}

// TaxCalculator defines the extensible interface for jurisdiction-compliant tax calculation.
// Implementations MUST NOT fabricate statutory tax rates when merchant configuration is absent.
type TaxCalculator interface {
	CalculateTax(ctx context.Context, in TaxInput) (TaxResult, error)
}

// NoTaxCalculator returns zero tax cleanly when tax calculation is disabled or external
// tax rules are not configured.
type NoTaxCalculator struct{}

func (NoTaxCalculator) CalculateTax(_ context.Context, in TaxInput) (TaxResult, error) {
	return TaxResult{
		TaxMinor:  0,
		Mode:      "none",
		RuleName:  "no_tax_configured",
		ConfigRef: in.TaxConfigRef,
	}, nil
}

// ConfiguredTaxCalculator applies verified merchant/jurisdiction tax rules when configured,
// and cleanly treats unconfigured/none modes as zero tax without inventing tax rates.
type ConfiguredTaxCalculator struct{}

func (ConfiguredTaxCalculator) CalculateTax(_ context.Context, in TaxInput) (TaxResult, error) {
	taxable := in.SubtotalMinor - in.DiscountMinor
	if taxable < 0 {
		taxable = 0
	}
	switch in.TaxMode {
	case "", "none":
		return TaxResult{TaxMinor: 0, Mode: "none", RuleName: "no_tax"}, nil
	case "external":
		if in.ExternalTax == nil || *in.ExternalTax < 0 {
			return TaxResult{}, ErrTaxConfigRequired
		}
		return TaxResult{
			TaxMinor:  *in.ExternalTax,
			Mode:      "external",
			RuleName:  "external_tax_supplied",
			ConfigRef: in.TaxConfigRef,
		}, nil
	case "exclusive":
		if in.TaxRateBps <= 0 && in.TaxConfigRef == "" {
			return TaxResult{}, ErrTaxConfigRequired
		}
		tax := (taxable*int64(in.TaxRateBps) + 9999) / 10000
		return TaxResult{
			TaxMinor:  tax,
			Mode:      "exclusive",
			RuleName:  "configured_exclusive_bps",
			ConfigRef: in.TaxConfigRef,
		}, nil
	case "inclusive":
		// Inclusive pricing already embeds tax within SubtotalMinor; net tax added to total = 0.
		if in.TaxRateBps <= 0 && in.TaxConfigRef == "" {
			return TaxResult{}, ErrTaxConfigRequired
		}
		return TaxResult{
			TaxMinor:  0,
			Mode:      "inclusive",
			RuleName:  "configured_inclusive",
			ConfigRef: in.TaxConfigRef,
		}, nil
	default:
		return TaxResult{}, ErrTaxConfigRequired
	}
}
