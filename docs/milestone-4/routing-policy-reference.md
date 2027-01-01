# Routing Policy Reference

## 1. Policy Scopes & Precedence

Policies are resolved by descending scope specificity, then highest `version`, then latest `updated_at`:

| Precedence | Scope Constant | Required Scope Fields | Who Can Mutate |
|---|---|---|---|
| 7 (Highest) | `merchant_method` | `merchant_id`, `payment_method` | Merchant (own ID, if enabled) or `admin` |
| 6 | `merchant_currency` | `merchant_id`, `currency` | Merchant (own ID, if enabled) or `admin` |
| 5 | `merchant` | `merchant_id` | Merchant (own ID, if enabled) or `admin` |
| 4 | `region` | `region` | `admin` only |
| 3 | `payment_method` | `payment_method` | `admin` only |
| 2 | `currency` | `currency` | `admin` only |
| 1 | `platform_default` | *(global)* | `admin` only |
| 0 (Fallback) | *(built-in safe default)* | *(automatic)* | N/A (`priority`, failover off) |

### Platform Safety Controls (Non-Overridable)
Even when a merchant policy matches at precedence `5..7`:
1. Any `excluded_providers` listed by active matching platform policies (`platform_default`, `currency`, `payment_method`, `region`) are **always excluded**.
2. Any `allowed_providers` configured on the active `platform_default` policy restricts merchant policies to that allowlist.
3. Merchants cannot reference unknown providers or providers requiring a merchant account without an active `provider_accounts` binding.
4. Merchant self-service policies can be disabled platform-wide by setting `ROUTING_ALLOW_MERCHANT_POLICIES=false`.

---

## 2. Policy Fields & Configuration Schema

```json
{
  "name": "merchant-inr-hybrid-v1",
  "scope": "merchant_method",
  "payment_method": "card",
  "strategy": "hybrid",
  "activate": true,
  "effective_at": "2026-12-30T00:00:00Z",
  "reason": "Balance reliability and cost for INR cards",
  "config": {
    "allowed_providers": ["sandbox_a", "sandbox_b"],
    "excluded_providers": [],
    "provider_priorities": {"sandbox_a": 1, "sandbox_b": 2},
    "provider_weights": {"sandbox_a": 60, "sandbox_b": 40},
    "normalize_weights": false,
    "min_samples_success": 20,
    "prior_success_rate": 0.85,
    "min_samples_latency": 10,
    "target_latency_ms": 2500,
    "hybrid_weights": {
      "cost": 0.25,
      "success": 0.35,
      "latency": 0.20,
      "health": 0.15,
      "priority": 0.05
    },
    "enable_failover": true,
    "max_failover_attempts": 2,
    "require_explicit_fees": false
  }
}
```

### Versioning & Audit History
- Every `POST /v1/routing/policies`, `PATCH /v1/routing/policies/{id}`, `POST .../activate`, and `POST .../deactivate` atomically increments `version`, writes an immutable `routing_policy_versions` row, and emits an `audit_log` entry.
- Activating a policy automatically deactivates any other active policy sharing the exact `(scope, coalesce(merchant_id, nil), payment_method, currency, region)` key (enforced by partial unique index `routing_policies_active_scope_idx`).
- Historical `routing_decisions` retain the exact `policy_id`, `policy_version`, `provider_scores`, and `metrics_snapshot` from decision time and never mutate when policies change.
