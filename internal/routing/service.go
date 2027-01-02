package routing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/platform/audit"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	goredis "github.com/redis/go-redis/v9"
)

// Config configures the Smart Routing orchestration service.
type Config struct {
	Pool                    *pgxpool.Pool
	Redis                   *goredis.Client
	Registry                *provider.Registry
	Environment             string // "sandbox" | "production"
	WindowLabel             string // default "15m"
	DisableMerchantPolicies bool
	Logger                  *slog.Logger
}

// Service coordinates provider sync, policies, smart routing evaluation,
// circuit breakers, metrics snapshots, safe failover metadata, and admin controls.
type Service struct {
	pool                    *pgxpool.Pool
	registry                *provider.Registry
	engine                  *Engine
	circuits                *CircuitManager
	metrics                 *MetricsTracker
	store                   *Store
	env                     string
	window                  string
	disableMerchantPolicies bool
	logger                  *slog.Logger
}

// NewService constructs a routing Service.
func NewService(cfg Config) *Service {
	env := strings.ToLower(strings.TrimSpace(cfg.Environment))
	if env != provider.EnvironmentProduction {
		env = provider.EnvironmentSandbox
	}
	win := cfg.WindowLabel
	if win == "" {
		win = "15m"
	}
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	reg := cfg.Registry
	if reg == nil {
		reg = provider.NewRegistry()
	}
	return &Service{
		pool:                    cfg.Pool,
		registry:                reg,
		engine:                  NewEngine(),
		circuits:                NewCircuitManager(cfg.Pool, cfg.Redis),
		metrics:                 NewMetricsTracker(cfg.Pool),
		store:                   NewStore(cfg.Pool),
		env:                     env,
		window:                  win,
		disableMerchantPolicies: cfg.DisableMerchantPolicies,
		logger:                  log,
	}
}

func (s *Service) Registry() *provider.Registry { return s.registry }
func (s *Service) Circuits() *CircuitManager    { return s.circuits }
func (s *Service) Metrics() *MetricsTracker     { return s.metrics }
func (s *Service) Store() *Store                { return s.store }
func (s *Service) Environment() string          { return s.env }

// SyncFromRegistryAndDB ensures registered adapters exist in `providers`, applies any
// stored database capability/circuit overrides back to memory, and seeds active merchant accounts.
func (s *Service) SyncFromRegistryAndDB(ctx context.Context) error {
	if s.pool == nil {
		return nil
	}
	capsList, err := s.registry.ListCapabilities(ctx)
	if err != nil {
		return err
	}
	for _, caps := range capsList {
		row, err := s.store.SyncProvider(ctx, caps, DefaultCircuitConfig())
		if err != nil {
			return fmt.Errorf("sync provider %s: %w", caps.ProviderCode, err)
		}
		var restr map[string]any
		_ = json.Unmarshal(row.Restrictions, &restr)
		_ = s.registry.ApplyCapabilityOverride(row.ProviderCode, provider.ProviderCapabilities{
			ProviderCode:                      row.ProviderCode,
			DisplayName:                       row.DisplayName,
			SupportedCurrencies:               row.SupportedCurrencies,
			SupportedMethods:                  row.SupportedMethods,
			SupportedRegions:                  row.SupportedRegions,
			MinAmount:                         row.MinAmount,
			MaxAmount:                         row.MaxAmount,
			MerchantAccountRequired:           row.MerchantAccountReq,
			Environment:                       row.Environment,
			SupportsRefunds:                   row.SupportsRefunds,
			SupportsPartialRefunds:            row.SupportsPartialRefunds,
			SupportsCapture:                   row.SupportsCapture,
			SupportsDelayedCapture:            row.SupportsDelayedCapture,
			SupportsPartialCapture:            row.SupportsPartialCapture,
			SupportsAuthorization:             row.SupportsAuthorization,
			SupportsRecurring:                 row.SupportsRecurring,
			SupportsSplitSettlement:           row.SupportsSplitSettlement,
			SupportsManagedBeneficiaries:      row.SupportsManagedBeneficiaries,
			SupportsPayouts:                   row.SupportsPayouts,
			SupportsPayoutStatusLookup:        row.SupportsPayoutStatusLookup,
			SupportsPayoutReversal:            row.SupportsPayoutReversal,
			SupportsDisputeNotifications:      row.SupportsDisputeNotifications,
			SupportsDisputeRetrieval:          row.SupportsDisputeRetrieval,
			SupportsDisputeStatusLookup:       row.SupportsDisputeStatusLookup,
			SupportsEvidenceSubmission:        row.SupportsEvidenceSubmission,
			SupportsEvidenceFileUploads:       row.SupportsEvidenceFileUploads,
			SupportsEvidenceSubmissionUpdates: row.SupportsEvidenceSubmissionUpdates,
			SupportsDisputeWithdrawal:         row.SupportsDisputeWithdrawal,
			SupportsDisputeOutcomeEvents:      row.SupportsDisputeOutcomeEvents,
			SupportsDisputeFeeInfo:            row.SupportsDisputeFeeInfo,
			SupportsDisputeReconciliation:     row.SupportsDisputeReconciliation,
			AllowsLateEvidenceSubmission:      row.AllowsLateEvidenceSubmission,
			Restrictions:                      restr,
			Enabled:                           row.Enabled,
			Priority:                          int(row.Priority),
			CapacityPerMinute:                 int(row.CapacityPerMinute),
		})
		if len(row.CircuitConfig) > 0 && string(row.CircuitConfig) != "{}" {
			s.circuits.Configure(row.ProviderCode, circuitConfigFromWire(row.CircuitConfig))
		}
	}

	accts, err := s.store.q().ListProviderAccountsForEnvironment(ctx, s.env)
	if err == nil {
		for _, a := range accts {
			if a.MerchantID == nil {
				continue
			}
			var wOv, pOv *int
			if a.WeightOverride.Valid {
				v := int(a.WeightOverride.Int32)
				wOv = &v
			}
			if a.PriorityOverride.Valid {
				v := int(a.PriorityOverride.Int32)
				pOv = &v
			}
			_ = s.registry.SetMerchantAccount(provider.MerchantAccountConfig{
				AccountID:          a.ID,
				ProviderCode:       a.ProviderCode,
				MerchantID:         *a.MerchantID,
				ExternalAccountRef: a.ExternalAccountRef,
				Status:             a.Status,
				Environment:        a.Environment,
				WeightOverride:     wOv,
				PriorityOverride:   pOv,
			})
		}
	}
	if err := s.metrics.LoadSnapshotsFromDB(ctx); err != nil {
		s.logger.WarnContext(ctx, "load provider health snapshots failed", "err", err)
	}
	return nil
}

// SelectProviders runs the full smart routing evaluation pipeline synchronously for req,
// returning the explainable Decision alongside ordered candidate providers & effective policy config.
func (s *Service) SelectProviders(ctx context.Context, req RoutingRequest) (Decision, PolicyConfig, error) {
	started := time.Now()
	if req.Environment == "" {
		req.Environment = s.env
	}

	capsList, err := s.registry.ListCapabilities(ctx)
	if err != nil {
		return Decision{}, PolicyConfig{}, err
	}
	policies, err := s.store.ListActivePolicies(ctx, req.MerchantID)
	if err != nil {
		return Decision{}, PolicyConfig{}, err
	}
	feeList, err := s.store.ListActiveFeeSchedules(ctx)
	if err != nil {
		return Decision{}, PolicyConfig{}, err
	}

	// Index fees cleanly by provider|currency|method.
	feeByKey := make(map[string]FeeSchedule, len(feeList))
	for _, f := range feeList {
		key := strings.ToLower(f.ProviderCode) + "|" + strings.ToUpper(f.Currency) + "|" + strings.ToLower(f.PaymentMethod)
		feeByKey[key] = f
	}

	now := time.Now().UTC()
	resolvedPolicy := ResolvePolicy(req, policies, now)
	var effectiveCfg PolicyConfig
	if resolvedPolicy != nil {
		effectiveCfg = resolvedPolicy.Config.WithDefaults()
	} else {
		effectiveCfg = effectiveCfg.WithDefaults()
	}

	candidates := make([]ProviderCandidate, 0, len(capsList))
	for _, caps := range capsList {
		code := strings.ToLower(caps.ProviderCode)
		var acctPtr *provider.MerchantAccountConfig
		if cfg, ok := s.registry.MerchantAccount(code, req.MerchantID); ok {
			cp := cfg
			acctPtr = &cp
		}
		var feePtr *FeeSchedule
		fKey := code + "|" + strings.ToUpper(req.Currency) + "|" + strings.ToLower(req.PaymentMethod)
		if f, ok := feeByKey[fKey]; ok {
			fp := f
			feePtr = &fp
		}
		cbSnap := s.circuits.Snapshot(ctx, code)
		mSnap := s.metrics.SnapshotForScoped(code, req.Environment, req.PaymentMethod, req.Currency, s.window, 5)
		candidates = append(candidates, ProviderCandidate{
			Capabilities: caps,
			Account:      acctPtr,
			Circuit:      cbSnap,
			Metrics:      mSnap,
			Fee:          feePtr,
		})
	}

	dec, evalErr := s.engine.Evaluate(ctx, EvaluationInput{
		Request:    req,
		Policies:   policies,
		Candidates: candidates,
		Now:        now,
	})
	s.metrics.ObserveDecision(string(dec.Strategy), dec.SelectedProvider, req.Currency, req.PaymentMethod, time.Since(started), evalErr)
	return dec, effectiveCfg, evalErr
}

// PersistDecisionTx stores dec atomically in the current DB transaction.
func (s *Service) PersistDecisionTx(ctx context.Context, tx pgx.Tx, dec Decision) (Decision, error) {
	if s.pool == nil || tx == nil {
		return dec, nil
	}
	return s.store.InsertDecisionTx(ctx, tx, dec)
}

// RecordOutcome updates circuit breakers and passive provider metrics after a real attempt.
func (s *Service) RecordOutcome(ctx context.Context, providerCode, method, currency string, rec provider.AttemptRecord, provErr error) {
	class := rec.FailureClass
	if provErr != nil && class == provider.FailureNone {
		class, _, _ = provider.ClassifyError(provErr)
	}
	if rec.AttemptNumber > 1 {
		s.metrics.ObserveRetry(providerCode, method)
	}
	s.metrics.ObserveAttempt(providerCode, s.env, method, currency, rec.Status, class, rec.LatencyMs)
	switch {
	case rec.Status == "succeeded" || rec.Status == "pending":
		s.circuits.RecordSuccess(ctx, providerCode)
	case class.IsCircuitTripping():
		s.circuits.RecordFailure(ctx, providerCode, class, rec.ErrorMessage)
	}
}

// SnapshotRefreshJob runs periodically via jobs.Runner to refresh 5m..7d aggregates.
func (s *Service) SnapshotRefreshJob(logger *slog.Logger) func(context.Context) (any, error) {
	return func(ctx context.Context) (any, error) {
		n, err := s.metrics.RefreshDBSnapshots(ctx)
		if err != nil {
			logger.WarnContext(ctx, "refresh provider health snapshots failed", "err", err)
			return nil, err
		}
		return map[string]any{"snapshots_upserted": n}, nil
	}
}

// ---- Policy & Provider Administration Operations (with RBAC & Audit) ----

// CreatePolicy validates authorization, scope constraints, and creates a versioned policy.
func (s *Service) CreatePolicy(ctx context.Context, callerID uuid.UUID, isAdmin bool, in CreatePolicyInput) (Policy, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.PaymentMethod = strings.ToLower(strings.TrimSpace(in.PaymentMethod))
	in.Currency = strings.ToUpper(strings.TrimSpace(in.Currency))
	in.Region = strings.ToUpper(strings.TrimSpace(in.Region))
	in.Config = normalizePolicyConfig(in.Config)

	var v apperr.ValidationError
	if in.Name == "" {
		v.Add("name", "is required")
	}
	if !in.Scope.Valid() {
		v.Add("scope", "unsupported routing policy scope")
	}
	if !in.Strategy.Valid() {
		v.Add("strategy", "unsupported routing strategy")
	}
	switch in.Scope {
	case ScopePaymentMethod, ScopeMerchantMethod:
		if in.PaymentMethod == "" {
			v.Add("payment_method", "is required for method-scoped policy")
		}
	case ScopeCurrency, ScopeMerchantCurrency:
		if len(in.Currency) != 3 {
			v.Add("currency", "must be 3-letter ISO code for currency-scoped policy")
		}
	case ScopeRegion:
		if in.Region == "" {
			v.Add("region", "is required for region-scoped policy")
		}
	}
	if in.Scope.IsMerchantScoped() {
		if !isAdmin && s.disableMerchantPolicies {
			return Policy{}, ErrUnauthorizedScope
		}
		if in.MerchantID == nil || *in.MerchantID == uuid.Nil {
			mid := callerID
			in.MerchantID = &mid
		}
		if !isAdmin && *in.MerchantID != callerID {
			return Policy{}, ErrUnauthorizedScope
		}
	} else {
		if !isAdmin {
			return Policy{}, ErrUnauthorizedScope
		}
		in.MerchantID = nil
	}
	if err := v.Err(); err != nil {
		return Policy{}, err
	}
	if err := in.Config.Validate(in.Strategy); err != nil {
		return Policy{}, err
	}
	if err := s.validatePolicyProviders(ctx, in.MerchantID, isAdmin, in.Config); err != nil {
		return Policy{}, err
	}
	return s.store.CreatePolicy(ctx, callerID.String(), in)
}

// UpdatePolicy checks caller ownership/admin rights and increments policy version atomically.
func (s *Service) UpdatePolicy(ctx context.Context, callerID uuid.UUID, isAdmin bool, policyID uuid.UUID, in UpdatePolicyInput) (Policy, error) {
	cur, err := s.store.q().GetRoutingPolicyByID(ctx, policyID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Policy{}, ErrPolicyNotFound
	}
	if err != nil {
		return Policy{}, err
	}
	if !canMutatePolicy(callerID, isAdmin, cur) || (!isAdmin && s.disableMerchantPolicies) {
		return Policy{}, ErrUnauthorizedScope
	}
	if in.Config != nil {
		norm := normalizePolicyConfig(*in.Config)
		in.Config = &norm
		strat := Strategy(cur.Strategy)
		if in.Strategy != nil {
			strat = *in.Strategy
		}
		if err := norm.Validate(strat); err != nil {
			return Policy{}, err
		}
		if err := s.validatePolicyProviders(ctx, cur.MerchantID, isAdmin, norm); err != nil {
			return Policy{}, err
		}
	}
	return s.store.UpdatePolicy(ctx, policyID, callerID.String(), in)
}

// ActivatePolicy activates policyID after validating scope authorization.
func (s *Service) ActivatePolicy(ctx context.Context, callerID uuid.UUID, isAdmin bool, policyID uuid.UUID, active bool, reason string) (Policy, error) {
	cur, err := s.store.q().GetRoutingPolicyByID(ctx, policyID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Policy{}, ErrPolicyNotFound
	}
	if err != nil {
		return Policy{}, err
	}
	if !canMutatePolicy(callerID, isAdmin, cur) || (!isAdmin && s.disableMerchantPolicies) {
		return Policy{}, ErrUnauthorizedScope
	}
	return s.store.SetPolicyActive(ctx, policyID, active, callerID.String(), reason)
}

func normalizePolicyConfig(cfg PolicyConfig) PolicyConfig {
	out := cfg
	if len(cfg.AllowedProviders) > 0 {
		out.AllowedProviders = make([]string, len(cfg.AllowedProviders))
		for i, c := range cfg.AllowedProviders {
			out.AllowedProviders[i] = strings.ToLower(strings.TrimSpace(c))
		}
	}
	if len(cfg.ExcludedProviders) > 0 {
		out.ExcludedProviders = make([]string, len(cfg.ExcludedProviders))
		for i, c := range cfg.ExcludedProviders {
			out.ExcludedProviders[i] = strings.ToLower(strings.TrimSpace(c))
		}
	}
	if len(cfg.ProviderPriorities) > 0 {
		m := make(map[string]int, len(cfg.ProviderPriorities))
		for k, v := range cfg.ProviderPriorities {
			m[strings.ToLower(strings.TrimSpace(k))] = v
		}
		out.ProviderPriorities = m
	}
	if len(cfg.ProviderWeights) > 0 {
		m := make(map[string]int, len(cfg.ProviderWeights))
		for k, v := range cfg.ProviderWeights {
			m[strings.ToLower(strings.TrimSpace(k))] = v
		}
		out.ProviderWeights = m
	}
	return out
}

func (s *Service) validatePolicyProviders(ctx context.Context, merchantID *uuid.UUID, isAdmin bool, cfg PolicyConfig) error {
	referenced := make(map[string]struct{})
	for _, c := range cfg.AllowedProviders {
		if c != "" {
			referenced[c] = struct{}{}
		}
	}
	for c := range cfg.ProviderPriorities {
		if c != "" {
			referenced[c] = struct{}{}
		}
	}
	for c := range cfg.ProviderWeights {
		if c != "" {
			referenced[c] = struct{}{}
		}
	}
	if len(referenced) == 0 {
		return nil
	}
	capsList, _ := s.registry.ListCapabilities(ctx)
	if len(capsList) == 0 {
		return nil
	}
	var platformPolicies []Policy
	if !isAdmin && s.pool != nil {
		allActive, err := s.store.ListActivePolicies(ctx, uuid.Nil)
		if err == nil {
			for _, p := range allActive {
				if !p.Scope.IsMerchantScoped() {
					platformPolicies = append(platformPolicies, p)
				}
			}
		}
	}
	for code := range referenced {
		caps, err := s.registry.CapabilitiesFor(ctx, code)
		if err != nil {
			return fmt.Errorf("%w: unknown provider %q", ErrInvalidPolicy, code)
		}
		if !isAdmin {
			if platformExcluded(platformPolicies, code) {
				return fmt.Errorf("%w: provider %q is excluded by platform policy", ErrUnauthorizedScope, code)
			}
			if caps.MerchantAccountRequired && merchantID != nil {
				acct, ok := s.registry.MerchantAccount(code, *merchantID)
				if !ok || !strings.EqualFold(acct.Status, "active") {
					return fmt.Errorf("%w: merchant is not authorized for provider %q", ErrUnauthorizedScope, code)
				}
			}
		}
	}
	return nil
}

func canMutatePolicy(callerID uuid.UUID, isAdmin bool, p walletdb.RoutingPolicy) bool {
	if isAdmin {
		return true
	}
	return p.MerchantID != nil && *p.MerchantID == callerID
}

// SetProviderEnabled toggles a provider's operational status (platform admin only).
func (s *Service) SetProviderEnabled(ctx context.Context, actor string, providerCode string, enabled bool) (provider.ProviderCapabilities, error) {
	code := strings.ToLower(strings.TrimSpace(providerCode))
	if s.pool != nil {
		err := s.store.inTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
			if _, err := q.SetProviderEnabled(ctx, walletdb.SetProviderEnabledParams{
				Enabled:      enabled,
				ProviderCode: code,
			}); err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return provider.ErrProviderNotFound
				}
				return err
			}
			return audit.Record(ctx, tx, audit.Event{
				Actor:   actor,
				Action:  map[bool]string{true: "routing.provider.enable", false: "routing.provider.disable"}[enabled],
				Target:  code,
				Details: map[string]any{"enabled": enabled},
			})
		})
		if err != nil {
			return provider.ProviderCapabilities{}, err
		}
	}
	if err := s.registry.SetEnabled(code, enabled); err != nil {
		return provider.ProviderCapabilities{}, err
	}
	return s.registry.CapabilitiesFor(ctx, code)
}

// UpdateProviderCapabilitiesInput updates operator-editable provider capabilities safely.
type UpdateProviderCapabilitiesInput struct {
	DisplayName                       string         `json:"display_name,omitempty"`
	Priority                          int            `json:"priority"`
	SupportedCurrencies               []string       `json:"supported_currencies"`
	SupportedMethods                  []string       `json:"supported_methods"`
	SupportedRegions                  []string       `json:"supported_regions"`
	MinAmount                         int64          `json:"min_amount"`
	MaxAmount                         int64          `json:"max_amount"`
	MerchantAccountReq                bool           `json:"merchant_account_required"`
	SupportsRefunds                   bool           `json:"supports_refunds"`
	SupportsPartialRefunds            *bool          `json:"supports_partial_refunds,omitempty"`
	SupportsCapture                   bool           `json:"supports_capture"`
	SupportsDelayedCapture            *bool          `json:"supports_delayed_capture,omitempty"`
	SupportsPartialCapture            *bool          `json:"supports_partial_capture,omitempty"`
	SupportsAuthorization             *bool          `json:"supports_authorization,omitempty"`
	SupportsRecurring                 bool           `json:"supports_recurring"`
	SupportsSplitSettlement           *bool          `json:"supports_split_settlement,omitempty"`
	SupportsManagedBeneficiaries      *bool          `json:"supports_managed_beneficiaries,omitempty"`
	SupportsPayouts                   *bool          `json:"supports_payouts,omitempty"`
	SupportsPayoutStatusLookup        *bool          `json:"supports_payout_status_lookup,omitempty"`
	SupportsPayoutReversal            *bool          `json:"supports_payout_reversal,omitempty"`
	SupportsDisputeNotifications      *bool          `json:"supports_dispute_notifications,omitempty"`
	SupportsDisputeRetrieval          *bool          `json:"supports_dispute_retrieval,omitempty"`
	SupportsDisputeStatusLookup       *bool          `json:"supports_dispute_status_lookup,omitempty"`
	SupportsEvidenceSubmission        *bool          `json:"supports_evidence_submission,omitempty"`
	SupportsEvidenceFileUploads       *bool          `json:"supports_evidence_file_uploads,omitempty"`
	SupportsEvidenceSubmissionUpdates *bool          `json:"supports_evidence_submission_updates,omitempty"`
	SupportsDisputeWithdrawal         *bool          `json:"supports_dispute_withdrawal,omitempty"`
	SupportsDisputeOutcomeEvents      *bool          `json:"supports_dispute_outcome_events,omitempty"`
	SupportsDisputeFeeInfo            *bool          `json:"supports_dispute_fee_info,omitempty"`
	SupportsDisputeReconciliation     *bool          `json:"supports_dispute_reconciliation,omitempty"`
	AllowsLateEvidenceSubmission      *bool          `json:"allows_late_evidence_submission,omitempty"`
	CapacityPerMinute                 int            `json:"capacity_per_minute"`
	Restrictions                      map[string]any `json:"restrictions,omitempty"`
}

// UpdateCapabilities modifies provider capability bounds and syncs memory + DB + audit_log.
func (s *Service) UpdateCapabilities(ctx context.Context, actor, providerCode string, in UpdateProviderCapabilitiesInput) (provider.ProviderCapabilities, error) {
	code := strings.ToLower(strings.TrimSpace(providerCode))
	curCaps, err := s.registry.CapabilitiesFor(ctx, code)
	if err != nil {
		return provider.ProviderCapabilities{}, err
	}
	if in.Priority > 0 {
		curCaps.Priority = in.Priority
	}
	if len(in.SupportedCurrencies) > 0 {
		curCaps.SupportedCurrencies = slices.Clone(in.SupportedCurrencies)
	}
	if len(in.SupportedMethods) > 0 {
		curCaps.SupportedMethods = slices.Clone(in.SupportedMethods)
	}
	if len(in.SupportedRegions) > 0 {
		curCaps.SupportedRegions = slices.Clone(in.SupportedRegions)
	}
	if in.MinAmount > 0 {
		curCaps.MinAmount = in.MinAmount
	}
	if in.MaxAmount >= curCaps.MinAmount && in.MaxAmount > 0 {
		curCaps.MaxAmount = in.MaxAmount
	}
	if in.CapacityPerMinute > 0 {
		curCaps.CapacityPerMinute = in.CapacityPerMinute
	}
	if in.DisplayName != "" {
		curCaps.DisplayName = strings.TrimSpace(in.DisplayName)
	}
	curCaps.MerchantAccountRequired = in.MerchantAccountReq
	curCaps.SupportsRefunds = in.SupportsRefunds
	curCaps.SupportsCapture = in.SupportsCapture
	curCaps.SupportsRecurring = in.SupportsRecurring
	if in.SupportsPartialRefunds != nil {
		curCaps.SupportsPartialRefunds = *in.SupportsPartialRefunds
	}
	if in.SupportsDelayedCapture != nil {
		curCaps.SupportsDelayedCapture = *in.SupportsDelayedCapture
	}
	if in.SupportsPartialCapture != nil {
		curCaps.SupportsPartialCapture = *in.SupportsPartialCapture
	}
	if in.SupportsAuthorization != nil {
		curCaps.SupportsAuthorization = *in.SupportsAuthorization
	}
	if in.SupportsSplitSettlement != nil {
		curCaps.SupportsSplitSettlement = *in.SupportsSplitSettlement
	}
	if in.SupportsManagedBeneficiaries != nil {
		curCaps.SupportsManagedBeneficiaries = *in.SupportsManagedBeneficiaries
	}
	if in.SupportsPayouts != nil {
		curCaps.SupportsPayouts = *in.SupportsPayouts
	}
	if in.SupportsPayoutStatusLookup != nil {
		curCaps.SupportsPayoutStatusLookup = *in.SupportsPayoutStatusLookup
	}
	if in.SupportsPayoutReversal != nil {
		curCaps.SupportsPayoutReversal = *in.SupportsPayoutReversal
	}
	if in.SupportsDisputeNotifications != nil {
		curCaps.SupportsDisputeNotifications = *in.SupportsDisputeNotifications
	}
	if in.SupportsDisputeRetrieval != nil {
		curCaps.SupportsDisputeRetrieval = *in.SupportsDisputeRetrieval
	}
	if in.SupportsDisputeStatusLookup != nil {
		curCaps.SupportsDisputeStatusLookup = *in.SupportsDisputeStatusLookup
	}
	if in.SupportsEvidenceSubmission != nil {
		curCaps.SupportsEvidenceSubmission = *in.SupportsEvidenceSubmission
	}
	if in.SupportsEvidenceFileUploads != nil {
		curCaps.SupportsEvidenceFileUploads = *in.SupportsEvidenceFileUploads
	}
	if in.SupportsEvidenceSubmissionUpdates != nil {
		curCaps.SupportsEvidenceSubmissionUpdates = *in.SupportsEvidenceSubmissionUpdates
	}
	if in.SupportsDisputeWithdrawal != nil {
		curCaps.SupportsDisputeWithdrawal = *in.SupportsDisputeWithdrawal
	}
	if in.SupportsDisputeOutcomeEvents != nil {
		curCaps.SupportsDisputeOutcomeEvents = *in.SupportsDisputeOutcomeEvents
	}
	if in.SupportsDisputeFeeInfo != nil {
		curCaps.SupportsDisputeFeeInfo = *in.SupportsDisputeFeeInfo
	}
	if in.SupportsDisputeReconciliation != nil {
		curCaps.SupportsDisputeReconciliation = *in.SupportsDisputeReconciliation
	}
	if in.AllowsLateEvidenceSubmission != nil {
		curCaps.AllowsLateEvidenceSubmission = *in.AllowsLateEvidenceSubmission
	}
	if in.Restrictions != nil {
		curCaps.Restrictions = in.Restrictions
	}
	restrJSON, _ := json.Marshal(curCaps.Restrictions)
	if len(restrJSON) == 0 {
		restrJSON = []byte(`{}`)
	}

	if s.pool != nil {
		err = s.store.inTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
			if _, err := q.UpdateProviderCapabilities(ctx, walletdb.UpdateProviderCapabilitiesParams{
				DisplayName:                       curCaps.DisplayName,
				Priority:                          int32(curCaps.Priority),
				SupportedCurrencies:               curCaps.SupportedCurrencies,
				SupportedMethods:                  curCaps.SupportedMethods,
				SupportedRegions:                  curCaps.SupportedRegions,
				MinAmount:                         curCaps.MinAmount,
				MaxAmount:                         curCaps.MaxAmount,
				MerchantAccountReq:                curCaps.MerchantAccountRequired,
				SupportsRefunds:                   curCaps.SupportsRefunds,
				SupportsCapture:                   curCaps.SupportsCapture,
				SupportsRecurring:                 curCaps.SupportsRecurring,
				SupportsAuthorization:             curCaps.SupportsAuthorization,
				SupportsDelayedCapture:            curCaps.SupportsDelayedCapture,
				SupportsPartialCapture:            curCaps.SupportsPartialCapture,
				SupportsPartialRefunds:            curCaps.SupportsPartialRefunds,
				SupportsSplitSettlement:           curCaps.SupportsSplitSettlement,
				SupportsManagedBeneficiaries:      curCaps.SupportsManagedBeneficiaries,
				SupportsPayouts:                   curCaps.SupportsPayouts,
				SupportsPayoutStatusLookup:        curCaps.SupportsPayoutStatusLookup,
				SupportsPayoutReversal:            curCaps.SupportsPayoutReversal,
				SupportsDisputeNotifications:      curCaps.SupportsDisputeNotifications,
				SupportsDisputeRetrieval:          curCaps.SupportsDisputeRetrieval,
				SupportsDisputeStatusLookup:       curCaps.SupportsDisputeStatusLookup,
				SupportsEvidenceSubmission:        curCaps.SupportsEvidenceSubmission,
				SupportsEvidenceFileUploads:       curCaps.SupportsEvidenceFileUploads,
				SupportsEvidenceSubmissionUpdates: curCaps.SupportsEvidenceSubmissionUpdates,
				SupportsDisputeWithdrawal:         curCaps.SupportsDisputeWithdrawal,
				SupportsDisputeOutcomeEvents:      curCaps.SupportsDisputeOutcomeEvents,
				SupportsDisputeFeeInfo:            curCaps.SupportsDisputeFeeInfo,
				SupportsDisputeReconciliation:     curCaps.SupportsDisputeReconciliation,
				AllowsLateEvidenceSubmission:      curCaps.AllowsLateEvidenceSubmission,
				CapacityPerMinute:                 int32(curCaps.CapacityPerMinute),
				Restrictions:                      restrJSON,
				ProviderCode:                      code,
			}); err != nil {
				return err
			}
			return audit.Record(ctx, tx, audit.Event{
				Actor:   actor,
				Action:  "routing.provider.capabilities.update",
				Target:  code,
				Details: curCaps,
			})
		})
		if err != nil {
			return provider.ProviderCapabilities{}, err
		}
	}
	_ = s.registry.ApplyCapabilityOverride(code, curCaps)
	return curCaps, nil
}

// ConfigureCircuit updates circuit breaker configuration and emits an audit log.
func (s *Service) ConfigureCircuit(ctx context.Context, actor, providerCode string, cfg CircuitConfig) (CircuitConfig, error) {
	code := strings.ToLower(strings.TrimSpace(providerCode))
	if _, ok := s.registry.Get(code); !ok {
		return CircuitConfig{}, provider.ErrProviderNotFound
	}
	norm := cfg.Normalize()
	if s.pool != nil {
		raw, _ := json.Marshal(circuitConfigWire(norm))
		err := s.store.inTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
			if _, err := q.UpdateProviderCircuitConfig(ctx, walletdb.UpdateProviderCircuitConfigParams{
				CircuitConfig: raw,
				ProviderCode:  code,
			}); err != nil {
				return err
			}
			return audit.Record(ctx, tx, audit.Event{
				Actor:   actor,
				Action:  "routing.provider.circuit_config.update",
				Target:  code,
				Details: norm,
			})
		})
		if err != nil {
			return CircuitConfig{}, err
		}
	}
	s.circuits.Configure(code, norm)
	return norm, nil
}

// ResetCircuit resets a provider's circuit breaker with mandatory audit logging.
func (s *Service) ResetCircuit(ctx context.Context, actor, providerCode, reason string) (CircuitSnapshot, error) {
	code := strings.ToLower(strings.TrimSpace(providerCode))
	if _, ok := s.registry.Get(code); !ok {
		return CircuitSnapshot{}, provider.ErrProviderNotFound
	}
	snap, err := s.circuits.Reset(ctx, code, actor, reason)
	if err != nil {
		return CircuitSnapshot{}, err
	}
	if s.pool != nil {
		_ = audit.Record(ctx, s.pool, audit.Event{
			Actor:   actor,
			Action:  "routing.provider.circuit_breaker.reset",
			Target:  code,
			Details: map[string]any{"reason": reason, "new_state": snap.State},
		})
	}
	return snap, nil
}

// ProviderSummary bundles capabilities, circuit status, and live metrics for API views.
type ProviderSummary struct {
	Capabilities provider.ProviderCapabilities `json:"capabilities"`
	Circuit      CircuitSnapshot               `json:"circuit"`
	Metrics      ProviderMetricsSnapshot       `json:"metrics"`
}

// ListProviderSummaries returns capability, circuit, and live snapshot info for all providers.
func (s *Service) ListProviderSummaries(ctx context.Context) ([]ProviderSummary, error) {
	capsList, err := s.registry.ListCapabilities(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ProviderSummary, 0, len(capsList))
	for _, caps := range capsList {
		out = append(out, ProviderSummary{
			Capabilities: caps,
			Circuit:      s.circuits.Snapshot(ctx, caps.ProviderCode),
			Metrics:      s.metrics.SnapshotFor(caps.ProviderCode, s.env, s.window),
		})
	}
	return out, nil
}

// GetProviderSummary inspects one provider's capabilities, circuit state, and live metrics.
func (s *Service) GetProviderSummary(ctx context.Context, code string) (ProviderSummary, error) {
	caps, err := s.registry.CapabilitiesFor(ctx, code)
	if err != nil {
		return ProviderSummary{}, err
	}
	return ProviderSummary{
		Capabilities: caps,
		Circuit:      s.circuits.Snapshot(ctx, caps.ProviderCode),
		Metrics:      s.metrics.SnapshotFor(caps.ProviderCode, s.env, s.window),
	}, nil
}
