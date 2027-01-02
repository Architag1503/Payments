package dispute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/fiston-user/payments/internal/approval"
	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/platform/audit"
	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// HandleProviderWebhook processes normalized dispute/chargeback webhook events with idempotent
// deduplication in dispute_provider_events, out-of-order protection, verified outcome updates,
// and separated financial settlement ledger postings.
func (s *Service) HandleProviderWebhook(ctx context.Context, evt provider.WebhookEvent) error {
	pCode := strings.ToLower(strings.TrimSpace(evt.Provider))
	dRef := strings.TrimSpace(evt.ProviderDisputeRef)
	if dRef == "" {
		dRef = strings.TrimSpace(evt.ProviderReference)
	}
	evID := strings.TrimSpace(evt.EventID)
	if pCode == "" || evID == "" || dRef == "" {
		return fmt.Errorf("%w: missing provider, event_id, or dispute reference", ErrEvidenceValidation)
	}
	occurred := s.nowUTC()
	rawPayload := evt.RawPayload
	if len(rawPayload) == 0 {
		rawPayload = []byte(`{}`)
	}

	// Step 1: Claim unique (provider_code, provider_event_id) in dispute_provider_events.
	var (
		provEvRow  walletdb.DisputeProviderEvent
		isDup      bool
		needIngest bool
	)
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		inserted, err := q.InsertDisputeProviderEvent(ctx, walletdb.InsertDisputeProviderEventParams{
			ProviderCode:       pCode,
			ProviderEventID:    evID,
			ProviderDisputeRef: dRef,
			ProviderPaymentRef: strings.TrimSpace(evt.ProviderReference),
			EventType:          evt.EventType,
			NormalizedStatus:   evt.Status,
			OccurredAt:         occurred,
			ProcessedStatus:    "RECEIVED",
			Payload:            rawPayload,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			isDup = true
			return nil
		}
		if err != nil {
			return err
		}
		provEvRow = inserted

		_, findErr := q.GetDisputeByProviderRef(ctx, walletdb.GetDisputeByProviderRefParams{
			ProviderCode:       pCode,
			ProviderDisputeRef: dRef,
		})
		if errors.Is(findErr, pgx.ErrNoRows) {
			needIngest = true
		} else if findErr != nil {
			return findErr
		}
		return nil
	})
	if err != nil {
		return err
	}
	if isDup {
		return nil // Idempotent duplicate webhook safely ignored!
	}

	if needIngest {
		cat := CategoryCardChargeback
		if evt.Network == "" && evt.Metadata != nil {
			if c, ok := evt.Metadata["category"].(string); ok && ValidCategory(Category(c)) {
				cat = Category(c)
			}
		}
		details := provider.DisputeDetails{
			Provider:                  pCode,
			ProviderDisputeRef:        dRef,
			ProviderPaymentRef:        evt.ProviderReference,
			Category:                  string(cat),
			Status:                    evt.Status,
			ProviderReasonCode:        evt.ReasonCode,
			ProviderReasonDescription: evt.ReasonDescription,
			Network:                   evt.Network,
			Amount:                    evt.Amount,
			Currency:                  evt.Currency,
			FeeAmount:                 evt.FeeAmount,
			FeeCurrency:               evt.FeeCurrency,
			FundsWithheld:             evt.FundsWithheld,
			WithheldAmount:            evt.WithheldAmount,
			ReturnedAmount:            evt.ReturnedAmount,
			DeadlineAt:                evt.DeadlineAt,
			Simulated:                 evt.Simulated,
			Metadata:                  evt.Metadata,
		}
		detail, _, ingErr := s.IngestProviderDispute(ctx, pCode, details, "wh:"+evID)
		if ingErr != nil {
			_ = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
				return q.UpdateDisputeProviderEventProcessed(ctx, walletdb.UpdateDisputeProviderEventProcessedParams{
					ID:              provEvRow.ID,
					ProcessedStatus: "FAILED",
					ErrorMessage:    ingErr.Error(),
				})
			})
			return ingErr
		}
		_ = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
			return q.UpdateDisputeProviderEventProcessed(ctx, walletdb.UpdateDisputeProviderEventProcessedParams{
				ID:              provEvRow.ID,
				DisputeID:       &detail.Dispute.ID,
				ProcessedStatus: "APPLIED",
			})
		})
		return nil
	}

	// Step 2: Check provider state outside TX if event looks potentially out-of-order against terminal dispute.
	var fetchedDetails *provider.DisputeDetails
	if p, ok := s.providers.Get(pCode); ok {
		if dp, ok := p.(provider.DisputeProvider); ok {
			caps, _ := s.registryCapabilities(ctx, pCode)
			if caps.SupportsDisputeRetrieval || caps.SupportsDisputeStatusLookup {
				if det, gErr := dp.GetDispute(ctx, dRef); gErr == nil {
					fetchedDetails = &det
				}
			}
		}
	}

	var releaseEscrow struct {
		escrowID   uuid.UUID
		merchantID uuid.UUID
		disputeID  uuid.UUID
		outcome    string
	}

	err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		d, err := q.LockDisputeByProviderRef(ctx, walletdb.LockDisputeByProviderRefParams{
			ProviderCode:       pCode,
			ProviderDisputeRef: dRef,
		})
		if err != nil {
			return err
		}

		evLower := strings.ToLower(strings.TrimSpace(evt.EventType))
		// Explicit financial-only events (funds withheld / returned / fee / deadline updated).
		if strings.HasSuffix(evLower, ".funds_withheld") || evt.FundsWithheld {
			whAmt := evt.WithheldAmount
			if whAmt <= 0 {
				whAmt = evt.Amount
			}
			if whAmt <= 0 {
				whAmt = d.Amount
			}
			if _, err := s.applyWithholdTx(ctx, tx, q, d, whAmt, "wh-ev-"+evID, "provider_webhook", "provider:"+pCode, "wh:"+evID); err != nil {
				return err
			}
		}
		if evt.FeeAmount > 0 && (strings.HasSuffix(evLower, ".fee_charged") || d.FeeAmount == 0) {
			if _, err := s.applyFeeTx(ctx, tx, q, d, evt.FeeAmount, "wh-fee-"+evID, "provider_webhook", "provider:"+pCode, "wh:"+evID); err != nil {
				return err
			}
		}
		if evt.DeadlineAt != nil && (strings.HasSuffix(evLower, ".deadline_updated") || !d.PrimaryDeadlineAt.Valid || !d.PrimaryDeadlineAt.Time.Equal(*evt.DeadlineAt)) {
			if _, err := s.CreateOrUpdateDeadlineTx(ctx, tx, q, d, "merchant_evidence", "provider_webhook", *evt.DeadlineAt, "UTC", s.defaultWarningLeadMinutes, evt.Metadata); err != nil {
				return err
			}
		}
		if strings.HasSuffix(evLower, ".funds_returned") {
			retAmt := evt.ReturnedAmount
			if retAmt <= 0 {
				retAmt = evt.Amount
			}
			if retAmt <= 0 {
				retAmt = d.WonAmount
			}
			if retAmt <= 0 {
				retAmt = d.Amount
			}
			if _, err := s.applyWonReturnTx(ctx, tx, q, d, retAmt, "wh-ret-"+evID, "provider_webhook", "provider:"+pCode, "wh:"+evID); err != nil {
				return err
			}
		}

		// Reload in case withhold/fee/deadline modified row version.
		d, err = q.LockDisputeByID(ctx, d.ID)
		if err != nil {
			return err
		}

		nextStatus := mapProviderStatusToInternal(evt.Status, Category(d.DisputeCategory))
		// Ignore backward/out-of-order status events cleanly instead of regressing terminal or further-progressed states!
		if isBackwardEvent(Status(d.Status), nextStatus, evLower) {
			if fetchedDetails != nil {
				authStatus := mapProviderStatusToInternal(fetchedDetails.Status, Category(d.DisputeCategory))
				if authStatus != Status(d.Status) && !isBackwardEvent(Status(d.Status), authStatus, "") {
					_, _ = s.createReconExceptionTx(ctx, q, &d.ID, &d.MerchantID, pCode, dRef, "out_of_order_event", "medium", map[string]any{"internal": d.Status}, map[string]any{"provider_lookup": fetchedDetails.Status, "webhook": evt.EventType}, "ooo:"+evID)
				}
			}
			_, _ = appendHistoryTx(ctx, q, d.ID, d.MerchantID, "dispute.webhook.ignored_out_of_order", d.Status, d.Status, "provider", pCode, "", fmt.Sprintf("ignored out-of-order event %s (target=%s)", evt.EventType, nextStatus), map[string]any{"event_id": evID}, "wh:"+evID)
			return q.UpdateDisputeProviderEventProcessed(ctx, walletdb.UpdateDisputeProviderEventProcessedParams{
				ID:              provEvRow.ID,
				DisputeID:       &d.ID,
				ProcessedStatus: "IGNORED_OUT_OF_ORDER",
			})
		}

		// Apply verified lifecycle/outcome transition.
		switch nextStatus {
		case StatusWon, StatusPartiallyWon:
			wonAmt := evt.ReturnedAmount
			if wonAmt <= 0 && nextStatus == StatusWon {
				wonAmt = d.Amount
			}
			if wonAmt <= 0 && evt.Amount > 0 {
				wonAmt = evt.Amount
			}
			finSt := d.FinancialStatus
			if finSt == string(FinNone) || finSt == string(FinWithheld) {
				finSt = string(FinReturnPend) // Explicit separation: outcome=WON while returned settlement is tracked separately!
			}
			now := s.nowUTC()
			upd, uErr := q.UpdateDisputeLifecycle(ctx, walletdb.UpdateDisputeLifecycleParams{
				Status:                string(nextStatus),
				Outcome:               string(nextStatus),
				OutcomeSource:         string(SourceProviderWebhook),
				FinancialStatus:       finSt,
				WonAmount:             wonAmt,
				LostAmount:            d.LostAmount,
				FeeAmount:             d.FeeAmount,
				PrimaryDeadlineAt:     d.PrimaryDeadlineAt,
				PrimaryDeadlineSource: d.PrimaryDeadlineSource,
				ProviderMetadata:      d.ProviderMetadata,
				ResolutionReason:      cmpStr(evt.ReasonDescription, "provider confirmed "+string(nextStatus)),
				ResolutionRef:         evID,
				ResolvedAt:            pgTimestampOrNull(&now),
				ClosedAt:              d.ClosedAt,
				ID:                    d.ID,
				ExpectedVersion:       d.Version,
			})
			if uErr != nil {
				return uErr
			}
			d = upd
			_ = q.MarkDisputeDeadlinesSatisfied(ctx, d.ID)
			if strings.HasSuffix(evLower, ".won") && evt.ReturnedAmount > 0 {
				if _, err := s.applyWonReturnTx(ctx, tx, q, d, evt.ReturnedAmount, "wh-won-ret-"+evID, "provider_webhook", "provider:"+pCode, "wh:"+evID); err != nil {
					return err
				}
			}
			outEvt := walletevents.DisputeWon
			if nextStatus == StatusPartiallyWon {
				outEvt = walletevents.DisputePartiallyWon
			}
			_ = enqueueDisputeOutboxTx(ctx, q, outEvt, d, nil, d.ResolutionReason, "wh:"+evID, "")
			metricDisputeOutcomesTotal.WithLabelValues(string(nextStatus), string(SourceProviderWebhook), pCode).Inc()
			metricResolutionDuration.WithLabelValues(string(nextStatus), d.DisputeCategory).Observe(now.Sub(d.CreatedAt).Seconds())
			if d.EscrowID != nil && nextStatus == StatusWon {
				releaseEscrow.escrowID = *d.EscrowID
				releaseEscrow.merchantID = d.MerchantID
				releaseEscrow.disputeID = d.ID
				releaseEscrow.outcome = string(nextStatus)
			}

		case StatusLost:
			now := s.nowUTC()
			upd, uErr := q.UpdateDisputeLifecycle(ctx, walletdb.UpdateDisputeLifecycleParams{
				Status:                string(StatusLost),
				Outcome:               string(OutcomeLost),
				OutcomeSource:         string(SourceProviderWebhook),
				FinancialStatus:       d.FinancialStatus,
				WonAmount:             d.WonAmount,
				LostAmount:            d.LostAmount,
				FeeAmount:             d.FeeAmount,
				PrimaryDeadlineAt:     d.PrimaryDeadlineAt,
				PrimaryDeadlineSource: d.PrimaryDeadlineSource,
				ProviderMetadata:      d.ProviderMetadata,
				ResolutionReason:      cmpStr(evt.ReasonDescription, "provider confirmed dispute lost"),
				ResolutionRef:         evID,
				ResolvedAt:            pgTimestampOrNull(&now),
				ClosedAt:              d.ClosedAt,
				ID:                    d.ID,
				ExpectedVersion:       d.Version,
			})
			if uErr != nil {
				return uErr
			}
			d = upd
			_ = q.MarkDisputeDeadlinesSatisfied(ctx, d.ID)
			lossAmt := evt.Amount
			if lossAmt <= 0 {
				lossAmt = d.Amount
			}
			if _, existingLoss, _ := sumActiveWithheldTx(ctx, q, d.ID); existingLoss == 0 {
				if _, err := s.applyLossTx(ctx, tx, q, d, lossAmt, "wh-loss-"+evID, "provider_webhook", "provider:"+pCode, "wh:"+evID); err != nil && !errors.Is(err, ErrDisputeAlreadySettled) {
					return err
				}
			}
			_ = enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeLost, d, nil, d.ResolutionReason, "wh:"+evID, "")
			metricDisputeOutcomesTotal.WithLabelValues(string(OutcomeLost), string(SourceProviderWebhook), pCode).Inc()
			metricResolutionDuration.WithLabelValues(string(OutcomeLost), d.DisputeCategory).Observe(now.Sub(d.CreatedAt).Seconds())

		case StatusWithdrawn:
			now := s.nowUTC()
			upd, uErr := q.UpdateDisputeLifecycle(ctx, walletdb.UpdateDisputeLifecycleParams{
				Status:                string(StatusWithdrawn),
				Outcome:               string(OutcomeWithdrawn),
				OutcomeSource:         string(SourceProviderWebhook),
				FinancialStatus:       d.FinancialStatus,
				WonAmount:             d.WonAmount,
				LostAmount:            d.LostAmount,
				FeeAmount:             d.FeeAmount,
				PrimaryDeadlineAt:     d.PrimaryDeadlineAt,
				PrimaryDeadlineSource: d.PrimaryDeadlineSource,
				ProviderMetadata:      d.ProviderMetadata,
				ResolutionReason:      "provider confirmed dispute withdrawn",
				ResolutionRef:         evID,
				ResolvedAt:            pgTimestampOrNull(&now),
				ClosedAt:              d.ClosedAt,
				ID:                    d.ID,
				ExpectedVersion:       d.Version,
			})
			if uErr != nil {
				return uErr
			}
			d = upd
			_ = q.MarkDisputeDeadlinesSatisfied(ctx, d.ID)
			_ = enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeWithdrawn, d, nil, "provider withdrawn", "wh:"+evID, "")

		default:
			if nextStatus != Status(d.Status) && !IsOutcomeTerminal(Status(d.Status)) {
				upd, tErr := s.transitionDisputeLockedTx(ctx, q, d, nextStatus, SourceProviderWebhook, "provider", pCode, "", evt.EventType)
				if tErr != nil {
					return tErr
				}
				if nextStatus == StatusNeedsInformation {
					_ = enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeAdditionalInfoRequested, upd, nil, cmpStr(evt.ReasonDescription, "additional information requested"), "wh:"+evID, d.Status)
				} else {
					_ = enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeStatusChanged, upd, nil, evt.EventType, "wh:"+evID, d.Status)
				}
			}
		}

		_, _ = appendHistoryTx(ctx, q, d.ID, d.MerchantID, "dispute.webhook.applied", "", d.Status, "provider", pCode, "", evt.EventType, map[string]any{"event_id": evID}, "wh:"+evID)
		return q.UpdateDisputeProviderEventProcessed(ctx, walletdb.UpdateDisputeProviderEventProcessedParams{
			ID:              provEvRow.ID,
			DisputeID:       &d.ID,
			ProcessedStatus: "APPLIED",
		})
	})
	if err != nil {
		return err
	}
	if releaseEscrow.escrowID != uuid.Nil && s.escrowHook != nil {
		_ = s.escrowHook.ReleaseEscrowRestriction(ctx, releaseEscrow.escrowID, releaseEscrow.merchantID, releaseEscrow.disputeID, "resume", "dispute won via provider webhook")
	}
	return nil
}

func isBackwardEvent(current, incoming Status, rawType string) bool {
	if current == incoming || rawType == "dispute.funds_returned" || rawType == "dispute.funds_withheld" || rawType == "dispute.fee_charged" || rawType == "dispute.deadline_updated" {
		return false
	}
	if IsOutcomeTerminal(current) {
		// Allow terminal outcomes ONLY when reconciling contradictory WON<->LOST correction via webhook if not already CLOSED.
		if current == StatusClosed {
			return true
		}
		if !IsOutcomeTerminal(incoming) {
			return true
		}
	}
	if current == StatusSubmitted && (incoming == StatusOpen || incoming == StatusEvidenceRequired || incoming == StatusEvidenceInProgress) {
		return true
	}
	if current == StatusProviderReview && (incoming == StatusOpen || incoming == StatusEvidenceRequired) {
		return true
	}
	return false
}

// WithdrawDispute concedes/withdraws an internal or supported external dispute, gated by M7 approval if configured.
func (s *Service) WithdrawDispute(
	ctx context.Context,
	actor Actor,
	disputeID uuid.UUID,
	idempotencyKey string,
	req WithdrawDisputeInput,
) (DisputeView, error) {
	if strings.TrimSpace(idempotencyKey) == "" || len(idempotencyKey) > 255 {
		return DisputeView{}, idempotency.ErrKeyRequired
	}
	var (
		gated   *approval.ApprovalRequiredError
		dLocked walletdb.Dispute
		isExt   bool
		roleLbl string
		updView DisputeView
	)
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		d, err := q.LockDisputeByID(ctx, disputeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDisputeNotFound
		}
		if err != nil {
			return err
		}
		roleLbl, err = authorizeMerchantScopeTx(ctx, q, actor, d.MerchantID, d.CustomerID, scopeFinancialAction)
		if err != nil {
			return err
		}
		if Status(d.Status) == StatusWithdrawn || Status(d.Status) == StatusClosed {
			updView = mapDisputeView(d)
			return nil
		}
		isExt = IsExternal(Category(d.DisputeCategory))
		if isExt {
			caps, err := s.registryCapabilities(ctx, d.ProviderCode)
			if err != nil {
				return err
			}
			if !caps.SupportsDisputeWithdrawal {
				return ErrCapabilityUnsupported
			}
		}

		if s.approvals != nil && !approval.IsApprovalBypassed(ctx) {
			ar, gateErr := s.approvals.CheckOrGateTx(ctx, tx, q, approval.CheckGateInput{
				MerchantID:     d.MerchantID,
				ActorID:        actor.UserID,
				OperationType:  approval.OpDisputeWithdraw,
				TargetType:     "dispute",
				TargetID:       d.ID,
				AmountMinor:    d.Amount,
				Currency:       d.Currency,
				RecipientRef:   d.ProviderDisputeRef,
				IdempotencyKey: "dispute-wd:" + idempotencyKey,
				Reason:         strings.TrimSpace(req.Reason),
				CorrelationID:  actor.CorrelationID,
				CanonicalParams: map[string]any{
					"dispute_id": d.ID,
					"reason":     strings.TrimSpace(req.Reason),
					"scenario":   req.Scenario,
				},
			})
			if gateErr != nil {
				return gateErr
			}
			if ar != nil {
				gated = ar
				return nil
			}
		}
		dLocked = d
		return nil
	})
	if err != nil {
		return DisputeView{}, err
	}
	if gated != nil {
		return DisputeView{}, gated
	}
	if updView.ID != uuid.Nil {
		return updView, nil
	}

	var provRef string
	if isExt {
		p, ok := s.providers.Get(dLocked.ProviderCode)
		if !ok {
			return DisputeView{}, provider.ErrProviderNotFound
		}
		dp, ok := p.(provider.DisputeProvider)
		if !ok {
			return DisputeView{}, ErrCapabilityUnsupported
		}
		wRes, wErr := dp.WithdrawDispute(ctx, provider.WithdrawDisputeRequest{
			DisputeID:          dLocked.ID,
			ProviderDisputeRef: dLocked.ProviderDisputeRef,
			IdempotencyKey:     idempotencyKey,
			Reason:             req.Reason,
			Scenario:           req.Scenario,
		})
		if wErr != nil {
			return DisputeView{}, wErr
		}
		provRef = wRes.ProviderRef
	}

	err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		d, err := q.LockDisputeByID(ctx, disputeID)
		if err != nil {
			return err
		}
		if Status(d.Status) == StatusWithdrawn {
			updView = mapDisputeView(d)
			return nil
		}
		now := s.nowUTC()
		src := SourceInternalReview
		if isExt {
			src = SourceProviderAPI
		}
		upd, err := q.UpdateDisputeLifecycle(ctx, walletdb.UpdateDisputeLifecycleParams{
			Status:                string(StatusWithdrawn),
			Outcome:               string(OutcomeWithdrawn),
			OutcomeSource:         string(src),
			FinancialStatus:       d.FinancialStatus,
			WonAmount:             d.WonAmount,
			LostAmount:            d.LostAmount,
			FeeAmount:             d.FeeAmount,
			PrimaryDeadlineAt:     d.PrimaryDeadlineAt,
			PrimaryDeadlineSource: d.PrimaryDeadlineSource,
			ProviderMetadata:      d.ProviderMetadata,
			ResolutionReason:      strings.TrimSpace(req.Reason),
			ResolutionRef:         cmpStr(provRef, idempotencyKey),
			ResolvedAt:            pgTimestampOrNull(&now),
			ClosedAt:              d.ClosedAt,
			ID:                    d.ID,
			ExpectedVersion:       d.Version,
		})
		if err != nil {
			return err
		}
		_ = q.MarkDisputeDeadlinesSatisfied(ctx, d.ID)
		_, _ = appendHistoryTx(ctx, q, d.ID, d.MerchantID, "dispute.withdrawn", d.Status, string(StatusWithdrawn), "operator", actor.UserID.String(), roleLbl, req.Reason, map[string]any{"provider_ref": provRef}, actor.CorrelationID)
		_ = enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeWithdrawn, upd, &actor.UserID, req.Reason, actor.CorrelationID, d.Status)
		updView = mapDisputeView(upd)
		return audit.Record(ctx, tx, audit.Event{
			Actor:   actor.UserID.String(),
			Action:  "dispute.withdraw",
			Target:  d.ID.String(),
			Details: map[string]any{"reason": req.Reason, "provider_ref": provRef},
		})
	})
	return updView, err
}

// ResolveInternalDispute resolves ONLY internal_dispute cases (strictly rejecting provider disputes/chargebacks
// so internal users can never impersonate external WON/LOST outcomes).
func (s *Service) ResolveInternalDispute(
	ctx context.Context,
	actor Actor,
	disputeID uuid.UUID,
	req ResolveInternalInput,
) (DisputeView, error) {
	outcome := Outcome(strings.ToUpper(strings.TrimSpace(req.Outcome)))
	if outcome != OutcomeResolvedInternally && outcome != OutcomeClosedWithoutAdjustment && outcome != OutcomeRefunded {
		if outcome == OutcomeWon || outcome == OutcomeLost || outcome == OutcomePartiallyWon {
			return DisputeView{}, ErrProviderOutcomeRequired
		}
		var v apperr.ValidationError
		v.Add("outcome", "internal resolution outcome must be RESOLVED_INTERNALLY, CLOSED_WITHOUT_FINANCIAL_ADJUSTMENT, or REFUNDED")
		return DisputeView{}, v.Err()
	}
	if strings.TrimSpace(req.Reason) == "" {
		var v apperr.ValidationError
		v.Add("reason", "resolution reason is required")
		return DisputeView{}, v.Err()
	}
	if err := ValidateNoSensitiveCardData(req.Reason); err != nil {
		return DisputeView{}, err
	}

	var (
		updView     DisputeView
		escrowUnblk *walletdb.Dispute
	)
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		d, err := q.LockDisputeByID(ctx, disputeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDisputeNotFound
		}
		if err != nil {
			return err
		}
		roleLabel, err := authorizeMerchantScopeTx(ctx, q, actor, d.MerchantID, d.CustomerID, scopeResolveInternal)
		if err != nil {
			return err
		}
		if IsExternal(Category(d.DisputeCategory)) {
			return ErrProviderOutcomeRequired
		}
		if Status(d.Status) == StatusClosed {
			return fmt.Errorf("%w: dispute is already closed", ErrInvalidTransition)
		}

		now := s.nowUTC()
		finStatus := d.FinancialStatus
		if outcome == OutcomeRefunded {
			finStatus = string(FinRefunded)
		}
		upd, err := q.UpdateDisputeLifecycle(ctx, walletdb.UpdateDisputeLifecycleParams{
			Status:                string(StatusClosed),
			Outcome:               string(outcome),
			OutcomeSource:         string(SourceInternalReview),
			FinancialStatus:       finStatus,
			WonAmount:             d.WonAmount,
			LostAmount:            d.LostAmount,
			FeeAmount:             d.FeeAmount,
			PrimaryDeadlineAt:     d.PrimaryDeadlineAt,
			PrimaryDeadlineSource: d.PrimaryDeadlineSource,
			ProviderMetadata:      d.ProviderMetadata,
			ResolutionReason:      strings.TrimSpace(req.Reason),
			ResolutionRef:         actor.UserID.String(),
			ResolvedAt:            pgTimestampOrNull(&now),
			ClosedAt:              pgTimestampOrNull(&now),
			ID:                    d.ID,
			ExpectedVersion:       d.Version,
		})
		if err != nil {
			return err
		}
		_ = q.MarkDisputeDeadlinesSatisfied(ctx, d.ID)
		_, _ = appendHistoryTx(ctx, q, d.ID, d.MerchantID, "dispute.resolved_internal", d.Status, string(StatusClosed), "operator", actor.UserID.String(), roleLabel, req.Reason, map[string]any{"outcome": outcome}, actor.CorrelationID)
		_ = enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeClosed, upd, &actor.UserID, req.Reason, actor.CorrelationID, d.Status)
		updView = mapDisputeView(upd)
		if upd.EscrowID != nil {
			cp := upd
			escrowUnblk = &cp
		}
		metricDisputeOutcomesTotal.WithLabelValues(string(outcome), string(SourceInternalReview), "internal").Inc()
		metricResolutionDuration.WithLabelValues(string(outcome), upd.DisputeCategory).Observe(now.Sub(upd.CreatedAt).Seconds())
		return audit.Record(ctx, tx, audit.Event{
			Actor:   actor.UserID.String(),
			Action:  "dispute.resolve.internal",
			Target:  d.ID.String(),
			Details: map[string]any{"outcome": outcome, "reason": req.Reason},
		})
	})
	if err != nil {
		return DisputeView{}, err
	}
	if escrowUnblk != nil && s.escrowHook != nil {
		_ = s.escrowHook.ReleaseEscrowRestriction(ctx, *escrowUnblk.EscrowID, escrowUnblk.MerchantID, escrowUnblk.ID, "resume", req.Reason)
	}
	return updView, nil
}

// CloseDispute closes a dispute whose substantive outcome is already resolved (`WON`, `LOST`, `WITHDRAWN`, `EXPIRED`).
func (s *Service) CloseDispute(ctx context.Context, actor Actor, disputeID uuid.UUID, reason string) (DisputeView, error) {
	var updView DisputeView
	var escrowRow *walletdb.Dispute
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		d, err := q.LockDisputeByID(ctx, disputeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDisputeNotFound
		}
		if err != nil {
			return err
		}
		roleLabel, err := authorizeMerchantScopeTx(ctx, q, actor, d.MerchantID, d.CustomerID, scopeResolveInternal)
		if err != nil {
			return err
		}
		if IsExternal(Category(d.DisputeCategory)) && d.Outcome == "" && Status(d.Status) != StatusExpired {
			return ErrProviderOutcomeRequired
		}
		upd, err := s.transitionDisputeLockedTx(ctx, q, d, StatusClosed, SourceInternalReview, "operator", actor.UserID.String(), roleLabel, cmpStr(reason, "dispute closed"))
		if err != nil {
			return err
		}
		now := s.nowUTC()
		out := upd.Outcome
		if out == "" {
			out = string(OutcomeClosedWithoutAdjustment)
		}
		outSrc := upd.OutcomeSource
		if outSrc == "" {
			outSrc = string(SourceInternalReview)
		}
		finalized, err := q.UpdateDisputeLifecycle(ctx, walletdb.UpdateDisputeLifecycleParams{
			Status:                string(StatusClosed),
			Outcome:               out,
			OutcomeSource:         outSrc,
			FinancialStatus:       upd.FinancialStatus,
			WonAmount:             upd.WonAmount,
			LostAmount:            upd.LostAmount,
			FeeAmount:             upd.FeeAmount,
			PrimaryDeadlineAt:     upd.PrimaryDeadlineAt,
			PrimaryDeadlineSource: upd.PrimaryDeadlineSource,
			ProviderMetadata:      upd.ProviderMetadata,
			ResolutionReason:      cmpStr(upd.ResolutionReason, reason),
			ResolutionRef:         upd.ResolutionRef,
			ResolvedAt:            pgTimestampOrNull(&now),
			ClosedAt:              pgTimestampOrNull(&now),
			ID:                    upd.ID,
			ExpectedVersion:       upd.Version,
		})
		if err != nil {
			return err
		}
		_ = q.MarkDisputeDeadlinesSatisfied(ctx, d.ID)
		_ = enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeClosed, finalized, &actor.UserID, reason, actor.CorrelationID, d.Status)
		updView = mapDisputeView(finalized)
		if finalized.EscrowID != nil {
			cp := finalized
			escrowRow = &cp
		}
		return nil
	})
	if err != nil {
		return DisputeView{}, err
	}
	if escrowRow != nil && s.escrowHook != nil {
		_ = s.escrowHook.ReleaseEscrowRestriction(ctx, *escrowRow.EscrowID, escrowRow.MerchantID, escrowRow.ID, "resume", reason)
	}
	return updView, nil
}

// ReopenInternalDispute reopens an eligible CLOSED internal dispute into UNDER_REVIEW via authorized ops workflow.
func (s *Service) ReopenInternalDispute(ctx context.Context, actor Actor, disputeID uuid.UUID, reason string) (DisputeView, error) {
	if strings.TrimSpace(reason) == "" {
		var v apperr.ValidationError
		v.Add("reason", "reopen reason is required")
		return DisputeView{}, v.Err()
	}
	var updView DisputeView
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		d, err := q.LockDisputeByID(ctx, disputeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDisputeNotFound
		}
		if err != nil {
			return err
		}
		roleLabel, err := authorizeMerchantScopeTx(ctx, q, actor, d.MerchantID, d.CustomerID, scopeResolveInternal)
		if err != nil {
			return err
		}
		if Status(d.Status) != StatusClosed {
			return fmt.Errorf("%w: only CLOSED internal disputes can be reopened", ErrInvalidTransition)
		}
		upd, err := s.transitionDisputeLockedTx(ctx, q, d, StatusUnderReview, SourceInternalReview, "operator", actor.UserID.String(), roleLabel, reason)
		if err != nil {
			return err
		}
		cleared, err := q.UpdateDisputeLifecycle(ctx, walletdb.UpdateDisputeLifecycleParams{
			Status:                string(StatusUnderReview),
			Outcome:               "",
			OutcomeSource:         "",
			FinancialStatus:       upd.FinancialStatus,
			WonAmount:             upd.WonAmount,
			LostAmount:            upd.LostAmount,
			FeeAmount:             upd.FeeAmount,
			PrimaryDeadlineAt:     upd.PrimaryDeadlineAt,
			PrimaryDeadlineSource: upd.PrimaryDeadlineSource,
			ProviderMetadata:      upd.ProviderMetadata,
			ResolutionReason:      "",
			ResolutionRef:         "",
			ID:                    upd.ID,
			ExpectedVersion:       upd.Version,
		})
		if err != nil {
			return err
		}
		_ = enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeStatusChanged, cleared, &actor.UserID, "reopened: "+reason, actor.CorrelationID, d.Status)
		updView = mapDisputeView(cleared)
		return nil
	})
	return updView, err
}

var _ = json.Marshal
