# Paynest Wallet Payment Integration

Paynest Wallet checkout executes inside the `wallet` PostgreSQL transaction boundary (`internal/wallet/checkout_ledger.go` + `internal/checkout/service.go`) so double-entry accounting and payment state move as one indivisible unit.

## Double-Entry Postings

### 1. Paynest Wallet Checkout (`paynest_wallet`)
- **Debit:** `payer_wallet_id` (customer's wallet)
- **Credit:** `merchant_wallet_id` (merchant's wallet)
- Verified at `COMMIT` by deferred constraint trigger `check_transaction_balanced()`.

### 2. External Provider Settlement (`sandbox_card`, `sandbox_upi`)
- **Debit:** `provider_clearing` (system debit-normal receivable account per currency, seeded in migration `000012`)
- **Credit:** `merchant_wallet_id` (merchant's wallet)

## Concurrency & Failure Handling
- Accounts are locked in deterministic ascending UUID order (`lockInOrder`) with `SELECT ... FOR UPDATE`, eliminating AB-BA deadlocks under concurrent cross-checkouts.
- Payer ownership (`payer.owner_id == authenticatedCustomerID`), currency match (`payer.currency == link.currency`), frozen flags, and balance (`balance >= amount`) are validated after locking inside the retrying `READ COMMITTED` transaction.
- When `paynest_wallet` fails validation (`insufficient_funds`, `wallet_frozen`, `currency_mismatch`), ledger tables remain untouched, an audited `FAILED` payment attempt is logged (`payment_state_events` + `wallet.payment.failed.v1`), and the checkout session remains `open` so the customer can fund their wallet or select another method.
- **Note on Merchant Payouts:** Collected funds remain safely in the merchant's Paynest ledger wallet (`accounts.kind = 'wallet'`). Automated bank payouts/sweeps remain out of Milestone 3 scope and are handled as a separate downstream settlement domain.
