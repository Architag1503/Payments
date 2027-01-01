# Milestone 7 — Manual Configuration & Production Readiness

## 1. Environment Variables (`.env.example` — Placeholders Only)

| Variable | Local Default | Sandbox / Production Guidance |
|---|---|---|
| `WALLET_APPROVAL_WORKER_EVERY` | `15s` | Poll interval for lease recovery, expiry notices, request expirations, escalations, and execution dispatch. Recommended `10s`–`30s` (`>= 2s` enforced). |
| `WALLET_APPROVAL_LEASE_TTL` | `30s` | Worker execution claim lease TTL (`>= 5s` enforced). Must exceed worst-case single adapter execution timeout. |
| `WALLET_APPROVAL_HMAC_KEY` | Ephemeral dev fallback (logged warning) | **Required in production** via Secret Manager / Vault / K8s Secret. Minimum 32 random bytes used to HMAC-sign `approval_requests` and `approval_request_snapshots` canonical payloads against offline DB tampering. |

All existing PostgreSQL (`WALLET_DATABASE_URL`, `WALLET_MIGRATION_DATABASE_URL`, `WALLET_DIRECT_DATABASE_URL`), NATS, Redis, TLS, and Auth JWT variables remain unchanged and shared across `cmd/wallet`.

## 2. Merchant Governance Configuration Checklist (Before Real-Money Enablement)

1. **No Global Hardcoded Policy**: Every merchant explicitly configures its own versioned policies in `approval_policies` / `approval_policy_versions`. Merchants without configured policies retain synchronous M1–M6 behavior.
2. **Enforce Multi-User Onboarding**: Enroll separate user identities in `merchant_memberships` for Maker vs Checker roles. Never share credentials across `finance_maker` and `finance_checker`/`senior_approver`.
3. **Dual-Control Policy Activation**: For production tenants, set `require_activation_approval: true` and `block_policy_creator_approval: true` so policy authors cannot unilaterally weaken thresholds.
4. **Currency-Explicit Policies**: Configure explicit policies per ISO currency (`INR`, `USD`, `EUR`, etc.) with integer minor units (`min_amount_minor`, `max_amount_minor`); cross-currency threshold coercion is intentionally disallowed.
5. **Secret Rotation**: Rotate `WALLET_APPROVAL_HMAC_KEY` only with coordinated re-signing or dual-key verification windows if long-lived >30-day pending requests exist.
6. **Legal & Compliance Ownership**: Confirm jurisdictional dual-control SLA rules, audit log archival retention windows (minimum 7 years recommended for financial ledger & approval decisions), and escalation duty rosters.
