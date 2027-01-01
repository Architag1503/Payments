package dispute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/fiston-user/payments/internal/approval"
	"github.com/fiston-user/payments/internal/fx"
	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/platform/audit"
	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/fiston-user/payments/internal/platform/storage"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/routing"
	"github.com/fiston-user/payments/internal/wallet"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// EscrowRestrictionHook coordinates dispute restrictions on active escrow arrangements
// without bypassing escrow's state machine or creating parallel fund holds.
type EscrowRestrictionHook interface {
	RestrictEscrowForDispute(ctx context.Context, escrowID, merchantID, disputeID uuid.UUID, reason string) error
	ReleaseEscrowRestriction(ctx context.Context, escrowID, merchantID, disputeID uuid.UUID, resolution, reason string) error
}

// CheckoutRefundHook executes discretionary refunds through Milestone 3/7 payment refund orchestration.
type CheckoutRefundHook interface {
	ExecuteDisputeRefund(ctx context.Context, merchantID, paymentID uuid.UUID, amount int64, reason, scenario, idempotencyKey string) (refundID uuid.UUID, txID *uuid.UUID, status, errCode, errMsg string, err error)
}

// Config configures the Milestone 8 Disputes & Chargeback Service.
type Config struct {
	WalletStore               *wallet.Store
	WalletService             *wallet.Service
	Providers                 *provider.Registry
	Router                    *routing.Service
	Keys                      *idempotency.Store
	Storage                   storage.Store
	MalwareScanner            MalwareScanner
	Now                       func() time.Time
	LeaseDuration             time.Duration
	DefaultWarningLeadMinutes int32
	HighValueThresholdMinor   int64
	Logger                    *slog.Logger
}

// Service owns internal disputes, provider disputes, card-network chargebacks, private evidence
// versioning & submission, durable deadlines, financial impact reconciliation, and audit history.
type Service struct {
	store                     *wallet.Store
	wallet                    *wallet.Service
	providers                 *provider.Registry
	router                    *routing.Service
	keys                      *idempotency.Store
	storage                   storage.Store
	scanner                   MalwareScanner
	approvals                 *approval.Service
	escrowHook                EscrowRestrictionHook
	refundHook                CheckoutRefundHook
	leaseDuration             time.Duration
	defaultWarningLeadMinutes int32
	highValueThreshold        int64
	logger                    *slog.Logger

	clockMu sync.RWMutex
	nowFn   func() time.Time
}

// NewService constructs a dispute Service.
func NewService(cfg Config) *Service {
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	lease := cfg.LeaseDuration
	if lease <= 0 {
		lease = 30 * time.Second
	}
	warnLead := cfg.DefaultWarningLeadMinutes
	if warnLead <= 0 {
		warnLead = 1440 // 24h configurable default for internal deadlines unless overridden
	}
	hv := cfg.HighValueThresholdMinor
	if hv <= 0 {
		hv = DefaultHighValueMinor
	}
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	scanner := cfg.MalwareScanner
	if scanner == nil {
		scanner = UnavailableScanner{}
	}
	reg := cfg.Providers
	if reg == nil && cfg.Router != nil {
		reg = cfg.Router.Registry()
	}
	return &Service{
		store:                     cfg.WalletStore,
		wallet:                    cfg.WalletService,
		providers:                 reg,
		router:                    cfg.Router,
		keys:                      cfg.Keys,
		storage:                   cfg.Storage,
		scanner:                   scanner,
		leaseDuration:             lease,
		defaultWarningLeadMinutes: warnLead,
		highValueThreshold:        hv,
		logger:                    log,
		nowFn:                     nowFn,
	}
}

func (s *Service) SetClock(fn func() time.Time) {
	s.clockMu.Lock()
	defer s.clockMu.Unlock()
	if fn == nil {
		s.nowFn = func() time.Time { return time.Now().UTC() }
		return
	}
	s.nowFn = fn
}

func (s *Service) nowUTC() time.Time {
	s.clockMu.RLock()
	defer s.clockMu.RUnlock()
	return s.nowFn().UTC()
}

func (s *Service) SetEscrowHook(h EscrowRestrictionHook) { s.escrowHook = h }
func (s *Service) SetRefundHook(h CheckoutRefundHook)     { s.refundHook = h }

// SetApprovalService integrates Milestone 7 maker-checker policy gates & execution adapters
// for sensitive dispute actions (evidence submission, withdrawal, financial adjustment, discretionary refund).
func (s *Service) SetApprovalService(a *approval.Service) {
	s.approvals = a
	if a == nil {
		return
	}

	a.RegisterVerifier(approval.OpDisputeSubmitEvidence, func(ctx context.Context, snap approval.ApprovalSnapshot) error {
		return s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
			pkg, err := q.GetSubmissionPackageByID(ctx, snap.TargetID)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrPackageNotFound
			}
			if err != nil {
				return err
			}
			if pkg.MerchantID != snap.MerchantID || pkg.Status == "SUPERSEDED" {
				return approval.ErrDigestMismatch
			}
			d, err := q.GetDisputeByID(ctx, pkg.DisputeID)
			if err != nil {
				return err
			}
			if d.Currency != snap.Currency || d.Amount != snap.AmountMinor {
				return approval.ErrDigestMismatch
			}
			return nil
		})
	})

	a.RegisterAdapter(approval.OpDisputeSubmitEvidence, func(ctx context.Context, req approval.ExecutionRequest) (approval.ExecutionResult, error) {
		var p struct {
			DisputeID uuid.UUID `json:"dispute_id"`
			PackageID uuid.UUID `json:"package_id"`
			IsUpdate  bool      `json:"is_update"`
			Scenario  string    `json:"scenario"`
		}
		_ = json.Unmarshal(req.CanonicalParams, &p)
		if p.PackageID == uuid.Nil {
			p.PackageID = req.TargetID
		}
		sub, err := s.SubmitEvidencePackage(
			approval.BypassApprovalContext(ctx),
			Actor{UserID: req.InitiatedBy, IsPlatformAdmin: true},
			p.DisputeID,
			"appr-"+req.ApprovalRequestID.String(),
			SubmitPackageInput{PackageID: p.PackageID, IsUpdate: p.IsUpdate, Scenario: p.Scenario},
		)
		if err != nil {
			var re *apperr.RuleError
			if errors.As(err, &re) {
				return approval.ExecutionResult{TerminalFailure: true, FailureCode: re.Code, FailureReason: err.Error()}, nil
			}
			return approval.ExecutionResult{}, err
		}
		if sub.Status == "FAILED" {
			return approval.ExecutionResult{TerminalFailure: true, FailureCode: sub.ErrorCode, FailureReason: sub.ErrorMessage, ResultRef: sub.ID.String()}, nil
		}
		return approval.ExecutionResult{ResultRef: sub.ID.String()}, nil
	})

	a.RegisterAdapter(approval.OpDisputeWithdraw, func(ctx context.Context, req approval.ExecutionRequest) (approval.ExecutionResult, error) {
		var p struct {
			Reason   string `json:"reason"`
			Scenario string `json:"scenario"`
		}
		_ = json.Unmarshal(req.CanonicalParams, &p)
		view, err := s.WithdrawDispute(
			approval.BypassApprovalContext(ctx),
			Actor{UserID: req.InitiatedBy, IsPlatformAdmin: true},
			req.TargetID,
			"appr-wd-"+req.ApprovalRequestID.String(),
			WithdrawDisputeInput{Reason: p.Reason, Scenario: p.Scenario},
		)
		if err != nil {
			var re *apperr.RuleError
			if errors.As(err, &re) {
				return approval.ExecutionResult{TerminalFailure: true, FailureCode: re.Code, FailureReason: err.Error()}, nil
			}
			return approval.ExecutionResult{}, err
		}
		return approval.ExecutionResult{ResultRef: view.ID.String()}, nil
	})

	a.RegisterAdapter(approval.OpDisputeAdjustment, func(ctx context.Context, req approval.ExecutionRequest) (approval.ExecutionResult, error) {
		var p struct {
			DisputeID    uuid.UUID `json:"dispute_id"`
			AdjustmentID uuid.UUID `json:"adjustment_id"`
			Reason       string    `json:"reason"`
		}
		_ = json.Unmarshal(req.CanonicalParams, &p)
		adj, err := s.ReverseAdjustment(
			approval.BypassApprovalContext(ctx),
			Actor{UserID: req.InitiatedBy, IsPlatformAdmin: true},
			p.DisputeID,
			"appr-rev-"+req.ApprovalRequestID.String(),
			ReverseAdjustmentInput{AdjustmentID: p.AdjustmentID, Reason: p.Reason},
		)
		if err != nil {
			var re *apperr.RuleError
			if errors.As(err, &re) || errors.Is(err, wallet.ErrInsufficientFunds) {
				return approval.ExecutionResult{TerminalFailure: true, FailureCode: "adjustment_ineligible", FailureReason: err.Error()}, nil
			}
			return approval.ExecutionResult{}, err
		}
		return approval.ExecutionResult{ResultRef: adj.ID.String(), LedgerTxID: adj.LedgerTxID}, nil
	})

	a.RegisterAdapter(approval.OpDisputeRefund, func(ctx context.Context, req approval.ExecutionRequest) (approval.ExecutionResult, error) {
		var p struct {
			DisputeID uuid.UUID `json:"dispute_id"`
			Amount    int64     `json:"amount"`
			Reason    string    `json:"reason"`
			Scenario  string    `json:"scenario"`
		}
		_ = json.Unmarshal(req.CanonicalParams, &p)
		adj, err := s.TriggerDiscretionaryRefund(
			approval.BypassApprovalContext(ctx),
			Actor{UserID: req.InitiatedBy, IsPlatformAdmin: true},
			p.DisputeID,
			"appr-rf-"+req.ApprovalRequestID.String(),
			DiscretionaryRefundInput{Amount: p.Amount, Reason: p.Reason, Scenario: p.Scenario},
		)
		if err != nil {
			var re *apperr.RuleError
			if errors.As(err, &re) || errors.Is(err, ErrRefundAlreadyExists) || errors.Is(err, wallet.ErrInsufficientFunds) {
				return approval.ExecutionResult{TerminalFailure: true, FailureCode: "refund_ineligible", FailureReason: err.Error()}, nil
			}
			return approval.ExecutionResult{}, err
		}
		return approval.ExecutionResult{ResultRef: adj.ID.String(), LedgerTxID: adj.LedgerTxID}, nil
	})
}

func (s *Service) registryCapabilities(ctx context.Context, providerCode string) (provider.ProviderCapabilities, error) {
	if s.providers == nil || strings.TrimSpace(providerCode) == "" {
		return provider.ProviderCapabilities{}, provider.ErrProviderNotFound
	}
	return s.providers.CapabilitiesFor(ctx, providerCode)
}

// CreateInternalDispute opens a dispute against a verified existing Paynest financial record.
// Never permits cross-merchant disputes or client-fabricated provider outcomes/credentials.
func (s *Service) CreateInternalDispute(
	ctx context.Context,
	actor Actor,
	idempotencyKey string,
	req CreateDisputeInput,
) (DisputeDetail, error) {
	ctx, span := tracer.Start(ctx, "dispute.CreateInternalDispute")
	defer span.End()

	if strings.TrimSpace(idempotencyKey) == "" || len(idempotencyKey) > 255 {
		return DisputeDetail{}, idempotency.ErrKeyRequired
	}
	if err := ValidateNoSensitiveCardData(req.Description, req.NormalizedReason, req.ProviderReasonCode); err != nil {
		return DisputeDetail{}, err
	}
	cat := Category(strings.ToLower(strings.TrimSpace(req.Category)))
	if cat == "" {
		cat = CategoryInternalDispute
	}
	if !ValidCategory(cat) {
		var v apperr.ValidationError
		v.Add("category", "unsupported dispute_category")
		return DisputeDetail{}, v.Err()
	}

	var (
		disputeID        uuid.UUID
		resolved         TransactionResolution
		restrictEscrowID uuid.UUID
		restrictReason   string
		replayed         bool
	)

	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		txRes, err := resolveTransactionReferencesTx(ctx, tx, q, req)
		if err != nil {
			return err
		}
		if req.MerchantID != uuid.Nil && req.MerchantID != txRes.MerchantID {
			metricSecurityEventsTotal.WithLabelValues("cross_merchant_target_mismatch").Inc()
			return ErrCrossTenantDenied
		}
		resolved = txRes

		// Check idempotency inside resolved merchant scope.
		existing, err := q.GetDisputeByIdempotencyKey(ctx, walletdb.GetDisputeByIdempotencyKeyParams{
			MerchantID:     txRes.MerchantID,
			IdempotencyKey: idempotencyKey,
		})
		if err == nil {
			if (req.Amount > 0 && req.Amount != existing.Amount) ||
				(req.PaymentID != nil && (existing.PaymentID == nil || *req.PaymentID != *existing.PaymentID)) ||
				(req.EscrowID != nil && (existing.EscrowID == nil || *req.EscrowID != *existing.EscrowID)) {
				return ErrIdempotencyConflict
			}
			disputeID = existing.ID
			replayed = true
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		roleLabel, err := authorizeMerchantScopeTx(ctx, q, actor, txRes.MerchantID, txRes.CustomerID, scopeCreate)
		if err != nil {
			return err
		}

		amt := req.Amount
		if amt <= 0 {
			amt = txRes.TotalAmount
		}
		if err := fx.ValidatePaymentAmount(txRes.Currency, amt); err != nil {
			return fmt.Errorf("%w: %v", ErrAmountInvalid, err)
		}
		if amt > txRes.MaxDisputableAmount {
			return fmt.Errorf("%w: disputed amount %d exceeds eligible amount %d", ErrAmountInvalid, amt, txRes.MaxDisputableAmount)
		}
		if cur := strings.ToUpper(strings.TrimSpace(req.Currency)); cur != "" && cur != txRes.Currency {
			return fmt.Errorf("%w: dispute currency %s does not match transaction currency %s", ErrAmountInvalid, cur, txRes.Currency)
		}

		class, err := ClassifyReason(ctx, q, cat, txRes.ProviderCode, req.ProviderReasonCode, req.NormalizedReason, amt, s.highValueThreshold)
		if err != nil {
			return err
		}

		snapBytes, _ := json.Marshal(txRes)
		initStatus := StatusOpen
		if IsExternal(cat) {
			initStatus = StatusEvidenceRequired
		}

		var reviewDue *time.Time
		if req.InternalReviewHours > 0 {
			t := s.nowUTC().Add(time.Duration(req.InternalReviewHours) * time.Hour)
			reviewDue = &t
		}
		if req.ResponseDueHours > 0 {
			t := s.nowUTC().Add(time.Duration(req.ResponseDueHours) * time.Hour)
			reviewDue = &t
		}

		created, err := q.CreateDispute(ctx, walletdb.CreateDisputeParams{
			MerchantID:            txRes.MerchantID,
			CustomerID:            txRes.CustomerID,
			DisputeCategory:       string(cat),
			Status:                string(initStatus),
			FinancialStatus:       string(FinNone),
			NormalizedReason:      class.NormalizedReason,
			ProviderCode:          txRes.ProviderCode,
			ProviderReasonCode:    class.ProviderReasonCode,
			ProviderReasonDesc:    class.Description,
			Priority:              class.Priority,
			Severity:              class.Severity,
			Amount:                amt,
			Currency:              txRes.Currency,
			PaymentID:             txRes.PaymentID,
			RefundID:              txRes.RefundID,
			PaymentLinkID:         txRes.PaymentLinkID,
			CheckoutSessionID:     txRes.CheckoutSessionID,
			SubscriptionID:        txRes.SubscriptionID,
			InvoiceID:             txRes.InvoiceID,
			BillingCycleID:        txRes.BillingCycleID,
			EscrowID:              txRes.EscrowID,
			EscrowReleaseID:       txRes.EscrowReleaseID,
			EscrowRefundID:        txRes.EscrowRefundID,
			SplitAllocationID:     txRes.SplitAllocationID,
			PayoutID:              txRes.PayoutID,
			PrimaryDeadlineAt:     pgTimestampOrNull(reviewDue),
			PrimaryDeadlineSource: map[bool]string{true: "merchant_policy", false: ""}[reviewDue != nil],
			TransactionSnapshot:   snapBytes,
			ProviderMetadata:      []byte(`{}`),
			IdempotencyKey:        idempotencyKey,
			CreatedBy:             actor.UserID.String(),
			CorrelationID:         actor.CorrelationID,
		})
		if err != nil {
			return err
		}
		disputeID = created.ID

		for _, ref := range txRes.References {
			_, err := q.InsertDisputeReference(ctx, walletdb.InsertDisputeReferenceParams{
				DisputeID:  created.ID,
				MerchantID: txRes.MerchantID,
				EntityType: ref.EntityType,
				EntityID:   ref.EntityID,
				Snapshot:   ref.Snapshot,
			})
			if err != nil {
				return err
			}
		}

		if reviewDue != nil {
			dlType := "internal_review"
			if req.ResponseDueHours > 0 {
				dlType = "merchant_evidence"
			}
			if _, err := s.CreateOrUpdateDeadlineTx(ctx, tx, q, created, dlType, "merchant_policy", *reviewDue, "UTC", s.defaultWarningLeadMinutes, nil); err != nil {
				return err
			}
		}

		if _, err := appendHistoryTx(ctx, q, created.ID, created.MerchantID, "dispute.created", "", string(initStatus), "user", actor.UserID.String(), roleLabel, strings.TrimSpace(req.Description), map[string]any{"category": cat, "target_entity": txRes.TargetEntity}, actor.CorrelationID); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.Event{
			Actor:  actor.UserID.String(),
			Action: "dispute.create",
			Target: created.ID.String(),
			Details: map[string]any{
				"merchant_id":       created.MerchantID,
				"category":          created.DisputeCategory,
				"normalized_reason": created.NormalizedReason,
				"amount":            created.Amount,
				"currency":          created.Currency,
			},
		}); err != nil {
			return err
		}
		if err := enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeCreated, created, &actor.UserID, strings.TrimSpace(req.Description), actor.CorrelationID, ""); err != nil {
			return err
		}

		if (req.RestrictEscrow || IsExternal(cat)) && txRes.EscrowID != nil {
			restrictEscrowID = *txRes.EscrowID
			restrictReason = fmt.Sprintf("dispute %s (%s): %s", created.ID, class.NormalizedReason, strings.TrimSpace(req.Description))
		}
		return nil
	})
	if err != nil {
		return DisputeDetail{}, err
	}
	if !replayed {
		metricDisputesTotal.WithLabelValues(string(cat), resolved.TargetEntity, resolved.ProviderCode).Inc()
		if restrictEscrowID != uuid.Nil && s.escrowHook != nil {
			_ = s.escrowHook.RestrictEscrowForDispute(ctx, restrictEscrowID, resolved.MerchantID, disputeID, restrictReason)
		}
	}
	return s.GetDisputeDetail(ctx, actor, disputeID)
}

// IngestProviderDispute registers or updates an external provider-managed dispute or card chargeback
// from an authenticated provider webhook or reconciliation query, never allowing client spoofing.
func (s *Service) IngestProviderDispute(
	ctx context.Context,
	providerCode string,
	details provider.DisputeDetails,
	correlationID string,
) (DisputeDetail, bool, error) {
	pCode := strings.ToLower(strings.TrimSpace(providerCode))
	ref := strings.TrimSpace(details.ProviderDisputeRef)
	if pCode == "" || ref == "" {
		return DisputeDetail{}, false, fmt.Errorf("%w: provider_code and provider_dispute_ref are required", ErrEvidenceValidation)
	}

	var (
		disputeID        uuid.UUID
		createdNew       bool
		restrictEscrowID uuid.UUID
		merchantID       uuid.UUID
	)

	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		existing, err := q.LockDisputeByProviderRef(ctx, walletdb.LockDisputeByProviderRefParams{
			ProviderCode:       pCode,
			ProviderDisputeRef: ref,
		})
		if err == nil {
			disputeID = existing.ID
			merchantID = existing.MerchantID
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		// Resolve underlying Paynest payment using provider + provider_reference.
		payRow, err := q.LockPaymentByProviderRef(ctx, walletdb.LockPaymentByProviderRefParams{
			Provider:          pCode,
			ProviderReference: details.ProviderPaymentRef,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: payment ref %q for provider %s", ErrTransactionNotFound, details.ProviderPaymentRef, pCode)
		}
		if err != nil {
			return err
		}
		txRes, err := resolveTransactionReferencesTx(ctx, tx, q, CreateDisputeInput{PaymentID: &payRow.ID})
		if err != nil {
			return err
		}
		merchantID = txRes.MerchantID

		amt := details.Amount
		if amt <= 0 {
			amt = txRes.TotalAmount
		}
		cur := strings.ToUpper(strings.TrimSpace(details.Currency))
		if cur == "" {
			cur = txRes.Currency
		}
		if cur != txRes.Currency || amt > txRes.MaxDisputableAmount {
			return fmt.Errorf("%w: provider dispute %s amount/currency mismatch against transaction", ErrAmountInvalid, ref)
		}

		cat := Category(strings.ToLower(strings.TrimSpace(details.Category)))
		if !ValidCategory(cat) {
			cat = CategoryCardChargeback
		}
		class, err := ClassifyReason(ctx, q, cat, pCode, details.ProviderReasonCode, "", amt, s.highValueThreshold)
		if err != nil {
			return err
		}

		initStatus := mapProviderStatusToInternal(details.Status, cat)
		metaBytes, _ := json.Marshal(details.Metadata)
		if len(metaBytes) == 0 {
			metaBytes = []byte(`{}`)
		}
		snapBytes, _ := json.Marshal(txRes)

		dlSource := ""
		if details.DeadlineAt != nil {
			dlSource = "provider_webhook"
			if details.Metadata != nil {
				if src, ok := details.Metadata["deadline_source"].(string); ok && src != "" {
					dlSource = src
				}
			}
		}

		created, err := q.CreateDispute(ctx, walletdb.CreateDisputeParams{
			MerchantID:            txRes.MerchantID,
			CustomerID:            txRes.CustomerID,
			DisputeCategory:       string(cat),
			Status:                string(initStatus),
			FinancialStatus:       string(FinNone),
			NormalizedReason:      class.NormalizedReason,
			ProviderCode:          pCode,
			ProviderDisputeRef:    ref,
			ProviderReasonCode:    details.ProviderReasonCode,
			ProviderReasonDesc:    cmpStr(details.ProviderReasonDescription, class.Description),
			Network:               strings.TrimSpace(details.Network),
			Priority:              class.Priority,
			Severity:              class.Severity,
			Amount:                amt,
			Currency:              cur,
			PaymentID:             txRes.PaymentID,
			PaymentLinkID:         txRes.PaymentLinkID,
			CheckoutSessionID:     txRes.CheckoutSessionID,
			SubscriptionID:        txRes.SubscriptionID,
			InvoiceID:             txRes.InvoiceID,
			BillingCycleID:        txRes.BillingCycleID,
			EscrowID:              txRes.EscrowID,
			SplitAllocationID:     txRes.SplitAllocationID,
			PrimaryDeadlineAt:     pgTimestampOrNull(details.DeadlineAt),
			PrimaryDeadlineSource: dlSource,
			TransactionSnapshot:   snapBytes,
			ProviderMetadata:      metaBytes,
			IdempotencyKey:        fmt.Sprintf("prov:%s:%s", pCode, ref),
			CreatedBy:             "provider:" + pCode,
			CorrelationID:         correlationID,
		})
		if err != nil {
			return err
		}
		disputeID = created.ID
		createdNew = true

		for _, r := range txRes.References {
			_, _ = q.InsertDisputeReference(ctx, walletdb.InsertDisputeReferenceParams{
				DisputeID:  created.ID,
				MerchantID: txRes.MerchantID,
				EntityType: r.EntityType,
				EntityID:   r.EntityID,
				Snapshot:   r.Snapshot,
			})
		}

		if details.DeadlineAt != nil {
			tz := details.DeadlineTimezone
			if tz == "" {
				tz = "UTC"
			}
			if _, err := s.CreateOrUpdateDeadlineTx(ctx, tx, q, created, "merchant_evidence", dlSource, *details.DeadlineAt, tz, s.defaultWarningLeadMinutes, details.Metadata); err != nil {
				return err
			}
		}

		if _, err := appendHistoryTx(ctx, q, created.ID, created.MerchantID, "dispute.ingested", "", string(initStatus), "provider", pCode, "", "provider dispute registered", map[string]any{"provider_dispute_ref": ref, "simulated": details.Simulated}, correlationID); err != nil {
			return err
		}
		_ = enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeCreated, created, nil, "provider dispute ingested", correlationID, "")
		if initStatus == StatusEvidenceRequired {
			_ = enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeEvidenceRequested, created, nil, "evidence submission required before provider deadline", correlationID, "")
		}

		// Record verified financial withhold or fee ONLY when explicitly confirmed in the provider details!
		if details.FundsWithheld {
			whAmt := details.WithheldAmount
			if whAmt <= 0 {
				whAmt = amt
			}
			if _, err := s.applyWithholdTx(ctx, tx, q, created, whAmt, "prov-wh-"+ref, "provider_webhook", "provider:"+pCode, correlationID); err != nil {
				return err
			}
		}
		if details.FeeAmount > 0 {
			if _, err := s.applyFeeTx(ctx, tx, q, created, details.FeeAmount, "prov-fee-"+ref, "provider_webhook", "provider:"+pCode, correlationID); err != nil {
				return err
			}
		}

		if txRes.EscrowID != nil {
			restrictEscrowID = *txRes.EscrowID
		}
		return nil
	})
	if err != nil {
		return DisputeDetail{}, false, err
	}
	if createdNew {
		metricDisputesTotal.WithLabelValues(details.Category, details.ProviderReasonCode, pCode).Inc()
		if restrictEscrowID != uuid.Nil && s.escrowHook != nil {
			_ = s.escrowHook.RestrictEscrowForDispute(ctx, restrictEscrowID, merchantID, disputeID, fmt.Sprintf("provider dispute %s (%s)", ref, pCode))
		}
	}
	detail, err := s.GetDisputeDetail(ctx, Actor{IsPlatformAdmin: true, UserID: merchantID}, disputeID)
	return detail, createdNew, err
}

// GetDisputeDetail fetches a dispute with full tenant-isolated timeline, references, evidence,
// packages, submissions, deadlines, financial adjustments, and visibility-filtered notes.
func (s *Service) GetDisputeDetail(ctx context.Context, actor Actor, disputeID uuid.UUID) (DisputeDetail, error) {
	var detail DisputeDetail
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		d, err := q.GetDisputeByID(ctx, disputeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDisputeNotFound
		}
		if err != nil {
			return err
		}
		roleLabel, err := authorizeMerchantScopeTx(ctx, q, actor, d.MerchantID, d.CustomerID, scopeRead)
		if err != nil {
			return err
		}
		refs, _ := q.ListDisputeReferences(ctx, disputeID)
		hist, _ := q.ListDisputeHistory(ctx, disputeID)
		evs, _ := q.ListDisputeEvidenceByDispute(ctx, disputeID)
		vers, _ := q.ListDisputeEvidenceVersionsByDispute(ctx, disputeID)
		pkgs, _ := q.ListSubmissionPackagesByDispute(ctx, disputeID)
		subs, _ := q.ListDisputeSubmissionsByDispute(ctx, disputeID)
		dls, _ := q.ListDisputeDeadlinesByDispute(ctx, disputeID)
		adjs, _ := q.ListDisputeAdjustmentsByDispute(ctx, disputeID)
		notes, _ := q.ListDisputeNotesByDispute(ctx, disputeID)

		detail.Dispute = mapDisputeView(d)
		for _, r := range refs {
			detail.References = append(detail.References, ReferenceView{ID: r.ID, EntityType: r.EntityType, EntityID: r.EntityID, Snapshot: r.Snapshot, CreatedAt: r.CreatedAt})
		}
		for _, h := range hist {
			detail.Timeline = append(detail.Timeline, HistoryView{ID: h.ID, EventType: h.EventType, FromStatus: h.FromStatus, ToStatus: h.ToStatus, ActorType: h.ActorType, ActorID: h.ActorID, ActorRole: h.ActorRole, Reason: h.Reason, Metadata: h.Metadata, CorrelationID: h.CorrelationID, CreatedAt: h.CreatedAt})
		}
		for _, ev := range evs {
			detail.Evidence = append(detail.Evidence, mapEvidenceView(ev, vers))
		}
		for _, p := range pkgs {
			detail.Packages = append(detail.Packages, mapPackageView(p))
		}
		for _, sub := range subs {
			detail.Submissions = append(detail.Submissions, mapSubmissionView(sub))
		}
		for _, dl := range dls {
			detail.Deadlines = append(detail.Deadlines, mapDeadlineView(dl))
		}
		for _, adj := range adjs {
			detail.Adjustments = append(detail.Adjustments, mapAdjustmentView(adj))
		}
		isOps := actor.IsPlatformAdmin || actor.IsOpsReviewer || roleLabel == approval.RoleComplianceReviewer
		for _, n := range notes {
			if n.Visibility == "internal_only" && !isOps {
				continue
			}
			detail.Notes = append(detail.Notes, NoteView{ID: n.ID, DisputeID: n.DisputeID, AuthorID: n.AuthorID, AuthorRole: n.AuthorRole, Visibility: n.Visibility, Body: n.Body, CreatedAt: n.CreatedAt})
		}
		return nil
	})
	return detail, err
}

// ListDisputes returns tenant-isolated, filtered, paginated disputes.
func (s *Service) ListDisputes(ctx context.Context, actor Actor, f ListDisputesFilter) ([]DisputeView, string, error) {
	if actor.UserID == uuid.Nil || actor.IsServiceAccount {
		return nil, "", ErrPermissionDenied
	}
	limit := f.Limit
	if limit <= 0 || limit > 100 {
		limit = 25
	}

	var targetMerchant *uuid.UUID
	if f.MerchantID != nil && *f.MerchantID != uuid.Nil {
		targetMerchant = f.MerchantID
	} else if !actor.IsPlatformAdmin && !actor.IsOpsReviewer {
		id := actor.UserID
		targetMerchant = &id
	}

	var views []DisputeView
	var nextCursor string
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		if targetMerchant != nil {
			if _, err := authorizeMerchantScopeTx(ctx, q, actor, *targetMerchant, nil, scopeRead); err != nil {
				return err
			}
		} else if !actor.IsPlatformAdmin && !actor.IsOpsReviewer {
			return ErrPermissionDenied
		}

		args := []any{}
		where := []string{"1=1"}
		addArg := func(val any) string {
			args = append(args, val)
			return fmt.Sprintf("$%d", len(args))
		}
		if targetMerchant != nil {
			where = append(where, "merchant_id = "+addArg(*targetMerchant))
		}
		if st := strings.ToUpper(strings.TrimSpace(f.Status)); st != "" {
			where = append(where, "status = "+addArg(st))
		}
		if rs := strings.ToLower(strings.TrimSpace(f.Reason)); rs != "" {
			where = append(where, "normalized_reason = "+addArg(rs))
		}
		if ct := strings.ToLower(strings.TrimSpace(f.Category)); ct != "" {
			where = append(where, "dispute_category = "+addArg(ct))
		}
		if f.PaymentID != nil && *f.PaymentID != uuid.Nil {
			where = append(where, "payment_id = "+addArg(*f.PaymentID))
		}
		if f.EscrowID != nil && *f.EscrowID != uuid.Nil {
			where = append(where, "escrow_id = "+addArg(*f.EscrowID))
		}
		if f.From != nil {
			where = append(where, "created_at >= "+addArg(f.From.UTC()))
		}
		if f.To != nil {
			where = append(where, "created_at <= "+addArg(f.To.UTC()))
		}
		if f.Overdue {
			where = append(where, "primary_deadline_at IS NOT NULL AND primary_deadline_at <= "+addArg(s.nowUTC())+" AND status NOT IN ('CLOSED', 'WON', 'LOST', 'PARTIALLY_WON', 'WITHDRAWN', 'EXPIRED')")
		}
		limitArg := addArg(limit + 1)

		query := fmt.Sprintf(`
			SELECT id FROM disputes
			WHERE %s
			ORDER BY created_at DESC, id DESC
			LIMIT %s
		`, strings.Join(where, " AND "), limitArg)
		rows, err := tx.Query(ctx, query, args...)
		if err != nil {
			return err
		}
		var ids []uuid.UUID
		for rows.Next() {
			var id uuid.UUID
			if scanErr := rows.Scan(&id); scanErr == nil {
				ids = append(ids, id)
			}
		}
		rows.Close()

		hasMore := len(ids) > int(limit)
		if hasMore {
			ids = ids[:limit]
		}
		views = make([]DisputeView, 0, len(ids))
		for _, id := range ids {
			d, err := q.GetDisputeByID(ctx, id)
			if err == nil {
				views = append(views, mapDisputeView(d))
			}
		}
		if hasMore && len(views) > 0 {
			nextCursor = views[len(views)-1].ID.String()
		}
		return nil
	})
	return views, nextCursor, err
}

// AssignDispute assigns an authorized reviewer to investigate and manage a dispute.
func (s *Service) AssignDispute(ctx context.Context, actor Actor, disputeID uuid.UUID, req AssignDisputeInput) (DisputeView, error) {
	if req.AssigneeID == uuid.Nil {
		var v apperr.ValidationError
		v.Add("assignee_id", "assignee_id is required")
		return DisputeView{}, v.Err()
	}
	var upd walletdb.Dispute
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		d, err := q.LockDisputeByID(ctx, disputeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDisputeNotFound
		}
		if err != nil {
			return err
		}
		roleLabel, err := authorizeMerchantScopeTx(ctx, q, actor, d.MerchantID, d.CustomerID, scopeManageWorkflow)
		if err != nil {
			return err
		}
		_ = q.DeactivateActiveDisputeAssignment(ctx, disputeID)
		if _, err := q.InsertDisputeAssignment(ctx, walletdb.InsertDisputeAssignmentParams{
			DisputeID:  disputeID,
			MerchantID: d.MerchantID,
			AssigneeID: req.AssigneeID,
			AssignedBy: actor.UserID,
			Reason:     strings.TrimSpace(req.Reason),
		}); err != nil {
			return err
		}
		now := s.nowUTC()
		upd, err = q.UpdateDisputeAssignee(ctx, walletdb.UpdateDisputeAssigneeParams{
			AssignedTo: &req.AssigneeID,
			AssignedAt: pgTimestampOrNull(&now),
			ID:         disputeID,
		})
		if err != nil {
			return err
		}
		_, _ = appendHistoryTx(ctx, q, d.ID, d.MerchantID, "dispute.assigned", d.Status, d.Status, "operator", actor.UserID.String(), roleLabel, strings.TrimSpace(req.Reason), map[string]any{"assignee_id": req.AssigneeID}, actor.CorrelationID)
		return enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeAssigned, upd, &req.AssigneeID, strings.TrimSpace(req.Reason), actor.CorrelationID, "")
	})
	if err != nil {
		return DisputeView{}, err
	}
	return mapDisputeView(upd), nil
}

// AdvanceWorkflow executes valid investigation and information-request transitions.
func (s *Service) AdvanceWorkflow(ctx context.Context, actor Actor, disputeID uuid.UUID, req WorkflowActionInput) (DisputeView, error) {
	action := strings.ToLower(strings.TrimSpace(req.Action))
	var target Status
	var dlType string
	switch action {
	case "start_review":
		target = StatusUnderReview
	case "request_info":
		target = StatusNeedsInformation
		dlType = "additional_info"
	case "mark_evidence_required":
		target = StatusEvidenceRequired
		dlType = "merchant_evidence"
	case "mark_evidence_in_progress":
		target = StatusEvidenceInProgress
	case "mark_ready":
		target = StatusReadyForSubmission
	default:
		var v apperr.ValidationError
		v.Add("action", "unsupported workflow action")
		return DisputeView{}, v.Err()
	}

	var upd walletdb.Dispute
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		d, err := q.LockDisputeByID(ctx, disputeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDisputeNotFound
		}
		if err != nil {
			return err
		}
		roleLabel, err := authorizeMerchantScopeTx(ctx, q, actor, d.MerchantID, d.CustomerID, scopeManageWorkflow)
		if err != nil {
			return err
		}
		upd, err = s.transitionDisputeLockedTx(ctx, q, d, target, SourceInternalReview, "operator", actor.UserID.String(), roleLabel, strings.TrimSpace(req.Reason))
		if err != nil {
			return err
		}
		if dlType != "" && req.DueAt != nil {
			if _, err := s.CreateOrUpdateDeadlineTx(ctx, tx, q, upd, dlType, "merchant_policy", *req.DueAt, "UTC", int32(req.WarningLeadMinutes), nil); err != nil {
				return err
			}
		}
		if action == "request_info" {
			return enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeAdditionalInfoRequested, upd, &actor.UserID, strings.TrimSpace(req.Reason), actor.CorrelationID, "")
		}
		return enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeStatusChanged, upd, &actor.UserID, strings.TrimSpace(req.Reason), actor.CorrelationID, d.Status)
	})
	if err != nil {
		return DisputeView{}, err
	}
	return mapDisputeView(upd), nil
}

// AddNote appends an immutable internal or merchant-visible investigation note.
func (s *Service) AddNote(ctx context.Context, actor Actor, disputeID uuid.UUID, req AddNoteInput) (NoteView, error) {
	if strings.TrimSpace(req.Body) == "" {
		var v apperr.ValidationError
		v.Add("body", "note body cannot be empty")
		return NoteView{}, v.Err()
	}
	if err := ValidateNoSensitiveCardData(req.Body); err != nil {
		return NoteView{}, err
	}
	vis := strings.ToLower(strings.TrimSpace(req.Visibility))
	if vis == "" {
		vis = "merchant_visible"
	}
	if vis != "internal_only" && vis != "merchant_visible" {
		var v apperr.ValidationError
		v.Add("visibility", "must be internal_only or merchant_visible")
		return NoteView{}, v.Err()
	}

	var note walletdb.DisputeNote
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		d, err := q.GetDisputeByID(ctx, disputeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDisputeNotFound
		}
		if err != nil {
			return err
		}
		roleLabel, err := authorizeMerchantScopeTx(ctx, q, actor, d.MerchantID, d.CustomerID, scopeManageWorkflow)
		if err != nil {
			return err
		}
		if vis == "internal_only" && !actor.IsOpsReviewer && !actor.IsPlatformAdmin && roleLabel != approval.RoleComplianceReviewer {
			return fmt.Errorf("%w: internal_only notes require reviewer or admin role", ErrPermissionDenied)
		}
		note, err = q.AppendDisputeNote(ctx, walletdb.AppendDisputeNoteParams{
			DisputeID:  disputeID,
			MerchantID: d.MerchantID,
			AuthorID:   actor.UserID.String(),
			AuthorRole: roleLabel,
			Visibility: vis,
			Body:       strings.TrimSpace(req.Body),
		})
		if err != nil {
			return err
		}
		_, _ = appendHistoryTx(ctx, q, d.ID, d.MerchantID, "dispute.note.added", d.Status, d.Status, "user", actor.UserID.String(), roleLabel, "", map[string]any{"note_id": note.ID, "visibility": vis}, actor.CorrelationID)
		return nil
	})
	if err != nil {
		return NoteView{}, err
	}
	return NoteView{ID: note.ID, DisputeID: note.DisputeID, AuthorID: note.AuthorID, AuthorRole: note.AuthorRole, Visibility: note.Visibility, Body: note.Body, CreatedAt: note.CreatedAt}, nil
}

// ListTimeline returns the append-only audit history of a dispute within tenant isolation.
func (s *Service) ListTimeline(ctx context.Context, actor Actor, disputeID uuid.UUID) ([]HistoryView, error) {
	var out []HistoryView
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		d, err := q.GetDisputeByID(ctx, disputeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDisputeNotFound
		}
		if err != nil {
			return err
		}
		if _, err := authorizeMerchantScopeTx(ctx, q, actor, d.MerchantID, d.CustomerID, scopeRead); err != nil {
			return err
		}
		rows, err := q.ListDisputeHistory(ctx, disputeID)
		if err != nil {
			return err
		}
		out = make([]HistoryView, 0, len(rows))
		for _, h := range rows {
			out = append(out, HistoryView{ID: h.ID, EventType: h.EventType, FromStatus: h.FromStatus, ToStatus: h.ToStatus, ActorType: h.ActorType, ActorID: h.ActorID, ActorRole: h.ActorRole, Reason: h.Reason, Metadata: h.Metadata, CorrelationID: h.CorrelationID, CreatedAt: h.CreatedAt})
		}
		return nil
	})
	return out, err
}

func resolveTransactionReferencesTx(ctx context.Context, tx pgx.Tx, q *walletdb.Queries, req CreateDisputeInput) (TransactionResolution, error) {
	var res TransactionResolution

	if req.PaymentID != nil && *req.PaymentID != uuid.Nil {
		p, err := q.GetPaymentByID(ctx, *req.PaymentID)
		if errors.Is(err, pgx.ErrNoRows) {
			return res, ErrTransactionNotFound
		}
		if err != nil {
			return res, err
		}
		if p.Status != "SUCCEEDED" {
			return res, apperr.NewRule("payment_not_settled", "disputes can only be opened against succeeded payments")
		}
		res.TargetEntity = "payment"
		res.MerchantID = p.MerchantID
		res.CustomerID = p.CustomerID
		res.MerchantWalletID = p.MerchantWalletID
		res.Currency = p.Currency
		res.TotalAmount = p.Amount
		res.MaxDisputableAmount = p.Amount
		res.ProviderCode = p.Provider
		res.ProviderPaymentRef = p.ProviderReference
		res.PaymentID = &p.ID
		res.PaymentLinkID = p.PaymentLinkID
		res.CheckoutSessionID = p.CheckoutSessionID
		res.SubscriptionID = p.SubscriptionID
		res.InvoiceID = p.InvoiceID
		res.BillingCycleID = p.BillingCycleID
		res.EscrowID = p.EscrowID
		snap, _ := json.Marshal(map[string]any{
			"payment_id": p.ID, "amount": p.Amount, "currency": p.Currency,
			"provider": p.Provider, "provider_reference": p.ProviderReference, "method": p.PaymentMethod, "settled_at": p.SettledAt,
		})
		res.References = append(res.References, ResolvedEntitySnapshot{EntityType: "payment", EntityID: p.ID, Snapshot: snap})
	} else if req.EscrowID != nil && *req.EscrowID != uuid.Nil {
		e, err := q.GetEscrowByID(ctx, *req.EscrowID)
		if errors.Is(err, pgx.ErrNoRows) {
			return res, ErrTransactionNotFound
		}
		if err != nil {
			return res, err
		}
		res.TargetEntity = "escrow"
		res.MerchantID = e.MerchantID
		res.CustomerID = e.CustomerID
		res.MerchantWalletID = e.MerchantWalletID
		res.Currency = e.Currency
		res.TotalAmount = e.FundedAmount
		if res.TotalAmount <= 0 {
			res.TotalAmount = e.ExpectedAmount
		}
		res.MaxDisputableAmount = res.TotalAmount
		res.ProviderCode = e.ProviderCode
		res.PaymentID = e.PrimaryPaymentID
		res.PaymentLinkID = e.PaymentLinkID
		res.EscrowID = &e.ID
		res.EscrowStatus = e.Status
		snap, _ := json.Marshal(map[string]any{"escrow_id": e.ID, "status": e.Status, "funded": e.FundedAmount, "held": e.HeldAmount, "released": e.ReleasedAmount, "refunded": e.RefundedAmount})
		res.References = append(res.References, ResolvedEntitySnapshot{EntityType: "escrow", EntityID: e.ID, Snapshot: snap})
	} else if req.PayoutID != nil && *req.PayoutID != uuid.Nil {
		po, err := q.GetPayoutInstructionByID(ctx, *req.PayoutID)
		if errors.Is(err, pgx.ErrNoRows) {
			return res, ErrTransactionNotFound
		}
		if err != nil {
			return res, err
		}
		res.TargetEntity = "payout"
		res.MerchantID = po.MerchantID
		res.Currency = po.Currency
		res.TotalAmount = po.Amount
		res.MaxDisputableAmount = po.Amount
		res.ProviderCode = po.ProviderCode
		res.EscrowID = po.EscrowID
		res.SplitAllocationID = &po.SplitAllocationID
		res.PayoutID = &po.ID
		snap, _ := json.Marshal(map[string]any{"payout_id": po.ID, "status": po.Status, "amount": po.Amount, "currency": po.Currency, "provider": po.ProviderCode})
		res.References = append(res.References, ResolvedEntitySnapshot{EntityType: "payout", EntityID: po.ID, Snapshot: snap})
	} else if req.RefundID != nil && *req.RefundID != uuid.Nil {
		var rID, pID, mID uuid.UUID
		var amt int64
		var cur, st, prov string
		err := tx.QueryRow(ctx, `SELECT id, payment_id, merchant_id, amount, currency, status, provider_code FROM payment_refunds WHERE id = $1`, *req.RefundID).Scan(&rID, &pID, &mID, &amt, &cur, &st, &prov)
		if errors.Is(err, pgx.ErrNoRows) {
			return res, ErrTransactionNotFound
		}
		if err != nil {
			return res, err
		}
		res.TargetEntity = "refund"
		res.MerchantID = mID
		res.Currency = cur
		res.TotalAmount = amt
		res.MaxDisputableAmount = amt
		res.ProviderCode = prov
		res.RefundID = &rID
		res.PaymentID = &pID
		snap, _ := json.Marshal(map[string]any{"refund_id": rID, "payment_id": pID, "amount": amt, "currency": cur, "status": st})
		res.References = append(res.References, ResolvedEntitySnapshot{EntityType: "refund", EntityID: rID, Snapshot: snap})
	} else {
		var v apperr.ValidationError
		v.Add("payment_id", "at least one existing transaction reference (payment_id, escrow_id, payout_id, or refund_id) is required")
		return res, v.Err()
	}

	// Merge optional explicit secondary references if provided and merchant matches!
	if req.RefundID != nil && *req.RefundID != uuid.Nil && res.RefundID == nil {
		res.RefundID = req.RefundID
	}
	if req.EscrowReleaseID != nil && *req.EscrowReleaseID != uuid.Nil {
		res.EscrowReleaseID = req.EscrowReleaseID
	}
	if req.EscrowRefundID != nil && *req.EscrowRefundID != uuid.Nil {
		res.EscrowRefundID = req.EscrowRefundID
	}
	if req.SplitAllocationID != nil && *req.SplitAllocationID != uuid.Nil {
		res.SplitAllocationID = req.SplitAllocationID
	}
	if req.PayoutID != nil && *req.PayoutID != uuid.Nil && res.PayoutID == nil {
		res.PayoutID = req.PayoutID
	}

	// Calculate existing succeeded/pending refunds and fetch escrow status if linked.
	if res.PaymentID != nil {
		_ = tx.QueryRow(ctx, `
			SELECT coalesce(sum(amount), 0)::bigint
			FROM payment_refunds
			WHERE payment_id = $1 AND status IN ('PENDING', 'PROCESSING', 'SUCCEEDED')
		`, *res.PaymentID).Scan(&res.ExistingRefundTotal)
	}
	if res.EscrowID != nil && res.EscrowStatus == "" {
		if e, err := q.GetEscrowByID(ctx, *res.EscrowID); err == nil {
			res.EscrowStatus = e.Status
		}
	}
	if res.MerchantWalletID == uuid.Nil {
		_ = tx.QueryRow(ctx, `
			SELECT id FROM accounts WHERE kind = 'wallet' AND owner_id = $1 AND currency = $2 ORDER BY created_at ASC LIMIT 1
		`, res.MerchantID, res.Currency).Scan(&res.MerchantWalletID)
	}
	return res, nil
}

func (s *Service) transitionDisputeLockedTx(
	ctx context.Context,
	q *walletdb.Queries,
	d walletdb.Dispute,
	to Status,
	source OutcomeSource,
	actorType, actorID, actorRole, reason string,
) (walletdb.Dispute, error) {
	caps, _ := s.registryCapabilities(ctx, d.ProviderCode)
	if err := ValidateTransition(Status(d.Status), to, Category(d.DisputeCategory), source, caps.AllowsLateEvidenceSubmission); err != nil {
		return d, err
	}
	if d.Status == string(to) {
		return d, nil
	}
	upd, err := q.UpdateDisputeLifecycle(ctx, walletdb.UpdateDisputeLifecycleParams{
		Status:                string(to),
		Outcome:               d.Outcome,
		OutcomeSource:         d.OutcomeSource,
		FinancialStatus:       d.FinancialStatus,
		WonAmount:             d.WonAmount,
		LostAmount:            d.LostAmount,
		FeeAmount:             d.FeeAmount,
		PrimaryDeadlineAt:     d.PrimaryDeadlineAt,
		PrimaryDeadlineSource: d.PrimaryDeadlineSource,
		ProviderMetadata:      d.ProviderMetadata,
		ResolutionReason:      d.ResolutionReason,
		ResolutionRef:         d.ResolutionRef,
		ResolvedAt:            d.ResolvedAt,
		ClosedAt:              d.ClosedAt,
		ID:                    d.ID,
		ExpectedVersion:       d.Version,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return d, apperr.ErrConflict
	}
	if err != nil {
		return d, err
	}
	metricDisputesTransitionTotal.WithLabelValues(d.Status, string(to), d.DisputeCategory).Inc()
	_, _ = appendHistoryTx(ctx, q, d.ID, d.MerchantID, "dispute.status.changed", d.Status, string(to), actorType, actorID, actorRole, reason, nil, "")
	return upd, nil
}

func appendHistoryTx(
	ctx context.Context,
	q *walletdb.Queries,
	disputeID, merchantID uuid.UUID,
	eventType, fromStatus, toStatus, actorType, actorID, actorRole, reason string,
	meta map[string]any,
	corrID string,
) (walletdb.DisputeHistory, error) {
	metaBytes := []byte(`{}`)
	if len(meta) > 0 {
		b, _ := json.Marshal(meta)
		metaBytes = b
	}
	return q.AppendDisputeHistory(ctx, walletdb.AppendDisputeHistoryParams{
		DisputeID:     disputeID,
		MerchantID:    merchantID,
		EventType:     eventType,
		FromStatus:    fromStatus,
		ToStatus:      toStatus,
		ActorType:     actorType,
		ActorID:       actorID,
		ActorRole:     actorRole,
		Reason:        reason,
		Metadata:      metaBytes,
		CorrelationID: corrID,
	})
}

func enqueueDisputeOutboxTx(
	ctx context.Context,
	q *walletdb.Queries,
	eventType string,
	d walletdb.Dispute,
	assigneeOrActor *uuid.UUID,
	reason, corrID, prevStatus string,
) error {
	var dl *time.Time
	if d.PrimaryDeadlineAt.Valid {
		t := d.PrimaryDeadlineAt.Time
		dl = &t
	}
	return wallet.EnqueueOutbox(ctx, q, eventType, d.ID, walletevents.DisputeEvent{
		DisputeID:          d.ID,
		MerchantID:         d.MerchantID,
		CustomerID:         d.CustomerID,
		AssigneeID:         assigneeOrActor,
		PaymentID:          d.PaymentID,
		Category:           d.DisputeCategory,
		Status:             d.Status,
		PreviousStatus:     prevStatus,
		Outcome:            d.Outcome,
		FinancialStatus:    d.FinancialStatus,
		NormalizedReason:   d.NormalizedReason,
		ProviderCode:       d.ProviderCode,
		ProviderDisputeRef: d.ProviderDisputeRef,
		Amount:             d.Amount,
		Currency:           d.Currency,
		DeadlineAt:         dl,
		Reason:             reason,
		CorrelationID:      corrID,
	})
}

func mapProviderStatusToInternal(pStat string, cat Category) Status {
	switch pStat {
	case provider.DisputeStatusOpened:
		if cat == CategoryCardChargeback {
			return StatusEvidenceRequired
		}
		return StatusOpen
	case provider.DisputeStatusEvidenceRequired:
		return StatusEvidenceRequired
	case provider.DisputeStatusEvidenceSubmitted:
		return StatusSubmitted
	case provider.DisputeStatusUnderReview:
		return StatusProviderReview
	case provider.DisputeStatusNeedsInfo:
		return StatusNeedsInformation
	case provider.DisputeStatusWon:
		return StatusWon
	case provider.DisputeStatusLost:
		return StatusLost
	case provider.DisputeStatusPartiallyWon:
		return StatusPartiallyWon
	case provider.DisputeStatusWithdrawn:
		return StatusWithdrawn
	case provider.DisputeStatusClosed:
		return StatusClosed
	default:
		return StatusOpen
	}
}

func cmpStr(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
}

func mapDisputeView(d walletdb.Dispute) DisputeView {
	v := DisputeView{
		ID:                    d.ID,
		MerchantID:            d.MerchantID,
		CustomerID:            d.CustomerID,
		Category:              d.DisputeCategory,
		Status:                d.Status,
		Outcome:               d.Outcome,
		OutcomeSource:         d.OutcomeSource,
		FinancialStatus:       d.FinancialStatus,
		NormalizedReason:      d.NormalizedReason,
		ProviderCode:          d.ProviderCode,
		ProviderDisputeRef:    d.ProviderDisputeRef,
		ProviderReasonCode:    d.ProviderReasonCode,
		ProviderReasonDesc:    d.ProviderReasonDesc,
		Network:               d.Network,
		Priority:              d.Priority,
		Severity:              d.Severity,
		Amount:                d.Amount,
		WonAmount:             d.WonAmount,
		LostAmount:            d.LostAmount,
		FeeAmount:             d.FeeAmount,
		Currency:              d.Currency,
		PaymentID:             d.PaymentID,
		RefundID:              d.RefundID,
		PaymentLinkID:         d.PaymentLinkID,
		CheckoutSessionID:     d.CheckoutSessionID,
		SubscriptionID:        d.SubscriptionID,
		InvoiceID:             d.InvoiceID,
		BillingCycleID:        d.BillingCycleID,
		EscrowID:              d.EscrowID,
		EscrowReleaseID:       d.EscrowReleaseID,
		EscrowRefundID:        d.EscrowRefundID,
		SplitAllocationID:     d.SplitAllocationID,
		PayoutID:              d.PayoutID,
		AssignedTo:            d.AssignedTo,
		PrimaryDeadlineSource: d.PrimaryDeadlineSource,
		TransactionSnapshot:   d.TransactionSnapshot,
		ProviderMetadata:      d.ProviderMetadata,
		ResolutionReason:      d.ResolutionReason,
		ResolutionRef:         d.ResolutionRef,
		Version:               d.Version,
		CreatedAt:             d.CreatedAt,
		UpdatedAt:             d.UpdatedAt,
	}
	if d.AssignedAt.Valid {
		t := d.AssignedAt.Time
		v.AssignedAt = &t
	}
	if d.PrimaryDeadlineAt.Valid {
		t := d.PrimaryDeadlineAt.Time
		v.PrimaryDeadlineAt = &t
	}
	if d.ResolvedAt.Valid {
		t := d.ResolvedAt.Time
		v.ResolvedAt = &t
	}
	if d.ClosedAt.Valid {
		t := d.ClosedAt.Time
		v.ClosedAt = &t
	}
	return v
}

func mapEvidenceView(ev walletdb.DisputeEvidence, allVers []walletdb.DisputeEvidenceVersion) EvidenceView {
	v := EvidenceView{
		ID:               ev.ID,
		DisputeID:        ev.DisputeID,
		EvidenceCategory: ev.EvidenceCategory,
		CurrentVersion:   ev.CurrentVersion,
		Locked:           ev.Locked,
		ReviewStatus:     ev.ReviewStatus,
		ReviewedBy:       ev.ReviewedBy,
		ReviewNotes:      ev.ReviewNotes,
		Status:           ev.Status,
		CreatedBy:        ev.CreatedBy,
		CreatedAt:        ev.CreatedAt,
		UpdatedAt:        ev.UpdatedAt,
	}
	if ev.ReviewedAt.Valid {
		t := ev.ReviewedAt.Time
		v.ReviewedAt = &t
	}
	for _, vr := range allVers {
		if vr.EvidenceID == ev.ID {
			v.Versions = append(v.Versions, EvidenceVersionView{
				ID:                vr.ID,
				Version:           vr.Version,
				OriginalFilename:  vr.OriginalFilename,
				MediaType:         vr.MediaType,
				FileSize:          vr.FileSize,
				ContentSHA256:     vr.ContentSha256,
				MalwareScanStatus: vr.MalwareScanStatus,
				MalwareScanEngine: vr.MalwareScanEngine,
				UploadedBy:        vr.UploadedBy,
				Metadata:          vr.Metadata,
				CreatedAt:         vr.CreatedAt,
			})
		}
	}
	return v
}

func mapPackageView(p walletdb.DisputeSubmissionPackage) PackageView {
	v := PackageView{
		ID:                 p.ID,
		DisputeID:          p.DisputeID,
		PackageVersion:     p.PackageVersion,
		Manifest:           p.Manifest,
		ManifestSHA256:     p.ManifestSha256,
		EvidenceVersionIDs: p.EvidenceVersionIds,
		SummaryStatement:   p.SummaryStatement,
		Status:             p.Status,
		ApprovalRequestID:  p.ApprovalRequestID,
		Locked:             p.Locked,
		CreatedBy:          p.CreatedBy,
		CreatedAt:          p.CreatedAt,
	}
	if p.SubmittedAt.Valid {
		t := p.SubmittedAt.Time
		v.SubmittedAt = &t
	}
	return v
}

func mapSubmissionView(sub walletdb.DisputeSubmission) SubmissionView {
	v := SubmissionView{
		ID:                    sub.ID,
		DisputeID:             sub.DisputeID,
		PackageID:             sub.PackageID,
		ProviderCode:          sub.ProviderCode,
		Status:                sub.Status,
		ProviderSubmissionRef: sub.ProviderSubmissionRef,
		AttemptCount:          sub.AttemptCount,
		MaxAttempts:           sub.MaxAttempts,
		ErrorCode:             sub.ErrorCode,
		ErrorMessage:          sub.ErrorMessage,
		ResponseMetadata:      sub.ResponseMetadata,
		ApprovalRequestID:     sub.ApprovalRequestID,
		CreatedAt:             sub.CreatedAt,
		UpdatedAt:             sub.UpdatedAt,
	}
	if sub.SubmittedAt.Valid {
		t := sub.SubmittedAt.Time
		v.SubmittedAt = &t
	}
	return v
}

func mapDeadlineView(dl walletdb.DisputeDeadline) DeadlineView {
	v := DeadlineView{
		ID:                 dl.ID,
		DisputeID:          dl.DisputeID,
		DeadlineType:       dl.DeadlineType,
		Source:             dl.Source,
		DueAt:              dl.DueAt,
		SourceTimezone:     dl.SourceTimezone,
		WarningLeadMinutes: dl.WarningLeadMinutes,
		Status:             dl.Status,
		CreatedAt:          dl.CreatedAt,
	}
	if dl.WarningSentAt.Valid {
		t := dl.WarningSentAt.Time
		v.WarningSentAt = &t
	}
	if dl.EscalatedAt.Valid {
		t := dl.EscalatedAt.Time
		v.EscalatedAt = &t
	}
	if dl.ExpiredAt.Valid {
		t := dl.ExpiredAt.Time
		v.ExpiredAt = &t
	}
	return v
}

func mapAdjustmentView(a walletdb.DisputeFinancialAdjustment) AdjustmentView {
	return AdjustmentView{
		ID:                    a.ID,
		DisputeID:             a.DisputeID,
		AdjustmentType:        a.AdjustmentType,
		Status:                a.Status,
		Source:                a.Source,
		Amount:                a.Amount,
		Currency:              a.Currency,
		UsesWithheld:          a.UsesWithheld,
		LedgerTxID:            a.LedgerTxID,
		RefundID:              a.RefundID,
		ReversesAdjustmentID:  a.ReversesAdjustmentID,
		ApprovalRequestID:     a.ApprovalRequestID,
		ProviderAdjustmentRef: a.ProviderAdjustmentRef,
		FailureCode:           a.FailureCode,
		FailureReason:         a.FailureReason,
		ActorID:               a.ActorID,
		CreatedAt:             a.CreatedAt,
		UpdatedAt:             a.UpdatedAt,
	}
}
