package intelligence

import (
	"context"
	"errors"
	"fmt"
	"math"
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
	SavingsGoalDTO             = walletdb.SavingsGoal
	SavingsGoalContributionDTO = walletdb.SavingsGoalContribution
)

// CreateGoalRequest creates an explicit tracking-only or wallet-linked savings goal.
type CreateGoalRequest struct {
	TenantID          string     `json:"tenant_id,omitempty"`
	Name              string     `json:"name"`
	Description       string     `json:"description,omitempty"`
	TargetAmountMinor int64      `json:"target_amount_minor"`
	Currency          string     `json:"currency"`
	TargetDate        *time.Time `json:"target_date,omitempty"`
	LinkedWalletID    string     `json:"linked_wallet_id,omitempty"`
	FundingMode       string     `json:"funding_mode,omitempty"` // tracking_only (default) or wallet_transfer
}

// UpdateGoalRequest mutates goal metadata or targets without modifying historical contributions.
type UpdateGoalRequest struct {
	TenantID          string     `json:"tenant_id,omitempty"`
	Name              *string    `json:"name,omitempty"`
	Description       *string    `json:"description,omitempty"`
	TargetAmountMinor *int64     `json:"target_amount_minor,omitempty"`
	TargetDate        *time.Time `json:"target_date,omitempty"`
}

// ContributeGoalRequest records an idempotent contribution (tracking progress or explicit real wallet transfer).
type ContributeGoalRequest struct {
	TenantID         string `json:"tenant_id,omitempty"`
	AmountMinor      int64  `json:"amount_minor"`
	ContributionMode string `json:"contribution_mode,omitempty"` // optional override; defaults to goal.FundingMode
	SourceWalletID   string `json:"source_wallet_id,omitempty"`
	Note             string `json:"note,omitempty"`
}

// SavingsGoalProgress returns rich computed savings metrics & clarity on ledger segregation.
type SavingsGoalProgress struct {
	Goal                    SavingsGoalDTO `json:"goal"`
	TargetAmountMinor       int64          `json:"target_amount_minor"`
	SavedAmountMinor        int64          `json:"saved_amount_minor"`
	RemainingAmountMinor    int64          `json:"remaining_amount_minor"`
	CompletionPct           float64        `json:"completion_pct"`
	RequiredPerMonthMinor   *int64         `json:"required_per_month_minor,omitempty"`
	EstimatedCompletionAt   *time.Time     `json:"estimated_completion_at,omitempty"`
	SegregatedFundsInLedger bool           `json:"segregated_funds_in_ledger"`
}

// ContributeResult bundles the created (or idempotently replayed) contribution with updated goal progress.
type ContributeResult struct {
	Goal         SavingsGoalProgress        `json:"goal"`
	Contribution SavingsGoalContributionDTO `json:"contribution"`
	Replayed     bool                       `json:"replayed"`
}

// CreateGoal creates an ACTIVE savings goal.
func (s *Service) CreateGoal(ctx context.Context, actor Actor, idempotencyKey string, req CreateGoalRequest) (SavingsGoalProgress, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, req.TenantID, PermSavingsManage)
	if err != nil {
		return SavingsGoalProgress{}, err
	}
	if err := ValidateNoSensitiveData(req.Name, req.Description); err != nil {
		return SavingsGoalProgress{}, err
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
	if req.TargetAmountMinor <= 0 {
		v.Add("target_amount_minor", "must be greater than zero")
	}
	mode := strings.ToLower(strings.TrimSpace(req.FundingMode))
	if mode == "" {
		mode = "tracking_only"
	}
	if mode != "tracking_only" && mode != "wallet_transfer" {
		v.Add("funding_mode", "must be tracking_only or wallet_transfer")
	}
	var linkedWallet *uuid.UUID
	if strings.TrimSpace(req.LinkedWalletID) != "" {
		wid, err := uuid.Parse(strings.TrimSpace(req.LinkedWalletID))
		if err != nil {
			v.Add("linked_wallet_id", "must be a valid UUID")
		} else {
			linkedWallet = &wid
		}
	}
	if mode == "wallet_transfer" && linkedWallet == nil {
		v.Add("linked_wallet_id", "required when funding_mode is wallet_transfer")
	}
	if req.TargetDate != nil && !req.TargetDate.After(time.Now().UTC()) {
		v.Add("target_date", "must be in the future")
	}
	if err := v.Err(); err != nil {
		return SavingsGoalProgress{}, err
	}

	var created SavingsGoalDTO
	err = s.store.RunTx(ctx, func(_ pgx.Tx, q *walletdb.Queries) error {
		if linkedWallet != nil {
			acc, aErr := q.GetAccount(ctx, *linkedWallet)
			if errors.Is(aErr, pgx.ErrNoRows) || acc.Kind != wallet.KindWallet {
				return wallet.ErrWalletNotFound
			}
			if aErr != nil {
				return aErr
			}
			if acc.OwnerID == nil || (*acc.OwnerID != actor.UserID && *acc.OwnerID != tenantID) {
				return ErrCrossTenantDenied
			}
			if acc.Currency != cur {
				return wallet.ErrCurrencyMismatch
			}
		}
		row, err := q.CreateSavingsGoal(ctx, walletdb.CreateSavingsGoalParams{
			TenantID:          tenantID,
			OwnerUserID:       actor.UserID,
			Name:              name,
			Description:       strings.TrimSpace(req.Description),
			TargetAmountMinor: req.TargetAmountMinor,
			Currency:          cur,
			TargetDate:        pgTS(req.TargetDate),
			LinkedWalletID:    linkedWallet,
			FundingMode:       mode,
			IdempotencyKey:    strings.TrimSpace(idempotencyKey),
		})
		created = row
		return err
	})
	if err != nil {
		return SavingsGoalProgress{}, err
	}
	return buildGoalProgress(created, nil), nil
}

// GetGoal retrieves goal progress and pace estimation.
func (s *Service) GetGoal(ctx context.Context, actor Actor, tenantIDRaw string, goalID uuid.UUID) (SavingsGoalProgress, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, tenantIDRaw, PermSavingsRead)
	if err != nil {
		return SavingsGoalProgress{}, err
	}
	rq := walletdb.New(s.store.Reports())
	g, err := rq.GetSavingsGoal(ctx, walletdb.GetSavingsGoalParams{ID: goalID, TenantID: tenantID})
	if errors.Is(err, pgx.ErrNoRows) {
		return SavingsGoalProgress{}, ErrGoalNotFound
	}
	if err != nil {
		return SavingsGoalProgress{}, err
	}
	contribs, err := rq.ListSavingsGoalContributions(ctx, walletdb.ListSavingsGoalContributionsParams{
		GoalID: g.ID, TenantID: tenantID, PageSize: 100, PageOffset: 0,
	})
	if err != nil {
		return SavingsGoalProgress{}, err
	}
	return buildGoalProgress(g, contribs), nil
}

// ListGoals returns tenant savings goals.
func (s *Service) ListGoals(ctx context.Context, actor Actor, tenantIDRaw, status string, limit, offset int32) ([]SavingsGoalProgress, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, tenantIDRaw, PermSavingsRead)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > MaxPageLimit {
		limit = DefaultPageLimit
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := walletdb.New(s.store.Reports()).ListSavingsGoals(ctx, walletdb.ListSavingsGoalsParams{
		TenantID:   tenantID,
		Status:     strings.ToUpper(strings.TrimSpace(status)),
		PageSize:   limit,
		PageOffset: offset,
	})
	if err != nil {
		return nil, err
	}
	out := make([]SavingsGoalProgress, len(rows))
	for i, r := range rows {
		out[i] = buildGoalProgress(r, nil)
	}
	return out, nil
}

// UpdateGoal modifies target amount, target date, name, or description.
func (s *Service) UpdateGoal(ctx context.Context, actor Actor, goalID uuid.UUID, req UpdateGoalRequest) (SavingsGoalProgress, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, req.TenantID, PermSavingsManage)
	if err != nil {
		return SavingsGoalProgress{}, err
	}
	var nameVal, descVal string
	var v apperr.ValidationError
	if req.Name != nil {
		nameVal = strings.TrimSpace(*req.Name)
		if nameVal == "" || len(nameVal) > 120 {
			v.Add("name", "must be between 1 and 120 characters")
		}
	}
	if req.Description != nil {
		descVal = strings.TrimSpace(*req.Description)
	}
	if req.TargetAmountMinor != nil && *req.TargetAmountMinor <= 0 {
		v.Add("target_amount_minor", "must be greater than zero")
	}
	if err := ValidateNoSensitiveData(nameVal, descVal); err != nil {
		return SavingsGoalProgress{}, err
	}
	if err := v.Err(); err != nil {
		return SavingsGoalProgress{}, err
	}

	var out SavingsGoalDTO
	err = s.store.RunTx(ctx, func(_ pgx.Tx, q *walletdb.Queries) error {
		cur, err := q.LockSavingsGoal(ctx, walletdb.LockSavingsGoalParams{ID: goalID, TenantID: tenantID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrGoalNotFound
		}
		if err != nil {
			return err
		}
		if cur.Status == "CANCELLED" || cur.Status == "EXPIRED" {
			return ErrGoalTerminal
		}
		if req.Description == nil {
			descVal = cur.Description
		}
		nextStatus := cur.Status
		completedAt := cur.CompletedAt
		target := cur.TargetAmountMinor
		if req.TargetAmountMinor != nil {
			target = *req.TargetAmountMinor
		}
		if cur.Status == "ACTIVE" && cur.CurrentAmountMinor >= target {
			nextStatus = "COMPLETED"
			completedAt = pgTSVal(time.Now().UTC())
		}
		row, err := q.UpdateSavingsGoalFields(ctx, walletdb.UpdateSavingsGoalFieldsParams{
			Name:              nameVal,
			Description:       descVal,
			TargetAmountMinor: pgInt8(req.TargetAmountMinor),
			TargetDate:        pgTS(req.TargetDate),
			Status:            nextStatus,
			CompletedAt:       completedAt,
			ID:                goalID,
			TenantID:          tenantID,
		})
		out = row
		return err
	})
	if err != nil {
		return SavingsGoalProgress{}, err
	}
	return buildGoalProgress(out, nil), nil
}

// TransitionGoalStatus pauses, resumes, completes, or cancels a savings goal explicitly.
func (s *Service) TransitionGoalStatus(ctx context.Context, actor Actor, tenantIDRaw string, goalID uuid.UUID, targetStatus string) (SavingsGoalProgress, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, tenantIDRaw, PermSavingsManage)
	if err != nil {
		return SavingsGoalProgress{}, err
	}
	var out SavingsGoalDTO
	err = s.store.RunTx(ctx, func(_ pgx.Tx, q *walletdb.Queries) error {
		cur, err := q.LockSavingsGoal(ctx, walletdb.LockSavingsGoalParams{ID: goalID, TenantID: tenantID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrGoalNotFound
		}
		if err != nil {
			return err
		}
		allowed := false
		switch targetStatus {
		case "PAUSED":
			allowed = cur.Status == "ACTIVE"
		case "ACTIVE":
			allowed = cur.Status == "PAUSED"
		case "COMPLETED":
			allowed = cur.Status == "ACTIVE" || cur.Status == "PAUSED"
		case "CANCELLED":
			allowed = cur.Status == "ACTIVE" || cur.Status == "PAUSED"
		}
		if !allowed {
			return fmt.Errorf("%w: cannot transition savings goal from %s to %s", ErrConflict, cur.Status, targetStatus)
		}
		completedAt := cur.CompletedAt
		if targetStatus == "COMPLETED" {
			completedAt = pgTSVal(time.Now().UTC())
		}
		row, err := q.UpdateSavingsGoalFields(ctx, walletdb.UpdateSavingsGoalFieldsParams{
			Description: cur.Description,
			Status:      targetStatus,
			CompletedAt: completedAt,
			ID:          goalID,
			TenantID:    tenantID,
		})
		if err != nil {
			return err
		}
		if targetStatus == "COMPLETED" {
			_ = wallet.EnqueueOutbox(ctx, q, walletevents.SavingsGoalCompleted, row.ID, walletevents.SavingsGoalEvent{
				GoalID: row.ID, TenantID: row.TenantID, OwnerUserID: row.OwnerUserID,
				Name: row.Name, TargetAmountMinor: row.TargetAmountMinor, CurrentAmountMinor: row.CurrentAmountMinor,
				Currency: row.Currency, Status: row.Status,
			})
		}
		out = row
		return nil
	})
	if err != nil {
		return SavingsGoalProgress{}, err
	}
	return buildGoalProgress(out, nil), nil
}

// Contribute records an idempotent contribution to a savings goal.
// Financial correctness invariant: tracking_only NEVER mutates ledger balances;
// wallet_transfer executes a real balanced wallet Transfer and stores its ledger_transaction_id.
func (s *Service) Contribute(ctx context.Context, actor Actor, goalID uuid.UUID, idempotencyKey string, req ContributeGoalRequest) (ContributeResult, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, req.TenantID, PermSavingsManage)
	if err != nil {
		return ContributeResult{}, err
	}
	if strings.TrimSpace(idempotencyKey) == "" {
		var v apperr.ValidationError
		v.Add("idempotency_key", "Idempotency-Key header is required")
		return ContributeResult{}, v.Err()
	}
	if err := ValidateNoSensitiveData(req.Note); err != nil {
		return ContributeResult{}, err
	}
	if req.AmountMinor <= 0 {
		var v apperr.ValidationError
		v.Add("amount_minor", "must be greater than zero")
		return ContributeResult{}, v.Err()
	}

	var res ContributeResult
	err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		goal, err := q.LockSavingsGoal(ctx, walletdb.LockSavingsGoalParams{ID: goalID, TenantID: tenantID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrGoalNotFound
		}
		if err != nil {
			return err
		}

		// Idempotent replay check prior to mutating state.
		if existing, gErr := q.GetSavingsGoalContributionByIdemp(ctx, walletdb.GetSavingsGoalContributionByIdempParams{
			GoalID: goal.ID, IdempotencyKey: idempotencyKey,
		}); gErr == nil {
			if existing.AmountMinor != req.AmountMinor {
				return fmt.Errorf("%w: idempotency key already used with different amount", ErrConflict)
			}
			res = ContributeResult{
				Goal:         buildGoalProgress(goal, nil),
				Contribution: existing,
				Replayed:     true,
			}
			return nil
		}

		if goal.Status != "ACTIVE" {
			return ErrGoalTerminal
		}

		mode := strings.ToLower(strings.TrimSpace(req.ContributionMode))
		if mode == "" {
			mode = goal.FundingMode
		}
		if mode != "tracking_only" && mode != "wallet_transfer" {
			var v apperr.ValidationError
			v.Add("contribution_mode", "must be tracking_only or wallet_transfer")
			return v.Err()
		}

		var srcWalletPtr, dstWalletPtr, ledgerTxPtr *uuid.UUID
		if mode == "wallet_transfer" {
			if s.wallet == nil || goal.LinkedWalletID == nil || strings.TrimSpace(req.SourceWalletID) == "" {
				return ErrLinkedWalletNeeded
			}
			srcID, pErr := uuid.Parse(strings.TrimSpace(req.SourceWalletID))
			if pErr != nil {
				var v apperr.ValidationError
				v.Add("source_wallet_id", "must be a valid UUID")
				return v.Err()
			}
			srcWalletPtr = &srcID
			dstID := *goal.LinkedWalletID
			dstWalletPtr = &dstID

			tr, trErr := s.wallet.As(actor.UserID).WithTx(tx).Transfer(ctx, srcID.String(), dstID.String(), wallet.Money{
				Amount:   req.AmountMinor,
				Currency: goal.Currency,
			})
			if trErr != nil {
				return trErr
			}
			ledgerTxPtr = &tr.TransactionID
		}

		inserted, err := q.InsertSavingsGoalContributionIfAbsent(ctx, walletdb.InsertSavingsGoalContributionIfAbsentParams{
			GoalID:              goal.ID,
			TenantID:            tenantID,
			ActorID:             actor.UserID,
			ContributionMode:    mode,
			AmountMinor:         req.AmountMinor,
			Currency:            goal.Currency,
			SourceWalletID:      srcWalletPtr,
			DestinationWalletID: dstWalletPtr,
			LedgerTransactionID: ledgerTxPtr,
			Note:                strings.TrimSpace(req.Note),
			IdempotencyKey:      idempotencyKey,
		})
		if err != nil {
			return err
		}
		if len(inserted) == 0 {
			existing, gErr := q.GetSavingsGoalContributionByIdemp(ctx, walletdb.GetSavingsGoalContributionByIdempParams{
				GoalID: goal.ID, IdempotencyKey: idempotencyKey,
			})
			if gErr != nil {
				return gErr
			}
			res = ContributeResult{
				Goal:         buildGoalProgress(goal, nil),
				Contribution: existing,
				Replayed:     true,
			}
			return nil
		}

		nextStatus := goal.Status
		var completedAt *time.Time
		if goal.CurrentAmountMinor+req.AmountMinor >= goal.TargetAmountMinor {
			nextStatus = "COMPLETED"
			now := time.Now().UTC()
			completedAt = &now
		}
		updGoal, err := q.ApplySavingsGoalProgress(ctx, walletdb.ApplySavingsGoalProgressParams{
			DeltaMinor:  req.AmountMinor,
			NewStatus:   nextStatus,
			CompletedAt: pgTS(completedAt),
			ID:          goal.ID,
			TenantID:    tenantID,
		})
		if err != nil {
			return err
		}
		if nextStatus == "COMPLETED" {
			_ = wallet.EnqueueOutbox(ctx, q, walletevents.SavingsGoalCompleted, updGoal.ID, walletevents.SavingsGoalEvent{
				GoalID: updGoal.ID, TenantID: updGoal.TenantID, OwnerUserID: updGoal.OwnerUserID,
				Name: updGoal.Name, TargetAmountMinor: updGoal.TargetAmountMinor, CurrentAmountMinor: updGoal.CurrentAmountMinor,
				Currency: updGoal.Currency, Status: updGoal.Status,
			})
		}
		metricSavingsContributions.WithLabelValues(mode).Inc()
		res = ContributeResult{
			Goal:         buildGoalProgress(updGoal, nil),
			Contribution: inserted[0],
			Replayed:     false,
		}
		return nil
	})
	return res, err
}

// ListContributions returns paginated contribution audit history for goalID.
func (s *Service) ListContributions(ctx context.Context, actor Actor, tenantIDRaw string, goalID uuid.UUID, limit, offset int32) ([]SavingsGoalContributionDTO, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, tenantIDRaw, PermSavingsRead)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > MaxPageLimit {
		limit = DefaultPageLimit
	}
	if offset < 0 {
		offset = 0
	}
	return walletdb.New(s.store.Reports()).ListSavingsGoalContributions(ctx, walletdb.ListSavingsGoalContributionsParams{
		GoalID: goalID, TenantID: tenantID, PageSize: limit, PageOffset: offset,
	})
}

// ExpireOverdueGoals marks expired uncompleted ACTIVE goals as EXPIRED cleanly in worker ticks.
func (s *Service) ExpireOverdueGoals(ctx context.Context) (int, error) {
	var expiredCount int
	err := s.store.RunTx(ctx, func(_ pgx.Tx, q *walletdb.Queries) error {
		rows, err := q.ExpireOverdueSavingsGoals(ctx)
		if err != nil {
			return err
		}
		expiredCount = len(rows)
		return nil
	})
	return expiredCount, err
}

func buildGoalProgress(g SavingsGoalDTO, contribs []SavingsGoalContributionDTO) SavingsGoalProgress {
	remaining := g.TargetAmountMinor - g.CurrentAmountMinor
	if remaining < 0 {
		remaining = 0
	}
	pct := 0.0
	if g.TargetAmountMinor > 0 {
		pct = math.Round((float64(g.CurrentAmountMinor)/float64(g.TargetAmountMinor))*10000) / 100
		if pct > 100 {
			pct = 100
		}
	}

	now := time.Now().UTC()
	var reqPerMonth *int64
	if g.TargetDate.Valid && remaining > 0 && g.TargetDate.Time.After(now) {
		months := g.TargetDate.Time.Sub(now).Hours() / (24.0 * 30.4375)
		if months < 1.0 {
			months = 1.0
		}
		v := int64(math.Ceil(float64(remaining) / months))
		reqPerMonth = &v
	}

	var estAt *time.Time
	if remaining > 0 && len(contribs) >= 2 && g.CurrentAmountMinor > 0 {
		elapsedDays := now.Sub(g.CreatedAt).Hours() / 24.0
		if elapsedDays >= 1.0 {
			dailyRate := float64(g.CurrentAmountMinor) / elapsedDays
			if dailyRate > 0 {
				daysRemaining := float64(remaining) / dailyRate
				if daysRemaining <= 36500 {
					est := now.Add(time.Duration(daysRemaining*24) * time.Hour)
					estAt = &est
				}
			}
		}
	}

	return SavingsGoalProgress{
		Goal:                    g,
		TargetAmountMinor:       g.TargetAmountMinor,
		SavedAmountMinor:        g.CurrentAmountMinor,
		RemainingAmountMinor:    remaining,
		CompletionPct:           pct,
		RequiredPerMonthMinor:   reqPerMonth,
		EstimatedCompletionAt:   estAt,
		SegregatedFundsInLedger: g.FundingMode == "wallet_transfer" && g.LinkedWalletID != nil,
	}
}
