package wallet

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/fiston-user/payments/internal/fx"
	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
)

// System ledger accounts supporting Milestone 8 disputes, chargebacks, fees, and recoveries.
const (
	DisputeWithheldAccount   = "dispute_withheld"
	ChargebackLossAccount    = "chargeback_loss"
	DisputeFeeExpenseAccount = "dispute_fee_expense"
	DisputeRecoveredAccount  = "dispute_recovered"
)

// PostDisputeWithhold atomically debits a merchant's available wallet into dispute_withheld
// when a provider or settlement policy places verified dispute funds on holdback.
// It never permits merchant wallet balances to fall below zero.
func (s *Service) PostDisputeWithhold(
	ctx context.Context,
	disputeID, adjustmentID, merchantWalletID uuid.UUID,
	amount int64,
	currency string,
) (Transaction, error) {
	if err := fx.ValidatePaymentAmount(currency, amount); err != nil {
		var v apperr.ValidationError
		v.Add("amount", err.Error())
		return Transaction{}, v.Err()
	}
	var posted Transaction
	err := s.store.inTx(ctx, func(q *walletdb.Queries) error {
		whAcc, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{
			Name: DisputeWithheldAccount, Currency: currency,
		})
		if err != nil {
			return fmt.Errorf("%s %s: %w", DisputeWithheldAccount, currency, err)
		}
		if err := lockInOrder(ctx, q, merchantWalletID, whAcc.ID); err != nil {
			return err
		}
		mAcc, err := q.GetAccount(ctx, merchantWalletID)
		if err != nil || mAcc.Kind != KindWallet {
			return ErrWalletNotFound
		}
		if mAcc.Currency != currency {
			return ErrCurrencyMismatch
		}
		bal, err := q.GetAccountBalance(ctx, merchantWalletID)
		if err != nil {
			return err
		}
		if bal.Balance < amount {
			return fmt.Errorf("merchant wallet %s: %w", merchantWalletID, ErrInsufficientFunds)
		}
		posted, err = insertTransaction(ctx, q, NewTransaction{
			Description: fmt.Sprintf("dispute %s withhold %s", disputeID, adjustmentID),
			Postings: []Posting{
				{AccountID: mAcc.ID, Direction: Debit, Amount: amount, Currency: currency},
				{AccountID: whAcc.ID, Direction: Credit, Amount: amount, Currency: currency},
			},
		})
		return err
	})
	return posted, err
}

// PostDisputeWonReturn credits merchantWalletID once returned dispute funds are verified.
// When usesWithheld is true, funds are released from dispute_withheld; otherwise they
// settle from provider_clearing.
func (s *Service) PostDisputeWonReturn(
	ctx context.Context,
	disputeID, adjustmentID, merchantWalletID uuid.UUID,
	amount int64,
	currency string,
	usesWithheld bool,
) (Transaction, error) {
	if err := fx.ValidatePaymentAmount(currency, amount); err != nil {
		var v apperr.ValidationError
		v.Add("amount", err.Error())
		return Transaction{}, v.Err()
	}
	sourceName := ProviderClearingAccount
	if usesWithheld {
		sourceName = DisputeWithheldAccount
	}
	var posted Transaction
	err := s.store.inTx(ctx, func(q *walletdb.Queries) error {
		srcAcc, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{
			Name: sourceName, Currency: currency,
		})
		if err != nil {
			return fmt.Errorf("%s %s: %w", sourceName, currency, err)
		}
		if err := lockInOrder(ctx, q, srcAcc.ID, merchantWalletID); err != nil {
			return err
		}
		mAcc, err := q.GetAccount(ctx, merchantWalletID)
		if err != nil || mAcc.Kind != KindWallet {
			return ErrWalletNotFound
		}
		if mAcc.Currency != currency {
			return ErrCurrencyMismatch
		}
		if usesWithheld {
			bal, err := q.GetAccountBalance(ctx, srcAcc.ID)
			if err != nil {
				return err
			}
			if bal.Balance < amount {
				return fmt.Errorf("%s balance %d < %d: %w", DisputeWithheldAccount, bal.Balance, amount, ErrInsufficientFunds)
			}
		}
		posted, err = insertTransaction(ctx, q, NewTransaction{
			Description: fmt.Sprintf("dispute %s won return %s", disputeID, adjustmentID),
			Postings: []Posting{
				{AccountID: srcAcc.ID, Direction: Debit, Amount: amount, Currency: currency},
				{AccountID: mAcc.ID, Direction: Credit, Amount: amount, Currency: currency},
			},
		})
		return err
	})
	return posted, err
}

// PostDisputeLossDebit records a verified chargeback loss without double-debiting merchant_wallet.
// When usesWithheld is true, the prior holdback in dispute_withheld satisfies provider_clearing.
// Otherwise, merchantWalletID must hold sufficient available balance (never overdrawn).
func (s *Service) PostDisputeLossDebit(
	ctx context.Context,
	disputeID, adjustmentID, merchantWalletID uuid.UUID,
	providerCode string,
	amount int64,
	currency string,
	usesWithheld bool,
) (Transaction, error) {
	if err := fx.ValidatePaymentAmount(currency, amount); err != nil {
		var v apperr.ValidationError
		v.Add("amount", err.Error())
		return Transaction{}, v.Err()
	}
	creditAcctName := ChargebackLossAccount
	if strings.TrimSpace(providerCode) != "" {
		creditAcctName = ProviderClearingAccount
	}
	var posted Transaction
	err := s.store.inTx(ctx, func(q *walletdb.Queries) error {
		dstAcc, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{
			Name: creditAcctName, Currency: currency,
		})
		if err != nil {
			return fmt.Errorf("%s %s: %w", creditAcctName, currency, err)
		}
		if usesWithheld {
			whAcc, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{
				Name: DisputeWithheldAccount, Currency: currency,
			})
			if err != nil {
				return fmt.Errorf("%s %s: %w", DisputeWithheldAccount, currency, err)
			}
			if err := lockInOrder(ctx, q, whAcc.ID, dstAcc.ID); err != nil {
				return err
			}
			whBal, err := q.GetAccountBalance(ctx, whAcc.ID)
			if err != nil {
				return err
			}
			if whBal.Balance < amount {
				return fmt.Errorf("%s balance %d < %d: %w", DisputeWithheldAccount, whBal.Balance, amount, ErrInsufficientFunds)
			}
			posted, err = insertTransaction(ctx, q, NewTransaction{
				Description: fmt.Sprintf("dispute %s loss from withhold %s", disputeID, adjustmentID),
				Postings: []Posting{
					{AccountID: whAcc.ID, Direction: Debit, Amount: amount, Currency: currency},
					{AccountID: dstAcc.ID, Direction: Credit, Amount: amount, Currency: currency},
				},
			})
			return err
		}

		if err := lockInOrder(ctx, q, merchantWalletID, dstAcc.ID); err != nil {
			return err
		}
		mAcc, err := q.GetAccount(ctx, merchantWalletID)
		if err != nil || mAcc.Kind != KindWallet {
			return ErrWalletNotFound
		}
		if mAcc.Currency != currency {
			return ErrCurrencyMismatch
		}
		bal, err := q.GetAccountBalance(ctx, merchantWalletID)
		if err != nil {
			return err
		}
		if bal.Balance < amount {
			return fmt.Errorf("merchant wallet %s: %w", merchantWalletID, ErrInsufficientFunds)
		}
		posted, err = insertTransaction(ctx, q, NewTransaction{
			Description: fmt.Sprintf("dispute %s loss debit %s", disputeID, adjustmentID),
			Postings: []Posting{
				{AccountID: mAcc.ID, Direction: Debit, Amount: amount, Currency: currency},
				{AccountID: dstAcc.ID, Direction: Credit, Amount: amount, Currency: currency},
			},
		})
		return err
	})
	return posted, err
}

// PostDisputeFee debits a verified dispute fee from merchantWalletID to dispute_fee_expense.
func (s *Service) PostDisputeFee(
	ctx context.Context,
	disputeID, adjustmentID, merchantWalletID uuid.UUID,
	amount int64,
	currency string,
) (Transaction, error) {
	if err := fx.ValidatePaymentAmount(currency, amount); err != nil {
		var v apperr.ValidationError
		v.Add("amount", err.Error())
		return Transaction{}, v.Err()
	}
	var posted Transaction
	err := s.store.inTx(ctx, func(q *walletdb.Queries) error {
		feeAcc, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{
			Name: DisputeFeeExpenseAccount, Currency: currency,
		})
		if err != nil {
			return fmt.Errorf("%s %s: %w", DisputeFeeExpenseAccount, currency, err)
		}
		if err := lockInOrder(ctx, q, merchantWalletID, feeAcc.ID); err != nil {
			return err
		}
		mAcc, err := q.GetAccount(ctx, merchantWalletID)
		if err != nil || mAcc.Kind != KindWallet {
			return ErrWalletNotFound
		}
		if mAcc.Currency != currency {
			return ErrCurrencyMismatch
		}
		bal, err := q.GetAccountBalance(ctx, merchantWalletID)
		if err != nil {
			return err
		}
		if bal.Balance < amount {
			return fmt.Errorf("merchant wallet %s: %w", merchantWalletID, ErrInsufficientFunds)
		}
		posted, err = insertTransaction(ctx, q, NewTransaction{
			Description: fmt.Sprintf("dispute %s fee %s", disputeID, adjustmentID),
			Postings: []Posting{
				{AccountID: mAcc.ID, Direction: Debit, Amount: amount, Currency: currency},
				{AccountID: feeAcc.ID, Direction: Credit, Amount: amount, Currency: currency},
			},
		})
		return err
	})
	return posted, err
}

// PostDisputeCompensatingReversal posts an exact opposing double-entry transaction
// reversing originalTxID without modifying or deleting posted ledger entries.
func (s *Service) PostDisputeCompensatingReversal(
	ctx context.Context,
	disputeID, adjustmentID, originalTxID uuid.UUID,
	reason string,
) (Transaction, error) {
	var posted Transaction
	err := s.store.inTx(ctx, func(q *walletdb.Queries) error {
		origEntries, err := q.ListTransactionEntriesForReversal(ctx, originalTxID)
		if err != nil {
			return fmt.Errorf("list original entries %s: %w", originalTxID, err)
		}
		if len(origEntries) < 2 {
			return fmt.Errorf("original transaction %s has insufficient entries to reverse", originalTxID)
		}
		acctIDs := make([]uuid.UUID, 0, len(origEntries))
		for _, e := range origEntries {
			acctIDs = append(acctIDs, e.AccountID)
		}
		slices.SortFunc(acctIDs, func(a, b uuid.UUID) int {
			return bytes.Compare(a[:], b[:])
		})
		acctIDs = slices.Compact(acctIDs)
		for _, id := range acctIDs {
			if _, err := q.LockAccount(ctx, id); err != nil {
				return fmt.Errorf("lock account %s: %w", id, err)
			}
		}
		postings := make([]Posting, 0, len(origEntries))
		for _, e := range origEntries {
			invDir := Credit
			if Direction(e.Direction) == Credit {
				invDir = Debit
				// Guard against overdrawing any user/merchant wallet during compensating debit.
				acc, err := q.GetAccount(ctx, e.AccountID)
				if err != nil {
					return err
				}
				if acc.Kind == KindWallet {
					bal, err := q.GetAccountBalance(ctx, e.AccountID)
					if err != nil {
						return err
					}
					if bal.Balance < e.Amount {
						return fmt.Errorf("wallet %s: %w", e.AccountID, ErrInsufficientFunds)
					}
				}
			}
			postings = append(postings, Posting{
				AccountID: e.AccountID,
				Direction: invDir,
				Amount:    e.Amount,
				Currency:  e.Currency,
			})
		}
		posted, err = insertTransaction(ctx, q, NewTransaction{
			Description: fmt.Sprintf("dispute %s reversal %s (%s)", disputeID, adjustmentID, strings.TrimSpace(reason)),
			Postings:    postings,
		})
		return err
	})
	return posted, err
}
