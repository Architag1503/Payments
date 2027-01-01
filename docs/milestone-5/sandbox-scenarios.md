# Sandbox Scenarios & Reproducible Demonstrations

Paynest reuses Milestone 4 deterministic sandbox adapters (`internal/provider/sandbox`) enhanced with `SupportsRecurring: true` on `sandbox`, `sandbox_a`, and `sandbox_b`, while keeping `sandbox_c` (`SupportsRecurring: false`) disabled for recurring capability-filtering verification.

Sandbox credentials and adapters are isolated via `SANDBOX_PROVIDER_ENABLED` / `SANDBOX_MULTI_PROVIDER_ENABLED` (disabled by default in production Helm `values.yaml`).

## 1. Covered Acceptance Scenarios (`A`–`I`)

| Scenario | Covered Behavior | Automated Verification |
|---|---|---|
| **A: Basic Subscription** | Monthly plan (`49900 INR`), recurring mandate, immediate initial invoice & ledger debit (`ACTIVE`) + non-recurring/raw-PAN rejections | `TestMilestone5ScenariosAB_LifecycleRenewalPriceSnapshot` & `scripts/milestone5-demo.ps1` |
| **B: Automatic Renewal & Price Isolation** | Test clock advances `>1` month; renewal creates 1 cycle, settles at original contracted price even after plan price increases | `TestMilestone5ScenariosAB_LifecycleRenewalPriceSnapshot` |
| **C: Concurrent Schedulers** | 4 duplicate `CreateSubscription` calls + 8 concurrent `RunSchedulerTick` workers produce 1 subscription & 1 debit | `TestMilestone5ScenariosCD_ConcurrentSchedulerAndCrashRecovery` |
| **D: Worker Crash Recovery** | Crashed worker post-invoice / post-debit lease expires -> recovery reuses existing invoice/payment cleanly; stale fence rejected | `TestMilestone5ScenariosCD` & `TestMilestone5WalletAutoDebitStaleFence` |
| **E: Dunning Failure, Retry & Failover** | Declined recurring attempt moves sub `PAST_DUE`, retries on Retry 1 -> `ACTIVE`; definite retryable PSP error fails over `sandbox_a` -> `sandbox_b` | `TestMilestone5ScenariosEF_FailureDunningFailoverAndAmbiguousWebhook` |
| **F: Ambiguous Outcome & Duplicate Webhook** | `ambiguous_timeout` pauses in `AWAITING_RECONCILIATION` / `AMBIGUOUS_PENDING` without calling `sandbox_b`; 2 identical signed webhooks settle exactly once | `TestMilestone5ScenariosEF_FailureDunningFailoverAndAmbiguousWebhook` |
| **G: Cancellation & Pause/Resume** | `cancel_at_period_end` honors remaining period before transitioning to `CANCELLED`; `Pause`/`Resume` skips & realigns period | `TestMilestone5ScenariosGHI_CancelProrationCatchupAndSecurityRBAC` |
| **H: Immediate Plan Upgrade & Proration** | Mid-cycle upgrade computes exact minor-unit adjustment (`net=50000 INR`), issues proration invoice without altering historical invoice | `TestMilestone5ScenariosGHI` & `scripts/milestone5-demo.ps1` |
| **I: Missed Scheduler Catch-Up** | Stopping scheduler over multiple billing months executes `charge_single_catchup` cleanly without losing subscriptions or double-charging | `TestMilestone5ScenariosGHI_CancelProrationCatchupAndSecurityRBAC` |

## 2. Running the Live Compose Demonstration

```powershell
# Start full 6-service Compose stack + observability + migrations
$env:DOCKER_HOST = "npipe:////./pipe/dockerDesktopLinuxEngine"
Set-Location payments
docker compose --profile app up -d --build --wait

# Execute live API demo (Scenario A + Upgrade Proration + Billing Summary + Recon Check)
.\scripts\milestone5-demo.ps1

# Tear down cleanly
docker compose --profile app down
```
