package routing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/google/uuid"
)

// EvaluationInput bundles all resolved inputs for a deterministic Engine.Evaluate call.
type EvaluationInput struct {
	Request    RoutingRequest
	Policies   []Policy
	Candidates []ProviderCandidate
	Now        time.Time
}

// Engine executes the pure, deterministic Smart Payment Routing selection pipeline
// without side effects or ledger mutations.
type Engine struct{}

// NewEngine constructs a deterministic routing Engine.
func NewEngine() *Engine { return &Engine{} }

// ResolvePolicy selects the highest-precedence active policy matching req.
// Merchant policies may narrow strategy preferences within platform safety bounds.
func ResolvePolicy(req RoutingRequest, policies []Policy, now time.Time) *Policy {
	cur := strings.ToUpper(strings.TrimSpace(req.Currency))
	method := strings.ToLower(strings.TrimSpace(req.PaymentMethod))
	region := strings.ToUpper(strings.TrimSpace(req.Region))

	var matches []Policy
	for _, p := range policies {
		if !p.Active || (!p.EffectiveAt.IsZero() && p.EffectiveAt.After(now)) {
			continue
		}
		if p.MerchantID != nil && *p.MerchantID != req.MerchantID {
			continue
		}
		if p.PaymentMethod != "" && !strings.EqualFold(p.PaymentMethod, method) {
			continue
		}
		if p.Currency != "" && !strings.EqualFold(p.Currency, cur) {
			continue
		}
		if p.Region != "" && !strings.EqualFold(p.Region, region) {
			continue
		}
		switch p.Scope {
		case ScopeMerchantMethod:
			if p.MerchantID == nil || !strings.EqualFold(p.PaymentMethod, method) {
				continue
			}
		case ScopeMerchantCurrency:
			if p.MerchantID == nil || !strings.EqualFold(p.Currency, cur) {
				continue
			}
		case ScopeMerchant:
			if p.MerchantID == nil {
				continue
			}
		case ScopeRegion:
			if p.Region == "" || !strings.EqualFold(p.Region, region) {
				continue
			}
		case ScopePaymentMethod:
			if p.PaymentMethod == "" || !strings.EqualFold(p.PaymentMethod, method) {
				continue
			}
		case ScopeCurrency:
			if p.Currency == "" || !strings.EqualFold(p.Currency, cur) {
				continue
			}
		case ScopePlatformDefault:
			if p.MerchantID != nil {
				continue
			}
		default:
			continue
		}
		matches = append(matches, p)
	}
	if len(matches) == 0 {
		return nil
	}
	sort.SliceStable(matches, func(i, j int) bool {
		pi := matches[i].Scope.Precedence()
		pj := matches[j].Scope.Precedence()
		if pi != pj {
			return pi > pj
		}
		if matches[i].Version != matches[j].Version {
			return matches[i].Version > matches[j].Version
		}
		return matches[i].UpdatedAt.After(matches[j].UpdatedAt)
	})
	chosen := matches[0]
	return &chosen
}

// Evaluate runs Stages 1–9 of the smart routing pipeline synchronously and deterministically.
func (e *Engine) Evaluate(_ context.Context, in EvaluationInput) (Decision, error) {
	now := in.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	req := in.Request
	req.Currency = strings.ToUpper(strings.TrimSpace(req.Currency))
	req.PaymentMethod = strings.ToLower(strings.TrimSpace(req.PaymentMethod))
	req.Region = strings.ToUpper(strings.TrimSpace(req.Region))

	var v apperr.ValidationError
	if req.MerchantID == uuid.Nil {
		v.Add("merchant_id", "is required")
	}
	if req.Amount <= 0 {
		v.Add("amount", "must be greater than zero")
	}
	if req.Currency == "" {
		v.Add("currency", "is required")
	}
	if req.PaymentMethod == "" {
		v.Add("payment_method", "is required")
	}
	if err := v.Err(); err != nil {
		return Decision{}, err
	}

	// Stage 2: Policy resolution (always honoring platform safety rules).
	policy := ResolvePolicy(req, in.Policies, now)
	strategy := StrategyPriority
	var policyID *uuid.UUID
	var policyVersion int32 = 1
	policyName := "safe-default-priority"
	var cfg PolicyConfig
	if policy != nil {
		strategy = policy.Strategy
		id := policy.ID
		policyID = &id
		policyVersion = policy.Version
		policyName = policy.Name
		cfg = policy.Config
	}
	if !strategy.Valid() {
		strategy = StrategyPriority
	}
	if err := cfg.Validate(strategy); err != nil {
		// Fall back safely rather than breaking checkout if an operator injected corrupt JSON config.
		strategy = StrategyPriority
		cfg = PolicyConfig{}
	}

	// Apply mandatory platform safety bounds (exclusions and platform-default allowlist)
	// so merchant policies can narrow preferences without bypassing platform controls.
	platformPolicies := findActivePlatformPolicies(req, in.Policies, now)
	var platformDefaultAllowlist []string
	for _, pp := range platformPolicies {
		if pp.Scope == ScopePlatformDefault && len(pp.Config.AllowedProviders) > 0 {
			platformDefaultAllowlist = pp.Config.AllowedProviders
			break
		}
	}

	// Stages 3-7: Load candidates -> evaluate capabilities, circuit breakers, capacity & constraints.
	var eligibleCandidates []ProviderCandidate
	var eligibleRecords []EligibleRecord
	var ineligibleRecords []IneligibleRecord
	snapshotMap := make(map[string]any, len(in.Candidates))

	sortedCandidates := slices.Clone(in.Candidates)
	sort.SliceStable(sortedCandidates, func(i, j int) bool {
		return sortedCandidates[i].Capabilities.ProviderCode < sortedCandidates[j].Capabilities.ProviderCode
	})

	for _, c := range sortedCandidates {
		code := strings.ToLower(strings.TrimSpace(c.Capabilities.ProviderCode))
		snapshotMap[code] = map[string]any{
			"circuit_state":        c.Circuit.State,
			"failure_count":        c.Circuit.FailureCount,
			"total_attempts":       c.Metrics.TotalAttempts,
			"succeeded_attempts":   c.Metrics.SucceededAttempts,
			"failed_attempts":      c.Metrics.FailedAttempts,
			"declined_attempts":    c.Metrics.DeclinedAttempts,
			"timeout_attempts":     c.Metrics.TimeoutAttempts,
			"unknown_outcomes":     c.Metrics.UnknownOutcomes,
			"p50_latency_ms":       c.Metrics.P50LatencyMs,
			"p95_latency_ms":       c.Metrics.P95LatencyMs,
			"current_rpm":          c.Metrics.CurrentRPM,
			"capacity_per_minute":  c.Capabilities.CapacityPerMinute,
		}

		if len(req.AllowedProviders) > 0 && !inSliceFold(req.AllowedProviders, code) {
			ineligibleRecords = append(ineligibleRecords, IneligibleRecord{
				ProviderCode: code,
				Code:         "provider_not_authorized_for_mandate",
				Reason:       "excluded because authorization is bound to a specific provider",
			})
			continue
		}
		if inSliceFold(req.ExcludeProviders, code) {
			ineligibleRecords = append(ineligibleRecords, IneligibleRecord{
				ProviderCode: code,
				Code:         "already_attempted",
				Reason:       "excluded after prior attempt on this payment",
			})
			continue
		}
		if platformExcluded(platformPolicies, code) {
			ineligibleRecords = append(ineligibleRecords, IneligibleRecord{
				ProviderCode: code,
				Code:         "platform_excluded",
				Reason:       "excluded by platform safety policy",
			})
			continue
		}
		if len(platformDefaultAllowlist) > 0 && !inSliceFold(platformDefaultAllowlist, code) {
			ineligibleRecords = append(ineligibleRecords, IneligibleRecord{
				ProviderCode: code,
				Code:         "platform_not_allowed",
				Reason:       "provider not permitted by platform allowlist",
			})
			continue
		}
		if inSliceFold(cfg.ExcludedProviders, code) {
			ineligibleRecords = append(ineligibleRecords, IneligibleRecord{
				ProviderCode: code,
				Code:         "policy_excluded",
				Reason:       "excluded by routing policy",
			})
			continue
		}
		if len(cfg.AllowedProviders) > 0 && !inSliceFold(cfg.AllowedProviders, code) {
			ineligibleRecords = append(ineligibleRecords, IneligibleRecord{
				ProviderCode: code,
				Code:         "not_in_allowlist",
				Reason:       "provider not in routing policy allowlist",
			})
			continue
		}

		hasAcct := c.Account != nil && strings.EqualFold(c.Account.Status, "active")
		if c.Account != nil && !strings.EqualFold(c.Account.Status, "active") {
			ineligibleRecords = append(ineligibleRecords, IneligibleRecord{
				ProviderCode: code,
				Code:         "merchant_account_inactive",
				Reason:       fmt.Sprintf("merchant provider account status is %q", c.Account.Status),
			})
			continue
		}
		if err := c.Capabilities.ValidateEligibility(provider.EligibilityCheck{
			Method:             req.PaymentMethod,
			Currency:           req.Currency,
			Region:             req.Region,
			Amount:             req.Amount,
			Environment:        req.Environment,
			HasMerchantAccount: hasAcct,
			RequiresRecurring:  req.RequiresRecurring,
		}); err != nil {
			ineligibleRecords = append(ineligibleRecords, IneligibleRecord{
				ProviderCode: code,
				Code:         classifyCapabilityError(err),
				Reason:       err.Error(),
			})
			continue
		}

		// High-risk screening restriction check when provider declares restrictions.max_amount_high_risk.
		if strings.EqualFold(req.RiskClassification, "high") && c.Capabilities.Restrictions != nil {
			if rawLimit, ok := c.Capabilities.Restrictions["max_amount_high_risk"]; ok {
				if lim, ok := toInt64(rawLimit); ok && req.Amount > lim {
					ineligibleRecords = append(ineligibleRecords, IneligibleRecord{
						ProviderCode: code,
						Code:         "risk_limit_exceeded",
						Reason:       fmt.Sprintf("high-risk payment amount %d exceeds provider high-risk cap %d", req.Amount, lim),
					})
					continue
				}
			}
		}

		// Circuit breaker state check.
		cbState := c.Circuit.State
		if cbState == "" {
			cbState = CircuitClosed
			c.Circuit.State = CircuitClosed
		}
		if cbState == CircuitOpen {
			ineligibleRecords = append(ineligibleRecords, IneligibleRecord{
				ProviderCode: code,
				Code:         "circuit_breaker_open",
				Reason:       "circuit breaker open due to recent infrastructure failures",
			})
			continue
		}
		if cbState == CircuitHalfOpen && c.Circuit.HalfOpenMaxProbes > 0 && c.Circuit.HalfOpenProbes >= c.Circuit.HalfOpenMaxProbes {
			ineligibleRecords = append(ineligibleRecords, IneligibleRecord{
				ProviderCode: code,
				Code:         "half_open_probe_exhausted",
				Reason:       "half-open recovery probe capacity currently in flight",
			})
			continue
		}

		// Capacity rate limit check.
		if c.Capabilities.CapacityPerMinute > 0 && c.Metrics.CurrentRPM >= c.Capabilities.CapacityPerMinute {
			ineligibleRecords = append(ineligibleRecords, IneligibleRecord{
				ProviderCode: code,
				Code:         "capacity_exceeded",
				Reason:       fmt.Sprintf("provider RPM %d reached capacity %d/min", c.Metrics.CurrentRPM, c.Capabilities.CapacityPerMinute),
			})
			continue
		}

		acctIDStr := ""
		if c.Account != nil && c.Account.AccountID != uuid.Nil {
			acctIDStr = c.Account.AccountID.String()
		}
		eligibleCandidates = append(eligibleCandidates, c)
		eligibleRecords = append(eligibleRecords, EligibleRecord{
			ProviderCode: code,
			AccountID:    acctIDStr,
			CircuitState: string(cbState),
			Note:         fmt.Sprintf("supported %s/%s within limits", req.Currency, req.PaymentMethod),
		})
	}

	snapJSON, _ := json.Marshal(snapshotMap)
	decision := Decision{
		ID:                  uuid.New(),
		PaymentID:           req.PaymentID,
		MerchantID:          req.MerchantID,
		PolicyID:            policyID,
		PolicyVersion:       policyVersion,
		PolicyName:          policyName,
		Strategy:            strategy,
		Eligible:            eligibleRecords,
		Ineligible:          ineligibleRecords,
		MetricsSnapshot:     snapJSON,
		FailoverFromAttempt: req.FailoverFromAttemptID,
		CorrelationID:       req.CorrelationID,
		CreatedAt:           now,
	}

	if len(eligibleCandidates) == 0 {
		decision.SelectionReason = buildDecisionExplanation("", string(strategy), policyName, eligibleRecords, ineligibleRecords, nil)
		return decision, fmt.Errorf("%w: %s", ErrNoEligibleProvider, decision.SelectionReason)
	}

	// Stage 8-9: Score eligible candidates according to strategy and select winner.
	scored, postRejected, err := scoreAndOrder(req, strategy, cfg, eligibleCandidates)
	if len(postRejected) > 0 {
		decision.Ineligible = append(decision.Ineligible, postRejected...)
	}
	if err != nil || len(scored) == 0 {
		decision.SelectionReason = buildDecisionExplanation("", string(strategy), policyName, eligibleRecords, decision.Ineligible, nil)
		if err != nil {
			return decision, err
		}
		return decision, ErrNoEligibleProvider
	}

	ordered := make([]string, len(scored))
	scores := make([]ProviderScoreBreakdown, len(scored))
	for i, sc := range scored {
		ordered[i] = sc.candidate.Capabilities.ProviderCode
		scores[i] = sc.breakdown
	}
	selected := scored[0].candidate
	decision.SelectedProvider = selected.Capabilities.ProviderCode
	if selected.Account != nil && selected.Account.AccountID != uuid.Nil {
		aid := selected.Account.AccountID
		decision.SelectedAccountID = &aid
	}
	decision.OrderedProviders = ordered
	decision.Scores = scores
	decision.SelectionReason = buildDecisionExplanation(decision.SelectedProvider, string(strategy), policyName, eligibleRecords, decision.Ineligible, scores)

	return decision, nil
}

func buildDecisionExplanation(
	selected, strategy, policyName string,
	eligible []EligibleRecord,
	ineligible []IneligibleRecord,
	scores []ProviderScoreBreakdown,
) string {
	var b strings.Builder
	if selected != "" {
		fmt.Fprintf(&b, "Selected provider %s using strategy=%s policy=%s.", selected, strategy, policyName)
	} else {
		fmt.Fprintf(&b, "No eligible provider available (strategy=%s policy=%s).", strategy, policyName)
	}
	for _, sc := range scores {
		fmt.Fprintf(&b, " [%s: score=%.4f (%s)]", sc.ProviderCode, sc.FinalScore, sc.Reason)
	}
	for _, rej := range ineligible {
		fmt.Fprintf(&b, " [Excluded %s: %s (%s)]", rej.ProviderCode, rej.Code, rej.Reason)
	}
	if len(scores) == 0 && len(eligible) > 0 {
		for _, el := range eligible {
			fmt.Fprintf(&b, " [Candidate %s: circuit=%s]", el.ProviderCode, el.CircuitState)
		}
	}
	return b.String()
}

func findActivePlatformPolicies(req RoutingRequest, policies []Policy, now time.Time) []Policy {
	var out []Policy
	for _, p := range policies {
		if p.Scope.IsMerchantScoped() || !p.Active || (!p.EffectiveAt.IsZero() && p.EffectiveAt.After(now)) {
			continue
		}
		if p.PaymentMethod != "" && !strings.EqualFold(p.PaymentMethod, req.PaymentMethod) {
			continue
		}
		if p.Currency != "" && !strings.EqualFold(p.Currency, req.Currency) {
			continue
		}
		if p.Region != "" && !strings.EqualFold(p.Region, req.Region) {
			continue
		}
		out = append(out, p)
	}
	return out
}

func platformExcluded(policies []Policy, code string) bool {
	for _, p := range policies {
		if inSliceFold(p.Config.ExcludedProviders, code) {
			return true
		}
	}
	return false
}

func classifyCapabilityError(err error) string {
	switch {
	case errors.Is(err, provider.ErrProviderDisabled):
		return "provider_disabled"
	case errors.Is(err, provider.ErrUnsupportedMethod):
		return "unsupported_method"
	case errors.Is(err, provider.ErrUnsupportedCurrency):
		return "unsupported_currency"
	case errors.Is(err, provider.ErrUnsupportedRegion):
		return "unsupported_region"
	case errors.Is(err, provider.ErrAmountOutOfBounds):
		return "amount_out_of_bounds"
	case errors.Is(err, provider.ErrRecurringNotSupported):
		return "recurring_not_supported"
	case errors.Is(err, provider.ErrMissingMerchantAcct):
		return "missing_merchant_account"
	default:
		return "capability_mismatch"
	}
}

func inSliceFold(list []string, target string) bool {
	for _, s := range list {
		if strings.EqualFold(strings.TrimSpace(s), target) {
			return true
		}
	}
	return false
}

func toInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case int64:
		return x, true
	case int:
		return int64(x), true
	case float64:
		return int64(x), true
	case json.Number:
		n, err := x.Int64()
		return n, err == nil
	default:
		return 0, false
	}
}
