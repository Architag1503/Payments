# Security, Tenant Isolation & Financial Privacy Controls

Implemented in [rbac.go](file:///A:/GolangProjects/Payments/payments/internal/intelligence/rbac.go) and enforced across [http.go](file:///A:/GolangProjects/Payments/payments/internal/intelligence/http.go).

## 1. Server-Derived Tenant Identity & Anti-IDOR Enforcement
- Callers **never** authenticate with request-body `user_id` or `tenant_id` alone: `ActorFromRequest` reads the verified Ed25519 JWT subject and roles strictly from `authn.UserFromContext`.
- If `?tenant_id=` or body `tenant_id` is omitted, scope defaults strictly to `actor.UserID`.
- If `tenant_id != actor.UserID`, `authorizeTenantPerm` checks `merchant_memberships` for an `active` membership matching required fine-grained permission (`analytics.read`, `analytics.export`, `category.read`, `category.manage`, `budget.read`, `budget.manage`, `savings.read`, `savings.manage`, `analytics.backfill`, `analytics.reconcile`).
- `read_only_auditor` can read analytics, categories, budgets, and goals, but receives `403 Forbidden` on any mutation or export.
- Revoked or suspended memberships take effect immediately (`status != 'active' -> ErrPermissionDenied`).
- Service accounts (`service_account`/`service`/`machine`) are rejected on user-facing analytics/mutation routes.

## 2. Payment Card, Secret & Injection Hygiene
- `ValidateNoSensitiveData` rejects raw 12–19 digit PAN patterns and secret/credential prefixes (`cvv=`, `pan=`, `iban=`, `sk_live`, `whsec`, etc.) across category names, descriptions, rule predicates, budget names, goal notes, and reconciliation resolution notes (`HTTP 422`).
- `sanitizeDescription` scrubs numeric PAN sequences before persisting normalized descriptions into `analytics_transaction_facts`.
- `safeCSVCell` prefixes leading `=`, `+`, `-`, `@` characters with `'` during `/v1/analytics/export?format=csv` streaming to mitigate Excel/Sheets formula injection.
- Optional AI categorization (`AICategorizer`) is disabled by default (`DisabledAICategorizer`), receives only scrubbed non-PII attributes (`SanitizedClassifyInput`), and never accesses raw ledger credentials or tokens.
