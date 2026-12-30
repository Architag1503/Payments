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
	Name              string        // defaults to "sandbox"
	DisplayName       string        // defaults to friendly name derived from Name
	WebhookSecret     string        // whsec_... HMAC secret for signed sandbox callbacks
	TimeoutDelay      time.Duration // optional sleep used by ScenarioTimeout/Delayed
	Methods           []string      // defaults to ["sandbox_card", "sandbox_upi", "card", "upi"]
	Currencies        []string      // defaults to ["INR", "USD", "EUR", "GBP", "JPY"]
	Regions           []string      // defaults to ["GLOBAL", "IN", "US", "EU", "GB", "JP"]
	MinAmount         int64         // defaults to 50
	MaxAmount         int64         // defaults to 100_000_000
	Environment       string        // defaults to provider.EnvironmentSandbox
	Priority          int           // defaults to 1
	CapacityPerMinute int           // defaults to 1000
	SupportsRefunds       bool
	SupportsCapture       bool
	SupportsAuthorization bool
	SupportsRecurring     bool
	Disabled              bool
}

type paymentState struct {
	ref      string
	amount   int64
	currency string
	status   string
	code     string
	reason   string
}

// Provider is a deterministic simulated payment gateway implementing PaymentProvider.
type Provider struct {
	name         string
	displayName  string
	secret       string
	timeoutDelay time.Duration
	caps         provider.ProviderCapabilities

	mu       sync.RWMutex
	payments map[string]paymentState
	scripted []ScriptedOutcome
	calls    atomic.Int64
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
		ProviderCode:          name,
		DisplayName:           display,
		SupportedCurrencies:   slices.Clone(currencies),
		SupportedMethods:      slices.Clone(methods),
		SupportedRegions:      slices.Clone(regions),
		MinAmount:             minAmt,
		MaxAmount:             maxAmt,
		Environment:           env,
		SupportsRefunds:       cfg.SupportsRefunds,
		SupportsCapture:       cfg.SupportsCapture,
		SupportsAuthorization: authz,
		SupportsRecurring:     cfg.SupportsRecurring,
		Enabled:               !cfg.Disabled,
		Priority:              priority,
		CapacityPerMinute:     capPM,
	}
	return &Provider{
		name:         name,
		displayName:  display,
		secret:       secret,
		timeoutDelay: cfg.TimeoutDelay,
		caps:         caps,
		payments:     make(map[string]paymentState),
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

// EnqueueOutcomes pushes deterministic scripted outcomes for subsequent CreateCheckoutSession
// calls on this provider instance (useful for automated failover, circuit-breaker, and recovery tests).
func (p *Provider) EnqueueOutcomes(outcomes ...ScriptedOutcome) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.scripted = append(p.scripted, outcomes...)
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
	EventID           string `json:"event_id"`
	EventType         string `json:"event_type"` // payment.succeeded | payment.failed | payment.pending
	ProviderReference string `json:"provider_reference"`
	Amount            int64  `json:"amount,omitempty"`
	Currency          string `json:"currency,omitempty"`
	FailureCode       string `json:"failure_code,omitempty"`
	FailureReason     string `json:"failure_reason,omitempty"`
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
	switch strings.ToLower(strings.TrimSpace(payload.EventType)) {
	case "payment.succeeded", "succeeded":
		normStatus = provider.StatusSucceeded
	case "payment.failed", "failed":
		normStatus = provider.StatusFailed
	case "payment.pending", "pending":
		normStatus = provider.StatusPending
	default:
		return provider.WebhookEvent{}, fmt.Errorf("%w: unknown event_type %q", provider.ErrMalformedWebhookEvent, payload.EventType)
	}
	return provider.WebhookEvent{
		Provider:          p.name,
		EventID:           eventID,
		EventType:         payload.EventType,
		ProviderReference: payload.ProviderReference,
		Status:            normStatus,
		Amount:            payload.Amount,
		Currency:          payload.Currency,
		FailureCode:       payload.FailureCode,
		FailureReason:     payload.FailureReason,
		RawPayload:        append([]byte(nil), body...),
	}, nil
}

// RefundPayment refunds a succeeded payment when SupportsRefunds is enabled on this provider.
func (p *Provider) RefundPayment(_ context.Context, req provider.RefundRequest) (provider.RefundResult, error) {
	if !p.caps.SupportsRefunds {
		return provider.RefundResult{}, provider.ErrRefundNotSupported
	}
	p.mu.RLock()
	st, ok := p.payments[req.ProviderReference]
	p.mu.RUnlock()
	if !ok || st.status != provider.StatusSucceeded {
		return provider.RefundResult{}, &provider.ProviderError{
			Code:    "refund_rejected",
			Message: "payment not settled or unknown reference",
			Class:   provider.FailureInvalidRequest,
			Outcome: provider.OutcomeDefiniteRejection,
			Cause:   provider.ErrProviderDeclined,
		}
	}
	return provider.RefundResult{
		RefundReference: "rf_" + p.name + "_" + req.PaymentID.String()[:8],
		Status:          provider.StatusSucceeded,
	}, nil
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
