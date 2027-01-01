package escrow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/checkout"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/wallet"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// WorkerSummary summarizes one durable escrow & payout recovery sweep.
type WorkerSummary struct {
	ExpiredEscrows       int `json:"expired_escrows"`
	LeasesRecovered      int `json:"leases_recovered"`
	PayoutsClaimed       int `json:"payouts_claimed"`
	PayoutsProcessed     int `json:"payouts_processed"`
	UnknownLookups       int `json:"unknown_lookups"`
	ReconcileMarkedCount int `json:"requires_reconciliation_marked"`
}

// RunWorkerTick executes expiration, lease recovery, status lookup for unknown payouts,
// and safe payout dispatch without holding DB transactions across external HTTP calls.
func (s *Service) RunWorkerTick(ctx context.Context, workerID string, batchSize int) (WorkerSummary, error) {
	if workerID == "" {
		workerID = "escrow-worker-" + uuid.NewString()[:8]
	}
	if batchSize <= 0 || batchSize > 100 {
		batchSize = 25
	}
	var sum WorkerSummary

	expCount, err := s.ExpireDueEscrows(ctx, batchSize)
	if err != nil {
		return sum, fmt.Errorf("expire escrows: %w", err)
	}
	sum.ExpiredEscrows = expCount

	recRows, err := s.q().RecoverExpiredPayoutLeases(ctx, s.nowUTC())
	if err != nil {
		return sum, fmt.Errorf("recover payout leases: %w", err)
	}
	sum.LeasesRecovered = len(recRows)
	if len(recRows) > 0 {
		metricPayoutLeaseRecoveries.Add(float64(len(recRows)))
	}

	now := s.nowUTC()
	claimed, err := s.q().ClaimDuePayoutInstructions(ctx, walletdb.ClaimDuePayoutInstructionsParams{
		Now:            now,
		LeaseOwner:     workerID,
		LeaseExpiresAt: pgTime(now.Add(s.leaseDuration)),
		BatchSize:      int32(batchSize),
	})
	if err != nil {
		return sum, fmt.Errorf("claim payouts: %w", err)
	}
	sum.PayoutsClaimed = len(claimed)
	for _, po := range claimed {
		if po.Status == string(PayoutUnknown) || po.Status == string(PayoutRequiresReconciliation) {
			sum.UnknownLookups++
		}
		if _, pErr := s.executeClaimedPayout(ctx, po); pErr == nil {
			sum.PayoutsProcessed++
		}
	}
	s.refreshOperationalGauges(ctx)
	return sum, nil
}

// EscrowWorkerJob returns a jobs.Runner compatible periodic job for leader-elected execution.
func (s *Service) EscrowWorkerJob(logger *slog.Logger) func(context.Context) (any, error) {
	return func(ctx context.Context) (any, error) {
		sum, err := s.RunWorkerTick(ctx, "leader-escrow-worker", 25)
		if err != nil {
			logger.WarnContext(ctx, "escrow worker tick failed", "err", err)
		}
		return sum, err
	}
}

// ProcessPayoutInstruction claims a single payout instruction and processes or verifies it safely.
func (s *Service) ProcessPayoutInstruction(ctx context.Context, payoutID uuid.UUID, workerID string) (PayoutInstruction, error) {
	if workerID == "" {
		workerID = "api-payout-" + uuid.NewString()[:8]
	}
	now := s.nowUTC()
	po, err := s.q().ClaimPayoutInstructionByID(ctx, walletdb.ClaimPayoutInstructionByIDParams{
		ID:             payoutID,
		LeaseOwner:     workerID,
		LeaseExpiresAt: pgTime(now.Add(s.leaseDuration)),
		Now:            now,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		cur, gErr := s.q().GetPayoutInstructionByID(ctx, payoutID)
		if gErr != nil {
			return PayoutInstruction{}, ErrPayoutNotFound
		}
		return toPayout(cur), nil
	}
	if err != nil {
		return PayoutInstruction{}, err
	}
	return s.executeClaimedPayout(ctx, po)
}

func (s *Service) executeClaimedPayout(ctx context.Context, po walletdb.PayoutInstruction) (PayoutInstruction, error) {
	if po.SettlementMode == "wallet" || po.Status == string(PayoutSucceeded) || po.Status == string(PayoutCancelled) || po.Status == string(PayoutReversed) {
		return toPayout(po), nil
	}
	prov, ok := s.providers.Get(po.ProviderCode)
	if !ok {
		return s.failPayoutWithFence(ctx, po, "provider_not_found", "payout provider not registered", "invalid_request", false)
	}
	caps, err := prov.Capabilities(ctx)
	if err != nil {
		return toPayout(po), err
	}
	if !caps.SupportsPayouts {
		return s.failPayoutWithFence(ctx, po, "unsupported_capability", provider.ErrPayoutNotSupported.Error(), "invalid_request", false)
	}
	pp, ok := prov.(provider.PayoutProvider)
	if !ok {
		return s.failPayoutWithFence(ctx, po, "unsupported_capability", provider.ErrPayoutNotSupported.Error(), "invalid_request", false)
	}

	// NON-NEGOTIABLE SAFETY RULE:
	// If prior status is UNKNOWN / REQUIRES_RECONCILIATION / PENDING, or prior failure was ambiguous,
	// ALWAYS query LookupPayoutStatus BEFORE retrying CreatePayout!
	// Confirmed provider rejections (StatusFailed with definite failure classification) may retry via CreatePayout.
	needsLookup := po.Status == string(PayoutUnknown) ||
		po.Status == string(PayoutRequiresReconciliation) ||
		po.Status == string(PayoutPending) ||
		po.FailureCode == "ambiguous_payout_timeout" ||
		po.FailureCode == "lease_expired"
	if needsLookup {
		if !caps.SupportsPayoutStatusLookup {
			return s.markRequiresReconciliation(ctx, po, "lookup_unsupported", "provider does not support payout status lookup; manual reconciliation required")
		}
		start := time.Now()
		stRes, stErr := pp.LookupPayoutStatus(ctx, po.ProviderPayoutRef, po.IdempotencyKey)
		latMs := int32(time.Since(start).Milliseconds())
		if stErr == nil && stRes.Found {
			return s.applyPayoutLookupResult(ctx, po, stRes, latMs)
		}
		if stErr != nil {
			return s.markRequiresReconciliation(ctx, po, "lookup_failed", provider.RedactSensitive(stErr.Error()))
		}
		// stRes.Found == false: safe to re-attempt CreatePayout with the SAME stable idempotency key ONLY if explicitly unfound!
	}

	// Verify beneficiary is still active and KYC-verified before initiating external payout.
	ben, bErr := s.q().GetBeneficiaryByID(ctx, po.BeneficiaryID)
	if bErr != nil || ben.Status != "active" || ben.KycStatus != "verified" {
		return s.failPayoutWithFence(ctx, po, "beneficiary_ineligible", "beneficiary inactive or KYC unverified", "invalid_request", false)
	}

	attemptNum := po.AttemptCount + 1
	start := time.Now()
	res, provErr := pp.CreatePayout(ctx, provider.PayoutRequest{
		PayoutID:               po.ID,
		EscrowID:               derefUUID(po.EscrowID),
		MerchantID:             po.MerchantID,
		BeneficiaryID:          po.BeneficiaryID,
		ProviderBeneficiaryRef: po.ProviderBeneficiaryRef,
		PayoutMethod:           po.PayoutMethod,
		Amount:                 po.Amount,
		Currency:               po.Currency,
		Idempotency:            po.IdempotencyKey,
	})
	latMs := int32(time.Since(start).Milliseconds())

	if provErr != nil {
		cls, outcome, _ := provider.ClassifyError(provErr)
		if outcome == provider.OutcomeUnknownTimeout {
			return s.markPayoutUnknown(ctx, po, attemptNum, "ambiguous_payout_timeout", provider.RedactSensitive(provErr.Error()), string(cls), latMs)
		}
		retryable := provider.IsRetryable(provErr) && attemptNum < po.MaxAttempts
		return s.recordFailedPayoutAttempt(ctx, po, attemptNum, "create_payout", "", "provider_error", provider.RedactSensitive(provErr.Error()), string(cls), retryable, latMs)
	}

	switch res.Status {
	case provider.StatusSucceeded:
		return s.settlePayoutSucceeded(ctx, po, attemptNum, "create_payout", res.ProviderPayoutRef, res.Metadata, latMs)
	case provider.StatusFailed:
		return s.recordFailedPayoutAttempt(ctx, po, attemptNum, "create_payout", res.ProviderPayoutRef, cmpString(res.FailureCode, "payout_rejected"), res.FailureReason, "provider_rejected", false, latMs)
	default:
		return s.markPayoutPending(ctx, po, attemptNum, "create_payout", res.ProviderPayoutRef, res.Metadata, latMs)
	}
}

func (s *Service) applyPayoutLookupResult(ctx context.Context, po walletdb.PayoutInstruction, st provider.PayoutStatusResult, latMs int32) (PayoutInstruction, error) {
	attemptNum := po.AttemptCount + 1
	switch st.Status {
	case provider.StatusSucceeded:
		return s.settlePayoutSucceeded(ctx, po, attemptNum, "lookup_payout_status", st.ProviderPayoutRef, st.Metadata, latMs)
	case provider.StatusFailed:
		return s.recordFailedPayoutAttempt(ctx, po, attemptNum, "lookup_payout_status", st.ProviderPayoutRef, cmpString(st.FailureCode, "payout_failed"), st.FailureReason, "provider_failed", false, latMs)
	case provider.StatusPending:
		return s.markPayoutPending(ctx, po, attemptNum, "lookup_payout_status", st.ProviderPayoutRef, st.Metadata, latMs)
	default:
		return s.markRequiresReconciliation(ctx, po, "status_still_unknown", "provider payout status remained unknown after lookup")
	}
}

func (s *Service) settlePayoutSucceeded(
	ctx context.Context, po walletdb.PayoutInstruction, attemptNum int32, op, ref string, meta map[string]any, latMs int32,
) (PayoutInstruction, error) {
	var out PayoutInstruction
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		locked, err := q.LockPayoutInstructionByID(ctx, po.ID)
		if err != nil {
			return err
		}
		if locked.FencingToken != po.FencingToken {
			return ErrStaleFence
		}
		if locked.Status == string(PayoutSucceeded) {
			out = toPayout(locked)
			return nil
		}
		settleTx, err := s.wallet.WithTx(tx).SettleBeneficiaryPayout(ctx, locked.ID, locked.ProviderCode, locked.Amount, locked.Currency)
		if err != nil {
			return err
		}
		metaBytes, _ := json.Marshal(meta)
		if len(metaBytes) == 0 {
			metaBytes = []byte(`{}`)
		}
		_, _ = q.InsertPayoutAttempt(ctx, walletdb.InsertPayoutAttemptParams{
			PayoutID:          locked.ID,
			AttemptNumber:     attemptNum,
			ProviderCode:      locked.ProviderCode,
			Operation:         op,
			IdempotencyKey:    locked.IdempotencyKey,
			ProviderPayoutRef: ref,
			Status:            "succeeded",
			ResponseMetadata:  metaBytes,
			LatencyMs:         latMs,
		})
		now := s.nowUTC()
		txID := settleTx.ID
		upd, err := q.UpdatePayoutInstructionWithFence(ctx, walletdb.UpdatePayoutInstructionWithFenceParams{
			Status:            string(PayoutSucceeded),
			ProviderPayoutRef: ref,
			SettlementTxID:    &txID,
			AttemptCount:      attemptNum,
			SafeMetadata:      metaBytes,
			CompletedAt:       pgTime(now),
			ID:                locked.ID,
			FencingToken:      po.FencingToken,
		})
		if err != nil {
			return err
		}
		metricPayoutsTotal.WithLabelValues(upd.ProviderCode, upd.Currency, string(PayoutSucceeded)).Inc()
		if err := wallet.EnqueueOutbox(ctx, q, walletevents.PayoutSucceeded, upd.ID, walletevents.PayoutEvent{
			PayoutID: upd.ID, EscrowID: upd.EscrowID, MerchantID: upd.MerchantID, BeneficiaryID: upd.BeneficiaryID,
			ProviderCode: upd.ProviderCode, ProviderPayoutRef: upd.ProviderPayoutRef,
			Amount: upd.Amount, Currency: upd.Currency, Status: upd.Status,
		}); err != nil {
			return err
		}
		out = toPayout(upd)
		return nil
	})
	return out, err
}

func (s *Service) markPayoutPending(
	ctx context.Context, po walletdb.PayoutInstruction, attemptNum int32, op, ref string, meta map[string]any, latMs int32,
) (PayoutInstruction, error) {
	var out PayoutInstruction
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		locked, err := q.LockPayoutInstructionByID(ctx, po.ID)
		if err != nil {
			return err
		}
		if locked.FencingToken != po.FencingToken {
			return ErrStaleFence
		}
		metaBytes, _ := json.Marshal(meta)
		if len(metaBytes) == 0 {
			metaBytes = []byte(`{}`)
		}
		_, _ = q.InsertPayoutAttempt(ctx, walletdb.InsertPayoutAttemptParams{
			PayoutID:          locked.ID,
			AttemptNumber:     attemptNum,
			ProviderCode:      locked.ProviderCode,
			Operation:         op,
			IdempotencyKey:    locked.IdempotencyKey,
			ProviderPayoutRef: ref,
			Status:            "pending",
			ResponseMetadata:  metaBytes,
			LatencyMs:         latMs,
		})
		upd, err := q.UpdatePayoutInstructionWithFence(ctx, walletdb.UpdatePayoutInstructionWithFenceParams{
			Status:            string(PayoutPending),
			ProviderPayoutRef: ref,
			AttemptCount:      attemptNum,
			NextAttemptAt:     pgTime(s.nowUTC().Add(30 * time.Second)),
			SafeMetadata:      metaBytes,
			ID:                locked.ID,
			FencingToken:      po.FencingToken,
		})
		if err != nil {
			return err
		}
		out = toPayout(upd)
		return nil
	})
	return out, err
}

func (s *Service) markPayoutUnknown(
	ctx context.Context, po walletdb.PayoutInstruction, attemptNum int32, code, reason, cls string, latMs int32,
) (PayoutInstruction, error) {
	var out PayoutInstruction
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		locked, err := q.LockPayoutInstructionByID(ctx, po.ID)
		if err != nil {
			return err
		}
		if locked.FencingToken != po.FencingToken {
			return ErrStaleFence
		}
		_, _ = q.InsertPayoutAttempt(ctx, walletdb.InsertPayoutAttemptParams{
			PayoutID:            locked.ID,
			AttemptNumber:       attemptNum,
			ProviderCode:        locked.ProviderCode,
			Operation:           "create_payout",
			IdempotencyKey:      locked.IdempotencyKey,
			ProviderPayoutRef:   locked.ProviderPayoutRef,
			Status:              "unknown",
			ErrorCode:           code,
			ErrorMessage:        reason,
			ErrorClassification: cls,
			ResponseMetadata:    []byte(`{}`),
			LatencyMs:           latMs,
		})
		upd, err := q.UpdatePayoutInstructionWithFence(ctx, walletdb.UpdatePayoutInstructionWithFenceParams{
			Status:        string(PayoutUnknown),
			AttemptCount:  attemptNum,
			NextAttemptAt: pgTime(s.nowUTC().Add(30 * time.Second)),
			FailureCode:   code,
			FailureReason: reason,
			ID:            locked.ID,
			FencingToken:  po.FencingToken,
		})
		if err != nil {
			return err
		}
		metricPayoutUnknownOutcomes.WithLabelValues(upd.ProviderCode).Inc()
		metricPayoutsTotal.WithLabelValues(upd.ProviderCode, upd.Currency, string(PayoutUnknown)).Inc()
		out = toPayout(upd)
		return nil
	})
	return out, err
}

func (s *Service) markRequiresReconciliation(ctx context.Context, po walletdb.PayoutInstruction, code, reason string) (PayoutInstruction, error) {
	var out PayoutInstruction
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		locked, err := q.LockPayoutInstructionByID(ctx, po.ID)
		if err != nil {
			return err
		}
		if locked.FencingToken != po.FencingToken {
			return ErrStaleFence
		}
		upd, err := q.UpdatePayoutInstructionWithFence(ctx, walletdb.UpdatePayoutInstructionWithFenceParams{
			Status:        string(PayoutRequiresReconciliation),
			AttemptCount:  locked.AttemptCount,
			NextAttemptAt: pgTime(s.nowUTC().Add(2 * time.Minute)),
			FailureCode:   code,
			FailureReason: reason,
			ID:            locked.ID,
			FencingToken:  po.FencingToken,
		})
		if err != nil {
			return err
		}
		out = toPayout(upd)
		return nil
	})
	return out, err
}

func (s *Service) recordFailedPayoutAttempt(
	ctx context.Context, po walletdb.PayoutInstruction, attemptNum int32, op, ref, code, reason, cls string, retryable bool, latMs int32,
) (PayoutInstruction, error) {
	var out PayoutInstruction
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		locked, err := q.LockPayoutInstructionByID(ctx, po.ID)
		if err != nil {
			return err
		}
		if locked.FencingToken != po.FencingToken {
			return ErrStaleFence
		}
		_, _ = q.InsertPayoutAttempt(ctx, walletdb.InsertPayoutAttemptParams{
			PayoutID:            locked.ID,
			AttemptNumber:       attemptNum,
			ProviderCode:        locked.ProviderCode,
			Operation:           op,
			IdempotencyKey:      locked.IdempotencyKey,
			ProviderPayoutRef:   ref,
			Status:              "failed",
			ErrorCode:           code,
			ErrorMessage:        reason,
			ErrorClassification: cls,
			ResponseMetadata:    []byte(`{}`),
			LatencyMs:           latMs,
		})
		nextSt := PayoutFailed
		var nextAt pgtype.Timestamptz
		if retryable && int(attemptNum) < int(locked.MaxAttempts) {
			idx := min(int(attemptNum)-1, len(s.retrySchedule)-1)
			nextAt = pgTime(s.nowUTC().Add(s.retrySchedule[idx]))
			metricPayoutRetries.WithLabelValues(locked.ProviderCode, "scheduled").Inc()
		}
		upd, err := q.UpdatePayoutInstructionWithFence(ctx, walletdb.UpdatePayoutInstructionWithFenceParams{
			Status:            string(nextSt),
			ProviderPayoutRef: ref,
			AttemptCount:      attemptNum,
			NextAttemptAt:     nextAt,
			FailureCode:       code,
			FailureReason:     reason,
			ID:                locked.ID,
			FencingToken:      po.FencingToken,
		})
		if err != nil {
			return err
		}
		metricPayoutsTotal.WithLabelValues(upd.ProviderCode, upd.Currency, string(PayoutFailed)).Inc()
		_ = wallet.EnqueueOutbox(ctx, q, walletevents.PayoutFailed, upd.ID, walletevents.PayoutEvent{
			PayoutID: upd.ID, EscrowID: upd.EscrowID, MerchantID: upd.MerchantID, BeneficiaryID: upd.BeneficiaryID,
			ProviderCode: upd.ProviderCode, ProviderPayoutRef: upd.ProviderPayoutRef,
			Amount: upd.Amount, Currency: upd.Currency, Status: upd.Status, FailureCode: code, FailureReason: reason,
		})
		out = toPayout(upd)
		return nil
	})
	return out, err
}

func (s *Service) failPayoutWithFence(ctx context.Context, po walletdb.PayoutInstruction, code, reason, cls string, retryable bool) (PayoutInstruction, error) {
	return s.recordFailedPayoutAttempt(ctx, po, po.AttemptCount+1, "validate_payout", po.ProviderPayoutRef, code, reason, cls, retryable, 0)
}

// RetryPayout safely requests retry (or status verification if UNKNOWN/REQUIRES_RECONCILIATION)
// for a failed or ambiguous payout instruction.
func (s *Service) RetryPayout(ctx context.Context, callerID uuid.UUID, isOps bool, payoutID uuid.UUID) (PayoutInstruction, error) {
	cur, err := s.q().GetPayoutInstructionByID(ctx, payoutID)
	if errors.Is(err, pgx.ErrNoRows) {
		return PayoutInstruction{}, ErrPayoutNotFound
	}
	if err != nil {
		return PayoutInstruction{}, err
	}
	if !isOps && cur.MerchantID != callerID {
		return PayoutInstruction{}, ErrPayoutNotFound
	}
	if cur.Status == string(PayoutNotStarted) && cur.ApprovalRequestID != nil {
		return PayoutInstruction{}, ErrPayoutAwaitingApproval
	}
	if cur.SettlementMode != "provider_payout" || cur.Status == string(PayoutSucceeded) || cur.Status == string(PayoutCancelled) || cur.Status == string(PayoutReversed) {
		return PayoutInstruction{}, ErrPayoutNotRetryable
	}
	if cur.Status == string(PayoutFailed) || cur.Status == string(PayoutUnknown) || cur.Status == string(PayoutRequiresReconciliation) {
		if _, err := s.q().RequestPayoutRetry(ctx, walletdb.RequestPayoutRetryParams{
			Now: s.nowUTC(),
			ID:  cur.ID,
		}); err != nil {
			return PayoutInstruction{}, err
		}
	}
	return s.ProcessPayoutInstruction(ctx, cur.ID, "manual-retry:"+callerID.String())
}

// HandleProviderWebhook handles verified inbound payout and refund webhook events
// forwarded from cmd/webhook over NATS RPC.
func (s *Service) HandleProviderWebhook(ctx context.Context, evt provider.WebhookEvent) error {
	switch evt.ObjectType {
	case "payout":
		return s.handlePayoutWebhook(ctx, evt)
	case "refund":
		return s.handleRefundWebhook(ctx, evt)
	default:
		return nil
	}
}

func (s *Service) handlePayoutWebhook(ctx context.Context, evt provider.WebhookEvent) error {
	return s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		po, err := q.LockPayoutInstructionByProviderRef(ctx, walletdb.LockPayoutInstructionByProviderRefParams{
			ProviderCode:      evt.Provider,
			ProviderPayoutRef: evt.ProviderReference,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			if pid, ok := trailingUUID(evt.ProviderReference); ok {
				po, err = q.LockPayoutInstructionByID(ctx, pid)
			}
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPayoutNotFound
		}
		if err != nil {
			return err
		}

		if po.Status == string(PayoutReversed) || po.Status == string(PayoutCancelled) {
			return nil
		}
		if po.Status == string(PayoutSucceeded) && evt.Status != "REVERSED" {
			return nil
		}

		now := s.nowUTC()
		switch evt.Status {
		case provider.StatusSucceeded:
			if evt.Amount > 0 && (evt.Amount != po.Amount || (evt.Currency != "" && evt.Currency != po.Currency)) {
				return checkout.ErrAmountMismatch
			}
			settleTx, err := s.wallet.WithTx(tx).SettleBeneficiaryPayout(ctx, po.ID, po.ProviderCode, po.Amount, po.Currency)
			if err != nil {
				return err
			}
			txID := settleTx.ID
			_, _ = q.InsertPayoutAttempt(ctx, walletdb.InsertPayoutAttemptParams{
				PayoutID:          po.ID,
				AttemptNumber:     maxInt32(1, po.AttemptCount),
				ProviderCode:      evt.Provider,
				Operation:         "webhook_update",
				IdempotencyKey:    po.IdempotencyKey,
				ProviderPayoutRef: evt.ProviderReference,
				Status:            "succeeded",
				ResponseMetadata:  []byte(`{"webhook":true}`),
			})
			upd, err := q.UpdatePayoutInstructionWithFence(ctx, walletdb.UpdatePayoutInstructionWithFenceParams{
				Status:            string(PayoutSucceeded),
				ProviderPayoutRef: evt.ProviderReference,
				SettlementTxID:    &txID,
				AttemptCount:      po.AttemptCount,
				CompletedAt:       pgTime(now),
				ID:                po.ID,
				FencingToken:      po.FencingToken,
			})
			if err != nil {
				return err
			}
			metricPayoutsTotal.WithLabelValues(upd.ProviderCode, upd.Currency, string(PayoutSucceeded)).Inc()
			return wallet.EnqueueOutbox(ctx, q, walletevents.PayoutSucceeded, upd.ID, walletevents.PayoutEvent{
				PayoutID: upd.ID, EscrowID: upd.EscrowID, MerchantID: upd.MerchantID, BeneficiaryID: upd.BeneficiaryID,
				ProviderCode: upd.ProviderCode, ProviderPayoutRef: upd.ProviderPayoutRef,
				Amount: upd.Amount, Currency: upd.Currency, Status: upd.Status,
			})
		case provider.StatusFailed:
			_, _ = q.InsertPayoutAttempt(ctx, walletdb.InsertPayoutAttemptParams{
				PayoutID:          po.ID,
				AttemptNumber:     maxInt32(1, po.AttemptCount),
				ProviderCode:      evt.Provider,
				Operation:         "webhook_update",
				IdempotencyKey:    po.IdempotencyKey,
				ProviderPayoutRef: evt.ProviderReference,
				Status:            "failed",
				ErrorCode:         evt.FailureCode,
				ErrorMessage:      evt.FailureReason,
				ResponseMetadata:  []byte(`{"webhook":true}`),
			})
			upd, err := q.UpdatePayoutInstructionWithFence(ctx, walletdb.UpdatePayoutInstructionWithFenceParams{
				Status:            string(PayoutFailed),
				ProviderPayoutRef: evt.ProviderReference,
				AttemptCount:      po.AttemptCount,
				FailureCode:       evt.FailureCode,
				FailureReason:     evt.FailureReason,
				ID:                po.ID,
				FencingToken:      po.FencingToken,
			})
			if err != nil {
				return err
			}
			metricPayoutsTotal.WithLabelValues(upd.ProviderCode, upd.Currency, string(PayoutFailed)).Inc()
			return wallet.EnqueueOutbox(ctx, q, walletevents.PayoutFailed, upd.ID, walletevents.PayoutEvent{
				PayoutID: upd.ID, EscrowID: upd.EscrowID, MerchantID: upd.MerchantID, BeneficiaryID: upd.BeneficiaryID,
				ProviderCode: upd.ProviderCode, ProviderPayoutRef: upd.ProviderPayoutRef,
				Amount: upd.Amount, Currency: upd.Currency, Status: upd.Status, FailureCode: evt.FailureCode, FailureReason: evt.FailureReason,
			})
		case "REVERSED":
			if po.Status != string(PayoutSucceeded) {
				return nil
			}
			revTx, err := s.wallet.WithTx(tx).CompensateReversedPayout(ctx, po.ID, po.ProviderCode, po.Amount, po.Currency)
			if err != nil {
				return err
			}
			revID := revTx.ID
			_, _ = q.InsertPayoutAttempt(ctx, walletdb.InsertPayoutAttemptParams{
				PayoutID:          po.ID,
				AttemptNumber:     po.AttemptCount + 1,
				ProviderCode:      evt.Provider,
				Operation:         "webhook_update",
				IdempotencyKey:    po.IdempotencyKey,
				ProviderPayoutRef: evt.ProviderReference,
				Status:            "reversed",
				ErrorCode:         evt.FailureCode,
				ErrorMessage:      evt.FailureReason,
				ResponseMetadata:  []byte(`{"webhook":true}`),
			})
			upd, err := q.UpdatePayoutInstructionWithFence(ctx, walletdb.UpdatePayoutInstructionWithFenceParams{
				Status:        string(PayoutReversed),
				ReversalTxID:  &revID,
				AttemptCount:  po.AttemptCount + 1,
				FailureCode:   evt.FailureCode,
				FailureReason: evt.FailureReason,
				ID:            po.ID,
				FencingToken:  po.FencingToken,
			})
			if err != nil {
				return err
			}
			metricPayoutsTotal.WithLabelValues(upd.ProviderCode, upd.Currency, string(PayoutReversed)).Inc()
			return wallet.EnqueueOutbox(ctx, q, walletevents.PayoutReversed, upd.ID, walletevents.PayoutEvent{
				PayoutID: upd.ID, EscrowID: upd.EscrowID, MerchantID: upd.MerchantID, BeneficiaryID: upd.BeneficiaryID,
				ProviderCode: upd.ProviderCode, ProviderPayoutRef: upd.ProviderPayoutRef,
				Amount: upd.Amount, Currency: upd.Currency, Status: upd.Status, FailureCode: evt.FailureCode, FailureReason: evt.FailureReason,
			})
		}
		return nil
	})
}

func (s *Service) handleRefundWebhook(ctx context.Context, evt provider.WebhookEvent) error {
	return s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		var rf walletdb.EscrowRefund
		err := tx.QueryRow(ctx, `SELECT * FROM escrow_refunds WHERE provider_code = $1 AND provider_refund_ref = $2 FOR UPDATE`, evt.Provider, evt.ProviderReference).
			Scan(&rf.ID, &rf.EscrowID, &rf.MerchantID, &rf.PaymentID, &rf.Amount, &rf.Currency, &rf.RefundType, &rf.DestinationType,
				&rf.DestinationWalletID, &rf.ProviderCode, &rf.ProviderRefundRef, &rf.Status, &rf.ReserveTxID, &rf.SettleTxID,
				&rf.FailureCode, &rf.FailureReason, &rf.LeaseOwner, &rf.LeaseExpiresAt, &rf.FencingToken, &rf.NextAttemptAt,
				&rf.AttemptCount, &rf.ActorType, &rf.ActorID, &rf.Reason, &rf.IdempotencyKey, &rf.CreatedAt, &rf.UpdatedAt, &rf.CompletedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if rf.Status == string(RefundSucceeded) || rf.Status == string(RefundFailed) {
			return nil
		}
		lockedE, err := q.LockEscrowByID(ctx, rf.EscrowID)
		if err != nil {
			return err
		}
		if evt.Status == provider.StatusSucceeded {
			settleTx, err := s.wallet.WithTx(tx).SettleEscrowProviderRefund(ctx, lockedE.ID, rf.ID, rf.ProviderCode, rf.Amount, rf.Currency)
			if err != nil {
				return err
			}
			stID := settleTx.ID
			_, err = q.UpdateEscrowRefundState(ctx, walletdb.UpdateEscrowRefundStateParams{
				Status:            string(RefundSucceeded),
				ProviderRefundRef: evt.ProviderReference,
				SettleTxID:        &stID,
				AttemptCount:      rf.AttemptCount,
				CompletedAt:       pgTime(s.nowUTC()),
				ID:                rf.ID,
				FencingToken:      rf.FencingToken,
			})
			if err != nil {
				return err
			}
			newRefunded := lockedE.RefundedAmount + rf.Amount
			newPending := max64(0, lockedE.PendingRefundAmount-rf.Amount)
			newRem := lockedE.FundedAmount - lockedE.ReleasedAmount - newRefunded - lockedE.PendingReleaseAmount - newPending
			nextStatus := string(StatePartiallyRefunded)
			if newRem == 0 {
				nextStatus = string(StateRefunded)
			}
			_, err = q.UpdateEscrowFundingState(ctx, walletdb.UpdateEscrowFundingStateParams{
				Status:               nextStatus,
				FundedAmount:         lockedE.FundedAmount,
				HeldAmount:           lockedE.HeldAmount,
				ReleasedAmount:       lockedE.ReleasedAmount,
				RefundedAmount:       newRefunded,
				PendingReleaseAmount: lockedE.PendingReleaseAmount,
				PendingRefundAmount:  newPending,
				ID:                   lockedE.ID,
			})
			return err
		}
		if evt.Status == provider.StatusFailed {
			var dummy RefundResult
			return s.compensateRefundFailureTx(ctx, tx, q, lockedE, rf, rf.FencingToken, evt.FailureCode, evt.FailureReason, &dummy)
		}
		return nil
	})
}

// GetPayoutDetail retrieves a payout instruction and its attempt history enforcing tenant isolation.
func (s *Service) GetPayoutDetail(ctx context.Context, callerID uuid.UUID, isOps bool, payoutID uuid.UUID) (PayoutInstruction, []PayoutAttempt, error) {
	po, err := s.q().GetPayoutInstructionByID(ctx, payoutID)
	if errors.Is(err, pgx.ErrNoRows) {
		return PayoutInstruction{}, nil, ErrPayoutNotFound
	}
	if err != nil {
		return PayoutInstruction{}, nil, err
	}
	if !isOps && po.MerchantID != callerID {
		return PayoutInstruction{}, nil, ErrPayoutNotFound
	}
	atts, err := s.q().ListPayoutAttempts(ctx, po.ID)
	if err != nil {
		return PayoutInstruction{}, nil, err
	}
	outAtts := make([]PayoutAttempt, len(atts))
	for i, a := range atts {
		outAtts[i] = toPayoutAttempt(a)
	}
	return toPayout(po), outAtts, nil
}

// ListPayouts lists payout instructions filtered by merchant/escrow/beneficiary/status.
func (s *Service) ListPayouts(ctx context.Context, callerID uuid.UUID, isOps bool, escrowID, beneficiaryID *uuid.UUID, status string, limit int) ([]PayoutInstruction, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	var hasMerch bool
	var merchID uuid.UUID
	if !isOps {
		hasMerch = true
		merchID = callerID
	}
	var hasEsc, hasBen bool
	var eid, bid uuid.UUID
	if escrowID != nil && *escrowID != uuid.Nil {
		hasEsc = true
		eid = *escrowID
	}
	if beneficiaryID != nil && *beneficiaryID != uuid.Nil {
		hasBen = true
		bid = *beneficiaryID
	}
	rows, err := s.reportsQ().ListPayoutInstructions(ctx, walletdb.ListPayoutInstructionsParams{
		HasMerchant:    hasMerch,
		MerchantID:     merchID,
		HasEscrow:      hasEsc,
		EscrowID:       eid,
		HasBeneficiary: hasBen,
		BeneficiaryID:  bid,
		Status:         strings.ToUpper(strings.TrimSpace(status)),
		PageSize:       int32(limit),
	})
	if err != nil {
		return nil, err
	}
	out := make([]PayoutInstruction, len(rows))
	for i, r := range rows {
		out[i] = toPayout(r)
	}
	return out, nil
}

// GetOperationalSummary returns merchant/platform escrow & payout summaries + reconciliation status.
func (s *Service) GetOperationalSummary(ctx context.Context, callerID uuid.UUID, isOps bool, currency string) (map[string]any, error) {
	var hasMerch bool
	var merchID uuid.UUID
	if !isOps {
		hasMerch = true
		merchID = callerID
	}
	sum, err := s.reportsQ().GetEscrowSummaryMetrics(ctx, walletdb.GetEscrowSummaryMetricsParams{
		HasMerchant: hasMerch,
		MerchantID:  merchID,
		Currency:    strings.ToUpper(strings.TrimSpace(currency)),
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"summary": sum,
	}, nil
}

// TriggerReconciliation runs full wallet + escrow double-entry ledger reconciliation (ops/admin only).
func (s *Service) TriggerReconciliation(ctx context.Context) (wallet.Reconciliation, error) {
	rec, err := s.store.Reconcile(ctx)
	s.refreshOperationalGauges(ctx)
	if err == nil {
		for _, d := range rec.Discrepancies {
			metricEscrowReconciliationMismatches.WithLabelValues(d.Check).Inc()
			if strings.Contains(d.Check, "balance") || strings.Contains(d.Check, "invariant") || strings.Contains(d.Check, "ledger") {
				metricEscrowLedgerInvariantFailures.WithLabelValues(d.Check).Inc()
			}
		}
	}
	return rec, err
}

func trailingUUID(ref string) (uuid.UUID, bool) {
	idx := strings.LastIndex(ref, "_")
	if idx < 0 || idx+1 >= len(ref) {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(ref[idx+1:])
	if err != nil || id == uuid.Nil {
		return uuid.Nil, false
	}
	return id, true
}

func maxInt32(a, b int32) int32 {
	if a > b {
		return a
	}
	return b
}
