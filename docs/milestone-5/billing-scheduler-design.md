# Durable Billing Scheduler Architecture

Paynest's recurring billing scheduler is implemented inside `internal/subscription/scheduler.go` and triggered via leader-elected periodic execution in `cmd/wallet/main.go` (`WALLET_BILLING_SCHEDULER_EVERY`, default `15s` local / `1m` Helm).

PostgreSQL durability—not in-memory timers—is the single source of truth. Even if every worker container crashes or restarts, uncompleted due periods and retry timers remain persisted in `subscriptions`, `billing_cycles`, and `billing_jobs`.

## 1. Scheduler Sweep Pipeline

```mermaid
flowchart TD
    Tick["Leader Elector Tick\nRunSchedulerTick(workerID, batchSize)"] --> Recover["Stage 1: RecoverExpiredLeases\nUpdate CLAIMED jobs where lease_expires_at <= now()"]
    Recover --> Discover["Stage 2: DiscoverDueSubscriptions\nQuery TRIALING / ACTIVE with next_billing_at <= now()"]

    subgraph DiscoveryTx["Per-Subscription Short Transaction"]
        Discover --> LockSub["SELECT ... FOR UPDATE subscriptions"]
        LockSub --> CheckCancel{"cancel_at_period_end?"}
        CheckCancel -->|Yes| DoCancel["Mark CANCELLED, clear next_billing_at"]
        CheckCancel -->|No| ApplyPending["Apply pending plan/price change if effective <= now()"]
        ApplyPending --> Catchup["Evaluate missed cycles via CatchupPolicy\n(skip_missed / charge_single_catchup / charge_all_missed)"]
        Catchup --> InsertCycle["INSERT INTO billing_cycles ON CONFLICT (cycle_key) DO NOTHING"]
        InsertCycle --> InsertJob["INSERT INTO billing_jobs (QUEUED) ON CONFLICT (billing_cycle_id) DO NOTHING"]
    end

    InsertJob --> Ambig["Stage 3: ReconcileAmbiguousJobs\nPoll PSP or honor webhook for UNKNOWN outcomes"]
    Ambig --> Claim["Stage 4: ClaimDueBillingJobsBatch\nFOR UPDATE SKIP LOCKED + Increment fencing_token"]
    Claim --> Execute["Stage 5: executeClaimedJob (NO DB TX HELD OVER HTTP)"]
    Execute --> Lag["Stage 6: ObserveSchedulerLag Gauge"]
```

## 2. Multi-Instance Concurrency Controls

Multiple `cmd/wallet` replicas can safely run scheduler workers simultaneously:

1. **Leader Elector (`jobs.Runner`)**: Uses PostgreSQL advisory locks (`pg_advisory_lock`) over a dedicated direct connection to coordinate periodic discovery ticks (`job_runs` audit history).
2. **`FOR UPDATE SKIP LOCKED` (`ClaimDueBillingJobsBatch`)**: Claims `QUEUED` and eligible `WAITING_RETRY` jobs (`available_at <= now()`) atomically without blocking peer workers on locked rows.
3. **Leases & Fencing Tokens (`fencing_token bigint`)**: Every claim sets `lease_owner`, `lease_expires_at = now() + WALLET_BILLING_LEASE_TTL` (default `30s`), and increments `fencing_token = fencing_token + 1`.
4. **Fenced Transitions (`UpdateBillingJobWithFence`)**: Final state updates (`COMPLETED`, `WAITING_RETRY`, `AWAITING_RECONCILIATION`, `FAILED_FINAL`) verify `WHERE id = @id AND fencing_token = @fencing_token AND status = 'CLAIMED'`. A paused or stale worker waking up with an old token cannot overwrite the recovered job or issue a charge (`ErrConflict` / `metricBillingDuplicatePrevented{layer="fencing_token"}`).
5. **No Held Transactions During External I/O**: `executeClaimedJob` runs in short DB transaction phases around invoice creation/claiming (`Tx1`), releases all database locks while invoking smart routing and PSP HTTP adapters, and commits payment/invoice/period advancement cleanly afterward.

## 3. Missed Billing Recovery (`CatchupPolicy`)

When downtime exceeds one or more full periods (`NextPeriodEnd(...) <= now`):

- `skip_missed`: Advances `(current_period_start, current_period_end, next_billing_at)` cleanly past elapsed periods, logs `scheduler.catchup_skipped_missed`, and avoids back-billing unserved intervals.
- `charge_single_catchup`: Advances to the current active boundary and schedules one `catchup_recovery` billing cycle (`scheduler.catchup_recovery`).
- `charge_all_missed`: Schedules and settles each missed historical period sequentially in controlled batches using `CycleIdentity` so caught-up cycles cannot double-bill.
