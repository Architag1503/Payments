// Package sandbox implements a deterministic external payment provider adapter
// for local development, sandbox checkouts, and automated verification.
// Sandbox payments never move real money.
package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/webhook/signature"
	"github.com/google/uuid"
)

const (
	// ProviderName is the canonical name registered for Sandbox.
	ProviderName = "sandbox"

	MethodCard = "sandbox_card"
	MethodUPI  = "sandbox_upi"

	ScenarioSuccess = "success"
	ScenarioFail    = "fail"
	ScenarioPending = "pending"
	ScenarioTimeout = "timeout"
)

// Config configures the deterministic Sandbox provider.
type Config struct {
	WebhookSecret string        // whsec_... HMAC secret for signed sandbox callbacks
	TimeoutDelay  time.Duration // optional sleep used by ScenarioTimeout (defaults to blocking on ctx.Done)
}

type paymentState struct {
	ref      string
	amount   int64
	currency string
	status   string
	code     string
	reason   string
}

// Provider is a deterministic simulated payment gateway.
type Provider struct {
	secret       string
	timeoutDelay time.Duration

	mu       sync.RWMutex
	payments map[string]paymentState
}

// New returns a deterministic Sandbox PaymentProvider.
func New(cfg Config) *Provider {
	secret := strings.TrimSpace(cfg.WebhookSecret)
	if secret == "" {
		// Deterministic development fallback secret when SANDBOX_WEBHOOK_SECRET is unset in dev.
		secret = "whsec_cGF5bmVzdF9zYW5kYm94X2RldmVsb3BtZW50X3NlY3JldA=="
	}
	return &Provider{
		secret:       secret,
		timeoutDelay: cfg.TimeoutDelay,
		payments:     make(map[string]paymentState),
	}
}

func (p *Provider) Name() string { return ProviderName }

func (p *Provider) SupportedMethods() []string {
	return []string{MethodCard, MethodUPI}
}

func (p *Provider) SupportedCurrencies() []string {
	return []string{"INR", "USD", "EUR", "GBP", "JPY"}
}

// WebhookSecret returns the active signing secret used for sandbox webhook signatures.
func (p *Provider) WebhookSecret() string { return p.secret }

// CreateCheckoutSession deterministically simulates creating an external payment attempt.
func (p *Provider) CreateCheckoutSession(ctx context.Context, req provider.CreateCheckoutRequest) (provider.CheckoutResult, error) {
	scenario := normalizeScenario(req.Scenario)
	if scenario == ScenarioTimeout {
		if p.timeoutDelay > 0 {
			timer := time.NewTimer(p.timeoutDelay)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return provider.CheckoutResult{}, &provider.ProviderError{
					Code:      "sandbox_timeout",
					Message:   "sandbox simulated timeout",
					Retryable: true,
					Cause:     provider.ErrProviderTimeout,
				}
			case <-timer.C:
				return provider.CheckoutResult{}, &provider.ProviderError{
					Code:      "sandbox_timeout",
					Message:   "sandbox simulated timeout",
					Retryable: true,
					Cause:     provider.ErrProviderTimeout,
				}
			}
		}
		return provider.CheckoutResult{}, &provider.ProviderError{
			Code:      "sandbox_timeout",
			Message:   "sandbox simulated timeout",
			Retryable: true,
			Cause:     provider.ErrProviderTimeout,
		}
	}

	ref := "sbx_" + req.PaymentID.String()
	st := paymentState{
		ref:      ref,
		amount:   req.Amount,
		currency: req.Currency,
		status:   provider.StatusPending,
	}
	actionURL := fmt.Sprintf("/checkout/sandbox/%s", ref)
	switch scenario {
	case ScenarioSuccess:
		st.status = provider.StatusSucceeded
		actionURL = ""
	case ScenarioFail:
		st.status = provider.StatusFailed
		st.code = "sandbox_declined"
		st.reason = "payment declined in sandbox simulation"
		actionURL = ""
	case ScenarioPending:
		st.status = provider.StatusPending
	}

	p.mu.Lock()
	p.payments[ref] = st
	p.mu.Unlock()

	return provider.CheckoutResult{
		Provider:          ProviderName,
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
	if strings.TrimSpace(req.ProviderReference) == "" {
		return provider.PaymentStatusResult{}, &provider.ProviderError{
			Code:    "missing_reference",
			Message: "provider reference is required",
			Cause:   provider.ErrProviderDeclined,
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	st, ok := p.payments[req.ProviderReference]
	if !ok {
		st = paymentState{ref: req.ProviderReference, status: provider.StatusPending}
	}
	switch normalizeScenario(req.ScenarioOverride) {
	case ScenarioSuccess:
		if st.status == provider.StatusPending {
			st.status = provider.StatusSucceeded
			st.code = ""
			st.reason = ""
			p.payments[req.ProviderReference] = st
		}
	case ScenarioFail:
		if st.status == provider.StatusPending {
			st.status = provider.StatusFailed
			st.code = "sandbox_declined"
			st.reason = "payment declined in sandbox simulation"
			p.payments[req.ProviderReference] = st
		}
	}
	return provider.PaymentStatusResult{
		Provider:          ProviderName,
		ProviderReference: req.ProviderReference,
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
			Provider:          ProviderName,
			ProviderReference: providerRef,
			Status:            provider.StatusPending,
		}, nil
	}
	return provider.PaymentStatusResult{
		Provider:          ProviderName,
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
		payload.EventID = "evt_sbx_" + uuid.NewString()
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
		Provider:          ProviderName,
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

func (p *Provider) RefundPayment(_ context.Context, _ provider.RefundRequest) (provider.RefundResult, error) {
	return provider.RefundResult{}, provider.ErrRefundNotSupported
}

func normalizeScenario(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "pending", "delayed":
		return ScenarioPending
	case "success", "succeeded", "approve", "approved":
		return ScenarioSuccess
	case "fail", "failed", "decline", "declined":
		return ScenarioFail
	case "timeout":
		return ScenarioTimeout
	default:
		return ScenarioPending
	}
}
