// Package sandbox implements a configurable, deterministic external payment
// provider adapter for local development, multi-provider routing simulations,
// sandbox checkouts, and automated verification. Sandbox providers never process real money.
package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/webhook/signature"
	"github.com/google/uuid"
)

const (
	// ProviderName is the canonical name registered for primary Sandbox.
	ProviderName = "sandbox"

	MethodCard = "sandbox_card"
	MethodUPI  = "sandbox_upi"

	ScenarioSuccess          = "success"
	ScenarioFail             = "fail"
	ScenarioDecline          = "decline"
	ScenarioPending          = "pending"
	ScenarioTimeout          = "timeout"
	ScenarioPreSendFailure   = "pre_send_failure"
	ScenarioUnavailable      = "unavailable"
	ScenarioRateLimited      = "rate_limited"
	ScenarioAuthError        = "auth_error"
	ScenarioAmbiguousTimeout = "ambiguous_timeout"
	ScenarioDelayed          = "delayed"
)

// ScriptedOutcome controls one deterministic next invocation on Provider when queued
// for repeatable failure-injection, failover, circuit-breaker, or ambiguous tests.
type ScriptedOutcome struct {
	Scenario         string        // success|fail|pending|timeout|pre_send_failure|unavailable|rate_limited|auth_error|ambiguous_timeout|delayed
	Delay            time.Duration // optional latency injection
	RetryAfter       time.Duration // optional 429 Retry-After duration
	VerifyResolution string        // status stored on ambiguous_timeout for VerifyPayment/FetchPayment discovery
	FailureCode      string
	FailureReason    string
}

// Config configures a deterministic Sandbox provider instance.
type Config struct {
	Name                              string        // defaults to "sandbox"
	DisplayName                       string        // defaults to friendly name derived from Name
	WebhookSecret                     string        // whsec_... HMAC secret for signed sandbox callbacks
	TimeoutDelay                      time.Duration // optional sleep used by ScenarioTimeout/Delayed
	Methods                           []string      // defaults to ["sandbox_card", "sandbox_upi", "card", "upi"]
	Currencies                        []string      // defaults to ["INR", "USD", "EUR", "GBP", "JPY"]
	Regions                           []string      // defaults to ["GLOBAL", "IN", "US", "EU", "GB", "JP"]
	MinAmount                         int64         // defaults to 50
	MaxAmount                         int64         // defaults to 100_000_000
	Environment                       string        // defaults to provider.EnvironmentSandbox
	Priority                          int           // defaults to 1
	CapacityPerMinute                 int           // defaults to 1000
	SupportsRefunds                   bool
	SupportsPartialRefunds            bool
	SupportsCapture                   bool
	SupportsDelayedCapture            bool
	SupportsPartialCapture            bool
	SupportsAuthorization             bool
	SupportsRecurring                 bool
	SupportsSplitSettlement           bool
	SupportsManagedBeneficiaries      bool
	SupportsPayouts                   bool
	SupportsPayoutStatusLookup        bool
	SupportsPayoutReversal            bool
	SupportsDisputeNotifications      bool
	SupportsDisputeRetrieval          bool
	SupportsDisputeStatusLookup       bool
	SupportsEvidenceSubmission        bool
	SupportsEvidenceFileUploads       bool
	SupportsEvidenceSubmissionUpdates bool
	SupportsDisputeWithdrawal         bool
	SupportsDisputeOutcomeEvents      bool
	SupportsDisputeFeeInfo            bool
	SupportsDisputeReconciliation     bool
	AllowsLateEvidenceSubmission      bool
	Disabled                          bool
}

type paymentState struct {
	ref        string
	amount     int64
	captured   int64
	refunded   int64
	currency   string
	status     string // PENDING | AUTHORIZED | SUCCEEDED | FAILED
	authorized bool
	expiresAt  time.Time
	code       string
	reason     string
}

type payoutState struct {
	ref      string
	idem     string
	amount   int64
	currency string
	status   string
	code     string
	reason   string
	reversed bool
}

// Provider is a deterministic simulated payment gateway implementing PaymentProvider,
// DelayedCaptureProvider, PayoutProvider, and SplitSettlementProvider.
type Provider struct {
	name         string
	displayName  string
	secret       string
	timeoutDelay time.Duration
	caps         provider.ProviderCapabilities

	mu              sync.RWMutex
	payments        map[string]paymentState
	payouts         map[string]payoutState
	payoutByIdem    map[string]string
	scripted        []ScriptedOutcome
	payoutQueue     []ScriptedOutcome
	refundQueue     []ScriptedOutcome
	calls           atomic.Int64
	payoutCalls     atomic.Int64
	disputeInitOnce sync.Once
	disputeStore    *sandboxDisputeStore
}

// New returns a deterministic Sandbox PaymentProvider.
func New(cfg Config) *Provider {
	name := strings.ToLower(strings.TrimSpace(cfg.Name))
	if name == "" {
		name = ProviderName
	}
	display := strings.TrimSpace(cfg.DisplayName)
	if display == "" {
		display = "Paynest " + strings.ToUpper(strings.ReplaceAll(name, "_", " "))
	}
	secret := strings.TrimSpace(cfg.WebhookSecret)
	if secret == "" {
		// Deterministic development fallback secret when SANDBOX_WEBHOOK_SECRET is unset in dev.
		secret = "whsec_cGF5bmVzdF9zYW5kYm94X2RldmVsb3BtZW50X3NlY3JldA=="
	}
	methods := cfg.Methods
	if len(methods) == 0 {
		methods = []string{MethodCard, MethodUPI, "card", "upi"}
	}
	currencies := cfg.Currencies
	if len(currencies) == 0 {
		currencies = []string{"INR", "USD", "EUR", "GBP", "JPY"}
	}
	regions := cfg.Regions
	if len(regions) == 0 {
		regions = []string{"GLOBAL", "IN", "US", "EU", "GB", "JP"}
	}
	minAmt := cfg.MinAmount
	if minAmt <= 0 {
		minAmt = 50
	}
	maxAmt := cfg.MaxAmount
	if maxAmt <= 0 {
		maxAmt = 100_000_000
	}
	env := strings.ToLower(strings.TrimSpace(cfg.Environment))
	if env == "" {
		env = provider.EnvironmentSandbox
	}
	priority := cfg.Priority
	if priority <= 0 {
		priority = 1
	}
	capPM := cfg.CapacityPerMinute
	if capPM <= 0 {
		capPM = 1000
	}
	authz := cfg.SupportsAuthorization || cfg.SupportsCapture || name != ""
	caps := provider.ProviderCapabilities{
		ProviderCode:                      name,
		DisplayName:                       display,
		SupportedCurrencies:               slices.Clone(currencies),
		SupportedMethods:                  slices.Clone(methods),
		SupportedRegions:                  slices.Clone(regions),
		MinAmount:                         minAmt,
		MaxAmount:                         maxAmt,
		Environment:                       env,
		SupportsRefunds:                   cfg.SupportsRefunds,
		SupportsPartialRefunds:            cfg.SupportsPartialRefunds,
		SupportsCapture:                   cfg.SupportsCapture,
		SupportsDelayedCapture:            cfg.SupportsDelayedCapture,
		SupportsPartialCapture:            cfg.SupportsPartialCapture,
		SupportsAuthorization:             authz,
		SupportsRecurring:                 cfg.SupportsRecurring,
		SupportsSplitSettlement:           cfg.SupportsSplitSettlement,
		SupportsManagedBeneficiaries:      cfg.SupportsManagedBeneficiaries,
		SupportsPayouts:                   cfg.SupportsPayouts,
		SupportsPayoutStatusLookup:        cfg.SupportsPayoutStatusLookup,
		SupportsPayoutReversal:            cfg.SupportsPayoutReversal,
		SupportsDisputeNotifications:      cfg.SupportsDisputeNotifications,
		SupportsDisputeRetrieval:          cfg.SupportsDisputeRetrieval,
		SupportsDisputeStatusLookup:       cfg.SupportsDisputeStatusLookup,
		SupportsEvidenceSubmission:        cfg.SupportsEvidenceSubmission,
		SupportsEvidenceFileUploads:       cfg.SupportsEvidenceFileUploads,
		SupportsEvidenceSubmissionUpdates: cfg.SupportsEvidenceSubmissionUpdates,
		SupportsDisputeWithdrawal:         cfg.SupportsDisputeWithdrawal,
		SupportsDisputeOutcomeEvents:      cfg.SupportsDisputeOutcomeEvents,
		SupportsDisputeFeeInfo:            cfg.SupportsDisputeFeeInfo,
		SupportsDisputeReconciliation:     cfg.SupportsDisputeReconciliation,
		AllowsLateEvidenceSubmission:      cfg.AllowsLateEvidenceSubmission,
		Enabled:                           !cfg.Disabled,
		Priority:                          priority,
		CapacityPerMinute:                 capPM,
	}
	return &Provider{
		name:         name,
		displayName:  display,
		secret:       secret,
		timeoutDelay: cfg.TimeoutDelay,
		caps:         caps,
		payments:     make(map[string]paymentState),
		payouts:      make(map[string]payoutState),
		payoutByIdem: make(map[string]string),
	}
}

func (p *Provider) Name() string { return p.name }

func (p *Provider) Capabilities(_ context.Context) (provider.ProviderCapabilities, error) {
	cp := p.caps
	cp.SupportedCurrencies = slices.Clone(p.caps.SupportedCurrencies)
	cp.SupportedMethods = slices.Clone(p.caps.SupportedMethods)
	cp.SupportedRegions = slices.Clone(p.caps.SupportedRegions)
	return cp, nil
}

func (p *Provider) SupportedMethods() []string {
	return slices.Clone(p.caps.SupportedMethods)
}

func (p *Provider) SupportedCurrencies() []string {
	return slices.Clone(p.caps.SupportedCurrencies)
}

// WebhookSecret returns the active signing secret used for sandbox webhook signatures.
func (p *Provider) WebhookSecret() string { return p.secret }

// Calls returns the total number of CreateCheckoutSession invocations received.
func (p *Provider) Calls() int { return int(p.calls.Load()) }

// PayoutCalls returns the total number of CreatePayout invocations received.
func (p *Provider) PayoutCalls() int { return int(p.payoutCalls.Load()) }

// EnqueueOutcomes pushes deterministic scripted outcomes for subsequent CreateCheckoutSession
// calls on this provider instance (useful for automated failover, circuit-breaker, and recovery tests).
func (p *Provider) EnqueueOutcomes(outcomes ...ScriptedOutcome) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.scripted = append(p.scripted, outcomes...)
}

// EnqueuePayoutOutcomes pushes deterministic scripted outcomes for subsequent CreatePayout calls.
func (p *Provider) EnqueuePayoutOutcomes(outcomes ...ScriptedOutcome) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.payoutQueue = append(p.payoutQueue, outcomes...)
}

// EnqueueRefundOutcomes pushes deterministic scripted outcomes for subsequent RefundPayment calls.
func (p *Provider) EnqueueRefundOutcomes(outcomes ...ScriptedOutcome) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refundQueue = append(p.refundQueue, outcomes...)
}

func (p *Provider) popPayoutScripted() (ScriptedOutcome, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.payoutQueue) == 0 {
		return ScriptedOutcome{}, false
	}
	next := p.payoutQueue[0]
	p.payoutQueue = p.payoutQueue[1:]
	return next, true
}

func (p *Provider) popRefundScripted() (ScriptedOutcome, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.refundQueue) == 0 {
		return ScriptedOutcome{}, false
	}
	next := p.refundQueue[0]
	p.refundQueue = p.refundQueue[1:]
	return next, true
}

func (p *Provider) popScripted() (ScriptedOutcome, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.scripted) == 0 {
		return ScriptedOutcome{}, false
	}
	next := p.scripted[0]
	p.scripted = p.scripted[1:]
	return next, true
}

// CreateCheckoutSession deterministically simulates creating an external payment attempt.
func (p *Provider) CreateCheckoutSession(ctx context.Context, req provider.CreateCheckoutRequest) (provider.CheckoutResult, error) {
	p.calls.Add(1)
	scripted, hasScripted := p.popScripted()

	scenario := normalizeScenario(req.Scenario)
	delay := p.timeoutDelay
	if hasScripted {
		if scripted.Scenario != "" {
			scenario = normalizeScenario(scripted.Scenario)
		}
		if scripted.Delay > 0 {
			delay = scripted.Delay
		}
	}

	if delay > 0 && (scenario == ScenarioTimeout || scenario == ScenarioDelayed || scenario == ScenarioAmbiguousTimeout) {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return provider.CheckoutResult{}, &provider.ProviderError{
				Code:      "sandbox_timeout",
				Message:   "sandbox simulated timeout",
				Retryable: scenario == ScenarioTimeout,
				Class:     provider.FailureTimeout,
				Outcome:   outcomeForScenario(scenario),
				Cause:     causeForScenario(scenario),
			}
		case <-timer.C:
		}
	}

	prefix := "sbx_"
	if p.name != ProviderName {
		prefix = p.name + "_"
	}
	ref := prefix + req.PaymentID.String()

	if req.Recurring {
		if !p.caps.SupportsRecurring {
			return provider.CheckoutResult{}, provider.ErrRecurringNotSupported
		}
		authRef := strings.ToLower(strings.TrimSpace(req.AuthorizationRef))
		if authRef == "" {
			return provider.CheckoutResult{}, &provider.ProviderError{
				Code:    "missing_authorization",
				Message: "recurring payment authorization token is required",
				Class:   provider.FailureInvalidRequest,
				Outcome: provider.OutcomeDefiniteRejection,
				Cause:   provider.ErrProviderDeclined,
			}
		}
		if strings.HasPrefix(authRef, "revoked_") {
			return provider.CheckoutResult{
				Provider:          p.name,
				ProviderReference: ref,
				Status:            provider.StatusFailed,
				FailureCode:       "revoked_mandate",
				FailureReason:     "recurring payment mandate has been revoked",
			}, nil
		}
		if strings.HasPrefix(authRef, "expired_") {
			return provider.CheckoutResult{
				Provider:          p.name,
				ProviderReference: ref,
				Status:            provider.StatusFailed,
				FailureCode:       "expired_payment_method",
				FailureReason:     "authorized recurring payment method has expired",
			}, nil
		}
		if scenario == ScenarioPending && req.Scenario == "" && (!hasScripted || scripted.Scenario == "") {
			scenario = ScenarioSuccess
		}
	}

	switch scenario {
	case ScenarioTimeout:
		return provider.CheckoutResult{}, &provider.ProviderError{
			Code:      "sandbox_timeout",
			Message:   "sandbox simulated timeout",
			Retryable: true,
			Class:     provider.FailureTimeout,
			Outcome:   provider.OutcomePreSendFailure,
			Cause:     provider.ErrProviderTimeout,
		}
	case ScenarioPreSendFailure:
		return provider.CheckoutResult{}, &provider.ProviderError{
			Code:      "connection_refused",
			Message:   "sandbox simulated pre-send connection error",
			Retryable: true,
			Class:     provider.FailureConnection,
			Outcome:   provider.OutcomePreSendFailure,
			Cause:     provider.ErrProviderTransient,
		}
	case ScenarioUnavailable:
		return provider.CheckoutResult{}, &provider.ProviderError{
			Code:      "provider_unavailable",
			Message:   "sandbox simulated 503 service unavailable",
			Retryable: true,
			Class:     provider.FailureUnavailable,
			Outcome:   provider.OutcomeDefiniteRejection,
			Cause:     provider.ErrProviderUnavailable,
		}
	case ScenarioRateLimited:
		ra := 25 * time.Millisecond
		if hasScripted && scripted.RetryAfter > 0 {
			ra = scripted.RetryAfter
		}
		return provider.CheckoutResult{}, &provider.ProviderError{
			Code:       "rate_limited",
			Message:    "sandbox simulated 429 rate limit",
			Retryable:  true,
			Class:      provider.FailureRateLimited,
			Outcome:    provider.OutcomeDefiniteRejection,
			RetryAfter: ra,
			Cause:      provider.ErrProviderRateLimited,
		}
	case ScenarioAuthError:
		return provider.CheckoutResult{}, &provider.ProviderError{
			Code:      "auth_error",
			Message:   "sandbox simulated invalid provider credentials",
			Retryable: false,
			Class:     provider.FailureAuthConfig,
			Outcome:   provider.OutcomeDefiniteRejection,
			Cause:     provider.ErrProviderAuthConfig,
		}
	case ScenarioAmbiguousTimeout:
		// Provider actually accepted/processed the request internally, then response
		// timed out in flight so Paynest must query VerifyPayment/FetchPayment first.
		resolvedStatus := provider.StatusSucceeded
		if hasScripted && scripted.VerifyResolution != "" {
			switch normalizeScenario(scripted.VerifyResolution) {
			case ScenarioFail:
				resolvedStatus = provider.StatusFailed
			case ScenarioPending:
				resolvedStatus = provider.StatusPending
			}
		}
		p.mu.Lock()
		p.payments[ref] = paymentState{
			ref:      ref,
			amount:   req.Amount,
			currency: req.Currency,
			status:   resolvedStatus,
		}
		p.mu.Unlock()
		return provider.CheckoutResult{}, &provider.ProviderError{
			Code:      "ambiguous_timeout",
			Message:   "sandbox response timed out after possible provider acceptance",
			Retryable: false,
			Class:     provider.FailureTimeout,
			Outcome:   provider.OutcomeUnknownTimeout,
			Cause:     provider.ErrAmbiguousOutcome,
		}
	}

	st := paymentState{
		ref:      ref,
		amount:   req.Amount,
		currency: req.Currency,
		status:   provider.StatusPending,
	}
	actionURL := fmt.Sprintf("/checkout/sandbox/%s", ref)
	switch scenario {
	case ScenarioSuccess, ScenarioDelayed:
		st.status = provider.StatusSucceeded
		actionURL = ""
	case ScenarioFail:
		st.status = provider.StatusFailed
		st.code = "sandbox_declined"
		st.reason = "payment declined in sandbox simulation"
		if hasScripted && scripted.FailureCode != "" {
			st.code = scripted.FailureCode
		}
		if hasScripted && scripted.FailureReason != "" {
			st.reason = scripted.FailureReason
		}
		actionURL = ""
	case ScenarioPending:
		st.status = provider.StatusPending
	}

	p.mu.Lock()
	p.payments[ref] = st
	p.mu.Unlock()

	return provider.CheckoutResult{
		Provider:          p.name,
		ProviderReference: ref,
		ActionURL:         actionURL,
		Status:            st.status,
		FailureCode:       st.code,
		FailureReason:     st.reason,
	}, nil
}

// VerifyPayment verifies the current outcome of a sandbox transaction, applying a
// deterministic outcome override when invoked during an explicit sandbox confirmation step.
func (p *Provider) VerifyPayment(_ context.Context, req provider.VerifyRequest) (provider.PaymentStatusResult, error) {
	ref := strings.TrimSpace(req.ProviderReference)
	if ref == "" && req.PaymentID != uuid.Nil {
		prefix := "sbx_"
		if p.name != ProviderName {
			prefix = p.name + "_"
		}
		ref = prefix + req.PaymentID.String()
	}
	if ref == "" {
		return provider.PaymentStatusResult{}, &provider.ProviderError{
			Code:    "missing_reference",
			Message: "provider reference is required",
			Class:   provider.FailureInvalidRequest,
			Outcome: provider.OutcomeDefiniteRejection,
			Cause:   provider.ErrProviderDeclined,
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.payments[ref]
	if !ok {
		st = paymentState{ref: ref, status: provider.StatusPending}
	}
	switch normalizeScenario(req.ScenarioOverride) {
	case ScenarioSuccess:
		if st.status == provider.StatusPending {
			st.status = provider.StatusSucceeded
			st.code = ""
			st.reason = ""
			p.payments[ref] = st
		}
	case ScenarioFail:
		if st.status == provider.StatusPending {
			st.status = provider.StatusFailed
			st.code = "sandbox_declined"
			st.reason = "payment declined in sandbox simulation"
			p.payments[ref] = st
		}
	}
	return provider.PaymentStatusResult{
		Provider:          p.name,
		ProviderReference: ref,
		Status:            st.status,
		Amount:            st.amount,
		Currency:          st.currency,
		FailureCode:       st.code,
		FailureReason:     st.reason,
	}, nil
}

// FetchPayment inspects the stored sandbox status for providerRef.
func (p *Provider) FetchPayment(_ context.Context, providerRef string) (provider.PaymentStatusResult, error) {
	p.mu.RLock()
	st, ok := p.payments[providerRef]
	p.mu.RUnlock()
	if !ok {
		return provider.PaymentStatusResult{
			Provider:          p.name,
			ProviderReference: providerRef,
			Status:            provider.StatusPending,
		}, nil
	}
	return provider.PaymentStatusResult{
		Provider:          p.name,
		ProviderReference: providerRef,
		Status:            st.status,
		Amount:            st.amount,
		Currency:          st.currency,
		FailureCode:       st.code,
		FailureReason:     st.reason,
	}, nil
}

// WebhookPayload is the canonical JSON schema emitted by sandbox provider webhooks.
type WebhookPayload struct {
	EventID            string         `json:"event_id"`
	EventType          string         `json:"event_type"` // payment.*, payout.*, refund.*, dispute.*, chargeback.*
	ProviderReference  string         `json:"provider_reference"`
	ProviderDisputeRef string         `json:"provider_dispute_ref,omitempty"`
	Amount             int64          `json:"amount,omitempty"`
	Currency           string         `json:"currency,omitempty"`
	ReasonCode         string         `json:"reason_code,omitempty"`
	ReasonDescription  string         `json:"reason_description,omitempty"`
	Network            string         `json:"network,omitempty"`
	DeadlineAt         string         `json:"deadline_at,omitempty"`
	FeeAmount          int64          `json:"fee_amount,omitempty"`
	FeeCurrency        string         `json:"fee_currency,omitempty"`
	FundsWithheld      bool           `json:"funds_withheld,omitempty"`
	WithheldAmount     int64          `json:"withheld_amount,omitempty"`
	ReturnedAmount     int64          `json:"returned_amount,omitempty"`
	FailureCode        string         `json:"failure_code,omitempty"`
	FailureReason      string         `json:"failure_reason,omitempty"`
	Metadata           map[string]any `json:"metadata,omitempty"`
}

// SignWebhook creates a signed HTTP header set and serialized payload for sandbox webhook testing.
func (p *Provider) SignWebhook(payload WebhookPayload, sentAt time.Time) (http.Header, []byte, error) {
	if payload.EventID == "" {
		payload.EventID = "evt_" + p.name + "_" + uuid.NewString()
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, nil, err
	}
	h := make(http.Header)
	if err := signature.Sign(h, p.secret, payload.EventID, sentAt, body); err != nil {
		return nil, nil, err
	}
	return h, body, nil
}

// VerifyWebhookSignature verifies the Standard-Webhooks HMAC-SHA256 signature and timestamp window.
func (p *Provider) VerifyWebhookSignature(headers http.Header, body []byte, now time.Time) (provider.WebhookEvent, error) {
	if err := signature.Verify(headers, p.secret, body, now); err != nil {
		if errors.Is(err, signature.ErrTimestamp) {
			return provider.WebhookEvent{}, fmt.Errorf("%w: %v", provider.ErrReplayTimestamp, err)
		}
		return provider.WebhookEvent{}, fmt.Errorf("%w: %v", provider.ErrInvalidSignature, err)
	}
	var payload WebhookPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		return provider.WebhookEvent{}, fmt.Errorf("%w: %v", provider.ErrMalformedWebhookEvent, err)
	}
	eventID := strings.TrimSpace(payload.EventID)
	if eventID == "" {
		eventID = strings.TrimSpace(headers.Get(signature.HeaderID))
	}
	if eventID == "" || strings.TrimSpace(payload.ProviderReference) == "" {
		return provider.WebhookEvent{}, fmt.Errorf("%w: missing event_id or provider_reference", provider.ErrMalformedWebhookEvent)
	}
	var normStatus string
	objType := "payment"
	switch strings.ToLower(strings.TrimSpace(payload.EventType)) {
	case "payment.succeeded", "succeeded", "payment.captured":
		normStatus = provider.StatusSucceeded
	case "payment.failed", "failed":
		normStatus = provider.StatusFailed
	case "payment.pending", "pending":
		normStatus = provider.StatusPending
	case "payment.authorized":
		normStatus = "AUTHORIZED"
	case "payout.succeeded":
		objType = "payout"
		normStatus = provider.StatusSucceeded
	case "payout.failed":
		objType = "payout"
		normStatus = provider.StatusFailed
	case "payout.pending", "payout.processing":
		objType = "payout"
		normStatus = provider.StatusPending
	case "payout.reversed":
		objType = "payout"
		normStatus = "REVERSED"
	case "refund.succeeded":
		objType = "refund"
		normStatus = provider.StatusSucceeded
	case "refund.failed":
		objType = "refund"
		normStatus = provider.StatusFailed
	default:
		if dObj, dStat, ok := parseDisputeWebhookFields(payload.EventType, payload.Metadata); ok {
			objType = dObj
			normStatus = dStat
			break
		}
		return provider.WebhookEvent{}, fmt.Errorf("%w: unknown event_type %q", provider.ErrMalformedWebhookEvent, payload.EventType)
	}
	var deadlinePtr *time.Time
	if strings.TrimSpace(payload.DeadlineAt) != "" {
		if parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(payload.DeadlineAt)); err == nil {
			u := parsed.UTC()
			deadlinePtr = &u
		}
	}
	return provider.WebhookEvent{
		Provider:           p.name,
		ObjectType:         objType,
		EventID:            eventID,
		EventType:          payload.EventType,
		ProviderReference:  payload.ProviderReference,
		ProviderDisputeRef: payload.ProviderDisputeRef,
		Status:             normStatus,
		Amount:             payload.Amount,
		Currency:           payload.Currency,
		ReasonCode:         payload.ReasonCode,
		ReasonDescription:  payload.ReasonDescription,
		Network:            payload.Network,
		DeadlineAt:         deadlinePtr,
		FeeAmount:          payload.FeeAmount,
		FeeCurrency:        payload.FeeCurrency,
		FundsWithheld:      payload.FundsWithheld,
		WithheldAmount:     payload.WithheldAmount,
		ReturnedAmount:     payload.ReturnedAmount,
		FailureCode:        payload.FailureCode,
		FailureReason:      payload.FailureReason,
		Simulated:          true,
		Metadata:           payload.Metadata,
		RawPayload:         append([]byte(nil), body...),
	}, nil
}

// RefundPayment refunds a succeeded payment (full or partial) when supported.
func (p *Provider) RefundPayment(ctx context.Context, req provider.RefundRequest) (provider.RefundResult, error) {
	if !p.caps.SupportsRefunds {
		return provider.RefundResult{}, provider.ErrRefundNotSupported
	}
	scripted, hasScripted := p.popRefundScripted()
	scenario := normalizeScenario(req.Scenario)
	if hasScripted && scripted.Scenario != "" {
		scenario = normalizeScenario(scripted.Scenario)
	}
	if hasScripted && scripted.Delay > 0 {
		timer := time.NewTimer(scripted.Delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return provider.RefundResult{}, provider.ErrProviderTimeout
		case <-timer.C:
		}
	}
	switch scenario {
	case ScenarioAmbiguousTimeout:
		return provider.RefundResult{}, &provider.ProviderError{
			Code:    "refund_ambiguous_timeout",
			Message: "sandbox refund timed out with ambiguous outcome",
			Class:   provider.FailureTimeout,
			Outcome: provider.OutcomeUnknownTimeout,
			Cause:   provider.ErrAmbiguousOutcome,
		}
	case ScenarioTimeout:
		return provider.RefundResult{}, &provider.ProviderError{
			Code:      "sandbox_timeout",
			Message:   "sandbox refund timed out",
			Retryable: true,
			Class:     provider.FailureTimeout,
			Outcome:   provider.OutcomePreSendFailure,
			Cause:     provider.ErrProviderTimeout,
		}
	case ScenarioFail:
		return provider.RefundResult{
			Status:        provider.StatusFailed,
			FailureCode:   cmpOr(scripted.FailureCode, "refund_declined"),
			FailureReason: cmpOr(scripted.FailureReason, "refund declined in sandbox simulation"),
			Simulated:     true,
			Metadata:      map[string]any{"simulated": true},
		}, nil
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.payments[req.ProviderReference]
	if !ok || st.status != provider.StatusSucceeded {
		return provider.RefundResult{}, &provider.ProviderError{
			Code:    "refund_rejected",
			Message: "payment not settled or unknown reference",
			Class:   provider.FailureInvalidRequest,
			Outcome: provider.OutcomeDefiniteRejection,
			Cause:   provider.ErrProviderDeclined,
		}
	}
	if req.Amount > 0 && st.amount > 0 && req.Amount < st.amount && !p.caps.SupportsPartialRefunds {
		return provider.RefundResult{}, provider.ErrPartialRefundNotSupported
	}
	if req.Amount > 0 && st.amount > 0 && st.refunded+req.Amount > st.amount {
		return provider.RefundResult{}, &provider.ProviderError{
			Code:    "refund_exceeds_settled",
			Message: "refund exceeds remaining settled payment amount",
			Class:   provider.FailureInvalidRequest,
			Outcome: provider.OutcomeDefiniteRejection,
			Cause:   provider.ErrProviderDeclined,
		}
	}
	if req.Amount > 0 {
		st.refunded += req.Amount
		p.payments[req.ProviderReference] = st
	}
	rfRef := "rf_" + p.name + "_" + uuid.NewString()[:12]
	if scenario == ScenarioPending {
		return provider.RefundResult{
			RefundReference: rfRef,
			Status:          provider.StatusPending,
			Simulated:       true,
			Metadata:        map[string]any{"simulated": true},
		}, nil
	}
	return provider.RefundResult{
		RefundReference: rfRef,
		Status:          provider.StatusSucceeded,
		Simulated:       true,
		Metadata:        map[string]any{"simulated": true},
	}, nil
}

// AuthorizePayment authorizes funds at the sandbox provider without immediate capture.
func (p *Provider) AuthorizePayment(_ context.Context, req provider.AuthorizeRequest) (provider.AuthorizeResult, error) {
	if !p.caps.SupportsAuthorization || !p.caps.SupportsDelayedCapture {
		return provider.AuthorizeResult{}, provider.ErrDelayedCaptureNotSupported
	}
	ref := p.name + "_auth_" + req.PaymentID.String()
	scenario := normalizeScenario(req.Scenario)
	if scenario == ScenarioFail {
		return provider.AuthorizeResult{
			Provider:          p.name,
			ProviderReference: ref,
			Status:            provider.StatusFailed,
			FailureCode:       "auth_declined",
			FailureReason:     "sandbox authorization declined",
			Simulated:         true,
		}, nil
	}
	exp := time.Now().UTC().Add(7 * 24 * time.Hour)
	p.mu.Lock()
	p.payments[ref] = paymentState{
		ref:        ref,
		amount:     req.Amount,
		currency:   req.Currency,
		status:     "AUTHORIZED",
		authorized: true,
		expiresAt:  exp,
	}
	p.mu.Unlock()
	return provider.AuthorizeResult{
		Provider:          p.name,
		ProviderReference: ref,
		Status:            "AUTHORIZED",
		ExpiresAt:         exp,
		Simulated:         true,
		Metadata:          map[string]any{"simulated": true, "delayed_capture": true},
	}, nil
}

// CapturePayment captures an existing provider authorization (full or partial when supported).
func (p *Provider) CapturePayment(_ context.Context, req provider.CaptureRequest) (provider.CaptureResult, error) {
	if !p.caps.SupportsCapture || !p.caps.SupportsDelayedCapture {
		return provider.CaptureResult{}, provider.ErrDelayedCaptureNotSupported
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.payments[req.ProviderReference]
	if !ok || !st.authorized {
		return provider.CaptureResult{}, &provider.ProviderError{
			Code:    "authorization_not_found",
			Message: "authorization not found or already closed",
			Class:   provider.FailureInvalidRequest,
			Outcome: provider.OutcomeDefiniteRejection,
			Cause:   provider.ErrProviderDeclined,
		}
	}
	if !st.expiresAt.IsZero() && time.Now().UTC().After(st.expiresAt) {
		return provider.CaptureResult{}, provider.ErrAuthExpired
	}
	if req.Amount < st.amount && !p.caps.SupportsPartialCapture {
		return provider.CaptureResult{}, provider.ErrPartialCaptureNotSupported
	}
	if st.captured+req.Amount > st.amount {
		return provider.CaptureResult{}, &provider.ProviderError{
			Code:    "capture_exceeds_authorized",
			Message: "capture amount exceeds authorized balance",
			Class:   provider.FailureInvalidRequest,
			Outcome: provider.OutcomeDefiniteRejection,
			Cause:   provider.ErrProviderDeclined,
		}
	}
	st.captured += req.Amount
	st.status = provider.StatusSucceeded
	p.payments[req.ProviderReference] = st
	capRef := "cap_" + p.name + "_" + uuid.NewString()[:12]
	return provider.CaptureResult{
		Provider:          p.name,
		ProviderReference: req.ProviderReference,
		CaptureReference:  capRef,
		Amount:            req.Amount,
		Currency:          st.currency,
		Status:            provider.StatusSucceeded,
		Simulated:         true,
		Metadata:          map[string]any{"simulated": true, "captured": req.Amount},
	}, nil
}

// VoidAuthorization voids an uncaptured provider authorization.
func (p *Provider) VoidAuthorization(_ context.Context, providerRef string) error {
	if !p.caps.SupportsDelayedCapture {
		return provider.ErrDelayedCaptureNotSupported
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.payments[providerRef]
	if ok {
		st.authorized = false
		st.status = "VOIDED"
		p.payments[providerRef] = st
	}
	return nil
}

// CreateBeneficiaryReference registers/verifies a simulated beneficiary reference.
func (p *Provider) CreateBeneficiaryReference(_ context.Context, req provider.BeneficiaryRegistrationRequest) (provider.BeneficiaryRegistrationResult, error) {
	if !p.caps.SupportsManagedBeneficiaries {
		return provider.BeneficiaryRegistrationResult{}, provider.ErrBeneficiariesNotSupported
	}
	ref := req.ExternalRef
	if strings.TrimSpace(ref) == "" {
		ref = "ben_" + p.name + "_" + req.BeneficiaryID.String()[:8]
	}
	return provider.BeneficiaryRegistrationResult{
		Provider:               p.name,
		ProviderBeneficiaryRef: ref,
		KYCStatus:              "verified",
		EligibleForPayouts:     true,
		Simulated:              true,
		Metadata:               map[string]any{"simulated": true, "note": "sandbox simulated beneficiary"},
	}, nil
}

// CreatePayout initiates a deterministic simulated payout to a beneficiary reference.
func (p *Provider) CreatePayout(ctx context.Context, req provider.PayoutRequest) (provider.PayoutResult, error) {
	if !p.caps.SupportsPayouts {
		return provider.PayoutResult{}, provider.ErrPayoutNotSupported
	}
	p.payoutCalls.Add(1)
	if strings.TrimSpace(req.ProviderBeneficiaryRef) == "" {
		return provider.PayoutResult{}, &provider.ProviderError{
			Code:    "missing_beneficiary_ref",
			Message: "provider beneficiary reference is required",
			Class:   provider.FailureInvalidRequest,
			Outcome: provider.OutcomeDefiniteRejection,
			Cause:   provider.ErrProviderDeclined,
		}
	}

	// Idempotent payout creation on repeat idempotency key unless explicitly failed previously.
	p.mu.RLock()
	if existingRef, ok := p.payoutByIdem[req.Idempotency]; ok && req.Idempotency != "" {
		if st, exists := p.payouts[existingRef]; exists && st.status != provider.StatusFailed {
			p.mu.RUnlock()
			return provider.PayoutResult{
				Provider:          p.name,
				ProviderPayoutRef: st.ref,
				Status:            st.status,
				FailureCode:       st.code,
				FailureReason:     st.reason,
				Simulated:         true,
				Metadata:          map[string]any{"simulated": true, "idempotent_replay": true},
			}, nil
		}
	}
	p.mu.RUnlock()

	scripted, hasScripted := p.popPayoutScripted()
	scenario := normalizeScenario(req.Scenario)
	delay := p.timeoutDelay
	if hasScripted {
		if scripted.Scenario != "" {
			scenario = normalizeScenario(scripted.Scenario)
		}
		if scripted.Delay > 0 {
			delay = scripted.Delay
		}
	}
	if delay > 0 && (scenario == ScenarioTimeout || scenario == ScenarioDelayed || scenario == ScenarioAmbiguousTimeout) {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return provider.PayoutResult{}, &provider.ProviderError{
				Code:      "payout_timeout",
				Message:   "sandbox payout timed out",
				Retryable: scenario == ScenarioTimeout,
				Class:     provider.FailureTimeout,
				Outcome:   outcomeForScenario(scenario),
				Cause:     causeForScenario(scenario),
			}
		case <-timer.C:
		}
	}

	ref := "po_" + p.name + "_" + req.PayoutID.String()
	switch scenario {
	case ScenarioTimeout:
		return provider.PayoutResult{}, &provider.ProviderError{
			Code:      "payout_timeout",
			Message:   "sandbox payout pre-send timeout",
			Retryable: true,
			Class:     provider.FailureTimeout,
			Outcome:   provider.OutcomePreSendFailure,
			Cause:     provider.ErrProviderTimeout,
		}
	case ScenarioUnavailable:
		return provider.PayoutResult{}, &provider.ProviderError{
			Code:      "payout_unavailable",
			Message:   "sandbox payout 503 unavailable",
			Retryable: true,
			Class:     provider.FailureUnavailable,
			Outcome:   provider.OutcomeDefiniteRejection,
			Cause:     provider.ErrProviderUnavailable,
		}
	case ScenarioAmbiguousTimeout:
		resolved := provider.StatusSucceeded
		if hasScripted && scripted.VerifyResolution != "" {
			switch normalizeScenario(scripted.VerifyResolution) {
			case ScenarioFail:
				resolved = provider.StatusFailed
			case ScenarioPending:
				resolved = provider.StatusPending
			}
		}
		p.mu.Lock()
		p.payouts[ref] = payoutState{
			ref:      ref,
			idem:     req.Idempotency,
			amount:   req.Amount,
			currency: req.Currency,
			status:   resolved,
		}
		if req.Idempotency != "" {
			p.payoutByIdem[req.Idempotency] = ref
		}
		p.mu.Unlock()
		return provider.PayoutResult{}, &provider.ProviderError{
			Code:      "ambiguous_payout_timeout",
			Message:   "sandbox payout timed out after provider acceptance; status lookup required",
			Retryable: false,
			Class:     provider.FailureTimeout,
			Outcome:   provider.OutcomeUnknownTimeout,
			Cause:     provider.ErrAmbiguousOutcome,
		}
	}

	st := payoutState{
		ref:      ref,
		idem:     req.Idempotency,
		amount:   req.Amount,
		currency: req.Currency,
		status:   provider.StatusSucceeded,
	}
	if req.Scenario == "" && !hasScripted {
		// Default payouts succeed synchronously in sandbox unless scenario requests pending/fail.
		st.status = provider.StatusSucceeded
	}
	switch scenario {
	case ScenarioPending:
		st.status = provider.StatusPending
	case ScenarioFail:
		st.status = provider.StatusFailed
		st.code = cmpOr(scripted.FailureCode, "payout_rejected")
		st.reason = cmpOr(scripted.FailureReason, "sandbox payout rejected")
	}
	p.mu.Lock()
	p.payouts[ref] = st
	if req.Idempotency != "" {
		p.payoutByIdem[req.Idempotency] = ref
	}
	p.mu.Unlock()

	return provider.PayoutResult{
		Provider:          p.name,
		ProviderPayoutRef: ref,
		Status:            st.status,
		FailureCode:       st.code,
		FailureReason:     st.reason,
		Simulated:         true,
		Metadata:          map[string]any{"simulated": true, "beneficiary_ref": req.ProviderBeneficiaryRef},
	}, nil
}

// LookupPayoutStatus queries stored simulated payout state by reference or idempotency key.
func (p *Provider) LookupPayoutStatus(_ context.Context, providerPayoutRef, idempotencyKey string) (provider.PayoutStatusResult, error) {
	if !p.caps.SupportsPayoutStatusLookup {
		return provider.PayoutStatusResult{}, provider.ErrPayoutLookupNotSupported
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	ref := strings.TrimSpace(providerPayoutRef)
	if ref == "" && idempotencyKey != "" {
		ref = p.payoutByIdem[idempotencyKey]
	}
	if ref == "" {
		return provider.PayoutStatusResult{Provider: p.name, Found: false, Status: provider.StatusUnknown, Simulated: true}, nil
	}
	st, ok := p.payouts[ref]
	if !ok {
		return provider.PayoutStatusResult{Provider: p.name, ProviderPayoutRef: ref, Found: false, Status: provider.StatusUnknown, Simulated: true}, nil
	}
	return provider.PayoutStatusResult{
		Provider:          p.name,
		ProviderPayoutRef: st.ref,
		Found:             true,
		Status:            st.status,
		Amount:            st.amount,
		Currency:          st.currency,
		FailureCode:       st.code,
		FailureReason:     st.reason,
		Simulated:         true,
		Metadata:          map[string]any{"simulated": true},
	}, nil
}

// ReversePayout reverses a settled payout only when SupportsPayoutReversal is enabled.
func (p *Provider) ReversePayout(_ context.Context, req provider.ReversePayoutRequest) (provider.ReversePayoutResult, error) {
	if !p.caps.SupportsPayoutReversal {
		return provider.ReversePayoutResult{}, provider.ErrPayoutReversalNotSupported
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.payouts[req.ProviderPayoutRef]
	if !ok || st.status != provider.StatusSucceeded {
		return provider.ReversePayoutResult{}, &provider.ProviderError{
			Code:    "payout_not_reversible",
			Message: "payout not found or not in succeeded state",
			Class:   provider.FailureInvalidRequest,
			Outcome: provider.OutcomeDefiniteRejection,
			Cause:   provider.ErrProviderDeclined,
		}
	}
	st.status = "REVERSED"
	st.reversed = true
	p.payouts[req.ProviderPayoutRef] = st
	return provider.ReversePayoutResult{
		Provider:          p.name,
		ReversalReference: "rev_" + p.name + "_" + uuid.NewString()[:12],
		Status:            "REVERSED",
		Simulated:         true,
		Metadata:          map[string]any{"simulated": true},
	}, nil
}

// ExecuteSplitSettlement simulates native provider split settlement when supported.
func (p *Provider) ExecuteSplitSettlement(_ context.Context, req provider.SplitSettlementRequest) (provider.SplitSettlementResult, error) {
	if !p.caps.SupportsSplitSettlement {
		return provider.SplitSettlementResult{}, provider.ErrSplitSettlementNotSupported
	}
	var sum int64
	for _, r := range req.Recipients {
		if r.Amount < 0 || r.Currency != req.Currency {
			return provider.SplitSettlementResult{}, &provider.ProviderError{
				Code:    "invalid_split_recipient",
				Message: "split recipient amount/currency invalid",
				Class:   provider.FailureInvalidRequest,
				Outcome: provider.OutcomeDefiniteRejection,
				Cause:   provider.ErrProviderDeclined,
			}
		}
		sum += r.Amount
	}
	if sum != req.TotalAmount {
		return provider.SplitSettlementResult{}, &provider.ProviderError{
			Code:    "split_sum_mismatch",
			Message: "split recipient sum does not equal total amount",
			Class:   provider.FailureInvalidRequest,
			Outcome: provider.OutcomeDefiniteRejection,
			Cause:   provider.ErrProviderDeclined,
		}
	}
	return provider.SplitSettlementResult{
		Provider:       p.name,
		SplitReference: "spl_" + p.name + "_" + req.PaymentID.String()[:8],
		Status:         provider.StatusSucceeded,
		Simulated:      true,
		Metadata:       map[string]any{"simulated": true, "recipient_count": len(req.Recipients)},
	}, nil
}

func cmpOr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func outcomeForScenario(s string) provider.AttemptOutcome {
	if s == ScenarioAmbiguousTimeout {
		return provider.OutcomeUnknownTimeout
	}
	return provider.OutcomePreSendFailure
}

func causeForScenario(s string) error {
	if s == ScenarioAmbiguousTimeout {
		return provider.ErrAmbiguousOutcome
	}
	return provider.ErrProviderTimeout
}

func normalizeScenario(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "pending":
		return ScenarioPending
	case "success", "succeeded", "approve", "approved":
		return ScenarioSuccess
	case "fail", "failed", "decline", "declined":
		return ScenarioFail
	case "timeout":
		return ScenarioTimeout
	case "ambiguous_timeout":
		return ScenarioAmbiguousTimeout
	case "pre_send_failure":
		return ScenarioPreSendFailure
	case "unavailable":
		return ScenarioUnavailable
	case "rate_limited":
		return ScenarioRateLimited
	case "auth_error":
		return ScenarioAuthError
	case "delayed":
		return ScenarioDelayed
	default:
		return ScenarioPending
	}
}
