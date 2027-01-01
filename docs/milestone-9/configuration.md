# Configuration & Manual Production Sign-Off Requirements

## 1. Environment & Helm Configuration
Added in [.env.example](file:///A:/GolangProjects/Payments/payments/.env.example), [docker-compose.yml](file:///A:/GolangProjects/Payments/payments/docker-compose.yml), and [values.yaml](file:///A:/GolangProjects/Payments/payments/deploy/helm/payments/values.yaml):
- `WALLET_INTELLIGENCE_WORKER_EVERY` (default `1m`, minimum `5s`): Cadence of overdue `ACTIVE` savings goal expiration sweeps.
- `WALLET_DB_REPORT_CONNS` (default `2`): Dedicated PostgreSQL connection bulkhead separating analytics, exports, backfills, and reconciliation reads from transactional payment traffic.

## 2. Production Decisions Requiring Human Approval (Not Hardcoded)
Before promoting Milestone 9 to live merchant/consumer traffic, product, finance, and compliance owners must confirm:
1. **Default Reporting Currency & FX Feed**: Configure production market FX feed (`fx.Provider`) rather than development static rates ([devrates.json](file:///A:/GolangProjects/Payments/payments/internal/fx/devrates.json) refuses `APP_ENV=production`), plus whether multi-currency converted rollups are enabled per tenant.
2. **Fiscal Year & Default Timezone Policy**: Confirm tenant defaults (`UTC`, month `1` vs local fiscal years such as April `4` in India) and maximum allowable `MaxRangeDays` (`366`).
3. **AI Categorization Governance**: `AICategorizer` is deliberately shipped disabled (`DisabledAICategorizer`); enabling an external LLM/ML classifier requires legal privacy approval confirming transaction description sanitization and opt-in tenant consent (`tenant_analytics_preferences.ai_categorization_enabled`).
4. **Budget Refund & Recurring Policy**: Default `include_refunds_offset = true` deducts completed refunds from net budget utilization and includes recurring subscription invoice payments (`invoice.paid` / `payment.succeeded`). Adjust default flags if regulatory/accounting reporting requires gross-only limits.
5. **Savings Wallet Segregation Disclosure**: Applications displaying `tracking_only` savings goals must clearly reflect `"segregated_funds_in_ledger": false` unless linked to a segregated destination wallet via `funding_mode = "wallet_transfer"`.
