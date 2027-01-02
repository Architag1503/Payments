package sandbox

import (
	"encoding/base64"
	"strings"

	"github.com/fiston-user/payments/internal/provider"
)

// DevWebhookSecret returns a deterministic development HMAC secret for a sandbox
// provider so the wallet and webhook services share identical verification keys
// locally without hardcoding secrets in production.
func DevWebhookSecret(providerCode string) string {
	code := strings.ToLower(strings.TrimSpace(providerCode))
	if code == "" || code == ProviderName {
		return "whsec_cGF5bmVzdF9zYW5kYm94X2RldmVsb3BtZW50X3NlY3JldA=="
	}
	return "whsec_" + base64.StdEncoding.EncodeToString([]byte("paynest_"+code+"_dev_webhook_secret"))
}

// MultiProviderOptions configures the local/test sandbox provider fleet.
type MultiProviderOptions struct {
	PrimarySecret   string
	ProviderSecrets map[string]string
	MultiProvider   bool
}

// RegisterConfigured registers the deterministic primary Milestone 3 sandbox adapter
// and, when MultiProvider is true, registers sandbox_a, sandbox_b, and sandbox_c
// with distinct capabilities, priorities, and region/currency constraints.
func RegisterConfigured(reg *provider.Registry, opts MultiProviderOptions) []string {
	if reg == nil {
		return nil
	}
	secretFor := func(code string) string {
		if opts.ProviderSecrets != nil {
			if s := strings.TrimSpace(opts.ProviderSecrets[code]); s != "" {
				return s
			}
		}
		if code == ProviderName && strings.TrimSpace(opts.PrimarySecret) != "" {
			return strings.TrimSpace(opts.PrimarySecret)
		}
		return DevWebhookSecret(code)
	}

	var registered []string
	if opts.MultiProvider {
		fleet := []Config{
			{
				Name:                              "sandbox_a",
				DisplayName:                       "Sandbox PSP Alpha",
				WebhookSecret:                     secretFor("sandbox_a"),
				Methods:                           []string{"card", "upi", MethodCard, MethodUPI},
				Currencies:                        []string{"INR", "USD", "EUR", "GBP"},
				Regions:                           []string{"GLOBAL", "IN", "US", "EU", "GB"},
				MinAmount:                         50,
				MaxAmount:                         100_000_000,
				Priority:                          1,
				CapacityPerMinute:                 1000,
				SupportsRefunds:                   true,
				SupportsPartialRefunds:            true,
				SupportsCapture:                   true,
				SupportsDelayedCapture:            true,
				SupportsPartialCapture:            true,
				SupportsAuthorization:             true,
				SupportsRecurring:                 true,
				SupportsSplitSettlement:           true,
				SupportsManagedBeneficiaries:      true,
				SupportsPayouts:                   true,
				SupportsPayoutStatusLookup:        true,
				SupportsPayoutReversal:            false,
				SupportsDisputeNotifications:      true,
				SupportsDisputeRetrieval:          true,
				SupportsDisputeStatusLookup:       true,
				SupportsEvidenceSubmission:        true,
				SupportsEvidenceFileUploads:       true,
				SupportsEvidenceSubmissionUpdates: true,
				SupportsDisputeWithdrawal:         true,
				SupportsDisputeOutcomeEvents:      true,
				SupportsDisputeFeeInfo:            true,
				SupportsDisputeReconciliation:     true,
				AllowsLateEvidenceSubmission:      false,
			},
			{
				Name:                              "sandbox_b",
				DisplayName:                       "Sandbox PSP Beta",
				WebhookSecret:                     secretFor("sandbox_b"),
				Methods:                           []string{"card", "upi", MethodCard, MethodUPI},
				Currencies:                        []string{"INR", "USD", "EUR", "GBP", "JPY"},
				Regions:                           []string{"GLOBAL", "IN", "US", "EU", "GB", "JP"},
				MinAmount:                         50,
				MaxAmount:                         100_000_000,
				Priority:                          2,
				CapacityPerMinute:                 1000,
				SupportsRefunds:                   true,
				SupportsPartialRefunds:            true,
				SupportsCapture:                   true,
				SupportsDelayedCapture:            true,
				SupportsPartialCapture:            false,
				SupportsAuthorization:             true,
				SupportsRecurring:                 true,
				SupportsSplitSettlement:           false,
				SupportsManagedBeneficiaries:      true,
				SupportsPayouts:                   true,
				SupportsPayoutStatusLookup:        true,
				SupportsPayoutReversal:            false,
				SupportsDisputeNotifications:      true,
				SupportsDisputeRetrieval:          true,
				SupportsDisputeStatusLookup:       true,
				SupportsEvidenceSubmission:        true,
				SupportsEvidenceFileUploads:       false,
				SupportsEvidenceSubmissionUpdates: false,
				SupportsDisputeWithdrawal:         false,
				SupportsDisputeOutcomeEvents:      true,
				SupportsDisputeFeeInfo:            true,
				SupportsDisputeReconciliation:     true,
				AllowsLateEvidenceSubmission:      false,
			},
			{
				Name:                              "sandbox_c",
				DisplayName:                       "Sandbox PSP Gamma (Global Cards)",
				WebhookSecret:                     secretFor("sandbox_c"),
				Methods:                           []string{"card", MethodCard},
				Currencies:                        []string{"USD", "EUR", "GBP"},
				Regions:                           []string{"GLOBAL", "US", "EU", "GB"},
				MinAmount:                         100,
				MaxAmount:                         50_000_000,
				Priority:                          3,
				CapacityPerMinute:                 500,
				SupportsRefunds:                   true,
				SupportsPartialRefunds:            false,
				SupportsCapture:                   false,
				SupportsDelayedCapture:            false,
				SupportsPartialCapture:            false,
				SupportsAuthorization:             true,
				SupportsRecurring:                 false,
				SupportsSplitSettlement:           false,
				SupportsManagedBeneficiaries:      false,
				SupportsPayouts:                   false,
				SupportsPayoutStatusLookup:        false,
				SupportsPayoutReversal:            false,
				SupportsDisputeNotifications:      true,
				SupportsDisputeRetrieval:          false,
				SupportsDisputeStatusLookup:       false,
				SupportsEvidenceSubmission:        false,
				SupportsEvidenceFileUploads:       false,
				SupportsEvidenceSubmissionUpdates: false,
				SupportsDisputeWithdrawal:         false,
				SupportsDisputeOutcomeEvents:      false,
				SupportsDisputeFeeInfo:            false,
				SupportsDisputeReconciliation:     false,
				AllowsLateEvidenceSubmission:      false,
			},
		}
		for _, cfg := range fleet {
			p := New(cfg)
			if err := reg.RegisterStrict(p); err == nil {
				registered = append(registered, p.Name())
			}
		}
	}

	primary := New(Config{
		Name:                              ProviderName,
		DisplayName:                       "Paynest Sandbox",
		WebhookSecret:                     secretFor(ProviderName),
		Methods:                           []string{MethodCard, MethodUPI, "card", "upi"},
		Currencies:                        []string{"INR", "USD", "EUR", "GBP", "JPY"},
		Regions:                           []string{"GLOBAL", "IN", "US", "EU", "GB", "JP"},
		MinAmount:                         50,
		MaxAmount:                         100_000_000,
		Priority:                          5,
		CapacityPerMinute:                 1000,
		SupportsRefunds:                   true,
		SupportsPartialRefunds:            true,
		SupportsCapture:                   true,
		SupportsDelayedCapture:            true,
		SupportsPartialCapture:            true,
		SupportsAuthorization:             true,
		SupportsRecurring:                 true,
		SupportsSplitSettlement:           true,
		SupportsManagedBeneficiaries:      true,
		SupportsPayouts:                   true,
		SupportsPayoutStatusLookup:        true,
		SupportsPayoutReversal:            false,
		SupportsDisputeNotifications:      true,
		SupportsDisputeRetrieval:          true,
		SupportsDisputeStatusLookup:       true,
		SupportsEvidenceSubmission:        true,
		SupportsEvidenceFileUploads:       true,
		SupportsEvidenceSubmissionUpdates: true,
		SupportsDisputeWithdrawal:         true,
		SupportsDisputeOutcomeEvents:      true,
		SupportsDisputeFeeInfo:            true,
		SupportsDisputeReconciliation:     true,
		AllowsLateEvidenceSubmission:      false,
	})
	if err := reg.RegisterStrict(primary); err == nil {
		registered = append(registered, primary.Name())
	}
	return registered
}
