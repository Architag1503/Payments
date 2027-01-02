package subscription

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/fiston-user/payments/internal/approval"
	"github.com/fiston-user/payments/internal/checkout"
	"github.com/fiston-user/payments/internal/fx"
	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/platform/audit"
	"github.com/fiston-user/payments/internal/platform/idempotency"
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

// Config configures the Milestone 5 Subscription & Recurring Billing Service.
type Config struct {
	WalletStore   *wallet.Store
	WalletService *wallet.Service
	Checkout      *checkout.Service
	Providers     *provider.Registry
	Router        *routing.Service
	Keys          *idempotency.Store
	Tax           TaxCalculator
	Now           func() time.Time
	LeaseDuration time.Duration
	CatchupPolicy CatchupPolicy
	Logger        *slog.Logger
}

// Service owns Subscription Plans, Authorizations, Lifecycles, Invoices, Durable
// Billing Scheduling, Retries & Dunning, Plan Changes/Proration, and Reporting.
type Service struct {
	store         *wallet.Store
	wallet        *wallet.Service
	checkout      *checkout.Service
	providers     *provider.Registry
	router        *routing.Service
	keys          *idempotency.Store
	approvals     *approval.Service
	tax           TaxCalculator
	leaseDuration time.Duration
	catchupPolicy CatchupPolicy
	logger        *slog.Logger

	clockMu sync.RWMutex
	nowFn   func() time.Time
}

// NewService constructs a subscription Service.
func NewService(cfg Config) *Service {
	taxCalc := cfg.Tax
	if taxCalc == nil {
		taxCalc = ConfiguredTaxCalculator{}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	lease := cfg.LeaseDuration
	if lease <= 0 {
		lease = 30 * time.Second
	}
	catchup := cfg.CatchupPolicy
	if !catchup.Valid() {
		catchup = CatchupSingleCharge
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
		tax:           taxCalc,
		leaseDuration: lease,
		catchupPolicy: catchup,
		logger:        log,
		nowFn:         nowFn,
	}
}

// SetClock swaps the clock source cleanly for deterministic calendar/dunning tests.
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

func (s *Service) resolveMerchantWallet(ctx context.Context, merchantID uuid.UUID, cur string, walletID *uuid.UUID) (wallet.Account, error) {
	asMerch := s.wallet.As(merchantID)
	if walletID != nil && *walletID != uuid.Nil {
		acc, err := asMerch.Wallet(ctx, *walletID)
		if err != nil {
			return wallet.Account{}, err
		}
		if acc.Currency != cur {
			return wallet.Account{}, wallet.ErrCurrencyMismatch
		}
		return acc, nil
	}
	return asMerch.FindOwnerWallet(ctx, merchantID, cur)
}

// CreateAuthorizationInput registers a reusable payment authorization / mandate or
// one-time token (used to test and enforce explicit recurring consent).
type CreateAuthorizationInput struct {
	CustomerID          uuid.UUID         `json:"customer_id"`
	CustomerEmail       string            `json:"customer_email,omitempty"`
	PaymentMethod       string            `json:"payment_method"`
	ProviderCode        string            `json:"provider_code,omitempty"`
	ProviderTokenRef    string            `json:"provider_token_ref,omitempty"`
	WalletID            *uuid.UUID        `json:"wallet_id,omitempty"`
	Currency            string            `json:"currency"`
	RecurringAuthorized bool              `json:"recurring_authorized"`
	ConsentScope        string            `json:"consent_scope,omitempty"`
	ExpiresAt           *time.Time        `json:"expires_at,omitempty"`
	Metadata            map[string]string `json:"metadata,omitempty"`
}

// CreateAuthorization validates consent, method, currency, wallet ownership, and credential safety,
// storing a non-secret mandate reference for recurring subscription billing.
func (s *Service) CreateAuthorization(ctx context.Context, merchantID uuid.UUID, req CreateAuthorizationInput) (PaymentAuthorization, error) {
	if merchantID == uuid.Nil {
		return PaymentAuthorization{}, apperr.ErrUnauthenticated
	}
	var v apperr.ValidationError
	if req.CustomerID == uuid.Nil {
		v.Add("customer_id", "is required")
	}
	method := strings.ToLower(strings.TrimSpace(req.PaymentMethod))
	if method == "" {
		v.Add("payment_method", "is required")
	}
	cur := strings.ToUpper(strings.TrimSpace(req.Currency))
	if _, ok := fx.Currency(cur); !ok {
		v.Add("currency", "unsupported currency")
	}
	if err := rejectRawCredentials(req.ProviderTokenRef); err != nil {
		v.Add("provider_token_ref", err.Error())
	}
	for k, val := range req.Metadata {
		if err := rejectRawCredentials(k + ":" + val); err != nil {
			v.Add("metadata", err.Error())
			break
		}
	}

	scope := strings.ToLower(strings.TrimSpace(req.ConsentScope))
	if scope == "" {
		if req.RecurringAuthorized {
			scope = "recurring_subscription"
		} else {
			scope = "one_time"
		}
	}
	if scope != "one_time" && scope != "recurring_subscription" {
		v.Add("consent_scope", "must be one_time or recurring_subscription")
	}
	if req.RecurringAuthorized && scope != "recurring_subscription" {
		v.Add("consent_scope", "recurring_authorized=true requires consent_scope=recurring_subscription")
	}
	if !req.RecurringAuthorized && scope == "recurring_subscription" {
		v.Add("recurring_authorized", "must be true when consent_scope=recurring_subscription")
	}

	tokenRef := strings.TrimSpace(req.ProviderTokenRef)
	if method == checkout.MethodPaynestWallet {
		if req.WalletID == nil || *req.WalletID == uuid.Nil {
			v.Add("wallet_id", "wallet_id is required for paynest_wallet authorization")
		}
	} else if tokenRef == "" {
		v.Add("provider_token_ref", "provider mandate/token reference is required for external payment methods")
	}

	provCode := strings.ToLower(strings.TrimSpace(req.ProviderCode))
	if err := v.Err(); err != nil {
		return PaymentAuthorization{}, err
	}

	if method == checkout.MethodPaynestWallet {
		acc, err := s.wallet.As(req.CustomerID).Wallet(ctx, *req.WalletID)
		if err != nil {
			return PaymentAuthorization{}, fmt.Errorf("%w: customer wallet missing or unauthorized", ErrAuthorizationMismatch)
		}
		if acc.Currency != cur {
			return PaymentAuthorization{}, wallet.ErrCurrencyMismatch
		}
		if acc.Frozen {
			return PaymentAuthorization{}, wallet.ErrWalletFrozen
		}
	} else if provCode != "" && s.providers != nil {
		caps, err := s.providers.CapabilitiesFor(ctx, provCode)
		if err != nil {
			return PaymentAuthorization{}, err
		}
		if req.RecurringAuthorized && !caps.SupportsRecurring {
			return PaymentAuthorization{}, provider.ErrRecurringNotSupported
		}
	}

	metaBytes, _ := json.Marshal(req.Metadata)
	if len(metaBytes) == 0 {
		metaBytes = []byte(`{}`)
	}
	now := s.nowUTC()
	var consentAt pgtype.Timestamptz
	if req.RecurringAuthorized {
		consentAt = pgTime(now)
	}
	row, err := s.q().CreatePaymentAuthorization(ctx, walletdb.CreatePaymentAuthorizationParams{
		MerchantID:          merchantID,
		CustomerID:          req.CustomerID,
		CustomerEmail:       strings.TrimSpace(req.CustomerEmail),
		PaymentMethod:       method,
		ProviderCode:        provCode,
		ProviderTokenRef:    tokenRef,
		WalletID:            req.WalletID,
		Currency:            cur,
		RecurringAuthorized: req.RecurringAuthorized,
		ConsentScope:        scope,
		ConsentGivenAt:      consentAt,
		Status:              "active",
		ExpiresAt:           pgTimePtr(req.ExpiresAt),
		Metadata:            metaBytes,
	})
	if err != nil {
		return PaymentAuthorization{}, err
	}
	return toAuthorization(row), nil
}

// GetAuthorization retrieves a payment authorization enforcing merchant/customer/ops ownership.
func (s *Service) GetAuthorization(ctx context.Context, callerID uuid.UUID, isOps bool, authID uuid.UUID) (PaymentAuthorization, error) {
	row, err := s.q().GetPaymentAuthorizationByID(ctx, authID)
	if errors.Is(err, pgx.ErrNoRows) {
		return PaymentAuthorization{}, ErrAuthorizationNotFound
	}
	if err != nil {
		return PaymentAuthorization{}, err
	}
	if !isOps && row.MerchantID != callerID && row.CustomerID != callerID {
		return PaymentAuthorization{}, ErrAuthorizationNotFound
	}
	return toAuthorization(row), nil
}

// ListAuthorizations lists authorizations scoped to merchant or customer.
func (s *Service) ListAuthorizations(ctx context.Context, merchantID, customerID uuid.UUID, status string, limit int) ([]PaymentAuthorization, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := s.reportsQ().ListPaymentAuthorizations(ctx, walletdb.ListPaymentAuthorizationsParams{
		MerchantID: merchantID,
		CustomerID: customerID,
		Status:     strings.ToLower(strings.TrimSpace(status)),
		PageSize:   int32(limit),
	})
	if err != nil {
		return nil, err
	}
	out := make([]PaymentAuthorization, len(rows))
	for i, r := range rows {
		out[i] = toAuthorization(r)
	}
	return out, nil
}

// RevokeAuthorization revokes an authorization so no future recurring charge can reuse it.
func (s *Service) RevokeAuthorization(ctx context.Context, callerID, authID uuid.UUID) (PaymentAuthorization, error) {
	now := s.nowUTC()
	row, err := s.q().RevokePaymentAuthorization(ctx, walletdb.RevokePaymentAuthorizationParams{
		RevokedAt: pgTime(now),
		ID:        authID,
		CallerID:  callerID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return PaymentAuthorization{}, ErrAuthorizationNotFound
	}
	if err != nil {
		return PaymentAuthorization{}, err
	}
	return toAuthorization(row), nil
}

func (s *Service) validateAuthorizationForRecurring(ctx context.Context, q *walletdb.Queries, authID, merchantID, customerID uuid.UUID, currency string, now time.Time) (walletdb.PaymentAuthorization, error) {
	authRow, err := q.GetPaymentAuthorizationByID(ctx, authID)
	if errors.Is(err, pgx.ErrNoRows) {
		return walletdb.PaymentAuthorization{}, ErrAuthorizationNotFound
	}
	if err != nil {
		return walletdb.PaymentAuthorization{}, err
	}
	if authRow.MerchantID != merchantID || authRow.CustomerID != customerID {
		return walletdb.PaymentAuthorization{}, ErrAuthorizationMismatch
	}
	if !strings.EqualFold(authRow.Currency, currency) {
		return walletdb.PaymentAuthorization{}, ErrAuthorizationMismatch
	}
	if !authRow.RecurringAuthorized || authRow.ConsentScope != "recurring_subscription" {
		return walletdb.PaymentAuthorization{}, ErrRecurringAuthRequired
	}
	if authRow.Status == "revoked" {
		return walletdb.PaymentAuthorization{}, ErrAuthorizationRevoked
	}
	if authRow.Status == "expired" || (authRow.ExpiresAt.Valid && !authRow.ExpiresAt.Time.After(now)) {
		return walletdb.PaymentAuthorization{}, ErrAuthorizationExpired
	}
	if authRow.Status != "active" {
		return walletdb.PaymentAuthorization{}, ErrAuthorizationRevoked
	}
	return authRow, nil
}

// CreateSubscriptionInput initiates a customer subscription against a merchant plan.
type CreateSubscriptionInput struct {
	CustomerID      uuid.UUID         `json:"customer_id"`
	CustomerEmail   string            `json:"customer_email,omitempty"`
	CustomerName    string            `json:"customer_name,omitempty"`
	PlanID          uuid.UUID         `json:"plan_id"`
	AuthorizationID uuid.UUID         `json:"authorization_id"`
	RetryPolicyID   *uuid.UUID        `json:"retry_policy_id,omitempty"`
	CatchupPolicy   string            `json:"catchup_policy,omitempty"`
	ProrationPolicy string            `json:"proration_policy,omitempty"`
	SkipInitialPay  bool              `json:"skip_initial_collection,omitempty"`
	Scenario        string            `json:"scenario,omitempty"` // sandbox simulation override
	ProviderScens   map[string]string `json:"provider_scenarios,omitempty"`
	Region          string            `json:"region,omitempty"`
}

// CreateSubscriptionDetail bundles subscription state and initial invoice/payment when created.
type CreateSubscriptionDetail struct {
	Subscription Subscription      `json:"subscription"`
	Invoice      *Invoice          `json:"invoice,omitempty"`
	Payment      *checkout.Payment `json:"payment,omitempty"`
	Cycle        *BillingCycle     `json:"billing_cycle,omitempty"`
}

// CreateSubscription validates authorization, plan pricing, and idempotency, creates
// the subscription (and initial trial or active cycle + invoice), and collects initial payment if non-trial.
func (s *Service) CreateSubscription(
	ctx context.Context,
	merchantID uuid.UUID,
	idempotencyKey string,
	req CreateSubscriptionInput,
) (CreateSubscriptionDetail, bool, error) {
	if merchantID == uuid.Nil {
		return CreateSubscriptionDetail{}, false, apperr.ErrUnauthenticated
	}
	var v apperr.ValidationError
	if req.CustomerID == uuid.Nil {
		v.Add("customer_id", "is required")
	}
	if req.PlanID == uuid.Nil {
		v.Add("plan_id", "is required")
	}
	if req.AuthorizationID == uuid.Nil {
		v.Add("authorization_id", "is required")
	}
	if utf8.RuneCountInString(strings.TrimSpace(req.CustomerName)) > 120 {
		v.Add("customer_name", "must be at most 120 characters")
	}
	if req.CatchupPolicy != "" && !CatchupPolicy(req.CatchupPolicy).Valid() {
		v.Add("catchup_policy", "must be skip_missed, charge_single_catchup, or charge_all_missed")
	}
	if req.ProrationPolicy != "" && !ProrationPolicy(req.ProrationPolicy).Valid() {
		v.Add("proration_policy", "must be none, next_cycle, or immediate")
	}
	if err := v.Err(); err != nil {
		return CreateSubscriptionDetail{}, false, err
	}

	if idempotencyKey != "" {
		if detail, replayed, err := s.lookupCreateSubscriptionReplay(ctx, merchantID, req, idempotencyKey); err == nil {
			return detail, replayed, nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return CreateSubscriptionDetail{}, false, err
		}
	}

	errIdemRace := errors.New("subscription idempotency race")
	now := s.nowUTC()
	var subRow walletdb.Subscription
	var planRow walletdb.SubscriptionPlan
	var cycleRow walletdb.BillingCycle
	var jobRow walletdb.BillingJob
	var invRow *walletdb.Invoice
	var hasInitialJob bool

	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		var err error
		planRow, err = q.GetSubscriptionPlanByID(ctx, req.PlanID)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && planRow.MerchantID != merchantID) {
			return ErrPlanNotFound
		}
		if err != nil {
			return err
		}
		if planRow.Status != string(PlanActive) || planRow.ActivePriceVersionID == nil {
			return ErrPlanInactive
		}
		priceRow, err := q.GetSubscriptionPriceByID(ctx, *planRow.ActivePriceVersionID)
		if err != nil {
			return ErrPlanInactive
		}
		if _, err := s.validateAuthorizationForRecurring(ctx, q, req.AuthorizationID, merchantID, req.CustomerID, priceRow.Currency, now); err != nil {
			return err
		}

		// Resolve retry policy (explicit -> merchant active -> platform default).
		var retryPolID *uuid.UUID
		var maxAttempts int32 = 4
		if req.RetryPolicyID != nil && *req.RetryPolicyID != uuid.Nil {
			rp, rErr := q.GetRetryPolicyByID(ctx, *req.RetryPolicyID)
			if rErr != nil {
				return fmt.Errorf("invalid retry_policy_id: %w", apperr.ErrNotFound)
			}
			if rp.MerchantID != nil && *rp.MerchantID != merchantID {
				return ErrForbiddenTenant
			}
			retryPolID = &rp.ID
			maxAttempts = 1 + rp.MaxRetries
		} else if rp, rErr := q.GetActiveRetryPolicy(ctx, &merchantID); rErr == nil {
			retryPolID = &rp.ID
			maxAttempts = 1 + rp.MaxRetries
		}

		settings := parsePlanSettings(planRow.BillingSettings)
		catchup := string(s.catchupPolicy)
		if req.CatchupPolicy != "" {
			catchup = req.CatchupPolicy
		} else if settings.CatchupPolicy != "" {
			catchup = settings.CatchupPolicy
		}
		proration := string(ProrationNextCycle)
		if req.ProrationPolicy != "" {
			proration = req.ProrationPolicy
		} else if settings.ProrationPolicy != "" {
			proration = settings.ProrationPolicy
		}

		anchorDay, anchorTS, pStart, pEnd, tStart, tEnd, nextBilling := InitialPeriod(
			now, BillingInterval(priceRow.BillingInterval), int(priceRow.IntervalCount), int(priceRow.TrialDays),
		)

		initStatus := StatusIncomplete
		var nextBillPtr *time.Time
		if priceRow.TrialDays > 0 {
			initStatus = StatusTrialing
			nextBillPtr = &nextBilling
		}

		subRow, err = q.CreateSubscription(ctx, walletdb.CreateSubscriptionParams{
			MerchantID:             merchantID,
			MerchantWalletID:       planRow.MerchantWalletID,
			CustomerID:             req.CustomerID,
			CustomerEmail:          strings.TrimSpace(req.CustomerEmail),
			CustomerName:           strings.TrimSpace(req.CustomerName),
			PlanID:                 planRow.ID,
			PriceVersionID:         priceRow.ID,
			Status:                 string(initStatus),
			Currency:               priceRow.Currency,
			AmountMinor:            priceRow.AmountMinor,
			BillingInterval:        priceRow.BillingInterval,
			IntervalCount:          priceRow.IntervalCount,
			BillingAnchorDay:       int32(anchorDay),
			BillingAnchor:          anchorTS,
			CurrentPeriodStart:     pStart,
			CurrentPeriodEnd:       pEnd,
			NextBillingAt:          pgTimePtr(nextBillPtr),
			TrialStart:             pgTimePtr(tStart),
			TrialEnd:               pgTimePtr(tEnd),
			CancelAtPeriodEnd:      false,
			DefaultAuthorizationID: req.AuthorizationID,
			RetryPolicyID:          retryPolID,
			CatchupPolicy:          catchup,
			ProrationPolicy:        proration,
			IdempotencyKey:         idempotencyKey,
		})
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "23505" {
				if strings.Contains(pgErr.ConstraintName, "idem") {
					return errIdemRace
				}
				if strings.Contains(pgErr.ConstraintName, "customer_plan") {
					return ErrDuplicateActiveSub
				}
			}
			return err
		}

		if err := recordSubEventTx(ctx, q, subRow, "subscription.created", "", subRow.Status, "merchant", merchantID.String(), "subscription created", map[string]any{
			"plan_id":          subRow.PlanID,
			"price_version_id": subRow.PriceVersionID,
			"amount_minor":     subRow.AmountMinor,
			"currency":         subRow.Currency,
			"trial_days":       priceRow.TrialDays,
		}, ""); err != nil {
			return err
		}
		if err := enqueueOutboxTx(ctx, q, walletevents.SubscriptionCreated, subRow.ID, walletevents.SubscriptionEvent{
			SubscriptionID: subRow.ID,
			MerchantID:     subRow.MerchantID,
			CustomerID:     subRow.CustomerID,
			PlanID:         subRow.PlanID,
			Status:         subRow.Status,
			AmountMinor:    subRow.AmountMinor,
			Currency:       subRow.Currency,
		}); err != nil {
			return err
		}

		if priceRow.TrialDays > 0 {
			_ = enqueueOutboxTx(ctx, q, walletevents.SubscriptionTrialStart, subRow.ID, walletevents.SubscriptionEvent{
				SubscriptionID:   subRow.ID,
				MerchantID:       subRow.MerchantID,
				CustomerID:       subRow.CustomerID,
				PlanID:           subRow.PlanID,
				Status:           subRow.Status,
				CurrentPeriodEnd: &pEnd,
			})
			metricSubscriptionsCreated.WithLabelValues(subRow.BillingInterval, subRow.Currency, "true").Inc()
			return nil
		}

		// Non-trial subscription: create canonical initial cycle, invoice, and durable job atomically.
		cycleKey, idemKey := CycleIdentity(subRow.ID.String(), pStart, pEnd, BillingInitial)
		cycleRow, err = q.CreateBillingCycleIdempotent(ctx, walletdb.CreateBillingCycleIdempotentParams{
			SubscriptionID: subRow.ID,
			MerchantID:     subRow.MerchantID,
			CustomerID:     subRow.CustomerID,
			CycleKey:       cycleKey,
			PeriodStart:    pStart,
			PeriodEnd:      pEnd,
			BillingType:    string(BillingInitial),
			ScheduledAt:    now,
			Status:         string(CyclePending),
			MaxAttempts:    maxAttempts,
			IdempotencyKey: idemKey,
		})
		if err != nil {
			return err
		}
		createdInv, err := s.CreateOrReuseInvoiceTx(ctx, q, subRow, planRow, cycleRow, subRow.AmountMinor, "subscription", fmt.Sprintf("%s (%s)", planRow.Name, subRow.BillingInterval))
		if err != nil {
			return err
		}
		invRow = &createdInv
		iid := createdInv.ID
		cycleRow, err = q.UpdateBillingCycleReferences(ctx, walletdb.UpdateBillingCycleReferencesParams{
			Status:       string(CycleInvoiced),
			InvoiceID:    &iid,
			AttemptCount: 0,
			ID:           cycleRow.ID,
		})
		if err != nil {
			return err
		}
		jobRow, err = q.CreateBillingJobIdempotent(ctx, walletdb.CreateBillingJobIdempotentParams{
			BillingCycleID: cycleRow.ID,
			SubscriptionID: subRow.ID,
			MerchantID:     subRow.MerchantID,
			Status:         "QUEUED",
			AvailableAt:    now,
		})
		if err != nil {
			return err
		}
		hasInitialJob = true
		metricSubscriptionsCreated.WithLabelValues(subRow.BillingInterval, subRow.Currency, "false").Inc()
		metricBillingCyclesTotal.WithLabelValues(string(BillingInitial), "created").Inc()
		return nil
	})
	if err != nil {
		if idempotencyKey != "" && (errors.Is(err, errIdemRace) || errors.Is(err, ErrDuplicateActiveSub)) {
			if detail, replayed, lookErr := s.lookupCreateSubscriptionReplay(ctx, merchantID, req, idempotencyKey); lookErr == nil {
				return detail, replayed, nil
			} else if !errors.Is(lookErr, pgx.ErrNoRows) {
				return CreateSubscriptionDetail{}, false, lookErr
			}
		}
		return CreateSubscriptionDetail{}, false, err
	}

	detail := CreateSubscriptionDetail{Subscription: toSubscription(subRow)}
	if invRow != nil {
		invCopy := toInvoice(*invRow)
		detail.Invoice = &invCopy
	}
	if hasInitialJob {
		cyCopy := toBillingCycle(cycleRow)
		detail.Cycle = &cyCopy
		if !req.SkipInitialPay && s.checkout != nil {
			// Claim & execute initial cycle synchronously through durable fenced worker flow.
			claimed, cErr := s.claimSpecificJob(ctx, jobRow.ID, "inline-create", now)
			if cErr == nil {
				resPayment, rErr := s.executeClaimedJob(ctx, claimed, req.Scenario, req.ProviderScens, req.Region)
				if rErr == nil && resPayment != nil {
					detail.Payment = resPayment
				}
			}
			// Reload latest state cleanly after initial collection attempt.
			if refreshedSub, gErr := s.q().GetSubscriptionByID(ctx, subRow.ID); gErr == nil {
				detail.Subscription = toSubscription(refreshedSub)
			}
			if refreshedInv, gErr := s.q().GetInvoiceByBillingCycle(ctx, cycleRow.ID); gErr == nil {
				invVal := toInvoice(refreshedInv)
				detail.Invoice = &invVal
			}
			if refreshedCyc, gErr := s.q().GetBillingCycleByID(ctx, cycleRow.ID); gErr == nil {
				cycVal := toBillingCycle(refreshedCyc)
				detail.Cycle = &cycVal
			}
		}
	}
	return detail, false, nil
}

func (s *Service) lookupCreateSubscriptionReplay(
	ctx context.Context,
	merchantID uuid.UUID,
	req CreateSubscriptionInput,
	idempotencyKey string,
) (CreateSubscriptionDetail, bool, error) {
	if idempotencyKey == "" {
		return CreateSubscriptionDetail{}, false, pgx.ErrNoRows
	}
	existing, err := s.q().GetSubscriptionByIdemKey(ctx, walletdb.GetSubscriptionByIdemKeyParams{
		MerchantID:     merchantID,
		IdempotencyKey: idempotencyKey,
	})
	if err != nil {
		return CreateSubscriptionDetail{}, false, err
	}
	if existing.PlanID != req.PlanID || existing.CustomerID != req.CustomerID {
		return CreateSubscriptionDetail{}, false, idempotency.ErrKeyReused
	}
	var invPtr *Invoice
	if rows, _, _ := s.ListInvoices(ctx, merchantID, false, InvoicesFilter{SubscriptionID: &existing.ID, Limit: 1}); len(rows) > 0 {
		invPtr = &rows[0]
	}
	return CreateSubscriptionDetail{Subscription: toSubscription(existing), Invoice: invPtr}, true, nil
}

// GetSubscription retrieves a subscription owned by merchant or customer (or ops role).
func (s *Service) GetSubscription(ctx context.Context, callerID uuid.UUID, isOps bool, subID uuid.UUID) (Subscription, error) {
	row, err := s.q().GetSubscriptionByID(ctx, subID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Subscription{}, ErrSubscriptionNotFound
	}
	if err != nil {
		return Subscription{}, err
	}
	if !isOps && row.MerchantID != callerID && row.CustomerID != callerID {
		return Subscription{}, ErrSubscriptionNotFound
	}
	return toSubscription(row), nil
}

// SubscriptionsFilter queries subscriptions with strict caller scoping.
type SubscriptionsFilter struct {
	PlanID     *uuid.UUID
	CustomerID *uuid.UUID
	Status     string
	Cursor     string
	Limit      int
	AsCustomer bool
}

// ListSubscriptions returns cursor-paginated subscriptions visible to callerID.
func (s *Service) ListSubscriptions(ctx context.Context, callerID uuid.UUID, isOps bool, f SubscriptionsFilter) ([]Subscription, string, error) {
	limit := f.Limit
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	hasCur, cTime, cID, err := decodeCursor(f.Cursor)
	if err != nil {
		var v apperr.ValidationError
		v.Add("cursor", "invalid cursor")
		return nil, "", v.Err()
	}

	var merchID, custID, planID uuid.UUID
	var hasMerch, hasCust, hasPlan bool
	if !isOps {
		if f.AsCustomer {
			hasCust = true
			custID = callerID
		} else {
			hasMerch = true
			merchID = callerID
			if f.CustomerID != nil && *f.CustomerID != uuid.Nil {
				hasCust = true
				custID = *f.CustomerID
			}
		}
	} else if f.CustomerID != nil && *f.CustomerID != uuid.Nil {
		hasCust = true
		custID = *f.CustomerID
	}
	if f.PlanID != nil && *f.PlanID != uuid.Nil {
		hasPlan = true
		planID = *f.PlanID
	}

	rows, err := s.reportsQ().ListSubscriptions(ctx, walletdb.ListSubscriptionsParams{
		HasMerchant:     hasMerch,
		MerchantID:      merchID,
		HasCustomer:     hasCust,
		CustomerID:      custID,
		HasPlan:         hasPlan,
		PlanID:          planID,
		Status:          strings.ToUpper(strings.TrimSpace(f.Status)),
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
	out := make([]Subscription, len(rows))
	for i, r := range rows {
		out[i] = toSubscription(r)
	}
	return out, next, nil
}

// ListSubscriptionEvents returns the immutable lifecycle audit trail for an authorized subscription.
func (s *Service) ListSubscriptionEvents(ctx context.Context, callerID uuid.UUID, isOps bool, subID uuid.UUID) ([]SubscriptionEvent, error) {
	if _, err := s.GetSubscription(ctx, callerID, isOps, subID); err != nil {
		return nil, err
	}
	rows, err := s.q().ListSubscriptionEvents(ctx, subID)
	if err != nil {
		return nil, err
	}
	out := make([]SubscriptionEvent, len(rows))
	for i, r := range rows {
		out[i] = toSubscriptionEvent(r)
	}
	return out, nil
}

// CancelSubscription cancels a subscription either immediately or cleanly at current period end.
func (s *Service) CancelSubscription(ctx context.Context, callerID uuid.UUID, isOps bool, subID uuid.UUID, immediate bool, reason string) (Subscription, error) {
	now := s.nowUTC()
	var (
		updated walletdb.Subscription
		gated   *approval.ApprovalRequiredError
	)
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		sub, err := q.LockSubscriptionByID(ctx, subID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSubscriptionNotFound
		}
		if err != nil {
			return err
		}
		if !isOps && sub.MerchantID != callerID && sub.CustomerID != callerID {
			return ErrSubscriptionNotFound
		}
		if SubscriptionStatus(sub.Status).Final() {
			updated = sub
			return nil
		}
		if s.approvals != nil && !approval.IsApprovalBypassed(ctx) {
			idKey := approval.IdempotencyKeyFromContext(ctx, fmt.Sprintf("sub-cancel:%s:%v", sub.ID, immediate))
			ar, gErr := s.approvals.CheckOrGateTx(ctx, tx, q, approval.CheckGateInput{
				MerchantID:    sub.MerchantID,
				ActorID:       callerID,
				OperationType: approval.OpSubscriptionCancel,
				TargetType:    "subscription",
				TargetID:      sub.ID,
				AmountMinor:   sub.AmountMinor,
				Currency:      sub.Currency,
				CanonicalParams: map[string]any{
					"subscription_id": sub.ID.String(),
					"immediate":       immediate,
					"reason":          strings.TrimSpace(reason),
				},
				IdempotencyKey: idKey,
				Reason:         strings.TrimSpace(reason),
			})
			if gErr != nil {
				return gErr
			}
			if ar != nil {
				gated = ar
				return nil
			}
		}

		actorType := "merchant"
		if sub.CustomerID == callerID && sub.MerchantID != callerID {
			actorType = "customer"
		} else if isOps && sub.MerchantID != callerID {
			actorType = "admin"
		}

		cleanReason := strings.TrimSpace(reason)
		if cleanReason == "" {
			cleanReason = "cancelled by " + actorType
		}

		if immediate {
			if !SubscriptionStatus(sub.Status).CanBecome(StatusCancelled) {
				return ErrInvalidTransition
			}
			prevStatus := sub.Status
			updated, err = q.UpdateSubscriptionBillingState(ctx, walletdb.UpdateSubscriptionBillingStateParams{
				Status:                   string(StatusCancelled),
				PlanID:                   sub.PlanID,
				PriceVersionID:           sub.PriceVersionID,
				AmountMinor:              sub.AmountMinor,
				BillingInterval:          sub.BillingInterval,
				IntervalCount:            sub.IntervalCount,
				CurrentPeriodStart:       sub.CurrentPeriodStart,
				CurrentPeriodEnd:         sub.CurrentPeriodEnd,
				NextBillingAt:            pgtype.Timestamptz{},
				CancelAtPeriodEnd:        false,
				CancelledAt:              pgTime(now),
				CancellationReason:       cleanReason,
				PausedAt:                 sub.PausedAt,
				PauseReason:              sub.PauseReason,
				DefaultAuthorizationID:   sub.DefaultAuthorizationID,
				PendingPlanID:            nil,
				PendingPriceVersionID:    nil,
				PendingChangeEffectiveAt: pgtype.Timestamptz{},
				ID:                       sub.ID,
			})
			if err != nil {
				return err
			}
			_, _ = q.CancelOpenJobsForSubscription(ctx, sub.ID)
			metricSubscriptionTransitions.WithLabelValues(prevStatus, string(StatusCancelled)).Inc()
			_ = recordSubEventTx(ctx, q, updated, "subscription.cancelled", prevStatus, string(StatusCancelled), actorType, callerID.String(), cleanReason, map[string]any{"immediate": true}, "")
			_ = enqueueOutboxTx(ctx, q, walletevents.SubscriptionCancelled, updated.ID, walletevents.SubscriptionEvent{
				SubscriptionID: updated.ID,
				MerchantID:     updated.MerchantID,
				CustomerID:     updated.CustomerID,
				PlanID:         updated.PlanID,
				Status:         updated.Status,
			})
			if isOps {
				_ = audit.Record(ctx, tx, audit.Event{Actor: callerID.String(), Action: "subscription.cancel_immediate", Target: sub.ID.String(), Details: map[string]any{"reason": cleanReason}})
			}
			return nil
		}

		// Cancel at period end: entitlement remains valid until CurrentPeriodEnd, no future renewal charge.
		updated, err = q.UpdateSubscriptionBillingState(ctx, walletdb.UpdateSubscriptionBillingStateParams{
			Status:                   sub.Status,
			PlanID:                   sub.PlanID,
			PriceVersionID:           sub.PriceVersionID,
			AmountMinor:              sub.AmountMinor,
			BillingInterval:          sub.BillingInterval,
			IntervalCount:            sub.IntervalCount,
			CurrentPeriodStart:       sub.CurrentPeriodStart,
			CurrentPeriodEnd:         sub.CurrentPeriodEnd,
			NextBillingAt:            pgTime(sub.CurrentPeriodEnd),
			CancelAtPeriodEnd:        true,
			CancelledAt:              pgTime(now),
			CancellationReason:       cleanReason,
			PausedAt:                 sub.PausedAt,
			PauseReason:              sub.PauseReason,
			DefaultAuthorizationID:   sub.DefaultAuthorizationID,
			PendingPlanID:            nil,
			PendingPriceVersionID:    nil,
			PendingChangeEffectiveAt: pgtype.Timestamptz{},
			ID:                       sub.ID,
		})
		if err != nil {
			return err
		}
		return recordSubEventTx(ctx, q, updated, "subscription.cancel_scheduled", sub.Status, updated.Status, actorType, callerID.String(), cleanReason, map[string]any{
			"cancel_at": sub.CurrentPeriodEnd,
		}, "")
	})
	if err != nil {
		return Subscription{}, err
	}
	if gated != nil {
		return Subscription{}, gated
	}
	return toSubscription(updated), nil
}

// PauseSubscription pauses active or trial subscription billing cleanly.
func (s *Service) PauseSubscription(ctx context.Context, callerID uuid.UUID, isOps bool, subID uuid.UUID, reason string) (Subscription, error) {
	now := s.nowUTC()
	var updated walletdb.Subscription
	err := s.store.InTx(ctx, func(q *walletdb.Queries) error {
		sub, err := q.LockSubscriptionByID(ctx, subID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSubscriptionNotFound
		}
		if err != nil {
			return err
		}
		if !isOps && sub.MerchantID != callerID && sub.CustomerID != callerID {
			return ErrSubscriptionNotFound
		}
		if sub.Status == string(StatusPaused) {
			updated = sub
			return nil
		}
		if !SubscriptionStatus(sub.Status).CanBecome(StatusPaused) {
			return ErrInvalidTransition
		}
		prevStatus := sub.Status
		updated, err = q.UpdateSubscriptionBillingState(ctx, walletdb.UpdateSubscriptionBillingStateParams{
			Status:                   string(StatusPaused),
			PlanID:                   sub.PlanID,
			PriceVersionID:           sub.PriceVersionID,
			AmountMinor:              sub.AmountMinor,
			BillingInterval:          sub.BillingInterval,
			IntervalCount:            sub.IntervalCount,
			CurrentPeriodStart:       sub.CurrentPeriodStart,
			CurrentPeriodEnd:         sub.CurrentPeriodEnd,
			NextBillingAt:            pgtype.Timestamptz{},
			CancelAtPeriodEnd:        sub.CancelAtPeriodEnd,
			CancelledAt:              sub.CancelledAt,
			CancellationReason:       sub.CancellationReason,
			PausedAt:                 pgTime(now),
			PauseReason:              strings.TrimSpace(reason),
			DefaultAuthorizationID:   sub.DefaultAuthorizationID,
			PendingPlanID:            sub.PendingPlanID,
			PendingPriceVersionID:    sub.PendingPriceVersionID,
			PendingChangeEffectiveAt: sub.PendingChangeEffectiveAt,
			ID:                       sub.ID,
		})
		if err != nil {
			return err
		}
		_, _ = q.CancelOpenJobsForSubscription(ctx, sub.ID)
		metricSubscriptionTransitions.WithLabelValues(prevStatus, string(StatusPaused)).Inc()
		_ = recordSubEventTx(ctx, q, updated, "subscription.paused", prevStatus, string(StatusPaused), "merchant", callerID.String(), reason, nil, "")
		return enqueueOutboxTx(ctx, q, walletevents.SubscriptionPaused, updated.ID, walletevents.SubscriptionEvent{
			SubscriptionID: updated.ID,
			MerchantID:     updated.MerchantID,
			CustomerID:     updated.CustomerID,
			PlanID:         updated.PlanID,
			Status:         updated.Status,
		})
	})
	if err != nil {
		return Subscription{}, err
	}
	return toSubscription(updated), nil
}

// ResumeSubscription resumes a PAUSED subscription, realigning billing periods deterministically.
func (s *Service) ResumeSubscription(ctx context.Context, callerID uuid.UUID, isOps bool, subID uuid.UUID) (Subscription, error) {
	now := s.nowUTC()
	var updated walletdb.Subscription
	err := s.store.InTx(ctx, func(q *walletdb.Queries) error {
		sub, err := q.LockSubscriptionByID(ctx, subID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSubscriptionNotFound
		}
		if err != nil {
			return err
		}
		if !isOps && sub.MerchantID != callerID && sub.CustomerID != callerID {
			return ErrSubscriptionNotFound
		}
		if sub.Status != string(StatusPaused) {
			return ErrInvalidTransition
		}
		if _, err := s.validateAuthorizationForRecurring(ctx, q, sub.DefaultAuthorizationID, sub.MerchantID, sub.CustomerID, sub.Currency, now); err != nil {
			return err
		}
		newStart := now
		newEnd := NextPeriodEnd(sub.BillingAnchor, int(sub.BillingAnchorDay), newStart, BillingInterval(sub.BillingInterval), int(sub.IntervalCount))
		if !newEnd.After(newStart) {
			newEnd = PeriodAt(newStart, newStart.Day(), BillingInterval(sub.BillingInterval), int(sub.IntervalCount), 1)
		}
		updated, err = q.UpdateSubscriptionBillingState(ctx, walletdb.UpdateSubscriptionBillingStateParams{
			Status:                   string(StatusActive),
			PlanID:                   sub.PlanID,
			PriceVersionID:           sub.PriceVersionID,
			AmountMinor:              sub.AmountMinor,
			BillingInterval:          sub.BillingInterval,
			IntervalCount:            sub.IntervalCount,
			CurrentPeriodStart:       newStart,
			CurrentPeriodEnd:         newEnd,
			NextBillingAt:            pgTime(newEnd),
			CancelAtPeriodEnd:        false,
			CancelledAt:              pgtype.Timestamptz{},
			CancellationReason:       "",
			PausedAt:                 pgtype.Timestamptz{},
			PauseReason:              "",
			DefaultAuthorizationID:   sub.DefaultAuthorizationID,
			PendingPlanID:            sub.PendingPlanID,
			PendingPriceVersionID:    sub.PendingPriceVersionID,
			PendingChangeEffectiveAt: sub.PendingChangeEffectiveAt,
			ID:                       sub.ID,
		})
		if err != nil {
			return err
		}
		metricSubscriptionTransitions.WithLabelValues(string(StatusPaused), string(StatusActive)).Inc()
		_ = recordSubEventTx(ctx, q, updated, "subscription.resumed", string(StatusPaused), string(StatusActive), "merchant", callerID.String(), "subscription resumed", map[string]any{
			"new_period_start": newStart,
			"new_period_end":   newEnd,
		}, "")
		return enqueueOutboxTx(ctx, q, walletevents.SubscriptionResumed, updated.ID, walletevents.SubscriptionEvent{
			SubscriptionID:   updated.ID,
			MerchantID:       updated.MerchantID,
			CustomerID:       updated.CustomerID,
			PlanID:           updated.PlanID,
			Status:           updated.Status,
			CurrentPeriodEnd: &newEnd,
		})
	})
	if err != nil {
		return Subscription{}, err
	}
	return toSubscription(updated), nil
}

// ChangePlanInput defines upgrade/downgrade settings for an active or trialing subscription.
type ChangePlanInput struct {
	NewPlanID       uuid.UUID         `json:"new_plan_id"`
	ProrationPolicy string            `json:"proration_policy,omitempty"` // none | next_cycle | immediate
	Scenario        string            `json:"scenario,omitempty"`
	ProviderScens   map[string]string `json:"provider_scenarios,omitempty"`
}

// ChangePlanResult summarizes plan change outcome, scheduled boundary or immediate proration invoice.
type ChangePlanResult struct {
	Subscription Subscription      `json:"subscription"`
	EffectiveAt  time.Time         `json:"effective_at"`
	Immediate    bool              `json:"immediate"`
	Proration    *ProrationResult  `json:"proration,omitempty"`
	Invoice      *Invoice          `json:"invoice,omitempty"`
	Payment      *checkout.Payment `json:"payment,omitempty"`
}

// ChangePlan performs an explicit upgrade or downgrade according to proration/effective-date rules,
// never mutating previously issued invoices.
func (s *Service) ChangePlan(ctx context.Context, callerID uuid.UUID, isOps bool, subID uuid.UUID, req ChangePlanInput) (ChangePlanResult, error) {
	if req.NewPlanID == uuid.Nil {
		var v apperr.ValidationError
		v.Add("new_plan_id", "is required")
		return ChangePlanResult{}, v.Err()
	}
	if req.ProrationPolicy != "" && !ProrationPolicy(req.ProrationPolicy).Valid() {
		var v apperr.ValidationError
		v.Add("proration_policy", "must be none, next_cycle, or immediate")
		return ChangePlanResult{}, v.Err()
	}

	now := s.nowUTC()
	var (
		updated          walletdb.Subscription
		newPlan          walletdb.SubscriptionPlan
		prorationRes     *ProrationResult
		adjInv           *walletdb.Invoice
		adjJob           *walletdb.BillingJob
		immediateApplied bool
		gated            *approval.ApprovalRequiredError
	)

	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		sub, err := q.LockSubscriptionByID(ctx, subID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSubscriptionNotFound
		}
		if err != nil {
			return err
		}
		if !isOps && sub.MerchantID != callerID && sub.CustomerID != callerID {
			return ErrSubscriptionNotFound
		}
		if SubscriptionStatus(sub.Status).Final() || sub.Status == string(StatusPaused) || sub.Status == string(StatusUnpaid) {
			return ErrInvalidTransition
		}
		if sub.PlanID == req.NewPlanID {
			updated = sub
			return nil
		}

		newPlan, err = q.GetSubscriptionPlanByID(ctx, req.NewPlanID)
		if errors.Is(err, pgx.ErrNoRows) || newPlan.MerchantID != sub.MerchantID {
			return ErrPlanNotFound
		}
		if err != nil {
			return err
		}
		if newPlan.Status != string(PlanActive) || newPlan.ActivePriceVersionID == nil {
			return ErrPlanInactive
		}
		if newPlan.Currency != sub.Currency {
			return wallet.ErrCurrencyMismatch
		}
		newPrice, err := q.GetSubscriptionPriceByID(ctx, *newPlan.ActivePriceVersionID)
		if err != nil {
			return ErrPlanInactive
		}

		if s.approvals != nil && !approval.IsApprovalBypassed(ctx) {
			idKey := approval.IdempotencyKeyFromContext(ctx, fmt.Sprintf("sub-plan:%s:%s", sub.ID, newPlan.ID))
			ar, gErr := s.approvals.CheckOrGateTx(ctx, tx, q, approval.CheckGateInput{
				MerchantID:      sub.MerchantID,
				ActorID:         callerID,
				OperationType:   approval.OpSubscriptionPlanChange,
				TargetType:      "subscription",
				TargetID:        sub.ID,
				AmountMinor:     newPrice.AmountMinor,
				Currency:        sub.Currency,
				CanonicalParams: req,
				IdempotencyKey:  idKey,
				Reason:          "subscription plan change to " + newPlan.Name,
			})
			if gErr != nil {
				return gErr
			}
			if ar != nil {
				gated = ar
				return nil
			}
		}

		policy := ProrationPolicy(sub.ProrationPolicy)
		if req.ProrationPolicy != "" {
			policy = ProrationPolicy(req.ProrationPolicy)
		}
		// Never apply immediate proration if policy requires next_cycle or none.
		if policy != ProrationImmediate || sub.Status == string(StatusTrialing) {
			eff := sub.CurrentPeriodEnd
			updated, err = q.UpdateSubscriptionBillingState(ctx, walletdb.UpdateSubscriptionBillingStateParams{
				Status:                   sub.Status,
				PlanID:                   sub.PlanID,
				PriceVersionID:           sub.PriceVersionID,
				AmountMinor:              sub.AmountMinor,
				BillingInterval:          sub.BillingInterval,
				IntervalCount:            sub.IntervalCount,
				CurrentPeriodStart:       sub.CurrentPeriodStart,
				CurrentPeriodEnd:         sub.CurrentPeriodEnd,
				NextBillingAt:            sub.NextBillingAt,
				CancelAtPeriodEnd:        sub.CancelAtPeriodEnd,
				CancelledAt:              sub.CancelledAt,
				CancellationReason:       sub.CancellationReason,
				PausedAt:                 sub.PausedAt,
				PauseReason:              sub.PauseReason,
				DefaultAuthorizationID:   sub.DefaultAuthorizationID,
				PendingPlanID:            &newPlan.ID,
				PendingPriceVersionID:    &newPrice.ID,
				PendingChangeEffectiveAt: pgTime(eff),
				ID:                       sub.ID,
			})
			if err != nil {
				return err
			}
			_ = recordSubEventTx(ctx, q, updated, "subscription.plan_change_scheduled", sub.Status, sub.Status, "merchant", callerID.String(), "scheduled plan change at period end", map[string]any{
				"old_plan_id":      sub.PlanID,
				"new_plan_id":      newPlan.ID,
				"new_amount_minor": newPrice.AmountMinor,
				"effective_at":     eff,
				"policy":           string(policy),
			}, "")
			return nil
		}

		// Immediate proration policy: preserve current period boundary & compute minor-unit adjustment.
		prRes, pErr := CalculateProration(ProrationInput{
			PeriodStart:    sub.CurrentPeriodStart,
			PeriodEnd:      sub.CurrentPeriodEnd,
			ChangeAt:       now,
			OldAmountMinor: sub.AmountMinor,
			NewAmountMinor: newPrice.AmountMinor,
			Currency:       sub.Currency,
		})
		if pErr != nil {
			return pErr
		}
		prorationRes = &prRes
		immediateApplied = true

		updated, err = q.UpdateSubscriptionBillingState(ctx, walletdb.UpdateSubscriptionBillingStateParams{
			Status:                   sub.Status,
			PlanID:                   newPlan.ID,
			PriceVersionID:           newPrice.ID,
			AmountMinor:              newPrice.AmountMinor,
			BillingInterval:          newPrice.BillingInterval,
			IntervalCount:            newPrice.IntervalCount,
			CurrentPeriodStart:       sub.CurrentPeriodStart,
			CurrentPeriodEnd:         sub.CurrentPeriodEnd,
			NextBillingAt:            sub.NextBillingAt,
			CancelAtPeriodEnd:        sub.CancelAtPeriodEnd,
			CancelledAt:              sub.CancelledAt,
			CancellationReason:       sub.CancellationReason,
			PausedAt:                 sub.PausedAt,
			PauseReason:              sub.PauseReason,
			DefaultAuthorizationID:   sub.DefaultAuthorizationID,
			PendingPlanID:            nil,
			PendingPriceVersionID:    nil,
			PendingChangeEffectiveAt: pgtype.Timestamptz{},
			ID:                       sub.ID,
		})
		if err != nil {
			return err
		}

		_ = recordSubEventTx(ctx, q, updated, "subscription.plan_changed", sub.Status, updated.Status, "merchant", callerID.String(), "immediate plan change applied", map[string]any{
			"old_plan_id":     sub.PlanID,
			"new_plan_id":     newPlan.ID,
			"proration":       prRes,
			"new_price_minor": newPrice.AmountMinor,
		}, "")
		_ = enqueueOutboxTx(ctx, q, walletevents.SubscriptionPlanChanged, updated.ID, walletevents.SubscriptionEvent{
			SubscriptionID: updated.ID,
			MerchantID:     updated.MerchantID,
			CustomerID:     updated.CustomerID,
			PlanID:         updated.PlanID,
			Status:         updated.Status,
			AmountMinor:    updated.AmountMinor,
			Currency:       updated.Currency,
		})

		if prRes.NetAmountMinor > 0 {
			adjStart := now
			adjEnd := sub.CurrentPeriodEnd
			cKey, iKey := CycleIdentity(sub.ID.String(), adjStart, adjEnd, BillingProrationAdjustment)
			cyc, cErr := q.CreateBillingCycleIdempotent(ctx, walletdb.CreateBillingCycleIdempotentParams{
				SubscriptionID: sub.ID,
				MerchantID:     sub.MerchantID,
				CustomerID:     sub.CustomerID,
				CycleKey:       cKey,
				PeriodStart:    adjStart,
				PeriodEnd:      adjEnd,
				BillingType:    string(BillingProrationAdjustment),
				ScheduledAt:    now,
				Status:         string(CyclePending),
				MaxAttempts:    4,
				IdempotencyKey: iKey,
			})
			if cErr != nil {
				return cErr
			}
			inv, iErr := s.CreateOrReuseInvoiceTx(ctx, q, updated, newPlan, cyc, prRes.NetAmountMinor, "proration_charge", fmt.Sprintf("Prorated upgrade to %s", newPlan.Name))
			if iErr != nil {
				return iErr
			}
			adjInv = &inv
			iid := inv.ID
			_, err = q.UpdateBillingCycleReferences(ctx, walletdb.UpdateBillingCycleReferencesParams{
				Status:    string(CycleInvoiced),
				InvoiceID: &iid,
				ID:        cyc.ID,
			})
			if err != nil {
				return err
			}
			job, jErr := q.CreateBillingJobIdempotent(ctx, walletdb.CreateBillingJobIdempotentParams{
				BillingCycleID: cyc.ID,
				SubscriptionID: sub.ID,
				MerchantID:     sub.MerchantID,
				Status:         "QUEUED",
				AvailableAt:    now,
			})
			if jErr != nil {
				return jErr
			}
			adjJob = &job
		}
		return nil
	})
	if err != nil {
		return ChangePlanResult{}, err
	}
	if gated != nil {
		return ChangePlanResult{}, gated
	}

	eff := updated.CurrentPeriodEnd
	if immediateApplied {
		eff = now
	}
	res := ChangePlanResult{
		Subscription: toSubscription(updated),
		EffectiveAt:  eff,
		Immediate:    immediateApplied,
		Proration:    prorationRes,
	}
	if adjInv != nil {
		invCopy := toInvoice(*adjInv)
		res.Invoice = &invCopy
	}
	if adjJob != nil && s.checkout != nil {
		if claimed, cErr := s.claimSpecificJob(ctx, adjJob.ID, "inline-upgrade", now); cErr == nil {
			if p, pErr := s.executeClaimedJob(ctx, claimed, req.Scenario, req.ProviderScens, ""); pErr == nil && p != nil {
				res.Payment = p
			}
		}
		if refreshedInv, gErr := s.q().GetInvoiceByID(ctx, adjInv.ID); gErr == nil {
			invCopy := toInvoice(refreshedInv)
			res.Invoice = &invCopy
		}
	}
	return res, nil
}

// CreateRetryPolicy creates a configurable dunning retry policy for merchant or platform.
func (s *Service) CreateRetryPolicy(ctx context.Context, actorID uuid.UUID, isAdmin bool, merchantID *uuid.UUID, name string, offsets []int32, maxRetries, graceDays int32, finalAction string) (RetryPolicy, error) {
	scope := "merchant"
	if merchantID == nil {
		if !isAdmin {
			return RetryPolicy{}, apperr.ErrForbidden
		}
		scope = "platform_default"
	} else if !isAdmin && *merchantID != actorID {
		return RetryPolicy{}, ErrForbiddenTenant
	}
	var v apperr.ValidationError
	if strings.TrimSpace(name) == "" {
		v.Add("name", "is required")
	}
	if maxRetries < 0 || maxRetries > 10 {
		v.Add("max_retries", "must be 0..10")
	}
	if len(offsets) > 10 || slices.ContainsFunc(offsets, func(d int32) bool { return d <= 0 }) {
		v.Add("retry_offsets_seconds", "must contain up to 10 positive durations")
	}
	if finalAction == "" {
		finalAction = "mark_unpaid"
	}
	if finalAction != "mark_unpaid" && finalAction != "cancel" && finalAction != "expire" {
		v.Add("final_action", "must be mark_unpaid, cancel, or expire")
	}
	if err := v.Err(); err != nil {
		return RetryPolicy{}, err
	}

	var saved walletdb.RetryPolicy
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		if merchantID != nil {
			_, _ = tx.Exec(ctx, `UPDATE retry_policies SET active = false WHERE scope = 'merchant' AND merchant_id = $1 AND active = true`, *merchantID)
		} else {
			_, _ = tx.Exec(ctx, `UPDATE retry_policies SET active = false WHERE scope = 'platform_default' AND active = true`)
		}
		var err error
		saved, err = q.CreateRetryPolicy(ctx, walletdb.CreateRetryPolicyParams{
			Name:                strings.TrimSpace(name),
			Scope:               scope,
			MerchantID:          merchantID,
			RetryOffsetsSeconds: offsets,
			MaxRetries:          maxRetries,
			GracePeriodSeconds:  graceDays * 86400,
			FinalAction:         finalAction,
			Configuration:       []byte(`{}`),
			Version:             1,
			Active:              true,
		})
		return err
	})
	if err != nil {
		return RetryPolicy{}, err
	}
	return toRetryPolicy(saved), nil
}
