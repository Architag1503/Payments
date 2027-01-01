# Milestone 8 — Dispute Lifecycle & State Machine

## 1. Formal States (18 States)

| State | Meaning |
|---|---|
| `OPEN` | Newly created internal complaint or ingested provider dispute. |
| `UNDER_REVIEW` | Assigned / under investigation by authorized staff or merchant operator. |
| `NEEDS_INFORMATION` | Additional customer/merchant clarification requested before continuing. |
| `EVIDENCE_REQUIRED` | Supporting documents required prior to evidence deadline. |
| `EVIDENCE_IN_PROGRESS` | Merchant/operator uploading, validating, and assembling evidence package. |
| `READY_FOR_SUBMISSION` | Evidence package validated, reviewed, and ready for provider dispatch (or awaiting M7 approval). |
| `SUBMISSION_PENDING` | Durable submission record claimed / waiting for provider or M7 approval completion. |
| `SUBMITTED` | Evidence accepted for review by the payment provider adapter (`provider_submission_ref` recorded). |
| `PROVIDER_REVIEW` | Upstream issuer / network / provider actively reviewing representment. |
| `CUSTOMER_RESPONSE_PENDING` | Internal/provider workflow waiting on customer response/counter-evidence. |
| `MERCHANT_RESPONSE_PENDING` | Waiting on merchant response or counter-offer. |
| `WON` | Provider or verified reconciliation confirmed dispute outcome won in merchant favor (financial return tracked separately). |
| `LOST` | Provider or verified reconciliation confirmed dispute lost / issuer upheld claim. |
| `PARTIALLY_WON` | Partial uphold / split resolution verified by provider or authorized resolution. |
| `WITHDRAWN` | Customer/challenger withdrew dispute, or merchant accepted liability cleanly (`WITHDRAWN` / conceded). |
| `CLOSED` | Administratively closed following terminal resolution, refund, or settled financial adjustment. |
| `EXPIRED` | Deadline elapsed without timely submission/response. |
| `REQUIRES_RECONCILIATION` | Ambiguous timeout, conflicting out-of-order webhook, or balance shortfall needing ops reconciliation. |

## 2. Validated Transition Rules

- **Workflow Guards**:
  - `WON`, `LOST`, and `PARTIALLY_WON` for external provider/chargeback disputes **cannot** be set via arbitrary merchant PATCH; only verified signed provider webhooks, verified `DisputeProvider` status lookups, or authorized Ops reconciliation (`REQUIRES_RECONCILIATION` resolution) with `resolution_source IN ('provider_webhook', 'provider_api_lookup', 'reconciliation')` may enter those states.
  - Submitting evidence moves `READY_FOR_SUBMISSION` → `SUBMISSION_PENDING` → `SUBMITTED` — NEVER straight to `WON` or `LOST`.
  - Internal disputes support resolution (`RESOLVED_INTERNALLY`, `REFUNDED`, `CLOSED_WITHOUT_FINANCIAL_ADJUSTMENT`, `WITHDRAWN`) via authorized operators, moving cleanly to `CLOSED` once any chosen refund/adjustment finishes, and eligible closed/expired internal disputes can reopen via authorized workflow to `UNDER_REVIEW` (never mutating historical ledger rows).
