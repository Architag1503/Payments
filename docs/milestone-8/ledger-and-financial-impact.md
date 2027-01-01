# Milestone 8 — Financial Impact & Double-Entry Ledger Integration

## 1. System Accounts (`db/wallet/migrations/000019_disputes_chargebacks.up.sql`)

Reuses Paynest's single double-entry ledger (`accounts`, `transactions`, `entries`, `account_balances`, `DEFERRABLE check_transaction_balanced` triggers) with 4 dispute system accounts per supported currency (`EUR`, `GBP`, `INR`, `JPY`, `USD`):
- `dispute_withheld`: Tracks verified funds temporarily withheld/reserved by provider or Paynest while a dispute is contested.
- `chargeback_loss`: Tracks confirmed unrecoverable lost chargeback principal / clearing settlement impact when settled.
- `dispute_fee_expense`: Tracks explicit verified dispute/chargeback fees charged by providers.
- `dispute_recovered`: Tracks verified returned funds credited after a won dispute.

## 2. Journal Entry Examples (Integer Minor Units)

### A. Dispute Opened (`OPEN` — Informational Only)
- **0 ledger entries posted.** Opening a complaint or receiving notice does not fabricate debits unless accompanied by a verified provider financial event.

### B. Verified Provider Withhold / Holdback (`INR 10,000` = `1000000` minor)
- Debit: `merchant_wallet` `1000000` INR
- Credit: `dispute_withheld` `1000000` INR
- *Insufficient Balance Guard*: If `merchant_wallet` available balance `< withheld_amount`, Paynest does **not** drive `merchant_wallet` negative (preserving `overdrawn_wallet` invariant); the adjustment records `REQUIRES_RECONCILIATION` / `INSUFFICIENT_MERCHANT_BALANCE`, flags the dispute `REQUIRES_RECONCILIATION`, and alerts ops.

### C. Explicit Verified Dispute Fee (`INR 500` = `50000` minor)
- Debit: `merchant_wallet` `50000` INR
- Credit: `dispute_fee_expense` `50000` INR

### D. Dispute `WON` — Status Only vs Verified Return of Withheld Funds (`1000000` minor)
1. When `dispute.won` webhook arrives WITHOUT financial return confirmation: `dispute.status = 'WON'`, `financial_status = 'RETURN_PENDING'` (**0 ledger entries** until return confirmed).
2. When provider confirms `WON_FUNDS_RETURNED` (releasing prior `1000000` withhold):
   - Debit: `dispute_withheld` `1000000` INR
   - Credit: `merchant_wallet` `1000000` INR
   (If no prior withhold existed and clearing returned funds: Debit `provider_clearing` `1000000` -> Credit `merchant_wallet` `1000000`!)

### E. Dispute `LOST` After Prior Withhold (`1000000` minor)
- Prior withhold ALREADY debited `merchant_wallet` into `dispute_withheld`! Therefore settling loss posts ONLY:
  - Debit: `dispute_withheld` `1000000` INR
  - Credit: `provider_clearing` `1000000` INR
- **Zero double debit** to `merchant_wallet`. (If NO prior withhold existed: Debit `merchant_wallet` -> Credit `provider_clearing` / `chargeback_loss`.)

### F. Adjustment Reversal (Compensating Only — Zero `UPDATE`/`DELETE`)
- Swaps Debit & Credit accounts cleanly for the original `ledger_tx_id`, linking `reverses_adjustment_id`.
