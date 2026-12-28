# Hosted Checkout Flow Guide

## Minimal Milestone 3 UI Boundary
Paynest separates customer-facing **Hosted Checkout** (part of Milestone 3) from the full **Next.js 15 Merchant Dashboard** (Milestone 2). Hosted Checkout is served cleanly via Go server-rendered `html/template` behind the API Gateway without any frontend build step.

## Token & Session Security
1. Creating a checkout session (`POST /v1/checkout/sessions` or visiting `GET /pay/{public_id}`) generates a 256-bit random `cs_<token>` secret returned once in `session_token` / `checkout_url`.
2. PostgreSQL stores **only** the 64-character SHA-256 hex digest (`checkout_sessions.token_hash`), preventing database snapshot leakage from exposing active checkout sessions.
3. Hosted HTML POST forms verify HMAC-SHA256 CSRF tokens bound to `token_hash`.
4. Gateway applies script-free CSP (`default-src 'self'; style-src 'self' 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'`) on `/checkout/*` and `/pay/*`.
5. No raw PAN, CVV, or card authentication data is ever collected, transmitted through, or persisted by Paynest.

## Checkout State Flow
```mermaid
flowchart TD
    Open["Customer GET /checkout/{session_token}"] --> Methods{"Select Method"}
    Methods -- "paynest_wallet" --> AuthWallet["Authenticate Customer JWT +\nVerify Wallet Ownership & Balance"]
    AuthWallet --> AtomicTX["Single ACID TX:\nDebit Payer Wallet -> Credit Merchant Wallet\nPayment=SUCCEEDED, Outbox=payment.succeeded.v1"]
    Methods -- "sandbox_card / sandbox_upi" --> ProvInit["Create Provider Session\nPayment=PENDING + ActionURL"]
    ProvInit --> SbxUI["Customer Visits Sandbox Action\nOR External Webhook Arrives"]
    SbxUI --> Verify["Server-Side VerifyPayment /\nSigned Webhook Callback"]
    Verify --> ProvTX["Atomic TX:\nDebit provider_clearing -> Credit Merchant Wallet\nPayment=SUCCEEDED, Outbox=payment.succeeded.v1"]
```
