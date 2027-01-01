# Milestone 8 — Durable Deadline & Escalation Management

## 1. Deadline Model (`dispute_deadlines`)

No single global chargeback deadline is hardcoded. Each dispute can track multiple typed deadlines:
- `evidence_submission` (from `provider` payload/capability policy or configurable internal policy)
- `additional_info` (`NEEDS_INFORMATION` SLA)
- `provider_response` (expected PSP/network decision SLA)
- `internal_review` (ops triage SLA)
- `internal_escalation` (configurable pre-deadline escalation trigger)

Every deadline persists:
- `original_deadline_at` (`timestamptz` UTC)
- `current_deadline_at` (`timestamptz` UTC — updated when provider extends/shortens deadlines)
- `deadline_source` (`provider` | `card_network` | `internal_policy` | `operator_adjusted`)
- `source_timezone` (e.g., `"UTC"`, `"Asia/Kolkata"`, `"America/New_York"`)
- `warn_before_seconds` & `escalate_before_seconds` (configurable per tenant/provider policy)

## 2. Worker Recovery & Enforcement (`dispute-worker`)

Integrated into `cmd/wallet` `jobs.Elector` / `jobs.Runner` (zero in-memory-only cron reliance):
1. **Approaching-Deadline Warnings**: Claims unnotified active deadlines inside `(current_deadline_at - warn_before_seconds) <= now` using `FOR UPDATE SKIP LOCKED`, marks `warning_sent_at`, records history, and enqueues `walletevents.DisputeDeadlineApproaching`.
2. **Pre-Deadline / Overdue Escalations**: Marks `escalated_at`, elevates priority / notifies ops reviewers, and emits `walletevents.DisputeEscalated`.
3. **Hard Submission Enforcement**: `SubmitEvidence` verifies `!now.After(current_deadline_at)` unless the adapter explicitly declares `AllowsLateSubmission = true`. Overdue unsubmitted disputes transition cleanly to `EXPIRED` when `current_deadline_at <= now`.
4. **Provider Deadline Adjustments**: Verified `dispute.deadline_updated` / updated `dispute.updated` webhooks record immutable deadline history diffs without losing `original_deadline_at`.
