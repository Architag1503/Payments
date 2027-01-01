package wallet

import (
	"context"
	"fmt"

	"github.com/fiston-user/payments/internal/fx"
	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
)

// ProviderClearingAccount is the debit-normal system account representing funds
// owed/collected through external payment providers prior to settlement.
const ProviderClearingAccount = "provider_clearing"

// SettleWalletCheckout atomically debits payerWalletID (owned by payerUserID)
// and credits merchantWalletID inside the active transaction or a new retrying tx.
// The posted ledger Transaction is returned so callers commit payment state and
// outbox events atomically with balanced entries.
func (s *Service) SettleWalletCheckout(
	ctx context.Context,
	payerUserID, payerWalletID, merchantWalletID, paymentID uuid.UUID,
	amount int64,
	currency string,
) (Transaction, error) {
	if payerUserID == uuid.Nil {
		return Transaction{}, apperr.ErrUnauthenticated
	}
	var v apperr.ValidationError
	if err := fx.ValidatePaymentAmount(currency, amount); err != nil {
		v.Add("amount", err.Error())
	}
	if payerWalletID == uuid.Nil {
		v.Add("wallet_id", "must be a valid wallet UUID")
	}
	if merchantWalletID == uuid.Nil {
		v.Add("merchant_wallet_id", "must be a valid wallet UUID")
	}
	if payerWalletID != uuid.Nil && payerWalletID == merchantWalletID {
		v.Add("wallet_id", "payer wallet must differ from merchant wallet")
	}
	if err := v.Err(); err != nil {
		return Transaction{}, err
	}

	var posted Transaction
	err := s.store.inTx(ctx, func(q *walletdb.Queries) error {
		if err := lockInOrder(ctx, q, payerWalletID, merchantWalletID); err != nil {
			return err
		}
		payer, err := q.GetAccount(ctx, payerWalletID)
		if err != nil {
			return ErrWalletNotFound
		}
		if payer.Kind != KindWallet || payer.OwnerID == nil || *payer.OwnerID != payerUserID {
			return ErrWalletNotFound
		}
		merchant, err := q.GetAccount(ctx, merchantWalletID)
		if err != nil {
			return ErrWalletNotFound
		}
		if merchant.Kind != KindWallet {
			return ErrWalletNotFound
		}
		if payer.Currency != currency || merchant.Currency != currency {
			return ErrCurrencyMismatch
		}
		if payer.Frozen || merchant.Frozen {
			return ErrWalletFrozen
		}
		bal, err := q.GetAccountBalance(ctx, payer.ID)
		if err != nil {
			return fmt.Errorf("get balance %s: %w", payer.ID, err)
		}
		if bal.Balance < amount {
			return fmt.Errorf("wallet %s: %w", payer.ID, ErrInsufficientFunds)
		}

		posted, err = insertTransaction(ctx, q, NewTransaction{
			Description: "checkout payment " + paymentID.String(),
			Postings: []Posting{
				{AccountID: payer.ID, Direction: Debit, Amount: amount, Currency: currency},
				{AccountID: merchant.ID, Direction: Credit, Amount: amount, Currency: currency},
			},
		})
		return err
	})
	if err != nil {
		return Transaction{}, err
	}
	return posted, nil
}

// SettleProviderCheckout posts a balanced double-entry settlement from the
// provider_clearing system account into merchantWalletID when an external
// payment provider confirms payment completion.
func (s *Service) SettleProviderCheckout(
	ctx context.Context,
	merchantWalletID, paymentID uuid.UUID,
	providerName string,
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
		if _, err := q.LockAccount(ctx, merchantWalletID); err != nil {
			return ErrWalletNotFound
		}
		merchant, err := q.GetAccount(ctx, merchantWalletID)
		if err != nil || merchant.Kind != KindWallet {
			return ErrWalletNotFound
		}
		if merchant.Currency != currency {
			return ErrCurrencyMismatch
		}
		if merchant.Frozen {
			return ErrWalletFrozen
		}
		clearing, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{
			Name:     ProviderClearingAccount,
			Currency: currency,
		})
		if err != nil {
			return fmt.Errorf("provider_clearing account for %s: %w", currency, err)
		}
		posted, err = insertTransaction(ctx, q, NewTransaction{
			Description: fmt.Sprintf("provider %s checkout %s", providerName, paymentID),
			Postings: []Posting{
				{AccountID: clearing.ID, Direction: Debit, Amount: amount, Currency: currency},
				{AccountID: merchant.ID, Direction: Credit, Amount: amount, Currency: currency},
			},
		})
		return err
	})
	if err != nil {
		return Transaction{}, err
	}
	return posted, nil
}
