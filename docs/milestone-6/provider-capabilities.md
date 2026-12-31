# Milestone 6: Provider Capabilities & Adapter Abstraction

## 1. Capability Flags Model

`internal/provider/provider.go` extends `ProviderCapabilities` and the PostgreSQL `providers` table (`000017_escrow_split_payments.up.sql`) with explicit capability flags:

| Capability Flag | Meaning | Failure Sentinel When Unsupported |
|---|---|---|
| `SupportsAuthorization` | Supports payment authorization | `ErrUnsupportedMethod` / `ErrAuthNotSupported` |
| `SupportsDelayedCapture` | Supports separate authorize-then-capture (`provider_auth_hold`) | `ErrDelayedCaptureNotSupported` |
| `SupportsPartialCapture` | Supports capturing less than full authorized amount | `ErrPartialCaptureNotSupported` |
| `SupportsCapture` | Supports standard capture | `ErrDelayedCaptureNotSupported` |
| `SupportsRefunds` | Supports refunding settled payments | `ErrRefundNotSupported` |
| `SupportsPartialRefunds` | Supports refunding less than full settled amount | `ErrPartialRefundNotSupported` |
| `SupportsSplitSettlement` | Supports native provider-side multi-recipient split settlement | `ErrSplitSettlementNotSupported` |
| `SupportsManagedBeneficiaries` | Supports registering/verifying connected beneficiary references | `ErrBeneficiariesNotSupported` |
| `SupportsPayouts` | Supports initiating disbursements to managed beneficiaries | `ErrPayoutNotSupported` |
| `SupportsPayoutStatusLookup` | Supports querying payout status before retrying unknown outcomes | `ErrPayoutLookupNotSupported` |
| `SupportsPayoutReversal` | Supports reversing an accepted/settled payout (rare; disabled by default) | `ErrPayoutReversalNotSupported` |

---

## 2. Optional Adapter Interfaces

To preserve 100% compatibility with existing `PaymentProvider` implementations while enforcing strict capability checks, Milestone 6 defines clean capability-checked interfaces in `internal/provider`:

- **`DelayedCaptureProvider`**: `AuthorizePayment`, `CapturePayment`
- **`PayoutProvider`**: `CreateBeneficiaryReference`, `CreatePayout`, `LookupPayoutStatus`, `ReversePayout`
- **`SplitSettlementProvider`**: `ExecuteSplitSettlement`

Adapters MUST NOT silently fake unsupported capabilities. Every helper checks `caps` first and returns the typed sentinel error when `false`.

---

## 3. Sandbox Fleet Capability Matrix

| Provider Code | Delayed Capture | Partial Capture | Refunds / Partial | Managed Beneficiaries | Payouts & Status Lookup | Split Settlement | Payout Reversal |
|---|---|---|---|---|---|---|---|
| `sandbox` (Primary) | `true` | `true` | `true` / `true` | `true` (simulated) | `true` (simulated) | `true` (simulated) | `false` |
| `sandbox_a` | `true` | `true` | `true` / `true` | `true` (simulated) | `true` (simulated) | `true` (simulated) | `false` |
| `sandbox_b` | `true` | `false` | `true` / `true` | `true` (simulated) | `true` (simulated) | `false` | `false` |
| `sandbox_c` | `false` | `false` | `true` / `false` | `false` | `false` | `false` | `false` |

- Leaving `sandbox_c` without delayed capture, partial refunds, beneficiaries, payouts, or split settlement enables deterministic negative testing of capability guards.
- All sandbox responses include `"simulated": true` in `response_metadata` and `Environment = "sandbox"` so sandbox simulations can never be mistaken for real bank payouts.
