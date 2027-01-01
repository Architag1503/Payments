package intelligence

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/wallet"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type (
	BudgetProfileDTO = walletdb.BudgetProfile
	BudgetPeriodDTO  = walletdb.BudgetPeriod
	BudgetAlertDTO   = walletdb.BudgetAlertHistory
)

// CreateBudgetRequest configures a spending budget profile in integer minor units.
type CreateBudgetRequest struct {
	TenantID             string     `json:"tenant_id,omitempty"`
	Name                 string     `json:"name"`
	CategoryID           string     `json:"category_id,omitempty"`
	TargetMerchantID     string     `json:"target_merchant_id,omitempty"`
	Currency             string     `json:"currency"`
	LimitAmountMinor     int64      `json:"limit_amount_minor"`
	PeriodType           string     `json:"period_type"` // weekly, monthly, custom
	CustomStartAt        *time.Time `json:"custom_start_at,omitempty"`
	CustomEndAt          *time.Time `json:"custom_end_at,omitempty"`
	Timezone             string     `json:"timezone,omitempty"`
	AlertThresholdsPct   []int32    `json:"alert_thresholds_pct,omitempty"`
	IncludeRefundsOffset *bool      `json:"include_refunds_offset,omitempty"`
}

// UpdateBudgetRequest updates forward budget settings cleanly without rewriting historical periods.
type UpdateBudgetRequest struct {
	TenantID             string  `json:"tenant_id,omitempty"`
	Name                 *string `json:"name,omitempty"`
	LimitAmountMinor     *int64  `json:"limit_amount_minor,omitempty"`
	Timezone             *string `json:"timezone,omitempty"`
	AlertThresholdsPct   []int32 `json:"alert_thresholds_pct,omitempty"`
	IncludeRefundsOffset *bool   `json:"include_refunds_offset,omitempty"`
}

// BudgetProgress presents current utilization, net spending, refund offsets, and projection.
type BudgetProgress struct {
	BudgetID               uuid.UUID        `json:"budget_id"`
	PeriodID               uuid.UUID        `json:"period_id"`
	Status                 string           `json:"status"`
	Name                   string           `json:"name"`
	Currency               string           `json:"currency"`
	Timezone               string           `json:"timezone"`
	PeriodStart            time.Time        `json:"period_start"`
	PeriodEnd              time.Time        `json:"period_end"`
	LimitAmountMinor       int64            `json:"limit_amount_minor"`
	SpentMinor             int64            `json:"spent_minor"`
	RefundedMinor          int64            `json:"refunded_minor"`
	NetSpentMinor          int64            `json:"net_spent_minor"`
	RemainingMinor         int64            `json:"remaining_minor"`
	OverBudgetMinor        int64            `json:"over_budget_minor"`
	UtilizationPct         float64          `json:"utilization_pct"`
	UtilizationBps         int64            `json:"utilization_bps"`
	ProjectedSpendingMinor *int64           `json:"projected_spending_minor,omitempty"`
	IncludeRefundsOffset   bool             `json:"include_refunds_offset"`
	AlertsTriggered        []BudgetAlertDTO `json:"alerts_triggered"`
}

// CreateBudget creates a versioned budget profile, materializes its current period snapshot,
// and evaluates initial eligible spending.
func (s *Service) CreateBudget(ctx context.Context, actor Actor, idempotencyKey string, req CreateBudgetRequest) (BudgetProfileDTO, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, req.TenantID, PermBudgetManage)
	if err != nil {
		return BudgetProfileDTO{}, err
	}
	if err := ValidateNoSensitiveData(req.Name); err != nil {
		return BudgetProfileDTO{}, err
	}

	var v apperr.ValidationError
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 120 {
		v.Add("name", "must be between 1 and 120 characters")
	}
	cur, cErr := normalizeCurrency(req.Currency)
	if cErr != nil || cur == "" {
		v.Add("currency", "must be a supported 3-letter currency code")
	}
	if req.LimitAmountMinor <= 0 {
		v.Add("limit_amount_minor", "must be greater than zero")
	}
	pType := strings.ToLower(strings.TrimSpace(req.PeriodType))
	if pType != "weekly" && pType != "monthly" && pType != "custom" {
		v.Add("period_type", "must be weekly, monthly, or custom")
	}
	if pType == "custom" {
		if req.CustomStartAt == nil || req.CustomEndAt == nil || !req.CustomEndAt.After(*req.CustomStartAt) {
			v.Add("custom_period", "custom_start_at and custom_end_at are required with end > start")
		}
	}
	_, tzName, tzErr := ValidateTimezone(req.Timezone)
	if tzErr != nil {
		v.Add("timezone", tzErr.Error())
	}
	var catID *uuid.UUID
	if strings.TrimSpace(req.CategoryID) != "" {
		id, err := uuid.Parse(strings.TrimSpace(req.CategoryID))
		if err != nil {
			v.Add("category_id", "must be a valid UUID")
		} else {
			catID = &id
		}
	}
	var targetMerchID *uuid.UUID
	if strings.TrimSpace(req.TargetMerchantID) != "" {
		id, err := uuid.Parse(strings.TrimSpace(req.TargetMerchantID))
		if err != nil {
			v.Add("target_merchant_id", "must be a valid UUID")
		} else {
			targetMerchID = &id
		}
	}
	thresholds, thErr := normalizeAlertThresholds(req.AlertThresholdsPct)
	if thErr != nil {
		v.Add("alert_thresholds_pct", thErr.Error())
	}
	if err := v.Err(); err != nil {
		return BudgetProfileDTO{}, err
	}

	includeRefunds := true
	if req.IncludeRefundsOffset != nil {
		includeRefunds = *req.IncludeRefundsOffset
	}

	var out BudgetProfileDTO
	err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		if catID != nil {
			if _, cErr := q.GetCategoryByID(ctx, walletdb.GetCategoryByIDParams{ID: *catID, TenantID: &tenantID}); cErr != nil {
				if errors.Is(cErr, pgx.ErrNoRows) {
					return ErrCategoryNotFound
				}
				return cErr
			}
		}
		row, err := q.CreateBudgetProfile(ctx, walletdb.CreateBudgetProfileParams{
			TenantID:             tenantID,
			OwnerUserID:          actor.UserID,
			Name:                 name,
			CategoryID:           catID,
			TargetMerchantID:     targetMerchID,
			Currency:             cur,
			LimitAmountMinor:     req.LimitAmountMinor,
			PeriodType:           pType,
			CustomStartAt:        pgTS(req.CustomStartAt),
			CustomEndAt:          pgTS(req.CustomEndAt),
			Timezone:             tzName,
			AlertThresholdsPct:   thresholds,
			IncludeRefundsOffset: includeRefunds,
			IdempotencyKey:       strings.TrimSpace(idempotencyKey),
		})
		if err != nil {
			return err
		}
		if err := s.evaluateSingleBudgetTx(ctx, tx, q, row, time.Now().UTC()); err != nil {
			return err
		}
		out = row
		return nil
	})
	return out, err
}

// GetBudget returns a tenant-scoped budget profile.
func (s *Service) GetBudget(ctx context.Context, actor Actor, tenantIDRaw string, budgetID uuid.UUID) (BudgetProfileDTO, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, tenantIDRaw, PermBudgetRead)
	if err != nil {
		return BudgetProfileDTO{}, err
	}
	row, err := walletdb.New(s.store.Reports()).GetBudgetProfile(ctx, walletdb.GetBudgetProfileParams{
		ID: budgetID, TenantID: tenantID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return BudgetProfileDTO{}, ErrBudgetNotFound
	}
	return row, err
}

// ListBudgets lists tenant budgets filtered optionally by status and currency.
func (s *Service) ListBudgets(ctx context.Context, actor Actor, tenantIDRaw, status, currency string, limit, offset int32) ([]BudgetProfileDTO, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, tenantIDRaw, PermBudgetRead)
	if err != nil {
		return nil, err
	}
	cur, err := normalizeCurrency(currency)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > MaxPageLimit {
		limit = DefaultPageLimit
	}
	if offset < 0 {
		offset = 0
	}
	return walletdb.New(s.store.Reports()).ListBudgetProfiles(ctx, walletdb.ListBudgetProfilesParams{
		TenantID:   tenantID,
		Status:     strings.ToUpper(strings.TrimSpace(status)),
		Currency:   cur,
		PageSize:   limit,
		PageOffset: offset,
	})
}

// UpdateBudget modifies forward-looking profile fields and preserves past budget_periods untouched.
func (s *Service) UpdateBudget(ctx context.Context, actor Actor, budgetID uuid.UUID, req UpdateBudgetRequest) (BudgetProfileDTO, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, req.TenantID, PermBudgetManage)
	if err != nil {
		return BudgetProfileDTO{}, err
	}
	var v apperr.ValidationError
	var nameVal, tzVal string
	if req.Name != nil {
		nameVal = strings.TrimSpace(*req.Name)
		if nameVal == "" || len(nameVal) > 120 {
			v.Add("name", "must be between 1 and 120 characters")
		}
		if err := ValidateNoSensitiveData(nameVal); err != nil {
			return BudgetProfileDTO{}, err
		}
	}
	if req.LimitAmountMinor != nil && *req.LimitAmountMinor <= 0 {
		v.Add("limit_amount_minor", "must be greater than zero")
	}
	if req.Timezone != nil {
		if _, cleanTZ, err := ValidateTimezone(*req.Timezone); err != nil {
			v.Add("timezone", err.Error())
		} else {
			tzVal = cleanTZ
		}
	}
	var thresholds []int32
	if len(req.AlertThresholdsPct) > 0 {
		var thErr error
		thresholds, thErr = normalizeAlertThresholds(req.AlertThresholdsPct)
		if thErr != nil {
			v.Add("alert_thresholds_pct", thErr.Error())
		}
	}
	if err := v.Err(); err != nil {
		return BudgetProfileDTO{}, err
	}

	var out BudgetProfileDTO
	err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		cur, err := q.LockBudgetProfile(ctx, walletdb.LockBudgetProfileParams{ID: budgetID, TenantID: tenantID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrBudgetNotFound
		}
		if err != nil {
			return err
		}
		if cur.Status == "ARCHIVED" {
			return fmt.Errorf("%w: archived budgets cannot be modified", ErrConflict)
		}
		row, err := q.UpdateBudgetProfile(ctx, walletdb.UpdateBudgetProfileParams{
			Name:                 nameVal,
			LimitAmountMinor:     pgInt8(req.LimitAmountMinor),
			AlertThresholdsPct:   thresholds,
			IncludeRefundsOffset: pgBool(req.IncludeRefundsOffset),
			Timezone:             tzVal,
			ID:                   budgetID,
			TenantID:             tenantID,
		})
		if err != nil {
			return err
		}
		// Only evaluate the active current window if status is ACTIVE; closed past periods remain historical snapshots.
		if row.Status == "ACTIVE" {
			_ = s.evaluateSingleBudgetTx(ctx, tx, q, row, time.Now().UTC())
		}
		out = row
		return nil
	})
	return out, err
}

// SetBudgetStatus pauses, resumes, or archives a budget profile.
func (s *Service) SetBudgetStatus(ctx context.Context, actor Actor, tenantIDRaw string, budgetID uuid.UUID, nextStatus string) (BudgetProfileDTO, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, tenantIDRaw, PermBudgetManage)
	if err != nil {
		return BudgetProfileDTO{}, err
	}
	var out BudgetProfileDTO
	err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		cur, err := q.LockBudgetProfile(ctx, walletdb.LockBudgetProfileParams{ID: budgetID, TenantID: tenantID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrBudgetNotFound
		}
		if err != nil {
			return err
		}
		if cur.Status == "ARCHIVED" {
			return fmt.Errorf("%w: archived budget cannot transition to %s", ErrConflict, nextStatus)
		}
		if nextStatus == "PAUSED" && cur.Status != "ACTIVE" {
			return fmt.Errorf("%w: only ACTIVE budgets can be paused", ErrConflict)
		}
		if nextStatus == "ACTIVE" && cur.Status != "PAUSED" {
			return fmt.Errorf("%w: only PAUSED budgets can be resumed", ErrConflict)
		}
		row, err := q.SetBudgetProfileStatus(ctx, walletdb.SetBudgetProfileStatusParams{
			Status: nextStatus, ID: budgetID, TenantID: tenantID,
		})
		if err != nil {
			return err
		}
		out = row
		return nil
	})
	return out, err
}

// GetBudgetProgress refreshes/computes current budget utilization, remaining budget, and projected spending.
func (s *Service) GetBudgetProgress(ctx context.Context, actor Actor, tenantIDRaw string, budgetID uuid.UUID, asOf *time.Time) (BudgetProgress, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, tenantIDRaw, PermBudgetRead)
	if err != nil {
		return BudgetProgress{}, err
	}
	at := time.Now().UTC()
	if asOf != nil {
		at = asOf.UTC()
	}

	var prog BudgetProgress
	err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		b, err := q.GetBudgetProfile(ctx, walletdb.GetBudgetProfileParams{ID: budgetID, TenantID: tenantID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrBudgetNotFound
		}
		if err != nil {
			return err
		}
		winStart, winEnd, err := resolveBudgetPeriodWindow(b, at)
		if err != nil {
			return err
		}
		agg, err := q.SumEligibleBudgetSpending(ctx, walletdb.SumEligibleBudgetSpendingParams{
			TenantID:         b.TenantID,
			Currency:         b.Currency,
			FromAt:           winStart,
			ToAt:             winEnd,
			CategoryID:       b.CategoryID,
			TargetMerchantID: b.TargetMerchantID,
		})
		if err != nil {
			return err
		}
		netSpent := agg.SpentMinor
		if b.IncludeRefundsOffset {
			netSpent -= agg.RefundedMinor
		}
		pStatus := "OPEN"
		if b.Status == "PAUSED" {
			pStatus = "PAUSED"
		} else if !at.Before(winEnd) {
			pStatus = "CLOSED"
		}

		// Preserve historical limit if period snapshot already exists (when profile limit changed mid-period, or use snapshot if present).
		var existingPeriod BudgetPeriodDTO
		limitForPeriod := b.LimitAmountMinor
		if err := tx.QueryRow(ctx, `
			SELECT id, limit_amount_minor FROM budget_periods
			WHERE budget_id = $1 AND period_start = $2 AND period_end = $3`,
			b.ID, winStart, winEnd,
		).Scan(&existingPeriod.ID, &existingPeriod.LimitAmountMinor); err == nil && pStatus == "CLOSED" {
			limitForPeriod = existingPeriod.LimitAmountMinor
		}

		per, err := q.UpsertBudgetPeriodSnapshot(ctx, walletdb.UpsertBudgetPeriodSnapshotParams{
			BudgetID:             b.ID,
			TenantID:             b.TenantID,
			ProfileVersion:       b.Version,
			PeriodStart:          winStart,
			PeriodEnd:            winEnd,
			LimitAmountMinor:     limitForPeriod,
			Currency:             b.Currency,
			CategoryID:           b.CategoryID,
			TargetMerchantID:     b.TargetMerchantID,
			IncludeRefundsOffset: b.IncludeRefundsOffset,
			SpentMinor:           agg.SpentMinor,
			RefundedMinor:        agg.RefundedMinor,
			NetSpentMinor:        netSpent,
			Status:               pStatus,
		})
		if err != nil {
			return err
		}
		alerts, err := q.ListBudgetAlerts(ctx, walletdb.ListBudgetAlertsParams{
			BudgetID: b.ID, TenantID: b.TenantID, PageSize: 50,
		})
		if err != nil {
			return err
		}

		remaining := per.LimitAmountMinor - netSpent
		var over int64
		if remaining < 0 {
			over = -remaining
			remaining = 0
		}
		utilBps := int64(0)
		if netSpent > 0 && per.LimitAmountMinor > 0 {
			utilBps = (netSpent * 10000) / per.LimitAmountMinor
		}
		utilPct := math.Round(float64(utilBps)) / 100.0

		var projected *int64
		if at.After(winStart) && at.Before(winEnd) && netSpent > 0 {
			elapsed := at.Sub(winStart).Seconds()
			total := winEnd.Sub(winStart).Seconds()
			if elapsed >= 3600 && total > elapsed {
				p := int64(math.Round(float64(netSpent) * (total / elapsed)))
				projected = &p
			}
		}

		prog = BudgetProgress{
			BudgetID:               b.ID,
			PeriodID:               per.ID,
			Status:                 b.Status,
			Name:                   b.Name,
			Currency:               b.Currency,
			Timezone:               b.Timezone,
			PeriodStart:            winStart,
			PeriodEnd:              winEnd,
			LimitAmountMinor:       per.LimitAmountMinor,
			SpentMinor:             agg.SpentMinor,
			RefundedMinor:          agg.RefundedMinor,
			NetSpentMinor:          netSpent,
			RemainingMinor:         remaining,
			OverBudgetMinor:        over,
			UtilizationPct:         utilPct,
			UtilizationBps:         utilBps,
			ProjectedSpendingMinor: projected,
			IncludeRefundsOffset:   b.IncludeRefundsOffset,
			AlertsTriggered:        alerts,
		}
		return nil
	})
	return prog, err
}

// ListBudgetHistory returns historical immutable budget periods for a budget.
func (s *Service) ListBudgetHistory(ctx context.Context, actor Actor, tenantIDRaw string, budgetID uuid.UUID, limit int32) ([]BudgetPeriodDTO, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, tenantIDRaw, PermBudgetRead)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > MaxPageLimit {
		limit = DefaultPageLimit
	}
	return walletdb.New(s.store.Reports()).ListBudgetPeriods(ctx, walletdb.ListBudgetPeriodsParams{
		BudgetID: budgetID, TenantID: tenantID, PageSize: limit,
	})
}

func (s *Service) evaluateTenantBudgetsTx(ctx context.Context, tx pgx.Tx, q *walletdb.Queries, tenantID uuid.UUID, currency string, at time.Time) error {
	budgets, err := q.ListActiveBudgetsByTenantCurrency(ctx, walletdb.ListActiveBudgetsByTenantCurrencyParams{
		TenantID: tenantID, Currency: currency,
	})
	if err != nil {
		return err
	}
	for _, b := range budgets {
		if err := s.evaluateSingleBudgetTx(ctx, tx, q, b, at); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) evaluateSingleBudgetTx(ctx context.Context, _ pgx.Tx, q *walletdb.Queries, b BudgetProfileDTO, at time.Time) error {
	if b.Status != "ACTIVE" {
		return nil
	}
	winStart, winEnd, err := resolveBudgetPeriodWindow(b, at)
	if err != nil {
		return nil
	}
	if at.Before(winStart) || !at.Before(winEnd) {
		return nil
	}
	agg, err := q.SumEligibleBudgetSpending(ctx, walletdb.SumEligibleBudgetSpendingParams{
		TenantID:         b.TenantID,
		Currency:         b.Currency,
		FromAt:           winStart,
		ToAt:             winEnd,
		CategoryID:       b.CategoryID,
		TargetMerchantID: b.TargetMerchantID,
	})
	if err != nil {
		return err
	}
	netSpent := agg.SpentMinor
	if b.IncludeRefundsOffset {
		netSpent -= agg.RefundedMinor
	}

	per, err := q.UpsertBudgetPeriodSnapshot(ctx, walletdb.UpsertBudgetPeriodSnapshotParams{
		BudgetID:             b.ID,
		TenantID:             b.TenantID,
		ProfileVersion:       b.Version,
		PeriodStart:          winStart,
		PeriodEnd:            winEnd,
		LimitAmountMinor:     b.LimitAmountMinor,
		Currency:             b.Currency,
		CategoryID:           b.CategoryID,
		TargetMerchantID:     b.TargetMerchantID,
		IncludeRefundsOffset: b.IncludeRefundsOffset,
		SpentMinor:           agg.SpentMinor,
		RefundedMinor:        agg.RefundedMinor,
		NetSpentMinor:        netSpent,
		Status:               "OPEN",
	})
	if err != nil {
		return err
	}
	if netSpent <= 0 || per.LimitAmountMinor <= 0 {
		return nil
	}
	utilBps := (netSpent * 10000) / per.LimitAmountMinor

	thresholds := slices.Clone(b.AlertThresholdsPct)
	if netSpent > per.LimitAmountMinor && !slices.Contains(thresholds, OverBudgetAlertPct) {
		thresholds = append(thresholds, OverBudgetAlertPct)
	}
	for _, th := range thresholds {
		if th <= 0 {
			continue
		}
		targetBps := int64(th) * 100
		if th == OverBudgetAlertPct {
			if netSpent <= per.LimitAmountMinor {
				continue
			}
		} else if utilBps < targetBps {
			continue
		}

		evID := uuid.New()
		insertedAlerts, err := q.TryInsertBudgetAlert(ctx, walletdb.TryInsertBudgetAlertParams{
			BudgetID:         b.ID,
			BudgetPeriodID:   per.ID,
			TenantID:         b.TenantID,
			ThresholdPct:     th,
			UtilizationBps:   utilBps,
			SpentMinor:       netSpent,
			LimitAmountMinor: per.LimitAmountMinor,
			Currency:         b.Currency,
			OutboxEventID:    &evID,
			DeliveryStatus:   "QUEUED",
		})
		if err != nil {
			return err
		}
		if len(insertedAlerts) == 0 {
			continue // duplicate alert suppressed cleanly by UNIQUE(budget_period_id, threshold_pct)
		}
		al := insertedAlerts[0]
		if err := wallet.EnqueueOutbox(ctx, q, walletevents.BudgetThresholdReached, b.ID, walletevents.BudgetThresholdEvent{
			AlertID:          al.ID,
			BudgetID:         b.ID,
			BudgetPeriodID:   per.ID,
			TenantID:         b.TenantID,
			OwnerUserID:      b.OwnerUserID,
			BudgetName:       b.Name,
			CategoryID:       b.CategoryID,
			ThresholdPct:     int(th),
			UtilizationBps:   utilBps,
			SpentMinor:       netSpent,
			LimitAmountMinor: per.LimitAmountMinor,
			Currency:         b.Currency,
			PeriodStart:      winStart,
			PeriodEnd:        winEnd,
		}); err != nil {
			return err
		}
		metricBudgetAlerts.WithLabelValues(strconv.Itoa(int(th))).Inc()
	}
	return nil
}

func resolveBudgetPeriodWindow(b BudgetProfileDTO, at time.Time) (time.Time, time.Time, error) {
	switch b.PeriodType {
	case "weekly":
		w, err := ResolveReportingWindow(at, PeriodCurrentWeek, b.Timezone, 1, nil, nil)
		return w.StartUTC, w.EndUTC, err
	case "monthly":
		w, err := ResolveReportingWindow(at, PeriodCurrentMonth, b.Timezone, 1, nil, nil)
		return w.StartUTC, w.EndUTC, err
	case "custom":
		if !b.CustomStartAt.Valid || !b.CustomEndAt.Valid {
			return time.Time{}, time.Time{}, ErrInvalidDateRange
		}
		return b.CustomStartAt.Time.UTC(), b.CustomEndAt.Time.UTC(), nil
	default:
		return time.Time{}, time.Time{}, ErrInvalidDateRange
	}
}

func normalizeAlertThresholds(raw []int32) ([]int32, error) {
	if len(raw) == 0 {
		return []int32{50, 75, 90, 100}, nil
	}
	seen := make(map[int32]struct{}, len(raw))
	out := make([]int32, 0, len(raw))
	for _, v := range raw {
		if v < 1 || v > 200 {
			return nil, fmt.Errorf("threshold %d must be between 1 and 200", v)
		}
		if _, ok := seen[v]; !ok {
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return out, nil
}
