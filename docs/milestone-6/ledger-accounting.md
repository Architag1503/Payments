# Milestone 6: Double-Entry Ledger Accounting

## 1. Existing Chart of Accounts Reuse & Additions

Milestone 6 builds directly on Paynest's existing double-entry tables (`accounts`, `transactions`, `entries`, `account_balances`) with deferred `check_transaction_balanced()` commit verification and `forbid_ledger_changes` append-only triggers.

### Existing Accounts Reused
- **User / Merchant Wallets** (`kind = 'wallet'`, `normal_balance = 'credit'`): Spendable wallet liabilities per owner and currency.
- **`provider_clearing`** (`kind = 'system'`, `normal_balance = 'debit'`): Net receivable collected via external payment providers (and credited when external PSP refunds or payouts settle out of provider balances).
- **`holds`** (`kind = 'system'`, `normal_balance = 'credit'`): Transfer saga holds (`internal/wallet/holds.go`).

### New Escrow System Accounts (`000017_escrow_split_payments.up.sql`, per currency `EUR/GBP/INR/JPY/USD`)
- **`escrow_clearing`** (`kind = 'system'`, `normal_balance = 'credit'`): Collected escrow funding prior to explicit `PlaceHold` (`auto_hold=false`).
- **`escrow_holds`** (`kind = 'system'`, `normal_balance = 'credit'`): Reserved escrow funds held against release or refund. Excluded from every wallet's `account_balances.balance`.
- **`refund_liability`** (`kind = 'system'`, `normal_balance = 'credit'`): Funds reserved for in-flight external PSP refunds (`REFUND_PENDING` / `UNKNOWN`).
- **`beneficiary_payable`** (`kind = 'system'`, `normal_balance = 'credit'`): Obligations created on release/split allocation for external payout beneficiaries awaiting verified PSP payout settlement.
- **`escrow_fees`** (`kind = 'system'`, `normal_balance = 'credit'`): Explicit configured platform fee revenue recognized on release/split execution.

---

## 2. Wallet Balance Calculation Definitions

For any Paynest wallet `W` (`accounts.id = W`, `kind = 'wallet'`):

1. **Available Balance (`available_balance`)**:
   - Directly equals `account_balances.balance` (`SUM(credits) - SUM(debits)` on `W`).
   - Because transfer holds (`holds`), escrow holds (`escrow_holds`), and escrow funding debits move money out of `W` (or keep collected escrow funds in `escrow_holds` until released to `W`), ordinary `Transfer`, `Hold`, `Convert`, and `SettleWalletCheckout` operations check `account_balances.balance` and **cannot** touch held funds.
2. **Held / Reserved Balance (`held_balance`)**:
   - `transfer_holds_balance`: `COALESCE(SUM(amount), 0)` from `holds` where `wallet_id = W AND status = 'held'`.
   - `escrow_held_balance`: `COALESCE(SUM(funded_amount - released_amount - refunded_amount - pending_refund_amount), 0)` from `escrow_arrangements` where `merchant_wallet_id = W AND status IN ('FUNDED','HELD','RELEASE_PENDING','PARTIALLY_RELEASED','REFUND_PENDING','PARTIALLY_REFUNDED','DISPUTED')`.
   - `held_balance = transfer_holds_balance + escrow_held_balance`.
3. **Pending Payout Balance (`pending_payout_balance`)**:
   - `COALESCE(SUM(amount), 0)` from `payout_instructions` where `(wallet_id = W OR beneficiary belongs to W owner)` and `status IN ('NOT_STARTED','QUEUED','PROCESSING','PENDING','FAILED','UNKNOWN','REQUIRES_RECONCILIATION')`.
4. **Total Balance (`total_balance`)**:
   - `available_balance + held_balance` (with `pending_payout_balance` exposed alongside for full operational visibility).

---

## 3. Journal Entry Examples (Adapted to Paynest Ledger)

All amounts are integer minor units (`int64`). Every example below uses `INR` (`1000000` minor units = INR 10,000.00).

### 3.1 Initial Funding (External Provider, `auto_hold=false`)
Customer pays INR 10,000 via `sandbox_a`:
| Account | Direction | Amount | Effect |
|---|---|---|---|
| `provider_clearing` (system, debit-normal) | `debit` | `1000000` | +10,000.00 PSP receivable |
| `escrow_clearing` (system, credit-normal) | `credit` | `1000000` | +10,000.00 collected escrow clearing |

*(When funding via Paynest Wallet `payer_wallet`, `payer_wallet` is debited instead of `provider_clearing`.)*

### 3.2 Internal Hold (`PlaceHold`)
Moving collected funds into `escrow_holds` (done atomically with funding when `auto_hold=true`):
| Account | Direction | Amount | Effect |
|---|---|---|---|
| `escrow_clearing` (system, credit-normal) | `debit` | `1000000` | -10,000.00 escrow clearing (now 0) |
| `escrow_holds` (system, credit-normal) | `credit` | `1000000` | +10,000.00 reserved escrow liability |

*(If placing a hold directly from a Paynest Wallet `W`, `W` is debited `1000000` and `escrow_holds` is credited `1000000`.)*

### 3.3 Full Release (Direct to Merchant Wallet, No Split)
Releasing INR 10,000 to `merchant_wallet`:
| Account | Direction | Amount | Effect |
|---|---|---|---|
| `escrow_holds` (system, credit-normal) | `debit` | `1000000` | -10,000.00 held liability (now 0) |
| `merchant_wallet` (wallet, credit-normal) | `credit` | `1000000` | +10,000.00 spendable merchant balance |

### 3.4 Partial Release (INR 4,000 of INR 10,000)
| Account | Direction | Amount | Effect |
|---|---|---|---|
| `escrow_holds` (system, credit-normal) | `debit` | `400000` | -4,000.00 (remaining held: 6,000.00) |
| `merchant_wallet` (wallet, credit-normal) | `credit` | `400000` | +4,000.00 spendable merchant balance |

### 3.5 Partial & Full Refund (External PSP)
**Step A — Reserve Refund (`REFUND_PENDING`)** for INR 3,000:
| Account | Direction | Amount | Effect |
|---|---|---|---|
| `escrow_holds` (system, credit-normal) | `debit` | `300000` | -3,000.00 from held balance |
| `refund_liability` (system, credit-normal) | `credit` | `300000` | +3,000.00 awaiting PSP refund settlement |

**Step B1 — PSP Refund Confirmed (`SUCCEEDED`)**:
| Account | Direction | Amount | Effect |
|---|---|---|---|
| `refund_liability` (system, credit-normal) | `debit` | `300000` | -3,000.00 clears refund liability |
| `provider_clearing` (system, debit-normal) | `credit` | `300000` | -3,000.00 reduces net PSP receivable |

**Step B2 — PSP Refund Failed Definitively (Compensating Entry)**:
| Account | Direction | Amount | Effect |
|---|---|---|---|
| `refund_liability` (system, credit-normal) | `debit` | `300000` | -3,000.00 reverses pending refund |
| `escrow_holds` (system, credit-normal) | `credit` | `300000` | +3,000.00 restores held balance |

*(For a Paynest Wallet-funded escrow, refund posts `DR escrow_holds -> CR payer_wallet` atomically.)*

### 3.6 Split Allocation Release (Scenario 3: INR 10,000 -> 50% Beneficiary A Payout, 30% Beneficiary B Wallet, 20% Merchant Wallet, + Optional Platform Fee)
Suppose `platform_fee = 0`, Beneficiary A (`provider_payout`: 50% = 5,000), Beneficiary B (`wallet`: 30% = 3,000), Merchant (`wallet`: 20% = 2,000):
| Account | Direction | Amount | Effect |
|---|---|---|---|
| `escrow_holds` (system, credit-normal) | `debit` | `1000000` | -10,000.00 clears escrow hold |
| `beneficiary_payable` (system, credit-normal) | `credit` | `500000` | +5,000.00 payable obligation to Beneficiary A |
| `beneficiary_B_wallet` (wallet, credit-normal) | `credit` | `300000` | +3,000.00 settled to Beneficiary B wallet |
| `merchant_wallet` (wallet, credit-normal) | `credit` | `200000` | +2,000.00 settled to Merchant wallet |

*(When an explicit platform fee `F` is configured, `escrow_fees` is credited `F` in the same balanced transaction.)*

### 3.7 Beneficiary Payout Success
When `PayoutProvider` confirms Beneficiary A payout INR 5,000 `SUCCEEDED`:
| Account | Direction | Amount | Effect |
|---|---|---|---|
| `beneficiary_payable` (system, credit-normal) | `debit` | `500000` | -5,000.00 clears obligation |
| `provider_clearing` (system, debit-normal) | `credit` | `500000` | -5,000.00 settles against PSP balance |

### 3.8 Beneficiary Payout Failure
- **No settlement entry is posted.** `beneficiary_payable` retains `500000` credit (`payout_instructions.status = 'FAILED'`).
- A failed payout can NEVER look completed in either `payout_instructions` or `entries`.

### 3.9 Payout Reversal / Reconciliation Correction
If a previously `SUCCEEDED` payout is later reversed by the provider (`payout.reversed` webhook or reconciliation):
| Account | Direction | Amount | Effect |
|---|---|---|---|
| `provider_clearing` (system, debit-normal) | `debit` | `500000` | +5,000.00 restores PSP clearing |
| `beneficiary_payable` (system, credit-normal) | `credit` | `500000` | +5,000.00 restores payable obligation for investigation/re-payout |

*(Posted transactions are never updated or deleted; every correction uses a new compensating transaction.)*
