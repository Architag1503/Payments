package escrow

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/fiston-user/payments/internal/approval"
	"github.com/fiston-user/payments/internal/checkout"
	"github.com/fiston-user/payments/internal/fx"
	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/platform/audit"
	"github.com/fiston-user/payments/internal/platform/httpx"
	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/fiston-user/payments/internal/platform/telemetry"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/routing"
	"github.com/fiston-user/payments/internal/wallet"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// Config configures the Milestone 6 Escrow & Split Payments Service.
type Config struct {
	WalletStore   *wallet.Store
	WalletService *wallet.Service
	Checkout      *checkout.Service
	Providers     *provider.Registry
	Router        *routing.Service
	Keys          *idempotency.Store
	Now           func() time.Time
	LeaseDuration time.Duration
	RetrySchedule []time.Duration
	Logger        *slog.Logger
}

// Service owns Beneficiaries, Split Configurations, Escrow Arrangements, Ledger-Backed
// Holds, Releases, Refunds, Disputes, and Payout Orchestration.
type Service struct {
	store         *wallet.Store
	wallet        *wallet.Service
	checkout      *checkout.Service
	providers     *provider.Registry
	router        *routing.Service
	keys          *idempotency.Store
	approvals     *approval.Service
	leaseDuration time.Duration
	retrySchedule []time.Duration
	logger        *slog.Logger

	clockMu sync.RWMutex
	nowFn   func() time.Time
}

// NewService constructs an escrow Service.
func NewService(cfg Config) *Service {
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	lease := cfg.LeaseDuration
	if lease <= 0 {
		lease = 30 * time.Second
	}
	sched := cfg.RetrySchedule
	if len(sched) == 0 {
		sched = []time.Duration{5 * time.Second, 30 * time.Second, 2 * time.Minute, 10 * time.Minute, 30 * time.Minute}
	}
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	reg := cfg.Providers
	if reg == nil && cfg.Router != nil {
		reg = cfg.Router.Registry()
	}
	return &Service{
		store:         cfg.WalletStore,
		wallet:        cfg.WalletService,
		checkout:      cfg.Checkout,
		providers:     reg,
		router:        cfg.Router,
		keys:          cfg.Keys,
		leaseDuration: lease,
		retrySchedule: sched,
		logger:        log,
		nowFn:         nowFn,
	}
}

// SetClock replaces the clock source for deterministic expiration & timeout tests.
func (s *Service) SetClock(fn func() time.Time) {
	s.clockMu.Lock()
	defer s.clockMu.Unlock()
	if fn != nil {
		s.nowFn = fn
	}
}

func (s *Service) nowUTC() time.Time {
	s.clockMu.RLock()
	fn := s.nowFn
	s.clockMu.RUnlock()
	return fn().UTC()
}

func (s *Service) q() *walletdb.Queries { return walletdb.New(s.store.Pool()) }

func (s *Service) reportsQ() *walletdb.Queries { return walletdb.New(s.store.Reports()) }

func (s *Service) resolveMerchantWallet(ctx context.Context, merchantID uuid.UUID, currency string, requested *uuid.UUID) (wallet.Account, error) {
	asMerch := s.wallet.As(merchantID)
	if requested != nil && *requested != uuid.Nil {
		acc, err := asMerch.Wallet(ctx, *requested)
		if err != nil {
			return wallet.Account{}, err
		}
		if acc.Currency != currency {
			return wallet.Account{}, wallet.ErrCurrencyMismatch
		}
		return acc, nil
	}
	return asMerch.FindOwnerWallet(ctx, merchantID, currency)
}

// ---- Beneficiaries ----

// CreateBeneficiaryInput registers a wallet or provider-referenced split recipient.
type CreateBeneficiaryInput struct {
	DisplayName            string            `json:"display_name"`
	BeneficiaryType        string            `json:"beneficiary_type"` // merchant|partner|vendor|platform|sub_merchant
	SettlementMode         string            `json:"settlement_mode"`  // wallet|provider_payout
	WalletID               *uuid.UUID        `json:"wallet_id,omitempty"`
	Currency               string            `json:"currency"`
	ProviderCode           string            `json:"provider_code,omitempty"`
	ProviderBeneficiaryRef string            `json:"provider_beneficiary_ref,omitempty"`
	PayoutMethod           string            `json:"payout_method,omitempty"`
	KYCStatus              string            `json:"kyc_status,omitempty"`
	Metadata               map[string]string `json:"metadata,omitempty"`
}

// CreateBeneficiary validates ownership, capability & credential safety, and creates a beneficiary.
func (s *Service) CreateBeneficiary(ctx context.Context, merchantID uuid.UUID, isAdmin bool, req CreateBeneficiaryInput) (Beneficiary, error) {
	if merchantID == uuid.Nil {
		return Beneficiary{}, apperr.ErrUnauthenticated
	}
	var v apperr.ValidationError
	name := strings.TrimSpace(req.DisplayName)
	if name == "" || utf8.RuneCountInString(name) > 120 {
		v.Add("display_name", "must be between 1 and 120 characters")
	}
	bType := strings.ToLower(strings.TrimSpace(req.BeneficiaryType))
	switch bType {
	case "merchant", "partner", "vendor", "platform", "sub_merchant":
	default:
		v.Add("beneficiary_type", "must be merchant, partner, vendor, platform, or sub_merchant")
	}
	mode := strings.ToLower(strings.TrimSpace(req.SettlementMode))
	if mode != "wallet" && mode != "provider_payout" {
		v.Add("settlement_mode", "must be wallet or provider_payout")
	}
	cur := strings.ToUpper(strings.TrimSpace(req.Currency))
	if _, ok := fx.Currency(cur); !ok {
		v.Add("currency", "unsupported currency")
	}
	if err := rejectRawCredentials(req.ProviderBeneficiaryRef); err != nil {
		return Beneficiary{}, err
	}
	if err := rejectRawCredentials(req.PayoutMethod); err != nil {
		return Beneficiary{}, err
	}
	for k, val := range req.Metadata {
		if err := rejectRawCredentials(k + ":" + val); err != nil {
			return Beneficiary{}, err
		}
	}

	provCode := strings.ToLower(strings.TrimSpace(req.ProviderCode))
	provRef := strings.TrimSpace(req.ProviderBeneficiaryRef)
	payoutMethod := strings.ToLower(strings.TrimSpace(req.PayoutMethod))
	kyc := strings.ToLower(strings.TrimSpace(req.KYCStatus))
	if kyc == "" {
		if mode == "wallet" {
			kyc = "verified"
		} else {
			kyc = "pending"
		}
	}
	switch kyc {
	case "pending", "verified", "rejected", "suspended":
	default:
		v.Add("kyc_status", "must be pending, verified, rejected, or suspended")
	}

	if mode == "wallet" {
		if req.WalletID == nil || *req.WalletID == uuid.Nil {
			v.Add("wallet_id", "is required for wallet settlement_mode")
		}
	} else {
		if provCode == "" {
			v.Add("provider_code", "is required for provider_payout settlement_mode")
		}
		if provRef == "" {
			v.Add("provider_beneficiary_ref", "tokenized provider beneficiary reference is required")
		}
	}
	if err := v.Err(); err != nil {
		return Beneficiary{}, err
	}

	if mode == "wallet" {
		acc, err := s.wallet.Wallet(ctx, *req.WalletID)
		if err != nil {
			return Beneficiary{}, err
		}
		if acc.Currency != cur {
			return Beneficiary{}, wallet.ErrCurrencyMismatch
		}
		if acc.Frozen {
			return Beneficiary{}, wallet.ErrWalletFrozen
		}
		if !isAdmin && bType == "merchant" && (acc.OwnerID == nil || *acc.OwnerID != merchantID) {
			return Beneficiary{}, ErrForbiddenTenant
		}
	} else if s.providers != nil {
		caps, err := s.providers.CapabilitiesFor(ctx, provCode)
		if err != nil {
			return Beneficiary{}, err
		}
		if !caps.Enabled {
			return Beneficiary{}, fmt.Errorf("%w: provider %s is disabled", ErrUnsupportedCap, provCode)
		}
		if !caps.SupportsManagedBeneficiaries || !caps.SupportsPayouts {
			return Beneficiary{}, fmt.Errorf("%w: provider %s does not support managed beneficiaries and payouts", ErrUnsupportedCap, provCode)
		}
		// Verify / register tokenized reference via PayoutProvider when implemented.
		if prov, ok := s.providers.Get(provCode); ok {
			if pp, ok := prov.(provider.PayoutProvider); ok && kyc == "verified" {
				res, regErr := pp.CreateBeneficiaryReference(ctx, provider.BeneficiaryRegistrationRequest{
					BeneficiaryID: uuid.New(),
					MerchantID:    merchantID,
					DisplayName:   name,
					Currency:      cur,
					ExternalRef:   provRef,
					PayoutMethod:  payoutMethod,
				})
				if regErr != nil {
					return Beneficiary{}, regErr
				}
				if res.ProviderBeneficiaryRef != "" {
					provRef = res.ProviderBeneficiaryRef
				}
			}
		}
	}

	metaBytes, err := marshalMetadata(req.Metadata)
	if err != nil {
		return Beneficiary{}, err
	}
	row, err := s.q().CreateBeneficiary(ctx, walletdb.CreateBeneficiaryParams{
		MerchantID:             merchantID,
		DisplayName:            name,
		BeneficiaryType:        bType,
		SettlementMode:         mode,
		WalletID:               req.WalletID,
		Currency:               cur,
		ProviderCode:           provCode,
		ProviderBeneficiaryRef: provRef,
		PayoutMethod:           payoutMethod,
		KycStatus:              kyc,
		Status:                 "active",
		Metadata:               metaBytes,
	})
	if err != nil {
		return Beneficiary{}, err
	}
	return toBeneficiary(row), nil
}

// GetBeneficiary retrieves a beneficiary enforcing merchant isolation.
func (s *Service) GetBeneficiary(ctx context.Context, callerID uuid.UUID, isOps bool, id uuid.UUID) (Beneficiary, error) {
	row, err := s.q().GetBeneficiaryByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Beneficiary{}, ErrBeneficiaryNotFound
	}
	if err != nil {
		return Beneficiary{}, err
	}
	if !isOps && row.MerchantID != callerID {
		return Beneficiary{}, ErrBeneficiaryNotFound
	}
	return toBeneficiary(row), nil
}

// ListBeneficiaries lists beneficiaries belonging to merchantID.
func (s *Service) ListBeneficiaries(ctx context.Context, merchantID uuid.UUID, status, currency string, limit int) ([]Beneficiary, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := s.reportsQ().ListBeneficiariesByMerchant(ctx, walletdb.ListBeneficiariesByMerchantParams{
		MerchantID: merchantID,
		Status:     strings.ToLower(strings.TrimSpace(status)),
		Currency:   strings.ToUpper(strings.TrimSpace(currency)),
		PageSize:   int32(limit),
	})
	if err != nil {
		return nil, err
	}
	out := make([]Beneficiary, len(rows))
	for i, r := range rows {
		out[i] = toBeneficiary(r)
	}
	return out, nil
}

// UpdateBeneficiaryStatus activates/deactivates a beneficiary or updates KYC status (admin/ops for KYC verification).
func (s *Service) UpdateBeneficiaryStatus(ctx context.Context, callerID uuid.UUID, isOps bool, id uuid.UUID, status, kycStatus string) (Beneficiary, error) {
	row, err := s.q().GetBeneficiaryByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Beneficiary{}, ErrBeneficiaryNotFound
	}
	if err != nil {
		return Beneficiary{}, err
	}
	if !isOps && row.MerchantID != callerID {
		return Beneficiary{}, ErrBeneficiaryNotFound
	}
	st := strings.ToLower(strings.TrimSpace(status))
	if st == "" {
		st = row.Status
	}
	if st != "active" && st != "inactive" {
		var v apperr.ValidationError
		v.Add("status", "must be active or inactive")
		return Beneficiary{}, v.Err()
	}
	kyc := strings.ToLower(strings.TrimSpace(kycStatus))
	if kyc != "" {
		if kyc != "pending" && kyc != "verified" && kyc != "rejected" && kyc != "suspended" {
			var v apperr.ValidationError
			v.Add("kyc_status", "invalid kyc_status")
			return Beneficiary{}, v.Err()
		}
		// Only ops/admin or sandbox self-onboarding in dev can upgrade to verified? Allow ops/admin or merchant in sandbox.
		if !isOps && row.SettlementMode == "provider_payout" && kyc == "verified" && row.KycStatus != "verified" {
			// In sandbox environments without an external KYC callback, require explicit provider ref + merchant call is allowed only if provider is sandbox.
			if s.router != nil && s.router.Environment() == provider.EnvironmentProduction {
				return Beneficiary{}, ErrUnauthorizedAction
			}
		}
	}
	updated, err := s.q().UpdateBeneficiaryStatus(ctx, walletdb.UpdateBeneficiaryStatusParams{
		Status:     st,
		KycStatus:  kyc,
		ID:         row.ID,
		MerchantID: row.MerchantID,
	})
	if err != nil {
		return Beneficiary{}, err
	}
	return toBeneficiary(updated), nil
}

// ---- Split Configurations ----

// UpsertSplitConfigInput creates or updates a versioned split configuration.
type UpsertSplitConfigInput struct {
	Name                   string           `json:"name"`
	Description            string           `json:"description,omitempty"`
	Currency               string           `json:"currency"`
	Active                 *bool            `json:"active,omitempty"`
	PlatformFeeBps         int32            `json:"platform_fee_bps,omitempty"`
	PlatformFeeFixedMinor  int64            `json:"platform_fee_fixed_minor,omitempty"`
	PlatformFeeMode        string           `json:"platform_fee_mode,omitempty"`
	RemainderPolicy        string           `json:"remainder_policy,omitempty"`
	RemainderBeneficiaryID *uuid.UUID       `json:"remainder_beneficiary_id,omitempty"`
	RoundingMode           string           `json:"rounding_mode,omitempty"`
	EffectiveAt            *time.Time       `json:"effective_at,omitempty"`
	Rules                  []SplitRuleInput `json:"rules"`
}

// CreateSplitConfiguration validates rules and persists split_configurations + version 1 snapshot.
func (s *Service) CreateSplitConfiguration(ctx context.Context, merchantID uuid.UUID, req UpsertSplitConfigInput) (SplitConfiguration, error) {
	if merchantID == uuid.Nil {
		return SplitConfiguration{}, apperr.ErrUnauthenticated
	}
	cur := strings.ToUpper(strings.TrimSpace(req.Currency))
	name := strings.TrimSpace(req.Name)
	if name == "" {
		var v apperr.ValidationError
		v.Add("name", "is required")
		return SplitConfiguration{}, v.Err()
	}
	active := true
	if req.Active != nil {
		active = *req.Active
	}
	effAt := s.nowUTC()
	if req.EffectiveAt != nil && !req.EffectiveAt.IsZero() {
		effAt = req.EffectiveAt.UTC()
	}
	feeMode := cmpString(req.PlatformFeeMode, PlatformFeeNone)
	remPolicy := cmpString(req.RemainderPolicy, RemainderFirstPriority)
	rounding := cmpString(req.RoundingMode, RoundingFloorWithRemainder)

	var out SplitConfiguration
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		spec, err := s.buildAndValidateSpecTx(ctx, q, merchantID, uuid.Nil, 1, cur, req.PlatformFeeBps, req.PlatformFeeFixedMinor, feeMode, remPolicy, req.RemainderBeneficiaryID, rounding, req.Rules)
		if err != nil {
			return err
		}
		cfgRow, err := q.CreateSplitConfiguration(ctx, walletdb.CreateSplitConfigurationParams{
			MerchantID:             merchantID,
			Name:                   name,
			Description:            strings.TrimSpace(req.Description),
			Currency:               cur,
			Active:                 active,
			PlatformFeeBps:         req.PlatformFeeBps,
			PlatformFeeFixedMinor:  req.PlatformFeeFixedMinor,
			PlatformFeeMode:        feeMode,
			RemainderPolicy:        remPolicy,
			RemainderBeneficiaryID: req.RemainderBeneficiaryID,
			RoundingMode:           rounding,
			EffectiveAt:            effAt,
		})
		if err != nil {
			return err
		}
		spec.SplitConfigID = cfgRow.ID
		rulesJSON, _ := json.Marshal(spec.Rules)
		if _, err := q.InsertSplitConfigurationVersion(ctx, walletdb.InsertSplitConfigurationVersionParams{
			SplitConfigID:          cfgRow.ID,
			Version:                1,
			Currency:               cur,
			PlatformFeeBps:         req.PlatformFeeBps,
			PlatformFeeFixedMinor:  req.PlatformFeeFixedMinor,
			PlatformFeeMode:        feeMode,
			RemainderPolicy:        remPolicy,
			RemainderBeneficiaryID: req.RemainderBeneficiaryID,
			RoundingMode:           rounding,
			RulesSnapshot:          rulesJSON,
			Active:                 active,
			EffectiveAt:            effAt,
			CreatedBy:              merchantID.String(),
		}); err != nil {
			return err
		}
		summaries, err := insertSplitRulesTx(ctx, q, cfgRow.ID, 1, req.Rules)
		if err != nil {
			return err
		}
		out = toSplitConfig(cfgRow, summaries)
		return nil
	})
	return out, err
}

// UpdateSplitConfiguration creates an immutable new version (current_version + 1) while preserving past versions.
func (s *Service) UpdateSplitConfiguration(ctx context.Context, merchantID, configID uuid.UUID, req UpsertSplitConfigInput) (SplitConfiguration, error) {
	var (
		out   SplitConfiguration
		gated *approval.ApprovalRequiredError
	)
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		curRow, err := q.LockSplitConfigurationByID(ctx, configID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && curRow.MerchantID != merchantID) {
			return ErrSplitConfigNotFound
		}
		if err != nil {
			return err
		}
		cur := curRow.Currency
		if strings.TrimSpace(req.Currency) != "" && !strings.EqualFold(req.Currency, curRow.Currency) {
			return fmt.Errorf("%w: split configuration currency cannot be changed after creation", ErrInvalidSplitConfig)
		}
		name := cmpString(strings.TrimSpace(req.Name), curRow.Name)
		desc := curRow.Description
		if req.Description != "" {
			desc = strings.TrimSpace(req.Description)
		}
		active := curRow.Active
		if req.Active != nil {
			active = *req.Active
		}
		feeMode := cmpString(req.PlatformFeeMode, curRow.PlatformFeeMode)
		remPolicy := cmpString(req.RemainderPolicy, curRow.RemainderPolicy)
		rounding := cmpString(req.RoundingMode, curRow.RoundingMode)
		remBen := req.RemainderBeneficiaryID
		if remBen == nil && curRow.RemainderBeneficiaryID != nil {
			remBen = curRow.RemainderBeneficiaryID
		}
		effAt := s.nowUTC()
		if req.EffectiveAt != nil && !req.EffectiveAt.IsZero() {
			effAt = req.EffectiveAt.UTC()
		}
		nextVer := curRow.CurrentVersion + 1

		spec, err := s.buildAndValidateSpecTx(ctx, q, merchantID, curRow.ID, nextVer, cur, req.PlatformFeeBps, req.PlatformFeeFixedMinor, feeMode, remPolicy, remBen, rounding, req.Rules)
		if err != nil {
			return err
		}

		if s.approvals != nil && !approval.IsApprovalBypassed(ctx) {
			idKey := approval.IdempotencyKeyFromContext(ctx, fmt.Sprintf("split-config:%s:v%d", curRow.ID, nextVer))
			ar, gErr := s.approvals.CheckOrGateTx(ctx, tx, q, approval.CheckGateInput{
				MerchantID:      merchantID,
				ActorID:         merchantID,
				OperationType:   approval.OpSplitConfigChange,
				TargetType:      "split_configuration",
				TargetID:        curRow.ID,
				AmountMinor:     0,
				Currency:        cur,
				CanonicalParams: req,
				IdempotencyKey:  idKey,
				Reason:          fmt.Sprintf("update split config %s to v%d", name, nextVer),
			})
			if gErr != nil {
				return gErr
			}
			if ar != nil {
				gated = ar
				return nil
			}
		}
		updated, err := q.UpdateSplitConfigurationHeader(ctx, walletdb.UpdateSplitConfigurationHeaderParams{
			Name:                   name,
			Description:            desc,
			Active:                 active,
			PlatformFeeBps:         req.PlatformFeeBps,
			PlatformFeeFixedMinor:  req.PlatformFeeFixedMinor,
			PlatformFeeMode:        feeMode,
			RemainderPolicy:        remPolicy,
			RemainderBeneficiaryID: remBen,
			RoundingMode:           rounding,
			EffectiveAt:            effAt,
			ID:                     curRow.ID,
			MerchantID:             merchantID,
		})
		if err != nil {
			return err
		}
		rulesJSON, _ := json.Marshal(spec.Rules)
		if _, err := q.InsertSplitConfigurationVersion(ctx, walletdb.InsertSplitConfigurationVersionParams{
			SplitConfigID:          updated.ID,
			Version:                updated.CurrentVersion,
			Currency:               cur,
			PlatformFeeBps:         req.PlatformFeeBps,
			PlatformFeeFixedMinor:  req.PlatformFeeFixedMinor,
			PlatformFeeMode:        feeMode,
			RemainderPolicy:        remPolicy,
			RemainderBeneficiaryID: remBen,
			RoundingMode:           rounding,
			RulesSnapshot:          rulesJSON,
			Active:                 active,
			EffectiveAt:            effAt,
			CreatedBy:              merchantID.String(),
		}); err != nil {
			return err
		}
		summaries, err := insertSplitRulesTx(ctx, q, updated.ID, updated.CurrentVersion, req.Rules)
		if err != nil {
			return err
		}
		out = toSplitConfig(updated, summaries)
		return nil
	})
	if err != nil {
		return SplitConfiguration{}, err
	}
	if gated != nil {
		return SplitConfiguration{}, gated
	}
	return out, nil
}

// GetSplitConfiguration returns split configuration and its rules/versions for an owning merchant or ops.
func (s *Service) GetSplitConfiguration(ctx context.Context, callerID uuid.UUID, isOps bool, id uuid.UUID) (SplitConfiguration, []walletdb.SplitConfigurationVersion, error) {
	row, err := s.q().GetSplitConfigurationByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return SplitConfiguration{}, nil, ErrSplitConfigNotFound
	}
	if err != nil {
		return SplitConfiguration{}, nil, err
	}
	if !isOps && row.MerchantID != callerID {
		return SplitConfiguration{}, nil, ErrSplitConfigNotFound
	}
	rules, err := s.q().ListSplitConfigurationRules(ctx, walletdb.ListSplitConfigurationRulesParams{
		SplitConfigID: row.ID,
		Version:       row.CurrentVersion,
	})
	if err != nil {
		return SplitConfiguration{}, nil, err
	}
	versions, err := s.q().ListSplitConfigurationVersions(ctx, row.ID)
	if err != nil {
		return SplitConfiguration{}, nil, err
	}
	sums := make([]SplitRuleSummary, len(rules))
	for i, r := range rules {
		sums[i] = SplitRuleSummary{
			ID:               r.ID,
			BeneficiaryID:    r.BeneficiaryID,
			AllocationType:   r.AllocationType,
			PercentageBps:    r.PercentageBps,
			PercentageExact:  r.PercentageExact,
			FixedAmountMinor: r.FixedAmountMinor,
			Priority:         r.Priority,
		}
	}
	return toSplitConfig(row, sums), versions, nil
}

// ListSplitConfigurations lists split configurations for merchantID.
func (s *Service) ListSplitConfigurations(ctx context.Context, merchantID uuid.UUID, activeOnly bool, currency string, limit int) ([]SplitConfiguration, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := s.reportsQ().ListSplitConfigurationsByMerchant(ctx, walletdb.ListSplitConfigurationsByMerchantParams{
		MerchantID: merchantID,
		ActiveOnly: activeOnly,
		Currency:   strings.ToUpper(strings.TrimSpace(currency)),
		PageSize:   int32(limit),
	})
	if err != nil {
		return nil, err
	}
	out := make([]SplitConfiguration, len(rows))
	for i, r := range rows {
		out[i] = toSplitConfig(r, nil)
	}
	return out, nil
}

// PreviewSplitAllocation calculates a deterministic allocation preview without persisting changes.
func (s *Service) PreviewSplitAllocation(ctx context.Context, callerID uuid.UUID, isOps bool, configID uuid.UUID, version *int32, grossAmount int64) (SplitCalculationResult, error) {
	row, err := s.q().GetSplitConfigurationByID(ctx, configID)
	if errors.Is(err, pgx.ErrNoRows) {
		return SplitCalculationResult{}, ErrSplitConfigNotFound
	}
	if err != nil {
		return SplitCalculationResult{}, err
	}
	if !isOps && row.MerchantID != callerID {
		return SplitCalculationResult{}, ErrSplitConfigNotFound
	}
	ver := row.CurrentVersion
	if version != nil && *version > 0 {
		ver = *version
	}
	spec, err := s.loadSplitSpec(ctx, s.q(), row.ID, ver, uuid.Nil)
	if err != nil {
		return SplitCalculationResult{}, err
	}
	return CalculateSplit(spec, grossAmount)
}

// AttachSplitToPaymentLink binds an active split configuration version to a merchant payment link.
func (s *Service) AttachSplitToPaymentLink(ctx context.Context, merchantID, linkID, splitConfigID uuid.UUID) (walletdb.PaymentLink, error) {
	cfg, err := s.q().GetSplitConfigurationByID(ctx, splitConfigID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && cfg.MerchantID != merchantID) {
		return walletdb.PaymentLink{}, ErrSplitConfigNotFound
	}
	if err != nil {
		return walletdb.PaymentLink{}, err
	}
	if !cfg.Active {
		return walletdb.PaymentLink{}, fmt.Errorf("%w: split configuration is inactive", ErrInvalidSplitConfig)
	}
	link, err := s.q().GetPaymentLinkByID(ctx, linkID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && link.MerchantID != merchantID) {
		return walletdb.PaymentLink{}, checkout.ErrPaymentLinkNotFound
	}
	if err != nil {
		return walletdb.PaymentLink{}, err
	}
	if link.Currency != cfg.Currency {
		return walletdb.PaymentLink{}, wallet.ErrCurrencyMismatch
	}
	ver := cfg.CurrentVersion
	return s.q().AttachSplitConfigToPaymentLink(ctx, walletdb.AttachSplitConfigToPaymentLinkParams{
		SplitConfigID:      &cfg.ID,
		SplitConfigVersion: pgInt4Val(ver),
		ID:                 link.ID,
		MerchantID:         merchantID,
	})
}

func (s *Service) buildAndValidateSpecTx(
	ctx context.Context, q *walletdb.Queries,
	merchantID, cfgID uuid.UUID, ver int32, currency string,
	feeBps int32, feeFixed int64, feeMode, remPolicy string, remBenID *uuid.UUID, rounding string,
	rules []SplitRuleInput,
) (SplitSpec, error) {
	specRules := make([]SplitSpecRule, 0, len(rules))
	for _, r := range rules {
		ben, err := q.GetBeneficiaryByID(ctx, r.BeneficiaryID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && ben.MerchantID != merchantID) {
			return SplitSpec{}, fmt.Errorf("%w: beneficiary %s", ErrBeneficiaryNotFound, r.BeneficiaryID)
		}
		if err != nil {
			return SplitSpec{}, err
		}
		if ben.Status != "active" {
			return SplitSpec{}, fmt.Errorf("%w: beneficiary %s is inactive", ErrBeneficiaryIneligible, ben.ID)
		}
		if ben.Currency != currency {
			return SplitSpec{}, fmt.Errorf("%w: beneficiary %s currency %s != %s", ErrInvalidSplitConfig, ben.ID, ben.Currency, currency)
		}
		pri := r.Priority
		if pri <= 0 {
			pri = 100
		}
		specRules = append(specRules, SplitSpecRule{
			BeneficiaryID:    ben.ID,
			BeneficiaryType:  ben.BeneficiaryType,
			SettlementMode:   ben.SettlementMode,
			TargetWalletID:   ben.WalletID,
			Currency:         ben.Currency,
			AllocationType:   strings.ToLower(strings.TrimSpace(r.AllocationType)),
			PercentageBps:    r.PercentageBps,
			PercentageExact:  strings.TrimSpace(r.PercentageExact),
			FixedAmountMinor: r.FixedAmountMinor,
			Priority:         pri,
		})
	}
	spec := SplitSpec{
		SplitConfigID:          cfgID,
		Version:                ver,
		Currency:               currency,
		PlatformFeeBps:         feeBps,
		PlatformFeeFixedMinor:  feeFixed,
		PlatformFeeMode:        feeMode,
		RemainderPolicy:        remPolicy,
		RemainderBeneficiaryID: remBenID,
		RoundingMode:           rounding,
		Rules:                  specRules,
	}
	if err := ValidateSplitSpec(spec); err != nil {
		return SplitSpec{}, err
	}
	return spec, nil
}

func insertSplitRulesTx(ctx context.Context, q *walletdb.Queries, cfgID uuid.UUID, ver int32, rules []SplitRuleInput) ([]SplitRuleSummary, error) {
	out := make([]SplitRuleSummary, 0, len(rules))
	for _, r := range rules {
		pri := r.Priority
		if pri <= 0 {
			pri = 100
		}
		row, err := q.InsertSplitConfigurationRule(ctx, walletdb.InsertSplitConfigurationRuleParams{
			SplitConfigID:    cfgID,
			Version:          ver,
			BeneficiaryID:    r.BeneficiaryID,
			AllocationType:   strings.ToLower(strings.TrimSpace(r.AllocationType)),
			PercentageBps:    r.PercentageBps,
			PercentageExact:  strings.TrimSpace(r.PercentageExact),
			FixedAmountMinor: r.FixedAmountMinor,
			Priority:         pri,
		})
		if err != nil {
			return nil, err
		}
		out = append(out, SplitRuleSummary{
			ID:               row.ID,
			BeneficiaryID:    row.BeneficiaryID,
			AllocationType:   row.AllocationType,
			PercentageBps:    row.PercentageBps,
			PercentageExact:  row.PercentageExact,
			FixedAmountMinor: row.FixedAmountMinor,
			Priority:         row.Priority,
		})
	}
	return out, nil
}

func (s *Service) loadSplitSpec(ctx context.Context, q *walletdb.Queries, cfgID uuid.UUID, ver int32, merchantWalletID uuid.UUID) (SplitSpec, error) {
	verRow, err := q.GetSplitConfigurationVersion(ctx, walletdb.GetSplitConfigurationVersionParams{
		SplitConfigID: cfgID,
		Version:       ver,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return SplitSpec{}, ErrSplitConfigNotFound
	}
	if err != nil {
		return SplitSpec{}, err
	}
	var rules []SplitSpecRule
	if err := json.Unmarshal(verRow.RulesSnapshot, &rules); err != nil || len(rules) == 0 {
		dbRules, rErr := q.ListSplitConfigurationRules(ctx, walletdb.ListSplitConfigurationRulesParams{
			SplitConfigID: cfgID,
			Version:       ver,
		})
		if rErr != nil {
			return SplitSpec{}, rErr
		}
		for _, r := range dbRules {
			ben, bErr := q.GetBeneficiaryByID(ctx, r.BeneficiaryID)
			if bErr != nil {
				return SplitSpec{}, bErr
			}
			rules = append(rules, SplitSpecRule{
				BeneficiaryID:    r.BeneficiaryID,
				BeneficiaryType:  ben.BeneficiaryType,
				SettlementMode:   ben.SettlementMode,
				TargetWalletID:   ben.WalletID,
				Currency:         ben.Currency,
				AllocationType:   r.AllocationType,
				PercentageBps:    r.PercentageBps,
				PercentageExact:  r.PercentageExact,
				FixedAmountMinor: r.FixedAmountMinor,
				Priority:         r.Priority,
			})
		}
	}
	return SplitSpec{
		SplitConfigID:          cfgID,
		Version:                ver,
		Currency:               verRow.Currency,
		PlatformFeeBps:         verRow.PlatformFeeBps,
		PlatformFeeFixedMinor:  verRow.PlatformFeeFixedMinor,
		PlatformFeeMode:        verRow.PlatformFeeMode,
		RemainderPolicy:        verRow.RemainderPolicy,
		RemainderBeneficiaryID: verRow.RemainderBeneficiaryID,
		RoundingMode:           verRow.RoundingMode,
		MerchantWalletID:       merchantWalletID,
		Rules:                  rules,
	}, nil
}

// ---- Escrow Arrangements & Lifecycle ----

// CreateEscrowInput creates a new escrow arrangement.
type CreateEscrowInput struct {
	ExpectedAmount   int64             `json:"expected_amount"`
	Currency         string            `json:"currency"`
	MerchantWalletID *uuid.UUID        `json:"merchant_wallet_id,omitempty"`
	CustomerID       *uuid.UUID        `json:"customer_id,omitempty"`
	PayerWalletID    *uuid.UUID        `json:"payer_wallet_id,omitempty"`
	PaymentLinkID    *uuid.UUID        `json:"payment_link_id,omitempty"`
	SplitConfigID    *uuid.UUID        `json:"split_config_id,omitempty"`
	Title            string            `json:"title,omitempty"`
	Description      string            `json:"description,omitempty"`
	FundingMode      string            `json:"funding_mode,omitempty"`    // internal_ledger_hold | provider_auth_hold
	SettlementMode   string            `json:"settlement_mode,omitempty"` // paynest_orchestrated | provider_split
	AutoHold         *bool             `json:"auto_hold,omitempty"`
	ReleaseCondition string            `json:"release_condition,omitempty"`
	ExpiresAt        *time.Time        `json:"expires_at,omitempty"`
	Metadata         map[string]string `json:"metadata,omitempty"`
}

// CreateEscrow creates an escrow arrangement atomically with idempotency and outbox event.
func (s *Service) CreateEscrow(
	ctx context.Context,
	merchantID uuid.UUID,
	idempotencyKey string,
	req CreateEscrowInput,
) (EscrowArrangement, bool, error) {
	if merchantID == uuid.Nil {
		return EscrowArrangement{}, false, apperr.ErrUnauthenticated
	}
	var v apperr.ValidationError
	cur := strings.ToUpper(strings.TrimSpace(req.Currency))
	if _, ok := fx.Currency(cur); !ok {
		v.Add("currency", "unsupported currency")
	} else if err := fx.ValidatePaymentAmount(cur, req.ExpectedAmount); err != nil {
		v.Add("expected_amount", err.Error())
	}
	fMode := cmpString(strings.ToLower(strings.TrimSpace(req.FundingMode)), string(FundingInternalLedgerHold))
	if fMode != string(FundingInternalLedgerHold) && fMode != string(FundingProviderAuthHold) {
		v.Add("funding_mode", "must be internal_ledger_hold or provider_auth_hold")
	}
	sMode := cmpString(strings.ToLower(strings.TrimSpace(req.SettlementMode)), string(SettlementPaynestOrchestrated))
	if sMode != string(SettlementPaynestOrchestrated) && sMode != string(SettlementProviderSplit) {
		v.Add("settlement_mode", "must be paynest_orchestrated or provider_split")
	}
	if utf8.RuneCountInString(strings.TrimSpace(req.Title)) > 120 {
		v.Add("title", "must be at most 120 characters")
	}
	if utf8.RuneCountInString(strings.TrimSpace(req.Description)) > 500 {
		v.Add("description", "must be at most 500 characters")
	}
	now := s.nowUTC()
	expAt := now.Add(7 * 24 * time.Hour)
	if req.ExpiresAt != nil {
		exp := req.ExpiresAt.UTC()
		if !exp.After(now.Add(time.Minute)) {
			v.Add("expires_at", "must be at least 1 minute in the future")
		}
		expAt = exp
	}
	if err := v.Err(); err != nil {
		return EscrowArrangement{}, false, err
	}

	merchWallet, err := s.resolveMerchantWallet(ctx, merchantID, cur, req.MerchantWalletID)
	if err != nil {
		return EscrowArrangement{}, false, err
	}
	if merchWallet.Frozen {
		return EscrowArrangement{}, false, wallet.ErrWalletFrozen
	}
	metaBytes, err := marshalMetadata(req.Metadata)
	if err != nil {
		return EscrowArrangement{}, false, err
	}
	autoHold := true
	if req.AutoHold != nil {
		autoHold = *req.AutoHold
	}
	relCond := cmpString(strings.TrimSpace(req.ReleaseCondition), "merchant_or_ops_approval")

	run := func(tx pgx.Tx) (EscrowArrangement, error) {
		q := walletdb.New(tx)
		splitID := req.SplitConfigID
		var splitVer *int32
		if req.PaymentLinkID != nil && *req.PaymentLinkID != uuid.Nil {
			link, lErr := q.GetPaymentLinkByID(ctx, *req.PaymentLinkID)
			if errors.Is(lErr, pgx.ErrNoRows) || (lErr == nil && link.MerchantID != merchantID) {
				return EscrowArrangement{}, checkout.ErrPaymentLinkNotFound
			}
			if lErr != nil {
				return EscrowArrangement{}, lErr
			}
			if link.Currency != cur || link.Amount != req.ExpectedAmount {
				return EscrowArrangement{}, wallet.ErrCurrencyMismatch
			}
			if splitID == nil && link.SplitConfigID != nil {
				splitID = link.SplitConfigID
				splitVer = toInt32Ptr(link.SplitConfigVersion)
			}
		}
		if splitID != nil && *splitID != uuid.Nil {
			cfg, sErr := q.GetSplitConfigurationByID(ctx, *splitID)
			if errors.Is(sErr, pgx.ErrNoRows) || (sErr == nil && cfg.MerchantID != merchantID) {
				return EscrowArrangement{}, ErrSplitConfigNotFound
			}
			if sErr != nil {
				return EscrowArrangement{}, sErr
			}
			if !cfg.Active {
				return EscrowArrangement{}, fmt.Errorf("%w: split configuration is inactive", ErrInvalidSplitConfig)
			}
			if cfg.Currency != cur {
				return EscrowArrangement{}, wallet.ErrCurrencyMismatch
			}
			if splitVer == nil {
				ver := cfg.CurrentVersion
				splitVer = &ver
			}
		}
		if req.PayerWalletID != nil && *req.PayerWalletID != uuid.Nil {
			pw, wErr := q.GetAccount(ctx, *req.PayerWalletID)
			if wErr != nil || pw.Kind != wallet.KindWallet {
				return EscrowArrangement{}, wallet.ErrWalletNotFound
			}
			if pw.Currency != cur {
				return EscrowArrangement{}, wallet.ErrCurrencyMismatch
			}
		}

		initStatus := string(StateCreated)
		if req.PaymentLinkID != nil && *req.PaymentLinkID != uuid.Nil {
			initStatus = string(StateAwaitingPayment)
		}
		row, err := q.CreateEscrowArrangement(ctx, walletdb.CreateEscrowArrangementParams{
			MerchantID:         merchantID,
			MerchantWalletID:   merchWallet.ID,
			CustomerID:         req.CustomerID,
			PayerWalletID:      req.PayerWalletID,
			PaymentLinkID:      req.PaymentLinkID,
			SplitConfigID:      splitID,
			SplitConfigVersion: pgInt4Ptr(splitVer),
			Title:              strings.TrimSpace(req.Title),
			Description:        strings.TrimSpace(req.Description),
			Currency:           cur,
			ExpectedAmount:     req.ExpectedAmount,
			FundingMode:        fMode,
			SettlementMode:     sMode,
			AutoHold:           autoHold,
			Status:             initStatus,
			ReleaseCondition:   relCond,
			ExpiresAt:          expAt,
			IdempotencyKey:     idempotencyKey,
			Metadata:           metaBytes,
		})
		if err != nil {
			return EscrowArrangement{}, err
		}
		_ = recordEscrowEventTx(ctx, q, row, "escrow.created", "", row.Status, "merchant", merchantID.String(), "escrow arrangement created", map[string]any{
			"funding_mode":    row.FundingMode,
			"settlement_mode": row.SettlementMode,
			"expected_amount": row.ExpectedAmount,
		}, httpx.RequestIDFrom(ctx))
		_ = wallet.EnqueueOutbox(ctx, q, walletevents.EscrowCreated, row.ID, walletevents.EscrowEvent{
			EscrowID:   row.ID,
			MerchantID: row.MerchantID,
			CustomerID: row.CustomerID,
			Status:     row.Status,
			Amount:     row.ExpectedAmount,
			Currency:   row.Currency,
		})
		return toEscrow(row), nil
	}

	if s.keys != nil && idempotencyKey != "" {
		fp, err := idempotency.Fingerprint("POST", "/v1/escrows", req)
		if err != nil {
			return EscrowArrangement{}, false, err
		}
		resp, err := s.keys.Run(ctx, idempotency.Key{
			Scope:       "escrow_create:" + merchantID.String(),
			Value:       idempotencyKey,
			Fingerprint: fp,
		}, func(tx pgx.Tx) (idempotency.Response, error) {
			created, err := run(tx)
			if err != nil {
				return idempotency.Response{}, err
			}
			return idempotency.JSON(201, created)
		})
		if err != nil {
			return EscrowArrangement{}, false, err
		}
		var out EscrowArrangement
		if err := json.Unmarshal(resp.Body, &out); err != nil {
			return EscrowArrangement{}, false, err
		}
		if !resp.Replayed {
			metricEscrowsCreated.WithLabelValues(out.Currency, out.FundingMode).Inc()
		} else {
			metricEscrowDuplicatesPrevented.WithLabelValues("idempotency_create").Inc()
		}
		return out, resp.Replayed, nil
	}

	var out EscrowArrangement
	if err := s.store.RunTx(ctx, func(tx pgx.Tx, _ *walletdb.Queries) error {
		var err error
		out, err = run(tx)
		return err
	}); err != nil {
		return EscrowArrangement{}, false, err
	}
	metricEscrowsCreated.WithLabelValues(out.Currency, out.FundingMode).Inc()
	return out, false, nil
}

// InitiateEscrowPaymentInput attaches and executes a payment funding the escrow arrangement.
type InitiateEscrowPaymentInput struct {
	PaymentMethod     string            `json:"payment_method"`
	CustomerID        *uuid.UUID        `json:"customer_id,omitempty"`
	PayerWalletID     *uuid.UUID        `json:"payer_wallet_id,omitempty"`
	Region            string            `json:"region,omitempty"`
	Scenario          string            `json:"scenario,omitempty"`
	ProviderScenarios map[string]string `json:"provider_scenarios,omitempty"`
}

// InitiateEscrowPayment initiates customer payment for an unfunded escrow arrangement
// using Paynest's shared payment & routing pipelines without duplicating orchestration.
func (s *Service) InitiateEscrowPayment(
	ctx context.Context,
	callerID uuid.UUID,
	isOps bool,
	escrowID uuid.UUID,
	idempotencyKey string,
	req InitiateEscrowPaymentInput,
) (EscrowArrangement, checkout.Payment, bool, error) {
	if callerID == uuid.Nil {
		return EscrowArrangement{}, checkout.Payment{}, false, apperr.ErrUnauthenticated
	}
	method := strings.ToLower(strings.TrimSpace(req.PaymentMethod))
	if method == "" {
		var v apperr.ValidationError
		v.Add("payment_method", "is required")
		return EscrowArrangement{}, checkout.Payment{}, false, v.Err()
	}

	// Pre-check idempotency replay against existing escrow payment before invoking providers.
	eSnap, err := s.q().GetEscrowByID(ctx, escrowID)
	if errors.Is(err, pgx.ErrNoRows) {
		return EscrowArrangement{}, checkout.Payment{}, false, ErrEscrowNotFound
	}
	if err != nil {
		return EscrowArrangement{}, checkout.Payment{}, false, err
	}
	if !isOps && eSnap.MerchantID != callerID && (eSnap.CustomerID == nil || *eSnap.CustomerID != callerID) {
		return EscrowArrangement{}, checkout.Payment{}, false, ErrEscrowNotFound
	}

	if idempotencyKey != "" {
		if existing, lookErr := s.q().GetPaymentByEscrowOpenOrSucceeded(ctx, &escrowID); lookErr == nil && existing.IdempotencyKey == idempotencyKey {
			if existing.PaymentMethod != method {
				return EscrowArrangement{}, checkout.Payment{}, false, idempotency.ErrKeyReused
			}
			return toEscrow(eSnap), toCheckoutPayment(existing), true, nil
		}
	}

	if eSnap.Status == string(StateExpired) || (!eSnap.ExpiresAt.After(s.nowUTC()) && (eSnap.Status == string(StateCreated) || eSnap.Status == string(StateAwaitingPayment))) {
		return EscrowArrangement{}, checkout.Payment{}, false, ErrEscrowExpired
	}
	if eSnap.Status != string(StateCreated) && eSnap.Status != string(StateAwaitingPayment) {
		return EscrowArrangement{}, checkout.Payment{}, false, ErrAlreadyFunded
	}

	if method == checkout.MethodPaynestWallet {
		return s.initiateEscrowWalletPayment(ctx, callerID, isOps, escrowID, idempotencyKey, req)
	}
	return s.initiateEscrowProviderPayment(ctx, callerID, isOps, escrowID, idempotencyKey, req)
}

func (s *Service) initiateEscrowWalletPayment(
	ctx context.Context,
	callerID uuid.UUID,
	isOps bool,
	escrowID uuid.UUID,
	idempotencyKey string,
	req InitiateEscrowPaymentInput,
) (EscrowArrangement, checkout.Payment, bool, error) {
	if req.PayerWalletID == nil || *req.PayerWalletID == uuid.Nil {
		var v apperr.ValidationError
		v.Add("payer_wallet_id", "is required for paynest_wallet escrow payment")
		return EscrowArrangement{}, checkout.Payment{}, false, v.Err()
	}
	payerUser := callerID
	if req.CustomerID != nil && *req.CustomerID != uuid.Nil {
		payerUser = *req.CustomerID
	}

	var outEscrow EscrowArrangement
	var outPay checkout.Payment
	var replayed bool

	run := func(tx pgx.Tx) error {
		q := walletdb.New(tx)
		e, err := q.LockEscrowByID(ctx, escrowID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrEscrowNotFound
		}
		if err != nil {
			return err
		}
		if e.Status != string(StateCreated) && e.Status != string(StateAwaitingPayment) {
			return ErrAlreadyFunded
		}
		if !e.ExpiresAt.After(s.nowUTC()) {
			return ErrEscrowExpired
		}
		if e.FundingMode == string(FundingProviderAuthHold) {
			return fmt.Errorf("%w: paynest_wallet does not use provider_auth_hold", ErrInvalidTransition)
		}
		payerID := payerUser
		if e.CustomerID != nil && *e.CustomerID != uuid.Nil && *e.CustomerID != payerID && !isOps && e.MerchantID != callerID {
			return ErrForbiddenTenant
		}
		if *req.PayerWalletID == e.MerchantWalletID {
			var v apperr.ValidationError
			v.Add("payer_wallet_id", "payer wallet must differ from merchant wallet")
			return v.Err()
		}
		eid := e.ID
		pwID := *req.PayerWalletID
		pRow, err := q.CreateEscrowPayment(ctx, walletdb.CreateEscrowPaymentParams{
			EscrowID:         &eid,
			MerchantID:       e.MerchantID,
			MerchantWalletID: e.MerchantWalletID,
			CustomerID:       &payerID,
			PayerWalletID:    &pwID,
			Amount:           e.ExpectedAmount,
			Currency:         e.Currency,
			PaymentMethod:    checkout.MethodPaynestWallet,
			Provider:         "wallet",
			IdempotencyKey:   idempotencyKey,
			Status:           string(checkout.StateCreated),
			Region:           strings.ToUpper(strings.TrimSpace(req.Region)),
			TraceContext:     telemetry.Carry(ctx),
		})
		if err != nil {
			if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
				return ErrDuplicatePayment
			}
			return err
		}
		pRow, err = q.UpdatePaymentProcessing(ctx, walletdb.UpdatePaymentProcessingParams{ID: pRow.ID})
		if err != nil {
			return err
		}
		fundingTx, holdTx, err := s.wallet.WithTx(tx).SettleEscrowFundingFromWallet(
			ctx, payerID, pwID, e.ID, pRow.ID, e.ExpectedAmount, e.Currency, e.AutoHold,
		)
		if err != nil {
			return err
		}
		txID := fundingTx.ID
		settledPay, err := q.SettlePaymentSucceeded(ctx, walletdb.SettlePaymentSucceededParams{
			InternalTransactionID: &txID,
			ID:                    pRow.ID,
		})
		if err != nil {
			return err
		}
		updatedEscrow, err := s.applyFundingSuccessTx(ctx, tx, q, e, settledPay, fundingTx.ID, holdTx, "payer:"+payerID.String(), "wallet escrow funding settled")
		if err != nil {
			return err
		}
		outEscrow = toEscrow(updatedEscrow)
		outPay = toCheckoutPayment(settledPay)
		return nil
	}

	if s.keys != nil && idempotencyKey != "" {
		fp, err := idempotency.Fingerprint("POST", "/v1/escrows/"+escrowID.String()+"/pay", req)
		if err != nil {
			return EscrowArrangement{}, checkout.Payment{}, false, err
		}
		type payBundle struct {
			Escrow  EscrowArrangement `json:"escrow"`
			Payment checkout.Payment  `json:"payment"`
		}
		resp, err := s.keys.Run(ctx, idempotency.Key{
			Scope:       "escrow_pay:" + escrowID.String(),
			Value:       idempotencyKey,
			Fingerprint: fp,
		}, func(tx pgx.Tx) (idempotency.Response, error) {
			if err := run(tx); err != nil {
				return idempotency.Response{}, err
			}
			return idempotency.JSON(200, payBundle{Escrow: outEscrow, Payment: outPay})
		})
		if err != nil {
			return EscrowArrangement{}, checkout.Payment{}, false, err
		}
		var b payBundle
		if err := json.Unmarshal(resp.Body, &b); err != nil {
			return EscrowArrangement{}, checkout.Payment{}, false, err
		}
		replayed = resp.Replayed
		return b.Escrow, b.Payment, replayed, nil
	}

	if err := s.store.RunTx(ctx, func(tx pgx.Tx, _ *walletdb.Queries) error { return run(tx) }); err != nil {
		return EscrowArrangement{}, checkout.Payment{}, false, err
	}
	return outEscrow, outPay, false, nil
}

func (s *Service) initiateEscrowProviderPayment(
	ctx context.Context,
	callerID uuid.UUID,
	isOps bool,
	escrowID uuid.UUID,
	idempotencyKey string,
	req InitiateEscrowPaymentInput,
) (EscrowArrangement, checkout.Payment, bool, error) {
	if s.router == nil {
		return EscrowArrangement{}, checkout.Payment{}, false, provider.ErrProviderNotFound
	}
	eSnap, err := s.q().GetEscrowByID(ctx, escrowID)
	if err != nil {
		return EscrowArrangement{}, checkout.Payment{}, false, ErrEscrowNotFound
	}
	method := strings.ToLower(strings.TrimSpace(req.PaymentMethod))
	region := strings.ToUpper(strings.TrimSpace(req.Region))

	routeReq := routing.RoutingRequest{
		PaymentID:      uuid.New(),
		MerchantID:     eSnap.MerchantID,
		Amount:         eSnap.ExpectedAmount,
		Currency:       eSnap.Currency,
		PaymentMethod:  method,
		Region:         region,
		Environment:    s.router.Environment(),
		IdempotencyKey: idempotencyKey,
		CorrelationID:  httpx.RequestIDFrom(ctx),
	}
	decision, policyCfg, routeErr := s.router.SelectProviders(ctx, routeReq)
	if routeErr != nil {
		return EscrowArrangement{}, checkout.Payment{}, false, routeErr
	}

	// Verify delayed capture capability explicitly when funding_mode = provider_auth_hold.
	if eSnap.FundingMode == string(FundingProviderAuthHold) {
		caps, err := s.providers.CapabilitiesFor(ctx, decision.SelectedProvider)
		if err != nil {
			return EscrowArrangement{}, checkout.Payment{}, false, err
		}
		if !caps.SupportsAuthorization || !caps.SupportsDelayedCapture {
			return EscrowArrangement{}, checkout.Payment{}, false, fmt.Errorf("%w: provider %s does not support delayed capture", ErrUnsupportedCap, decision.SelectedProvider)
		}
	}

	custID := req.CustomerID
	if custID == nil && eSnap.CustomerID != nil {
		custID = eSnap.CustomerID
	} else if custID == nil && callerID != eSnap.MerchantID {
		c := callerID
		custID = &c
	}

	var pRow walletdb.Payment
	var lockedEscrow walletdb.EscrowArrangement
	err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		e, err := q.LockEscrowByID(ctx, escrowID)
		if err != nil {
			return ErrEscrowNotFound
		}
		if e.Status != string(StateCreated) && e.Status != string(StateAwaitingPayment) {
			return ErrAlreadyFunded
		}
		if !e.ExpiresAt.After(s.nowUTC()) {
			return ErrEscrowExpired
		}
		eid := e.ID
		if existing, lookErr := q.GetPaymentByEscrowOpenOrSucceeded(ctx, &eid); lookErr == nil {
			if existing.IdempotencyKey != "" && existing.IdempotencyKey == idempotencyKey {
				pRow = existing
				lockedEscrow = e
				return nil
			}
			return ErrDuplicatePayment
		}
		pRow, err = q.CreateEscrowPayment(ctx, walletdb.CreateEscrowPaymentParams{
			EscrowID:          &eid,
			MerchantID:        e.MerchantID,
			MerchantWalletID:  e.MerchantWalletID,
			CustomerID:        custID,
			Amount:            e.ExpectedAmount,
			Currency:          e.Currency,
			PaymentMethod:     method,
			Provider:          decision.SelectedProvider,
			IdempotencyKey:    idempotencyKey,
			Status:            string(checkout.StateCreated),
			Region:            region,
			RoutingDecisionID: nil,
			TraceContext:      telemetry.Carry(ctx),
		})
		if err != nil {
			if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
				return ErrDuplicatePayment
			}
			return err
		}
		decision.PaymentID = pRow.ID
		savedDec, err := s.router.PersistDecisionTx(ctx, tx, decision)
		if err != nil {
			return err
		}
		pRow, err = q.UpdatePaymentRoutingSelection(ctx, walletdb.UpdatePaymentRoutingSelectionParams{
			Provider:          decision.SelectedProvider,
			RoutingDecisionID: &savedDec.ID,
			AttemptDelta:      0,
			Region:            region,
			ID:                pRow.ID,
		})
		if err != nil {
			return err
		}
		pRow, err = q.UpdatePaymentProcessing(ctx, walletdb.UpdatePaymentProcessingParams{ID: pRow.ID})
		if err != nil {
			return err
		}
		pid := pRow.ID
		lockedEscrow, err = q.AttachEscrowPaymentTarget(ctx, walletdb.AttachEscrowPaymentTargetParams{
			PrimaryPaymentID: &pid,
			CustomerID:       custID,
			ProviderCode:     decision.SelectedProvider,
			ID:               e.ID,
		})
		if err != nil {
			return err
		}
		_ = recordEscrowEventTx(ctx, q, lockedEscrow, "escrow.payment_initiated", e.Status, lockedEscrow.Status, "caller", callerID.String(), "payment initiated for escrow", map[string]any{
			"payment_id": pRow.ID,
			"provider":   decision.SelectedProvider,
		}, httpx.RequestIDFrom(ctx))
		return nil
	})
	if err != nil {
		return EscrowArrangement{}, checkout.Payment{}, false, err
	}
	if pRow.Status != string(checkout.StateProcessing) && pRow.IdempotencyKey == idempotencyKey {
		return toEscrow(lockedEscrow), toCheckoutPayment(pRow), true, nil
	}

	prov, ok := s.providers.Get(pRow.Provider)
	if !ok {
		return EscrowArrangement{}, checkout.Payment{}, false, provider.ErrProviderNotFound
	}
	scenario := ""
	if s.router.Environment() == provider.EnvironmentSandbox {
		scenario = req.Scenario
		if ps, has := req.ProviderScenarios[prov.Name()]; has {
			scenario = ps
		}
	}

	// Execute provider authorization or payment collection outside DB transaction.
	if lockedEscrow.FundingMode == string(FundingProviderAuthHold) {
		dcProv, ok := prov.(provider.DelayedCaptureProvider)
		if !ok {
			return EscrowArrangement{}, checkout.Payment{}, false, provider.ErrDelayedCaptureNotSupported
		}
		authRes, authErr := dcProv.AuthorizePayment(ctx, provider.AuthorizeRequest{
			PaymentID:     pRow.ID,
			EscrowID:      lockedEscrow.ID,
			MerchantID:    lockedEscrow.MerchantID,
			Amount:        lockedEscrow.ExpectedAmount,
			Currency:      lockedEscrow.Currency,
			PaymentMethod: method,
			Region:        region,
			Description:   lockedEscrow.Description,
			Idempotency:   fmt.Sprintf("escrow_auth:%s:%s", lockedEscrow.ID, pRow.ID),
			Scenario:      scenario,
		})
		var finalEscrow walletdb.EscrowArrangement
		var finalPay walletdb.Payment
		err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
			lockedE, err := q.LockEscrowByID(ctx, lockedEscrow.ID)
			if err != nil {
				return err
			}
			lockedP, err := q.LockPaymentByID(ctx, pRow.ID)
			if err != nil {
				return err
			}
			if authErr != nil || authRes.Status == provider.StatusFailed {
				code, msg := "auth_failed", "provider authorization failed"
				if authErr != nil {
					msg = provider.RedactSensitive(authErr.Error())
				} else if authRes.FailureCode != "" {
					code, msg = authRes.FailureCode, authRes.FailureReason
				}
				finalPay, err = q.MarkPaymentFailed(ctx, walletdb.MarkPaymentFailedParams{
					ID:                lockedP.ID,
					ProviderReference: authRes.ProviderReference,
					FailureCode:       code,
					FailureReason:     msg,
				})
				if err != nil {
					return err
				}
				finalEscrow, err = q.UpdateEscrowFundingState(ctx, walletdb.UpdateEscrowFundingStateParams{
					Status:               string(StateFailed),
					AuthStatus:           "VOIDED",
					FundedAmount:         lockedE.FundedAmount,
					HeldAmount:           lockedE.HeldAmount,
					ReleasedAmount:       lockedE.ReleasedAmount,
					RefundedAmount:       lockedE.RefundedAmount,
					PendingReleaseAmount: lockedE.PendingReleaseAmount,
					PendingRefundAmount:  lockedE.PendingRefundAmount,
					ID:                   lockedE.ID,
				})
				return err
			}
			finalPay, err = q.UpdatePaymentPending(ctx, walletdb.UpdatePaymentPendingParams{
				ID:                lockedP.ID,
				ProviderReference: authRes.ProviderReference,
			})
			if err != nil {
				return err
			}
			exp := authRes.ExpiresAt
			if exp.IsZero() {
				exp = s.nowUTC().Add(7 * 24 * time.Hour)
			}
			finalEscrow, err = q.AttachEscrowPaymentTarget(ctx, walletdb.AttachEscrowPaymentTargetParams{
				ProviderCode:    prov.Name(),
				ProviderAuthRef: authRes.ProviderReference,
				AuthStatus:      "AUTHORIZED",
				AuthExpiresAt:   pgTime(exp),
				ID:              lockedE.ID,
			})
			_ = recordEscrowEventTx(ctx, q, finalEscrow, "escrow.provider_authorized", lockedE.Status, finalEscrow.Status, "provider:"+prov.Name(), authRes.ProviderReference, "provider authorization held without capture (no ledger funds settled yet)", map[string]any{
				"expires_at": exp,
				"simulated":  authRes.Simulated,
			}, httpx.RequestIDFrom(ctx))
			return err
		})
		return toEscrow(finalEscrow), toCheckoutPayment(finalPay), false, err
	}

	// Standard internal_ledger_hold collection via PaymentProvider (with policy retries & safe failover).
	var attempts []provider.AttemptRecord
	_ = policyCfg
	res, provErr := provider.ExecuteWithPolicy(
		ctx,
		s.policyOrDefault(),
		func(rec provider.AttemptRecord) {
			attempts = append(attempts, rec)
			s.router.RecordOutcome(ctx, prov.Name(), method, pRow.Currency, rec, nil)
		},
		func(out provider.CheckoutResult) (string, string) {
			st := "pending"
			if out.Status == provider.StatusSucceeded {
				st = "succeeded"
			} else if out.Status == provider.StatusFailed {
				st = "failed"
			}
			return out.ProviderReference, st
		},
		func(callCtx context.Context) (provider.CheckoutResult, error) {
			return prov.CreateCheckoutSession(callCtx, provider.CreateCheckoutRequest{
				PaymentID:     pRow.ID,
				MerchantID:    lockedEscrow.MerchantID,
				CustomerID:    custID,
				Amount:        pRow.Amount,
				Currency:      pRow.Currency,
				PaymentMethod: pRow.PaymentMethod,
				Region:        region,
				Description:   lockedEscrow.Description,
				Scenario:      scenario,
				Idempotency:   fmt.Sprintf("escrow_pay:%s:%s", lockedEscrow.ID, pRow.ID),
			})
		},
	)

	var finalEscrow walletdb.EscrowArrangement
	var finalPay walletdb.Payment
	err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		lockedP, err := q.LockPaymentByID(ctx, pRow.ID)
		if err != nil {
			return err
		}
		lockedE, err := q.LockEscrowByID(ctx, lockedEscrow.ID)
		if err != nil {
			return err
		}
		for _, a := range attempts {
			_, _ = q.InsertRoutingProviderAttempt(ctx, walletdb.InsertRoutingProviderAttemptParams{
				PaymentID:           lockedP.ID,
				RoutingDecisionID:   lockedP.RoutingDecisionID,
				Provider:            prov.Name(),
				Operation:           "create_escrow_payment",
				AttemptNumber:       int32(a.AttemptNumber),
				RequestReference:    lockedP.ID.String(),
				ResponseReference:   a.ResponseReference,
				Status:              a.Status,
				ErrorCode:           a.ErrorCode,
				ErrorMessage:        provider.RedactSensitive(a.ErrorMessage),
				ErrorClassification: string(a.FailureClass),
				IdempotencyKey:      fmt.Sprintf("escrow_pay:%s:%s:a%d", lockedE.ID, lockedP.ID, a.AttemptNumber),
				RequestFingerprint:  sha256Hex(lockedP.ID.String()),
				ResponseMetadata:    []byte(`{}`),
				LatencyMs:           int32(a.LatencyMs),
				StartedAt:           nonZeroTime(a.StartedAt),
				CompletedAt:         pgTime(a.CompletedAt),
			})
		}

		if checkout.PaymentState(lockedP.Status).Final() {
			finalPay = lockedP
			finalEscrow = lockedE
			return nil
		}

		if provErr != nil {
			_, outcome, _ := provider.ClassifyError(provErr)
			if outcome == provider.OutcomeUnknownTimeout {
				_, _ = tx.Exec(ctx, `UPDATE payments SET failure_code = 'ambiguous_outcome', failure_reason = $2, updated_at = now() WHERE id = $1`, lockedP.ID, provider.RedactSensitive(provErr.Error()))
				lockedP.FailureCode = "ambiguous_outcome"
				finalPay = lockedP
				finalEscrow = lockedE
				return nil
			}
			finalPay, err = q.MarkPaymentFailed(ctx, walletdb.MarkPaymentFailedParams{
				ID:            lockedP.ID,
				FailureCode:   "provider_error",
				FailureReason: provider.RedactSensitive(provErr.Error()),
			})
			if err != nil {
				return err
			}
			finalEscrow, err = q.UpdateEscrowFundingState(ctx, walletdb.UpdateEscrowFundingStateParams{
				Status:               string(StateFailed),
				FundedAmount:         lockedE.FundedAmount,
				HeldAmount:           lockedE.HeldAmount,
				ReleasedAmount:       lockedE.ReleasedAmount,
				RefundedAmount:       lockedE.RefundedAmount,
				PendingReleaseAmount: lockedE.PendingReleaseAmount,
				PendingRefundAmount:  lockedE.PendingRefundAmount,
				PreDisputeStatus:     lockedE.PreDisputeStatus,
				DisputeReason:        lockedE.DisputeReason,
				DisputeResolution:    lockedE.DisputeResolution,
				ID:                   lockedE.ID,
			})
			return err
		}

		switch res.Status {
		case provider.StatusSucceeded:
			fundingTx, holdTx, fErr := s.wallet.WithTx(tx).SettleEscrowFundingFromProvider(
				ctx, lockedE.ID, lockedP.ID, prov.Name(), lockedP.Amount, lockedP.Currency, lockedE.AutoHold,
			)
			if fErr != nil {
				return fErr
			}
			txID := fundingTx.ID
			finalPay, err = q.SettlePaymentSucceeded(ctx, walletdb.SettlePaymentSucceededParams{
				ProviderReference:     res.ProviderReference,
				InternalTransactionID: &txID,
				ID:                    lockedP.ID,
			})
			if err != nil {
				return err
			}
			finalEscrow, err = s.applyFundingSuccessTx(ctx, tx, q, lockedE, finalPay, fundingTx.ID, holdTx, "provider:"+prov.Name(), "provider payment settled into escrow")
			return err
		case provider.StatusFailed:
			finalPay, err = q.MarkPaymentFailed(ctx, walletdb.MarkPaymentFailedParams{
				ID:                lockedP.ID,
				ProviderReference: res.ProviderReference,
				FailureCode:       res.FailureCode,
				FailureReason:     res.FailureReason,
			})
			if err != nil {
				return err
			}
			finalEscrow, err = q.UpdateEscrowFundingState(ctx, walletdb.UpdateEscrowFundingStateParams{
				Status:               string(StateFailed),
				FundedAmount:         lockedE.FundedAmount,
				HeldAmount:           lockedE.HeldAmount,
				ReleasedAmount:       lockedE.ReleasedAmount,
				RefundedAmount:       lockedE.RefundedAmount,
				PendingReleaseAmount: lockedE.PendingReleaseAmount,
				PendingRefundAmount:  lockedE.PendingRefundAmount,
				ID:                   lockedE.ID,
			})
			return err
		default:
			finalPay, err = q.UpdatePaymentPending(ctx, walletdb.UpdatePaymentPendingParams{
				ID:                lockedP.ID,
				ProviderReference: res.ProviderReference,
				ProviderActionUrl: res.ActionURL,
			})
			finalEscrow = lockedE
			return err
		}
	})
	return toEscrow(finalEscrow), toCheckoutPayment(finalPay), false, err
}

// CaptureProviderAuthorization captures a provider_auth_hold authorization (full or partial)
// and settles the captured funds into the internal escrow ledger.
func (s *Service) CaptureProviderAuthorization(
	ctx context.Context,
	callerID uuid.UUID,
	isAdmin bool,
	escrowID uuid.UUID,
	idempotencyKey string,
	amount int64,
) (EscrowArrangement, error) {
	if idempotencyKey == "" {
		return EscrowArrangement{}, idempotency.ErrKeyRequired
	}
	eRow, err := s.q().GetEscrowByID(ctx, escrowID)
	if errors.Is(err, pgx.ErrNoRows) {
		return EscrowArrangement{}, ErrEscrowNotFound
	}
	if err != nil {
		return EscrowArrangement{}, err
	}
	if !isAdmin && eRow.MerchantID != callerID {
		return EscrowArrangement{}, ErrEscrowNotFound
	}
	if eRow.Status == string(StateHeld) || eRow.Status == string(StateFunded) {
		return toEscrow(eRow), nil
	}
	if eRow.FundingMode != string(FundingProviderAuthHold) || eRow.AuthStatus != "AUTHORIZED" || eRow.ProviderAuthRef == "" {
		return EscrowArrangement{}, fmt.Errorf("%w: escrow does not have an active provider authorization", ErrInvalidTransition)
	}
	if eRow.AuthExpiresAt.Valid && !eRow.AuthExpiresAt.Time.After(s.nowUTC()) {
		return EscrowArrangement{}, ErrEscrowExpired
	}
	capAmt := eRow.ExpectedAmount
	if amount > 0 {
		capAmt = amount
	}
	if capAmt <= 0 || capAmt > eRow.ExpectedAmount {
		return EscrowArrangement{}, ErrInsufficientHeld
	}
	prov, ok := s.providers.Get(eRow.ProviderCode)
	if !ok {
		return EscrowArrangement{}, provider.ErrProviderNotFound
	}
	caps, err := prov.Capabilities(ctx)
	if err != nil {
		return EscrowArrangement{}, err
	}
	if !caps.SupportsDelayedCapture || (capAmt < eRow.ExpectedAmount && !caps.SupportsPartialCapture) {
		return EscrowArrangement{}, ErrUnsupportedCap
	}
	dcProv, ok := prov.(provider.DelayedCaptureProvider)
	if !ok {
		return EscrowArrangement{}, provider.ErrDelayedCaptureNotSupported
	}

	var payID uuid.UUID
	if eRow.PrimaryPaymentID != nil {
		payID = *eRow.PrimaryPaymentID
	}
	capRes, err := dcProv.CapturePayment(ctx, provider.CaptureRequest{
		PaymentID:         payID,
		ProviderReference: eRow.ProviderAuthRef,
		Amount:            capAmt,
		Currency:          eRow.Currency,
		Partial:           capAmt < eRow.ExpectedAmount,
		Idempotency:       idempotencyKey,
	})
	if err != nil {
		return EscrowArrangement{}, err
	}
	if capRes.Status != provider.StatusSucceeded {
		return EscrowArrangement{}, fmt.Errorf("%w: capture did not succeed (%s)", ErrEscrowNotFunded, capRes.Status)
	}

	var out EscrowArrangement
	err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		lockedE, err := q.LockEscrowByID(ctx, escrowID)
		if err != nil {
			return err
		}
		if lockedE.AuthStatus == "CAPTURED" {
			out = toEscrow(lockedE)
			return nil
		}
		lockedP, err := q.LockPaymentByID(ctx, *lockedE.PrimaryPaymentID)
		if err != nil {
			return err
		}
		fundingTx, holdTx, err := s.wallet.WithTx(tx).SettleEscrowFundingFromProvider(
			ctx, lockedE.ID, lockedP.ID, prov.Name(), capAmt, lockedE.Currency, lockedE.AutoHold,
		)
		if err != nil {
			return err
		}
		if capAmt != lockedP.Amount {
			_, _ = tx.Exec(ctx, `UPDATE payments SET amount = $2 WHERE id = $1`, lockedP.ID, capAmt)
			lockedP.Amount = capAmt
		}
		txID := fundingTx.ID
		settledP, err := q.SettlePaymentSucceeded(ctx, walletdb.SettlePaymentSucceededParams{
			ProviderReference:     lockedE.ProviderAuthRef,
			InternalTransactionID: &txID,
			ID:                    lockedP.ID,
		})
		if err != nil {
			return err
		}
		lockedE.AuthStatus = "CAPTURED"
		updatedE, err := s.applyFundingSuccessTx(ctx, tx, q, lockedE, settledP, fundingTx.ID, holdTx, "provider_capture:"+prov.Name(), "captured provider authorization into escrow")
		if err != nil {
			return err
		}
		out = toEscrow(updatedE)
		return nil
	})
	return out, err
}

// OnEscrowPaymentSettled implements checkout.EscrowPaymentHook inside checkout's ACID tx
// so Checkout Session / Payment Link payments and webhooks fund linked escrows atomically.
func (s *Service) OnEscrowPaymentSettled(ctx context.Context, tx pgx.Tx, p walletdb.Payment, fundingTxID uuid.UUID, holdTxID *uuid.UUID) error {
	q := walletdb.New(tx)
	var e walletdb.EscrowArrangement
	var err error
	if p.EscrowID != nil {
		e, err = q.LockEscrowByID(ctx, *p.EscrowID)
	} else if p.PaymentLinkID != nil {
		e, err = q.GetEscrowByPaymentLinkID(ctx, p.PaymentLinkID)
		if err == nil {
			e, err = q.LockEscrowByID(ctx, e.ID)
		}
	} else {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if e.FundedAmount > 0 || (e.Status != string(StateCreated) && e.Status != string(StateAwaitingPayment)) {
		metricEscrowDuplicatesPrevented.WithLabelValues("funding_state_guard").Inc()
		return nil
	}
	var holdTx *wallet.Transaction
	if holdTxID != nil && *holdTxID != uuid.Nil {
		holdTx = &wallet.Transaction{}
		holdTx.ID = *holdTxID
	}
	_, err = s.applyFundingSuccessTx(ctx, tx, q, e, p, fundingTxID, holdTx, "payment_settlement", "verified payment settled escrow")
	return err
}

// OnEscrowPaymentFailed marks an unfunded escrow FAILED when its primary payment definitively fails.
func (s *Service) OnEscrowPaymentFailed(ctx context.Context, tx pgx.Tx, p walletdb.Payment) error {
	q := walletdb.New(tx)
	if p.EscrowID == nil {
		return nil
	}
	e, err := q.LockEscrowByID(ctx, *p.EscrowID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if e.Status != string(StateCreated) && e.Status != string(StateAwaitingPayment) {
		return nil
	}
	updated, err := q.UpdateEscrowFundingState(ctx, walletdb.UpdateEscrowFundingStateParams{
		Status:               string(StateFailed),
		FundedAmount:         e.FundedAmount,
		HeldAmount:           e.HeldAmount,
		ReleasedAmount:       e.ReleasedAmount,
		RefundedAmount:       e.RefundedAmount,
		PendingReleaseAmount: e.PendingReleaseAmount,
		PendingRefundAmount:  e.PendingRefundAmount,
		ID:                   e.ID,
	})
	if err != nil {
		return err
	}
	metricEscrowTransitions.WithLabelValues(e.Status, string(StateFailed)).Inc()
	return recordEscrowEventTx(ctx, q, updated, "escrow.payment_failed", e.Status, string(StateFailed), "payment", p.ID.String(), p.FailureReason, nil, "")
}

// ConfirmFunding verifies a settled payment or confirms funding explicitly for an escrow arrangement.
func (s *Service) ConfirmFunding(
	ctx context.Context,
	callerID uuid.UUID,
	isOps bool,
	escrowID uuid.UUID,
	paymentID uuid.UUID,
	idempotencyKey string,
) (EscrowArrangement, error) {
	if idempotencyKey == "" {
		return EscrowArrangement{}, idempotency.ErrKeyRequired
	}
	var out EscrowArrangement
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		e, err := q.LockEscrowByID(ctx, escrowID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrEscrowNotFound
		}
		if err != nil {
			return err
		}
		if !isOps && e.MerchantID != callerID {
			return ErrEscrowNotFound
		}
		if e.Status == string(StateFunded) || e.Status == string(StateHeld) {
			out = toEscrow(e)
			return nil
		}
		if e.Status != string(StateCreated) && e.Status != string(StateAwaitingPayment) {
			return ErrInvalidTransition
		}
		pid := paymentID
		if pid == uuid.Nil && e.PrimaryPaymentID != nil {
			pid = *e.PrimaryPaymentID
		}
		if pid == uuid.Nil {
			return ErrEscrowNotFunded
		}
		p, err := q.LockPaymentByID(ctx, pid)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && p.MerchantID != e.MerchantID) {
			return checkout.ErrPaymentNotFound
		}
		if err != nil {
			return err
		}
		if p.Currency != e.Currency || p.Amount != e.ExpectedAmount {
			return wallet.ErrCurrencyMismatch
		}
		if p.Status != string(checkout.StateSucceeded) {
			return ErrEscrowNotFunded
		}
		if e.FundingTxID != nil {
			out = toEscrow(e)
			return nil
		}
		var holdTx *wallet.Transaction
		var fundTxID uuid.UUID
		if p.EscrowID != nil && *p.EscrowID == e.ID && p.InternalTransactionID != nil {
			fundTxID = *p.InternalTransactionID
		} else {
			// Verify payment is not already claimed by another escrow.
			if p.EscrowID != nil && *p.EscrowID != e.ID {
				return ErrDuplicatePayment
			}
			// Move from merchant wallet (if payment had credited merchant_wallet_id previously) into escrow_clearing (+hold if auto_hold).
			ftx, htx, err := s.wallet.WithTx(tx).PlaceEscrowHoldAndFundFromWallet(ctx, e.ID, p.MerchantWalletID, p.Amount, p.Currency, e.AutoHold)
			if err != nil {
				return err
			}
			fundTxID = ftx.ID
			holdTx = htx
		}
		updated, err := s.applyFundingSuccessTx(ctx, tx, q, e, p, fundTxID, holdTx, "confirm_funding:"+callerID.String(), "confirmed funding from verified payment")
		if err != nil {
			return err
		}
		out = toEscrow(updated)
		return nil
	})
	return out, err
}

func (s *Service) applyFundingSuccessTx(
	ctx context.Context,
	tx pgx.Tx,
	q *walletdb.Queries,
	e walletdb.EscrowArrangement,
	p walletdb.Payment,
	fundingTxID uuid.UUID,
	holdTx *wallet.Transaction,
	actorID string,
	reason string,
) (walletdb.EscrowArrangement, error) {
	now := s.nowUTC()
	nextStatus := string(StateFunded)
	heldAmt := int64(0)
	var heldAt pgtype.Timestamptz

	if holdTx != nil && holdTx.ID != uuid.Nil {
		nextStatus = string(StateHeld)
		heldAmt = p.Amount
		heldAt = pgTime(now)
		clrAcc, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{
			Name: wallet.EscrowClearingAccount, Currency: e.Currency,
		})
		if err != nil {
			return walletdb.EscrowArrangement{}, err
		}
		if _, err := q.CreateEscrowHold(ctx, walletdb.CreateEscrowHoldParams{
			EscrowID:        e.ID,
			SourceAccountID: clrAcc.ID,
			WalletID:        p.PayerWalletID,
			Amount:          p.Amount,
			RemainingAmount: p.Amount,
			Currency:        e.Currency,
			Status:          "HELD",
			HoldTxID:        holdTx.ID,
			IdempotencyKey:  "auto_hold:" + p.ID.String(),
		}); err != nil {
			return walletdb.EscrowArrangement{}, err
		}
	}

	pid := p.ID
	updated, err := q.UpdateEscrowFundingState(ctx, walletdb.UpdateEscrowFundingStateParams{
		Status:               nextStatus,
		FundedAmount:         p.Amount,
		HeldAmount:           heldAmt,
		ReleasedAmount:       0,
		RefundedAmount:       0,
		PendingReleaseAmount: 0,
		PendingRefundAmount:  0,
		PrimaryPaymentID:     &pid,
		PayerWalletID:        p.PayerWalletID,
		CustomerID:           p.CustomerID,
		ProviderCode:         p.Provider,
		ProviderAuthRef:      p.ProviderReference,
		FundingTxID:          &fundingTxID,
		FundedAt:             pgTime(now),
		HeldAt:               heldAt,
		ID:                   e.ID,
	})
	if err != nil {
		return walletdb.EscrowArrangement{}, err
	}

	metricEscrowTransitions.WithLabelValues(e.Status, nextStatus).Inc()
	_ = recordEscrowEventTx(ctx, q, updated, "escrow.funded", e.Status, string(StateFunded), "system", actorID, reason, map[string]any{
		"payment_id":    p.ID,
		"funded_amount": p.Amount,
		"funding_tx_id": fundingTxID,
	}, "")
	_ = wallet.EnqueueOutbox(ctx, q, walletevents.EscrowFunded, updated.ID, walletevents.EscrowEvent{
		EscrowID:      updated.ID,
		MerchantID:    updated.MerchantID,
		CustomerID:    updated.CustomerID,
		PaymentID:     &pid,
		Status:        string(StateFunded),
		Amount:        p.Amount,
		Currency:      updated.Currency,
		RemainingHeld: RemainingEligible(updated),
	})
	if nextStatus == string(StateHeld) {
		_ = recordEscrowEventTx(ctx, q, updated, "escrow.held", string(StateFunded), string(StateHeld), "system", actorID, "funds placed on ledger hold", map[string]any{
			"hold_tx_id":  holdTx.ID,
			"held_amount": heldAmt,
		}, "")
		_ = wallet.EnqueueOutbox(ctx, q, walletevents.EscrowHeld, updated.ID, walletevents.EscrowEvent{
			EscrowID:      updated.ID,
			MerchantID:    updated.MerchantID,
			CustomerID:    updated.CustomerID,
			PaymentID:     &pid,
			Status:        string(StateHeld),
			Amount:        heldAmt,
			Currency:      updated.Currency,
			RemainingHeld: heldAmt,
		})
	}
	return updated, nil
}

// PlaceHold places eligible FUNDED escrow balance (or an explicit wallet balance when CREATED)
// into the ledger-backed escrow_holds account.
func (s *Service) PlaceHold(
	ctx context.Context,
	callerID uuid.UUID,
	isAdmin bool,
	escrowID uuid.UUID,
	idempotencyKey string,
	sourceWalletID *uuid.UUID,
	amount int64,
	reason string,
) (EscrowArrangement, EscrowHold, bool, error) {
	if idempotencyKey == "" {
		return EscrowArrangement{}, EscrowHold{}, false, idempotency.ErrKeyRequired
	}
	var outE EscrowArrangement
	var outH EscrowHold
	var replayed bool

	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		e, err := q.LockEscrowByID(ctx, escrowID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrEscrowNotFound
		}
		if err != nil {
			return err
		}
		if !isAdmin && e.MerchantID != callerID {
			return ErrEscrowNotFound
		}
		if existingHold, hErr := q.GetEscrowHoldByKey(ctx, walletdb.GetEscrowHoldByKeyParams{
			EscrowID: e.ID, IdempotencyKey: idempotencyKey,
		}); hErr == nil {
			outE = toEscrow(e)
			outH = toEscrowHold(existingHold)
			replayed = true
			metricEscrowDuplicatesPrevented.WithLabelValues("hold_idempotency").Inc()
			return nil
		}

		now := s.nowUTC()
		switch EscrowState(e.Status) {
		case StateHeld:
			holds, _ := q.ListEscrowHolds(ctx, e.ID)
			if len(holds) > 0 {
				outE = toEscrow(e)
				outH = toEscrowHold(holds[0])
				replayed = true
				return nil
			}
			return ErrInvalidTransition
		case StateFunded:
			rem := RemainingEligible(e)
			if rem <= 0 {
				return ErrInsufficientHeld
			}
			holdAmt := rem
			if amount > 0 && amount != rem {
				return fmt.Errorf("%w: partial hold of funded clearing (%d != %d) not allowed; hold full clearing balance", ErrInsufficientHeld, amount, rem)
			}
			holdTx, clrAcc, err := s.wallet.WithTx(tx).PlaceEscrowHoldFromClearing(ctx, e.ID, holdAmt, e.Currency)
			if err != nil {
				return err
			}
			hRow, err := q.CreateEscrowHold(ctx, walletdb.CreateEscrowHoldParams{
				EscrowID:        e.ID,
				SourceAccountID: clrAcc.ID,
				WalletID:        e.PayerWalletID,
				Amount:          holdAmt,
				RemainingAmount: holdAmt,
				Currency:        e.Currency,
				Status:          "HELD",
				HoldTxID:        holdTx.ID,
				IdempotencyKey:  idempotencyKey,
			})
			if err != nil {
				return err
			}
			updated, err := q.UpdateEscrowFundingState(ctx, walletdb.UpdateEscrowFundingStateParams{
				Status:               string(StateHeld),
				FundedAmount:         e.FundedAmount,
				HeldAmount:           e.HeldAmount + holdAmt,
				ReleasedAmount:       e.ReleasedAmount,
				RefundedAmount:       e.RefundedAmount,
				PendingReleaseAmount: e.PendingReleaseAmount,
				PendingRefundAmount:  e.PendingRefundAmount,
				HeldAt:               pgTime(now),
				ID:                   e.ID,
			})
			if err != nil {
				return err
			}
			outE = toEscrow(updated)
			outH = toEscrowHold(hRow)
		case StateCreated:
			if sourceWalletID == nil || *sourceWalletID == uuid.Nil {
				return ErrEscrowNotFunded
			}
			holdAmt := e.ExpectedAmount
			if amount > 0 {
				holdAmt = amount
			}
			if holdAmt <= 0 || holdAmt > e.ExpectedAmount {
				return ErrInsufficientHeld
			}
			ownerCheck := callerID
			if isAdmin {
				ownerCheck = uuid.Nil
			}
			holdTx, srcAcc, err := s.wallet.WithTx(tx).PlaceEscrowHoldFromWallet(ctx, e.ID, ownerCheck, *sourceWalletID, holdAmt, e.Currency)
			if err != nil {
				return err
			}
			hRow, err := q.CreateEscrowHold(ctx, walletdb.CreateEscrowHoldParams{
				EscrowID:        e.ID,
				SourceAccountID: srcAcc.ID,
				WalletID:        &srcAcc.ID,
				Amount:          holdAmt,
				RemainingAmount: holdAmt,
				Currency:        e.Currency,
				Status:          "HELD",
				HoldTxID:        holdTx.ID,
				IdempotencyKey:  idempotencyKey,
			})
			if err != nil {
				return err
			}
			updated, err := q.UpdateEscrowFundingState(ctx, walletdb.UpdateEscrowFundingStateParams{
				Status:        string(StateHeld),
				FundedAmount:  holdAmt,
				HeldAmount:    holdAmt,
				PayerWalletID: &srcAcc.ID,
				FundingTxID:   &holdTx.ID,
				FundedAt:      pgTime(now),
				HeldAt:        pgTime(now),
				ID:            e.ID,
			})
			if err != nil {
				return err
			}
			outE = toEscrow(updated)
			outH = toEscrowHold(hRow)
		default:
			return ErrInvalidTransition
		}

		metricEscrowTransitions.WithLabelValues(e.Status, string(StateHeld)).Inc()
		_ = recordEscrowEventTx(ctx, q, walletdb.EscrowArrangement{ID: outE.ID, MerchantID: outE.MerchantID}, "escrow.held", e.Status, string(StateHeld), "caller", callerID.String(), cmpString(reason, "funds placed on ledger hold"), map[string]any{
			"hold_id":     outH.ID,
			"hold_tx_id":  outH.HoldTxID,
			"held_amount": outH.Amount,
		}, httpx.RequestIDFrom(ctx))
		return wallet.EnqueueOutbox(ctx, q, walletevents.EscrowHeld, outE.ID, walletevents.EscrowEvent{
			EscrowID:      outE.ID,
			MerchantID:    outE.MerchantID,
			CustomerID:    outE.CustomerID,
			Status:        outE.Status,
			Amount:        outH.Amount,
			Currency:      outE.Currency,
			RemainingHeld: outE.RemainingEligible,
		})
	})
	return outE, outH, replayed, err
}

// ReleaseInput configures full or partial release of held escrow funds.
type ReleaseInput struct {
	Amount          int64  `json:"amount,omitempty"`
	Full            bool   `json:"full,omitempty"`
	Reason          string `json:"reason,omitempty"`
	DispatchPayouts bool   `json:"dispatch_payouts,omitempty"`
}

// ReleaseResult bundles the updated escrow, release record, immutable split allocations,
// and generated beneficiary payout instructions.
type ReleaseResult struct {
	Escrow      EscrowArrangement         `json:"escrow"`
	Release     EscrowRelease             `json:"release"`
	Allocations []SplitAllocationSnapshot `json:"allocations"`
	Payouts     []PayoutInstruction       `json:"payouts"`
	Replayed    bool                      `json:"replayed,omitempty"`
}

// ReleaseFunds releases all or part of held escrow balance, computes deterministic split
// allocations, creates payout instructions for external beneficiaries, and posts balanced
// double-entry ledger entries atomically.
func (s *Service) ReleaseFunds(
	ctx context.Context,
	callerID uuid.UUID,
	isAdmin bool,
	escrowID uuid.UUID,
	idempotencyKey string,
	req ReleaseInput,
) (ReleaseResult, error) {
	if idempotencyKey == "" || len(idempotencyKey) > 255 {
		return ReleaseResult{}, idempotency.ErrKeyRequired
	}
	res, err := s.executeRelease(ctx, callerID, isAdmin, false, escrowID, idempotencyKey, req)
	if err != nil {
		return ReleaseResult{}, err
	}
	if !res.Replayed && req.DispatchPayouts {
		for i, po := range res.Payouts {
			if po.SettlementMode == "provider_payout" && po.Status == string(PayoutQueued) {
				updated, pErr := s.ProcessPayoutInstruction(ctx, po.ID, "inline-dispatch")
				if pErr == nil {
					res.Payouts[i] = updated
				}
			}
		}
	}
	return res, nil
}

func (s *Service) executeRelease(
	ctx context.Context,
	callerID uuid.UUID,
	isAdmin bool,
	disputeBypass bool,
	escrowID uuid.UUID,
	idempotencyKey string,
	req ReleaseInput,
) (ReleaseResult, error) {
	var (
		out   ReleaseResult
		gated *approval.ApprovalRequiredError
	)
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		e, err := q.LockEscrowByID(ctx, escrowID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrEscrowNotFound
		}
		if err != nil {
			return err
		}
		if !isAdmin && !disputeBypass && e.MerchantID != callerID {
			return ErrEscrowNotFound
		}

		// Idempotent replay check per (escrow_id, idempotency_key).
		if prevRel, rErr := q.GetEscrowReleaseByKey(ctx, walletdb.GetEscrowReleaseByKeyParams{
			EscrowID: e.ID, IdempotencyKey: idempotencyKey,
		}); rErr == nil {
			if req.Amount > 0 && req.Amount != prevRel.Amount {
				return idempotency.ErrKeyReused
			}
			allocs, _ := q.ListSplitAllocationsByRelease(ctx, &prevRel.ID)
			payouts, _ := q.ListPayoutInstructions(ctx, walletdb.ListPayoutInstructionsParams{
				HasEscrow: true, EscrowID: e.ID, PageSize: 100,
			})
			out = ReleaseResult{
				Escrow:      toEscrow(e),
				Release:     toEscrowRelease(prevRel),
				Allocations: toSplitAllocationSlice(allocs),
				Payouts:     filterPayoutsByRelease(payouts, prevRel.ID),
				Replayed:    true,
			}
			metricEscrowDuplicatesPrevented.WithLabelValues("release_idempotency").Inc()
			return nil
		}

		if e.Status == string(StateDisputed) && !disputeBypass {
			return ErrEscrowDisputed
		}
		if !disputeBypass && e.Status != string(StateHeld) && e.Status != string(StatePartiallyReleased) && e.Status != string(StatePartiallyRefunded) {
			if e.Status == string(StateFunded) {
				return fmt.Errorf("%w: place hold on funded escrow before releasing", ErrInvalidTransition)
			}
			return ErrInvalidTransition
		}

		rem := RemainingEligible(e)
		if rem <= 0 {
			return ErrInsufficientHeld
		}
		relAmt := req.Amount
		if req.Full || relAmt == 0 {
			relAmt = rem
		}
		if relAmt <= 0 || relAmt > rem {
			return ErrInsufficientHeld
		}

		// Configurable maker-checker gate before moving held funds or releasing allocations.
		if !disputeBypass && s.approvals != nil && !approval.IsApprovalBypassed(ctx) {
			ar, gErr := s.approvals.CheckOrGateTx(ctx, tx, q, approval.CheckGateInput{
				MerchantID:    e.MerchantID,
				ActorID:       callerID,
				OperationType: approval.OpEscrowRelease,
				TargetType:    "escrow",
				TargetID:      e.ID,
				AmountMinor:   relAmt,
				Currency:      e.Currency,
				CanonicalParams: map[string]any{
					"escrow_id":        e.ID.String(),
					"amount":           relAmt,
					"currency":         e.Currency,
					"full":             req.Full,
					"reason":           strings.TrimSpace(req.Reason),
					"dispatch_payouts": req.DispatchPayouts,
				},
				IdempotencyKey: idempotencyKey,
				Reason:         strings.TrimSpace(req.Reason),
			})
			if gErr != nil {
				return gErr
			}
			if ar != nil {
				gated = ar
				return nil
			}
		}

		relType := "partial"
		if disputeBypass {
			relType = "dispute_resolution"
		} else if relAmt == rem {
			relType = "full"
		}

		// Calculate split allocations from immutable split configuration version (or 100% merchant wallet).
		var calc SplitCalculationResult
		if e.SplitConfigID != nil && e.SplitConfigVersion.Valid {
			spec, err := s.loadSplitSpec(ctx, q, *e.SplitConfigID, e.SplitConfigVersion.Int32, e.MerchantWalletID)
			if err != nil {
				return err
			}
			// Verify beneficiary eligibility & KYC before posting release/allocations.
			for _, r := range spec.Rules {
				ben, bErr := q.GetBeneficiaryByID(ctx, r.BeneficiaryID)
				if bErr != nil || ben.Status != "active" {
					return fmt.Errorf("%w: beneficiary %s is not active", ErrBeneficiaryIneligible, r.BeneficiaryID)
				}
				if ben.SettlementMode == "provider_payout" && ben.KycStatus != "verified" {
					return fmt.Errorf("%w: beneficiary %s KYC status is %s", ErrBeneficiaryIneligible, ben.ID, ben.KycStatus)
				}
				if ben.SettlementMode == "provider_payout" && s.providers != nil {
					caps, cErr := s.providers.CapabilitiesFor(ctx, ben.ProviderCode)
					if cErr != nil || !caps.SupportsPayouts {
						return fmt.Errorf("%w: provider %s does not support beneficiary payouts", ErrUnsupportedCap, ben.ProviderCode)
					}
				}
			}
			calc, err = CalculateSplit(spec, relAmt)
			if err != nil {
				return err
			}
		} else {
			mw := e.MerchantWalletID
			calc = SplitCalculationResult{
				GrossAmount:         relAmt,
				PlatformFeeAmount:   0,
				DistributableAmount: relAmt,
				Currency:            e.Currency,
				RoundingMode:        RoundingFloorWithRemainder,
				RemainderPolicy:     RemainderMerchant,
				Allocations: []CalculatedAllocation{
					{
						BeneficiaryType: "merchant",
						SettlementMode:  "wallet",
						TargetWalletID:  &mw,
						AllocationType:  "full",
						AllocationValue: "100%",
						Amount:          relAmt,
						Currency:        e.Currency,
						Priority:        1,
					},
				},
			}
		}

		// Accumulate wallet credits and external payable obligation cleanly.
		walletCredits := make(map[uuid.UUID]int64)
		var payableAmt int64
		for _, a := range calc.Allocations {
			switch a.SettlementMode {
			case "wallet":
				if a.TargetWalletID == nil || *a.TargetWalletID == uuid.Nil {
					return fmt.Errorf("%w: wallet beneficiary missing target_wallet_id", ErrInvalidSplitConfig)
				}
				walletCredits[*a.TargetWalletID] += a.Amount
			case "provider_payout":
				payableAmt += a.Amount
			case "platform_fee":
				// Tracked via calc.PlatformFeeAmount
			}
		}

		// Deduct from open escrow_holds rows (or clearing if disputeBypass from FUNDED).
		srcAcct := wallet.EscrowHoldsAccount
		if e.HeldAmount == 0 {
			srcAcct = wallet.EscrowClearingAccount
		} else {
			if err := consumeEscrowHoldsTx(ctx, q, e.ID, relAmt); err != nil {
				return err
			}
		}

		// Create release row first (ledger_tx_id updated or inserted after posting).
		relID := uuid.New()
		ledgerTx, err := s.wallet.WithTx(tx).PostEscrowRelease(
			ctx, e.ID, relID, srcAcct, e.Currency, relAmt, calc.PlatformFeeAmount, walletCredits, payableAmt,
		)
		if err != nil {
			return err
		}
		now := s.nowUTC()
		txID := ledgerTx.ID
		actorType := "merchant"
		if disputeBypass {
			actorType = "ops"
		} else if isAdmin && callerID != e.MerchantID {
			actorType = "admin"
		}
		relRow, err := q.CreateEscrowRelease(ctx, walletdb.CreateEscrowReleaseParams{
			EscrowID:            e.ID,
			MerchantID:          e.MerchantID,
			Amount:              relAmt,
			PlatformFeeAmount:   calc.PlatformFeeAmount,
			DistributableAmount: calc.DistributableAmount,
			Currency:            e.Currency,
			ReleaseType:         relType,
			Status:              "SUCCEEDED",
			SplitConfigID:       e.SplitConfigID,
			SplitConfigVersion:  e.SplitConfigVersion,
			LedgerTxID:          &txID,
			ActorType:           actorType,
			ActorID:             callerID.String(),
			Reason:              strings.TrimSpace(req.Reason),
			IdempotencyKey:      idempotencyKey,
			CompletedAt:         pgTime(now),
		})
		if err != nil {
			return err
		}

		savedAllocs := make([]SplitAllocationSnapshot, 0, len(calc.Allocations))
		savedPayouts := make([]PayoutInstruction, 0, len(calc.Allocations))

		for _, a := range calc.Allocations {
			ruleJSON, _ := json.Marshal(a)
			saRow, err := q.InsertSplitAllocation(ctx, walletdb.InsertSplitAllocationParams{
				EscrowID:           &e.ID,
				EscrowReleaseID:    &relRow.ID,
				PaymentID:          e.PrimaryPaymentID,
				MerchantID:         e.MerchantID,
				SplitConfigID:      e.SplitConfigID,
				SplitConfigVersion: e.SplitConfigVersion,
				BeneficiaryID:      a.BeneficiaryID,
				BeneficiaryType:    a.BeneficiaryType,
				SettlementMode:     a.SettlementMode,
				TargetWalletID:     a.TargetWalletID,
				AllocationType:     a.AllocationType,
				AllocationValue:    a.AllocationValue,
				Amount:             a.Amount,
				Currency:           a.Currency,
				Priority:           a.Priority,
				IsRemainder:        a.IsRemainder,
				RuleSnapshot:       ruleJSON,
			})
			if err != nil {
				return err
			}
			metricSplitAllocationsCreated.WithLabelValues(saRow.Currency, saRow.SettlementMode).Inc()
			savedAllocs = append(savedAllocs, toSplitAllocation(saRow))

			if a.BeneficiaryID != nil && *a.BeneficiaryID != uuid.Nil && a.Amount > 0 && (a.SettlementMode == "wallet" || a.SettlementMode == "provider_payout") {
				ben, err := q.GetBeneficiaryByID(ctx, *a.BeneficiaryID)
				if err != nil {
					return err
				}
				poStatus := string(PayoutQueued)
				var settleTx *uuid.UUID
				var completedAt pgtype.Timestamptz
				var nextAttempt pgtype.Timestamptz
				if a.SettlementMode == "wallet" {
					poStatus = string(PayoutSucceeded)
					settleTx = &txID
					completedAt = pgTime(now)
				} else {
					nextAttempt = pgTime(now)
				}
				poRow, err := q.CreatePayoutInstruction(ctx, walletdb.CreatePayoutInstructionParams{
					EscrowID:               &e.ID,
					EscrowReleaseID:        &relRow.ID,
					SplitAllocationID:      saRow.ID,
					MerchantID:             e.MerchantID,
					BeneficiaryID:          ben.ID,
					SettlementMode:         a.SettlementMode,
					WalletID:               ben.WalletID,
					ProviderCode:           ben.ProviderCode,
					ProviderBeneficiaryRef: ben.ProviderBeneficiaryRef,
					PayoutMethod:           ben.PayoutMethod,
					Amount:                 a.Amount,
					Currency:               a.Currency,
					Status:                 poStatus,
					IdempotencyKey:         "payout:" + saRow.ID.String(),
					ReserveTxID:            &txID,
					SettlementTxID:         settleTx,
					NextAttemptAt:          nextAttempt,
					CompletedAt:            completedAt,
				})
				if err != nil {
					return err
				}
				if poStatus == string(PayoutQueued) && s.approvals != nil {
					// Check optional payout.initiate policy independently of escrow.release.
					checkCtx := approval.WithoutApprovalBypass(ctx)
					ar, gErr := s.approvals.CheckOrGateTx(checkCtx, tx, q, approval.CheckGateInput{
						MerchantID:    e.MerchantID,
						ActorID:       callerID,
						OperationType: approval.OpPayoutInitiate,
						TargetType:    "payout",
						TargetID:      poRow.ID,
						AmountMinor:   poRow.Amount,
						Currency:      poRow.Currency,
						RecipientRef:  ben.ProviderBeneficiaryRef,
						CanonicalParams: map[string]any{
							"payout_id":                poRow.ID.String(),
							"beneficiary_id":           ben.ID.String(),
							"provider_beneficiary_ref": ben.ProviderBeneficiaryRef,
							"amount":                   poRow.Amount,
							"currency":                 poRow.Currency,
						},
						IdempotencyKey: poRow.IdempotencyKey,
						Reason:         "external beneficiary payout initiation",
					})
					if gErr != nil {
						return gErr
					}
					if ar != nil {
						apReqID := ar.Request.ID
						gatedPO, sErr := q.SetPayoutApprovalGate(ctx, walletdb.SetPayoutApprovalGateParams{
							ID:                poRow.ID,
							ApprovalRequestID: &apReqID,
						})
						if sErr != nil {
							return sErr
						}
						poRow = gatedPO
						poStatus = string(PayoutNotStarted)
					}
				}
				savedPayouts = append(savedPayouts, toPayout(poRow))
				if poStatus == string(PayoutQueued) {
					_ = wallet.EnqueueOutbox(ctx, q, walletevents.PayoutQueued, poRow.ID, walletevents.PayoutEvent{
						PayoutID:      poRow.ID,
						EscrowID:      &e.ID,
						MerchantID:    e.MerchantID,
						BeneficiaryID: ben.ID,
						ProviderCode:  ben.ProviderCode,
						Amount:        poRow.Amount,
						Currency:      poRow.Currency,
						Status:        poRow.Status,
					})
				}
			}
		}

		newReleased := e.ReleasedAmount + relAmt
		newRem := e.FundedAmount - newReleased - e.RefundedAmount - e.PendingReleaseAmount - e.PendingRefundAmount
		nextStatus := string(StatePartiallyReleased)
		if newRem == 0 {
			nextStatus = string(StateReleased)
		}
		var resolvedAt pgtype.Timestamptz
		var dispRes string
		if disputeBypass {
			resolvedAt = pgTime(now)
			dispRes = "release"
		} else {
			resolvedAt = e.DisputeResolvedAt
			dispRes = e.DisputeResolution
		}

		updatedE, err := q.UpdateEscrowFundingState(ctx, walletdb.UpdateEscrowFundingStateParams{
			Status:               nextStatus,
			FundedAmount:         e.FundedAmount,
			HeldAmount:           e.HeldAmount,
			ReleasedAmount:       newReleased,
			RefundedAmount:       e.RefundedAmount,
			PendingReleaseAmount: e.PendingReleaseAmount,
			PendingRefundAmount:  e.PendingRefundAmount,
			PreDisputeStatus:     "",
			DisputeReason:        e.DisputeReason,
			DisputedAt:           e.DisputedAt,
			DisputeResolvedAt:    resolvedAt,
			DisputeResolution:    dispRes,
			ID:                   e.ID,
		})
		if err != nil {
			return err
		}

		metricEscrowTransitions.WithLabelValues(e.Status, nextStatus).Inc()
		metricEscrowReleasedMinor.WithLabelValues(e.Currency, relType).Add(float64(relAmt))

		evType := walletevents.EscrowPartiallyReleased
		if nextStatus == string(StateReleased) {
			evType = walletevents.EscrowReleased
		}
		_ = recordEscrowEventTx(ctx, q, updatedE, "escrow.released", e.Status, nextStatus, actorType, callerID.String(), cmpString(req.Reason, "escrow funds released"), map[string]any{
			"release_id":      relRow.ID,
			"amount":          relAmt,
			"platform_fee":    calc.PlatformFeeAmount,
			"remaining_held":  newRem,
			"allocation_rows": len(savedAllocs),
		}, httpx.RequestIDFrom(ctx))
		_ = wallet.EnqueueOutbox(ctx, q, evType, updatedE.ID, walletevents.EscrowEvent{
			EscrowID:       updatedE.ID,
			MerchantID:     updatedE.MerchantID,
			CustomerID:     updatedE.CustomerID,
			ReleaseID:      &relRow.ID,
			Status:         nextStatus,
			Amount:         relAmt,
			Currency:       updatedE.Currency,
			RemainingHeld:  newRem,
			ReleasedAmount: newReleased,
			RefundedAmount: updatedE.RefundedAmount,
			Reason:         req.Reason,
		})
		if e.SplitConfigID != nil {
			_ = wallet.EnqueueOutbox(ctx, q, walletevents.SplitAllocated, relRow.ID, walletevents.SplitAllocationEvent{
				EscrowID:          &updatedE.ID,
				EscrowReleaseID:   &relRow.ID,
				MerchantID:        updatedE.MerchantID,
				SplitConfigID:     e.SplitConfigID,
				SplitConfigVer:    e.SplitConfigVersion.Int32,
				TotalAmount:       relAmt,
				PlatformFeeAmount: calc.PlatformFeeAmount,
				Currency:          updatedE.Currency,
				AllocationCount:   len(savedAllocs),
			})
		}

		out = ReleaseResult{
			Escrow:      toEscrow(updatedE),
			Release:     toEscrowRelease(relRow),
			Allocations: savedAllocs,
			Payouts:     savedPayouts,
		}
		return nil
	})
	if err != nil {
		return ReleaseResult{}, err
	}
	if gated != nil {
		return ReleaseResult{}, gated
	}
	return out, nil
}

// RefundInput configures full or partial refund of remaining held escrow funds.
type RefundInput struct {
	Amount   int64  `json:"amount,omitempty"`
	Full     bool   `json:"full,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Scenario string `json:"scenario,omitempty"` // sandbox provider simulation override
}

// RefundResult bundles updated escrow and refund state.
type RefundResult struct {
	Escrow   EscrowArrangement `json:"escrow"`
	Refund   EscrowRefund      `json:"refund"`
	Replayed bool              `json:"replayed,omitempty"`
}

// RefundFunds refunds all or part of remaining un-released escrow funds back to payer wallet or PSP.
func (s *Service) RefundFunds(
	ctx context.Context,
	callerID uuid.UUID,
	isAdmin bool,
	escrowID uuid.UUID,
	idempotencyKey string,
	req RefundInput,
) (RefundResult, error) {
	if idempotencyKey == "" || len(idempotencyKey) > 255 {
		return RefundResult{}, idempotency.ErrKeyRequired
	}
	return s.executeRefund(ctx, callerID, isAdmin, false, escrowID, idempotencyKey, req)
}

func (s *Service) executeRefund(
	ctx context.Context,
	callerID uuid.UUID,
	isAdmin bool,
	disputeBypass bool,
	escrowID uuid.UUID,
	idempotencyKey string,
	req RefundInput,
) (RefundResult, error) {
	var (
		out              RefundResult
		gated            *approval.ApprovalRequiredError
		needProviderCall bool
		refundRow        walletdb.EscrowRefund
		paymentRef       string
		providerCode     string
		origPayAmount    int64
		fencingToken     int64
	)

	// Tx1: Validate balance, lock escrow, reserve refund_liability (or settle immediately if wallet-funded).
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		e, err := q.LockEscrowByID(ctx, escrowID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrEscrowNotFound
		}
		if err != nil {
			return err
		}
		if !isAdmin && !disputeBypass && e.MerchantID != callerID {
			return ErrEscrowNotFound
		}

		if prevRef, rErr := q.GetEscrowRefundByKey(ctx, walletdb.GetEscrowRefundByKeyParams{
			EscrowID: e.ID, IdempotencyKey: idempotencyKey,
		}); rErr == nil {
			if req.Amount > 0 && req.Amount != prevRef.Amount {
				return idempotency.ErrKeyReused
			}
			out = RefundResult{
				Escrow:   toEscrow(e),
				Refund:   toEscrowRefund(prevRef),
				Replayed: true,
			}
			metricEscrowDuplicatesPrevented.WithLabelValues("refund_idempotency").Inc()
			return nil
		}

		if e.Status == string(StateDisputed) && !disputeBypass {
			return ErrEscrowDisputed
		}
		if !disputeBypass && e.Status != string(StateFunded) && e.Status != string(StateHeld) &&
			e.Status != string(StatePartiallyReleased) && e.Status != string(StatePartiallyRefunded) {
			return ErrInvalidTransition
		}

		rem := RemainingEligible(e)
		if rem <= 0 {
			return ErrInsufficientHeld
		}
		rfAmt := req.Amount
		if req.Full || rfAmt == 0 {
			rfAmt = rem
		}
		if rfAmt <= 0 || rfAmt > rem {
			return ErrInsufficientHeld
		}

		// Configurable maker-checker gate before reserving or refunding escrow balances.
		if !disputeBypass && s.approvals != nil && !approval.IsApprovalBypassed(ctx) {
			ar, gErr := s.approvals.CheckOrGateTx(ctx, tx, q, approval.CheckGateInput{
				MerchantID:      e.MerchantID,
				ActorID:         callerID,
				OperationType:   approval.OpEscrowRefund,
				TargetType:      "escrow",
				TargetID:        e.ID,
				AmountMinor:     rfAmt,
				Currency:        e.Currency,
				RecipientUserID: e.CustomerID,
				CanonicalParams: map[string]any{
					"escrow_id": e.ID.String(),
					"amount":    rfAmt,
					"currency":  e.Currency,
					"full":      req.Full,
					"reason":    strings.TrimSpace(req.Reason),
					"scenario":  strings.TrimSpace(req.Scenario),
				},
				IdempotencyKey: idempotencyKey,
				Reason:         strings.TrimSpace(req.Reason),
			})
			if gErr != nil {
				return gErr
			}
			if ar != nil {
				gated = ar
				return nil
			}
		}

		rfType := "partial"
		if disputeBypass {
			rfType = "dispute_resolution"
		} else if rfAmt == rem {
			rfType = "full"
		}
		srcAcct := wallet.EscrowHoldsAccount
		if e.HeldAmount == 0 {
			srcAcct = wallet.EscrowClearingAccount
		}

		now := s.nowUTC()
		actorType := "merchant"
		if disputeBypass {
			actorType = "ops"
		} else if isAdmin && callerID != e.MerchantID {
			actorType = "admin"
		}

		// Wallet-funded escrow refund settles atomically inside Tx1.
		if e.PayerWalletID != nil && *e.PayerWalletID != uuid.Nil && (e.ProviderCode == "" || e.ProviderCode == "wallet") {
			if e.HeldAmount > 0 {
				if err := consumeEscrowHoldsTx(ctx, q, e.ID, rfAmt); err != nil {
					return err
				}
			}
			rfID := uuid.New()
			rfTx, err := s.wallet.WithTx(tx).PostEscrowWalletRefund(ctx, e.ID, rfID, srcAcct, *e.PayerWalletID, rfAmt, e.Currency)
			if err != nil {
				return err
			}
			txID := rfTx.ID
			rfRow, err := q.CreateEscrowRefund(ctx, walletdb.CreateEscrowRefundParams{
				EscrowID:            e.ID,
				MerchantID:          e.MerchantID,
				PaymentID:           e.PrimaryPaymentID,
				Amount:              rfAmt,
				Currency:            e.Currency,
				RefundType:          rfType,
				DestinationType:     "paynest_wallet",
				DestinationWalletID: e.PayerWalletID,
				ProviderCode:        "wallet",
				Status:              string(RefundSucceeded),
				ReserveTxID:         &txID,
				SettleTxID:          &txID,
				ActorType:           actorType,
				ActorID:             callerID.String(),
				Reason:              strings.TrimSpace(req.Reason),
				IdempotencyKey:      idempotencyKey,
				CompletedAt:         pgTime(now),
			})
			if err != nil {
				return err
			}
			newRefunded := e.RefundedAmount + rfAmt
			newRem := e.FundedAmount - e.ReleasedAmount - newRefunded - e.PendingReleaseAmount - e.PendingRefundAmount
			nextStatus := string(StatePartiallyRefunded)
			if newRem == 0 {
				nextStatus = string(StateRefunded)
			}
			var dispRes string
			var dispResAt pgtype.Timestamptz
			if disputeBypass {
				dispRes = "refund"
				dispResAt = pgTime(now)
			} else {
				dispRes = e.DisputeResolution
				dispResAt = e.DisputeResolvedAt
			}
			updatedE, err := q.UpdateEscrowFundingState(ctx, walletdb.UpdateEscrowFundingStateParams{
				Status:               nextStatus,
				FundedAmount:         e.FundedAmount,
				HeldAmount:           e.HeldAmount,
				ReleasedAmount:       e.ReleasedAmount,
				RefundedAmount:       newRefunded,
				PendingReleaseAmount: e.PendingReleaseAmount,
				PendingRefundAmount:  e.PendingRefundAmount,
				PreDisputeStatus:     "",
				DisputeReason:        e.DisputeReason,
				DisputedAt:           e.DisputedAt,
				DisputeResolvedAt:    dispResAt,
				DisputeResolution:    dispRes,
				ID:                   e.ID,
			})
			if err != nil {
				return err
			}
			metricEscrowTransitions.WithLabelValues(e.Status, nextStatus).Inc()
			metricEscrowRefundedMinor.WithLabelValues(e.Currency, rfType).Add(float64(rfAmt))
			evType := walletevents.EscrowPartiallyRefunded
			if nextStatus == string(StateRefunded) {
				evType = walletevents.EscrowRefunded
			}
			_ = recordEscrowEventTx(ctx, q, updatedE, "escrow.refunded", e.Status, nextStatus, actorType, callerID.String(), cmpString(req.Reason, "refunded to wallet"), map[string]any{
				"refund_id": rfRow.ID, "amount": rfAmt,
			}, httpx.RequestIDFrom(ctx))
			_ = wallet.EnqueueOutbox(ctx, q, evType, updatedE.ID, walletevents.EscrowEvent{
				EscrowID: updatedE.ID, MerchantID: updatedE.MerchantID, CustomerID: updatedE.CustomerID,
				RefundID: &rfRow.ID, Status: nextStatus, Amount: rfAmt, Currency: updatedE.Currency,
				RemainingHeld: newRem, ReleasedAmount: updatedE.ReleasedAmount, RefundedAmount: newRefunded,
			})
			out = RefundResult{Escrow: toEscrow(updatedE), Refund: toEscrowRefund(rfRow)}
			return nil
		}

		// External provider refund: verify capability first before reserving liability!
		if e.PrimaryPaymentID == nil {
			return ErrEscrowNotFunded
		}
		p, err := q.GetPaymentByID(ctx, *e.PrimaryPaymentID)
		if err != nil {
			return err
		}
		provCode := cmpString(p.Provider, e.ProviderCode)
		if s.providers != nil {
			caps, cErr := s.providers.CapabilitiesFor(ctx, provCode)
			if cErr != nil {
				return cErr
			}
			if !caps.SupportsRefunds || (rfAmt < p.Amount && !caps.SupportsPartialRefunds) {
				return fmt.Errorf("%w: provider %s does not support requested refund", ErrUnsupportedCap, provCode)
			}
		}

		if e.HeldAmount > 0 {
			if err := consumeEscrowHoldsTx(ctx, q, e.ID, rfAmt); err != nil {
				return err
			}
		}
		rfID := uuid.New()
		resTx, err := s.wallet.WithTx(tx).ReserveEscrowRefund(ctx, e.ID, rfID, srcAcct, rfAmt, e.Currency)
		if err != nil {
			return err
		}
		resTxID := resTx.ID
		rfRow, err := q.CreateEscrowRefund(ctx, walletdb.CreateEscrowRefundParams{
			EscrowID:        e.ID,
			MerchantID:      e.MerchantID,
			PaymentID:       e.PrimaryPaymentID,
			Amount:          rfAmt,
			Currency:        e.Currency,
			RefundType:      rfType,
			DestinationType: "provider_refund",
			ProviderCode:    provCode,
			Status:          string(RefundPending),
			ReserveTxID:     &resTxID,
			NextAttemptAt:   pgTime(now),
			ActorType:       actorType,
			ActorID:         callerID.String(),
			Reason:          strings.TrimSpace(req.Reason),
			IdempotencyKey:  idempotencyKey,
		})
		if err != nil {
			return err
		}
		prevStatus := e.Status
		if prevStatus == string(StateDisputed) && e.PreDisputeStatus != "" {
			prevStatus = e.PreDisputeStatus
		}
		updatedE, err := q.UpdateEscrowFundingState(ctx, walletdb.UpdateEscrowFundingStateParams{
			Status:               string(StateRefundPending),
			FundedAmount:         e.FundedAmount,
			HeldAmount:           e.HeldAmount,
			ReleasedAmount:       e.ReleasedAmount,
			RefundedAmount:       e.RefundedAmount,
			PendingReleaseAmount: e.PendingReleaseAmount,
			PendingRefundAmount:  e.PendingRefundAmount + rfAmt,
			PreDisputeStatus:     prevStatus,
			DisputeReason:        e.DisputeReason,
			DisputedAt:           e.DisputedAt,
			DisputeResolvedAt:    e.DisputeResolvedAt,
			DisputeResolution:    e.DisputeResolution,
			ID:                   e.ID,
		})
		if err != nil {
			return err
		}
		// Claim refund immediately with lease + fencing token for step 2 outside DB lock.
		claimedRows, err := q.ClaimDueEscrowRefunds(ctx, walletdb.ClaimDueEscrowRefundsParams{
			Now:            now.Add(time.Second),
			LeaseOwner:     "inline-refund",
			LeaseExpiresAt: pgTime(now.Add(s.leaseDuration)),
			BatchSize:      10,
		})
		if err == nil {
			for _, cr := range claimedRows {
				if cr.ID == rfRow.ID {
					rfRow = cr
					fencingToken = cr.FencingToken
					break
				}
			}
		}
		_ = recordEscrowEventTx(ctx, q, updatedE, "escrow.refund_initiated", e.Status, string(StateRefundPending), actorType, callerID.String(), cmpString(req.Reason, "external provider refund initiated"), map[string]any{
			"refund_id": rfRow.ID, "amount": rfAmt, "provider": provCode,
		}, httpx.RequestIDFrom(ctx))
		_ = wallet.EnqueueOutbox(ctx, q, walletevents.EscrowRefundInitiated, updatedE.ID, walletevents.EscrowEvent{
			EscrowID: updatedE.ID, MerchantID: updatedE.MerchantID, CustomerID: updatedE.CustomerID,
			RefundID: &rfRow.ID, Status: string(StateRefundPending), Amount: rfAmt, Currency: updatedE.Currency,
		})
		needProviderCall = true
		refundRow = rfRow
		paymentRef = p.ProviderReference
		providerCode = provCode
		origPayAmount = p.Amount
		out = RefundResult{Escrow: toEscrow(updatedE), Refund: toEscrowRefund(rfRow)}
		return nil
	})
	if err != nil {
		return out, err
	}
	if gated != nil {
		return RefundResult{}, gated
	}
	if !needProviderCall || fencingToken == 0 {
		return out, nil
	}

	// Step 2 (Outside DB transaction): call provider RefundPayment.
	prov, ok := s.providers.Get(providerCode)
	if !ok {
		return out, nil
	}
	res, provErr := prov.RefundPayment(ctx, provider.RefundRequest{
		PaymentID:         *refundRow.PaymentID,
		ProviderReference: paymentRef,
		Amount:            refundRow.Amount,
		Currency:          refundRow.Currency,
		Partial:           refundRow.Amount < origPayAmount,
		Reason:            refundRow.Reason,
		Idempotency:       "refund:" + refundRow.ID.String(),
		Scenario:          req.Scenario,
	})

	// Step 3: Commit settlement, unknown hold, or compensating reversal back to escrow_holds.
	err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		lockedR, err := q.LockEscrowRefundByID(ctx, refundRow.ID)
		if err != nil {
			return err
		}
		if lockedR.FencingToken != fencingToken || lockedR.Status == string(RefundSucceeded) {
			out.Refund = toEscrowRefund(lockedR)
			return nil
		}
		lockedE, err := q.LockEscrowByID(ctx, lockedR.EscrowID)
		if err != nil {
			return err
		}
		now := s.nowUTC()

		if provErr != nil {
			_, outcome, _ := provider.ClassifyError(provErr)
			if outcome == provider.OutcomeUnknownTimeout {
				updR, _ := q.UpdateEscrowRefundState(ctx, walletdb.UpdateEscrowRefundStateParams{
					Status:        string(RefundUnknown),
					FailureCode:   "ambiguous_refund_timeout",
					FailureReason: provider.RedactSensitive(provErr.Error()),
					NextAttemptAt: pgTime(now.Add(30 * time.Second)),
					AttemptCount:  lockedR.AttemptCount + 1,
					ID:            lockedR.ID,
					FencingToken:  fencingToken,
				})
				out.Refund = toEscrowRefund(updR)
				out.Escrow = toEscrow(lockedE)
				return nil
			}
			return s.compensateRefundFailureTx(ctx, tx, q, lockedE, lockedR, fencingToken, "provider_refund_error", provider.RedactSensitive(provErr.Error()), &out)
		}

		switch res.Status {
		case provider.StatusSucceeded:
			settleTx, err := s.wallet.WithTx(tx).SettleEscrowProviderRefund(ctx, lockedE.ID, lockedR.ID, providerCode, lockedR.Amount, lockedR.Currency)
			if err != nil {
				return err
			}
			stID := settleTx.ID
			updR, err := q.UpdateEscrowRefundState(ctx, walletdb.UpdateEscrowRefundStateParams{
				Status:            string(RefundSucceeded),
				ProviderRefundRef: res.RefundReference,
				SettleTxID:        &stID,
				AttemptCount:      lockedR.AttemptCount + 1,
				CompletedAt:       pgTime(now),
				ID:                lockedR.ID,
				FencingToken:      fencingToken,
			})
			if err != nil {
				return err
			}
			newRefunded := lockedE.RefundedAmount + lockedR.Amount
			newPending := max64(0, lockedE.PendingRefundAmount-lockedR.Amount)
			newRem := lockedE.FundedAmount - lockedE.ReleasedAmount - newRefunded - lockedE.PendingReleaseAmount - newPending
			nextStatus := string(StatePartiallyRefunded)
			if newRem == 0 {
				nextStatus = string(StateRefunded)
			}
			updE, err := q.UpdateEscrowFundingState(ctx, walletdb.UpdateEscrowFundingStateParams{
				Status:               nextStatus,
				FundedAmount:         lockedE.FundedAmount,
				HeldAmount:           lockedE.HeldAmount,
				ReleasedAmount:       lockedE.ReleasedAmount,
				RefundedAmount:       newRefunded,
				PendingReleaseAmount: lockedE.PendingReleaseAmount,
				PendingRefundAmount:  newPending,
				PreDisputeStatus:     "",
				DisputeReason:        lockedE.DisputeReason,
				DisputedAt:           lockedE.DisputedAt,
				DisputeResolvedAt:    lockedE.DisputeResolvedAt,
				DisputeResolution:    lockedE.DisputeResolution,
				ID:                   lockedE.ID,
			})
			if err != nil {
				return err
			}
			metricEscrowTransitions.WithLabelValues(lockedE.Status, nextStatus).Inc()
			metricEscrowRefundedMinor.WithLabelValues(lockedE.Currency, lockedR.RefundType).Add(float64(lockedR.Amount))
			out.Escrow = toEscrow(updE)
			out.Refund = toEscrowRefund(updR)
			return nil
		case provider.StatusFailed:
			return s.compensateRefundFailureTx(ctx, tx, q, lockedE, lockedR, fencingToken, res.FailureCode, res.FailureReason, &out)
		default:
			updR, _ := q.UpdateEscrowRefundState(ctx, walletdb.UpdateEscrowRefundStateParams{
				Status:            string(RefundPending),
				ProviderRefundRef: res.RefundReference,
				NextAttemptAt:     pgTime(now.Add(30 * time.Second)),
				AttemptCount:      lockedR.AttemptCount + 1,
				ID:                lockedR.ID,
				FencingToken:      fencingToken,
			})
			out.Refund = toEscrowRefund(updR)
			out.Escrow = toEscrow(lockedE)
			return nil
		}
	})
	return out, err
}

func (s *Service) compensateRefundFailureTx(
	ctx context.Context, tx pgx.Tx, q *walletdb.Queries,
	lockedE walletdb.EscrowArrangement, lockedR walletdb.EscrowRefund,
	fencingToken int64, code, reason string, out *RefundResult,
) error {
	now := s.nowUTC()
	targetAcct := wallet.EscrowHoldsAccount
	if lockedE.HeldAmount == 0 {
		targetAcct = wallet.EscrowClearingAccount
	} else {
		if err := restoreEscrowHoldsTx(ctx, q, lockedE.ID, lockedR.Amount); err != nil {
			return err
		}
	}
	compTx, err := s.wallet.WithTx(tx).CompensateEscrowRefundFailure(ctx, lockedE.ID, lockedR.ID, targetAcct, lockedR.Amount, lockedR.Currency)
	if err != nil {
		return err
	}
	ctID := compTx.ID
	updR, err := q.UpdateEscrowRefundState(ctx, walletdb.UpdateEscrowRefundStateParams{
		Status:        string(RefundFailed),
		SettleTxID:    &ctID,
		FailureCode:   code,
		FailureReason: reason,
		AttemptCount:  lockedR.AttemptCount + 1,
		CompletedAt:   pgTime(now),
		ID:            lockedR.ID,
		FencingToken:  fencingToken,
	})
	if err != nil {
		return err
	}
	restoreStatus := lockedE.PreDisputeStatus
	if restoreStatus == "" || restoreStatus == string(StateRefundPending) {
		if lockedE.HeldAmount > 0 {
			restoreStatus = string(StateHeld)
			if lockedE.ReleasedAmount > 0 {
				restoreStatus = string(StatePartiallyReleased)
			} else if lockedE.RefundedAmount > 0 {
				restoreStatus = string(StatePartiallyRefunded)
			}
		} else {
			restoreStatus = string(StateFunded)
		}
	}
	newPending := max64(0, lockedE.PendingRefundAmount-lockedR.Amount)
	updE, err := q.UpdateEscrowFundingState(ctx, walletdb.UpdateEscrowFundingStateParams{
		Status:               restoreStatus,
		FundedAmount:         lockedE.FundedAmount,
		HeldAmount:           lockedE.HeldAmount,
		ReleasedAmount:       lockedE.ReleasedAmount,
		RefundedAmount:       lockedE.RefundedAmount,
		PendingReleaseAmount: lockedE.PendingReleaseAmount,
		PendingRefundAmount:  newPending,
		PreDisputeStatus:     "",
		DisputeReason:        lockedE.DisputeReason,
		DisputedAt:           lockedE.DisputedAt,
		DisputeResolvedAt:    lockedE.DisputeResolvedAt,
		DisputeResolution:    lockedE.DisputeResolution,
		ID:                   lockedE.ID,
	})
	if err != nil {
		return err
	}
	_ = recordEscrowEventTx(ctx, q, updE, "escrow.refund_failed_compensated", lockedE.Status, restoreStatus, "system", "refund_compensation", reason, map[string]any{
		"refund_id": lockedR.ID, "compensation_tx_id": compTx.ID,
	}, "")
	out.Escrow = toEscrow(updE)
	out.Refund = toEscrowRefund(updR)
	return nil
}

// CancelEscrow cancels an unfunded CREATED / AWAITING_PAYMENT escrow arrangement.
func (s *Service) CancelEscrow(ctx context.Context, callerID uuid.UUID, isAdmin bool, escrowID uuid.UUID, reason string) (EscrowArrangement, error) {
	var out EscrowArrangement
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		e, err := q.LockEscrowByID(ctx, escrowID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrEscrowNotFound
		}
		if err != nil {
			return err
		}
		if !isAdmin && e.MerchantID != callerID {
			return ErrEscrowNotFound
		}
		if e.Status == string(StateCancelled) {
			out = toEscrow(e)
			return nil
		}
		if e.FundedAmount > 0 || (e.Status != string(StateCreated) && e.Status != string(StateAwaitingPayment)) {
			return ErrInvalidTransition
		}
		// Ensure no SUCCEEDED payment exists.
		eid := e.ID
		if pay, pErr := q.GetPaymentByEscrowOpenOrSucceeded(ctx, &eid); pErr == nil && pay.Status == string(checkout.StateSucceeded) {
			return ErrAlreadyFunded
		}
		now := s.nowUTC()
		if e.AuthStatus == "AUTHORIZED" && e.ProviderCode != "" && e.ProviderAuthRef != "" {
			if prov, ok := s.providers.Get(e.ProviderCode); ok {
				if dc, ok := prov.(provider.DelayedCaptureProvider); ok {
					_ = dc.VoidAuthorization(ctx, e.ProviderAuthRef)
				}
			}
		}
		updated, err := q.UpdateEscrowFundingState(ctx, walletdb.UpdateEscrowFundingStateParams{
			Status:      string(StateCancelled),
			AuthStatus:  map[bool]string{true: "VOIDED", false: e.AuthStatus}[e.AuthStatus == "AUTHORIZED"],
			CancelledAt: pgTime(now),
			ID:          e.ID,
		})
		if err != nil {
			return err
		}
		metricEscrowTransitions.WithLabelValues(e.Status, string(StateCancelled)).Inc()
		_ = recordEscrowEventTx(ctx, q, updated, "escrow.cancelled", e.Status, string(StateCancelled), "caller", callerID.String(), cmpString(reason, "cancelled before funding"), nil, httpx.RequestIDFrom(ctx))
		_ = wallet.EnqueueOutbox(ctx, q, walletevents.EscrowCancelled, updated.ID, walletevents.EscrowEvent{
			EscrowID: updated.ID, MerchantID: updated.MerchantID, CustomerID: updated.CustomerID,
			Status: string(StateCancelled), Currency: updated.Currency, Reason: reason,
		})
		out = toEscrow(updated)
		return nil
	})
	return out, err
}

// OpenDispute puts an active funded/held escrow arrangement into DISPUTED restriction.
func (s *Service) OpenDispute(ctx context.Context, callerID uuid.UUID, isOps bool, escrowID uuid.UUID, reason string) (EscrowArrangement, error) {
	if strings.TrimSpace(reason) == "" {
		var v apperr.ValidationError
		v.Add("reason", "is required to open a dispute")
		return EscrowArrangement{}, v.Err()
	}
	var out EscrowArrangement
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		e, err := q.LockEscrowByID(ctx, escrowID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrEscrowNotFound
		}
		if err != nil {
			return err
		}
		isCustomer := e.CustomerID != nil && *e.CustomerID == callerID
		if !isOps && e.MerchantID != callerID && !isCustomer {
			return ErrEscrowNotFound
		}
		if e.Status == string(StateDisputed) {
			out = toEscrow(e)
			return nil
		}
		if !EscrowState(e.Status).CanBecome(StateDisputed) {
			return ErrInvalidTransition
		}
		now := s.nowUTC()
		updated, err := q.UpdateEscrowFundingState(ctx, walletdb.UpdateEscrowFundingStateParams{
			Status:               string(StateDisputed),
			FundedAmount:         e.FundedAmount,
			HeldAmount:           e.HeldAmount,
			ReleasedAmount:       e.ReleasedAmount,
			RefundedAmount:       e.RefundedAmount,
			PendingReleaseAmount: e.PendingReleaseAmount,
			PendingRefundAmount:  e.PendingRefundAmount,
			PreDisputeStatus:     e.Status,
			DisputeReason:        strings.TrimSpace(reason),
			DisputedAt:           pgTime(now),
			ID:                   e.ID,
		})
		if err != nil {
			return err
		}
		metricEscrowTransitions.WithLabelValues(e.Status, string(StateDisputed)).Inc()
		_ = recordEscrowEventTx(ctx, q, updated, "escrow.disputed", e.Status, string(StateDisputed), "caller", callerID.String(), reason, nil, httpx.RequestIDFrom(ctx))
		_ = wallet.EnqueueOutbox(ctx, q, walletevents.EscrowDisputed, updated.ID, walletevents.EscrowEvent{
			EscrowID: updated.ID, MerchantID: updated.MerchantID, CustomerID: updated.CustomerID,
			Status: string(StateDisputed), Currency: updated.Currency, RemainingHeld: RemainingEligible(updated), Reason: reason,
		})
		out = toEscrow(updated)
		return nil
	})
	return out, err
}

// ResolveDisputeInput controls authorized dispute resolution by reviewer/admin.
type ResolveDisputeInput struct {
	Resolution string `json:"resolution"` // resume | release | refund
	Amount     int64  `json:"amount,omitempty"`
	Reason     string `json:"reason"`
}

// ResolveDispute resolves a DISPUTED escrow strictly for authorized reviewer/admin roles.
func (s *Service) ResolveDispute(
	ctx context.Context,
	callerID uuid.UUID,
	isOps bool,
	escrowID uuid.UUID,
	idempotencyKey string,
	req ResolveDisputeInput,
) (EscrowArrangement, error) {
	if !isOps {
		return EscrowArrangement{}, ErrUnauthorizedAction
	}
	if idempotencyKey == "" {
		return EscrowArrangement{}, idempotency.ErrKeyRequired
	}
	res := strings.ToLower(strings.TrimSpace(req.Resolution))
	if res != "resume" && res != "release" && res != "refund" {
		var v apperr.ValidationError
		v.Add("resolution", "must be resume, release, or refund")
		return EscrowArrangement{}, v.Err()
	}
	if strings.TrimSpace(req.Reason) == "" {
		var v apperr.ValidationError
		v.Add("reason", "is required")
		return EscrowArrangement{}, v.Err()
	}

	switch res {
	case "release":
		relRes, err := s.executeRelease(ctx, callerID, true, true, escrowID, idempotencyKey, ReleaseInput{
			Amount: req.Amount,
			Full:   req.Amount == 0,
			Reason: "dispute resolution: " + req.Reason,
		})
		return relRes.Escrow, err
	case "refund":
		rfRes, err := s.executeRefund(ctx, callerID, true, true, escrowID, idempotencyKey, RefundInput{
			Amount: req.Amount,
			Full:   req.Amount == 0,
			Reason: "dispute resolution: " + req.Reason,
		})
		return rfRes.Escrow, err
	default: // resume
		var out EscrowArrangement
		err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
			e, err := q.LockEscrowByID(ctx, escrowID)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrEscrowNotFound
			}
			if err != nil {
				return err
			}
			if e.Status != string(StateDisputed) {
				return ErrInvalidTransition
			}
			target := cmpString(e.PreDisputeStatus, string(StateHeld))
			now := s.nowUTC()
			updated, err := q.UpdateEscrowFundingState(ctx, walletdb.UpdateEscrowFundingStateParams{
				Status:               target,
				FundedAmount:         e.FundedAmount,
				HeldAmount:           e.HeldAmount,
				ReleasedAmount:       e.ReleasedAmount,
				RefundedAmount:       e.RefundedAmount,
				PendingReleaseAmount: e.PendingReleaseAmount,
				PendingRefundAmount:  e.PendingRefundAmount,
				PreDisputeStatus:     "",
				DisputeReason:        e.DisputeReason,
				DisputedAt:           e.DisputedAt,
				DisputeResolvedAt:    pgTime(now),
				DisputeResolution:    "resume",
				ID:                   e.ID,
			})
			if err != nil {
				return err
			}
			_ = audit.Record(ctx, tx, audit.Event{
				Actor: callerID.String(), Action: "escrow.dispute.resume", Target: updated.ID.String(),
				Details: map[string]any{"resumed_to": target, "reason": req.Reason},
			})
			_ = recordEscrowEventTx(ctx, q, updated, "escrow.dispute_resolved", string(StateDisputed), target, "ops", callerID.String(), req.Reason, nil, httpx.RequestIDFrom(ctx))
			_ = wallet.EnqueueOutbox(ctx, q, walletevents.EscrowDisputeResolved, updated.ID, walletevents.EscrowEvent{
				EscrowID: updated.ID, MerchantID: updated.MerchantID, CustomerID: updated.CustomerID,
				Status: target, Currency: updated.Currency, RemainingHeld: RemainingEligible(updated), Reason: req.Reason,
			})
			out = toEscrow(updated)
			return nil
		})
		return out, err
	}
}

// ExpireDueEscrows transitions overdue unfunded arrangements and expired provider authorizations to EXPIRED.
func (s *Service) ExpireDueEscrows(ctx context.Context, batchSize int) (int, error) {
	if batchSize <= 0 {
		batchSize = 50
	}
	now := s.nowUTC()
	candidates, err := s.q().ListDueExpiringEscrows(ctx, walletdb.ListDueExpiringEscrowsParams{
		Now: now, BatchSize: int32(batchSize),
	})
	if err != nil {
		return 0, err
	}
	expired := 0
	for _, cand := range candidates {
		err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
			e, err := q.LockEscrowByID(ctx, cand.ID)
			if err != nil {
				return err
			}
			if e.Status != string(StateCreated) && e.Status != string(StateAwaitingPayment) {
				return nil
			}
			authExpired := e.AuthStatus == "AUTHORIZED" && e.AuthExpiresAt.Valid && !e.AuthExpiresAt.Time.After(now)
			if e.ExpiresAt.After(now) && !authExpired {
				return nil
			}
			authStatus := e.AuthStatus
			if authExpired {
				authStatus = "EXPIRED"
			}
			upd, err := q.UpdateEscrowFundingState(ctx, walletdb.UpdateEscrowFundingStateParams{
				Status:     string(StateExpired),
				AuthStatus: authStatus,
				ExpiredAt:  pgTime(now),
				ID:         e.ID,
			})
			if err != nil {
				return err
			}
			expired++
			metricEscrowTransitions.WithLabelValues(e.Status, string(StateExpired)).Inc()
			_ = recordEscrowEventTx(ctx, q, upd, "escrow.expired", e.Status, string(StateExpired), "system", "expiration_worker", "escrow or authorization expired", nil, "")
			return wallet.EnqueueOutbox(ctx, q, walletevents.EscrowExpired, upd.ID, walletevents.EscrowEvent{
				EscrowID: upd.ID, MerchantID: upd.MerchantID, CustomerID: upd.CustomerID,
				Status: string(StateExpired), Currency: upd.Currency,
			})
		})
		if err != nil {
			s.logger.WarnContext(ctx, "expire escrow failed", "escrow_id", cand.ID, "err", err)
		}
	}
	return expired, nil
}

// ---- Queries & History ----

// EscrowDetail bundles an escrow with its holds, releases, refunds, allocations, payouts, and audit events.
type EscrowDetail struct {
	Escrow      EscrowArrangement         `json:"escrow"`
	Holds       []EscrowHold              `json:"holds"`
	Releases    []EscrowRelease           `json:"releases"`
	Refunds     []EscrowRefund            `json:"refunds"`
	Allocations []SplitAllocationSnapshot `json:"allocations"`
	Payouts     []PayoutInstruction       `json:"payouts"`
	Events      []EscrowEvent             `json:"events"`
}

// GetEscrowDetail loads an escrow arrangement enforcing tenant isolation.
func (s *Service) GetEscrowDetail(ctx context.Context, callerID uuid.UUID, isOps bool, escrowID uuid.UUID) (EscrowDetail, error) {
	row, err := s.q().GetEscrowByID(ctx, escrowID)
	if errors.Is(err, pgx.ErrNoRows) {
		return EscrowDetail{}, ErrEscrowNotFound
	}
	if err != nil {
		return EscrowDetail{}, err
	}
	isCustomer := row.CustomerID != nil && *row.CustomerID == callerID
	if !isOps && row.MerchantID != callerID && !isCustomer {
		return EscrowDetail{}, ErrEscrowNotFound
	}
	holds, _ := s.q().ListEscrowHolds(ctx, row.ID)
	rels, _ := s.q().ListEscrowReleases(ctx, row.ID)
	rfs, _ := s.q().ListEscrowRefunds(ctx, row.ID)
	allocs, _ := s.q().ListSplitAllocationsByEscrow(ctx, &row.ID)
	payouts, _ := s.q().ListPayoutInstructions(ctx, walletdb.ListPayoutInstructionsParams{
		HasEscrow: true, EscrowID: row.ID, PageSize: 100,
	})
	evs, _ := s.q().ListEscrowEvents(ctx, row.ID)

	out := EscrowDetail{
		Escrow:      toEscrow(row),
		Holds:       make([]EscrowHold, len(holds)),
		Releases:    make([]EscrowRelease, len(rels)),
		Refunds:     make([]EscrowRefund, len(rfs)),
		Allocations: toSplitAllocationSlice(allocs),
		Payouts:     make([]PayoutInstruction, len(payouts)),
		Events:      make([]EscrowEvent, len(evs)),
	}
	for i, h := range holds {
		out.Holds[i] = toEscrowHold(h)
	}
	for i, r := range rels {
		out.Releases[i] = toEscrowRelease(r)
	}
	for i, rf := range rfs {
		out.Refunds[i] = toEscrowRefund(rf)
	}
	for i, p := range payouts {
		out.Payouts[i] = toPayout(p)
	}
	for i, ev := range evs {
		out.Events[i] = toEscrowEvent(ev)
	}
	return out, nil
}

// ListEscrows returns paginated escrows filtered by merchant/customer/status/currency.
func (s *Service) ListEscrows(ctx context.Context, callerID uuid.UUID, isOps bool, status, currency, view, cursor string, limit int) ([]EscrowArrangement, string, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	hasCursor, cAt, cID, err := decodeCursor(cursor)
	if err != nil {
		var v apperr.ValidationError
		v.Add("cursor", "invalid cursor")
		return nil, "", v.Err()
	}
	var hasMerch, hasCust bool
	var merchID, custID uuid.UUID
	if strings.EqualFold(view, "customer") {
		hasCust = true
		custID = callerID
	} else if !isOps || !strings.EqualFold(view, "all") {
		hasMerch = true
		merchID = callerID
	}
	rows, err := s.reportsQ().ListEscrows(ctx, walletdb.ListEscrowsParams{
		HasMerchant:     hasMerch,
		MerchantID:      merchID,
		HasCustomer:     hasCust,
		CustomerID:      custID,
		Status:          strings.ToUpper(strings.TrimSpace(status)),
		Currency:        strings.ToUpper(strings.TrimSpace(currency)),
		HasCursor:       hasCursor,
		CursorCreatedAt: cAt,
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
	out := make([]EscrowArrangement, len(rows))
	for i, r := range rows {
		out[i] = toEscrow(r)
	}
	return out, next, nil
}

// GetPaymentAllocations returns immutable split allocation snapshots associated with a payment.
func (s *Service) GetPaymentAllocations(ctx context.Context, callerID uuid.UUID, isOps bool, paymentID uuid.UUID) ([]SplitAllocationSnapshot, error) {
	p, err := s.q().GetPaymentByID(ctx, paymentID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, checkout.ErrPaymentNotFound
	}
	if err != nil {
		return nil, err
	}
	isCustomer := p.CustomerID != nil && *p.CustomerID == callerID
	if !isOps && p.MerchantID != callerID && !isCustomer {
		return nil, checkout.ErrPaymentNotFound
	}
	rows, err := s.q().ListSplitAllocationsByPayment(ctx, &p.ID)
	if err != nil {
		return nil, err
	}
	return toSplitAllocationSlice(rows), nil
}

// ---- Helpers ----

func consumeEscrowHoldsTx(ctx context.Context, q *walletdb.Queries, escrowID uuid.UUID, amount int64) error {
	holds, err := q.LockEscrowHolds(ctx, escrowID)
	if err != nil {
		return err
	}
	rem := amount
	for _, h := range holds {
		if rem <= 0 {
			break
		}
		take := min64(h.RemainingAmount, rem)
		newRem := h.RemainingAmount - take
		st := "PARTIALLY_SETTLED"
		if newRem == 0 {
			st = "SETTLED"
		}
		if _, err := q.UpdateEscrowHoldRemaining(ctx, walletdb.UpdateEscrowHoldRemainingParams{
			RemainingAmount: newRem,
			Status:          st,
			ID:              h.ID,
		}); err != nil {
			return err
		}
		rem -= take
	}
	if rem > 0 {
		return ErrInsufficientHeld
	}
	return nil
}

func restoreEscrowHoldsTx(ctx context.Context, q *walletdb.Queries, escrowID uuid.UUID, amount int64) error {
	holds, err := q.ListEscrowHolds(ctx, escrowID)
	if err != nil || len(holds) == 0 {
		return ErrInsufficientHeld
	}
	h := holds[0]
	newRem := h.RemainingAmount + amount
	if newRem > h.Amount {
		newRem = h.Amount
	}
	st := "HELD"
	if newRem < h.Amount {
		st = "PARTIALLY_SETTLED"
	}
	_, err = q.UpdateEscrowHoldRemaining(ctx, walletdb.UpdateEscrowHoldRemainingParams{
		RemainingAmount: newRem,
		Status:          st,
		ID:              h.ID,
	})
	return err
}

func recordEscrowEventTx(
	ctx context.Context, q *walletdb.Queries, e walletdb.EscrowArrangement,
	eventType, fromStatus, toStatus, actorType, actorID, reason string,
	metadata any, corrID string,
) error {
	metaBytes := []byte(`{}`)
	if metadata != nil {
		if b, err := json.Marshal(metadata); err == nil {
			metaBytes = b
		}
	}
	_, err := q.InsertEscrowEvent(ctx, walletdb.InsertEscrowEventParams{
		EscrowID:      e.ID,
		MerchantID:    e.MerchantID,
		EventType:     eventType,
		FromStatus:    fromStatus,
		ToStatus:      toStatus,
		ActorType:     actorType,
		ActorID:       actorID,
		Reason:        reason,
		Metadata:      metaBytes,
		CorrelationID: corrID,
	})
	return err
}

func (s *Service) policyOrDefault() provider.Policy {
	return provider.DefaultPolicy()
}

func marshalMetadata(m map[string]string) ([]byte, error) {
	if len(m) == 0 {
		return []byte(`{}`), nil
	}
	if len(m) > 20 {
		var v apperr.ValidationError
		v.Add("metadata", "must contain at most 20 keys")
		return nil, v.Err()
	}
	for k, val := range m {
		if err := rejectRawCredentials(k + ":" + val); err != nil {
			return nil, err
		}
		if len(k) > 64 || len(val) > 256 {
			var v apperr.ValidationError
			v.Add("metadata", "keys <= 64 chars and values <= 256 chars")
			return nil, v.Err()
		}
	}
	return json.Marshal(m)
}

func toSplitConfig(row walletdb.SplitConfiguration, rules []SplitRuleSummary) SplitConfiguration {
	return SplitConfiguration{
		ID:                     row.ID,
		MerchantID:             row.MerchantID,
		Name:                   row.Name,
		Description:            row.Description,
		Currency:               row.Currency,
		Active:                 row.Active,
		CurrentVersion:         row.CurrentVersion,
		PlatformFeeBps:         row.PlatformFeeBps,
		PlatformFeeFixedMinor:  row.PlatformFeeFixedMinor,
		PlatformFeeMode:        row.PlatformFeeMode,
		RemainderPolicy:        row.RemainderPolicy,
		RemainderBeneficiaryID: row.RemainderBeneficiaryID,
		RoundingMode:           row.RoundingMode,
		EffectiveAt:            row.EffectiveAt.UTC(),
		Rules:                  rules,
		CreatedAt:              row.CreatedAt.UTC(),
		UpdatedAt:              row.UpdatedAt.UTC(),
	}
}

func toSplitAllocationSlice(rows []walletdb.SplitAllocation) []SplitAllocationSnapshot {
	out := make([]SplitAllocationSnapshot, len(rows))
	for i, r := range rows {
		out[i] = toSplitAllocation(r)
	}
	return out
}

func filterPayoutsByRelease(rows []walletdb.PayoutInstruction, releaseID uuid.UUID) []PayoutInstruction {
	var out []PayoutInstruction
	for _, r := range rows {
		if r.EscrowReleaseID != nil && *r.EscrowReleaseID == releaseID {
			out = append(out, toPayout(r))
		}
	}
	return out
}

func toCheckoutPayment(p walletdb.Payment) checkout.Payment {
	var settled *time.Time
	if p.SettledAt.Valid {
		t := p.SettledAt.Time.UTC()
		settled = &t
	}
	var linkID, sessID uuid.UUID
	if p.PaymentLinkID != nil {
		linkID = *p.PaymentLinkID
	}
	if p.CheckoutSessionID != nil {
		sessID = *p.CheckoutSessionID
	}
	return checkout.Payment{
		ID:                    p.ID,
		PaymentLinkID:         linkID,
		CheckoutSessionID:     sessID,
		MerchantID:            p.MerchantID,
		MerchantWalletID:      p.MerchantWalletID,
		CustomerID:            p.CustomerID,
		PayerWalletID:         p.PayerWalletID,
		Amount:                p.Amount,
		Currency:              p.Currency,
		PaymentMethod:         p.PaymentMethod,
		Provider:              p.Provider,
		ProviderReference:     p.ProviderReference,
		ProviderActionURL:     p.ProviderActionUrl,
		Region:                p.Region,
		RoutingDecisionID:     p.RoutingDecisionID,
		AttemptCount:          p.AttemptCount,
		InternalTransactionID: p.InternalTransactionID,
		Status:                p.Status,
		FailureCode:           p.FailureCode,
		FailureReason:         p.FailureReason,
		CreatedAt:             p.CreatedAt.UTC(),
		UpdatedAt:             p.UpdatedAt.UTC(),
		SettledAt:             settled,
	}
}

func cmpString(a, b string) string {
	if strings.TrimSpace(a) != "" {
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

func min64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

func nonZeroTime(t time.Time) time.Time {
	if t.IsZero() {
		return time.Now().UTC()
	}
	return t
}

func sha256Hex(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

func encodeCursor(t time.Time, id uuid.UUID) string {
	return base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%d|%s", t.UTC().UnixNano(), id.String())))
}

func decodeCursor(cursor string) (bool, time.Time, uuid.UUID, error) {
	c := strings.TrimSpace(cursor)
	if c == "" {
		return false, time.Time{}, uuid.Nil, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return false, time.Time{}, uuid.Nil, err
	}
	parts := strings.SplitN(string(b), "|", 2)
	if len(parts) != 2 {
		return false, time.Time{}, uuid.Nil, errors.New("invalid cursor")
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
