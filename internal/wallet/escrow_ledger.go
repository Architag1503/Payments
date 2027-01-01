package wallet

import (
	"bytes"
	"context"
	"fmt"
	"slices"

	"github.com/fiston-user/payments/internal/fx"
	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
)

// System account names supporting Milestone 6 escrow holds, splits, refunds, and payouts.
const (
	EscrowClearingAccount  = "escrow_clearing"
	EscrowHoldsAccount     = "escrow_holds"
	RefundLiabilityAccount = "refund_liability"
	BeneficiaryPayableAcct = "beneficiary_payable"
	EscrowFeesAccount      = "escrow_fees"
)

// WalletBalanceBreakdown exposes available, held, pending-payout, and total wallet balances.
type WalletBalanceBreakdown struct {
	WalletID             uuid.UUID `json:"wallet_id"`
	Currency             string    `json:"currency"`
	AvailableBalance     int64     `json:"available_balance"`
	TransferHoldsBalance int64     `json:"transfer_holds_balance"`
	EscrowHeldBalance    int64     `json:"escrow_held_balance"`
	HeldBalance          int64     `json:"held_balance"`
	PendingPayoutBalance int64     `json:"pending_payout_balance"`
	TotalBalance         int64     `json:"total_balance"`
}

// BalanceBreakdown computes available, held, pending-payout, and total balances for id.
func (s *Service) BalanceBreakdown(ctx context.Context, id uuid.UUID) (WalletBalanceBreakdown, error) {
	w, err := s.Wallet(ctx, id)
	if err != nil {
		return WalletBalanceBreakdown{}, err
	}
	b, err := s.store.Balance(ctx, w.ID)
	if err != nil {
		return WalletBalanceBreakdown{}, err
	}
	var ownerID uuid.UUID
	if w.OwnerID != nil {
		ownerID = *w.OwnerID
	}
	hb, err := s.store.q.GetWalletHeldBreakdown(ctx, walletdb.GetWalletHeldBreakdownParams{
		WalletID: w.ID,
		OwnerID:  ownerID,
	})
	if err != nil {
		return WalletBalanceBreakdown{}, fmt.Errorf("wallet held breakdown: %w", err)
	}
	held := hb.TransferHoldsMinor + hb.EscrowHeldMinor
	return WalletBalanceBreakdown{
		WalletID:             w.ID,
		Currency:             w.Currency,
		AvailableBalance:     b.Balance,
		TransferHoldsBalance: hb.TransferHoldsMinor,
		EscrowHeldBalance:    hb.EscrowHeldMinor,
		HeldBalance:          held,
		PendingPayoutBalance: hb.PendingPayoutMinor,
		TotalBalance:         b.Balance + held,
	}, nil
}

// SettleEscrowFundingFromProvider posts balanced double-entry funding from provider_clearing
// into escrow_clearing (and immediately into escrow_holds when autoHold is true).
func (s *Service) SettleEscrowFundingFromProvider(
	ctx context.Context,
	escrowID, paymentID uuid.UUID,
	providerName string,
	amount int64,
	currency string,
	autoHold bool,
) (fundingTx Transaction, holdTx *Transaction, err error) {
	if err := fx.ValidatePaymentAmount(currency, amount); err != nil {
		var v apperr.ValidationError
		v.Add("amount", err.Error())
		return Transaction{}, nil, v.Err()
	}

	err = s.store.inTx(ctx, func(q *walletdb.Queries) error {
		clearing, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{
			Name: ProviderClearingAccount, Currency: currency,
		})
		if err != nil {
			return fmt.Errorf("provider_clearing %s: %w", currency, err)
		}
		escrowClearing, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{
			Name: EscrowClearingAccount, Currency: currency,
		})
		if err != nil {
			return fmt.Errorf("escrow_clearing %s: %w", currency, err)
		}

		fundingTx, err = insertTransaction(ctx, q, NewTransaction{
			Description: fmt.Sprintf("escrow %s funded via %s (%s)", escrowID, providerName, paymentID),
			Postings: []Posting{
				{AccountID: clearing.ID, Direction: Debit, Amount: amount, Currency: currency},
				{AccountID: escrowClearing.ID, Direction: Credit, Amount: amount, Currency: currency},
			},
		})
		if err != nil {
			return err
		}

		if autoHold {
			escrowHolds, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{
				Name: EscrowHoldsAccount, Currency: currency,
			})
			if err != nil {
				return fmt.Errorf("escrow_holds %s: %w", currency, err)
			}
			htx, err := insertTransaction(ctx, q, NewTransaction{
				Description: fmt.Sprintf("escrow %s internal hold", escrowID),
				Postings: []Posting{
					{AccountID: escrowClearing.ID, Direction: Debit, Amount: amount, Currency: currency},
					{AccountID: escrowHolds.ID, Direction: Credit, Amount: amount, Currency: currency},
				},
			})
			if err != nil {
				return err
			}
			holdTx = &htx
		}
		return nil
	})
	return fundingTx, holdTx, err
}

// SettleEscrowFundingFromWallet atomically debits payerWalletID (owned by payerUserID)
// into escrow_clearing (and escrow_holds when autoHold is true).
func (s *Service) SettleEscrowFundingFromWallet(
	ctx context.Context,
	payerUserID, payerWalletID, escrowID, paymentID uuid.UUID,
	amount int64,
	currency string,
	autoHold bool,
) (fundingTx Transaction, holdTx *Transaction, err error) {
	if payerUserID == uuid.Nil {
		return Transaction{}, nil, apperr.ErrUnauthenticated
	}
	if err := fx.ValidatePaymentAmount(currency, amount); err != nil {
		var v apperr.ValidationError
		v.Add("amount", err.Error())
		return Transaction{}, nil, v.Err()
	}

	err = s.store.inTx(ctx, func(q *walletdb.Queries) error {
		if _, err := q.LockAccount(ctx, payerWalletID); err != nil {
			return ErrWalletNotFound
		}
		payer, err := q.GetAccount(ctx, payerWalletID)
		if err != nil || payer.Kind != KindWallet || payer.OwnerID == nil || *payer.OwnerID != payerUserID {
			return ErrWalletNotFound
		}
		if payer.Currency != currency {
			return ErrCurrencyMismatch
		}
		if payer.Frozen {
			return ErrWalletFrozen
		}
		bal, err := q.GetAccountBalance(ctx, payer.ID)
		if err != nil {
			return fmt.Errorf("get balance %s: %w", payer.ID, err)
		}
		if bal.Balance < amount {
			return fmt.Errorf("wallet %s: %w", payer.ID, ErrInsufficientFunds)
		}

		escrowClearing, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{
			Name: EscrowClearingAccount, Currency: currency,
		})
		if err != nil {
			return fmt.Errorf("escrow_clearing %s: %w", currency, err)
		}
		fundingTx, err = insertTransaction(ctx, q, NewTransaction{
			Description: fmt.Sprintf("escrow %s wallet funding (%s)", escrowID, paymentID),
			Postings: []Posting{
				{AccountID: payer.ID, Direction: Debit, Amount: amount, Currency: currency},
				{AccountID: escrowClearing.ID, Direction: Credit, Amount: amount, Currency: currency},
			},
		})
		if err != nil {
			return err
		}
		if autoHold {
			escrowHolds, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{
				Name: EscrowHoldsAccount, Currency: currency,
			})
			if err != nil {
				return fmt.Errorf("escrow_holds %s: %w", currency, err)
			}
			htx, err := insertTransaction(ctx, q, NewTransaction{
				Description: fmt.Sprintf("escrow %s internal hold", escrowID),
				Postings: []Posting{
					{AccountID: escrowClearing.ID, Direction: Debit, Amount: amount, Currency: currency},
					{AccountID: escrowHolds.ID, Direction: Credit, Amount: amount, Currency: currency},
				},
			})
			if err != nil {
				return err
			}
			holdTx = &htx
		}
		return nil
	})
	return fundingTx, holdTx, err
}

// PlaceEscrowHoldFromClearing moves amount from escrow_clearing into escrow_holds.
func (s *Service) PlaceEscrowHoldFromClearing(ctx context.Context, escrowID uuid.UUID, amount int64, currency string) (Transaction, Account, error) {
	var posted Transaction
	var clearing Account
	err := s.store.inTx(ctx, func(q *walletdb.Queries) error {
		var err error
		clearing, err = q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{Name: EscrowClearingAccount, Currency: currency})
		if err != nil {
			return fmt.Errorf("escrow_clearing %s: %w", currency, err)
		}
		holds, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{Name: EscrowHoldsAccount, Currency: currency})
		if err != nil {
			return fmt.Errorf("escrow_holds %s: %w", currency, err)
		}
		posted, err = insertTransaction(ctx, q, NewTransaction{
			Description: fmt.Sprintf("escrow %s internal hold", escrowID),
			Postings: []Posting{
				{AccountID: clearing.ID, Direction: Debit, Amount: amount, Currency: currency},
				{AccountID: holds.ID, Direction: Credit, Amount: amount, Currency: currency},
			},
		})
		return err
	})
	return posted, clearing, err
}

// PlaceEscrowHoldFromWallet moves amount directly from an existing Paynest wallet into escrow_holds.
func (s *Service) PlaceEscrowHoldFromWallet(ctx context.Context, escrowID, ownerID, walletID uuid.UUID, amount int64, currency string) (Transaction, Account, error) {
	var posted Transaction
	var src Account
	err := s.store.inTx(ctx, func(q *walletdb.Queries) error {
		if _, err := q.LockAccount(ctx, walletID); err != nil {
			return ErrWalletNotFound
		}
		var err error
		src, err = q.GetAccount(ctx, walletID)
		if err != nil || src.Kind != KindWallet {
			return ErrWalletNotFound
		}
		if ownerID != uuid.Nil && (src.OwnerID == nil || *src.OwnerID != ownerID) {
			return ErrWalletNotFound
		}
		if src.Currency != currency {
			return ErrCurrencyMismatch
		}
		if src.Frozen {
			return ErrWalletFrozen
		}
		bal, err := q.GetAccountBalance(ctx, src.ID)
		if err != nil {
			return err
		}
		if bal.Balance < amount {
			return fmt.Errorf("wallet %s: %w", src.ID, ErrInsufficientFunds)
		}
		holds, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{Name: EscrowHoldsAccount, Currency: currency})
		if err != nil {
			return fmt.Errorf("escrow_holds %s: %w", currency, err)
		}
		posted, err = insertTransaction(ctx, q, NewTransaction{
			Description: fmt.Sprintf("escrow %s wallet hold", escrowID),
			Postings: []Posting{
				{AccountID: src.ID, Direction: Debit, Amount: amount, Currency: currency},
				{AccountID: holds.ID, Direction: Credit, Amount: amount, Currency: currency},
			},
		})
		return err
	})
	return posted, src, err
}

// PlaceEscrowHoldAndFundFromWallet moves already-settled funds from a merchant wallet into
// escrow_clearing (and immediately into escrow_holds when autoHold is true). Used when an
// existing settled payment is explicitly confirmed as funding for an escrow arrangement.
func (s *Service) PlaceEscrowHoldAndFundFromWallet(
	ctx context.Context,
	escrowID, srcWalletID uuid.UUID,
	amount int64,
	currency string,
	autoHold bool,
) (fundingTx Transaction, holdTx *Transaction, err error) {
	if err := fx.ValidatePaymentAmount(currency, amount); err != nil {
		var v apperr.ValidationError
		v.Add("amount", err.Error())
		return Transaction{}, nil, v.Err()
	}

	err = s.store.inTx(ctx, func(q *walletdb.Queries) error {
		if _, err := q.LockAccount(ctx, srcWalletID); err != nil {
			return ErrWalletNotFound
		}
		src, err := q.GetAccount(ctx, srcWalletID)
		if err != nil || src.Kind != KindWallet {
			return ErrWalletNotFound
		}
		if src.Currency != currency {
			return ErrCurrencyMismatch
		}
		if src.Frozen {
			return ErrWalletFrozen
		}
		bal, err := q.GetAccountBalance(ctx, src.ID)
		if err != nil {
			return fmt.Errorf("get balance %s: %w", src.ID, err)
		}
		if bal.Balance < amount {
			return fmt.Errorf("wallet %s: %w", src.ID, ErrInsufficientFunds)
		}

		escrowClearing, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{
			Name: EscrowClearingAccount, Currency: currency,
		})
		if err != nil {
			return fmt.Errorf("escrow_clearing %s: %w", currency, err)
		}
		fundingTx, err = insertTransaction(ctx, q, NewTransaction{
			Description: fmt.Sprintf("escrow %s wallet fund transfer", escrowID),
			Postings: []Posting{
				{AccountID: src.ID, Direction: Debit, Amount: amount, Currency: currency},
				{AccountID: escrowClearing.ID, Direction: Credit, Amount: amount, Currency: currency},
			},
		})
		if err != nil {
			return err
		}
		if autoHold {
			escrowHolds, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{
				Name: EscrowHoldsAccount, Currency: currency,
			})
			if err != nil {
				return fmt.Errorf("escrow_holds %s: %w", currency, err)
			}
			htx, err := insertTransaction(ctx, q, NewTransaction{
				Description: fmt.Sprintf("escrow %s internal hold", escrowID),
				Postings: []Posting{
					{AccountID: escrowClearing.ID, Direction: Debit, Amount: amount, Currency: currency},
					{AccountID: escrowHolds.ID, Direction: Credit, Amount: amount, Currency: currency},
				},
			})
			if err != nil {
				return err
			}
			holdTx = &htx
		}
		return nil
	})
	return fundingTx, holdTx, err
}

// PostEscrowRelease posts a balanced release transaction from escrow_holds (or escrow_clearing)
// into wallet credits, beneficiary_payable (for external payouts), and optional escrow_fees.
func (s *Service) PostEscrowRelease(
	ctx context.Context,
	escrowID, releaseID uuid.UUID,
	sourceAccountName string,
	currency string,
	totalAmount int64,
	feeAmount int64,
	walletCredits map[uuid.UUID]int64,
	payableAmount int64,
) (Transaction, error) {
	if sourceAccountName == "" {
		sourceAccountName = EscrowHoldsAccount
	}
	var sumCheck = feeAmount + payableAmount
	for _, amt := range walletCredits {
		if amt < 0 {
			return Transaction{}, fmt.Errorf("negative wallet credit %d", amt)
		}
		sumCheck += amt
	}
	if sumCheck != totalAmount || totalAmount <= 0 {
		return Transaction{}, fmt.Errorf("unbalanced release amounts: sum=%d total=%d", sumCheck, totalAmount)
	}

	var posted Transaction
	err := s.store.inTx(ctx, func(q *walletdb.Queries) error {
		srcAcc, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{Name: sourceAccountName, Currency: currency})
		if err != nil {
			return fmt.Errorf("%s %s: %w", sourceAccountName, currency, err)
		}
		postings := []Posting{
			{AccountID: srcAcc.ID, Direction: Debit, Amount: totalAmount, Currency: currency},
		}

		// Lock target wallets in deterministic UUID order to prevent deadlocks.
		walletIDs := make([]uuid.UUID, 0, len(walletCredits))
		for wid, amt := range walletCredits {
			if amt > 0 {
				walletIDs = append(walletIDs, wid)
			}
		}
		slices.SortFunc(walletIDs, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
		for _, wid := range walletIDs {
			if _, err := q.LockAccount(ctx, wid); err != nil {
				return ErrWalletNotFound
			}
			wAcc, err := q.GetAccount(ctx, wid)
			if err != nil || wAcc.Kind != KindWallet {
				return ErrWalletNotFound
			}
			if wAcc.Currency != currency {
				return ErrCurrencyMismatch
			}
			if wAcc.Frozen {
				return fmt.Errorf("beneficiary wallet %s: %w", wid, ErrWalletFrozen)
			}
			postings = append(postings, Posting{
				AccountID: wAcc.ID, Direction: Credit, Amount: walletCredits[wid], Currency: currency,
			})
		}

		if feeAmount > 0 {
			feeAcc, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{Name: EscrowFeesAccount, Currency: currency})
			if err != nil {
				return fmt.Errorf("escrow_fees %s: %w", currency, err)
			}
			postings = append(postings, Posting{
				AccountID: feeAcc.ID, Direction: Credit, Amount: feeAmount, Currency: currency,
			})
		}
		if payableAmount > 0 {
			payAcc, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{Name: BeneficiaryPayableAcct, Currency: currency})
			if err != nil {
				return fmt.Errorf("beneficiary_payable %s: %w", currency, err)
			}
			postings = append(postings, Posting{
				AccountID: payAcc.ID, Direction: Credit, Amount: payableAmount, Currency: currency,
			})
		}

		posted, err = insertTransaction(ctx, q, NewTransaction{
			Description: fmt.Sprintf("escrow %s release %s", escrowID, releaseID),
			Postings:    postings,
		})
		return err
	})
	return posted, err
}

// PostEscrowWalletRefund refunds held/clearing escrow balance atomically back to a Paynest wallet.
func (s *Service) PostEscrowWalletRefund(
	ctx context.Context,
	escrowID, refundID uuid.UUID,
	sourceAccountName string,
	dstWalletID uuid.UUID,
	amount int64,
	currency string,
) (Transaction, error) {
	if sourceAccountName == "" {
		sourceAccountName = EscrowHoldsAccount
	}
	var posted Transaction
	err := s.store.inTx(ctx, func(q *walletdb.Queries) error {
		srcAcc, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{Name: sourceAccountName, Currency: currency})
		if err != nil {
			return fmt.Errorf("%s %s: %w", sourceAccountName, currency, err)
		}
		if _, err := q.LockAccount(ctx, dstWalletID); err != nil {
			return ErrWalletNotFound
		}
		dst, err := q.GetAccount(ctx, dstWalletID)
		if err != nil || dst.Kind != KindWallet {
			return ErrWalletNotFound
		}
		if dst.Currency != currency {
			return ErrCurrencyMismatch
		}
		posted, err = insertTransaction(ctx, q, NewTransaction{
			Description: fmt.Sprintf("escrow %s wallet refund %s", escrowID, refundID),
			Postings: []Posting{
				{AccountID: srcAcc.ID, Direction: Debit, Amount: amount, Currency: currency},
				{AccountID: dst.ID, Direction: Credit, Amount: amount, Currency: currency},
			},
		})
		return err
	})
	return posted, err
}

// ReserveEscrowRefund moves amount from escrow_holds (or escrow_clearing) to refund_liability
// prior to calling an external payment provider's RefundPayment API.
func (s *Service) ReserveEscrowRefund(
	ctx context.Context,
	escrowID, refundID uuid.UUID,
	sourceAccountName string,
	amount int64,
	currency string,
) (Transaction, error) {
	if sourceAccountName == "" {
		sourceAccountName = EscrowHoldsAccount
	}
	var posted Transaction
	err := s.store.inTx(ctx, func(q *walletdb.Queries) error {
		srcAcc, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{Name: sourceAccountName, Currency: currency})
		if err != nil {
			return err
		}
		rfAcc, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{Name: RefundLiabilityAccount, Currency: currency})
		if err != nil {
			return err
		}
		posted, err = insertTransaction(ctx, q, NewTransaction{
			Description: fmt.Sprintf("escrow %s reserve refund %s", escrowID, refundID),
			Postings: []Posting{
				{AccountID: srcAcc.ID, Direction: Debit, Amount: amount, Currency: currency},
				{AccountID: rfAcc.ID, Direction: Credit, Amount: amount, Currency: currency},
			},
		})
		return err
	})
	return posted, err
}

// SettleEscrowProviderRefund clears refund_liability against provider_clearing once a PSP confirms refund success.
func (s *Service) SettleEscrowProviderRefund(ctx context.Context, escrowID, refundID uuid.UUID, providerName string, amount int64, currency string) (Transaction, error) {
	var posted Transaction
	err := s.store.inTx(ctx, func(q *walletdb.Queries) error {
		rfAcc, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{Name: RefundLiabilityAccount, Currency: currency})
		if err != nil {
			return err
		}
		clrAcc, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{Name: ProviderClearingAccount, Currency: currency})
		if err != nil {
			return err
		}
		posted, err = insertTransaction(ctx, q, NewTransaction{
			Description: fmt.Sprintf("escrow %s settle provider %s refund %s", escrowID, providerName, refundID),
			Postings: []Posting{
				{AccountID: rfAcc.ID, Direction: Debit, Amount: amount, Currency: currency},
				{AccountID: clrAcc.ID, Direction: Credit, Amount: amount, Currency: currency},
			},
		})
		return err
	})
	return posted, err
}

// CompensateEscrowRefundFailure posts a reversing entry from refund_liability back to escrow_holds
// (or escrow_clearing) when an external provider refund definitively fails.
func (s *Service) CompensateEscrowRefundFailure(ctx context.Context, escrowID, refundID uuid.UUID, targetAccountName string, amount int64, currency string) (Transaction, error) {
	if targetAccountName == "" {
		targetAccountName = EscrowHoldsAccount
	}
	var posted Transaction
	err := s.store.inTx(ctx, func(q *walletdb.Queries) error {
		rfAcc, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{Name: RefundLiabilityAccount, Currency: currency})
		if err != nil {
			return err
		}
		dstAcc, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{Name: targetAccountName, Currency: currency})
		if err != nil {
			return err
		}
		posted, err = insertTransaction(ctx, q, NewTransaction{
			Description: fmt.Sprintf("escrow %s compensate failed refund %s", escrowID, refundID),
			Postings: []Posting{
				{AccountID: rfAcc.ID, Direction: Debit, Amount: amount, Currency: currency},
				{AccountID: dstAcc.ID, Direction: Credit, Amount: amount, Currency: currency},
			},
		})
		return err
	})
	return posted, err
}

// SettleBeneficiaryPayout clears beneficiary_payable into provider_clearing upon verified payout settlement.
func (s *Service) SettleBeneficiaryPayout(ctx context.Context, payoutID uuid.UUID, providerName string, amount int64, currency string) (Transaction, error) {
	var posted Transaction
	err := s.store.inTx(ctx, func(q *walletdb.Queries) error {
		payAcc, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{Name: BeneficiaryPayableAcct, Currency: currency})
		if err != nil {
			return err
		}
		clrAcc, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{Name: ProviderClearingAccount, Currency: currency})
		if err != nil {
			return err
		}
		posted, err = insertTransaction(ctx, q, NewTransaction{
			Description: fmt.Sprintf("payout %s settled via %s", payoutID, providerName),
			Postings: []Posting{
				{AccountID: payAcc.ID, Direction: Debit, Amount: amount, Currency: currency},
				{AccountID: clrAcc.ID, Direction: Credit, Amount: amount, Currency: currency},
			},
		})
		return err
	})
	return posted, err
}

// CompensateReversedPayout posts a compensating entry restoring beneficiary_payable when
// a previously settled payout is reversed by the provider.
func (s *Service) CompensateReversedPayout(ctx context.Context, payoutID uuid.UUID, providerName string, amount int64, currency string) (Transaction, error) {
	var posted Transaction
	err := s.store.inTx(ctx, func(q *walletdb.Queries) error {
		clrAcc, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{Name: ProviderClearingAccount, Currency: currency})
		if err != nil {
			return err
		}
		payAcc, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{Name: BeneficiaryPayableAcct, Currency: currency})
		if err != nil {
			return err
		}
		posted, err = insertTransaction(ctx, q, NewTransaction{
			Description: fmt.Sprintf("payout %s reversed via %s", payoutID, providerName),
			Postings: []Posting{
				{AccountID: clrAcc.ID, Direction: Debit, Amount: amount, Currency: currency},
				{AccountID: payAcc.ID, Direction: Credit, Amount: amount, Currency: currency},
			},
		})
		return err
	})
	return posted, err
}
