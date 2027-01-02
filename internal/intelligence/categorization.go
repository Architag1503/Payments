package intelligence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// SanitizedClassifyInput contains strictly non-sensitive attributes passed to deterministic
// or optional AI classification without exposing PANs, CVVs, banking secrets, or PII.
type SanitizedClassifyInput struct {
	TenantID      uuid.UUID `json:"tenant_id"`
	MerchantID    uuid.UUID `json:"merchant_id,omitempty"`
	SourceType    string    `json:"source_type"`
	PaymentMethod string    `json:"payment_method,omitempty"`
	MCC           string    `json:"mcc,omitempty"`
	Description   string    `json:"description,omitempty"`
	AmountMinor   int64     `json:"amount_minor"`
	Currency      string    `json:"currency"`
}

// AICategorizationResult represents an optional explainable AI classification suggestion.
type AICategorizationResult struct {
	CategorySlug  string
	ConfidenceBps int32
	Explanation   string
}

// AICategorizer defines an optional, non-mandatory, fallback-safe classification extension.
// When disabled or unavailable, deterministic rules always handle classification cleanly.
type AICategorizer interface {
	Enabled() bool
	Classify(ctx context.Context, in SanitizedClassifyInput) (AICategorizationResult, error)
}

// DisabledAICategorizer is the production default when no approved privacy-reviewed AI provider is enabled.
type DisabledAICategorizer struct{}

func (DisabledAICategorizer) Enabled() bool { return false }
func (DisabledAICategorizer) Classify(context.Context, SanitizedClassifyInput) (AICategorizationResult, error) {
	return AICategorizationResult{}, errors.New("ai categorization disabled")
}

// CategoryDTO is the API representation of a financial category.
type CategoryDTO = walletdb.FinancialCategory

// CategorizationRuleDTO is the API representation of a categorization rule.
type CategorizationRuleDTO = walletdb.CategorizationRule

// TransactionCategoryDTO is the API representation of an explainable transaction category assignment.
type TransactionCategoryDTO = walletdb.TransactionCategory

// CreateCategoryRequest creates a custom tenant category.
type CreateCategoryRequest struct {
	TenantID         string `json:"tenant_id,omitempty"`
	Slug             string `json:"slug,omitempty"`
	Name             string `json:"name"`
	Description      string `json:"description,omitempty"`
	ParentCategoryID string `json:"parent_category_id,omitempty"`
	CategoryType     string `json:"category_type"`
	Icon             string `json:"icon,omitempty"`
}

// UpdateCategoryRequest updates mutable attributes of a custom tenant category.
type UpdateCategoryRequest struct {
	TenantID    string  `json:"tenant_id,omitempty"`
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	Icon        *string `json:"icon,omitempty"`
}

// CreateRuleRequest creates a deterministic tenant categorization rule.
type CreateRuleRequest struct {
	TenantID                 string `json:"tenant_id,omitempty"`
	Name                     string `json:"name"`
	CategoryID               string `json:"category_id"`
	Priority                 int32  `json:"priority,omitempty"`
	MatchMerchantID          string `json:"match_merchant_id,omitempty"`
	MatchMCC                 string `json:"match_mcc,omitempty"`
	MatchSourceType          string `json:"match_source_type,omitempty"`
	MatchPaymentMethod       string `json:"match_payment_method,omitempty"`
	MatchDescriptionContains string `json:"match_description_contains,omitempty"`
	MatchMetadataKey         string `json:"match_metadata_key,omitempty"`
	MatchMetadataValue       string `json:"match_metadata_value,omitempty"`
	ConfidenceBps            int32  `json:"confidence_bps,omitempty"`
}

// UpdateRuleRequest updates a tenant categorization rule.
type UpdateRuleRequest struct {
	TenantID   string  `json:"tenant_id,omitempty"`
	Name       *string `json:"name,omitempty"`
	CategoryID *string `json:"category_id,omitempty"`
	Priority   *int32  `json:"priority,omitempty"`
	IsActive   *bool   `json:"is_active,omitempty"`
}

// OverrideTransactionCategoryRequest explicitly assigns a category to a transaction,
// preventing future automatic rules from silently overwriting the user's choice.
type OverrideTransactionCategoryRequest struct {
	TenantID           string `json:"tenant_id,omitempty"`
	TransactionRefType string `json:"transaction_ref_type,omitempty"`
	CategoryID         string `json:"category_id"`
	Reason             string `json:"reason,omitempty"`
}

var nonSlugRe = regexp.MustCompile(`[^a-z0-9_-]+`)

func makeSlug(rawSlug, name string) string {
	s := strings.ToLower(strings.TrimSpace(rawSlug))
	if s == "" {
		s = strings.ToLower(strings.TrimSpace(name))
		s = strings.ReplaceAll(s, " ", "_")
	}
	s = nonSlugRe.ReplaceAllString(s, "_")
	s = strings.Trim(s, "_-")
	if len(s) > 63 {
		s = s[:63]
	}
	if s == "" || !unicode.IsLetter(rune(s[0])) && !unicode.IsDigit(rune(s[0])) {
		s = "cat_" + s
	}
	return s
}

// ListCategories returns active (or all) system + tenant custom categories.
func (s *Service) ListCategories(ctx context.Context, actor Actor, tenantIDRaw string, includeInactive bool) ([]CategoryDTO, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, tenantIDRaw, PermCategoryRead)
	if err != nil {
		return nil, err
	}
	return walletdb.New(s.store.Reports()).ListCategoriesForTenant(ctx, walletdb.ListCategoriesForTenantParams{
		TenantID:        &tenantID,
		IncludeInactive: includeInactive,
	})
}

// GetCategory retrieves a system or tenant category by ID.
func (s *Service) GetCategory(ctx context.Context, actor Actor, tenantIDRaw string, categoryID uuid.UUID) (CategoryDTO, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, tenantIDRaw, PermCategoryRead)
	if err != nil {
		return CategoryDTO{}, err
	}
	row, err := walletdb.New(s.store.Reports()).GetCategoryByID(ctx, walletdb.GetCategoryByIDParams{
		ID:       categoryID,
		TenantID: &tenantID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return CategoryDTO{}, ErrCategoryNotFound
	}
	return row, err
}

// CreateCategory creates a tenant-owned custom category.
func (s *Service) CreateCategory(ctx context.Context, actor Actor, req CreateCategoryRequest) (CategoryDTO, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, req.TenantID, PermCategoryManage)
	if err != nil {
		return CategoryDTO{}, err
	}
	if err := ValidateNoSensitiveData(req.Name, req.Description, req.Slug); err != nil {
		return CategoryDTO{}, err
	}
	var v apperr.ValidationError
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 80 {
		v.Add("name", "must be between 1 and 80 characters")
	}
	catType := strings.ToLower(strings.TrimSpace(req.CategoryType))
	switch catType {
	case "expense", "income", "transfer", "fee", "refund", "adjustment", "other":
	default:
		v.Add("category_type", "must be one of expense, income, transfer, fee, refund, adjustment, other")
	}
	var parentID *uuid.UUID
	if strings.TrimSpace(req.ParentCategoryID) != "" {
		pid, err := uuid.Parse(strings.TrimSpace(req.ParentCategoryID))
		if err != nil {
			v.Add("parent_category_id", "must be a valid UUID")
		} else {
			parentID = &pid
		}
	}
	if err := v.Err(); err != nil {
		return CategoryDTO{}, err
	}
	icon := strings.TrimSpace(req.Icon)
	if icon == "" {
		icon = "tag"
	}
	slug := makeSlug(req.Slug, name)

	var out CategoryDTO
	err = s.store.RunTx(ctx, func(_ pgx.Tx, q *walletdb.Queries) error {
		if parentID != nil {
			if _, pErr := q.GetCategoryByID(ctx, walletdb.GetCategoryByIDParams{ID: *parentID, TenantID: &tenantID}); pErr != nil {
				if errors.Is(pErr, pgx.ErrNoRows) {
					return ErrCategoryNotFound
				}
				return pErr
			}
		}
		row, err := q.CreateCustomCategory(ctx, walletdb.CreateCustomCategoryParams{
			TenantID:         &tenantID,
			Slug:             slug,
			Name:             name,
			Description:      strings.TrimSpace(req.Description),
			ParentCategoryID: parentID,
			CategoryType:     catType,
			Icon:             icon,
		})
		if err != nil {
			if strings.Contains(err.Error(), "23505") {
				return fmt.Errorf("%w: category slug %q already exists for tenant", apperr.ErrConflict, slug)
			}
			return err
		}
		out = row
		return nil
	})
	return out, err
}

// UpdateCategory updates an existing tenant-owned custom category.
func (s *Service) UpdateCategory(ctx context.Context, actor Actor, categoryID uuid.UUID, req UpdateCategoryRequest) (CategoryDTO, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, req.TenantID, PermCategoryManage)
	if err != nil {
		return CategoryDTO{}, err
	}
	var nameVal, descVal, iconVal string
	if req.Name != nil {
		nameVal = strings.TrimSpace(*req.Name)
		if nameVal == "" || len(nameVal) > 80 {
			var v apperr.ValidationError
			v.Add("name", "must be between 1 and 80 characters")
			return CategoryDTO{}, v.Err()
		}
	}
	if req.Description != nil {
		descVal = strings.TrimSpace(*req.Description)
	}
	if req.Icon != nil {
		iconVal = strings.TrimSpace(*req.Icon)
	}
	if err := ValidateNoSensitiveData(nameVal, descVal); err != nil {
		return CategoryDTO{}, err
	}

	var out CategoryDTO
	err = s.store.RunTx(ctx, func(_ pgx.Tx, q *walletdb.Queries) error {
		cur, err := q.GetCategoryByID(ctx, walletdb.GetCategoryByIDParams{ID: categoryID, TenantID: &tenantID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrCategoryNotFound
		}
		if err != nil {
			return err
		}
		if cur.IsSystem {
			return ErrSystemImmutable
		}
		if req.Description == nil {
			descVal = cur.Description
		}
		row, err := q.UpdateCustomCategory(ctx, walletdb.UpdateCustomCategoryParams{
			Name:        nameVal,
			Description: descVal,
			Icon:        iconVal,
			ID:          categoryID,
			TenantID:    &tenantID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrCategoryNotFound
		}
		out = row
		return err
	})
	return out, err
}

// ArchiveCategory soft-archives a custom category while preserving historical assignments.
func (s *Service) ArchiveCategory(ctx context.Context, actor Actor, tenantIDRaw string, categoryID uuid.UUID) (CategoryDTO, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, tenantIDRaw, PermCategoryManage)
	if err != nil {
		return CategoryDTO{}, err
	}
	var out CategoryDTO
	err = s.store.RunTx(ctx, func(_ pgx.Tx, q *walletdb.Queries) error {
		cur, err := q.GetCategoryByID(ctx, walletdb.GetCategoryByIDParams{ID: categoryID, TenantID: &tenantID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrCategoryNotFound
		}
		if err != nil {
			return err
		}
		if cur.IsSystem {
			return ErrSystemImmutable
		}
		row, err := q.ArchiveCustomCategory(ctx, walletdb.ArchiveCustomCategoryParams{
			ID:       categoryID,
			TenantID: &tenantID,
		})
		out = row
		return err
	})
	return out, err
}

// ListRules returns categorization rules visible to the tenant (tenant custom + system rules).
func (s *Service) ListRules(ctx context.Context, actor Actor, tenantIDRaw string, includeInactive bool) ([]CategorizationRuleDTO, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, tenantIDRaw, PermCategoryRead)
	if err != nil {
		return nil, err
	}
	return walletdb.New(s.store.Reports()).ListCategorizationRulesForTenant(ctx, walletdb.ListCategorizationRulesForTenantParams{
		TenantID:        &tenantID,
		IncludeInactive: includeInactive,
	})
}

// CreateRule adds a deterministic tenant categorization rule.
func (s *Service) CreateRule(ctx context.Context, actor Actor, req CreateRuleRequest) (CategorizationRuleDTO, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, req.TenantID, PermCategoryManage)
	if err != nil {
		return CategorizationRuleDTO{}, err
	}
	if err := ValidateNoSensitiveData(req.Name, req.MatchDescriptionContains, req.MatchMetadataValue); err != nil {
		return CategorizationRuleDTO{}, err
	}
	var v apperr.ValidationError
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 120 {
		v.Add("name", "must be between 1 and 120 characters")
	}
	catID, err := uuid.Parse(strings.TrimSpace(req.CategoryID))
	if err != nil {
		v.Add("category_id", "must be a valid UUID")
	}
	var matchMerch *uuid.UUID
	if strings.TrimSpace(req.MatchMerchantID) != "" {
		mid, err := uuid.Parse(strings.TrimSpace(req.MatchMerchantID))
		if err != nil {
			v.Add("match_merchant_id", "must be a valid UUID")
		} else {
			matchMerch = &mid
		}
	}
	priority := req.Priority
	if priority == 0 {
		priority = 100
	}
	if priority < 1 || priority > 10000 {
		v.Add("priority", "must be between 1 and 10000")
	}
	conf := req.ConfidenceBps
	if conf == 0 {
		conf = 9200
	}
	if conf < 1 || conf > 10000 {
		v.Add("confidence_bps", "must be between 1 and 10000")
	}
	hasCriterion := matchMerch != nil ||
		strings.TrimSpace(req.MatchMCC) != "" ||
		strings.TrimSpace(req.MatchSourceType) != "" ||
		strings.TrimSpace(req.MatchPaymentMethod) != "" ||
		strings.TrimSpace(req.MatchDescriptionContains) != "" ||
		(strings.TrimSpace(req.MatchMetadataKey) != "" && strings.TrimSpace(req.MatchMetadataValue) != "")
	if !hasCriterion {
		v.Add("match", "at least one deterministic matching predicate is required")
	}
	if err := v.Err(); err != nil {
		return CategorizationRuleDTO{}, err
	}

	var out CategorizationRuleDTO
	err = s.store.RunTx(ctx, func(_ pgx.Tx, q *walletdb.Queries) error {
		cat, cErr := q.GetCategoryByID(ctx, walletdb.GetCategoryByIDParams{ID: catID, TenantID: &tenantID})
		if errors.Is(cErr, pgx.ErrNoRows) {
			return ErrCategoryNotFound
		}
		if cErr != nil {
			return cErr
		}
		if !cat.IsActive {
			return fmt.Errorf("%w: target category is archived", apperr.ErrConflict)
		}
		row, err := q.CreateCategorizationRule(ctx, walletdb.CreateCategorizationRuleParams{
			TenantID:                 &tenantID,
			Name:                     name,
			CategoryID:               catID,
			Priority:                 priority,
			MatchMerchantID:          matchMerch,
			MatchMcc:                 strings.TrimSpace(req.MatchMCC),
			MatchSourceType:          strings.ToLower(strings.TrimSpace(req.MatchSourceType)),
			MatchPaymentMethod:       strings.ToLower(strings.TrimSpace(req.MatchPaymentMethod)),
			MatchDescriptionContains: strings.ToLower(strings.TrimSpace(req.MatchDescriptionContains)),
			MatchMetadataKey:         strings.TrimSpace(req.MatchMetadataKey),
			MatchMetadataValue:       strings.TrimSpace(req.MatchMetadataValue),
			ConfidenceBps:            conf,
			CreatedBy:                actor.UserID.String(),
		})
		out = row
		return err
	})
	return out, err
}

// UpdateRule updates a tenant-owned rule (system rules are immutable).
func (s *Service) UpdateRule(ctx context.Context, actor Actor, ruleID uuid.UUID, req UpdateRuleRequest) (CategorizationRuleDTO, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, req.TenantID, PermCategoryManage)
	if err != nil {
		return CategorizationRuleDTO{}, err
	}
	var nameVal string
	if req.Name != nil {
		nameVal = strings.TrimSpace(*req.Name)
		if err := ValidateNoSensitiveData(nameVal); err != nil {
			return CategorizationRuleDTO{}, err
		}
	}
	var catIDPtr *uuid.UUID
	if req.CategoryID != nil {
		cid, err := uuid.Parse(strings.TrimSpace(*req.CategoryID))
		if err != nil {
			var v apperr.ValidationError
			v.Add("category_id", "must be a valid UUID")
			return CategorizationRuleDTO{}, v.Err()
		}
		catIDPtr = &cid
	}
	var out CategorizationRuleDTO
	err = s.store.RunTx(ctx, func(_ pgx.Tx, q *walletdb.Queries) error {
		cur, err := q.GetCategorizationRule(ctx, walletdb.GetCategorizationRuleParams{ID: ruleID, TenantID: &tenantID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRuleNotFound
		}
		if err != nil {
			return err
		}
		if cur.TenantID == nil {
			return ErrSystemImmutable
		}
		row, err := q.UpdateCategorizationRule(ctx, walletdb.UpdateCategorizationRuleParams{
			Name:       nameVal,
			CategoryID: catIDPtr,
			Priority:   pgInt4(req.Priority),
			IsActive:   pgBool(req.IsActive),
			ID:         ruleID,
			TenantID:   &tenantID,
		})
		out = row
		return err
	})
	return out, err
}

// DeactivateRule soft-disables a tenant-owned categorization rule.
func (s *Service) DeactivateRule(ctx context.Context, actor Actor, tenantIDRaw string, ruleID uuid.UUID) (CategorizationRuleDTO, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, tenantIDRaw, PermCategoryManage)
	if err != nil {
		return CategorizationRuleDTO{}, err
	}
	var out CategorizationRuleDTO
	err = s.store.RunTx(ctx, func(_ pgx.Tx, q *walletdb.Queries) error {
		cur, err := q.GetCategorizationRule(ctx, walletdb.GetCategorizationRuleParams{ID: ruleID, TenantID: &tenantID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrRuleNotFound
		}
		if err != nil {
			return err
		}
		if cur.TenantID == nil {
			return ErrSystemImmutable
		}
		row, err := q.DeactivateCategorizationRule(ctx, walletdb.DeactivateCategorizationRuleParams{
			ID:       ruleID,
			TenantID: &tenantID,
		})
		out = row
		return err
	})
	return out, err
}

// normalizeCategoryRefType maps fact source types onto transaction_categories' CHECK domain
// ('dispute' -> 'dispute_adjustment') so dispute-open projections and category overrides work
// safely without destructive migrations against deployed databases.
func normalizeCategoryRefType(refType string) string {
	t := strings.ToLower(strings.TrimSpace(refType))
	if t == "dispute" {
		return "dispute_adjustment"
	}
	return t
}

// GetTransactionCategory returns the explainable category assignment for refID.
func (s *Service) GetTransactionCategory(ctx context.Context, actor Actor, tenantIDRaw string, refID uuid.UUID, refType string) (TransactionCategoryDTO, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, tenantIDRaw, PermCategoryRead)
	if err != nil {
		return TransactionCategoryDTO{}, err
	}
	q := walletdb.New(s.store.Reports())
	if normType := normalizeCategoryRefType(refType); normType != "" {
		row, err := q.GetTransactionCategory(ctx, walletdb.GetTransactionCategoryParams{
			TenantID:           tenantID,
			TransactionRefType: normType,
			TransactionRefID:   refID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return TransactionCategoryDTO{}, ErrFactNotFound
		}
		return row, err
	}
	row, err := q.FindTransactionCategoryByRefID(ctx, walletdb.FindTransactionCategoryByRefIDParams{
		TenantID:         tenantID,
		TransactionRefID: refID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return TransactionCategoryDTO{}, ErrFactNotFound
	}
	return row, err
}

// OverrideTransactionCategory records an explicit user override that will not be
// overwritten by future automatic rules or backfill jobs, and updates read-model category rollups.
func (s *Service) OverrideTransactionCategory(ctx context.Context, actor Actor, refID uuid.UUID, req OverrideTransactionCategoryRequest) (TransactionCategoryDTO, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, req.TenantID, PermCategoryManage)
	if err != nil {
		return TransactionCategoryDTO{}, err
	}
	if err := ValidateNoSensitiveData(req.Reason); err != nil {
		return TransactionCategoryDTO{}, err
	}
	catID, err := uuid.Parse(strings.TrimSpace(req.CategoryID))
	if err != nil {
		var v apperr.ValidationError
		v.Add("category_id", "must be a valid UUID")
		return TransactionCategoryDTO{}, v.Err()
	}

	var out TransactionCategoryDTO
	err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		cat, err := q.GetCategoryByID(ctx, walletdb.GetCategoryByIDParams{ID: catID, TenantID: &tenantID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrCategoryNotFound
		}
		if err != nil {
			return err
		}
		if !cat.IsActive {
			return fmt.Errorf("%w: target category is archived", apperr.ErrConflict)
		}

		refType := strings.TrimSpace(req.TransactionRefType)
		var oldCatID *uuid.UUID
		var factFound bool
		var fact walletdb.AnalyticsTransactionFact

		// Find matching fact row (by source_id or ledger_transaction_id) to guarantee ownership and sync rollups.
		var oldCat uuid.NullUUID
		var occurredDate time.Time
		rowsErr := tx.QueryRow(ctx, `
			SELECT id, tenant_id, actor_role, source_type, source_id, status, direction, metric_bucket,
			       amount_minor, currency, category_id, is_self_transfer, occurred_date_utc
			FROM analytics_transaction_facts
			WHERE tenant_id = $1 AND (source_id = $2 OR ledger_transaction_id = $2)
			  AND ($3 = '' OR source_type = $3)
			ORDER BY updated_at DESC LIMIT 1
			FOR UPDATE`, tenantID, refID, refType).Scan(
			&fact.ID, &fact.TenantID, &fact.ActorRole, &fact.SourceType, &fact.SourceID,
			&fact.Status, &fact.Direction, &fact.MetricBucket, &fact.AmountMinor, &fact.Currency,
			&oldCat, &fact.IsSelfTransfer, &occurredDate,
		)
		if rowsErr == nil {
			factFound = true
			if refType == "" {
				refType = fact.SourceType
			}
			refID = fact.SourceID
			if oldCat.Valid {
				c := oldCat.UUID
				oldCatID = &c
			}
		} else if !errors.Is(rowsErr, pgx.ErrNoRows) {
			return rowsErr
		}
		if !factFound && refType == "" {
			refType = "payment"
		}

		explanation := fmt.Sprintf("Manual user override to %s", cat.Name)
		if strings.TrimSpace(req.Reason) != "" {
			explanation += ": " + strings.TrimSpace(req.Reason)
		}

		saved, err := q.SetTransactionCategoryOverride(ctx, walletdb.SetTransactionCategoryOverrideParams{
			TenantID:           tenantID,
			TransactionRefType: normalizeCategoryRefType(refType),
			TransactionRefID:   refID,
			CategoryID:         catID,
			Explanation:        explanation,
			OverriddenBy:       &actor.UserID,
		})
		if err != nil {
			return err
		}
		out = saved

		if factFound {
			if err := q.UpdateAnalyticsFactCategory(ctx, walletdb.UpdateAnalyticsFactCategoryParams{
				CategoryID: &catID,
				TenantID:   tenantID,
				SourceType: fact.SourceType,
				SourceID:   fact.SourceID,
			}); err != nil {
				return err
			}
			if fact.Status == "completed" && !fact.IsSelfTransfer && (fact.Direction == "outflow" || fact.MetricBucket == "refund") {
				var grossDelta, refDelta int64
				if fact.MetricBucket == "refund" {
					refDelta = fact.AmountMinor
				} else {
					grossDelta = fact.AmountMinor
				}
				if oldCatID != nil && *oldCatID != catID {
					if err := q.UpsertCategorySpendingDelta(ctx, walletdb.UpsertCategorySpendingDeltaParams{
						MetricDate:         pgDate(occurredDate),
						TenantID:           tenantID,
						ActorRole:          fact.ActorRole,
						CategoryID:         *oldCatID,
						Currency:           fact.Currency,
						GrossSpendingMinor: -grossDelta,
						RefundOffsetMinor:  -refDelta,
						TxCount:            -1,
					}); err != nil {
						return err
					}
					if err := q.UpsertCategorySpendingDelta(ctx, walletdb.UpsertCategorySpendingDeltaParams{
						MetricDate:         pgDate(occurredDate),
						TenantID:           tenantID,
						ActorRole:          fact.ActorRole,
						CategoryID:         catID,
						Currency:           fact.Currency,
						GrossSpendingMinor: grossDelta,
						RefundOffsetMinor:  refDelta,
						TxCount:            1,
					}); err != nil {
						return err
					}
				}
			}
		}
		metricCategorizations.WithLabelValues("user_override").Inc()
		return nil
	})
	return out, err
}

// EvaluateAndPersistCategory runs the deterministic 5-tier precedence pipeline inside q/tx,
// respecting any pre-existing user_overridden assignment cleanly.
func (s *Service) EvaluateAndPersistCategory(
	ctx context.Context,
	q *walletdb.Queries,
	in SanitizedClassifyInput,
	refType string,
	refID uuid.UUID,
	rawMeta json.RawMessage,
) (uuid.UUID, string, error) {
	storageRefType := normalizeCategoryRefType(refType)

	// Tier 1: Preserve existing manual user override unconditionally.
	existing, err := q.GetTransactionCategory(ctx, walletdb.GetTransactionCategoryParams{
		TenantID:           in.TenantID,
		TransactionRefType: storageRefType,
		TransactionRefID:   refID,
	})
	if err == nil && existing.UserOverridden {
		return existing.CategoryID, "user_override", nil
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return CatOther, "uncategorized", err
	}

	rules, err := q.ListCategorizationRulesForTenant(ctx, walletdb.ListCategorizationRulesForTenantParams{
		TenantID:        &in.TenantID,
		IncludeInactive: false,
	})
	if err != nil {
		return CatOther, "uncategorized", err
	}

	var metaMap map[string]any
	if len(rawMeta) > 0 {
		_ = json.Unmarshal(rawMeta, &metaMap)
	}

	// Tier 2: Tenant-defined rules (priority order).
	for _, r := range rules {
		if r.TenantID == nil {
			continue
		}
		if ruleMatches(r, in, metaMap) {
			return s.saveAutoCategory(ctx, q, in.TenantID, storageRefType, refID, r.CategoryID, "tenant_rule", &r.ID, r.ConfidenceBps, "Matched tenant rule: "+r.Name)
		}
	}

	// Tier 3: Verified merchant classification.
	if in.MerchantID != uuid.Nil {
		vm, vErr := q.GetVerifiedMerchantClassification(ctx, in.MerchantID)
		if vErr == nil {
			return s.saveAutoCategory(ctx, q, in.TenantID, storageRefType, refID, vm.CategoryID, "verified_merchant", nil, vm.ConfidenceBps, "Matched verified merchant classification: "+vm.MerchantDisplayName)
		}
	}

	// Tier 4: Deterministic system rules.
	for _, r := range rules {
		if r.TenantID != nil {
			continue
		}
		if ruleMatches(r, in, metaMap) {
			return s.saveAutoCategory(ctx, q, in.TenantID, storageRefType, refID, r.CategoryID, "system_rule", &r.ID, r.ConfidenceBps, "Matched system rule: "+r.Name)
		}
	}

	// Tier 5: Optional privacy-safe AI fallback (strictly opt-in & redacted).
	if s.ai != nil && s.ai.Enabled() {
		pref, pErr := q.GetTenantAnalyticsPreference(ctx, in.TenantID)
		if pErr == nil && pref.AiCategorizationEnabled {
			if aiRes, aErr := s.ai.Classify(ctx, in); aErr == nil && aiRes.CategorySlug != "" {
				if cat, cErr := q.GetCategoryBySystemSlug(ctx, aiRes.CategorySlug); cErr == nil && cat.IsActive {
					return s.saveAutoCategory(ctx, q, in.TenantID, storageRefType, refID, cat.ID, "ai_classifier", nil, aiRes.ConfidenceBps, aiRes.Explanation)
				}
			}
		}
	}

	// Tier 6: Explicit uncategorized default ('Other').
	return s.saveAutoCategory(ctx, q, in.TenantID, storageRefType, refID, CatOther, "uncategorized", nil, 0, "No matching rule; assigned default Other category")
}

func (s *Service) saveAutoCategory(
	ctx context.Context,
	q *walletdb.Queries,
	tenantID uuid.UUID,
	refType string,
	refID uuid.UUID,
	catID uuid.UUID,
	source string,
	ruleID *uuid.UUID,
	confidence int32,
	explanation string,
) (uuid.UUID, string, error) {
	row, err := q.UpsertTransactionCategoryAuto(ctx, walletdb.UpsertTransactionCategoryAutoParams{
		TenantID:           tenantID,
		TransactionRefType: refType,
		TransactionRefID:   refID,
		CategoryID:         catID,
		Source:             source,
		RuleID:             ruleID,
		ConfidenceBps:      confidence,
		Explanation:        explanation,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// Existing row has user_overridden = true; fetch and preserve it untouched.
		cur, gErr := q.GetTransactionCategory(ctx, walletdb.GetTransactionCategoryParams{
			TenantID:           tenantID,
			TransactionRefType: refType,
			TransactionRefID:   refID,
		})
		if gErr == nil {
			return cur.CategoryID, cur.Source, nil
		}
	}
	if err != nil {
		return catID, source, err
	}
	metricCategorizations.WithLabelValues(source).Inc()
	return row.CategoryID, row.Source, nil
}

func ruleMatches(r CategorizationRuleDTO, in SanitizedClassifyInput, meta map[string]any) bool {
	if r.MatchMerchantID != nil && *r.MatchMerchantID != in.MerchantID {
		return false
	}
	if r.MatchMcc != "" && !strings.EqualFold(r.MatchMcc, in.MCC) {
		return false
	}
	if r.MatchSourceType != "" && !strings.EqualFold(r.MatchSourceType, in.SourceType) {
		return false
	}
	if r.MatchPaymentMethod != "" && !strings.EqualFold(r.MatchPaymentMethod, in.PaymentMethod) {
		return false
	}
	if r.MatchDescriptionContains != "" {
		if !strings.Contains(strings.ToLower(in.Description), strings.ToLower(r.MatchDescriptionContains)) {
			return false
		}
	}
	if r.MatchMetadataKey != "" {
		if meta == nil {
			return false
		}
		v, ok := meta[r.MatchMetadataKey]
		if !ok || !strings.EqualFold(fmt.Sprint(v), r.MatchMetadataValue) {
			return false
		}
	}
	return true
}
