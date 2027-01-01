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
	"github.com/fiston-user/payments/internal/wallet"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func resolveMerchantWalletTx(ctx context.Context, tx pgx.Tx, d walletdb.Dispute) (uuid.UUID, error) {
	if d.PaymentID != nil {
		var wID uuid.UUID
		err := tx.QueryRow(ctx, `SELECT merchant_wallet_id FROM payments WHERE id = $1`, *d.PaymentID).Scan(&wID)
		if err == nil && wID != uuid.Nil {
			return wID, nil
		}
	}
	if d.EscrowID != nil {
		var wID uuid.UUID
		err := tx.QueryRow(ctx, `SELECT merchant_wallet_id FROM escrow_arrangements WHERE id = $1`, *d.EscrowID).Scan(&wID)
		if err == nil && wID != uuid.Nil {
			return wID, nil
		}
	}
	var wID uuid.UUID
	err := tx.QueryRow(ctx, `
		SELECT id FROM accounts WHERE kind = 'wallet' AND owner_id = $1 AND currency = $2 ORDER BY created_at ASC LIMIT 1
	`, d.MerchantID, d.Currency).Scan(&wID)
	if err != nil {
		return uuid.Nil, fmt.Errorf("merchant wallet for %s (%s): %w", d.MerchantID, d.Currency, err)
	}
	return wID, nil
}

func sumActiveWithheldTx(ctx context.Context, q *walletdb.Queries, disputeID uuid.UUID) (withheldRemaining int64, lossPosted int64, err error) {
	adjs, err := q.ListDisputeAdjustmentsByDispute(ctx, disputeID)
	if err != nil {
		return 0, 0, err
	}
	for _, a := range adjs {
		if a.Status != "POSTED" {
			continue
		}
		switch a.AdjustmentType {
		case "WITHHOLD":
			withheldRemaining += a.Amount
		case "WON_RETURN":
			if a.UsesWithheld {
				withheldRemaining -= a.Amount
			}
		case "LOSS_DEBIT":
			lossPosted += a.Amount
			if a.UsesWithheld {
				withheldRemaining -= a.Amount
			}
		}
	}
	if withheldRemaining < 0 {
		withheldRemaining = 0
	}
	return withheldRemaining, lossPosted, nil
}

// applyWithholdTx records verified temporary fund withholding in the single double-entry ledger
// without ever driving a merchant wallet below zero.
func (s *Service) applyWithholdTx(
	ctx context.Context,
	tx pgx.Tx,
	q *walletdb.Queries,
	d walletdb.Dispute,
	amount int64,
	idemKey, source, actorID, corrID string,
) (walletdb.DisputeFinancialAdjustment, error) {
	if existing, err := q.GetDisputeAdjustmentByIdempotencyKey(ctx, idemKey); err == nil {
		return existing, nil
	}
	mWallet, err := resolveMerchantWalletTx(ctx, tx, d)
	if err != nil {
		return walletdb.DisputeFinancialAdjustment{}, err
	}
	adjID := uuid.New()
	txSvc := s.wallet.WithTx(tx)
	ledgerTx, err := txSvc.PostDisputeWithhold(ctx, d.ID, adjID, mWallet, amount, d.Currency)
	if errors.Is(err, wallet.ErrInsufficientFunds) {
		adj, cErr := q.CreateDisputeAdjustment(ctx, walletdb.CreateDisputeAdjustmentParams{
			DisputeID:      d.ID,
			MerchantID:     d.MerchantID,
			AdjustmentType: "WITHHOLD",
			Status:         "REQUIRES_RECONCILIATION",
			Source:         source,
			Amount:         amount,
			Currency:       d.Currency,
			UsesWithheld:   true,
			IdempotencyKey: idemKey,
			FailureCode:    "insufficient_merchant_balance",
			FailureReason:  err.Error(),
			ActorID:        actorID,
			Metadata:       []byte(`{"requires_manual_collection": true}`),
		})
		if cErr != nil {
			return adj, cErr
		}
		_, _ = s.createReconExceptionTx(ctx, q, &d.ID, &d.MerchantID, d.ProviderCode, d.ProviderDisputeRef, "insufficient_merchant_balance", "critical", map[string]any{"required_withhold": amount, "currency": d.Currency}, map[string]any{"error": err.Error()}, "withhold:"+idemKey)
		_, _ = tx.Exec(ctx, `UPDATE disputes SET financial_status = 'REQUIRES_RECONCILIATION', status = 'REQUIRES_RECONCILIATION', version = version + 1, updated_at = now() WHERE id = $1`, d.ID)
		_ = enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeReconciliationRequired, d, nil, "insufficient merchant balance for withhold", corrID, "")
		return adj, nil
	}
	if err != nil {
		return walletdb.DisputeFinancialAdjustment{}, err
	}

	adj, err := q.CreateDisputeAdjustment(ctx, walletdb.CreateDisputeAdjustmentParams{
		DisputeID:      d.ID,
		MerchantID:     d.MerchantID,
		AdjustmentType: "WITHHOLD",
		Status:         "POSTED",
		Source:         source,
		Amount:         amount,
		Currency:       d.Currency,
		UsesWithheld:   true,
		LedgerTxID:     &ledgerTx.ID,
		IdempotencyKey: idemKey,
		ActorID:        actorID,
		Metadata:       []byte(`{}`),
	})
	if err != nil {
		return adj, err
	}
	_, _ = tx.Exec(ctx, `UPDATE disputes SET financial_status = 'WITHHELD', version = version + 1, updated_at = now() WHERE id = $1`, d.ID)
	metricDisputeFinancialAmount.WithLabelValues("WITHHOLD", d.Currency).Add(float64(amount))
	_ = enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeAdjustmentCompleted, d, nil, "withhold posted", corrID, "")
	return adj, nil
}

// applyLossTx posts a confirmed chargeback debit, consuming prior withheld funds first
// so merchants are NEVER double-debited across withhold + loss.
func (s *Service) applyLossTx(
	ctx context.Context,
	tx pgx.Tx,
	q *walletdb.Queries,
	d walletdb.Dispute,
	amount int64,
	idemKey, source, actorID, corrID string,
) (walletdb.DisputeFinancialAdjustment, error) {
	if existing, err := q.GetDisputeAdjustmentByIdempotencyKey(ctx, idemKey); err == nil {
		return existing, nil
	}
	withheldRemaining, lossAlreadyPosted, err := sumActiveWithheldTx(ctx, q, d.ID)
	if err != nil {
		return walletdb.DisputeFinancialAdjustment{}, err
	}
	if lossAlreadyPosted+amount > d.Amount {
		_, _ = s.createReconExceptionTx(ctx, q, &d.ID, &d.MerchantID, d.ProviderCode, d.ProviderDisputeRef, "duplicate_adjustment", "high", map[string]any{"max_dispute_amount": d.Amount, "already_posted": lossAlreadyPosted}, map[string]any{"requested_loss": amount}, "dup-loss:"+idemKey)
		return walletdb.DisputeFinancialAdjustment{}, ErrDisputeAlreadySettled
	}

	mWallet, err := resolveMerchantWalletTx(ctx, tx, d)
	if err != nil {
		return walletdb.DisputeFinancialAdjustment{}, err
	}
	usesWithheld := withheldRemaining >= amount
	adjID := uuid.New()
	txSvc := s.wallet.WithTx(tx)
	ledgerTx, err := txSvc.PostDisputeLossDebit(ctx, d.ID, adjID, mWallet, d.ProviderCode, amount, d.Currency, usesWithheld)
	if errors.Is(err, wallet.ErrInsufficientFunds) {
		adj, cErr := q.CreateDisputeAdjustment(ctx, walletdb.CreateDisputeAdjustmentParams{
			DisputeID:      d.ID,
			MerchantID:     d.MerchantID,
			AdjustmentType: "LOSS_DEBIT",
			Status:         "REQUIRES_RECONCILIATION",
			Source:         source,
			Amount:         amount,
			Currency:       d.Currency,
			UsesWithheld:   usesWithheld,
			IdempotencyKey: idemKey,
			FailureCode:    "insufficient_merchant_balance",
			FailureReason:  err.Error(),
			ActorID:        actorID,
			Metadata:       []byte(`{}`),
		})
		if cErr != nil {
			return adj, cErr
		}
		_, _ = s.createReconExceptionTx(ctx, q, &d.ID, &d.MerchantID, d.ProviderCode, d.ProviderDisputeRef, "insufficient_merchant_balance", "critical", map[string]any{"loss_amount": amount}, map[string]any{"error": err.Error()}, "loss:"+idemKey)
		_, _ = tx.Exec(ctx, `UPDATE disputes SET financial_status = 'REQUIRES_RECONCILIATION', status = 'REQUIRES_RECONCILIATION', version = version + 1, updated_at = now() WHERE id = $1`, d.ID)
		_ = enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeReconciliationRequired, d, nil, "insufficient balance for loss debit", corrID, "")
		return adj, nil
	}
	if err != nil {
		return walletdb.DisputeFinancialAdjustment{}, err
	}

	adj, err := q.CreateDisputeAdjustment(ctx, walletdb.CreateDisputeAdjustmentParams{
		DisputeID:      d.ID,
		MerchantID:     d.MerchantID,
		AdjustmentType: "LOSS_DEBIT",
		Status:         "POSTED",
		Source:         source,
		Amount:         amount,
		Currency:       d.Currency,
		UsesWithheld:   usesWithheld,
		LedgerTxID:     &ledgerTx.ID,
		IdempotencyKey: idemKey,
		ActorID:        actorID,
		Metadata:       []byte(`{}`),
	})
	if err != nil {
		return adj, err
	}
	_, _ = tx.Exec(ctx, `UPDATE disputes SET financial_status = 'LOSS_SETTLED', lost_amount = lost_amount + $2, version = version + 1, updated_at = now() WHERE id = $1`, d.ID, amount)
	metricDisputeFinancialAmount.WithLabelValues("LOSS_DEBIT", d.Currency).Add(float64(amount))
	_ = enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeAdjustmentCompleted, d, nil, "loss settlement posted", corrID, "")
	return adj, nil
}

// applyWonReturnTx credits returned funds ONLY when provider settlement of won funds is verified,
// keeping dispute outcome ("WON") cleanly separated from fund settlement ("RETURNED").
func (s *Service) applyWonReturnTx(
	ctx context.Context,
	tx pgx.Tx,
	q *walletdb.Queries,
	d walletdb.Dispute,
	amount int64,
	idemKey, source, actorID, corrID string,
) (walletdb.DisputeFinancialAdjustment, error) {
	if existing, err := q.GetDisputeAdjustmentByIdempotencyKey(ctx, idemKey); err == nil {
		return existing, nil
	}
	withheldRemaining, _, err := sumActiveWithheldTx(ctx, q, d.ID)
	if err != nil {
		return walletdb.DisputeFinancialAdjustment{}, err
	}
	mWallet, err := resolveMerchantWalletTx(ctx, tx, d)
	if err != nil {
		return walletdb.DisputeFinancialAdjustment{}, err
	}
	usesWithheld := withheldRemaining >= amount && withheldRemaining > 0
	adjID := uuid.New()
	txSvc := s.wallet.WithTx(tx)
	ledgerTx, err := txSvc.PostDisputeWonReturn(ctx, d.ID, adjID, mWallet, amount, d.Currency, usesWithheld)
	if err != nil {
		return walletdb.DisputeFinancialAdjustment{}, err
	}
	adj, err := q.CreateDisputeAdjustment(ctx, walletdb.CreateDisputeAdjustmentParams{
		DisputeID:      d.ID,
		MerchantID:     d.MerchantID,
		AdjustmentType: "WON_RETURN",
		Status:         "POSTED",
		Source:         source,
		Amount:         amount,
		Currency:       d.Currency,
		UsesWithheld:   usesWithheld,
		LedgerTxID:     &ledgerTx.ID,
		IdempotencyKey: idemKey,
		ActorID:        actorID,
		Metadata:       []byte(`{}`),
	})
	if err != nil {
		return adj, err
	}
	_, _ = tx.Exec(ctx, `UPDATE disputes SET financial_status = 'RETURNED', version = version + 1, updated_at = now() WHERE id = $1`, d.ID)
	metricDisputeFinancialAmount.WithLabelValues("WON_RETURN", d.Currency).Add(float64(amount))
	_ = enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeAdjustmentCompleted, d, nil, "won funds returned", corrID, "")
	return adj, nil
}

// applyFeeTx records an explicit provider dispute fee separately from principal adjustments.
func (s *Service) applyFeeTx(
	ctx context.Context,
	tx pgx.Tx,
	q *walletdb.Queries,
	d walletdb.Dispute,
	amount int64,
	idemKey, source, actorID, corrID string,
) (walletdb.DisputeFinancialAdjustment, error) {
	if existing, err := q.GetDisputeAdjustmentByIdempotencyKey(ctx, idemKey); err == nil {
		return existing, nil
	}
	mWallet, err := resolveMerchantWalletTx(ctx, tx, d)
	if err != nil {
		return walletdb.DisputeFinancialAdjustment{}, err
	}
	adjID := uuid.New()
	txSvc := s.wallet.WithTx(tx)
	ledgerTx, err := txSvc.PostDisputeFee(ctx, d.ID, adjID, mWallet, amount, d.Currency)
	if errors.Is(err, wallet.ErrInsufficientFunds) {
		adj, cErr := q.CreateDisputeAdjustment(ctx, walletdb.CreateDisputeAdjustmentParams{
			DisputeID:      d.ID,
			MerchantID:     d.MerchantID,
			AdjustmentType: "DISPUTE_FEE",
			Status:         "REQUIRES_RECONCILIATION",
			Source:         source,
			Amount:         amount,
			Currency:       d.Currency,
			IdempotencyKey: idemKey,
			FailureCode:    "insufficient_merchant_balance",
			FailureReason:  err.Error(),
			ActorID:        actorID,
			Metadata:       []byte(`{}`),
		})
		if cErr != nil {
			return adj, cErr
		}
		_, _ = s.createReconExceptionTx(ctx, q, &d.ID, &d.MerchantID, d.ProviderCode, d.ProviderDisputeRef, "insufficient_merchant_balance", "high", map[string]any{"fee_amount": amount}, map[string]any{"error": err.Error()}, "fee:"+idemKey)
		return adj, nil
	}
	if err != nil {
		return walletdb.DisputeFinancialAdjustment{}, err
	}
	adj, err := q.CreateDisputeAdjustment(ctx, walletdb.CreateDisputeAdjustmentParams{
		DisputeID:      d.ID,
		MerchantID:     d.MerchantID,
		AdjustmentType: "DISPUTE_FEE",
		Status:         "POSTED",
		Source:         source,
		Amount:         amount,
		Currency:       d.Currency,
		LedgerTxID:     &ledgerTx.ID,
		IdempotencyKey: idemKey,
		ActorID:        actorID,
		Metadata:       []byte(`{}`),
	})
	if err != nil {
		return adj, err
	}
	_, _ = tx.Exec(ctx, `UPDATE disputes SET fee_amount = fee_amount + $2, version = version + 1, updated_at = now() WHERE id = $1`, d.ID, amount)
	metricDisputeFinancialAmount.WithLabelValues("DISPUTE_FEE", d.Currency).Add(float64(amount))
	return adj, nil
}

// TriggerDiscretionaryRefund allows authorized operators to issue an explicit refund against
// a disputed payment while enforcing existing-refund detection, remaining balance limits,
// and Milestone 7 maker-checker policy gating. Never runs automatically when a dispute opens.
func (s *Service) TriggerDiscretionaryRefund(
	ctx context.Context,
	actor Actor,
	disputeID uuid.UUID,
	idempotencyKey string,
	req DiscretionaryRefundInput,
) (AdjustmentView, error) {
	if strings.TrimSpace(idempotencyKey) == "" || len(idempotencyKey) > 255 {
		return AdjustmentView{}, idempotency.ErrKeyRequired
	}
	if req.Amount <= 0 {
		return AdjustmentView{}, fmt.Errorf("%w: refund amount must be positive", ErrAmountInvalid)
	}
	if s.refundHook == nil {
		return AdjustmentView{}, fmt.Errorf("%w: checkout refund integration not configured", ErrCapabilityUnsupported)
	}

	var (
		gated      *approval.ApprovalRequiredError
		replayed   *AdjustmentView
		dLocked    walletdb.Dispute
		paymentID  uuid.UUID
		merchantID uuid.UUID
	)

	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		if existing, err := q.GetDisputeAdjustmentByIdempotencyKey(ctx, idempotencyKey); err == nil {
			v := mapAdjustmentView(existing)
			replayed = &v
			return nil
		}
		d, err := q.LockDisputeByID(ctx, disputeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDisputeNotFound
		}
		if err != nil {
			return err
		}
		if _, err := authorizeMerchantScopeTx(ctx, q, actor, d.MerchantID, d.CustomerID, scopeFinancialAction); err != nil {
			return err
		}
		if d.PaymentID == nil {
			return fmt.Errorf("%w: dispute is not linked to a refundable payment", ErrTransactionNotFound)
		}
		p, err := q.GetPaymentByID(ctx, *d.PaymentID)
		if err != nil {
			return err
		}
		if p.EscrowID != nil {
			return apperr.NewRule("escrow_dispute_refund_restricted", "escrow-funded disputes must resolve or refund through escrow governance")
		}
		var alreadyRefunded int64
		_ = tx.QueryRow(ctx, `
			SELECT coalesce(sum(amount), 0)::bigint FROM payment_refunds WHERE payment_id = $1 AND status IN ('PENDING', 'PROCESSING', 'SUCCEEDED')
		`, p.ID).Scan(&alreadyRefunded)
		if alreadyRefunded >= p.Amount || alreadyRefunded+req.Amount > p.Amount {
			return fmt.Errorf("%w: payment already refunded (%d of %d)", ErrRefundAlreadyExists, alreadyRefunded, p.Amount)
		}

		if s.approvals != nil && !approval.IsApprovalBypassed(ctx) {
			ar, gateErr := s.approvals.CheckOrGateTx(ctx, tx, q, approval.CheckGateInput{
				MerchantID:     d.MerchantID,
				ActorID:        actor.UserID,
				OperationType:  approval.OpDisputeRefund,
				TargetType:     "dispute",
				TargetID:       d.ID,
				AmountMinor:    req.Amount,
				Currency:       d.Currency,
				IdempotencyKey: "dispute-rf:" + idempotencyKey,
				Reason:         strings.TrimSpace(req.Reason),
				CorrelationID:  actor.CorrelationID,
				CanonicalParams: map[string]any{
					"dispute_id": d.ID,
					"amount":     req.Amount,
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
		paymentID = p.ID
		merchantID = d.MerchantID
		return nil
	})
	if err != nil {
		return AdjustmentView{}, err
	}
	if replayed != nil {
		return *replayed, nil
	}
	if gated != nil {
		return AdjustmentView{}, gated
	}

	rfID, txID, st, errCode, errMsg, rErr := s.refundHook.ExecuteDisputeRefund(ctx, merchantID, paymentID, req.Amount, req.Reason, req.Scenario, "disp-rf-"+idempotencyKey)
	if rErr != nil {
		return AdjustmentView{}, rErr
	}

	var adj walletdb.DisputeFinancialAdjustment
	err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		d, err := q.LockDisputeByID(ctx, dLocked.ID)
		if err != nil {
			return err
		}
		adjStatus := "PENDING"
		if st == "SUCCEEDED" {
			adjStatus = "POSTED"
		} else if st == "FAILED" {
			adjStatus = "FAILED"
		} else if st == "UNKNOWN" || st == "REQUIRES_RECONCILIATION" {
			adjStatus = "REQUIRES_RECONCILIATION"
		}
		var rfPtr *uuid.UUID
		if rfID != uuid.Nil {
			rfPtr = &rfID
		}
		adj, err = q.CreateDisputeAdjustment(ctx, walletdb.CreateDisputeAdjustmentParams{
			DisputeID:      d.ID,
			MerchantID:     d.MerchantID,
			AdjustmentType: "REFUND",
			Status:         adjStatus,
			Source:         "internal_workflow",
			Amount:         req.Amount,
			Currency:       d.Currency,
			LedgerTxID:     txID,
			RefundID:       rfPtr,
			IdempotencyKey: idempotencyKey,
			FailureCode:    errCode,
			FailureReason:  errMsg,
			ActorID:        actor.UserID.String(),
			Metadata:       []byte(`{}`),
		})
		if err != nil {
			return err
		}
		if st == "SUCCEEDED" {
			_, _ = tx.Exec(ctx, `UPDATE disputes SET financial_status = 'REFUNDED', outcome = 'REFUNDED', outcome_source = 'internal_review', resolved_at = coalesce(resolved_at, now()), version = version + 1, updated_at = now() WHERE id = $1`, d.ID)
			metricDisputeFinancialAmount.WithLabelValues("REFUND", d.Currency).Add(float64(req.Amount))
		}
		_, _ = appendHistoryTx(ctx, q, d.ID, d.MerchantID, "dispute.refund."+strings.ToLower(adjStatus), d.Status, d.Status, "operator", actor.UserID.String(), actor.ActorRoleLabel(), req.Reason, map[string]any{"refund_id": rfID, "refund_status": st}, actor.CorrelationID)
		return nil
	})
	if err != nil {
		return AdjustmentView{}, err
	}
	return mapAdjustmentView(adj), nil
}

// ReverseAdjustment posts an immutable compensating double-entry reversal of an adjustment
// without modifying or deleting posted ledger entries.
func (s *Service) ReverseAdjustment(
	ctx context.Context,
	actor Actor,
	disputeID uuid.UUID,
	idempotencyKey string,
	req ReverseAdjustmentInput,
) (AdjustmentView, error) {
	if strings.TrimSpace(idempotencyKey) == "" || len(idempotencyKey) > 255 {
		return AdjustmentView{}, idempotency.ErrKeyRequired
	}
	if req.AdjustmentID == uuid.Nil || strings.TrimSpace(req.Reason) == "" {
		return AdjustmentView{}, fmt.Errorf("%w: adjustment_id and reason are required", ErrAmountInvalid)
	}
	var (
		gated *approval.ApprovalRequiredError
		adj   walletdb.DisputeFinancialAdjustment
	)
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		if existing, err := q.GetDisputeAdjustmentByIdempotencyKey(ctx, idempotencyKey); err == nil {
			adj = existing
			return nil
		}
		d, err := q.LockDisputeByID(ctx, disputeID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrDisputeNotFound
		}
		if err != nil {
			return err
		}
		roleLabel, err := authorizeMerchantScopeTx(ctx, q, actor, d.MerchantID, d.CustomerID, scopeFinancialAction)
		if err != nil {
			return err
		}
		orig, err := q.LockDisputeAdjustmentByID(ctx, req.AdjustmentID)
		if errors.Is(err, pgx.ErrNoRows) || orig.DisputeID != disputeID {
			return ErrAdjustmentNotFound
		}
		if err != nil {
			return err
		}
		if orig.Status != "POSTED" || orig.LedgerTxID == nil {
			return fmt.Errorf("%w: only POSTED adjustments with a ledger transaction can be reversed", ErrInvalidTransition)
		}

		if s.approvals != nil && !approval.IsApprovalBypassed(ctx) {
			ar, gateErr := s.approvals.CheckOrGateTx(ctx, tx, q, approval.CheckGateInput{
				MerchantID:     d.MerchantID,
				ActorID:        actor.UserID,
				OperationType:  approval.OpDisputeAdjustment,
				TargetType:     "dispute_adjustment",
				TargetID:       orig.ID,
				AmountMinor:    orig.Amount,
				Currency:       orig.Currency,
				IdempotencyKey: "dispute-rev:" + idempotencyKey,
				Reason:         req.Reason,
				CorrelationID:  actor.CorrelationID,
				CanonicalParams: map[string]any{
					"dispute_id":    disputeID,
					"adjustment_id": orig.ID,
					"reason":        req.Reason,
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

		revID := uuid.New()
		revTx, err := s.wallet.WithTx(tx).PostDisputeCompensatingReversal(ctx, d.ID, revID, *orig.LedgerTxID, req.Reason)
		if err != nil {
			return err
		}
		if _, err := q.UpdateDisputeAdjustmentStatus(ctx, walletdb.UpdateDisputeAdjustmentStatusParams{
			Status: "REVERSED",
			ID:     orig.ID,
		}); err != nil {
			return err
		}
		metaBytes, _ := json.Marshal(map[string]any{"reversed_adjustment_type": orig.AdjustmentType, "reason": req.Reason})
		adj, err = q.CreateDisputeAdjustment(ctx, walletdb.CreateDisputeAdjustmentParams{
			DisputeID:            d.ID,
			MerchantID:           d.MerchantID,
			AdjustmentType:       "COMPENSATING_REVERSAL",
			Status:               "POSTED",
			Source:               "internal_workflow",
			Amount:               orig.Amount,
			Currency:             orig.Currency,
			UsesWithheld:         orig.UsesWithheld,
			LedgerTxID:           &revTx.ID,
			ReversesAdjustmentID: &orig.ID,
			IdempotencyKey:       idempotencyKey,
			ActorID:              actor.UserID.String(),
			Metadata:             metaBytes,
		})
		if err != nil {
			return err
		}
		_, _ = tx.Exec(ctx, `UPDATE disputes SET financial_status = 'REVERSED', version = version + 1, updated_at = now() WHERE id = $1`, d.ID)
		if err := audit.Record(ctx, tx, audit.Event{
			Actor:  actor.UserID.String(),
			Action: "dispute.adjustment.reversed",
			Target: d.ID.String(),
			Details: map[string]any{
				"original_adjustment_id": orig.ID,
				"reversal_tx_id":         revTx.ID,
				"reason":                 req.Reason,
			},
		}); err != nil {
			return err
		}
		_, _ = appendHistoryTx(ctx, q, d.ID, d.MerchantID, "dispute.adjustment.reversed", d.Status, d.Status, "operator", actor.UserID.String(), roleLabel, req.Reason, map[string]any{"original_adjustment_id": orig.ID, "reversal_tx_id": revTx.ID}, actor.CorrelationID)
		return nil
	})
	if err != nil {
		return AdjustmentView{}, err
	}
	if gated != nil {
		return AdjustmentView{}, gated
	}
	return mapAdjustmentView(adj), nil
}

// ListAdjustments returns financial adjustments posted for a dispute.
func (s *Service) ListAdjustments(ctx context.Context, actor Actor, disputeID uuid.UUID) ([]AdjustmentView, error) {
	var out []AdjustmentView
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
		rows, err := q.ListDisputeAdjustmentsByDispute(ctx, disputeID)
		if err != nil {
			return err
		}
		for _, r := range rows {
			out = append(out, mapAdjustmentView(r))
		}
		return nil
	})
	return out, err
}
