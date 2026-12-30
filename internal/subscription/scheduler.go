package subscription

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/fiston-user/payments/internal/checkout"
	"github.com/fiston-user/payments/internal/platform/audit"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// SchedulerSummary reports counts from one durable billing scheduler sweep.
type SchedulerSummary struct {
	CyclesDiscovered   int `json:"cycles_discovered"`
	LeasesRecovered    int `json:"leases_recovered"`
	JobsClaimed        int `json:"jobs_claimed"`
	JobsProcessed      int `json:"jobs_processed"`
	AmbiguousChecked   int `json:"ambiguous_checked"`
	SubscriptionsMoved int `json:"subscriptions_transitioned"`
}

// RunSchedulerTick executes lease recovery, due subscription discovery, worker
// claiming/processing, and ambiguous outcome reconciliation safely across replicas.
func (s *Service) RunSchedulerTick(ctx context.Context, workerID string, batchSize int) (SchedulerSummary, error) {
	if workerID == "" {
		workerID = "wallet-scheduler-" + uuid.NewString()[:8]
	}
	if batchSize <= 0 || batchSize > 100 {
		batchSize = 25
	}
	var sum SchedulerSummary

	recLeases, err := s.RecoverExpiredLeases(ctx)
	if err != nil {
		return sum, fmt.Errorf("recover expired leases: %w", err)
	}
	sum.LeasesRecovered = recLeases

	disc, transitioned, err := s.DiscoverDueSubscriptions(ctx, batchSize)
	if err != nil {
		return sum, fmt.Errorf("discover due subscriptions: %w", err)
	}
	sum.CyclesDiscovered = disc
	sum.SubscriptionsMoved = transitioned

	ambCount, _ := s.ReconcileAmbiguousJobs(ctx, batchSize)
	sum.AmbiguousChecked = ambCount

	claimed, processed, err := s.ProcessNextBatch(ctx, workerID, batchSize)
	sum.JobsClaimed = claimed
	sum.JobsProcessed = processed
	s.observeSchedulerLag(ctx)
	return sum, err
}

// RecoverExpiredLeases reclaims jobs left in CLAIMED after worker crashes without
// losing invoices or issuing duplicate payments.
func (s *Service) RecoverExpiredLeases(ctx context.Context) (int, error) {
	now := s.nowUTC()
	rows, err := s.q().RecoverExpiredBillingLeases(ctx, now)
	if err != nil {
		return 0, err
	}
	if len(rows) > 0 {
		metricLeaseRecoveries.Add(float64(len(rows)))
	}
	return len(rows), nil
}

// DiscoverDueSubscriptions finds due TRIALING/ACTIVE subscriptions, honors cancellation-at-period-end,
// applies scheduled plan changes, enforces catch-up policies across outages, and inserts canonical
// idempotent billing_cycles & billing_jobs rows.
func (s *Service) DiscoverDueSubscriptions(ctx context.Context, batchSize int) (discovered int, transitioned int, err error) {
	now := s.nowUTC()
	dueSubs, err := s.q().ListDueSubscriptions(ctx, walletdb.ListDueSubscriptionsParams{
		Now:       now,
		BatchSize: int32(batchSize),
	})
	if err != nil {
		return 0, 0, err
	}

	for _, candidate := range dueSubs {
		err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
			sub, lErr := q.LockSubscriptionByID(ctx, candidate.ID)
			if lErr != nil {
				return lErr
			}
			if (sub.Status != string(StatusActive) && sub.Status != string(StatusTrialing)) ||
				!sub.NextBillingAt.Valid || sub.NextBillingAt.Time.After(now) {
				metricBillingDuplicatePrevented.WithLabelValues("scheduler_lock_skip").Inc()
				return nil
			}

			// Handle cancel_at_period_end cleanly without creating a renewal charge.
			if sub.CancelAtPeriodEnd && !sub.CurrentPeriodEnd.After(now) {
				prev := sub.Status
				sub, lErr = q.UpdateSubscriptionBillingState(ctx, walletdb.UpdateSubscriptionBillingStateParams{
					Status:                 string(StatusCancelled),
					PlanID:                 sub.PlanID,
					PriceVersionID:         sub.PriceVersionID,
					AmountMinor:            sub.AmountMinor,
					BillingInterval:        sub.BillingInterval,
					IntervalCount:          sub.IntervalCount,
					CurrentPeriodStart:     sub.CurrentPeriodStart,
					CurrentPeriodEnd:       sub.CurrentPeriodEnd,
					NextBillingAt:          pgtype.Timestamptz{},
					CancelAtPeriodEnd:      false,
					CancelledAt:            pgTime(now),
					CancellationReason:     sub.CancellationReason,
					PausedAt:               sub.PausedAt,
					PauseReason:            sub.PauseReason,
					DefaultAuthorizationID: sub.DefaultAuthorizationID,
					ID:                     sub.ID,
				})
				if lErr != nil {
					return lErr
				}
				_, _ = q.CancelOpenJobsForSubscription(ctx, sub.ID)
				metricSubscriptionTransitions.WithLabelValues(prev, string(StatusCancelled)).Inc()
				_ = recordSubEventTx(ctx, q, sub, "subscription.cancelled_at_period_end", prev, string(StatusCancelled), "scheduler", "period_end", "subscription reached end of paid period with cancel_at_period_end", nil, "")
				_ = enqueueOutboxTx(ctx, q, walletevents.SubscriptionCancelled, sub.ID, walletevents.SubscriptionEvent{
					SubscriptionID: sub.ID,
					MerchantID:     sub.MerchantID,
					CustomerID:     sub.CustomerID,
					PlanID:         sub.PlanID,
					Status:         sub.Status,
				})
				transitioned++
				return nil
			}

			// Apply scheduled pending plan change when renewing into the next cycle.
			if sub.PendingPlanID != nil && sub.PendingPriceVersionID != nil &&
				(!sub.PendingChangeEffectiveAt.Valid || !sub.PendingChangeEffectiveAt.Time.After(sub.CurrentPeriodEnd)) {
				if newPr, pErr := q.GetSubscriptionPriceByID(ctx, *sub.PendingPriceVersionID); pErr == nil {
					oldPlanID := sub.PlanID
					sub, lErr = q.UpdateSubscriptionBillingState(ctx, walletdb.UpdateSubscriptionBillingStateParams{
						Status:                   sub.Status,
						PlanID:                   *sub.PendingPlanID,
						PriceVersionID:           newPr.ID,
						AmountMinor:              newPr.AmountMinor,
						BillingInterval:          newPr.BillingInterval,
						IntervalCount:            newPr.IntervalCount,
						CurrentPeriodStart:       sub.CurrentPeriodStart,
						CurrentPeriodEnd:         sub.CurrentPeriodEnd,
						NextBillingAt:            sub.NextBillingAt,
						CancelAtPeriodEnd:        sub.CancelAtPeriodEnd,
						CancelledAt:              sub.CancelledAt,
						CancellationReason:       sub.CancellationReason,
						PausedAt:                 sub.PausedAt,
						PauseReason:              sub.PauseReason,
						DefaultAuthorizationID:   sub.DefaultAuthorizationID,
						PendingPlanID:            nil,
						PendingPriceVersionID:    nil,
						PendingChangeEffectiveAt: pgtype.Timestamptz{},
						ID:                       sub.ID,
					})
					if lErr != nil {
						return lErr
					}
					_ = recordSubEventTx(ctx, q, sub, "subscription.pending_plan_applied", sub.Status, sub.Status, "scheduler", oldPlanID.String(), "applied scheduled next-cycle plan change", map[string]any{
						"old_plan_id":      oldPlanID,
						"new_plan_id":      sub.PlanID,
						"new_amount_minor": sub.AmountMinor,
					}, "")
					_ = enqueueOutboxTx(ctx, q, walletevents.SubscriptionPlanChanged, sub.ID, walletevents.SubscriptionEvent{
						SubscriptionID: sub.ID,
						MerchantID:     sub.MerchantID,
						CustomerID:     sub.CustomerID,
						PlanID:         sub.PlanID,
						Status:         sub.Status,
						AmountMinor:    sub.AmountMinor,
						Currency:       sub.Currency,
					})
				}
			}

			billingType := BillingRecurring
			if sub.Status == string(StatusTrialing) {
				billingType = BillingTrialConversion
			}

			interval := BillingInterval(sub.BillingInterval)
			count := int(sub.IntervalCount)
			pStart := sub.CurrentPeriodEnd
			pEnd := NextPeriodEnd(sub.BillingAnchor, int(sub.BillingAnchorDay), pStart, interval, count)

			// Detect overdue catch-up scenarios when scheduler was down beyond >= 1 full billing period.
			skippedPeriods := 0
			if billingType == BillingRecurring && !pEnd.After(now) {
				catchup := CatchupPolicy(sub.CatchupPolicy)
				if catchup == CatchupSkipMissed || catchup == CatchupSingleCharge {
					curS, curE := pStart, pEnd
					for !curE.After(now) && skippedPeriods < 120 {
						skippedPeriods++
						curS = curE
						curE = NextPeriodEnd(sub.BillingAnchor, int(sub.BillingAnchorDay), curS, interval, count)
					}
					pStart, pEnd = curS, curE
					if catchup == CatchupSkipMissed {
						sub, lErr = q.UpdateSubscriptionBillingState(ctx, walletdb.UpdateSubscriptionBillingStateParams{
							Status:                 sub.Status,
							PlanID:                 sub.PlanID,
							PriceVersionID:         sub.PriceVersionID,
							AmountMinor:            sub.AmountMinor,
							BillingInterval:        sub.BillingInterval,
							IntervalCount:          sub.IntervalCount,
							CurrentPeriodStart:     pStart,
							CurrentPeriodEnd:       pEnd,
							NextBillingAt:          pgTime(pEnd),
							CancelAtPeriodEnd:      sub.CancelAtPeriodEnd,
							CancelledAt:            sub.CancelledAt,
							CancellationReason:     sub.CancellationReason,
							PausedAt:               sub.PausedAt,
							PauseReason:            sub.PauseReason,
							DefaultAuthorizationID: sub.DefaultAuthorizationID,
							ID:                     sub.ID,
						})
						if lErr != nil {
							return lErr
						}
						_ = recordSubEventTx(ctx, q, sub, "scheduler.catchup_skipped_missed", sub.Status, sub.Status, "scheduler", "catchup", "advanced period under skip_missed catchup policy", map[string]any{
							"skipped_periods": skippedPeriods + 1,
							"aligned_end":     pEnd,
						}, "")
						return nil
					}
					billingType = BillingCatchupRecovery
					_ = recordSubEventTx(ctx, q, sub, "scheduler.catchup_recovery", sub.Status, sub.Status, "scheduler", "catchup", "recovered overdue billing under charge_single_catchup policy", map[string]any{
						"skipped_intermediate_periods": skippedPeriods,
						"recovery_period_start":        pStart,
						"recovery_period_end":          pEnd,
					}, "")
				} else {
					billingType = BillingCatchupRecovery
					_ = recordSubEventTx(ctx, q, sub, "scheduler.catchup_recovery", sub.Status, sub.Status, "scheduler", "catchup", "recovering oldest overdue period under charge_all_missed policy", map[string]any{
						"recovery_period_start": pStart,
						"recovery_period_end":   pEnd,
					}, "")
				}
			}

			var maxAttempts int32 = 4
			if sub.RetryPolicyID != nil {
				if rp, rErr := q.GetRetryPolicyByID(ctx, *sub.RetryPolicyID); rErr == nil {
					maxAttempts = 1 + rp.MaxRetries
				}
			} else if rp, rErr := q.GetActiveRetryPolicy(ctx, &sub.MerchantID); rErr == nil {
				maxAttempts = 1 + rp.MaxRetries
			}

			cycKey, idemKey := CycleIdentity(sub.ID.String(), pStart, pEnd, billingType)
			cyc, cErr := q.CreateBillingCycleIdempotent(ctx, walletdb.CreateBillingCycleIdempotentParams{
				SubscriptionID: sub.ID,
				MerchantID:     sub.MerchantID,
				CustomerID:     sub.CustomerID,
				CycleKey:       cycKey,
				PeriodStart:    pStart,
				PeriodEnd:      pEnd,
				BillingType:    string(billingType),
				ScheduledAt:    now,
				Status:         string(CyclePending),
				MaxAttempts:    maxAttempts,
				IdempotencyKey: idemKey,
			})
			if errors.Is(cErr, pgx.ErrNoRows) {
				metricBillingDuplicatePrevented.WithLabelValues("cycle_unique_constraint").Inc()
				return nil
			}
			if cErr != nil {
				return cErr
			}

			if _, jErr := q.CreateBillingJobIdempotent(ctx, walletdb.CreateBillingJobIdempotentParams{
				BillingCycleID: cyc.ID,
				SubscriptionID: sub.ID,
				MerchantID:     sub.MerchantID,
				Status:         "QUEUED",
				AvailableAt:    now,
			}); jErr != nil && !errors.Is(jErr, pgx.ErrNoRows) {
				return jErr
			}

			// Clear next_billing_at cleanly while this canonical cycle executes; settlement
			// advances next_billing_at atomically upon confirmed payment.
			_, lErr = q.UpdateSubscriptionBillingState(ctx, walletdb.UpdateSubscriptionBillingStateParams{
				Status:                   sub.Status,
				PlanID:                   sub.PlanID,
				PriceVersionID:           sub.PriceVersionID,
				AmountMinor:              sub.AmountMinor,
				BillingInterval:          sub.BillingInterval,
				IntervalCount:            sub.IntervalCount,
				CurrentPeriodStart:       sub.CurrentPeriodStart,
				CurrentPeriodEnd:         sub.CurrentPeriodEnd,
				NextBillingAt:            pgtype.Timestamptz{},
				CancelAtPeriodEnd:        sub.CancelAtPeriodEnd,
				CancelledAt:              sub.CancelledAt,
				CancellationReason:       sub.CancellationReason,
				PausedAt:                 sub.PausedAt,
				PauseReason:              sub.PauseReason,
				DefaultAuthorizationID:   sub.DefaultAuthorizationID,
				PendingPlanID:            sub.PendingPlanID,
				PendingPriceVersionID:    sub.PendingPriceVersionID,
				PendingChangeEffectiveAt: sub.PendingChangeEffectiveAt,
				ID:                       sub.ID,
			})
			if lErr != nil {
				return lErr
			}

			metricBillingCyclesTotal.WithLabelValues(string(billingType), "created").Inc()
			_ = enqueueOutboxTx(ctx, q, walletevents.BillingCycleCreated, cyc.ID, walletevents.BillingCycleEvent{
				BillingCycleID: cyc.ID,
				SubscriptionID: sub.ID,
				MerchantID:     sub.MerchantID,
				BillingType:    cyc.BillingType,
				Status:         cyc.Status,
			})
			discovered++
			return nil
		})
		if err != nil {
			s.logger.WarnContext(ctx, "discover due subscription error", "subscription_id", candidate.ID, "err", err)
		}
	}
	return discovered, transitioned, nil
}

// ReconcileAmbiguousJobs inspects due AWAITING_RECONCILIATION billing jobs by querying
// the upstream payment via checkout.VerifyPayment before permitting retry or progression.
func (s *Service) ReconcileAmbiguousJobs(ctx context.Context, batchSize int) (int, error) {
	if s.checkout == nil {
		return 0, nil
	}
	now := s.nowUTC()
	jobs, err := s.q().ListAwaitingReconciliationJobs(ctx, walletdb.ListAwaitingReconciliationJobsParams{
		Now:       now,
		BatchSize: int32(batchSize),
	})
	if err != nil {
		return 0, err
	}
	checked := 0
	for _, j := range jobs {
		cyc, err := s.q().GetBillingCycleByID(ctx, j.BillingCycleID)
		if err != nil || cyc.PaymentID == nil {
			continue
		}
		res, vErr := s.checkout.VerifyPayment(ctx, *cyc.PaymentID, "", "subscription_reconciler", j.ID.String())
		if vErr == nil {
			checked++
		}
		if vErr != nil || res.Status == string(checkout.StatePending) || res.Status == string(checkout.StateProcessing) {
			if curJob, jErr := s.q().GetBillingJobByID(ctx, j.ID); jErr == nil && curJob.Status == "AWAITING_RECONCILIATION" {
				_, _ = s.q().ForceBillingJobStatus(ctx, walletdb.ForceBillingJobStatusParams{
					Status:      "AWAITING_RECONCILIATION",
					AvailableAt: now.Add(30 * time.Second),
					ID:          curJob.ID,
				})
			}
		}
	}
	return checked, nil
}

// ProcessNextBatch claims due jobs using PostgreSQL FOR UPDATE SKIP LOCKED and processes them.
func (s *Service) ProcessNextBatch(ctx context.Context, workerID string, batchSize int) (claimed int, processed int, err error) {
	now := s.nowUTC()
	jobs, err := s.q().ClaimDueBillingJobs(ctx, walletdb.ClaimDueBillingJobsParams{
		Now:            now,
		BatchSize:      int32(batchSize),
		LeaseOwner:     workerID,
		LeaseExpiresAt: pgTime(now.Add(s.leaseDuration)),
	})
	if err != nil {
		return 0, 0, err
	}
	claimed = len(jobs)
	for _, j := range jobs {
		if _, pErr := s.executeClaimedJob(ctx, j, "", nil, ""); pErr == nil {
			processed++
		} else {
			s.logger.WarnContext(ctx, "billing job execution ended with failure", "job_id", j.ID, "cycle_id", j.BillingCycleID, "err", pErr)
		}
	}
	return claimed, processed, nil
}

// AdminRetryJob safely queues an eligible FAILED or WAITING_RETRY billing job for
// immediate re-execution, blocking blind retries if ambiguous upstream state exists.
func (s *Service) AdminRetryJob(ctx context.Context, actorID uuid.UUID, jobID uuid.UUID) (BillingJob, error) {
	now := s.nowUTC()
	var updated walletdb.BillingJob
	var shouldExec bool
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		job, err := q.LockBillingJobByID(ctx, jobID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrJobNotFound
		}
		if err != nil {
			return err
		}
		cyc, err := q.LockBillingCycleByID(ctx, job.BillingCycleID)
		if err != nil {
			return err
		}
		if cyc.Status == string(CycleSucceeded) || job.Status == "COMPLETED" {
			return ErrCycleSettledOrActive
		}
		if cyc.Status == string(CycleAmbiguousPending) || job.Status == "AWAITING_RECONCILIATION" {
			return ErrAmbiguousInProgress
		}
		cycID := cyc.ID
		if existing, lookErr := q.GetPaymentByBillingCycleOpenOrSucceeded(ctx, &cycID); lookErr == nil && existing.Status != string(checkout.StateFailed) {
			return ErrAmbiguousInProgress
		}

		updated, err = q.ForceBillingJobStatus(ctx, walletdb.ForceBillingJobStatusParams{
			Status:      "QUEUED",
			AvailableAt: now,
			BumpFence:   1,
			ID:          job.ID,
		})
		if err != nil {
			return err
		}
		shouldExec = true
		return audit.Record(ctx, tx, audit.Event{
			Actor:   actorID.String(),
			Action:  "billing_job.admin_retry",
			Target:  job.ID.String(),
			Details: map[string]any{"cycle_id": cyc.ID, "subscription_id": job.SubscriptionID},
		})
	})
	if err != nil {
		return BillingJob{}, err
	}
	if shouldExec && s.checkout != nil {
		if claimed, cErr := s.claimSpecificJob(ctx, updated.ID, "admin-retry:"+actorID.String(), now); cErr == nil {
			_, _ = s.executeClaimedJob(ctx, claimed, "", nil, "")
		}
		if latest, lErr := s.q().GetBillingJobByID(ctx, updated.ID); lErr == nil {
			updated = latest
		}
	}
	return toBillingJob(updated), nil
}

// BillingSchedulerJob wraps RunSchedulerTick cleanly for cmd/wallet's jobs.Runner + jobs.Elector.
func (s *Service) BillingSchedulerJob(logger *slog.Logger) func(context.Context) (any, error) {
	return func(ctx context.Context) (any, error) {
		sum, err := s.RunSchedulerTick(ctx, "wallet-leader", 50)
		if err != nil && logger != nil {
			logger.WarnContext(ctx, "subscription billing tick failed", "err", err)
		}
		return sum, err
	}
}

func (s *Service) observeSchedulerLag(ctx context.Context) {
	var minAvail pgtype.Timestamptz
	err := s.store.Pool().QueryRow(ctx, `
		SELECT min(available_at) FROM billing_jobs WHERE status IN ('QUEUED', 'WAITING_RETRY') AND available_at <= $1`,
		s.nowUTC()).Scan(&minAvail)
	if err != nil || !minAvail.Valid {
		metricSchedulerLagSeconds.Set(0)
		return
	}
	lag := s.nowUTC().Sub(minAvail.Time).Seconds()
	if lag < 0 {
		lag = 0
	}
	metricSchedulerLagSeconds.Set(lag)
}
