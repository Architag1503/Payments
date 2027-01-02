// Package routing implements Paynest's Smart Payment Routing Engine, strategy
// evaluators, distributed provider circuit breakers, passive health metrics,
// safe failover orchestration, and immutable routing decision auditing.
package routing

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/google/uuid"
)

// Domain errors for smart payment routing and policy administration.
var (
	ErrNoEligibleProvider = apperr.NewRule("no_eligible_provider", "no eligible payment provider available for this payment")
	ErrAmbiguousOutcome   = apperr.NewRule("ambiguous_payment_outcome", "previous provider attempt outcome is unknown and must be verified before failover")
	ErrPolicyNotFound     = fmt.Errorf("routing policy %w", apperr.ErrNotFound)
	ErrDecisionNotFound   = fmt.Errorf("routing decision %w", apperr.ErrNotFound)
	ErrInvalidPolicy      = apperr.NewRule("invalid_routing_policy", "invalid routing policy configuration")
	ErrPolicyConflict     = fmt.Errorf("%w: conflicting active routing policy", apperr.ErrConflict)
	ErrUnauthorizedScope  = fmt.Errorf("%w: merchant cannot modify platform safety controls or other merchants' policies", apperr.ErrForbidden)
)

// Strategy identifies the provider selection algorithm applied to eligible providers.
type Strategy string

const (
	StrategyPriority    Strategy = "priority"
	StrategyWeighted    Strategy = "weighted"
	StrategyCost        Strategy = "cost"
	StrategySuccessRate Strategy = "success_rate"
	StrategyLatency     Strategy = "latency"
	StrategyHealth      Strategy = "health"
	StrategyHybrid      Strategy = "hybrid"
)

// Valid reports whether s is a supported routing strategy.
func (s Strategy) Valid() bool {
	switch s {
	case StrategyPriority, StrategyWeighted, StrategyCost,
		StrategySuccessRate, StrategyLatency, StrategyHealth, StrategyHybrid:
		return true
	default:
		return false
	}
}

// PolicyScope determines policy specificity and evaluation precedence.
type PolicyScope string

const (
	ScopePlatformDefault  PolicyScope = "platform_default"
	ScopeCurrency         PolicyScope = "currency"
	ScopePaymentMethod    PolicyScope = "payment_method"
	ScopeRegion           PolicyScope = "region"
	ScopeMerchant         PolicyScope = "merchant"
	ScopeMerchantCurrency PolicyScope = "merchant_currency"
	ScopeMerchantMethod   PolicyScope = "merchant_method"
)

// Precedence returns higher numbers for narrower scopes so specific merchant rules
// override broader platform rules while remaining constrained by hard eligibility/safety checks.
func (s PolicyScope) Precedence() int {
	switch s {
	case ScopeMerchantMethod:
		return 7
	case ScopeMerchantCurrency:
		return 6
	case ScopeMerchant:
		return 5
	case ScopeRegion:
		return 4
	case ScopePaymentMethod:
		return 3
	case ScopeCurrency:
		return 2
	case ScopePlatformDefault:
		return 1
	default:
		return 0
	}
}

// Valid reports whether s is a supported routing policy scope.
func (s PolicyScope) Valid() bool { return s.Precedence() > 0 }

// IsMerchantScoped reports whether scope applies to a single merchant.
func (s PolicyScope) IsMerchantScoped() bool {
	return s == ScopeMerchant || s == ScopeMerchantCurrency || s == ScopeMerchantMethod
}

// CircuitState represents the fault-isolation state of a provider.
type CircuitState string

const (
	CircuitClosed   CircuitState = "CLOSED"
	CircuitOpen     CircuitState = "OPEN"
	CircuitHalfOpen CircuitState = "HALF_OPEN"
)

// HybridWeights controls component weightings for StrategyHybrid scoring.
type HybridWeights struct {
	Cost     float64 `json:"cost"`
	Success  float64 `json:"success"`
	Latency  float64 `json:"latency"`
	Health   float64 `json:"health"`
	Priority float64 `json:"priority"`
}

// Normalized returns weights normalized to sum to 1.0 (or default balanced weights if all zero).
func (w HybridWeights) Normalized() (HybridWeights, error) {
	for name, val := range map[string]float64{
		"cost": w.Cost, "success": w.Success, "latency": w.Latency, "health": w.Health, "priority": w.Priority,
	} {
		if math.IsNaN(val) || math.IsInf(val, 0) || val < 0 {
			return HybridWeights{}, fmt.Errorf("%w: hybrid weight %s must be >= 0", ErrInvalidPolicy, name)
		}
	}
	sum := w.Cost + w.Success + w.Latency + w.Health + w.Priority
	if sum == 0 {
		return HybridWeights{Cost: 0.20, Success: 0.35, Latency: 0.20, Health: 0.15, Priority: 0.10}, nil
	}
	return HybridWeights{
		Cost:     w.Cost / sum,
		Success:  w.Success / sum,
		Latency:  w.Latency / sum,
		Health:   w.Health / sum,
		Priority: w.Priority / sum,
	}, nil
}

// PolicyConfig defines strategy parameters, business constraints, and safe failover controls.
type PolicyConfig struct {
	AllowedProviders    []string       `json:"allowed_providers,omitempty"`
	ExcludedProviders   []string       `json:"excluded_providers,omitempty"`
	ProviderPriorities  map[string]int `json:"provider_priorities,omitempty"`
	ProviderWeights     map[string]int `json:"provider_weights,omitempty"`
	NormalizeWeights    bool           `json:"normalize_weights,omitempty"`
	MinSamplesSuccess   int            `json:"min_samples_success,omitempty"`
	PriorSuccessRate    float64        `json:"prior_success_rate,omitempty"`
	MinSamplesLatency   int            `json:"min_samples_latency,omitempty"`
	TargetLatencyMs     float64        `json:"target_latency_ms,omitempty"`
	HybridWeights       HybridWeights  `json:"hybrid_weights,omitempty"`
	EnableFailover      bool           `json:"enable_failover"`
	MaxFailoverAttempts int            `json:"max_failover_attempts,omitempty"`
	RequireExplicitFees bool           `json:"require_explicit_fees,omitempty"`
}

// Validate checks strategy-specific configuration invariants.
func (c PolicyConfig) Validate(strategy Strategy) error {
	for code, pri := range c.ProviderPriorities {
		if strings.TrimSpace(code) == "" || pri <= 0 {
			return fmt.Errorf("%w: priority for provider %q must be > 0", ErrInvalidPolicy, code)
		}
	}
	if c.MaxFailoverAttempts < 0 || c.MaxFailoverAttempts > 5 {
		return fmt.Errorf("%w: max_failover_attempts must be between 0 and 5", ErrInvalidPolicy)
	}
	if c.MinSamplesSuccess < 0 || c.MinSamplesLatency < 0 {
		return fmt.Errorf("%w: sample thresholds must be non-negative", ErrInvalidPolicy)
	}
	if c.PriorSuccessRate != 0 && (c.PriorSuccessRate <= 0 || c.PriorSuccessRate > 1) {
		return fmt.Errorf("%w: prior_success_rate must be in (0, 1]", ErrInvalidPolicy)
	}
	if c.TargetLatencyMs < 0 {
		return fmt.Errorf("%w: target_latency_ms must be >= 0", ErrInvalidPolicy)
	}
	if strategy == StrategyWeighted {
		if len(c.ProviderWeights) == 0 {
			return fmt.Errorf("%w: weighted strategy requires non-empty provider_weights", ErrInvalidPolicy)
		}
		sum := 0
		for code, w := range c.ProviderWeights {
			if strings.TrimSpace(code) == "" || w <= 0 {
				return fmt.Errorf("%w: weight for provider %q must be > 0", ErrInvalidPolicy, code)
			}
			sum += w
		}
		if !c.NormalizeWeights && sum != 100 {
			return fmt.Errorf("%w: provider_weights sum to %d (must equal 100 unless normalize_weights=true)", ErrInvalidPolicy, sum)
		}
	}
	if strategy == StrategyHybrid {
		if _, err := c.HybridWeights.Normalized(); err != nil {
			return err
		}
	}
	return nil
}

// WithDefaults fills sensible statistical priors and bounds into c.
func (c PolicyConfig) WithDefaults() PolicyConfig {
	out := c
	if out.MinSamplesSuccess <= 0 {
		out.MinSamplesSuccess = 20
	}
	if out.PriorSuccessRate <= 0 {
		out.PriorSuccessRate = 0.85
	}
	if out.MinSamplesLatency <= 0 {
		out.MinSamplesLatency = 10
	}
	if out.TargetLatencyMs <= 0 {
		out.TargetLatencyMs = 2500
	}
	if out.MaxFailoverAttempts <= 0 {
		if out.EnableFailover {
			out.MaxFailoverAttempts = 2
		} else {
			out.MaxFailoverAttempts = 1
		}
	}
	return out
}

// Policy represents a versioned routing rule loaded from storage or fallback defaults.
type Policy struct {
	ID            uuid.UUID    `json:"id"`
	Name          string       `json:"name"`
	Scope         PolicyScope  `json:"scope"`
	MerchantID    *uuid.UUID   `json:"merchant_id,omitempty"`
	PaymentMethod string       `json:"payment_method,omitempty"`
	Currency      string       `json:"currency,omitempty"`
	Region        string       `json:"region,omitempty"`
	Strategy      Strategy     `json:"strategy"`
	Config        PolicyConfig `json:"config"`
	Version       int32        `json:"version"`
	Active        bool         `json:"active"`
	EffectiveAt   time.Time    `json:"effective_at"`
	CreatedBy     string       `json:"created_by,omitempty"`
	UpdatedBy     string       `json:"updated_by,omitempty"`
	CreatedAt     time.Time    `json:"created_at"`
	UpdatedAt     time.Time    `json:"updated_at"`
}

// PolicyVersion records an immutable historical snapshot of a policy version.
type PolicyVersion struct {
	ID           uuid.UUID    `json:"id"`
	PolicyID     uuid.UUID    `json:"policy_id"`
	Version      int32        `json:"version"`
	Scope        PolicyScope  `json:"scope"`
	Strategy     Strategy     `json:"strategy"`
	Config       PolicyConfig `json:"config"`
	Active       bool         `json:"active"`
	ChangedBy    string       `json:"changed_by,omitempty"`
	ChangeReason string       `json:"change_reason,omitempty"`
	CreatedAt    time.Time    `json:"created_at"`
}

// FeeSchedule models explicitly configured processing fees (no floating-point money).
type FeeSchedule struct {
	ID            uuid.UUID  `json:"id,omitempty"`
	ProviderCode  string     `json:"provider_code"`
	Currency      string     `json:"currency"`
	PaymentMethod string     `json:"payment_method"`
	PercentageBps int32      `json:"percentage_bps"`
	FixedFee      int64      `json:"fixed_fee"`
	Version       int32      `json:"version"`
	Active        bool       `json:"active"`
	EffectiveAt   time.Time  `json:"effective_at"`
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
	CreatedBy     string     `json:"created_by,omitempty"`
}

// EstimatedCostMinor computes exact configured integer routing fee for amount minor units:
// ceil(amount * percentage_bps / 10000) + fixed_fee. Used solely for routing comparison.
func (f FeeSchedule) EstimatedCostMinor(amount int64) int64 {
	if amount <= 0 {
		return f.FixedFee
	}
	pct := (amount*int64(f.PercentageBps) + 9999) / 10000
	return pct + f.FixedFee
}

// ProviderMetricsSnapshot holds time-windowed reliability & latency stats for a provider.
type ProviderMetricsSnapshot struct {
	ProviderCode        string     `json:"provider_code"`
	Environment         string     `json:"environment"`
	PaymentMethod       string     `json:"payment_method,omitempty"`
	Currency            string     `json:"currency,omitempty"`
	WindowLabel         string     `json:"window_label"`
	TotalAttempts       int        `json:"total_attempts"`
	SucceededAttempts   int        `json:"succeeded_attempts"`
	FailedAttempts      int        `json:"failed_attempts"` // infrastructure failures (excludes customer declines)
	DeclinedAttempts    int        `json:"declined_attempts"`
	TimeoutAttempts     int        `json:"timeout_attempts"`
	UnknownOutcomes     int        `json:"unknown_outcomes"`
	RateLimitedAttempts int        `json:"rate_limited_attempts"`
	P50LatencyMs        float64    `json:"p50_latency_ms"`
	P95LatencyMs        float64    `json:"p95_latency_ms"`
	P99LatencyMs        float64    `json:"p99_latency_ms"`
	CurrentRPM          int        `json:"current_rpm"`
	LastSuccessAt       *time.Time `json:"last_success_at,omitempty"`
	LastFailureAt       *time.Time `json:"last_failure_at,omitempty"`
}

// CircuitSnapshot captures a provider's live fault-isolation status at routing time.
type CircuitSnapshot struct {
	ProviderCode        string       `json:"provider_code"`
	State               CircuitState `json:"state"`
	Epoch               int64        `json:"epoch,omitempty"`
	FailureCount        int          `json:"failure_count"`
	ConsecutiveFailures int          `json:"consecutive_failures"`
	HalfOpenProbes      int          `json:"half_open_probes"`
	HalfOpenSuccesses   int          `json:"half_open_successes"`
	HalfOpenMaxProbes   int          `json:"half_open_max_probes"`
	OpenedAt            *time.Time   `json:"opened_at,omitempty"`
	OpenUntil           *time.Time   `json:"open_until,omitempty"`
	LastFailureAt       *time.Time   `json:"last_failure_at,omitempty"`
	LastSuccessAt       *time.Time   `json:"last_success_at,omitempty"`
	LastFailureReason   string       `json:"last_failure_reason,omitempty"`
}

// ProviderCandidate bundles registered capabilities, optional merchant account,
// metrics snapshot, circuit snapshot, and explicit fee schedule for routing evaluation.
type ProviderCandidate struct {
	Capabilities provider.ProviderCapabilities
	Account      *provider.MerchantAccountConfig
	Circuit      CircuitSnapshot
	Metrics      ProviderMetricsSnapshot
	Fee          *FeeSchedule
}

// RoutingRequest defines inputs evaluated by the routing engine.
type RoutingRequest struct {
	PaymentID             uuid.UUID
	MerchantID            uuid.UUID
	Amount                int64
	Currency              string
	PaymentMethod         string
	Region                string
	Environment           string
	RiskClassification    string // optional: low|medium|high
	RequiresRecurring     bool
	AllowedProviders      []string
	IdempotencyKey        string
	CorrelationID         string
	ExcludeProviders      []string
	FailoverFromAttemptID *int64
}

// EligibleRecord describes one candidate provider accepted into scoring.
type EligibleRecord struct {
	ProviderCode string `json:"provider_code"`
	AccountID    string `json:"account_id,omitempty"`
	CircuitState string `json:"circuit_state"`
	Note         string `json:"note"`
}

// IneligibleRecord explains deterministically why a candidate was excluded prior to scoring.
type IneligibleRecord struct {
	ProviderCode string `json:"provider_code"`
	Code         string `json:"code"`
	Reason       string `json:"reason"`
}

// ProviderScoreBreakdown captures normalized factor contributions and raw signals.
type ProviderScoreBreakdown struct {
	ProviderCode        string  `json:"provider_code"`
	FinalScore          float64 `json:"final_score"`
	PriorityScore       float64 `json:"priority_score"`
	Weight              int     `json:"weight,omitempty"`
	EstimatedCostMinor  *int64  `json:"estimated_cost_minor,omitempty"`
	CostScore           float64 `json:"cost_score"`
	ReliabilityScore    float64 `json:"reliability_score"`
	LatencyScore        float64 `json:"latency_score"`
	HealthScore         float64 `json:"health_score"`
	SampleCount         int     `json:"sample_count"`
	LowSampleConfidence bool    `json:"low_sample_confidence,omitempty"`
	Reason              string  `json:"reason"`
}

// Decision is the immutable, explainable output returned by Engine.Evaluate.
type Decision struct {
	ID                  uuid.UUID                `json:"id"`
	PaymentID           uuid.UUID                `json:"payment_id"`
	MerchantID          uuid.UUID                `json:"merchant_id"`
	PolicyID            *uuid.UUID               `json:"policy_id,omitempty"`
	PolicyVersion       int32                    `json:"policy_version"`
	PolicyName          string                   `json:"policy_name,omitempty"`
	Strategy            Strategy                 `json:"strategy"`
	SelectedProvider    string                   `json:"selected_provider_code"`
	SelectedAccountID   *uuid.UUID               `json:"selected_account_id,omitempty"`
	OrderedProviders    []string                 `json:"ordered_providers"`
	SelectionReason     string                   `json:"selection_reason"`
	Eligible            []EligibleRecord         `json:"eligible_providers"`
	Ineligible          []IneligibleRecord       `json:"ineligible_providers"`
	Scores              []ProviderScoreBreakdown `json:"provider_scores"`
	MetricsSnapshot     json.RawMessage          `json:"metrics_snapshot"`
	FailoverFromAttempt *int64                   `json:"failover_from_attempt_id,omitempty"`
	CorrelationID       string                   `json:"correlation_id,omitempty"`
	CreatedAt           time.Time                `json:"created_at"`
}
