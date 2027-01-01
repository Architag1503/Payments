package approval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/fiston-user/payments/internal/wallet"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// EnableWalletTransferApprovals attaches the wallet.transfer approval policy gate
// to walletSvc and registers the OpWalletTransfer execution adapter and verifier.
func (s *Service) EnableWalletTransferApprovals(walletSvc *wallet.Service) {
	if walletSvc == nil {
		return
	}
	walletSvc.SetTransferApprovalGate(func(ctx context.Context, txStore *wallet.Store, from, to wallet.Account, amount wallet.Money, idempKey string) (*wallet.TransferApprovalRequired, error) {
		if IsApprovalBypassed(ctx) || from.OwnerID == nil || *from.OwnerID == uuid.Nil {
			return nil, nil
		}
		actorID := *from.OwnerID
		if uid, ok := authn.UserID(ctx); ok && uid != uuid.Nil {
			actorID = uid
		}
		if idempKey == "" {
			idempKey = fmt.Sprintf("wallet-transfer:%s:%s:%d:%s", from.ID, to.ID, amount.Amount, amount.Currency)
		}

		var gated *ApprovalRequiredError
		if err := txStore.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
			ar, gErr := s.CheckOrGateTx(ctx, tx, q, CheckGateInput{
				MerchantID:      *from.OwnerID,
				ActorID:         actorID,
				OperationType:   OpWalletTransfer,
				TargetType:      "wallet",
				TargetID:        from.ID,
				AmountMinor:     amount.Amount,
				Currency:        amount.Currency,
				RecipientRef:    to.ID.String(),
				RecipientUserID: to.OwnerID,
				CanonicalParams: map[string]any{
					"from_wallet_id": from.ID.String(),
					"to_wallet_id":   to.ID.String(),
					"amount":         amount.Amount,
					"currency":       amount.Currency,
				},
				IdempotencyKey: idempKey,
				Reason:         "wallet transfer approval",
			})
			if gErr != nil {
				return gErr
			}
			gated = ar
			return nil
		}); err != nil {
			return nil, err
		}
		if gated != nil {
			return &wallet.TransferApprovalRequired{
				ApprovalRequestID: gated.Request.ID,
				Status:            gated.Request.Status,
				ApprovalRequest:   gated.Request,
			}, nil
		}
		return nil, nil
	})

	s.RegisterVerifier(OpWalletTransfer, func(ctx context.Context, snap ApprovalSnapshot) error {
		var p struct {
			FromWalletID string `json:"from_wallet_id"`
			ToWalletID   string `json:"to_wallet_id"`
			Amount       int64  `json:"amount"`
			Currency     string `json:"currency"`
		}
		if err := json.Unmarshal(snap.CanonicalParams, &p); err != nil {
			return ErrDigestMismatch
		}
		if p.Amount != snap.AmountMinor || p.Currency != snap.Currency || p.ToWalletID != snap.RecipientRef {
			return ErrDigestMismatch
		}
		fromAcc, err := walletSvc.Wallet(ctx, snap.TargetID)
		if err != nil {
			return err
		}
		if fromAcc.Currency != snap.Currency || fromAcc.OwnerID == nil || *fromAcc.OwnerID != snap.MerchantID {
			return ErrDigestMismatch
		}
		return nil
	})

	s.RegisterAdapter(OpWalletTransfer, func(ctx context.Context, req ExecutionRequest) (ExecutionResult, error) {
		var p struct {
			FromWalletID string `json:"from_wallet_id"`
			ToWalletID   string `json:"to_wallet_id"`
			Amount       int64  `json:"amount"`
			Currency     string `json:"currency"`
		}
		if err := json.Unmarshal(req.CanonicalParams, &p); err != nil {
			return ExecutionResult{TerminalFailure: true, FailureCode: "invalid_params", FailureReason: err.Error()}, nil
		}
		tr, err := walletSvc.Transfer(ctx, p.FromWalletID, p.ToWalletID, wallet.Money{
			Amount:   p.Amount,
			Currency: p.Currency,
		})
		if err != nil {
			if errors.Is(err, wallet.ErrInsufficientFunds) || errors.Is(err, wallet.ErrWalletFrozen) || errors.Is(err, wallet.ErrWalletNotFound) || errors.Is(err, wallet.ErrCurrencyMismatch) {
				return ExecutionResult{TerminalFailure: true, FailureCode: "wallet_ineligible", FailureReason: err.Error()}, nil
			}
			return ExecutionResult{}, err
		}
		txID := tr.TransactionID
		return ExecutionResult{
			ResultRef:  txID.String(),
			LedgerTxID: &txID,
		}, nil
	})
}
