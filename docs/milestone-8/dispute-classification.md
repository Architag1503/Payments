# Milestone 8 — Dispute Classification & Reason Normalization

## 1. Normalized Internal Reasons

| Normalized Reason (`normalized_reason`) | Category Default | Applicability |
|---|---|---|
| `unauthorized` | `chargeback` / `provider_dispute` | Cardholder/account owner reports unauthorized use. |
| `fraudulent` | `chargeback` / `provider_dispute` | Suspected fraudulent transaction. |
| `duplicate` | `internal` / `provider_dispute` | Duplicate processing of same intent/order. |
| `not_recognized` | `chargeback` / `provider_dispute` | Payer does not recognize merchant descriptor. |
| `product_not_received` | `internal` / `chargeback` | Physical or digital service not delivered by promised date. |
| `product_not_as_described` | `internal` / `chargeback` | Merchandise/service materially differed from description. |
| `incorrect_amount` | `internal` / `provider_dispute` | Charged amount diverges from authorized/invoiced amount. |
| `credit_not_processed` | `internal` / `chargeback` | Promised refund/credit note never arrived. |
| `cancelled_recurring` | `internal` / `chargeback` | Recurring charge processed after valid cancellation. |
| `subscription_billing` | `internal` / `provider_dispute` | Proration, renewal timing, or mandate dispute on subscription. |
| `processing_error` | `internal` / `provider_dispute` | Gateway/clearing technical processing error. |
| `other` | `internal` | Unmapped/miscellaneous dispute requiring manual triage. |

## 2. Provider Reason Mapping (`dispute_reason_mappings`)

Provider reason codes (`provider_code`, `provider_reason_code`) are stored **verbatim** on `disputes.provider_reason_code` AND normalized via DB lookup table `dispute_reason_mappings` (`provider_code`, `provider_reason_code` -> `normalized_reason`, `dispute_category`, `default_priority`, `requires_card_method`).

- A client creating an `internal` dispute CANNOT inject arbitrary card-network provider reason codes; internal disputes only accept `internal_reason` from the normalized allowlist.
- Provider webhooks with unmapped `provider_reason_code` safely normalize to `normalized_reason = 'other'`, `priority = 'high'`, while preserving raw `provider_reason_code` and `provider_metadata` for operator review without dropping the dispute.
- Severity/priority (`low`, `medium`, `high`, `critical`) is derived deterministically from DB mapping + amount thresholds / category rules, never blindly overwritten by untrusted client fields.
