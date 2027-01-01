# Security & Compliance Review — Smart Payment Routing

## 1. Access Control & Tenant Isolation

1. **Ed25519 JWT Authentication:** Gateway enforces `verifier.Require` on all `/v1/providers*`, `/v1/routing*`, and `/v1/payments/{id}/routing` endpoints.
2. **Role-Based Authorization (`internal/platform/authn`):**
   - `admin` role required for provider toggles, capability updates, circuit-breaker configuration & manual resets, fee schedule changes, merchant account bindings, and platform-wide routing policies.
   - `reviewer` role allowed read-only operational inspection (`/v1/providers*` GETs, `/v1/routing/decisions`, `/v1/routing/analytics`), blocked (`403`) from mutations.
   - Standard merchants (`roles = []`) are strictly blocked (`403`) from `/v1/providers*` and platform policy scopes (`platform_default`, `currency`, `payment_method`, `region`).
3. **Merchant Isolation:**
   - Cross-tenant `merchant_id` query parameters return `403 forbidden`.
   - Cross-tenant policy/decision lookups return `404 not_found` to prevent UUID enumeration.
   - Merchants cannot reference providers excluded by platform safety policy or lacking required active merchant account bindings (`403`).
   - Platform operators can disable merchant policy authoring completely via `ROUTING_ALLOW_MERCHANT_POLICIES=false`.

---

## 2. Credential, PII & Input Safety

- **Zero Secrets in DB or APIs:** `provider_accounts` stores only `external_account_ref` and opaque `config_secret_ref`; `MerchantAccountConfig` omits secret references from HTTP responses; webhook secrets come from environment/Kubernetes secrets (`SANDBOX_*_WEBHOOK_SECRET`).
- **Sensitive Log/Error Redaction:** `provider.RedactSensitive` masks `Bearer`, `api_key=`, `secret=`, `whsec_`, and `sk_*` substrings before storing `provider_attempts.error_message` or `payments.failure_reason`.
- **Minimal Routing Data:** `RoutingRequest` evaluates only transaction metadata (`payment_id`, `merchant_id`, `amount`, `currency`, `payment_method`, `region`, `risk_classification`)—no card PANs, CVVs, or customer PII.
- **Production Sandbox Isolation:** `SANDBOX_PROVIDER_ENABLED` and `SANDBOX_MULTI_PROVIDER_ENABLED` default to `false` when `APP_ENV=production`, and `routed.go` strips client `Scenario`/`ProviderScenarios` fields whenever `Environment != "sandbox"`.
- **Strict JSON Parsing & Anti-Flapping Bounds:** All endpoints enforce `httpx.DecodeJSON` (`DisallowUnknownFields`, 1 MiB cap); circuit config API rejects thresholds `< 2` or durations `< 5s`.

---

## 3. Financial Integrity & Auditability

- **Append-Only Audit Trails:** `wallet_app` has `REVOKE UPDATE, DELETE` on `routing_decisions`, `routing_policy_versions`, `circuit_breaker_events`, `audit_log`, `payment_state_events`, `provider_attempts`, `entries`, and `transactions`.
- **No Ambiguous Double Charges:** `OutcomeUnknownTimeout` halts failover and keeps the payment in `PROCESSING` until `VerifyPayment` or signed webhook resolves it.
- **PCI Compliance Disclaimer:** Paynest avoids collecting/storing raw PAN/CVV data; formal PCI-DSS compliance requires external QSA assessment before handling live cardholder environments.
