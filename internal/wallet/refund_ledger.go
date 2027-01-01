package wallet

import (
	"context"
	"fmt"

	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
)

type transferIdempKey struct{}

// WithTransferIdempotencyKey attaches the client's Idempotency-Key header for
// downstream approval-policy gating without altering the Service.Transfer signature.
func WithTransferIdempotencyKey(ctx context.Context, key string) context.Context {
	return context.WithValue(ctx, transferIdempKey{}, key)
}

func transferIdempKeyFromContext(ctx context.Context) string {
	v, _ := ctx.Value(transferIdempKey{}).(string)
	return v
}

// TransferApprovalRequired is returned when an active wallet.transfer approval policy gates execution.
type TransferApprovalRequired struct {
	ApprovalRequestID uuid.UUID `json:"approval_request_id"`
	Status            string    `json:"status"`
	ApprovalRequest   any       `json:"approval_request,omitempty"`
}

func (e *TransferApprovalRequired) Error() string {
	return fmt.Sprintf("transfer requires approval: %s (%s)", e.ApprovalRequestID, e.Status)
}

// TransferApprovalGate evaluates merchant approval policies before moving wallet funds.
type TransferApprovalGate func(ctx context.Context, txStore *Store, from, to Account, amount Money, idempotencyKey string) (*TransferApprovalRequired, error)

// PostPaymentWalletRefund settles a standalone checkout payment refund atomically from
// merchant_wallet to payer_wallet inside a single double-entry transaction.
func (s *Service) PostPaymentWalletRefund(
	ctx context.Context,
	paymentID, refundID, merchantWalletID, payerWalletID uuid.UUID,
	amount int64,
	currency string,
) (Transaction, error) {
	var posted Transaction
	err := s.store.inTx(ctx, func(q *walletdb.Queries) error {
		if err := lockInOrder(ctx, q, merchantWalletID, payerWalletID); err != nil {
			return err
		}
		mAcc, err := q.GetAccount(ctx, merchantWalletID)
		if err != nil || mAcc.Kind != KindWallet {
			return ErrWalletNotFound
		}
		pAcc, err := q.GetAccount(ctx, payerWalletID)
		if err != nil || pAcc.Kind != KindWallet {
			return ErrWalletNotFound
		}
		if mAcc.Currency != currency || pAcc.Currency != currency {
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
			Description: fmt.Sprintf("payment %s wallet refund %s", paymentID, refundID),
			Postings: []Posting{
				{AccountID: mAcc.ID, Direction: Debit, Amount: amount, Currency: currency},
				{AccountID: pAcc.ID, Direction: Credit, Amount: amount, Currency: currency},
			},
		})
		return err
	})
	return posted, err
}

// ReservePaymentProviderRefund moves available merchant funds into refund_liability
// prior to invoking an external payment provider RefundPayment call.
func (s *Service) ReservePaymentProviderRefund(
	ctx context.Context,
	paymentID, refundID, merchantWalletID uuid.UUID,
	amount int64,
	currency string,
) (Transaction, error) {
	var posted Transaction
	err := s.store.inTx(ctx, func(q *walletdb.Queries) error {
		rfAcc, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{
			Name: RefundLiabilityAccount, Currency: currency,
		})
		if err != nil {
			return fmt.Errorf("%s %s: %w", RefundLiabilityAccount, currency, err)
		}
		if err := lockInOrder(ctx, q, merchantWalletID, rfAcc.ID); err != nil {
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
			Description: fmt.Sprintf("payment %s reserve provider refund %s", paymentID, refundID),
			Postings: []Posting{
				{AccountID: mAcc.ID, Direction: Debit, Amount: amount, Currency: currency},
				{AccountID: rfAcc.ID, Direction: Credit, Amount: amount, Currency: currency},
			},
		})
		return err
	})
	return posted, err
}

// SettlePaymentProviderRefund clears refund_liability into provider_clearing once the PSP confirms settlement.
func (s *Service) SettlePaymentProviderRefund(
	ctx context.Context,
	paymentID, refundID uuid.UUID,
	providerName string,
	amount int64,
	currency string,
) (Transaction, error) {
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
			Description: fmt.Sprintf("payment %s settle provider %s refund %s", paymentID, providerName, refundID),
			Postings: []Posting{
				{AccountID: rfAcc.ID, Direction: Debit, Amount: amount, Currency: currency},
				{AccountID: clrAcc.ID, Direction: Credit, Amount: amount, Currency: currency},
			},
		})
		return err
	})
	return posted, err
}

// CompensatePaymentProviderRefund restores merchant_wallet balance if a provider refund fails definitively.
func (s *Service) CompensatePaymentProviderRefund(
	ctx context.Context,
	paymentID, refundID, merchantWalletID uuid.UUID,
	amount int64,
	currency string,
) (Transaction, error) {
	var posted Transaction
	err := s.store.inTx(ctx, func(q *walletdb.Queries) error {
		rfAcc, err := q.GetSystemAccount(ctx, walletdb.GetSystemAccountParams{Name: RefundLiabilityAccount, Currency: currency})
		if err != nil {
			return err
		}
		if err := lockInOrder(ctx, q, rfAcc.ID, merchantWalletID); err != nil {
			return err
		}
		posted, err = insertTransaction(ctx, q, NewTransaction{
			Description: fmt.Sprintf("payment %s compensate failed refund %s", paymentID, refundID),
			Postings: []Posting{
				{AccountID: rfAcc.ID, Direction: Debit, Amount: amount, Currency: currency},
				{AccountID: merchantWalletID, Direction: Credit, Amount: amount, Currency: currency},
			},
		})
		return err
	})
	return posted, err
}
