package escrow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/fiston-user/payments/internal/approval"
	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/wallet"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/jackc/pgx/v5"
)

// ErrPayoutAwaitingApproval prevents manual retries from bypassing an active payout.initiate approval gate.
var ErrPayoutAwaitingApproval = apperr.NewRule("payout_awaiting_approval", "payout instruction is awaiting maker-checker approval before dispatch")

// SetApprovalService wires configurable approval gating and registers execution adapters &
// cryptographic integrity verifiers for escrow.release, escrow.refund, split_config.change, and payout.initiate.
func (s *Service) SetApprovalService(a *approval.Service) {
	s.approvals = a
	if a == nil {
		return
	}

	// ---- escrow.release ----
	a.RegisterVerifier(approval.OpEscrowRelease, func(ctx context.Context, snap approval.ApprovalSnapshot) error {
		e, err := s.q().GetEscrowByID(ctx, snap.TargetID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrEscrowNotFound
		}
		if err != nil {
			return err
		}
		if e.MerchantID != snap.MerchantID || e.Currency != snap.Currency {
			return approval.ErrDigestMismatch
		}
		return nil
	})
	a.RegisterAdapter(approval.OpEscrowRelease, func(ctx context.Context, req approval.ExecutionRequest) (approval.ExecutionResult, error) {
		var p ReleaseInput
		_ = json.Unmarshal(req.CanonicalParams, &p)
		if p.Amount == 0 && !p.Full {
			p.Amount = req.AmountMinor
		}
		res, err := s.ReleaseFunds(ctx, req.MerchantID, true, req.TargetID, req.IdempotencyKey, p)
		if err != nil {
			if errors.Is(err, ErrEscrowNotFound) || errors.Is(err, ErrEscrowDisputed) ||
				errors.Is(err, ErrInvalidTransition) || errors.Is(err, ErrInsufficientHeld) ||
				errors.Is(err, ErrBeneficiaryIneligible) {
				return approval.ExecutionResult{
					TerminalFailure: true,
					FailureCode:     "escrow_release_ineligible",
					FailureReason:   err.Error(),
				}, nil
			}
			return approval.ExecutionResult{}, err
		}
		return approval.ExecutionResult{
			ResultRef:  res.Release.ID.String(),
			LedgerTxID: res.Release.LedgerTxID,
		}, nil
	})

	// ---- escrow.refund ----
	a.RegisterVerifier(approval.OpEscrowRefund, func(ctx context.Context, snap approval.ApprovalSnapshot) error {
		e, err := s.q().GetEscrowByID(ctx, snap.TargetID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrEscrowNotFound
		}
		if err != nil {
			return err
		}
		if e.MerchantID != snap.MerchantID || e.Currency != snap.Currency {
			return approval.ErrDigestMismatch
		}
		return nil
	})
	a.RegisterAdapter(approval.OpEscrowRefund, func(ctx context.Context, req approval.ExecutionRequest) (approval.ExecutionResult, error) {
		var p RefundInput
		_ = json.Unmarshal(req.CanonicalParams, &p)
		if p.Amount == 0 && !p.Full {
			p.Amount = req.AmountMinor
		}
		res, err := s.RefundFunds(ctx, req.MerchantID, true, req.TargetID, req.IdempotencyKey, p)
		if err != nil {
			if errors.Is(err, ErrEscrowNotFound) || errors.Is(err, ErrEscrowDisputed) ||
				errors.Is(err, ErrInvalidTransition) || errors.Is(err, ErrInsufficientHeld) ||
				errors.Is(err, ErrEscrowNotFunded) {
				return approval.ExecutionResult{
					TerminalFailure: true,
					FailureCode:     "escrow_refund_ineligible",
					FailureReason:   err.Error(),
				}, nil
			}
			return approval.ExecutionResult{}, err
		}
		if res.Refund.Status == string(RefundFailed) {
			return approval.ExecutionResult{
				TerminalFailure: true,
				FailureCode:     res.Refund.FailureCode,
				FailureReason:   res.Refund.FailureReason,
			}, nil
		}
		return approval.ExecutionResult{
			ResultRef:  res.Refund.ID.String(),
			LedgerTxID: res.Refund.SettleTxID,
		}, nil
	})

	// ---- split_config.change ----
	a.RegisterVerifier(approval.OpSplitConfigChange, func(ctx context.Context, snap approval.ApprovalSnapshot) error {
		cfg, err := s.q().GetSplitConfigurationByID(ctx, snap.TargetID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSplitConfigNotFound
		}
		if err != nil {
			return err
		}
		if cfg.MerchantID != snap.MerchantID || cfg.Currency != snap.Currency {
			return approval.ErrDigestMismatch
		}
		return nil
	})
	a.RegisterAdapter(approval.OpSplitConfigChange, func(ctx context.Context, req approval.ExecutionRequest) (approval.ExecutionResult, error) {
		var p UpsertSplitConfigInput
		if err := json.Unmarshal(req.CanonicalParams, &p); err != nil {
			return approval.ExecutionResult{TerminalFailure: true, FailureCode: "invalid_params", FailureReason: err.Error()}, nil
		}
		cfg, err := s.UpdateSplitConfiguration(ctx, req.MerchantID, req.TargetID, p)
		if err != nil {
			if errors.Is(err, ErrSplitConfigNotFound) || errors.Is(err, ErrInvalidSplitConfig) || errors.Is(err, ErrBeneficiaryIneligible) {
				return approval.ExecutionResult{
					TerminalFailure: true,
					FailureCode:     "split_config_ineligible",
					FailureReason:   err.Error(),
				}, nil
			}
			return approval.ExecutionResult{}, err
		}
		return approval.ExecutionResult{
			ResultRef: fmt.Sprintf("split:%s:v%d", cfg.ID, cfg.CurrentVersion),
		}, nil
	})

	// ---- payout.initiate ----
	a.RegisterVerifier(approval.OpPayoutInitiate, func(ctx context.Context, snap approval.ApprovalSnapshot) error {
		po, err := s.q().GetPayoutInstructionByID(ctx, snap.TargetID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPayoutNotFound
		}
		if err != nil {
			return err
		}
		if po.MerchantID != snap.MerchantID || po.Currency != snap.Currency ||
			po.Amount != snap.AmountMinor || strings.TrimSpace(po.ProviderBeneficiaryRef) != strings.TrimSpace(snap.RecipientRef) {
			return approval.ErrDigestMismatch
		}
		return nil
	})
	a.RegisterAdapter(approval.OpPayoutInitiate, func(ctx context.Context, req approval.ExecutionRequest) (approval.ExecutionResult, error) {
		var po walletdb.PayoutInstruction
		if err := s.store.RunTx(ctx, func(_ pgx.Tx, q *walletdb.Queries) error {
			cur, err := q.GetPayoutInstructionByID(ctx, req.TargetID)
			if err != nil {
				return err
			}
			if cur.MerchantID != req.MerchantID || cur.Amount != req.AmountMinor || cur.Currency != req.Currency {
				return approval.ErrDigestMismatch
			}
			if cur.Status != string(PayoutNotStarted) && cur.Status != string(PayoutQueued) {
				return ErrPayoutNotRetryable
			}
			ben, bErr := q.GetBeneficiaryByID(ctx, cur.BeneficiaryID)
			if bErr != nil || ben.Status != "active" || ben.KycStatus != "verified" {
				return fmt.Errorf("%w: beneficiary ineligible", ErrBeneficiaryIneligible)
			}
			if cur.Status == string(PayoutNotStarted) {
				released, rErr := q.ReleasePayoutApprovalGate(ctx, cur.ID)
				if rErr != nil {
					return rErr
				}
				cur = released
				_ = wallet.EnqueueOutbox(ctx, q, walletevents.PayoutQueued, cur.ID, walletevents.PayoutEvent{
					PayoutID:      cur.ID,
					EscrowID:      cur.EscrowID,
					MerchantID:    cur.MerchantID,
					BeneficiaryID: cur.BeneficiaryID,
					ProviderCode:  cur.ProviderCode,
					Amount:        cur.Amount,
					Currency:      cur.Currency,
					Status:        cur.Status,
				})
			}
			po = cur
			return nil
		}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, ErrPayoutNotFound) ||
				errors.Is(err, ErrPayoutNotRetryable) || errors.Is(err, ErrBeneficiaryIneligible) ||
				errors.Is(err, approval.ErrDigestMismatch) {
				return approval.ExecutionResult{
					TerminalFailure: true,
					FailureCode:     "payout_ineligible",
					FailureReason:   err.Error(),
				}, nil
			}
			return approval.ExecutionResult{}, err
		}

		updated, pErr := s.ProcessPayoutInstruction(ctx, po.ID, "approval-exec:"+req.ApprovalRequestID.String())
		if pErr != nil {
			return approval.ExecutionResult{}, pErr
		}
		if updated.Status == string(PayoutFailed) {
			return approval.ExecutionResult{
				TerminalFailure: true,
				ResultRef:       updated.ID.String(),
				FailureCode:     updated.FailureCode,
				FailureReason:   updated.FailureReason,
			}, nil
		}
		if updated.Status == string(PayoutUnknown) || updated.Status == string(PayoutRequiresReconciliation) {
			return approval.ExecutionResult{
				RequiresReview: true,
				ResultRef:      updated.ID.String(),
				FailureCode:    updated.FailureCode,
				FailureReason:  updated.FailureReason,
			}, nil
		}
		return approval.ExecutionResult{
			ResultRef:  updated.ID.String(),
			LedgerTxID: updated.SettlementTxID,
		}, nil
	})
}
