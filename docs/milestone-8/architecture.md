# Milestone 8 — Dispute & Chargeback Architecture

## 1. Architectural Overview & Service Placement

`internal/dispute` lives inside `cmd/wallet`, co-located with `wallet`, `checkout`, `escrow`, `subscription`, `routing`, and `approval`. Keeping dispute management inside `cmd/wallet` eliminates distributed 2PC across services, reuses the exact same PostgreSQL double-entry ledger, transactional `outbox`, `idempotency_keys`, `merchant_memberships`, `approval`, and `storage.Store` (`payment_assets`) infrastructure without duplicating payment or refund engines.

```text
External Client / Merchant / Ops                   PSP / Card-Network Webhook
               │                                               │
               ▼                                               ▼
       [gateway (:8080)]                               [webhook (:8085)]
       Ed25519 JWT + Rate Limit                        Signature Verify + Dedup
               │ HTTP proxy                                    │ NATS RPC
               ▼                                               ▼
  ┌────────────────────────── cmd/wallet (:8081) ──────────────────────────────┐
  │  internal/dispute (Lifecycle, Evidence, Deadlines, Adjustments, Reconcile) │
  │     ├──► internal/provider (DisputeProvider capability abstraction)        │
  │     ├──► internal/platform/storage (Private S3 payment-assets bucket)      │
  │     ├──► internal/approval (M7 Maker-Checker gate for submit/withdraw/adj) │
  │     ├──► internal/checkout & escrow (Existing Refund / Escrow Hold hooks)  │
  │     └──► internal/wallet (Compensating double-entry ledger postings)       │
  │              │                                                             │
  │              ▼                                                             │
  │         [wallet DB] + [outbox] ──► NATS WALLET ──► [notification] / [wh]   │
  └────────────────────────────────────────────────────────────────────────────┘
```

## 2. Three Supported Dispute Models

1. **Internal Disputes (`category = 'internal'`)**: Customer or merchant initiates an operational dispute on a Paynest transaction (fulfillment issue, duplicate report, incorrect amount, investigation). Handled via internal assignment, notes, evidence upload, optional discretionary refund or resolution without faking card-network calls.
2. **Provider-Managed Disputes (`category = 'provider_dispute'`)**: Payment provider sends verified dispute webhooks or status transitions for wallet/UPI/bank/checkout payments. Paynest normalizes status/reasons, manages deadlines, assembles immutable evidence packages, and submits via `provider.DisputeProvider` ONLY when the provider declares capability support.
3. **Card-Network Chargebacks (`category = 'chargeback'`)**: Cardholder/issuer chargebacks communicated through supporting payment providers. Only permitted when the underlying payment method (`card` / `sandbox_card` etc.) and provider capabilities support representment; tracks provisional withheld funds, representment packages, network deadlines, dispute fees, and verified financial settlement separately from submission acceptance.

## 3. Sequence Flows & Trust Boundaries

### A. Dispute Creation & Investigation
1. Authenticated user or signed webhook (`ProviderInboundHandler` -> NATS RPC -> `checkout.HandleProviderEvent`) triggers creation.
2. Transaction resolver loads `payments`, existing `payment_refunds`, `escrow_arrangements`, `subscriptions`/`invoices`, `split_allocations`, and `payout_instructions`, validating tenant ownership (`merchant_id` or `customer_id`).
3. Immutable `transaction_snapshot` JSONB (non-credential fields only) is stored alongside normalized & original provider reason codes.
4. Initial deadlines are scheduled (configurable provider/internal policy), optional escrow dispute restriction is applied if policy dictates, and `dispute_history` + `outbox` commit atomically.

### B. Evidence Submission & Approval Gate
1. Merchant uploads file via private `storage.Store` (`disputes/{dispute_id}/...`, content-sniffed MIME + SHA-256 + optional `MalwareScanner`).
2. Reviewer validates & approves evidence items, assembling an immutable versioned `dispute_submission_packages` manifest (`package_digest_sha256`).
3. If an active Milestone 7 `dispute.submit_evidence` policy applies, `approval` holds execution until maker-checker quorums pass (`HTTP 202`).
4. Fenced `dispute_submissions` worker validates deadline (`current_deadline_at > now` unless override permitted by provider), drops the DB transaction, invokes `DisputeProvider.SubmitDisputeEvidence`, and records either `SUBMITTED`, `FAILED`, or `UNKNOWN` (requiring upstream status verification before retry).

### C. Financial Adjustments & Outcome Separation
- Submitting evidence NEVER sets `WON`/`LOST`; opening a dispute NEVER posts speculative ledger losses; settling a `WON` dispute separately tracks `WON` status vs verified `WON_FUNDS_RETURNED` settlement (`dispute_withheld` / `provider_clearing` -> `merchant_wallet`).
- All provider outcomes arrive via verified webhooks, verified provider lookups, or explicitly audited `REQUIRES_RECONCILIATION` resolution workflows.
