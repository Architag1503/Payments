# Milestone 3: Security & Threat Model

## Security Controls

1. **Tenant Authorization:** Every merchant endpoint checks `merchant_id == authenticated JWT user ID`; accessing another tenant's link or payment returns `404 not_found` to prevent ID enumeration.
2. **Wallet Payment Authentication:** `paynest_wallet` checkout strictly requires an authenticated customer JWT (`401 unauthenticated` if missing) and locks + verifies `payer.owner_id == customerID`.
3. **Opaque Public IDs & Hashed Session Tokens:**
   - Payment links use 144-bit CSPRNG `pl_<token>` public IDs; anonymous creation of checkout sessions rejects internal UUIDs (`ErrPaymentLinkNotFound`).
   - Checkout sessions use 256-bit `cs_<token>` secrets; Postgres persists **only** SHA-256 `token_hash`.
4. **CSRF & XSS Protections on Hosted Checkout:**
   - Server-rendered Go `html/template` auto-escapes all untrusted descriptions/titles.
   - Hosted HTML forms require an HMAC-SHA256 CSRF token tied to `token_hash`.
   - Gateway enforces `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, and script-free CSP on `/checkout/*` and `/pay/*`.
5. **Webhook Authenticity & Replay Resistance:** Raw bodies are verified in constant time via HMAC-SHA256 signatures and 5-minute timestamp tolerance; `UNIQUE (provider, provider_event_id)` blocks replay injection.
6. **Private Object Storage & Zero Card Data:** Paynest collects zero raw PANs/CVVs. Receipt artifacts uploaded to Neon `payment-assets` stay private behind JWT ownership checks and 5-minute presigned URLs.

## Threat Matrix

| Threat | Mitigation | Verification |
|---|---|---|
| Unauthorized wallet drain via guessed `wallet_id` | Customer JWT required + `payer.owner_id == caller` check | `TestPaymentLinkINRAndAtomicWalletCheckout` |
| Concurrent double-spend on same wallet or single-use link | Sorted UUID `FOR UPDATE` locks + `READ COMMITTED` balance re-check + `payments_session_succeeded_idx` | `TestWalletCheckoutConcurrencyAndFailureSafety` |
| Forged / replayed provider webhook | Constant-time HMAC verify + timestamp tolerance + `UNIQUE (provider, provider_event_id)` | `TestProviderWebhookSecurityDedupRetryAndDLQ` |
| Conflicting late webhook reversing `SUCCEEDED` payment | Terminal state guard (`PaymentState.Final()`) + `CHECK ((status = 'SUCCEEDED') = (internal_transaction_id IS NOT NULL))` | `TestSandboxProviderLifecycleCallbacksAndExpiration` |
| Browser return-param spoofing | Browser redirects never mutate payment state; server calls `VerifyPayment` | `htmlSandboxComplete` & `TestSandboxProviderLifecycleCallbacksAndExpiration` |
| Stored XSS via merchant payment description | Go `html/template` escaping + script-free CSP (`default-src 'self'; style-src ...`) | `TestPaymentLinkINRAndAtomicWalletCheckout` |
| Cross-database / append-only privilege escalation | Separate Neon `<svc>_app` roles + `REVOKE UPDATE, DELETE ON payment_state_events, provider_attempts, entries, transactions` | `TestNeonIntegration` |
