// Package provider defines the vendor-neutral external payment provider adapter
// contract, registry, error normalization, and timeout/retry execution helpers.
package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Normalized provider payment statuses mapped to Milestone 3 payment lifecycle.
const (
	StatusPending   = "PENDING"
	StatusSucceeded = "SUCCEEDED"
	StatusFailed    = "FAILED"
)

// Standard normalized errors returned by provider adapters.
var (
	ErrProviderNotFound      = errors.New("provider not configured")
	ErrUnsupportedMethod     = errors.New("payment method not supported by provider")
	ErrUnsupportedCurrency   = errors.New("currency not supported by provider")
	ErrRefundNotSupported    = errors.New("refunds are not supported by this provider")
	ErrInvalidSignature      = errors.New("invalid provider webhook signature")
	ErrReplayTimestamp       = errors.New("provider webhook timestamp outside tolerance")
	ErrProviderTimeout       = errors.New("provider request timed out")
	ErrProviderTransient     = errors.New("transient provider failure")
	ErrProviderDeclined      = errors.New("payment declined by provider")
	ErrMalformedWebhookEvent = errors.New("malformed provider webhook payload")
)

// ProviderError carries a normalized error classification alongside provider code/details.
type ProviderError struct {
	Code      string
	Message   string
	Retryable bool
	Cause     error
}

func (e *ProviderError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("%s: %s", e.Code, e.Message)
	}
	return e.Message
}

func (e *ProviderError) Unwrap() error { return e.Cause }

// IsRetryable reports whether err is safe to retry for idempotent provider calls.
func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	var pe *ProviderError
	if errors.As(err, &pe) {
		return pe.Retryable
	}
	return errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, ErrProviderTimeout) ||
		errors.Is(err, ErrProviderTransient)
}

// CreateCheckoutRequest contains normalized parameters sent to a provider adapter.
type CreateCheckoutRequest struct {
	PaymentID     uuid.UUID
	SessionID     uuid.UUID
	PaymentLinkID uuid.UUID
	Amount        int64
	Currency      string
	PaymentMethod string
	Description   string
	ReturnURL     string
	CancelURL     string
	Scenario      string // optional sandbox test scenario ("success", "fail", "pending", "timeout")
	Idempotency   string
}

// CheckoutResult is the normalized provider response for CreateCheckoutSession.
type CheckoutResult struct {
	Provider          string
	ProviderReference string
	ActionURL         string
	Status            string // PENDING, SUCCEEDED, FAILED
	FailureCode       string
	FailureReason     string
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
	Reason            string
}

// RefundResult reports normalized refund status.
type RefundResult struct {
	RefundReference string
	Status          string
}

// WebhookEvent is the normalized event decoded from an authentic inbound provider webhook.
type WebhookEvent struct {
	Provider          string
	EventID           string
	EventType         string
	ProviderReference string
	Status            string // SUCCEEDED, FAILED, PENDING
	Amount            int64
	Currency          string
	FailureCode       string
	FailureReason     string
	RawPayload        []byte
}

// PaymentProvider is implemented by each payment gateway / PSP adapter.
type PaymentProvider interface {
	Name() string
	SupportedMethods() []string
	SupportedCurrencies() []string
	CreateCheckoutSession(ctx context.Context, req CreateCheckoutRequest) (CheckoutResult, error)
	VerifyPayment(ctx context.Context, req VerifyRequest) (PaymentStatusResult, error)
	FetchPayment(ctx context.Context, providerRef string) (PaymentStatusResult, error)
	VerifyWebhookSignature(headers http.Header, body []byte, now time.Time) (WebhookEvent, error)
	RefundPayment(ctx context.Context, req RefundRequest) (RefundResult, error)
}

// Registry stores configured PaymentProvider instances and resolves them by name or method.
type Registry struct {
	mu        sync.RWMutex
	providers map[string]PaymentProvider
	byMethod  map[string]PaymentProvider
}

// NewRegistry returns an initialized provider Registry.
func NewRegistry(ps ...PaymentProvider) *Registry {
	r := &Registry{
		providers: make(map[string]PaymentProvider),
		byMethod:  make(map[string]PaymentProvider),
	}
	for _, p := range ps {
		r.Register(p)
	}
	return r
}

// Register adds p to the registry under its canonical name and supported methods.
func (r *Registry) Register(p PaymentProvider) {
	if p == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	name := strings.ToLower(strings.TrimSpace(p.Name()))
	r.providers[name] = p
	for _, m := range p.SupportedMethods() {
		r.byMethod[strings.ToLower(strings.TrimSpace(m))] = p
	}
}

// Get looks up a configured provider by name.
func (r *Registry) Get(name string) (PaymentProvider, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.providers[strings.ToLower(strings.TrimSpace(name))]
	return p, ok
}

// ResolveMethod returns the provider configured for paymentMethod and verifies currency support.
func (r *Registry) ResolveMethod(method, currency string) (PaymentProvider, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.byMethod[strings.ToLower(strings.TrimSpace(method))]
	if !ok {
		return nil, ErrUnsupportedMethod
	}
	if !slices.Contains(p.SupportedCurrencies(), strings.ToUpper(strings.TrimSpace(currency))) {
		return nil, ErrUnsupportedCurrency
	}
	return p, nil
}

// SupportedMethods returns all registered external methods supporting currency.
func (r *Registry) SupportedMethods(currency string) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	cur := strings.ToUpper(strings.TrimSpace(currency))
	var out []string
	for method, p := range r.byMethod {
		if slices.Contains(p.SupportedCurrencies(), cur) {
			out = append(out, method)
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
}

// DefaultPolicy provides safe defaults for external provider adapter invocations.
func DefaultPolicy() Policy {
	return Policy{
		Timeout:     4 * time.Second,
		MaxAttempts: 2,
		BaseBackoff: 100 * time.Millisecond,
	}
}

// AttemptRecord summarizes one invocation attempt for persistence in provider_attempts.
type AttemptRecord struct {
	AttemptNumber     int
	ResponseReference string
	Status            string // succeeded, pending, failed, timeout
	ErrorCode         string
	ErrorMessage      string
	LatencyMs         int
}

// ExecuteWithPolicy invokes fn up to policy.MaxAttempts times when retryable errors occur,
// passing attempt records to onAttempt when provided.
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
	var zero T
	var lastErr error
	for attempt := 1; attempt <= policy.MaxAttempts; attempt++ {
		callCtx, cancel := context.WithTimeout(ctx, policy.Timeout)
		start := time.Now()
		res, err := fn(callCtx)
		elapsed := int(time.Since(start).Milliseconds())
		cancel()

		if err == nil {
			ref, st := classifySuccess(res)
			if onAttempt != nil {
				onAttempt(AttemptRecord{
					AttemptNumber:     attempt,
					ResponseReference: ref,
					Status:            st,
					LatencyMs:         elapsed,
				})
			}
			return res, nil
		}

		lastErr = err
		rec := AttemptRecord{
			AttemptNumber: attempt,
			Status:        "failed",
			ErrorMessage:  err.Error(),
			LatencyMs:     elapsed,
		}
		var pe *ProviderError
		if errors.As(err, &pe) {
			rec.ErrorCode = pe.Code
			rec.ErrorMessage = pe.Message
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, ErrProviderTimeout) {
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
		if policy.BaseBackoff > 0 {
			timer := time.NewTimer(policy.BaseBackoff * time.Duration(attempt))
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
