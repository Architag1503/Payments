# Milestone 7 — Approval Policy Engine Specification

## 1. Supported Real Operations (`OperationType`)
Every policy targets an explicit repository financial or administrative operation:
- `escrow.release` — Release full or partial held funds from an `escrow_arrangements` row.
- `escrow.refund` — Refund full or partial held/clearing funds from an `escrow_arrangements` row.
- `payout.initiate` — Dispatch or retry external `provider_payout` beneficiary settlement.
- `split_config.change` — Apply new versioned rules or activation changes on `split_configurations`.
- `payment.refund` — Full or partial refund of a settled `payments` record (`checkout.Service.RefundPayment`).
- `wallet.transfer` — Direct internal wallet-to-wallet transfer (`POST /v1/wallet-transfers`).
- `subscription.plan_change` — Change customer subscription plan / immediate proration (`subscription.Service.ChangePlan`).
- `subscription.cancel` — Cancel an active subscription (`subscription.Service.CancelSubscription`).
- `policy.activate` — Dual-control meta-policy protecting activation of new approval policy versions.

---

## 2. Threshold Matching & Currency Discipline
Each `approval_policy_versions` row defines:
- `operation_type`, `currency` (exact 3-letter ISO 4217 code, **never compared across currencies without explicit FX**), `min_amount_minor`, nullable `max_amount_minor` (`>= min_amount_minor`).
- `risk_levels text[]` (empty matches any risk level; or constrains to trusted signal e.g. `high`, `critical`).
- `priority integer` (lower number wins on tie), `effective_from`, nullable `effective_until`, `active boolean`.

### Deterministic Selection Algorithm (`SelectApplicablePolicy`)
1. Query active policies belonging to `merchant_id` where:
   - `operation_type = @op_type`
   - `(currency = @currency OR currency = '')` (currency-specific matches `currency = @currency`; empty allowed only for non-monetary admin ops such as `split_config.change` or `policy.activate`)
   - `min_amount_minor <= @amount`
   - `(max_amount_minor IS NULL OR @amount <= max_amount_minor)`
   - `(cardinality(risk_levels) = 0 OR @risk_level = ANY(risk_levels))`
   - `effective_from <= @now AND (effective_until IS NULL OR effective_until > @now)`
   - `p.active = true AND pv.status = 'active'`
2. Order deterministically by `priority ASC, currency DESC, min_amount_minor DESC, pv.version DESC`.
3. If no policy matches, **no approval gate applies** and the originating service executes normally.

---

## 3. Approval Stage Models & Separation Rules

| Model | Configuration | Execution Behavior |
|---|---|---|
| **Single Approval** | `stage_mode = sequential`, 1 stage with `min_approvals = 1`, `allowed_roles = ['finance_checker']` | Any single authorized checker != maker completes approval |
| **Multi-Level Sequential** | 2+ stages (`stage_order = 1, 2, ...`) | Stage `k+1` remains `PENDING` until stage `k` finishes; enforces distinct approvers by default |
| **Parallel Stages** | `stage_mode = parallel`, 2+ stages active simultaneously | Any active stage may receive votes independently; request approves once all stages complete |
| **Configurable Quorum** | Stage with `min_approvals = K`, `quorum_total = N`, `allowed_roles = [...]` | Requires `K` distinct eligible users (`K <= N` or `K` from role pool) |
| **Role-Excluded / Meta** | `excluded_roles`, `require_maker_checker`, `allow_multi_slot_same_approver`, `block_beneficiary_approver`, `block_policy_creator_approval` | Enforced server-side before recording every vote |

---

## 4. Policy Versioning & Controlled Re-Evaluation
- Every policy update inserts a **new immutable `approval_policy_versions` row (`version = current_version + 1`)** + immutable `approval_policy_stages` rows (`REVOKE UPDATE, DELETE` from `wallet_app`).
- Updating or deactivating a policy does **not** mutate requests already created under an earlier `(policy_id, policy_version)` snapshot.
- If `allow_controlled_reevaluation = true` AND no approval stage has completed yet (`completed_stages = 0`), an authorized `merchant_owner` / `admin` may invoke `POST /v1/approval-requests/{id}/reevaluate` to migrate the request to the newly active policy version cleanly with full audit logging. Completed stages/approvals are never silently invalidated.
