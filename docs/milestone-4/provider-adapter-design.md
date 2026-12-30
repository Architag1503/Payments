# Provider Adapter Design (`internal/provider`)

## 1. Unified `PaymentProvider` Contract

Every payment service provider (PSP) adapter in Paynest implements `provider.PaymentProvider` defined in [provider.go](file:///a:/GolangProjects/Payments/payments/internal/provider/provider.go):

```go
type PaymentProvider interface {
	Name() string
	Capabilities(ctx context.Context) (ProviderCapabilities, error)
	SupportedMethods() []string
	SupportedCurrencies() []string
	CreateCheckoutSession(ctx context.Context, req CreateCheckoutRequest) (CheckoutResult, error)
	VerifyPayment(ctx context.Context, req VerifyRequest) (PaymentStatusResult, error)
	FetchPayment(ctx context.Context, providerRef string) (PaymentStatusResult, error)
	VerifyWebhookSignature(headers http.Header, body []byte, now time.Time) (WebhookEvent, error)
	RefundPayment(ctx context.Context, req RefundRequest) (RefundResult, error)
}
```

### Adaptation to Milestone 3 Contracts
- Existing Milestone 3 methods (`Name`, `SupportedMethods`, `SupportedCurrencies`, `CreateCheckoutSession`, `VerifyPayment`, `FetchPayment`, `VerifyWebhookSignature`, `RefundPayment`) are preserved without breaking existing callers (`internal/checkout/checkout_test.go`, `internal/webhook/provider_inbound.go`).
- `Capabilities(ctx)` adds structured capability discovery for the Milestone 4 routing engine.

---

## 2. Capability Model (`ProviderCapabilities`)

| Field | Type | Routing Enforcement |
|---|---|---|
| `provider_code` | `string` | Stable canonical lowercase ID (e.g. `sandbox_a`) |
| `display_name` | `string` | Operator/audit display name |
| `supported_currencies` | `[]string` | Case-insensitive ISO 4217 match (hard filter) |
| `supported_methods` | `[]string` | Case-insensitive method match (hard filter) |
| `supported_regions` | `[]string` | Region match (`GLOBAL` / `*` wildcard or exact ISO region) |
| `min_amount`, `max_amount` | `int64` | Minor-unit inclusive bounds check |
| `merchant_account_required` | `bool` | Requires an active `provider_accounts` binding for the merchant |
| `environment` | `string` | `sandbox` or `production` isolation check |
| `supports_refunds`, `supports_capture`, `supports_authorization`, `supports_recurring` | `bool` | Feature capability flags |
| `restrictions` | `map[string]any` | Extensible provider constraints (e.g. `max_amount_high_risk`) |
| `enabled` | `bool` | Operational toggle |
| `priority` | `int` | Default priority order (1 = highest) |
| `capacity_per_minute` | `int` | Soft/hard per-minute provider dispatch limit |

`ProviderCapabilities.ValidateEligibility(EligibilityCheck)` runs **before** any routing score is computed. Ineligible providers are immediately recorded with structured exclusion codes (`provider_disabled`, `unsupported_method`, `unsupported_currency`, `unsupported_region`, `amount_out_of_bounds`, `missing_merchant_account`).

---

## 3. Provider Registry (`provider.Registry`)

`provider.Registry` provides thread-safe provider management:
- **Strict Registration (`RegisterStrict`):** Rejects `nil` adapters, empty names, duplicate provider codes (`ErrDuplicateProvider`), invalid environments, invalid `[MinAmount, MaxAmount]` ranges, and empty currencies/methods.
- **Runtime Controls:** Supports `SetEnabled`, `IsEnabled`, `ApplyCapabilityOverride` (hydrating DB admin overrides without leaking secrets), and `SetMerchantAccount` / `MerchantAccount`.
- **Safe Missing-Provider Handling:** Lookups (`Get`, `CapabilitiesFor`) return `ErrProviderNotFound` cleanly rather than panicking or falling back blindly.
- **Secret Isolation:** `MerchantAccountConfig` carries only `ExternalAccountRef` and status (`active`/`disabled`/`suspended`). Raw provider credentials live strictly in secret injection / secret managers (`config_secret_ref` references only) and are never returned from APIs. `provider.RedactSensitive` strips `Bearer`, `whsec_`, `sk_test_`, and `api_key=` patterns before persisting or returning upstream error messages.
