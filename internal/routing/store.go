package routing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/platform/audit"
	"github.com/fiston-user/payments/internal/platform/postgres"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store handles transactional persistence of routing policies, versions, decisions,
// provider configs, fee schedules, and audit log events in the wallet database.
type Store struct {
	pool *pgxpool.Pool
}

// NewStore wraps pool for routing persistence operations.
func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

func (s *Store) q() *walletdb.Queries { return walletdb.New(s.pool) }

func (s *Store) inTx(ctx context.Context, fn func(pgx.Tx, *walletdb.Queries) error) error {
	if s.pool == nil {
		return fmt.Errorf("database pool not configured")
	}
	return postgres.Retry(ctx, func() error {
		tx, err := s.pool.Begin(ctx)
		if err != nil {
			return err
		}
		defer tx.Rollback(ctx)
		if err := fn(tx, walletdb.New(tx)); err != nil {
			return err
		}
		return tx.Commit(ctx)
	})
}

// SyncProvider upserts provider metadata from adapter capabilities if not yet stored in DB,
// returning the persisted Provider row (preserving DB operator overrides if already stored).
func (s *Store) SyncProvider(ctx context.Context, caps provider.ProviderCapabilities, defaultCB CircuitConfig) (walletdb.Provider, error) {
	if s.pool == nil {
		return walletdb.Provider{}, nil
	}
	restrJSON, _ := json.Marshal(caps.Restrictions)
	if len(restrJSON) == 0 {
		restrJSON = []byte(`{}`)
	}
	cbJSON, _ := json.Marshal(circuitConfigWire(defaultCB.Normalize()))
	row, err := s.q().UpsertProvider(ctx, walletdb.UpsertProviderParams{
		ProviderCode:                      strings.ToLower(caps.ProviderCode),
		DisplayName:                       caps.DisplayName,
		Enabled:                           caps.Enabled,
		Environment:                       caps.Environment,
		Priority:                          int32(max(1, caps.Priority)),
		SupportedCurrencies:               caps.SupportedCurrencies,
		SupportedMethods:                  caps.SupportedMethods,
		SupportedRegions:                  caps.SupportedRegions,
		MinAmount:                         max64(50, caps.MinAmount),
		MaxAmount:                         max64(50, caps.MaxAmount),
		MerchantAccountReq:                caps.MerchantAccountRequired,
		SupportsRefunds:                   caps.SupportsRefunds,
		SupportsCapture:                   caps.SupportsCapture,
		SupportsRecurring:                 caps.SupportsRecurring,
		SupportsAuthorization:             caps.SupportsAuthorization,
		SupportsDelayedCapture:            caps.SupportsDelayedCapture,
		SupportsPartialCapture:            caps.SupportsPartialCapture,
		SupportsPartialRefunds:            caps.SupportsPartialRefunds,
		SupportsSplitSettlement:           caps.SupportsSplitSettlement,
		SupportsManagedBeneficiaries:      caps.SupportsManagedBeneficiaries,
		SupportsPayouts:                   caps.SupportsPayouts,
		SupportsPayoutStatusLookup:        caps.SupportsPayoutStatusLookup,
		SupportsPayoutReversal:            caps.SupportsPayoutReversal,
		SupportsDisputeNotifications:      caps.SupportsDisputeNotifications,
		SupportsDisputeRetrieval:          caps.SupportsDisputeRetrieval,
		SupportsDisputeStatusLookup:       caps.SupportsDisputeStatusLookup,
		SupportsEvidenceSubmission:        caps.SupportsEvidenceSubmission,
		SupportsEvidenceFileUploads:       caps.SupportsEvidenceFileUploads,
		SupportsEvidenceSubmissionUpdates: caps.SupportsEvidenceSubmissionUpdates,
		SupportsDisputeWithdrawal:         caps.SupportsDisputeWithdrawal,
		SupportsDisputeOutcomeEvents:      caps.SupportsDisputeOutcomeEvents,
		SupportsDisputeFeeInfo:            caps.SupportsDisputeFeeInfo,
		SupportsDisputeReconciliation:     caps.SupportsDisputeReconciliation,
		AllowsLateEvidenceSubmission:      caps.AllowsLateEvidenceSubmission,
		CapacityPerMinute:                 int32(max(1, caps.CapacityPerMinute)),
		Restrictions:                      restrJSON,
		CircuitConfig:                     cbJSON,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return s.q().GetProviderByCode(ctx, strings.ToLower(caps.ProviderCode))
	}
	return row, err
}

// InsertDecisionTx stores an immutable routing_decisions row inside caller's tx.
func (s *Store) InsertDecisionTx(ctx context.Context, tx pgx.Tx, d Decision) (Decision, error) {
	q := walletdb.New(tx)
	elJSON, _ := json.Marshal(d.Eligible)
	inelJSON, _ := json.Marshal(d.Ineligible)
	scoresJSON, _ := json.Marshal(d.Scores)
	snap := d.MetricsSnapshot
	if len(snap) == 0 {
		snap = json.RawMessage(`{}`)
	}
	var failoverID pgtype.Int8
	if d.FailoverFromAttempt != nil {
		failoverID = pgtype.Int8{Int64: *d.FailoverFromAttempt, Valid: true}
	}
	row, err := q.InsertRoutingDecision(ctx, walletdb.InsertRoutingDecisionParams{
		PaymentID:             d.PaymentID,
		MerchantID:            d.MerchantID,
		PolicyID:              d.PolicyID,
		PolicyVersion:         d.PolicyVersion,
		Strategy:              string(d.Strategy),
		SelectedProviderCode:  d.SelectedProvider,
		SelectedAccountID:     d.SelectedAccountID,
		SelectionReason:       d.SelectionReason,
		EligibleProviders:     elJSON,
		IneligibleProviders:   inelJSON,
		ProviderScores:        scoresJSON,
		MetricsSnapshot:       snap,
		FailoverFromAttemptID: failoverID,
		CorrelationID:         d.CorrelationID,
	})
	if err != nil {
		return Decision{}, err
	}
	d.ID = row.ID
	d.CreatedAt = row.CreatedAt
	return d, nil
}

// CreatePolicyInput defines validated inputs for creating a versioned routing policy.
type CreatePolicyInput struct {
	Name          string       `json:"name"`
	Scope         PolicyScope  `json:"scope"`
	MerchantID    *uuid.UUID   `json:"merchant_id,omitempty"`
	PaymentMethod string       `json:"payment_method,omitempty"`
	Currency      string       `json:"currency,omitempty"`
	Region        string       `json:"region,omitempty"`
	Strategy      Strategy     `json:"strategy"`
	Config        PolicyConfig `json:"config"`
	Activate      bool         `json:"activate"`
	EffectiveAt   *time.Time   `json:"effective_at,omitempty"`
	Reason        string       `json:"reason,omitempty"`
}

// CreatePolicy creates a versioned policy + initial immutable version + audit log entry atomically.
func (s *Store) CreatePolicy(ctx context.Context, actor string, in CreatePolicyInput) (Policy, error) {
	cfgJSON, err := json.Marshal(in.Config)
	if err != nil {
		return Policy{}, err
	}
	eff := time.Now().UTC()
	if in.EffectiveAt != nil && !in.EffectiveAt.IsZero() {
		eff = in.EffectiveAt.UTC()
	}
	var out Policy
	err = s.inTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		if in.Activate {
			if err := q.DeactivateScopeRoutingPolicies(ctx, walletdb.DeactivateScopeRoutingPoliciesParams{
				UpdatedBy:     actor,
				Scope:         string(in.Scope),
				MerchantID:    derefUUID(in.MerchantID),
				PaymentMethod: in.PaymentMethod,
				Currency:      in.Currency,
				Region:        in.Region,
				ExcludeID:     uuid.Nil,
			}); err != nil {
				return err
			}
		}
		row, err := q.CreateRoutingPolicy(ctx, walletdb.CreateRoutingPolicyParams{
			Name:          in.Name,
			Scope:         string(in.Scope),
			MerchantID:    in.MerchantID,
			PaymentMethod: in.PaymentMethod,
			Currency:      in.Currency,
			Region:        in.Region,
			Strategy:      string(in.Strategy),
			Config:        cfgJSON,
			Active:        in.Activate,
			EffectiveAt:   eff,
			CreatedBy:     actor,
		})
		if err != nil {
			return err
		}
		if _, err := q.InsertRoutingPolicyVersion(ctx, walletdb.InsertRoutingPolicyVersionParams{
			PolicyID:     row.ID,
			Version:      row.Version,
			Scope:        row.Scope,
			Strategy:     row.Strategy,
			Config:       row.Config,
			Active:       row.Active,
			ChangedBy:    actor,
			ChangeReason: in.Reason,
		}); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.Event{
			Actor:   actor,
			Action:  "routing.policy.create",
			Target:  row.ID.String(),
			Details: map[string]any{"name": row.Name, "scope": row.Scope, "strategy": row.Strategy, "active": row.Active, "version": row.Version},
		}); err != nil {
			return err
		}
		out = toPolicy(row)
		return nil
	})
	return out, err
}

// UpdatePolicyInput defines partial policy edits that bump the immutable version.
type UpdatePolicyInput struct {
	Name     string        `json:"name,omitempty"`
	Strategy *Strategy     `json:"strategy,omitempty"`
	Config   *PolicyConfig `json:"config,omitempty"`
	Reason   string        `json:"reason,omitempty"`
}

// UpdatePolicy increments version, appends an immutable policy_version row, and writes audit_log.
func (s *Store) UpdatePolicy(ctx context.Context, policyID uuid.UUID, actor string, in UpdatePolicyInput) (Policy, error) {
	var out Policy
	err := s.inTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		cur, err := q.LockRoutingPolicyByID(ctx, policyID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPolicyNotFound
		}
		if err != nil {
			return err
		}
		strat := Strategy(cur.Strategy)
		if in.Strategy != nil {
			strat = *in.Strategy
		}
		if !strat.Valid() {
			return fmt.Errorf("%w: invalid strategy %q", ErrInvalidPolicy, strat)
		}
		var cfg PolicyConfig
		_ = json.Unmarshal(cur.Config, &cfg)
		if in.Config != nil {
			cfg = *in.Config
		}
		if err := cfg.Validate(strat); err != nil {
			return err
		}
		cfgJSON, _ := json.Marshal(cfg)
		updated, err := q.UpdateRoutingPolicy(ctx, walletdb.UpdateRoutingPolicyParams{
			Name:      strings.TrimSpace(in.Name),
			Strategy:  string(strat),
			Config:    cfgJSON,
			UpdatedBy: actor,
			ID:        cur.ID,
		})
		if err != nil {
			return err
		}
		if _, err := q.InsertRoutingPolicyVersion(ctx, walletdb.InsertRoutingPolicyVersionParams{
			PolicyID:     updated.ID,
			Version:      updated.Version,
			Scope:        updated.Scope,
			Strategy:     updated.Strategy,
			Config:       updated.Config,
			Active:       updated.Active,
			ChangedBy:    actor,
			ChangeReason: in.Reason,
		}); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.Event{
			Actor:   actor,
			Action:  "routing.policy.update",
			Target:  updated.ID.String(),
			Details: map[string]any{"version": updated.Version, "strategy": updated.Strategy, "reason": in.Reason},
		}); err != nil {
			return err
		}
		out = toPolicy(updated)
		return nil
	})
	return out, err
}

// SetPolicyActive activates or deactivates a policy cleanly, recording version/audit history.
func (s *Store) SetPolicyActive(ctx context.Context, policyID uuid.UUID, active bool, actor, reason string) (Policy, error) {
	var out Policy
	err := s.inTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		cur, err := q.LockRoutingPolicyByID(ctx, policyID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPolicyNotFound
		}
		if err != nil {
			return err
		}
		if active {
			if err := q.DeactivateScopeRoutingPolicies(ctx, walletdb.DeactivateScopeRoutingPoliciesParams{
				UpdatedBy:     actor,
				Scope:         cur.Scope,
				MerchantID:    derefUUID(cur.MerchantID),
				PaymentMethod: cur.PaymentMethod,
				Currency:      cur.Currency,
				Region:        cur.Region,
				ExcludeID:     cur.ID,
			}); err != nil {
				return err
			}
		}
		updated, err := q.SetRoutingPolicyActive(ctx, walletdb.SetRoutingPolicyActiveParams{
			Active:    active,
			UpdatedBy: actor,
			ID:        cur.ID,
		})
		if err != nil {
			return err
		}
		if _, err := q.InsertRoutingPolicyVersion(ctx, walletdb.InsertRoutingPolicyVersionParams{
			PolicyID:     updated.ID,
			Version:      updated.Version,
			Scope:        updated.Scope,
			Strategy:     updated.Strategy,
			Config:       updated.Config,
			Active:       updated.Active,
			ChangedBy:    actor,
			ChangeReason: reason,
		}); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.Event{
			Actor:   actor,
			Action:  map[bool]string{true: "routing.policy.activate", false: "routing.policy.deactivate"}[active],
			Target:  updated.ID.String(),
			Details: map[string]any{"active": active, "version": updated.Version, "reason": reason},
		}); err != nil {
			return err
		}
		out = toPolicy(updated)
		return nil
	})
	return out, err
}

// ListActivePolicies returns active effective policies applicable to merchantID (+ global policies).
func (s *Store) ListActivePolicies(ctx context.Context, merchantID uuid.UUID) ([]Policy, error) {
	if s.pool == nil {
		return nil, nil
	}
	rows, err := s.q().ListActiveRoutingPolicies(ctx, merchantID)
	if err != nil {
		return nil, err
	}
	out := make([]Policy, 0, len(rows))
	for _, r := range rows {
		out = append(out, toPolicy(r))
	}
	return out, nil
}

// ListActiveFeeSchedules returns active configured processing fee schedules.
func (s *Store) ListActiveFeeSchedules(ctx context.Context) ([]FeeSchedule, error) {
	if s.pool == nil {
		return nil, nil
	}
	rows, err := s.q().ListActiveFeeSchedules(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]FeeSchedule, 0, len(rows))
	for _, r := range rows {
		var exp *time.Time
		if r.ExpiresAt.Valid {
			t := r.ExpiresAt.Time
			exp = &t
		}
		out = append(out, FeeSchedule{
			ID:            r.ID,
			ProviderCode:  r.ProviderCode,
			Currency:      r.Currency,
			PaymentMethod: r.PaymentMethod,
			PercentageBps: r.PercentageBps,
			FixedFee:      r.FixedFee,
			Version:       r.Version,
			Active:        r.Active,
			EffectiveAt:   r.EffectiveAt,
			ExpiresAt:     exp,
			CreatedBy:     r.CreatedBy,
		})
	}
	return out, nil
}

// FeeScheduleInput configures a verified or test provider fee rule.
type FeeScheduleInput struct {
	Currency      string     `json:"currency"`
	PaymentMethod string     `json:"payment_method"`
	PercentageBps int32      `json:"percentage_bps"`
	FixedFee      int64      `json:"fixed_fee"`
	EffectiveAt   *time.Time `json:"effective_at,omitempty"`
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
}

// SetFeeSchedule creates a new active versioned fee schedule and deactivates prior active schedules.
func (s *Store) SetFeeSchedule(ctx context.Context, providerCode, actor string, in FeeScheduleInput) (FeeSchedule, error) {
	var out FeeSchedule
	cur := strings.ToUpper(strings.TrimSpace(in.Currency))
	meth := strings.ToLower(strings.TrimSpace(in.PaymentMethod))
	eff := time.Now().UTC()
	if in.EffectiveAt != nil && !in.EffectiveAt.IsZero() {
		eff = in.EffectiveAt.UTC()
	}
	var expPg pgtype.Timestamptz
	var expPtr *time.Time
	if in.ExpiresAt != nil && !in.ExpiresAt.IsZero() {
		t := in.ExpiresAt.UTC()
		expPg = pgtype.Timestamptz{Time: t, Valid: true}
		expPtr = &t
	}
	err := s.inTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		pRow, err := q.GetProviderByCode(ctx, strings.ToLower(strings.TrimSpace(providerCode)))
		if errors.Is(err, pgx.ErrNoRows) {
			return provider.ErrProviderNotFound
		}
		if err != nil {
			return err
		}
		if err := q.DeactivateOldFeeSchedules(ctx, walletdb.DeactivateOldFeeSchedulesParams{
			ProviderID:    pRow.ID,
			Currency:      cur,
			PaymentMethod: meth,
		}); err != nil {
			return err
		}
		nextVer, err := q.GetNextFeeScheduleVersion(ctx, walletdb.GetNextFeeScheduleVersionParams{
			ProviderID:    pRow.ID,
			Currency:      cur,
			PaymentMethod: meth,
		})
		if err != nil {
			return err
		}
		row, err := q.CreateFeeSchedule(ctx, walletdb.CreateFeeScheduleParams{
			ProviderID:    pRow.ID,
			Currency:      cur,
			PaymentMethod: meth,
			PercentageBps: in.PercentageBps,
			FixedFee:      in.FixedFee,
			Version:       nextVer,
			Active:        true,
			EffectiveAt:   eff,
			ExpiresAt:     expPg,
			CreatedBy:     actor,
		})
		if err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.Event{
			Actor:   actor,
			Action:  "routing.fee_schedule.set",
			Target:  pRow.ProviderCode,
			Details: map[string]any{"currency": cur, "payment_method": meth, "percentage_bps": in.PercentageBps, "fixed_fee": in.FixedFee, "version": nextVer},
		}); err != nil {
			return err
		}
		out = FeeSchedule{
			ID:            row.ID,
			ProviderCode:  pRow.ProviderCode,
			Currency:      row.Currency,
			PaymentMethod: row.PaymentMethod,
			PercentageBps: row.PercentageBps,
			FixedFee:      row.FixedFee,
			Version:       row.Version,
			Active:        row.Active,
			EffectiveAt:   row.EffectiveAt,
			ExpiresAt:     expPtr,
			CreatedBy:     row.CreatedBy,
		}
		return nil
	})
	return out, err
}

func toPolicy(r walletdb.RoutingPolicy) Policy {
	var cfg PolicyConfig
	_ = json.Unmarshal(r.Config, &cfg)
	return Policy{
		ID:            r.ID,
		Name:          r.Name,
		Scope:         PolicyScope(r.Scope),
		MerchantID:    r.MerchantID,
		PaymentMethod: r.PaymentMethod,
		Currency:      r.Currency,
		Region:        r.Region,
		Strategy:      Strategy(r.Strategy),
		Config:        cfg,
		Version:       r.Version,
		Active:        r.Active,
		EffectiveAt:   r.EffectiveAt,
		CreatedBy:     r.CreatedBy,
		UpdatedBy:     r.UpdatedBy,
		CreatedAt:     r.CreatedAt,
		UpdatedAt:     r.UpdatedAt,
	}
}

func toDecisionFromDB(r walletdb.RoutingDecision) Decision {
	var el []EligibleRecord
	var inel []IneligibleRecord
	var sc []ProviderScoreBreakdown
	_ = json.Unmarshal(r.EligibleProviders, &el)
	_ = json.Unmarshal(r.IneligibleProviders, &inel)
	_ = json.Unmarshal(r.ProviderScores, &sc)
	var failover *int64
	if r.FailoverFromAttemptID.Valid {
		v := r.FailoverFromAttemptID.Int64
		failover = &v
	}
	return Decision{
		ID:                  r.ID,
		PaymentID:           r.PaymentID,
		MerchantID:          r.MerchantID,
		PolicyID:            r.PolicyID,
		PolicyVersion:       r.PolicyVersion,
		Strategy:            Strategy(r.Strategy),
		SelectedProvider:    r.SelectedProviderCode,
		SelectedAccountID:   r.SelectedAccountID,
		SelectionReason:     r.SelectionReason,
		Eligible:            el,
		Ineligible:          inel,
		Scores:              sc,
		MetricsSnapshot:     r.MetricsSnapshot,
		FailoverFromAttempt: failover,
		CorrelationID:       r.CorrelationID,
		CreatedAt:           r.CreatedAt,
	}
}

func derefUUID(id *uuid.UUID) uuid.UUID {
	if id == nil {
		return uuid.Nil
	}
	return *id
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

type circuitWire struct {
	FailureThreshold         int   `json:"failure_threshold"`
	FailureWindowMs          int64 `json:"failure_window_ms"`
	OpenDurationMs           int64 `json:"open_duration_ms"`
	HalfOpenMaxProbes        int   `json:"half_open_max_probes"`
	RecoverySuccessThreshold int   `json:"recovery_success_threshold"`
}

func circuitConfigWire(c CircuitConfig) circuitWire {
	return circuitWire{
		FailureThreshold:         c.FailureThreshold,
		FailureWindowMs:          c.FailureWindow.Milliseconds(),
		OpenDurationMs:           c.OpenDuration.Milliseconds(),
		HalfOpenMaxProbes:        c.HalfOpenMaxProbes,
		RecoverySuccessThreshold: c.RecoverySuccessThreshold,
	}
}

func circuitConfigFromWire(raw []byte) CircuitConfig {
	var w circuitWire
	if len(raw) == 0 || json.Unmarshal(raw, &w) != nil {
		return DefaultCircuitConfig()
	}
	return CircuitConfig{
		FailureThreshold:         w.FailureThreshold,
		FailureWindow:            time.Duration(w.FailureWindowMs) * time.Millisecond,
		OpenDuration:             time.Duration(w.OpenDurationMs) * time.Millisecond,
		HalfOpenMaxProbes:        w.HalfOpenMaxProbes,
		RecoverySuccessThreshold: w.RecoverySuccessThreshold,
	}.Normalize()
}
