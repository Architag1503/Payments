# Milestone 6 — Security & Compliance Readiness

## 1. Security Controls Implemented

1. **Tenant Isolation & IDOR Prevention**:
   - Every repository query and service method (`GetEscrowDetail`, `GetBeneficiary`, `GetSplitConfiguration`, `GetPayoutDetail`, `GetPaymentAllocations`) checks `merchant_id == callerID` (or `customer_id == callerID` for customer read/dispute views), returning `404 Not Found` for unowned resources to prevent UUID enumeration.
2. **Role-Based Access Control (RBAC)**:
   - Privileged dispute resolution (`POST /v1/escrows/{id}/resolve-dispute`) and operational reconciliation/worker endpoints (`/v1/admin/escrow/*`) enforce `authn.RequireAnyRole("admin", "reviewer")` on top of JWT signature verification (`403 Forbidden` for regular merchant/customer tokens).
   - No API exists allowing arbitrary callers to mark a payout, refund, or escrow release as externally `SUCCEEDED`.
3. **Credential Hygiene & Zero Raw PII Storage**:
   - `rejectRawCredentials` in [types.go](file:///A:/GolangProjects/Payments/payments/internal/escrow/types.go) rejects beneficiary references or metadata containing 12–19 digit PAN patterns or sensitive key tokens (`cvv`, `pan`, `pin`, `account_number`, `iban`, `routing_number`, `ifsc`, `secret_key`, `private_key`, `sk_live`, `rzp_live`), returning `422 Unprocessable Entity`.
   - External payout beneficiaries store only opaque provider-managed reference tokens (`provider_beneficiary_ref`).
4. **Webhook Signature Verification & Replay Protection**:
   - Provider callbacks continue passing through `cmd/webhook`'s cryptographic HMAC verification (`sandbox` SHA-256 HMAC with constant-time compare + timestamp window) and deduplication (`provider_webhook_events`), relayed to `cmd/wallet` over NATS RPC and handled idempotently per object state.
5. **Least-Privilege Database Access**:
   - Production runtime uses `wallet_app`, which has `REVOKE UPDATE, DELETE` on `split_configuration_versions`, `split_allocations`, `payout_attempts`, `escrow_events`, `entries`, `transactions`, `audit_log`.
6. **Gateway Edge Protections**:
   - Edge security headers (`nosniff`, `DENY`, strict CSP, HSTS), 64 KiB body size limit, IP + per-user Redis sliding-window rate limits, and downstream timeouts wrap all Milestone 6 routes.

---

## 2. Production-Readiness Compliance Checklist

> [!CAUTION]
> **Platform Disclaimer**: Paynest internal ledger holds (`internal_ledger_hold`) track accounting obligations inside Paynest's database. **Do not assume Paynest is legally authorized to safeguard third-party funds or act as a regulated escrow agent.** Real-money launch requires legal, banking, and payment-partner sign-off for every item below.

| Domain | Requirement | Status in M6 | Owner / Blocker Before Real Money |
|---|---|---|---|
| **Payment Provider Approval** | Written commercial approval for marketplace/escrow/delayed capture & marketplace split payouts (e.g., Razorpay Route, Stripe Connect Express/Custom) | Code abstraction ready; sandbox only | Legal / Finance + Provider underwriting |
| **Custody & Safeguarding** | Regulated nodal / escrow / FBO trust bank account structure (e.g., RBI PA/PG nodal account guidelines in India, EU PSD2 safeguard, US state MTL) | Not applicable in sandbox; requires real PSP/bank custody | Compliance Counsel + Sponsor Bank |
| **Beneficiary Onboarding & KYC** | Live KYC/KYB verification pipeline (`kyc_status = verified` must originate only from verified provider webhooks/admin ops) | Enforced in code; sandbox allows self-onboarding | Compliance / Risk + Provider Connect APIs |
| **Permitted Payout Flows** | Per-country supported settlement rails (IMPS/NEFT/ACH/SEPA/FPS) and AML/sanctions screening | Abstracted via `PayoutProvider` & capability matrix | Provider Adapter + Compliance Screening |
| **Jurisdictional Tax & Fee Rules** | Dynamic TDS / GST / VAT / 1099-K reporting rules (never hardcoded) | Config-driven fee schedule (`platform_fee_bps` / `fixed`) | Tax Counsel / ERP Integration |
| **Refund & Dispute SLAs** | Chargeback liability allocation between platform, merchant, and split beneficiaries; clawback terms | Technical state machine & `DISPUTED` lock ready | Merchant Terms of Service |
| **Data Retention & Audit** | 7–10 year immutable financial log retention and PII erasure policy alignment | Append-only DB tables + audit logs in place | DPO / Infosec |
| **Merchant Terms & Customer Disclosures** | Explicit customer disclosures for escrow release triggers, holding period limits, and fee deductions | Metadata/fields stored; UX deferred per scope | Legal + Product (post-M9 frontend) |
