package routing

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/platform/audit"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// ResolveProviderCode maps either a canonical provider_code ("sandbox") or a provider UUID
// to its lowercase canonical provider_code.
func (s *Service) ResolveProviderCode(ctx context.Context, idOrCode string) (string, error) {
	raw := strings.TrimSpace(idOrCode)
	if raw == "" {
		return "", provider.ErrProviderNotFound
	}
	if uid, err := uuid.Parse(raw); err == nil && uid != uuid.Nil && s.pool != nil {
		row, err := s.store.q().GetProviderByID(ctx, uid)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", provider.ErrProviderNotFound
		}
		if err != nil {
			return "", err
		}
		return strings.ToLower(row.ProviderCode), nil
	}
	code := strings.ToLower(raw)
	if _, ok := s.registry.Get(code); ok {
		return code, nil
	}
	if s.pool != nil {
		row, err := s.store.q().GetProviderByCode(ctx, code)
		if err == nil {
			return strings.ToLower(row.ProviderCode), nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
	}
	return "", provider.ErrProviderNotFound
}

// GetProviderDetail returns stored provider metadata, circuit status, events, and live metrics.
func (s *Service) GetProviderDetail(ctx context.Context, code string) (map[string]any, error) {
	summary, err := s.GetProviderSummary(ctx, code)
	if err != nil {
		return nil, err
	}
	var events []walletdb.CircuitBreakerEvent
	var snapshots []walletdb.ProviderHealthSnapshot
	if s.pool != nil {
		events, _ = s.store.q().ListCircuitBreakerEvents(ctx, walletdb.ListCircuitBreakerEventsParams{
			ProviderCode: code,
			PageSize:     20,
		})
		snapshots, _ = s.store.q().ListProviderHealthSnapshots(ctx, walletdb.ListProviderHealthSnapshotsParams{
			ProviderCode: code,
			Environment:  s.env,
		})
	}
	return map[string]any{
		"capabilities":  summary.Capabilities,
		"circuit":       summary.Circuit,
		"live_metrics":  summary.Metrics,
		"recent_events": events,
		"snapshots":     snapshots,
	}, nil
}

// UpsertMerchantAccountInput binds a merchant to a provider sub-account reference.
type UpsertMerchantAccountInput struct {
	MerchantID         uuid.UUID `json:"merchant_id"`
	ExternalAccountRef string    `json:"external_account_ref"`
	ConfigSecretRef    string    `json:"config_secret_ref,omitempty"`
	Status             string    `json:"status,omitempty"`
	WeightOverride     *int32    `json:"weight_override,omitempty"`
	PriorityOverride   *int32    `json:"priority_override,omitempty"`
}

// UpsertMerchantAccount registers/updates a merchant account mapping without exposing secrets.
func (s *Service) UpsertMerchantAccount(ctx context.Context, actor, providerCode string, in UpsertMerchantAccountInput) (provider.MerchantAccountConfig, error) {
	code := strings.ToLower(strings.TrimSpace(providerCode))
	if _, ok := s.registry.Get(code); !ok {
		return provider.MerchantAccountConfig{}, provider.ErrProviderNotFound
	}
	var v apperr.ValidationError
	if in.MerchantID == uuid.Nil {
		v.Add("merchant_id", "is required")
	}
	if strings.TrimSpace(in.ExternalAccountRef) == "" {
		v.Add("external_account_ref", "is required")
	}
	st := strings.ToLower(strings.TrimSpace(in.Status))
	if st == "" {
		st = "active"
	}
	if st != "active" && st != "disabled" && st != "suspended" {
		v.Add("status", "must be active, disabled, or suspended")
	}
	if err := v.Err(); err != nil {
		return provider.MerchantAccountConfig{}, err
	}

	var out provider.MerchantAccountConfig
	if s.pool != nil {
		err := s.store.inTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
			pRow, err := q.GetProviderByCode(ctx, code)
			if err != nil {
				return provider.ErrProviderNotFound
			}
			var wOv, pOv pgtype.Int4
			if in.WeightOverride != nil {
				wOv = pgtype.Int4{Int32: *in.WeightOverride, Valid: true}
			}
			if in.PriorityOverride != nil {
				pOv = pgtype.Int4{Int32: *in.PriorityOverride, Valid: true}
			}
			mid := in.MerchantID
			row, err := q.UpsertProviderAccount(ctx, walletdb.UpsertProviderAccountParams{
				ProviderID:         pRow.ID,
				MerchantID:         &mid,
				ExternalAccountRef: strings.TrimSpace(in.ExternalAccountRef),
				ConfigSecretRef:    strings.TrimSpace(in.ConfigSecretRef),
				Environment:        s.env,
				Status:             st,
				WeightOverride:     wOv,
				PriorityOverride:   pOv,
			})
			if err != nil {
				return err
			}
			if err := audit.Record(ctx, tx, audit.Event{
				Actor:   actor,
				Action:  "routing.provider_account.upsert",
				Target:  row.ID.String(),
				Details: map[string]any{"provider": code, "merchant_id": mid, "status": st},
			}); err != nil {
				return err
			}
			out = provider.MerchantAccountConfig{
				AccountID:          row.ID,
				ProviderCode:       code,
				MerchantID:         in.MerchantID,
				ExternalAccountRef: row.ExternalAccountRef,
				Status:             row.Status,
				Environment:        row.Environment,
			}
			return nil
		})
		if err != nil {
			return provider.MerchantAccountConfig{}, err
		}
	} else {
		out = provider.MerchantAccountConfig{
			AccountID:          uuid.New(),
			ProviderCode:       code,
			MerchantID:         in.MerchantID,
			ExternalAccountRef: strings.TrimSpace(in.ExternalAccountRef),
			Status:             st,
			Environment:        s.env,
		}
	}
	_ = s.registry.SetMerchantAccount(out)
	return out, nil
}

// GetProviderMetrics returns multi-window snapshots and live counters for a provider.
func (s *Service) GetProviderMetrics(ctx context.Context, code string) (map[string]any, error) {
	if _, err := s.registry.CapabilitiesFor(ctx, code); err != nil {
		return nil, err
	}
	live := map[string]ProviderMetricsSnapshot{
		"5m":  s.metrics.SnapshotFor(code, s.env, "5m"),
		"15m": s.metrics.SnapshotFor(code, s.env, "15m"),
		"1h":  s.metrics.SnapshotFor(code, s.env, "1h"),
	}
	var persisted []walletdb.ProviderHealthSnapshot
	if s.pool != nil {
		persisted, _ = s.store.q().ListProviderHealthSnapshots(ctx, walletdb.ListProviderHealthSnapshotsParams{
			ProviderCode: code,
			Environment:  s.env,
		})
	}
	return map[string]any{
		"provider_code": code,
		"environment":   s.env,
		"live_windows":  live,
		"db_snapshots":  persisted,
	}, nil
}

// ListProviderAttempts lists recorded attempts for providerCode.
func (s *Service) ListProviderAttempts(ctx context.Context, code, status string, from, to *time.Time, limit int) ([]walletdb.ProviderAttempt, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if _, err := s.registry.CapabilitiesFor(ctx, code); err != nil {
		return nil, err
	}
	if s.pool == nil {
		return nil, nil
	}
	var fromT, toT time.Time
	var hasFrom, hasTo bool
	if from != nil {
		fromT = from.UTC()
		hasFrom = true
	}
	if to != nil {
		toT = to.UTC()
		hasTo = true
	}
	return s.store.q().ListProviderAttemptsByProvider(ctx, walletdb.ListProviderAttemptsByProviderParams{
		Provider: code,
		Status:   strings.TrimSpace(status),
		HasFrom:  hasFrom,
		FromTime: fromT,
		HasTo:    hasTo,
		ToTime:   toT,
		PageSize: int32(limit),
	})
}

// ListPolicies returns routing policies respecting caller authorization.
func (s *Service) ListPolicies(ctx context.Context, callerID uuid.UUID, canViewAll bool, scope string, activeOnly bool, filterMerchant *uuid.UUID, limit int) ([]Policy, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	if s.pool == nil {
		return nil, nil
	}
	var mid uuid.UUID
	var hasMerchant bool
	if !canViewAll {
		if filterMerchant != nil && *filterMerchant != callerID {
			return nil, ErrUnauthorizedScope
		}
		hasMerchant = true
		mid = callerID
	} else if filterMerchant != nil && *filterMerchant != uuid.Nil {
		hasMerchant = true
		mid = *filterMerchant
	}
	rows, err := s.store.q().ListRoutingPolicies(ctx, walletdb.ListRoutingPoliciesParams{
		HasMerchant: hasMerchant,
		MerchantID:  mid,
		Scope:       strings.TrimSpace(scope),
		ActiveOnly:  activeOnly,
		PageSize:    int32(limit),
	})
	if err != nil {
		return nil, err
	}
	out := make([]Policy, 0, len(rows))
	for _, r := range rows {
		out = append(out, toPolicy(r))
	}
	return out, nil
}

// GetPolicy fetches a policy with tenant isolation.
func (s *Service) GetPolicy(ctx context.Context, callerID uuid.UUID, canViewAll bool, policyID uuid.UUID) (Policy, error) {
	if s.pool == nil {
		return Policy{}, ErrPolicyNotFound
	}
	row, err := s.store.q().GetRoutingPolicyByID(ctx, policyID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Policy{}, ErrPolicyNotFound
	}
	if err != nil {
		return Policy{}, err
	}
	if !canViewAll && (row.MerchantID == nil || *row.MerchantID != callerID) {
		return Policy{}, ErrPolicyNotFound
	}
	return toPolicy(row), nil
}

// ListPolicyVersions returns immutable policy version history after checking visibility.
func (s *Service) ListPolicyVersions(ctx context.Context, callerID uuid.UUID, canViewAll bool, policyID uuid.UUID) ([]PolicyVersion, error) {
	if _, err := s.GetPolicy(ctx, callerID, canViewAll, policyID); err != nil {
		return nil, err
	}
	rows, err := s.store.q().ListRoutingPolicyVersions(ctx, policyID)
	if err != nil {
		return nil, err
	}
	out := make([]PolicyVersion, 0, len(rows))
	for _, r := range rows {
		var cfg PolicyConfig
		_ = json.Unmarshal(r.Config, &cfg)
		out = append(out, PolicyVersion{
			ID:           r.ID,
			PolicyID:     r.PolicyID,
			Version:      r.Version,
			Scope:        PolicyScope(r.Scope),
			Strategy:     Strategy(r.Strategy),
			Config:       cfg,
			Active:       r.Active,
			ChangedBy:    r.ChangedBy,
			ChangeReason: r.ChangeReason,
			CreatedAt:    r.CreatedAt,
		})
	}
	return out, nil
}

// DecisionsFilter filters paginated routing decision queries.
type DecisionsFilter struct {
	MerchantID   *uuid.UUID
	ProviderCode string
	Strategy     string
	From         *time.Time
	To           *time.Time
	Cursor       string
	Limit        int
}

// DecisionsPage holds paginated immutable routing decisions.
type DecisionsPage struct {
	Decisions  []Decision `json:"decisions"`
	NextCursor string     `json:"next_cursor,omitempty"`
}

// ListDecisions queries audit routing decisions enforcing tenant isolation.
func (s *Service) ListDecisions(ctx context.Context, callerID uuid.UUID, canViewAll bool, f DecisionsFilter) (DecisionsPage, error) {
	if s.pool == nil {
		return DecisionsPage{Decisions: []Decision{}}, nil
	}
	limit := f.Limit
	if limit <= 0 || limit > 100 {
		limit = 25
	}
	hasCursor, cAt, cID, err := decodeRoutingCursor(f.Cursor)
	if err != nil {
		var v apperr.ValidationError
		v.Add("cursor", "invalid cursor")
		return DecisionsPage{}, v.Err()
	}
	var hasMerchant bool
	var mid uuid.UUID
	if !canViewAll {
		if f.MerchantID != nil && *f.MerchantID != callerID {
			return DecisionsPage{}, ErrUnauthorizedScope
		}
		hasMerchant = true
		mid = callerID
	} else if f.MerchantID != nil && *f.MerchantID != uuid.Nil {
		hasMerchant = true
		mid = *f.MerchantID
	}
	var hasFrom, hasTo bool
	var fromT, toT time.Time
	if f.From != nil {
		hasFrom = true
		fromT = f.From.UTC()
	}
	if f.To != nil {
		hasTo = true
		toT = f.To.UTC()
	}
	rows, err := s.store.q().ListRoutingDecisions(ctx, walletdb.ListRoutingDecisionsParams{
		HasMerchant:     hasMerchant,
		MerchantID:      mid,
		ProviderCode:    strings.ToLower(strings.TrimSpace(f.ProviderCode)),
		Strategy:        strings.ToLower(strings.TrimSpace(f.Strategy)),
		HasFrom:         hasFrom,
		FromTime:        fromT,
		HasTo:           hasTo,
		ToTime:          toT,
		HasCursor:       hasCursor,
		CursorCreatedAt: cAt,
		CursorID:        cID,
		PageSize:        int32(limit + 1),
	})
	if err != nil {
		return DecisionsPage{}, err
	}
	var next string
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		next = encodeRoutingCursor(last.CreatedAt, last.ID)
	}
	out := make([]Decision, 0, len(rows))
	for _, r := range rows {
		out = append(out, toDecisionFromDB(r))
	}
	return DecisionsPage{Decisions: out, NextCursor: next}, nil
}

// GetDecision fetches a single immutable routing decision enforcing tenant isolation.
func (s *Service) GetDecision(ctx context.Context, callerID uuid.UUID, canViewAll bool, decisionID uuid.UUID) (Decision, error) {
	if s.pool == nil {
		return Decision{}, ErrDecisionNotFound
	}
	row, err := s.store.q().GetRoutingDecisionByID(ctx, decisionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Decision{}, ErrDecisionNotFound
	}
	if err != nil {
		return Decision{}, err
	}
	if !canViewAll && row.MerchantID != callerID {
		return Decision{}, ErrDecisionNotFound
	}
	return toDecisionFromDB(row), nil
}

// GetPaymentRouting inspects routing decisions + provider attempts for a payment ID.
func (s *Service) GetPaymentRouting(ctx context.Context, callerID uuid.UUID, canViewAll bool, paymentID uuid.UUID) (map[string]any, error) {
	if s.pool == nil {
		return nil, apperr.ErrNotFound
	}
	pRow, err := s.store.q().GetPaymentByID(ctx, paymentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("payment %w", apperr.ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	if !canViewAll && pRow.MerchantID != callerID && (pRow.CustomerID == nil || *pRow.CustomerID != callerID) {
		return nil, fmt.Errorf("payment %w", apperr.ErrNotFound)
	}
	decs, err := s.store.q().ListRoutingDecisionsByPayment(ctx, paymentID)
	if err != nil {
		return nil, err
	}
	attempts, err := s.store.q().ListProviderAttempts(ctx, paymentID)
	if err != nil {
		return nil, err
	}
	outDecs := make([]Decision, 0, len(decs))
	for _, d := range decs {
		outDecs = append(outDecs, toDecisionFromDB(d))
	}
	return map[string]any{
		"payment_id":        pRow.ID,
		"merchant_id":       pRow.MerchantID,
		"payment_method":    pRow.PaymentMethod,
		"selected_provider": pRow.Provider,
		"status":            pRow.Status,
		"decisions":         outDecs,
		"attempts":          attempts,
	}, nil
}

// DistributionRow compares actual routed share against optional configured policy weight.
type DistributionRow struct {
	Strategy         string  `json:"strategy,omitempty"`
	ProviderCode     string  `json:"provider_code"`
	DecisionCount    int64   `json:"decision_count"`
	ActualSharePct   float64 `json:"actual_share_pct"`
	ConfiguredWeight *int    `json:"configured_weight,omitempty"`
}

// GetRoutingAnalytics returns aggregated routing decision distribution, failover counts,
// and live provider circuit summary for dashboard reporting.
func (s *Service) GetRoutingAnalytics(ctx context.Context, callerID uuid.UUID, canViewAll bool, filterMerchant *uuid.UUID, from, to *time.Time) (map[string]any, error) {
	if !canViewAll && filterMerchant != nil && *filterMerchant != callerID {
		return nil, ErrUnauthorizedScope
	}
	var hasMerchant bool
	var mid uuid.UUID
	if !canViewAll {
		hasMerchant = true
		mid = callerID
	} else if filterMerchant != nil && *filterMerchant != uuid.Nil {
		hasMerchant = true
		mid = *filterMerchant
	}
	var hasFrom, hasTo bool
	var fromT, toT time.Time
	if from != nil {
		hasFrom = true
		fromT = from.UTC()
	}
	if to != nil {
		hasTo = true
		toT = to.UTC()
	}
	if s.pool == nil {
		return map[string]any{
			"total_decisions":       0,
			"failover_decisions":    0,
			"no_provider_decisions": 0,
			"distribution":          []DistributionRow{},
		}, nil
	}
	summary, err := s.store.q().GetRoutingDecisionSummary(ctx, walletdb.GetRoutingDecisionSummaryParams{
		HasMerchant: hasMerchant, MerchantID: mid, HasFrom: hasFrom, FromTime: fromT, HasTo: hasTo, ToTime: toT,
	})
	if err != nil {
		return nil, err
	}
	rows, err := s.store.q().GetRoutingDistributionAnalytics(ctx, walletdb.GetRoutingDistributionAnalyticsParams{
		HasMerchant: hasMerchant, MerchantID: mid, HasFrom: hasFrom, FromTime: fromT, HasTo: hasTo, ToTime: toT,
	})
	if err != nil {
		return nil, err
	}
	dist := make([]DistributionRow, 0, len(rows))
	for _, r := range rows {
		pct := 0.0
		if summary.TotalDecisions > 0 {
			pct = round4(100.0 * float64(r.DecisionCount) / float64(summary.TotalDecisions))
		}
		dist = append(dist, DistributionRow{
			Strategy:       r.Strategy,
			ProviderCode:   r.SelectedProviderCode,
			DecisionCount:  r.DecisionCount,
			ActualSharePct: pct,
		})
	}
	providers, _ := s.ListProviderSummaries(ctx)
	return map[string]any{
		"total_decisions":       summary.TotalDecisions,
		"failover_decisions":    summary.FailoverDecisions,
		"no_provider_decisions": summary.NoProviderDecisions,
		"distribution":          dist,
		"providers":             providers,
	}, nil
}

// GetPolicyDistribution reports actual routed traffic share vs configured weights for policyID.
func (s *Service) GetPolicyDistribution(ctx context.Context, callerID uuid.UUID, canViewAll bool, policyID uuid.UUID, from, to *time.Time) (map[string]any, error) {
	pol, err := s.GetPolicy(ctx, callerID, canViewAll, policyID)
	if err != nil {
		return nil, err
	}
	var hasFrom, hasTo bool
	var fromT, toT time.Time
	if from != nil {
		hasFrom = true
		fromT = from.UTC()
	}
	if to != nil {
		hasTo = true
		toT = to.UTC()
	}
	rows, err := s.store.q().GetRoutingPolicyDistribution(ctx, walletdb.GetRoutingPolicyDistributionParams{
		PolicyID: pol.ID, HasFrom: hasFrom, FromTime: fromT, HasTo: hasTo, ToTime: toT,
	})
	if err != nil {
		return nil, err
	}
	var total int64
	for _, r := range rows {
		total += r.DecisionCount
	}
	dist := make([]DistributionRow, 0, len(rows))
	for _, r := range rows {
		pct := 0.0
		if total > 0 {
			pct = round4(100.0 * float64(r.DecisionCount) / float64(total))
		}
		var cfgWeight *int
		if w, ok := pol.Config.ProviderWeights[strings.ToLower(r.SelectedProviderCode)]; ok {
			cp := w
			cfgWeight = &cp
		}
		dist = append(dist, DistributionRow{
			ProviderCode:     r.SelectedProviderCode,
			DecisionCount:    r.DecisionCount,
			ActualSharePct:   pct,
			ConfiguredWeight: cfgWeight,
		})
	}
	return map[string]any{
		"policy":          pol,
		"total_decisions": total,
		"distribution":    dist,
	}, nil
}

func encodeRoutingCursor(t time.Time, id uuid.UUID) string {
	return base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%d:%s", t.UTC().UnixNano(), id.String())))
}

func decodeRoutingCursor(cur string) (bool, time.Time, uuid.UUID, error) {
	if strings.TrimSpace(cur) == "" {
		return false, time.Time{}, uuid.Nil, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cur)
	if err != nil {
		return false, time.Time{}, uuid.Nil, err
	}
	parts := strings.SplitN(string(raw), ":", 2)
	if len(parts) != 2 {
		return false, time.Time{}, uuid.Nil, fmt.Errorf("bad cursor")
	}
	var ns int64
	if _, err := fmt.Sscan(parts[0], &ns); err != nil {
		return false, time.Time{}, uuid.Nil, err
	}
	id, err := uuid.Parse(parts[1])
	if err != nil {
		return false, time.Time{}, uuid.Nil, err
	}
	return true, time.Unix(0, ns).UTC(), id, nil
}
