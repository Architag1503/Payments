# Intelligent Transaction Categorization Engine

Implemented in [categorization.go](file:///A:/GolangProjects/Payments/payments/internal/intelligence/categorization.go).

## 1. Category Taxonomy (19 System Defaults + Tenant Custom Categories)
Migration `000020` seeds 19 system categories (`shopping`, `food_and_dining`, `groceries`, `transportation`, `travel`, `healthcare`, `education`, `entertainment`, `utilities`, `housing`, `insurance`, `subscriptions`, `business_expenses`, `salary_and_income`, `investments`, `transfers`, `fees_and_charges`, `refunds`, `other`) distinctly separated from ledger `accounts.kind`.
Tenants can create custom categories (`POST /v1/categories`), update them (`PATCH /v1/categories/{id}`), or soft-archive them (`DELETE /v1/categories/{id}` -> `is_active = false, archived_at = now()`) without breaking historical `transaction_categories` or `budget_profiles` foreign keys. System categories are strictly immutable (`ErrSystemImmutable`).

## 2. Deterministic 5-Tier Precedence Order
1. **Explicit User Override (`user_override`)**: Stored with `user_overridden = true`, `confidence_bps = 10000`. Protected by PostgreSQL conditional `WHERE transaction_categories.user_overridden = false` on `UpsertTransactionCategoryAuto` so subsequent rule evaluations or historical backfills NEVER silently overwrite user intent.
2. **Tenant-Defined Rules (`tenant_rule`)**: Ordered `priority ASC, created_at ASC`. Supports matching on `match_merchant_id`, `match_mcc`, `match_source_type`, `match_payment_method`, `match_description_contains`, and `match_metadata_key/value`.
3. **Verified Merchant Classification (`verified_merchant`)**: Trusted platform lookup table `verified_merchant_classifications`.
4. **Deterministic System Rules (`system_rule`)**: Seeded defaults for refunds, wallet transfers, recurring subscription invoices, FX conversions, deposits, and verified keywords.
5. **Optional Privacy-Safe AI Fallback (`ai_classifier`)**: Governed by `AICategorizer` interface (`DisabledAICategorizer` in production until explicitly enabled per tenant and configured with a privacy-reviewed provider; receives only scrubbed non-PAN/non-PII `SanitizedClassifyInput`).
6. **Uncategorized Default**: Assigns `Other` (`confidence_bps = 0`) with explicit explanation.

## 3. Manual Recategorization Rollup Synchronization
When `PUT /v1/transactions/{id}/category` shifts a completed outflow/refund fact from `oldCategory` to `newCategory`, `OverrideTransactionCategory` atomically updates `transaction_categories`, `analytics_transaction_facts.category_id`, and deltas `analytics_category_spending` in one transaction.
