# Immutable Invoice Engine

`internal/subscription/invoice.go` implements Paynest's canonical invoice generation, merchant-scoped concurrency-safe numbering, extensible tax evaluation, snapshot preservation, settlement, and safe voiding.

## 1. Invoice Generation Workflow

```mermaid
flowchart TD
    Start["Billing Cycle C1 Ready\nCreateOrReuseInvoiceTx"] --> CheckCycle{"cycle.InvoiceID set or\nGetInvoiceByBillingCycle found?"}
    CheckCycle -->|Yes| Reuse["Return existing immutable Invoice\nIncrement invoice_reuse metric"]
    CheckCycle -->|No| AllocSeq["NextInvoiceSequence(merchant_id)\nINSERT ... ON CONFLICT DO UPDATE sequence + 1"]
    AllocSeq --> FormatNum["Format INV-{MERCHANT_PREFIX8}-{SEQ:06d}"]
    FormatNum --> Snapshot["Serialize PlanSnapshot\n(plan_id, price_version_id, version, tax config)"]
    Snapshot --> CalcTax["TaxCalculator.CalculateTax(TaxInput)\n(NoTaxCalculator or ConfiguredTaxCalculator)"]
    CalcTax --> InsertInv["INSERT INTO invoices (status=OPEN, UNIQUE billing_cycle_id)"]
    InsertInv --> InsertItems["INSERT INTO invoice_line_items\n(append-only for wallet_app)"]
    InsertItems --> UpdateCycle["Update billing_cycles.invoice_id"]
    UpdateCycle --> Outbox["Enqueue wallet.invoice.created.v1 & finalized.v1"]
```

## 2. Concurrency-Safe Merchant Invoice Numbering

- Table `invoice_sequences (merchant_id PRIMARY KEY, last_sequence bigint)` allocates sequential integers inside the invoice transaction via an atomic PostgreSQL `INSERT ... ON CONFLICT (merchant_id) DO UPDATE SET last_sequence = invoice_sequences.last_sequence + 1 RETURNING last_sequence`.
- Numbers match `INV-{MERCHANT_UUID_PREFIX8}-{000001}` and are guarded by `UNIQUE (merchant_id, invoice_number)`.
- Timestamps are never used for sequence uniqueness, eliminating millisecond collisions under burst traffic.
- Voided invoices keep their allocated sequential number permanently so historical gaps cannot be reused.

## 3. Financial Immutability Guarantees

1. **PostgreSQL Trigger (`enforce_invoice_immutability`)**: Attached `BEFORE UPDATE` on `invoices`. Once status reaches `PAID`, all financial fields (`total_minor`, `subtotal_minor`, `tax_minor`, `discount_minor`, `currency`, `plan_snapshot`, `invoice_number`) are locked against modification—any attempt raises SQL exception `SQLSTATE 22000`.
2. **Append-Only `invoice_line_items`**: Role `wallet_app` holds only `SELECT, INSERT` (`REVOKE UPDATE, DELETE` in migration `000015`). Verified via `SQLSTATE 42501` in `TestNeonIntegration`.
3. **Price & Plan Isolation**: Each `invoices.plan_snapshot` stores `jsonb` fields (`PlanID`, `PlanName`, `PriceVersionID`, `PriceVersion`, `AmountMinor`, `TaxMode`, `TaxRateBps`) at issuance time. Subsequent calls to `PATCH /v1/subscription-plans/{id}` mint a new `subscription_prices` version and never alter issued invoices.

## 4. Extensible Tax Architecture

`internal/subscription/tax.go` defines `TaxCalculator`:
- **`NoTaxCalculator`**: Returns `0` (`mode="none"`, `rule_name="no_tax_configured"`).
- **`ConfiguredTaxCalculator`**:
  - Supports `"none"`, `"external"` (merchant supplies validated minor units), `"exclusive"` (integer ceiling bps `(taxable * TaxRateBps + 9999) / 10000`), and `"inclusive"`.
  - Rejects `"exclusive"` / `"inclusive"` with `ErrTaxConfigRequired` if verified `TaxConfigRef` or `TaxRateBps` is absent—no statutory GST/VAT rate is hardcoded or invented.

## 5. Invoice Lifecycle & Verified Settlement

- Statuses: `DRAFT`, `OPEN`, `PAID`, `VOID`, `UNCOLLECTIBLE`.
- **Verified Settlement Rule**: Only `MarkInvoicePaidTx` (invoked internally inside the ACID transaction settling `payments.status = 'SUCCEEDED'`) marks an invoice `PAID`, sets `amount_paid_minor = total_minor`, `amount_due_minor = 0`, `paid_at`, and enqueues `wallet.invoice.paid.v1`. Browser redirects or unverified webhooks cannot mark an invoice `PAID`.
- **Voiding**: `POST /v1/invoices/{id}/void` rejects `PAID` invoices with `ErrInvoiceImmutable` (409 Conflict).
