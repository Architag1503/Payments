package subscription

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/fiston-user/payments/internal/fx"
	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/wallet"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// CreatePlanInput defines parameters to create a subscription plan and initial immutable price snapshot v1.
type CreatePlanInput struct {
	Name            string              `json:"name"`
	Description     string              `json:"description,omitempty"`
	WalletID        *uuid.UUID          `json:"wallet_id,omitempty"`
	BillingInterval string              `json:"billing_interval"`
	IntervalCount   int32               `json:"interval_count,omitempty"`
	Currency        string              `json:"currency"`
	AmountMinor     int64               `json:"amount_minor"`
	TrialDays       int32               `json:"trial_days,omitempty"`
	TaxMode         string              `json:"tax_mode,omitempty"`
	TaxConfigRef    string              `json:"tax_config_ref,omitempty"`
	BillingSettings PlanBillingSettings `json:"billing_settings,omitempty"`
}

// UpdatePlanInput edits mutable metadata and/or appends a new immutable price version.
// Existing subscriptions remain bound to their contracted PriceVersionID unless explicitly migrated.
type UpdatePlanInput struct {
	Name            *string              `json:"name,omitempty"`
	Description     *string              `json:"description,omitempty"`
	TaxMode         *string              `json:"tax_mode,omitempty"`
	TaxConfigRef    *string              `json:"tax_config_ref,omitempty"`
	BillingSettings *PlanBillingSettings `json:"billing_settings,omitempty"`
	AmountMinor     *int64               `json:"amount_minor,omitempty"`
	BillingInterval *string              `json:"billing_interval,omitempty"`
	IntervalCount   *int32               `json:"interval_count,omitempty"`
	TrialDays       *int32               `json:"trial_days,omitempty"`
}

// CreatePlan creates a merchant subscription plan and its initial immutable PriceVersion v1.
func (s *Service) CreatePlan(ctx context.Context, merchantID uuid.UUID, req CreatePlanInput) (Plan, PriceVersion, error) {
	if merchantID == uuid.Nil {
		return Plan{}, PriceVersion{}, apperr.ErrUnauthenticated
	}
	var v apperr.ValidationError
	name := strings.TrimSpace(req.Name)
	if name == "" || utf8.RuneCountInString(name) > 120 {
		v.Add("name", "must be 1..120 characters")
	}
	desc := strings.TrimSpace(req.Description)
	if utf8.RuneCountInString(desc) > 500 {
		v.Add("description", "must be at most 500 characters")
	}
	cur := strings.ToUpper(strings.TrimSpace(req.Currency))
	if _, ok := fx.Currency(cur); !ok {
		v.Add("currency", "unsupported currency")
	} else if err := fx.ValidatePaymentAmount(cur, req.AmountMinor); err != nil {
		v.Add("amount_minor", err.Error())
	}
	interval := BillingInterval(strings.ToLower(strings.TrimSpace(req.BillingInterval)))
	if !interval.Valid() {
		v.Add("billing_interval", "must be one of daily, weekly, monthly, quarterly, semi_annually, annually")
	}
	if interval == IntervalDaily && strings.TrimSpace(req.BillingSettings.DailyJustified) == "" {
		return Plan{}, PriceVersion{}, ErrDailyNotJustified
	}
	count := req.IntervalCount
	if count == 0 {
		count = 1
	}
	if count < 1 || count > 365 {
		v.Add("interval_count", "must be between 1 and 365")
	}
	if req.TrialDays < 0 || req.TrialDays > 365 {
		v.Add("trial_days", "must be between 0 and 365")
	}
	taxMode := strings.ToLower(strings.TrimSpace(req.TaxMode))
	if taxMode == "" {
		taxMode = "none"
	}
	if taxMode != "none" && taxMode != "exclusive" && taxMode != "inclusive" && taxMode != "external" {
		v.Add("tax_mode", "must be none, exclusive, inclusive, or external")
	}
	if taxMode == "exclusive" || taxMode == "inclusive" {
		if req.BillingSettings.TaxRateBps <= 0 || strings.TrimSpace(req.TaxConfigRef) == "" {
			v.Add("tax_config_ref", "tax_mode exclusive/inclusive requires tax_config_ref and positive billing_settings.tax_rate_bps")
		}
	}
	if err := validatePlanSettings(req.BillingSettings); err != nil {
		v.Add("billing_settings", err.Error())
	}
	if err := v.Err(); err != nil {
		return Plan{}, PriceVersion{}, err
	}

	merchantWallet, err := s.resolveMerchantWallet(ctx, merchantID, cur, req.WalletID)
	if err != nil {
		return Plan{}, PriceVersion{}, err
	}
	if merchantWallet.Frozen {
		return Plan{}, PriceVersion{}, wallet.ErrWalletFrozen
	}
	settingsJSON, err := json.Marshal(req.BillingSettings)
	if err != nil {
		return Plan{}, PriceVersion{}, err
	}

	now := s.nowUTC()
	var planRow walletdb.SubscriptionPlan
	var priceRow walletdb.SubscriptionPrice
	err = s.store.InTx(ctx, func(q *walletdb.Queries) error {
		planRow, err = q.CreateSubscriptionPlan(ctx, walletdb.CreateSubscriptionPlanParams{
			MerchantID:       merchantID,
			MerchantWalletID: merchantWallet.ID,
			Name:             name,
			Description:      desc,
			Status:           string(PlanActive),
			BillingInterval:  string(interval),
			IntervalCount:    count,
			Currency:         cur,
			AmountMinor:      req.AmountMinor,
			TrialDays:        req.TrialDays,
			TaxMode:          taxMode,
			TaxConfigRef:     strings.TrimSpace(req.TaxConfigRef),
			BillingSettings:  settingsJSON,
		})
		if err != nil {
			return err
		}
		priceRow, err = q.CreateSubscriptionPrice(ctx, walletdb.CreateSubscriptionPriceParams{
			PlanID:          planRow.ID,
			Version:         1,
			AmountMinor:     req.AmountMinor,
			Currency:        cur,
			BillingInterval: string(interval),
			IntervalCount:   count,
			TrialDays:       req.TrialDays,
			EffectiveFrom:   now,
			EffectiveUntil:  pgtype.Timestamptz{},
			Status:          string(PlanActive),
		})
		if err != nil {
			return err
		}
		pid := priceRow.ID
		planRow, err = q.SetPlanActivePriceVersion(ctx, walletdb.SetPlanActivePriceVersionParams{
			ActivePriceVersionID: &pid,
			AmountMinor:          priceRow.AmountMinor,
			BillingInterval:      priceRow.BillingInterval,
			IntervalCount:        priceRow.IntervalCount,
			TrialDays:            priceRow.TrialDays,
			Version:              1,
			ID:                   planRow.ID,
			MerchantID:           merchantID,
		})
		return err
	})
	if err != nil {
		return Plan{}, PriceVersion{}, err
	}
	return toPlan(planRow), toPriceVersion(priceRow), nil
}

// GetPlan retrieves a plan alongside its immutable price versions for owning merchant (or ops reviewer/admin).
func (s *Service) GetPlan(ctx context.Context, callerID uuid.UUID, isOps bool, planID uuid.UUID) (Plan, []PriceVersion, error) {
	p, err := s.q().GetSubscriptionPlanByID(ctx, planID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Plan{}, nil, ErrPlanNotFound
	}
	if err != nil {
		return Plan{}, nil, err
	}
	if !isOps && p.MerchantID != callerID {
		return Plan{}, nil, ErrPlanNotFound
	}
	prRows, err := s.q().ListPlanPrices(ctx, p.ID)
	if err != nil {
		return Plan{}, nil, err
	}
	prices := make([]PriceVersion, len(prRows))
	for i, r := range prRows {
		prices[i] = toPriceVersion(r)
	}
	return toPlan(p), prices, nil
}

// ListPlans lists plans scoped to merchantID with optional status/currency filters and cursor pagination.
func (s *Service) ListPlans(ctx context.Context, merchantID uuid.UUID, status, currency, cursor string, limit int) ([]Plan, string, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	hasCur, cTime, cID, err := decodeCursor(cursor)
	if err != nil {
		var v apperr.ValidationError
		v.Add("cursor", "invalid cursor")
		return nil, "", v.Err()
	}
	rows, err := s.reportsQ().ListSubscriptionPlans(ctx, walletdb.ListSubscriptionPlansParams{
		MerchantID:      merchantID,
		Status:          strings.ToLower(strings.TrimSpace(status)),
		Currency:        strings.ToUpper(strings.TrimSpace(currency)),
		HasCursor:       hasCur,
		CursorCreatedAt: cTime,
		CursorID:        cID,
		PageSize:        int32(limit + 1),
	})
	if err != nil {
		return nil, "", err
	}
	var next string
	if len(rows) > limit {
		last := rows[limit-1]
		next = encodeCursor(last.CreatedAt, last.ID)
		rows = rows[:limit]
	}
	out := make([]Plan, len(rows))
	for i, r := range rows {
		out[i] = toPlan(r)
	}
	return out, next, nil
}

// UpdatePlan edits mutable metadata and, if pricing parameters changed, creates a new immutable
// subscription_prices snapshot version without mutating existing subscriptions.
func (s *Service) UpdatePlan(ctx context.Context, merchantID, planID uuid.UUID, req UpdatePlanInput) (Plan, *PriceVersion, error) {
	var updated walletdb.SubscriptionPlan
	var newPrice *PriceVersion
	now := s.nowUTC()

	err := s.store.InTx(ctx, func(q *walletdb.Queries) error {
		curPlan, err := q.LockSubscriptionPlanByID(ctx, walletdb.LockSubscriptionPlanByIDParams{
			ID:         planID,
			MerchantID: merchantID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPlanNotFound
		}
		if err != nil {
			return err
		}
		if curPlan.Status == string(PlanArchived) {
			return ErrPlanInactive
		}

		var v apperr.ValidationError
		name := ""
		if req.Name != nil {
			name = strings.TrimSpace(*req.Name)
			if name == "" || utf8.RuneCountInString(name) > 120 {
				v.Add("name", "must be 1..120 characters")
			}
		}
		var desc string
		var setDesc bool
		if req.Description != nil {
			desc = strings.TrimSpace(*req.Description)
			setDesc = true
			if utf8.RuneCountInString(desc) > 500 {
				v.Add("description", "must be at most 500 characters")
			}
		}
		var taxMode string
		var setTaxMode bool
		if req.TaxMode != nil {
			taxMode = strings.ToLower(strings.TrimSpace(*req.TaxMode))
			setTaxMode = true
			if taxMode != "none" && taxMode != "exclusive" && taxMode != "inclusive" && taxMode != "external" {
				v.Add("tax_mode", "invalid tax_mode")
			}
		}
		var taxRef string
		var setTaxRef bool
		if req.TaxConfigRef != nil {
			taxRef = strings.TrimSpace(*req.TaxConfigRef)
			setTaxRef = true
		}
		var settingsJSON []byte
		var setSettings bool
		curSettings := parsePlanSettings(curPlan.BillingSettings)
		if req.BillingSettings != nil {
			if err := validatePlanSettings(*req.BillingSettings); err != nil {
				v.Add("billing_settings", err.Error())
			}
			curSettings = *req.BillingSettings
			settingsJSON, _ = json.Marshal(curSettings)
			setSettings = true
		}

		amt := curPlan.AmountMinor
		interval := BillingInterval(curPlan.BillingInterval)
		count := curPlan.IntervalCount
		trial := curPlan.TrialDays
		priceChanged := false

		if req.AmountMinor != nil && *req.AmountMinor != amt {
			if err := fx.ValidatePaymentAmount(curPlan.Currency, *req.AmountMinor); err != nil {
				v.Add("amount_minor", err.Error())
			}
			amt = *req.AmountMinor
			priceChanged = true
		}
		if req.BillingInterval != nil {
			bi := BillingInterval(strings.ToLower(strings.TrimSpace(*req.BillingInterval)))
			if !bi.Valid() {
				v.Add("billing_interval", "invalid interval")
			} else if bi != interval {
				if bi == IntervalDaily && strings.TrimSpace(curSettings.DailyJustified) == "" {
					return ErrDailyNotJustified
				}
				interval = bi
				priceChanged = true
			}
		}
		if req.IntervalCount != nil && *req.IntervalCount != count {
			if *req.IntervalCount < 1 || *req.IntervalCount > 365 {
				v.Add("interval_count", "must be 1..365")
			}
			count = *req.IntervalCount
			priceChanged = true
		}
		if req.TrialDays != nil && *req.TrialDays != trial {
			if *req.TrialDays < 0 || *req.TrialDays > 365 {
				v.Add("trial_days", "must be 0..365")
			}
			trial = *req.TrialDays
			priceChanged = true
		}
		if err := v.Err(); err != nil {
			return err
		}

		updated, err = q.UpdateSubscriptionPlanMetadata(ctx, walletdb.UpdateSubscriptionPlanMetadataParams{
			Name:                name,
			SetDescription:      setDesc,
			Description:         desc,
			SetTaxMode:          setTaxMode,
			TaxMode:             taxMode,
			SetTaxConfigRef:     setTaxRef,
			TaxConfigRef:        taxRef,
			SetBillingSettings:  setSettings,
			BillingSettings:     settingsJSON,
			ID:                  curPlan.ID,
			MerchantID:          merchantID,
		})
		if err != nil {
			return err
		}

		if priceChanged {
			nextVer := curPlan.Version + 1
			pRow, err := q.CreateSubscriptionPrice(ctx, walletdb.CreateSubscriptionPriceParams{
				PlanID:          curPlan.ID,
				Version:         nextVer,
				AmountMinor:     amt,
				Currency:        curPlan.Currency,
				BillingInterval: string(interval),
				IntervalCount:   count,
				TrialDays:       trial,
				EffectiveFrom:   now,
				EffectiveUntil:  pgtype.Timestamptz{},
				Status:          string(PlanActive),
			})
			if err != nil {
				return err
			}
			if err := q.DeactivateOldPlanPrices(ctx, walletdb.DeactivateOldPlanPricesParams{
				PlanID:         curPlan.ID,
				ExcludePriceID: pRow.ID,
				EffectiveUntil: pgtype.Timestamptz{Time: now, Valid: true},
			}); err != nil {
				return err
			}
			pid := pRow.ID
			updated, err = q.SetPlanActivePriceVersion(ctx, walletdb.SetPlanActivePriceVersionParams{
				ActivePriceVersionID: &pid,
				AmountMinor:          pRow.AmountMinor,
				BillingInterval:      pRow.BillingInterval,
				IntervalCount:        pRow.IntervalCount,
				TrialDays:            pRow.TrialDays,
				Version:              nextVer,
				ID:                   curPlan.ID,
				MerchantID:           merchantID,
			})
			if err != nil {
				return err
			}
			pv := toPriceVersion(pRow)
			newPrice = &pv
		}
		return nil
	})
	if err != nil {
		return Plan{}, nil, err
	}
	return toPlan(updated), newPrice, nil
}

// ArchivePlan archives a plan (preventing new subscriptions while keeping existing subscriptions operational).
func (s *Service) ArchivePlan(ctx context.Context, merchantID, planID uuid.UUID) (Plan, error) {
	return s.setPlanStatus(ctx, merchantID, planID, PlanArchived)
}

// ActivatePlan reactivates a non-archived inactive plan or returns error if archived.
func (s *Service) ActivatePlan(ctx context.Context, merchantID, planID uuid.UUID) (Plan, error) {
	return s.setPlanStatus(ctx, merchantID, planID, PlanActive)
}

// DeactivatePlan pauses new signups for a plan without archiving historical prices.
func (s *Service) DeactivatePlan(ctx context.Context, merchantID, planID uuid.UUID) (Plan, error) {
	return s.setPlanStatus(ctx, merchantID, planID, PlanInactive)
}

func (s *Service) setPlanStatus(ctx context.Context, merchantID, planID uuid.UUID, target PlanStatus) (Plan, error) {
	var updated walletdb.SubscriptionPlan
	now := s.nowUTC()
	err := s.store.InTx(ctx, func(q *walletdb.Queries) error {
		cur, err := q.LockSubscriptionPlanByID(ctx, walletdb.LockSubscriptionPlanByIDParams{
			ID:         planID,
			MerchantID: merchantID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPlanNotFound
		}
		if err != nil {
			return err
		}
		if cur.Status == string(PlanArchived) && target != PlanArchived {
			return fmt.Errorf("%w: archived plan cannot be reactivated", apperr.ErrConflict)
		}
		updated, err = q.SetSubscriptionPlanStatus(ctx, walletdb.SetSubscriptionPlanStatusParams{
			Status:     string(target),
			ID:         cur.ID,
			MerchantID: merchantID,
		})
		if err != nil {
			return err
		}
		if target == PlanArchived {
			_ = q.ArchivePlanPrices(ctx, walletdb.ArchivePlanPricesParams{
				PlanID:         cur.ID,
				EffectiveUntil: pgtype.Timestamptz{Time: now, Valid: true},
			})
		}
		return nil
	})
	if err != nil {
		return Plan{}, err
	}
	return toPlan(updated), nil
}

func validatePlanSettings(cfg PlanBillingSettings) error {
	if cfg.ProrationPolicy != "" && !ProrationPolicy(cfg.ProrationPolicy).Valid() {
		return fmt.Errorf("invalid proration_policy %q", cfg.ProrationPolicy)
	}
	if cfg.CatchupPolicy != "" && !CatchupPolicy(cfg.CatchupPolicy).Valid() {
		return fmt.Errorf("invalid catchup_policy %q", cfg.CatchupPolicy)
	}
	if cfg.TaxRateBps < 0 || cfg.TaxRateBps > 5000 {
		return errors.New("tax_rate_bps must be between 0 and 5000")
	}
	if cfg.GracePeriodDays < 0 || cfg.GracePeriodDays > 90 {
		return errors.New("grace_period_days must be between 0 and 90")
	}
	return nil
}

func parsePlanSettings(raw []byte) PlanBillingSettings {
	var cfg PlanBillingSettings
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &cfg)
	}
	return cfg
}
