# Financial Metric Definitions & Accounting Semantics

Every monetary metric is computed and stored in exact integer minor units (`int64`, e.g., cents for `USD`/`EUR`/`GBP`, paise for `INR`, yen for `JPY`) and isolated strictly by currency and `actor_role` (`merchant`, `customer`, `wallet_owner`, `platform`).

## 1. Eligible Transaction Lifecycle Rules

| Domain Event / State | Included in Completed Totals? | Metric Treatment |
|---|---|---|
| `payment.created` / `PENDING` / `AUTHORIZED` | **No** | Tracked solely in `pending_count`; excluded from `completed_payments_minor`, `incoming_funds_minor`, `outgoing_funds_minor`, and budget spending. |
| `payment.succeeded` / `payment.recovered` | **Yes** | Transitions pending fact (`pending_count -= 1`, `completed_count += 1`); adds merchant `completed_payments_minor` + `incoming_funds_minor`; adds customer `outgoing_funds_minor` + budget spend (unless merchant = customer). |
| `payment.failed` / `expired` / `cancelled` | **No** | Increments `failed_count`; excluded from monetary volume and budgets. |
| `payment.refunded` (`SUCCEEDED`) | **Refund bucket** | Increments `refunds_minor` & `refund_count`. **Never** counted as earned income; on customer side, reduces budget net spend (`net_spent = spent - refunded`). |
| `wallet.deposit.completed` | **Yes** | Adds `incoming_funds_minor` (`salary_and_income` default rule); excluded from expense budgets. |
| `transfer.completed` (`is_self_transfer = false`) | **Yes** | Adds `wallet_transfers_out_minor` + `outgoing_funds_minor` (sender) and `wallet_transfers_in_minor` + `incoming_funds_minor` (receiver). |
| `transfer` (`is_self_transfer = true`) | **Internal only** | Flagged `is_self_transfer = true`, `exclude_from_budget = true`; recorded in `wallet_transfers_*_minor` without inflating external spending or budgets. |
| `wallet.conversion.completed` | **FX + Fee** | Reallocates currency position; records `fees_minor += fee_minor` without counting principal conversion as expense/income. |
| `escrow.held` | **Held liability** | Increments `escrow_held_minor`; never treated as expense. |
| `escrow.released` | **Released** | Increments `escrow_released_minor`. |
| `payout.succeeded` | **Yes** | Increments `payouts_minor` & `outgoing_funds_minor`. Failed/timeout payouts never report as completed payouts. |
| `dispute.adjustment_completed` | **By adjustment type** | `CHARGEBACK_DEBIT`/`LOSS_SETTLED`/`WITHHELD` -> `dispute_debits_minor`; `FEE_CHARGED` -> `fees_minor`; `RETURNED`/`REVERSED` -> `dispute_recoveries_minor`. |

## 2. Exact Metric Formulas

- **`net_cash_flow_minor`**:
  `incoming_funds_minor - outgoing_funds_minor` (for completed external flows in the currency & role).
- **`average_transaction_minor`**:
  `floor((incoming_funds_minor + outgoing_funds_minor) / completed_count)` when `completed_count > 0`, else `0`.
- **`success_rate_bps`**:
  `floor((completed_count * 10000) / (completed_count + failed_count + pending_count))` (`0` when denominator is `0`).
- **`refund_rate_bps`**:
  `floor((refunds_minor * 10000) / completed_payments_minor)` (`0` when `completed_payments_minor == 0`).
- **`dispute_rate_bps`**:
  `floor((dispute_count * 10000) / total_tx_count)`.
- **Comparative Difference**:
  `absolute_diff_minor = current_minor - previous_minor`.
  When `hasHistoricalData == false || previous_minor == 0`: `insufficient_data = true`, `trend_direction = "insufficient_data"`, `percentage_diff = null` (guaranteeing zero `NaN` or `Infinity`).

## 3. Reporting Period & Timezone Rules
- Supported presets: `today`, `yesterday`, `current_week` (ISO Monday start), `previous_week`, `current_month`, `previous_month`, `current_quarter`, `previous_quarter`, `current_year`, `previous_year`, `custom`.
- Windows resolve `[StartUTC, EndUTC)` in the caller/tenant IANA timezone (`time.Date` calendar arithmetic) honoring variable month lengths (`28/29/30/31`), leap years (`2024-02-29`), fiscal year start months (`1..12`), and DST transitions (`23h`/`25h` local days) without naive `24h` addition.
