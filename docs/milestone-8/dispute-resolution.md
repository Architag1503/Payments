# Milestone 8 — Dispute Resolution & Outcomes (`internal/dispute/resolution.go`)

## 1. Outcome Vocabulary & Provenance Separation
Disputes separate **outcome**, **outcome_source**, and **financial_status**:
- Outcomes: `WON`, `LOST`, `PARTIALLY_WON`, `WITHDRAWN`, `REFUNDED`, `RESOLVED_INTERNALLY`, `CLOSED_WITHOUT_FINANCIAL_ADJUSTMENT`.
- Sources: `internal_review`, `provider_api`, `provider_webhook`, `reconciliation`.
- Financial Status: `NONE`, `WITHHELD`, `FEE_CHARGED`, `LOSS_SETTLED`, `RETURN_PENDING`, `RETURNED`, `REFUNDED`, `REVERSED`, `REQUIRES_RECONCILIATION`.

## 2. Safeguards
- **No Spoofed External Outcomes**: `ValidateTransition` and `ResolveInternalDispute` reject `WON`, `LOST`, or `PARTIALLY_WON` coming from `internal_review` on any `provider_dispute` or `card_chargeback` (`ErrProviderOutcomeRequired`).
- **WON vs Settlement Separation**: `dispute.won` sets `status = 'WON'` and `financial_status = 'RETURN_PENDING'` until provider fund return (`dispute.funds_returned` or explicit `returned_amount`) is verified.
- **Out-of-Order Webhook Protection**: `HandleProviderWebhook` logs every event in `dispute_provider_events` (`UNIQUE (provider_code, provider_event_id)`). Backward transitions (e.g., `dispute.opened` arriving after `WON`/`LOST`) are recorded as `IGNORED_OUT_OF_ORDER` and trigger `GetDispute` lookup reconciliation checks when contradicted by provider state.
- **Controlled Reopen**: `ReopenInternalDispute` permits authorized operators to reopen `CLOSED` `internal_dispute` records to `UNDER_REVIEW`; external chargebacks remain blocked from internal reopening.
