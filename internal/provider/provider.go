// Package provider defines the vendor-neutral external payment provider adapter
// contract, capability model, registry, failure/outcome classification, and
// timeout/retry execution helpers.
package provider

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Normalized provider payment statuses mapped to the payment lifecycle.
const (
	StatusPending   = "PENDING"
	StatusSucceeded = "SUCCEEDED"
	StatusFailed    = "FAILED"
	StatusUnknown   = "UNKNOWN"

	EnvironmentSandbox    = "sandbox"
	EnvironmentProduction = "production"
)

// FailureClass categorizes why a provider invocation failed so circuit breakers,
// metrics, and failover logic can separate customer declines from infrastructure faults.
type FailureClass string

const (
	FailureNone            FailureClass = ""
	FailureTimeout         FailureClass = "provider_timeout"
	FailureUnavailable     FailureClass = "provider_unavailable"
	FailureInternalError   FailureClass = "provider_internal_error"
	FailureConnection      FailureClass = "connection_failure"
	FailureRateLimited     FailureClass = "rate_limited"
	FailureAuthConfig      FailureClass = "auth_config_error"
	FailureInvalidRequest  FailureClass = "invalid_request"
	FailureCustomerDecline FailureClass = "customer_declined"
)

// IsCircuitTripping reports whether a failure class reflects provider health
// degradation and should count toward circuit breaker failure thresholds.
// Customer declines and caller validation errors never trip circuits.
func (c FailureClass) IsCircuitTripping() bool {
	switch c {
	case FailureTimeout, FailureUnavailable, FailureInternalError, FailureConnection, FailureRateLimited, FailureAuthConfig:
		return true
	default:
		return false
	}
}

// AttemptOutcome distinguishes pre-charge, definite non-charge, ambiguous timeout,
// pending acceptance, and terminal outcomes for safe retry & failover decisions.
type AttemptOutcome string

const (
	OutcomeConfirmedSuccess  AttemptOutcome = "confirmed_success"
	OutcomeConfirmedFailure  AttemptOutcome = "confirmed_failure"
	OutcomeAcceptedPending   AttemptOutcome = "accepted_pending"
	OutcomePreSendFailure    AttemptOutcome = "pre_send_failure"
	OutcomeDefiniteRejection AttemptOutcome = "definite_rejection"
	OutcomeUnknownTimeout    AttemptOutcome = "unknown_timeout"
)

// IsSafeToFailover reports whether the previous attempt is guaranteed not to have
// created a customer charge and failed due to a non-customer infrastructure fault.
// Ambiguous timeouts MUST return false so the original provider is verified first.
func IsSafeToFailover(outcome AttemptOutcome, class FailureClass) bool {
	if outcome == OutcomePreSendFailure {
		return class != FailureInvalidRequest && class != FailureCustomerDecline
	}
	if outcome == OutcomeDefiniteRejection {
		return class != FailureCustomerDecline && class != FailureInvalidRequest
	}
	return false
}

// Standard normalized errors returned by provider adapters and registry lookups.
var (
	ErrProviderNotFound            = errors.New("provider not configured")
	ErrDuplicateProvider           = errors.New("provider already registered")
	ErrProviderDisabled            = errors.New("provider is disabled")
	ErrUnsupportedMethod           = errors.New("payment method not supported by provider")
	ErrUnsupportedCurrency         = errors.New("currency not supported by provider")
	ErrUnsupportedRegion           = errors.New("region not supported by provider")
	ErrAmountOutOfBounds           = errors.New("amount outside provider capability bounds")
	ErrRecurringNotSupported       = errors.New("recurring payments are not supported by this provider")
	ErrMissingMerchantAcct         = errors.New("merchant account not configured for provider")
	ErrRefundNotSupported          = errors.New("refunds are not supported by this provider")
	ErrPartialRefundNotSupported   = errors.New("partial refunds are not supported by this provider")
	ErrDelayedCaptureNotSupported  = errors.New("delayed capture is not supported by this provider")
	ErrPartialCaptureNotSupported  = errors.New("partial capture is not supported by this provider")
	ErrSplitSettlementNotSupported = errors.New("native split settlement is not supported by this provider")
	ErrBeneficiariesNotSupported   = errors.New("managed beneficiaries are not supported by this provider")
	ErrPayoutNotSupported          = errors.New("payouts are not supported by this provider")
	ErrPayoutLookupNotSupported    = errors.New("payout status lookup is not supported by this provider")
	ErrPayoutReversalNotSupported  = errors.New("payout reversal is not supported by this provider")
	ErrAuthExpired                 = errors.New("provider authorization has expired")
	ErrInvalidSignature            = errors.New("invalid provider webhook signature")
	ErrReplayTimestamp             = errors.New("provider webhook timestamp outside tolerance")
	ErrProviderTimeout             = errors.New("provider request timed out")
	ErrProviderTransient           = errors.New("transient provider failure")
	ErrProviderUnavailable         = errors.New("provider service unavailable")
	ErrProviderRateLimited         = errors.New("provider rate limited")
	ErrProviderAuthConfig          = errors.New("provider authentication or configuration error")
	ErrAmbiguousOutcome            = errors.New("provider response timed out with ambiguous payment outcome")
	ErrProviderDeclined            = errors.New("payment declined by provider")
	ErrMalformedWebhookEvent       = errors.New("malformed provider webhook payload")
)

// ProviderError carries a normalized error classification, failover safety outcome,
// optional Retry-After hint, and provider code/details.
type ProviderError struct {
	Code       string
	Message    string
	Retryable  bool
	Class      FailureClass
	Outcome    AttemptOutcome
	RetryAfter time.Duration
	Cause      error
}

func (e *ProviderError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Message)
	}
	return e.Message
}

func (e *ProviderError) Unwrap() error { return e.Cause }

// ClassifyError derives normalized failure classification, failover safety outcome,
// and Retry-After delay from err.
func ClassifyError(err error) (FailureClass, AttemptOutcome, time.Duration) {
	if err == nil {
		return FailureNone, OutcomeConfirmedSuccess, 0
	}
	var pe *ProviderError
	if errors.As(err, &pe) {
		cls := pe.Class
		out := pe.Outcome
		if cls == FailureNone {
			cls = classifySentinel(err)
		}
		if out == "" {
			out = defaultOutcomeForClass(cls, err)
		}
		return cls, out, pe.RetryAfter
	}
	cls := classifySentinel(err)
	return cls, defaultOutcomeForClass(cls, err), 0
}

func classifySentinel(err error) FailureClass {
	switch {
	case errors.Is(err, ErrAmbiguousOutcome):
		return FailureTimeout
	case errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrProviderTimeout):
		return FailureTimeout
	case errors.Is(err, ErrProviderUnavailable):
		return FailureUnavailable
	case errors.Is(err, ErrProviderRateLimited):
		return FailureRateLimited
	case errors.Is(err, ErrProviderAuthConfig):
		return FailureAuthConfig
	case errors.Is(err, ErrProviderDeclined):
		return FailureCustomerDecline
	case errors.Is(err, ErrUnsupportedMethod), errors.Is(err, ErrUnsupportedCurrency),
		errors.Is(err, ErrUnsupportedRegion), errors.Is(err, ErrAmountOutOfBounds),
		errors.Is(err, ErrRecurringNotSupported), errors.Is(err, ErrRefundNotSupported),
		errors.Is(err, ErrPartialRefundNotSupported), errors.Is(err, ErrDelayedCaptureNotSupported),
		errors.Is(err, ErrPartialCaptureNotSupported), errors.Is(err, ErrSplitSettlementNotSupported),
		errors.Is(err, ErrBeneficiariesNotSupported), errors.Is(err, ErrPayoutNotSupported),
		errors.Is(err, ErrPayoutLookupNotSupported), errors.Is(err, ErrPayoutReversalNotSupported),
		errors.Is(err, ErrAuthExpired):
		return FailureInvalidRequest
	case errors.Is(err, ErrProviderTransient):
		return FailureConnection
	default:
		var ne net.Error
		if errors.As(err, &ne) {
			if ne.Timeout() {
				return FailureTimeout
			}
			return FailureConnection
		}
		return FailureInternalError
	}
}

func defaultOutcomeForClass(class FailureClass, err error) AttemptOutcome {
	if errors.Is(err, ErrAmbiguousOutcome) {
		return OutcomeUnknownTimeout
	}
	switch class {
	case FailureConnection, FailureTimeout:
		return OutcomePreSendFailure
	case FailureUnavailable, FailureInternalError, FailureRateLimited, FailureAuthConfig, FailureInvalidRequest:
		return OutcomeDefiniteRejection
	case FailureCustomerDecline:
		return OutcomeConfirmedFailure
	default:
		return OutcomeDefiniteRejection
	}
}

// IsRetryable reports whether err is safe to retry for idempotent provider calls.
// Ambiguous outcomes are never retried blindly without first verifying upstream state.
func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	_, outcome, _ := ClassifyError(err)
	if outcome == OutcomeUnknownTimeout {
		return false
	}
	var pe *ProviderError
	if errors.As(err, &pe) {
		return pe.Retryable
	}
	return errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, ErrProviderTimeout) ||
		errors.Is(err, ErrProviderTransient) ||
		errors.Is(err, ErrProviderUnavailable) ||
		errors.Is(err, ErrProviderRateLimited)
}

// ProviderCapabilities declares what currencies, methods, regions, amount bounds,
// and operational features a provider adapter supports.
type ProviderCapabilities struct {
	ProviderCode                      string         `json:"provider_code"`
	DisplayName                       string         `json:"display_name"`
	SupportedCurrencies               []string       `json:"supported_currencies"`
	SupportedMethods                  []string       `json:"supported_methods"`
	SupportedRegions                  []string       `json:"supported_regions"`
	MinAmount                         int64          `json:"min_amount"`
	MaxAmount                         int64          `json:"max_amount"`
	MerchantAccountRequired           bool           `json:"merchant_account_required"`
	Environment                       string         `json:"environment"` // "sandbox" | "production"
	SupportsRefunds                   bool           `json:"supports_refunds"`
	SupportsPartialRefunds            bool           `json:"supports_partial_refunds"`
	SupportsCapture                   bool           `json:"supports_capture"`
	SupportsDelayedCapture            bool           `json:"supports_delayed_capture"`
	SupportsPartialCapture            bool           `json:"supports_partial_capture"`
	SupportsAuthorization             bool           `json:"supports_authorization"`
	SupportsRecurring                 bool           `json:"supports_recurring"`
	SupportsSplitSettlement           bool           `json:"supports_split_settlement"`
	SupportsManagedBeneficiaries      bool           `json:"supports_managed_beneficiaries"`
	SupportsPayouts                   bool           `json:"supports_payouts"`
	SupportsPayoutStatusLookup        bool           `json:"supports_payout_status_lookup"`
	SupportsPayoutReversal            bool           `json:"supports_payout_reversal"`
	SupportsDisputeNotifications      bool           `json:"supports_dispute_notifications"`
	SupportsDisputeRetrieval          bool           `json:"supports_dispute_retrieval"`
	SupportsDisputeStatusLookup       bool           `json:"supports_dispute_status_lookup"`
	SupportsEvidenceSubmission        bool           `json:"supports_evidence_submission"`
	SupportsEvidenceFileUploads       bool           `json:"supports_evidence_file_uploads"`
	SupportsEvidenceSubmissionUpdates bool           `json:"supports_evidence_submission_updates"`
	SupportsDisputeWithdrawal         bool           `json:"supports_dispute_withdrawal"`
	SupportsDisputeOutcomeEvents      bool           `json:"supports_dispute_outcome_events"`
	SupportsDisputeFeeInfo            bool           `json:"supports_dispute_fee_info"`
	SupportsDisputeReconciliation     bool           `json:"supports_dispute_reconciliation"`
	AllowsLateEvidenceSubmission      bool           `json:"allows_late_evidence_submission"`
	Restrictions                      map[string]any `json:"restrictions,omitempty"`
	Enabled                           bool           `json:"enabled"`
	Priority                          int            `json:"priority"`
	CapacityPerMinute                 int            `json:"capacity_per_minute"`
}

// EligibilityCheck defines payment request dimensions evaluated against ProviderCapabilities.
type EligibilityCheck struct {
	Method             string
	Currency           string
	Region             string
	Amount             int64
	Environment        string
	HasMerchantAccount bool
	RequiresRecurring  bool
}

// ValidateEligibility verifies every hard capability constraint before routing scores are calculated.
func (c ProviderCapabilities) ValidateEligibility(req EligibilityCheck) error {
	if !c.Enabled {
		return ErrProviderDisabled
	}
	if req.Environment != "" && c.Environment != "" && !strings.EqualFold(c.Environment, req.Environment) {
		return fmt.Errorf("%w: environment %q != %q", ErrProviderDisabled, c.Environment, req.Environment)
	}
	if c.MerchantAccountRequired && !req.HasMerchantAccount {
		return ErrMissingMerchantAcct
	}
	if req.RequiresRecurring && !c.SupportsRecurring {
		return ErrRecurringNotSupported
	}
	method := strings.ToLower(strings.TrimSpace(req.Method))
	if !containsFold(c.SupportedMethods, method) {
		return ErrUnsupportedMethod
	}
	cur := strings.ToUpper(strings.TrimSpace(req.Currency))
	if !containsFold(c.SupportedCurrencies, cur) {
		return ErrUnsupportedCurrency
	}
	reg := strings.ToUpper(strings.TrimSpace(req.Region))
	if reg != "" && len(c.SupportedRegions) > 0 && !supportsRegion(c.SupportedRegions, reg) {
		return ErrUnsupportedRegion
	}
	if req.Amount <= 0 || (c.MinAmount > 0 && req.Amount < c.MinAmount) || (c.MaxAmount > 0 && req.Amount > c.MaxAmount) {
		return ErrAmountOutOfBounds
	}
	return nil
}

func supportsRegion(supported []string, region string) bool {
	for _, s := range supported {
		norm := strings.ToUpper(strings.TrimSpace(s))
		if norm == "*" || norm == "GLOBAL" || norm == region {
			return true
		}
	}
	return false
}

func containsFold(items []string, target string) bool {
	for _, it := range items {
		if strings.EqualFold(strings.TrimSpace(it), target) {
			return true
		}
	}
	return false
}

// CreateCheckoutRequest contains normalized parameters sent to a provider adapter.
type CreateCheckoutRequest struct {
	PaymentID          uuid.UUID
	SessionID          uuid.UUID
	PaymentLinkID      uuid.UUID
	MerchantID         uuid.UUID
	CustomerID         *uuid.UUID
	MerchantAccountRef string
	AuthorizationRef   string // authorized recurring payment token or mandate reference
	Recurring          bool
	Amount             int64
	Currency           string
	PaymentMethod      string
	Region             string
	Description        string
	ReturnURL          string
	CancelURL          string
	Scenario           string // optional sandbox test scenario
	Idempotency        string
}

// CheckoutResult is the normalized provider response for CreateCheckoutSession.
type CheckoutResult struct {
	Provider          string
	ProviderReference string
	ActionURL         string
	Status            string // PENDING, SUCCEEDED, FAILED
	FailureCode       string
	FailureReason     string
	Metadata          map[string]any
}

// VerifyRequest identifies a payment to verify against the upstream provider.
type VerifyRequest struct {
	PaymentID         uuid.UUID
	ProviderReference string
	ScenarioOverride  string // used only in test/sandbox confirmation flows when allowed
}

// PaymentStatusResult is the normalized provider payment inspection response.
type PaymentStatusResult struct {
	Provider          string
	ProviderReference string
	Status            string // PENDING, SUCCEEDED, FAILED
	Amount            int64
	Currency          string
	FailureCode       string
	FailureReason     string
}

// RefundRequest requests a refund from a supporting provider.
type RefundRequest struct {
	PaymentID         uuid.UUID
	ProviderReference string
	Amount            int64
	Currency          string
	Partial           bool
	Reason            string
	Idempotency       string
	Scenario          string
}

// RefundResult reports normalized refund status.
type RefundResult struct {
	RefundReference string
	Status          string
	FailureCode     string
	FailureReason   string
	Simulated       bool
	Metadata        map[string]any
}

// AuthorizeRequest requests provider-side authorization without immediate capture.
type AuthorizeRequest struct {
	PaymentID          uuid.UUID
	EscrowID           uuid.UUID
	MerchantID         uuid.UUID
	MerchantAccountRef string
	Amount             int64
	Currency           string
	PaymentMethod      string
	Region             string
	Description        string
	Idempotency        string
	Scenario           string
}

// AuthorizeResult reports normalized delayed-capture authorization status.
type AuthorizeResult struct {
	Provider          string
	ProviderReference string
	Status            string // AUTHORIZED, FAILED, PENDING
	ExpiresAt         time.Time
	FailureCode       string
	FailureReason     string
	Simulated         bool
	Metadata          map[string]any
}

// CaptureRequest captures full or partial authorized funds at the provider.
type CaptureRequest struct {
	PaymentID         uuid.UUID
	ProviderReference string
	Amount            int64
	Currency          string
	Partial           bool
	Idempotency       string
	Scenario          string
}

// CaptureResult reports normalized capture status.
type CaptureResult struct {
	Provider          string
	ProviderReference string
	CaptureReference  string
	Amount            int64
	Currency          string
	Status            string // SUCCEEDED, FAILED, PENDING
	FailureCode       string
	FailureReason     string
	Simulated         bool
	Metadata          map[string]any
}

// BeneficiaryRegistrationRequest creates or verifies a provider-managed recipient reference.
type BeneficiaryRegistrationRequest struct {
	BeneficiaryID uuid.UUID
	MerchantID    uuid.UUID
	DisplayName   string
	Currency      string
	ExternalRef   string
	PayoutMethod  string
}

// BeneficiaryRegistrationResult summarizes safe provider beneficiary metadata.
type BeneficiaryRegistrationResult struct {
	Provider               string
	ProviderBeneficiaryRef string
	KYCStatus              string
	EligibleForPayouts     bool
	Simulated              bool
	Metadata               map[string]any
}

// PayoutRequest initiates a disbursement to a managed beneficiary reference.
type PayoutRequest struct {
	PayoutID               uuid.UUID
	EscrowID               uuid.UUID
	MerchantID             uuid.UUID
	BeneficiaryID          uuid.UUID
	ProviderBeneficiaryRef string
	PayoutMethod           string
	Amount                 int64
	Currency               string
	Idempotency            string
	Description            string
	Scenario               string
}

// PayoutResult reports normalized provider payout initiation outcome.
type PayoutResult struct {
	Provider          string
	ProviderPayoutRef string
	Status            string // PENDING, SUCCEEDED, FAILED, REVERSED
	FailureCode       string
	FailureReason     string
	Simulated         bool
	Metadata          map[string]any
}

// PayoutStatusResult reports normalized status returned by LookupPayoutStatus.
type PayoutStatusResult struct {
	Provider          string
	ProviderPayoutRef string
	Found             bool
	Status            string // PENDING, SUCCEEDED, FAILED, REVERSED, UNKNOWN
	Amount            int64
	Currency          string
	FailureCode       string
	FailureReason     string
	Simulated         bool
	Metadata          map[string]any
}

// ReversePayoutRequest requests reversal of an accepted/settled payout if supported.
type ReversePayoutRequest struct {
	PayoutID          uuid.UUID
	ProviderPayoutRef string
	Amount            int64
	Currency          string
	Reason            string
	Idempotency       string
}

// ReversePayoutResult reports payout reversal outcome.
type ReversePayoutResult struct {
	Provider          string
	ReversalReference string
	Status            string
	Simulated         bool
	Metadata          map[string]any
}

// SplitRecipientInput describes one beneficiary share for native provider split settlement.
type SplitRecipientInput struct {
	BeneficiaryID          uuid.UUID
	ProviderBeneficiaryRef string
	Amount                 int64
	Currency               string
}

// SplitSettlementRequest requests native provider-managed split settlement.
type SplitSettlementRequest struct {
	PaymentID         uuid.UUID
	ProviderReference string
	TotalAmount       int64
	Currency          string
	Recipients        []SplitRecipientInput
	Idempotency       string
}

// SplitSettlementResult summarizes native provider-managed split settlement.
type SplitSettlementResult struct {
	Provider       string
	SplitReference string
	Status         string
	Simulated      bool
	Metadata       map[string]any
}

// DelayedCaptureProvider is implemented by adapters supporting separate authorize + capture.
type DelayedCaptureProvider interface {
	AuthorizePayment(ctx context.Context, req AuthorizeRequest) (AuthorizeResult, error)
	CapturePayment(ctx context.Context, req CaptureRequest) (CaptureResult, error)
	VoidAuthorization(ctx context.Context, providerRef string) error
}

// PayoutProvider is implemented by adapters supporting managed beneficiaries and payouts.
type PayoutProvider interface {
	CreateBeneficiaryReference(ctx context.Context, req BeneficiaryRegistrationRequest) (BeneficiaryRegistrationResult, error)
	CreatePayout(ctx context.Context, req PayoutRequest) (PayoutResult, error)
	LookupPayoutStatus(ctx context.Context, providerPayoutRef, idempotencyKey string) (PayoutStatusResult, error)
	ReversePayout(ctx context.Context, req ReversePayoutRequest) (ReversePayoutResult, error)
}

// SplitSettlementProvider is implemented by adapters supporting native split settlement.
type SplitSettlementProvider interface {
	ExecuteSplitSettlement(ctx context.Context, req SplitSettlementRequest) (SplitSettlementResult, error)
}

// WebhookEvent is the normalized event decoded from an authentic inbound provider webhook.
type WebhookEvent struct {
	Provider           string
	ObjectType         string // "payment" | "payout" | "refund" | "dispute"
	EventID            string
	EventType          string
	ProviderReference  string
	ProviderDisputeRef string
	Status             string // SUCCEEDED, FAILED, PENDING, REVERSED, AUTHORIZED, OPENED, EVIDENCE_REQUIRED, WON, LOST, etc.
	Amount             int64
	Currency           string
	ReasonCode         string
	ReasonDescription  string
	Network            string
	DeadlineAt         *time.Time
	FeeAmount          int64
	FeeCurrency        string
	FundsWithheld      bool
	WithheldAmount     int64
	ReturnedAmount     int64
	FailureCode        string
	FailureReason      string
	Simulated          bool
	Metadata           map[string]any
	RawPayload         []byte
}

// MerchantAccountConfig binds a merchant to a provider's external sub-account identifier.
type MerchantAccountConfig struct {
	AccountID          uuid.UUID
	ProviderCode       string
	MerchantID         uuid.UUID
	ExternalAccountRef string
	Status             string // active, disabled, suspended
	Environment        string
	WeightOverride     *int
	PriorityOverride   *int
}

// PaymentProvider is implemented by each payment gateway / PSP adapter.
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

type providerEntry struct {
	adapter  PaymentProvider
	enabled  bool
	priority int
	override *ProviderCapabilities
}

// Registry stores configured PaymentProvider instances, validates duplicates,
// tracks runtime enable/disable and capability overrides, and resolves candidates.
type Registry struct {
	mu               sync.RWMutex
	providers        map[string]*providerEntry
	order            []string
	merchantAccounts map[string]map[uuid.UUID]MerchantAccountConfig // providerCode -> merchantID -> account
}

// NewRegistry returns an initialized provider Registry.
func NewRegistry(ps ...PaymentProvider) *Registry {
	r := &Registry{
		providers:        make(map[string]*providerEntry),
		merchantAccounts: make(map[string]map[uuid.UUID]MerchantAccountConfig),
	}
	for _, p := range ps {
		r.Register(p)
	}
	return r
}

// RegisterStrict registers p and returns ErrDuplicateProvider if its canonical code
// is already registered or an error if configuration is invalid.
func (r *Registry) RegisterStrict(p PaymentProvider) error {
	if p == nil {
		return fmt.Errorf("%w: nil provider", ErrProviderNotFound)
	}
	name := strings.ToLower(strings.TrimSpace(p.Name()))
	if name == "" {
		return fmt.Errorf("provider name is required")
	}
	caps, err := p.Capabilities(context.Background())
	if err != nil {
		return fmt.Errorf("provider %s capabilities: %w", name, err)
	}
	env := strings.ToLower(strings.TrimSpace(caps.Environment))
	if env != "" && env != EnvironmentSandbox && env != EnvironmentProduction {
		return fmt.Errorf("provider %s: invalid environment %q", name, caps.Environment)
	}
	if caps.MinAmount < 0 || (caps.MaxAmount > 0 && caps.MaxAmount < caps.MinAmount) {
		return fmt.Errorf("provider %s: invalid amount range [%d, %d]", name, caps.MinAmount, caps.MaxAmount)
	}
	if len(caps.SupportedCurrencies) == 0 || len(caps.SupportedMethods) == 0 {
		return fmt.Errorf("provider %s: supported_currencies and supported_methods are required", name)
	}
	priority := caps.Priority
	if priority <= 0 {
		priority = 100
	}
	enabled := caps.Enabled

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.providers[name]; exists {
		return fmt.Errorf("%w: %s", ErrDuplicateProvider, name)
	}
	r.providers[name] = &providerEntry{
		adapter:  p,
		enabled:  enabled,
		priority: priority,
	}
	r.order = append(r.order, name)
	return nil
}

// Register adds p to the registry if not already registered, preserving existing
// registrations cleanly.
func (r *Registry) Register(p PaymentProvider) {
	if p == nil {
		return
	}
	_ = r.RegisterStrict(p)
}

// SetEnabled toggles whether providerCode may receive new payments.
func (r *Registry) SetEnabled(providerCode string, enabled bool) error {
	name := strings.ToLower(strings.TrimSpace(providerCode))
	r.mu.Lock()
	defer r.mu.Unlock()
	ent, ok := r.providers[name]
	if !ok {
		return ErrProviderNotFound
	}
	ent.enabled = enabled
	if ent.override != nil {
		ent.override.Enabled = enabled
	}
	return nil
}

// IsEnabled reports whether providerCode is registered and enabled.
func (r *Registry) IsEnabled(providerCode string) bool {
	name := strings.ToLower(strings.TrimSpace(providerCode))
	r.mu.RLock()
	defer r.mu.RUnlock()
	ent, ok := r.providers[name]
	return ok && ent.enabled
}

// ApplyCapabilityOverride updates runtime capability metadata (from DB admin settings)
// for a registered provider without altering secrets or adapter identity.
func (r *Registry) ApplyCapabilityOverride(providerCode string, caps ProviderCapabilities) error {
	name := strings.ToLower(strings.TrimSpace(providerCode))
	r.mu.Lock()
	defer r.mu.Unlock()
	ent, ok := r.providers[name]
	if !ok {
		return ErrProviderNotFound
	}
	cp := caps
	cp.ProviderCode = name
	cp.SupportedCurrencies = slices.Clone(caps.SupportedCurrencies)
	cp.SupportedMethods = slices.Clone(caps.SupportedMethods)
	cp.SupportedRegions = slices.Clone(caps.SupportedRegions)
	ent.enabled = caps.Enabled
	if caps.Priority > 0 {
		ent.priority = caps.Priority
	}
	ent.override = &cp
	return nil
}

// SetMerchantAccount configures a merchant-specific external account mapping for providerCode.
func (r *Registry) SetMerchantAccount(cfg MerchantAccountConfig) error {
	code := strings.ToLower(strings.TrimSpace(cfg.ProviderCode))
	if code == "" || cfg.MerchantID == uuid.Nil {
		return fmt.Errorf("provider code and merchant_id are required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.providers[code]; !ok {
		return ErrProviderNotFound
	}
	if r.merchantAccounts[code] == nil {
		r.merchantAccounts[code] = make(map[uuid.UUID]MerchantAccountConfig)
	}
	cfg.ProviderCode = code
	r.merchantAccounts[code][cfg.MerchantID] = cfg
	return nil
}

// MerchantAccount looks up a merchant-specific provider account mapping.
func (r *Registry) MerchantAccount(providerCode string, merchantID uuid.UUID) (MerchantAccountConfig, bool) {
	code := strings.ToLower(strings.TrimSpace(providerCode))
	r.mu.RLock()
	defer r.mu.RUnlock()
	m := r.merchantAccounts[code]
	if m == nil {
		return MerchantAccountConfig{}, false
	}
	cfg, ok := m[merchantID]
	return cfg, ok
}

// Get looks up a configured provider by name regardless of enablement (for webhooks & VerifyPayment).
func (r *Registry) Get(name string) (PaymentProvider, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ent, ok := r.providers[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return nil, false
	}
	return ent.adapter, true
}

// CapabilitiesFor returns effective capabilities for providerCode (including DB overrides).
func (r *Registry) CapabilitiesFor(ctx context.Context, providerCode string) (ProviderCapabilities, error) {
	name := strings.ToLower(strings.TrimSpace(providerCode))
	r.mu.RLock()
	ent, ok := r.providers[name]
	r.mu.RUnlock()
	if !ok {
		return ProviderCapabilities{}, ErrProviderNotFound
	}
	return r.entryCapabilities(ctx, ent)
}

func (r *Registry) entryCapabilities(ctx context.Context, ent *providerEntry) (ProviderCapabilities, error) {
	base, err := ent.adapter.Capabilities(ctx)
	if err != nil {
		return ProviderCapabilities{}, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if ent.override != nil {
		ov := *ent.override
		ov.Enabled = ent.enabled
		if ent.priority > 0 {
			ov.Priority = ent.priority
		}
		if len(ov.SupportedCurrencies) == 0 {
			ov.SupportedCurrencies = base.SupportedCurrencies
		}
		if len(ov.SupportedMethods) == 0 {
			ov.SupportedMethods = base.SupportedMethods
		}
		if len(ov.SupportedRegions) == 0 {
			ov.SupportedRegions = base.SupportedRegions
		}
		if ov.DisplayName == "" {
			ov.DisplayName = base.DisplayName
		}
		if ov.Environment == "" {
			ov.Environment = base.Environment
		}
		return ov, nil
	}
	base.Enabled = ent.enabled
	if ent.priority > 0 {
		base.Priority = ent.priority
	}
	return base, nil
}

// ListCapabilities returns effective capabilities for all registered providers sorted by priority then code.
func (r *Registry) ListCapabilities(ctx context.Context) ([]ProviderCapabilities, error) {
	r.mu.RLock()
	entries := make([]*providerEntry, 0, len(r.order))
	for _, code := range r.order {
		if ent, ok := r.providers[code]; ok {
			entries = append(entries, ent)
		}
	}
	r.mu.RUnlock()

	out := make([]ProviderCapabilities, 0, len(entries))
	for _, ent := range entries {
		caps, err := r.entryCapabilities(ctx, ent)
		if err != nil {
			return nil, err
		}
		out = append(out, caps)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Priority != out[j].Priority {
			return out[i].Priority < out[j].Priority
		}
		return out[i].ProviderCode < out[j].ProviderCode
	})
	return out, nil
}

// ResolveMethod returns the highest-priority enabled provider configured for paymentMethod
// and verifies currency support. Used for deterministic single-provider resolution and
// Milestone 3 compatibility when full routing policies are not consulted directly.
func (r *Registry) ResolveMethod(method, currency string) (PaymentProvider, error) {
	capsList, err := r.ListCapabilities(context.Background())
	if err != nil {
		return nil, err
	}
	targetMethod := strings.ToLower(strings.TrimSpace(method))
	targetCurrency := strings.ToUpper(strings.TrimSpace(currency))

	var methodMatchedAny bool
	var methodMatchedEnabled bool
	for _, caps := range capsList {
		if !containsFold(caps.SupportedMethods, targetMethod) {
			continue
		}
		methodMatchedAny = true
		if !caps.Enabled {
			continue
		}
		methodMatchedEnabled = true
		if containsFold(caps.SupportedCurrencies, targetCurrency) {
			p, _ := r.Get(caps.ProviderCode)
			return p, nil
		}
	}
	if !methodMatchedAny {
		return nil, ErrUnsupportedMethod
	}
	if !methodMatchedEnabled {
		return nil, ErrProviderDisabled
	}
	return nil, ErrUnsupportedCurrency
}

// SupportedMethods returns all unique enabled external methods supporting currency.
func (r *Registry) SupportedMethods(currency string) []string {
	capsList, err := r.ListCapabilities(context.Background())
	if err != nil {
		return nil
	}
	cur := strings.ToUpper(strings.TrimSpace(currency))
	seen := make(map[string]struct{})
	var out []string
	for _, caps := range capsList {
		if !caps.Enabled || !containsFold(caps.SupportedCurrencies, cur) {
			continue
		}
		for _, m := range caps.SupportedMethods {
			norm := strings.ToLower(strings.TrimSpace(m))
			if norm == "" {
				continue
			}
			if _, ok := seen[norm]; !ok {
				seen[norm] = struct{}{}
				out = append(out, norm)
			}
		}
	}
	sort.Strings(out)
	return out
}

// Policy controls timeout and retry behavior for idempotent provider calls.
type Policy struct {
	Timeout     time.Duration
	MaxAttempts int
	BaseBackoff time.Duration
	MaxBackoff  time.Duration
}

// DefaultPolicy provides safe defaults for external provider adapter invocations.
func DefaultPolicy() Policy {
	return Policy{
		Timeout:     4 * time.Second,
		MaxAttempts: 2,
		BaseBackoff: 100 * time.Millisecond,
		MaxBackoff:  1500 * time.Millisecond,
	}
}

// AttemptRecord summarizes one invocation attempt for persistence in provider_attempts.
type AttemptRecord struct {
	AttemptNumber     int
	ResponseReference string
	Status            string // succeeded, pending, failed, timeout, unknown
	ErrorCode         string
	ErrorMessage      string
	FailureClass      FailureClass
	Outcome           AttemptOutcome
	LatencyMs         int
	StartedAt         time.Time
	CompletedAt       time.Time
}

// ExecuteWithPolicy invokes fn up to policy.MaxAttempts times when safe retryable
// errors occur, honoring RetryAfter hints and never blindly retrying ambiguous timeouts.
func ExecuteWithPolicy[T any](
	ctx context.Context,
	policy Policy,
	onAttempt func(AttemptRecord),
	classifySuccess func(T) (ref string, status string),
	fn func(ctx context.Context) (T, error),
) (T, error) {
	if policy.Timeout <= 0 {
		policy.Timeout = 4 * time.Second
	}
	if policy.MaxAttempts < 1 {
		policy.MaxAttempts = 1
	}
	if policy.MaxBackoff <= 0 {
		policy.MaxBackoff = 2 * time.Second
	}
	var zero T
	var lastErr error
	for attempt := 1; attempt <= policy.MaxAttempts; attempt++ {
		callCtx, cancel := context.WithTimeout(ctx, policy.Timeout)
		started := time.Now().UTC()
		res, err := fn(callCtx)
		completed := time.Now().UTC()
		elapsed := int(completed.Sub(started).Milliseconds())
		cancel()

		if err == nil {
			ref, st := classifySuccess(res)
			out := OutcomeConfirmedSuccess
			if st == "pending" {
				out = OutcomeAcceptedPending
			} else if st == "failed" {
				out = OutcomeConfirmedFailure
			}
			cls := FailureNone
			if st == "failed" {
				cls = FailureCustomerDecline
			}
			if onAttempt != nil {
				onAttempt(AttemptRecord{
					AttemptNumber:     attempt,
					ResponseReference: ref,
					Status:            st,
					FailureClass:      cls,
					Outcome:           out,
					LatencyMs:         elapsed,
					StartedAt:         started,
					CompletedAt:       completed,
				})
			}
			return res, nil
		}

		lastErr = err
		cls, outcome, retryAfter := ClassifyError(err)
		rec := AttemptRecord{
			AttemptNumber: attempt,
			Status:        "failed",
			ErrorMessage:  err.Error(),
			FailureClass:  cls,
			Outcome:       outcome,
			LatencyMs:     elapsed,
			StartedAt:     started,
			CompletedAt:   completed,
		}
		var pe *ProviderError
		if errors.As(err, &pe) {
			rec.ErrorCode = pe.Code
			rec.ErrorMessage = pe.Message
		}
		switch {
		case outcome == OutcomeUnknownTimeout:
			rec.Status = "unknown"
			if rec.ErrorCode == "" {
				rec.ErrorCode = "ambiguous_timeout"
			}
		case cls == FailureTimeout:
			rec.Status = "timeout"
			if rec.ErrorCode == "" {
				rec.ErrorCode = "timeout"
			}
		}
		if onAttempt != nil {
			onAttempt(rec)
		}
		if !IsRetryable(err) || attempt == policy.MaxAttempts {
			break
		}
		shift := min(attempt-1, 10)
		wait := policy.BaseBackoff * time.Duration(1<<shift)
		if wait > 0 {
			jitter := time.Duration(rand.Int64N(int64(wait/4) + 1))
			wait += jitter
		}
		if retryAfter > wait {
			wait = retryAfter
		}
		if wait > policy.MaxBackoff {
			if retryAfter > 0 && retryAfter <= 5*time.Second {
				wait = retryAfter
			} else {
				wait = policy.MaxBackoff
			}
		}
		if wait > 0 {
			timer := time.NewTimer(wait)
			select {
			case <-ctx.Done():
				timer.Stop()
				return zero, ctx.Err()
			case <-timer.C:
			}
		}
	}
	return zero, lastErr
}

var (
	reBearerSecret = regexp.MustCompile(`(?i)(Bearer\s+)[A-Za-z0-9._\-+/=]+`)
	reKVSecret     = regexp.MustCompile(`(?i)((?:api[_-]?key|secret|token|password|authorization)\s*[:=]\s*)[^\s,;]+`)
	rePrefixedKey  = regexp.MustCompile(`\b(?:whsec|sk_live|sk_test|rk_live|rk_test)_[A-Za-z0-9+/=_-]{6,}`)
)

// RedactSensitive strips credential-like patterns before persisting or returning error strings.
func RedactSensitive(msg string) string {
	if msg == "" {
		return ""
	}
	out := reBearerSecret.ReplaceAllString(msg, "${1}[REDACTED]")
	out = reKVSecret.ReplaceAllString(out, "${1}[REDACTED]")
	out = rePrefixedKey.ReplaceAllString(out, "[REDACTED_KEY]")
	if len(out) > 512 {
		out = out[:512]
	}
	return out
}
