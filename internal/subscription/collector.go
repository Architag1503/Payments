package subscription

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/fiston-user/payments/internal/checkout"
	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func (s *Service) executeClaimedJob(
	ctx context.Context,
	job walletdb.BillingJob,
	scenarioOverride string,
	providerScenarios map[string]string,
	region string,
) (*checkout.Payment, error) {
	start := time.Now()
	now := s.nowUTC()

	var (
		sub          walletdb.Subscription
		plan         walletdb.SubscriptionPlan
		cycle        walletdb.BillingCycle
		inv          walletdb.Invoice
		authRow      walletdb.PaymentAuthorization
		shortCircuit bool
		existingPay  *checkout.Payment
		authFailCode string
		authFailMsg  string
		attemptNum   int
	)

	// Tx1: Verify fencing token, ensure canonical invoice exists, verify recurring authorization,
	// and short-circuit safely if payment is already settled or awaiting reconciliation.
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		lockedJob, err := q.LockBillingJobByID(ctx, job.ID)
		if err != nil {
			return err
		}
		if lockedJob.FencingToken != job.FencingToken || lockedJob.Status != "CLAIMED" {
			metricBillingDuplicatePrevented.WithLabelValues("fencing_token").Inc()
			return fmt.Errorf("%w: stale worker fence token", apperr.ErrConflict)
		}
		cycle, err = q.LockBillingCycleByID(ctx, lockedJob.BillingCycleID)
		if err != nil {
			return err
		}
		sub, err = q.LockSubscriptionByID(ctx, lockedJob.SubscriptionID)
		if err != nil {
			return err
		}
		plan, err = q.GetSubscriptionPlanByID(ctx, sub.PlanID)
		if err != nil {
			return err
		}

		// Already succeeded or voided/cancelled? Sync job completion cleanly.
		if cycle.Status == string(CycleSucceeded) || cycle.Status == string(CycleCancelled) {
			metricBillingDuplicatePrevented.WithLabelValues("cycle_already_terminal").Inc()
			_, _ = q.UpdateBillingJobWithFence(ctx, walletdb.UpdateBillingJobWithFenceParams{
				Status:                  "COMPLETED",
				AvailableAt:             lockedJob.AvailableAt,
				Attempts:                lockedJob.Attempts,
				LastErrorClassification: "",
				LastError:               "",
				ID:                      lockedJob.ID,
				FencingToken:            lockedJob.FencingToken,
			})
			shortCircuit = true
			return nil
		}

		// Create canonical invoice or reuse existing invoice if worker crashed post-invoice.
		lineType := "subscription"
		desc := fmt.Sprintf("%s (%s)", plan.Name, sub.BillingInterval)
		if cycle.BillingType == string(BillingProrationAdjustment) {
			lineType = "proration_charge"
			desc = fmt.Sprintf("Proration adjustment: %s", plan.Name)
		}
		inv, err = s.CreateOrReuseInvoiceTx(ctx, q, sub, plan, cycle, sub.AmountMinor, lineType, desc)
		if err != nil {
			return err
		}
		iid := inv.ID
		cycle, err = q.UpdateBillingCycleReferences(ctx, walletdb.UpdateBillingCycleReferencesParams{
			Status:           cycle.Status,
			InvoiceID:        &iid,
			PaymentID:        cycle.PaymentID,
			AttemptCount:     cycle.AttemptCount,
			NextRetryAt:      cycle.NextRetryAt,
			LastErrorClass:   cycle.LastErrorClass,
			LastErrorMessage: cycle.LastErrorMessage,
			CompletedAt:      cycle.CompletedAt,
			ID:               cycle.ID,
		})
		if err != nil {
			return err
		}

		if inv.Status == string(InvoicePaid) {
			_, _ = q.UpdateBillingCycleReferences(ctx, walletdb.UpdateBillingCycleReferencesParams{
				Status:       string(CycleSucceeded),
				InvoiceID:    &iid,
				PaymentID:    cycle.PaymentID,
				AttemptCount: cycle.AttemptCount,
				CompletedAt:  pgTime(now),
				ID:           cycle.ID,
			})
			_, _ = q.UpdateBillingJobWithFence(ctx, walletdb.UpdateBillingJobWithFenceParams{
				Status:       "COMPLETED",
				AvailableAt:  lockedJob.AvailableAt,
				Attempts:     lockedJob.Attempts,
				ID:           lockedJob.ID,
				FencingToken: lockedJob.FencingToken,
			})
			shortCircuit = true
			return nil
		}

		// Check if a payment for this billing cycle is already active/unknown/succeeded (Scenario C/D/F).
		cycID := cycle.ID
		if existing, lookErr := q.GetPaymentByBillingCycleOpenOrSucceeded(ctx, &cycID); lookErr == nil {
			metricBillingDuplicatePrevented.WithLabelValues("payment_cycle_unique").Inc()
			switch existing.Status {
			case string(checkout.StateSucceeded):
				if sErr := s.OnSubscriptionPaymentSettled(ctx, tx, existing); sErr != nil {
					return sErr
				}
				pCopy := toCheckoutPayment(existing)
				existingPay = &pCopy
				shortCircuit = true
				return nil
			case string(checkout.StateProcessing):
				// Unknown / in-flight upstream outcome: hold for verification/webhook before retrying!
				pid := existing.ID
				_, _ = q.UpdateBillingCycleReferences(ctx, walletdb.UpdateBillingCycleReferencesParams{
					Status:           string(CycleAmbiguousPending),
					InvoiceID:        &iid,
					PaymentID:        &pid,
					AttemptCount:     cycle.AttemptCount,
					LastErrorClass:   "unknown_payment_outcome",
					LastErrorMessage: "awaiting verification of existing in-flight payment",
					ID:               cycle.ID,
				})
				_, _ = q.UpdateBillingJobWithFence(ctx, walletdb.UpdateBillingJobWithFenceParams{
					Status:                  "AWAITING_RECONCILIATION",
					AvailableAt:             now.Add(30 * time.Second),
					Attempts:                lockedJob.Attempts,
					LastErrorClassification: "unknown_payment_outcome",
					LastError:               "existing processing/unknown payment awaiting verification",
					ID:                      lockedJob.ID,
					FencingToken:            lockedJob.FencingToken,
				})
				shortCircuit = true
				return nil
			case string(checkout.StatePending):
				_, _ = q.UpdateBillingJobWithFence(ctx, walletdb.UpdateBillingJobWithFenceParams{
					Status:                  "AWAITING_RECONCILIATION",
					AvailableAt:             now.Add(30 * time.Second),
					Attempts:                lockedJob.Attempts,
					LastErrorClassification: "pending_confirmation",
					LastError:               "existing pending payment awaiting confirmation",
					ID:                      lockedJob.ID,
					FencingToken:            lockedJob.FencingToken,
				})
				shortCircuit = true
				return nil
			}
		} else if !errors.Is(lookErr, pgx.ErrNoRows) {
			return lookErr
		}

		if cycle.Status == string(CycleAmbiguousPending) {
			_, _ = q.UpdateBillingJobWithFence(ctx, walletdb.UpdateBillingJobWithFenceParams{
				Status:                  "AWAITING_RECONCILIATION",
				AvailableAt:             now.Add(30 * time.Second),
				Attempts:                lockedJob.Attempts,
				LastErrorClassification: "unknown_payment_outcome",
				LastError:               cycle.LastErrorMessage,
				ID:                      lockedJob.ID,
				FencingToken:            lockedJob.FencingToken,
			})
			shortCircuit = true
			return nil
		}

		// Validate recurring payment authorization strictly before dispatching payment.
		var authErr error
		authRow, authErr = s.validateAuthorizationForRecurring(ctx, q, sub.DefaultAuthorizationID, sub.MerchantID, sub.CustomerID, sub.Currency, now)
		if authErr != nil {
			authFailCode = classifyAuthErrCode(authErr)
			authFailMsg = authErr.Error()
		}

		attemptNum, err = nextBillingAttemptNumberTx(ctx, tx, cycle.ID)
		if err != nil {
			return err
		}

		if authFailCode == "" {
			_, err = q.UpdateBillingCycleReferences(ctx, walletdb.UpdateBillingCycleReferencesParams{
				Status:       string(CycleProcessing),
				InvoiceID:    &iid,
				AttemptCount: int32(attemptNum),
				ID:           cycle.ID,
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if shortCircuit {
		metricBillingJobDuration.WithLabelValues("short_circuit").Observe(time.Since(start).Seconds())
		return existingPay, nil
	}

	// Handle revoked / expired authorization cleanly without invoking external PSPs.
	if authFailCode != "" {
		err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
			lockedJob, lErr := q.LockBillingJobByID(ctx, job.ID)
			if lErr != nil || lockedJob.FencingToken != job.FencingToken {
				return fmt.Errorf("%w: stale fence", apperr.ErrConflict)
			}
			return s.applyBillingFailureTx(ctx, tx, q, sub.ID, cycle.ID, inv.ID, nil, sub.DefaultAuthorizationID, "", "", attemptNum, provider.FailureInvalidRequest, provider.OutcomeConfirmedFailure, authFailCode, authFailMsg)
		})
		metricBillingJobDuration.WithLabelValues("auth_failed").Observe(time.Since(start).Seconds())
		return nil, err
	}

	// Step 2 (outside DB transaction): execute payment collection through shared Milestone 3/4 pipeline.
	res, execErr := s.checkout.ExecuteRecurringCharge(ctx, checkout.RecurringChargeInput{
		SubscriptionID:       sub.ID,
		BillingCycleID:       cycle.ID,
		InvoiceID:            inv.ID,
		AuthorizationID:      authRow.ID,
		MerchantID:           sub.MerchantID,
		MerchantWalletID:     sub.MerchantWalletID,
		CustomerID:           sub.CustomerID,
		PayerWalletID:        authRow.WalletID,
		AmountMinor:          inv.AmountDueMinor,
		Currency:             inv.Currency,
		PaymentMethod:        authRow.PaymentMethod,
		ProviderHint:         authRow.ProviderCode,
		AuthorizationRef:     authRow.ProviderTokenRef,
		Region:               region,
		Description:          fmt.Sprintf("%s (%s)", plan.Name, inv.InvoiceNumber),
		AttemptNumber:        attemptNum,
		IdempotencyKey:       cycle.IdempotencyKey,
		Scenario:             scenarioOverride,
		ProviderScenarios:    providerScenarios,
		ExpectedFencingToken: job.FencingToken,
	})
	if execErr != nil {
		// Infrastructure / routing pre-send error before payment row creation -> evaluate retry policy safely.
		_ = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
			lockedJob, lErr := q.LockBillingJobByID(ctx, job.ID)
			if lErr != nil || lockedJob.FencingToken != job.FencingToken {
				return nil
			}
			cls, out, _ := provider.ClassifyError(execErr)
			return s.applyBillingFailureTx(ctx, tx, q, sub.ID, cycle.ID, inv.ID, nil, authRow.ID, "", "", attemptNum, cls, out, "routing_or_dispatch_error", provider.RedactSensitive(execErr.Error()))
		})
		metricBillingJobDuration.WithLabelValues("dispatch_error").Observe(time.Since(start).Seconds())
		return nil, execErr
	}

	// Handle ambiguous UNKNOWN outcome (not terminal in payments table, so subHook wasn't triggered yet).
	if res.Outcome == "UNKNOWN" {
		err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
			return s.handleAmbiguousOutcomeTx(ctx, tx, q, cycle.ID, inv.ID, res.Payment.ID, authRow.ID, res.Payment.Provider, attemptNum, res.FailureCode, res.FailureReason)
		})
		metricBillingJobDuration.WithLabelValues("ambiguous").Observe(time.Since(start).Seconds())
		return &res.Payment, err
	}

	// Record PENDING async payment waiting for webhook/verify.
	if res.Outcome == "PENDING" {
		err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
			lockedCycle, err := q.LockBillingCycleByID(ctx, cycle.ID)
			if err != nil {
				return err
			}
			if lockedCycle.Status == string(CycleSucceeded) {
				return nil
			}
			pid := res.Payment.ID
			_, _ = q.UpdateBillingCycleReferences(ctx, walletdb.UpdateBillingCycleReferencesParams{
				Status:       string(CycleProcessing),
				InvoiceID:    &inv.ID,
				PaymentID:    &pid,
				AttemptCount: int32(attemptNum),
				ID:           cycle.ID,
			})
			_, _ = q.InsertBillingAttempt(ctx, walletdb.InsertBillingAttemptParams{
				BillingCycleID:    cycle.ID,
				InvoiceID:         inv.ID,
				PaymentID:         &pid,
				AttemptNumber:     int32(attemptNum),
				AuthorizationID:   authRow.ID,
				ProviderCode:      res.Payment.Provider,
				ProviderReference: res.Payment.ProviderReference,
				Outcome:           "PENDING",
				IdempotencyKey:    fmt.Sprintf("%s:att%d", cycle.IdempotencyKey, attemptNum),
			})
			if j, jErr := q.LockBillingJobByCycleID(ctx, cycle.ID); jErr == nil {
				_, _ = q.ForceBillingJobStatus(ctx, walletdb.ForceBillingJobStatusParams{
					Status:      "AWAITING_RECONCILIATION",
					AvailableAt: now.Add(30 * time.Second),
					BumpFence:   1,
					ID:          j.ID,
				})
			}
			return nil
		})
		metricBillingJobDuration.WithLabelValues("pending").Observe(time.Since(start).Seconds())
		return &res.Payment, err
	}

	metricBillingJobDuration.WithLabelValues(res.Outcome).Observe(time.Since(start).Seconds())
	pCopy := res.Payment
	return &pCopy, nil
}

// OnSubscriptionPaymentSettled settles the linked invoice, billing cycle, durable job,
// and advances subscription period & outbox notifications atomically inside tx.
func (s *Service) OnSubscriptionPaymentSettled(ctx context.Context, tx pgx.Tx, p walletdb.Payment) error {
	if p.BillingCycleID == nil || p.InvoiceID == nil || p.SubscriptionID == nil {
		return nil
	}
	q := walletdb.New(tx)
	now := s.nowUTC()

	cycle, err := q.LockBillingCycleByID(ctx, *p.BillingCycleID)
	if err != nil {
		return err
	}
	inv, err := q.LockInvoiceByID(ctx, *p.InvoiceID)
	if err != nil {
		return err
	}
	sub, err := q.LockSubscriptionByID(ctx, *p.SubscriptionID)
	if err != nil {
		return err
	}
	if cycle.Status == string(CycleSucceeded) && inv.Status == string(InvoicePaid) {
		metricBillingDuplicatePrevented.WithLabelValues("settled_hook_idempotent").Inc()
		return nil
	}

	if inv.Status != string(InvoicePaid) {
		inv, err = q.MarkInvoicePaid(ctx, walletdb.MarkInvoicePaidParams{
			PaidAt: pgTime(now),
			ID:     inv.ID,
		})
		if err != nil {
			return err
		}
		metricInvoicesTotal.WithLabelValues(inv.Status, inv.Currency).Inc()
		_ = enqueueOutboxTx(ctx, q, walletevents.InvoicePaid, inv.ID, walletevents.InvoiceEvent{
			InvoiceID:      inv.ID,
			InvoiceNumber:  inv.InvoiceNumber,
			SubscriptionID: inv.SubscriptionID,
			BillingCycleID: inv.BillingCycleID,
			MerchantID:     inv.MerchantID,
			CustomerID:     inv.CustomerID,
			Status:         inv.Status,
			TotalMinor:     inv.TotalMinor,
			AmountDueMinor: inv.AmountDueMinor,
			Currency:       inv.Currency,
		})
	}

	attemptNum, _ := nextBillingAttemptNumberTx(ctx, tx, cycle.ID)
	pid := p.ID
	var authID uuid.UUID
	if p.PaymentAuthorizationID != nil {
		authID = *p.PaymentAuthorizationID
	} else {
		authID = sub.DefaultAuthorizationID
	}
	_, _ = q.InsertBillingAttempt(ctx, walletdb.InsertBillingAttemptParams{
		BillingCycleID:    cycle.ID,
		InvoiceID:         inv.ID,
		PaymentID:         &pid,
		AttemptNumber:     int32(attemptNum),
		AuthorizationID:   authID,
		ProviderCode:      p.Provider,
		ProviderReference: p.ProviderReference,
		Outcome:           "SUCCEEDED",
		IdempotencyKey:    fmt.Sprintf("%s:att%d", cycle.IdempotencyKey, attemptNum),
	})

	cycle, err = q.UpdateBillingCycleReferences(ctx, walletdb.UpdateBillingCycleReferencesParams{
		Status:       string(CycleSucceeded),
		InvoiceID:    &inv.ID,
		PaymentID:    &pid,
		AttemptCount: max(cycle.AttemptCount, int32(attemptNum)),
		CompletedAt:  pgTime(now),
		ID:           cycle.ID,
	})
	if err != nil {
		return err
	}
	metricBillingCyclesTotal.WithLabelValues(cycle.BillingType, "succeeded").Inc()

	if job, jErr := q.LockBillingJobByCycleID(ctx, cycle.ID); jErr == nil {
		_, _ = q.ForceBillingJobStatus(ctx, walletdb.ForceBillingJobStatusParams{
			Status:      "COMPLETED",
			AvailableAt: now,
			BumpFence:   1,
			SetAttempts: true,
			Attempts:    cycle.AttemptCount,
			SetError:    true,
			LastError:   "",
			ID:          job.ID,
		})
	}

	prevStatus := sub.Status
	pStart := sub.CurrentPeriodStart
	pEnd := sub.CurrentPeriodEnd
	nextBill := pEnd
	switch BillingType(cycle.BillingType) {
	case BillingTrialConversion, BillingRecurring, BillingCatchupRecovery:
		pStart = cycle.PeriodStart
		pEnd = cycle.PeriodEnd
		nextBill = pEnd
	case BillingInitial, BillingProrationAdjustment:
		nextBill = pEnd
	}

	sub, err = q.UpdateSubscriptionBillingState(ctx, walletdb.UpdateSubscriptionBillingStateParams{
		Status:                   string(StatusActive),
		PlanID:                   sub.PlanID,
		PriceVersionID:           sub.PriceVersionID,
		AmountMinor:              sub.AmountMinor,
		BillingInterval:          sub.BillingInterval,
		IntervalCount:            sub.IntervalCount,
		CurrentPeriodStart:       pStart,
		CurrentPeriodEnd:         pEnd,
		NextBillingAt:            pgTime(nextBill),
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
	if err != nil {
		return err
	}
	if prevStatus != string(StatusActive) {
		metricSubscriptionTransitions.WithLabelValues(prevStatus, string(StatusActive)).Inc()
	}

	evType := walletevents.SubscriptionRenewed
	auditEv := "subscription.renewed"
	if prevStatus == string(StatusIncomplete) || prevStatus == string(StatusTrialing) {
		evType = walletevents.SubscriptionActivated
		auditEv = "subscription.activated"
	} else if prevStatus == string(StatusPastDue) || prevStatus == string(StatusUnpaid) {
		auditEv = "payment.recovered"
		_ = enqueueOutboxTx(ctx, q, walletevents.PaymentRecovered, sub.ID, walletevents.SubscriptionEvent{
			SubscriptionID: sub.ID,
			MerchantID:     sub.MerchantID,
			CustomerID:     sub.CustomerID,
			PlanID:         sub.PlanID,
			InvoiceID:      &inv.ID,
			BillingCycleID: &cycle.ID,
			PaymentID:      &pid,
			Status:         sub.Status,
			AmountMinor:    inv.TotalMinor,
			Currency:       inv.Currency,
		})
	}

	_ = recordSubEventTx(ctx, q, sub, auditEv, prevStatus, sub.Status, "billing_engine", p.ID.String(), "payment settled invoice "+inv.InvoiceNumber, map[string]any{
		"invoice_id":     inv.ID,
		"invoice_number": inv.InvoiceNumber,
		"payment_id":     p.ID,
		"cycle_id":       cycle.ID,
		"period_start":   pStart,
		"period_end":     pEnd,
	}, "")
	_ = enqueueOutboxTx(ctx, q, evType, sub.ID, walletevents.SubscriptionEvent{
		SubscriptionID:   sub.ID,
		MerchantID:       sub.MerchantID,
		CustomerID:       sub.CustomerID,
		PlanID:           sub.PlanID,
		InvoiceID:        &inv.ID,
		BillingCycleID:   &cycle.ID,
		PaymentID:        &pid,
		Status:           sub.Status,
		AmountMinor:      inv.TotalMinor,
		Currency:         inv.Currency,
		CurrentPeriodEnd: &pEnd,
	})
	_ = enqueueOutboxTx(ctx, q, walletevents.BillingCycleCompleted, cycle.ID, walletevents.BillingCycleEvent{
		BillingCycleID: cycle.ID,
		SubscriptionID: sub.ID,
		MerchantID:     sub.MerchantID,
		BillingType:    cycle.BillingType,
		Status:         cycle.Status,
		InvoiceID:      &inv.ID,
		PaymentID:      &pid,
	})
	return nil
}

// OnSubscriptionPaymentFailed transitions retry schedules, PAST_DUE / UNPAID / CANCELLED dunning,
// and emits failure/recovery notification events atomically inside tx.
func (s *Service) OnSubscriptionPaymentFailed(ctx context.Context, tx pgx.Tx, p walletdb.Payment) error {
	if p.BillingCycleID == nil || p.InvoiceID == nil || p.SubscriptionID == nil {
		return nil
	}
	q := walletdb.New(tx)
	attemptNum, _ := nextBillingAttemptNumberTx(ctx, tx, *p.BillingCycleID)
	cls := provider.FailureCustomerDecline
	if p.FailureCode == "provider_timeout" || p.FailureCode == "sandbox_timeout" {
		cls = provider.FailureTimeout
	}
	var authID uuid.UUID
	if p.PaymentAuthorizationID != nil {
		authID = *p.PaymentAuthorizationID
	}
	pid := p.ID
	return s.applyBillingFailureTx(ctx, tx, q, *p.SubscriptionID, *p.BillingCycleID, *p.InvoiceID, &pid, authID, p.Provider, p.ProviderReference, attemptNum, cls, provider.OutcomeConfirmedFailure, p.FailureCode, p.FailureReason)
}

func (s *Service) handleAmbiguousOutcomeTx(
	ctx context.Context,
	tx pgx.Tx,
	q *walletdb.Queries,
	cycleID, invID, payID, authID uuid.UUID,
	provCode string,
	attemptNum int,
	code, reason string,
) error {
	now := s.nowUTC()
	nextCheck := now.Add(30 * time.Second)
	cycle, err := q.LockBillingCycleByID(ctx, cycleID)
	if err != nil {
		return err
	}
	_, _ = q.InsertBillingAttempt(ctx, walletdb.InsertBillingAttemptParams{
		BillingCycleID:        cycleID,
		InvoiceID:             invID,
		PaymentID:             &payID,
		AttemptNumber:         int32(attemptNum),
		AuthorizationID:       authID,
		ProviderCode:          provCode,
		Outcome:               "UNKNOWN",
		FailureClassification: "unknown_payment_outcome",
		FailureCode:           code,
		FailureReason:         reason,
		IdempotencyKey:        fmt.Sprintf("%s:att%d", cycle.IdempotencyKey, attemptNum),
		NextRetryAt:           pgTime(nextCheck),
	})
	_, _ = q.UpdateBillingCycleReferences(ctx, walletdb.UpdateBillingCycleReferencesParams{
		Status:           string(CycleAmbiguousPending),
		InvoiceID:        &invID,
		PaymentID:        &payID,
		AttemptCount:     int32(attemptNum),
		NextRetryAt:      pgTime(nextCheck),
		LastErrorClass:   "unknown_payment_outcome",
		LastErrorMessage: reason,
		ID:               cycle.ID,
	})
	if job, jErr := q.LockBillingJobByCycleID(ctx, cycle.ID); jErr == nil {
		_, _ = q.ForceBillingJobStatus(ctx, walletdb.ForceBillingJobStatusParams{
			Status:                  "AWAITING_RECONCILIATION",
			AvailableAt:             nextCheck,
			BumpFence:               1,
			SetAttempts:             true,
			Attempts:                int32(attemptNum),
			SetError:                true,
			LastErrorClassification: "unknown_payment_outcome",
			LastError:               reason,
			ID:                      job.ID,
		})
	}
	metricAmbiguousOutcomes.WithLabelValues(provCode).Inc()
	return nil
}

func (s *Service) applyBillingFailureTx(
	ctx context.Context,
	tx pgx.Tx,
	q *walletdb.Queries,
	subID, cycleID, invID uuid.UUID,
	payID *uuid.UUID,
	authID uuid.UUID,
	provCode, provRef string,
	attemptNum int,
	failureClass provider.FailureClass,
	outcome provider.AttemptOutcome,
	failureCode, failureReason string,
) error {
	now := s.nowUTC()
	cycle, err := q.LockBillingCycleByID(ctx, cycleID)
	if err != nil {
		return err
	}
	if cycle.Status == string(CycleSucceeded) {
		return nil
	}
	inv, err := q.LockInvoiceByID(ctx, invID)
	if err != nil {
		return err
	}
	if inv.Status == string(InvoicePaid) {
		return nil
	}
	sub, err := q.LockSubscriptionByID(ctx, subID)
	if err != nil {
		return err
	}
	if authID == uuid.Nil {
		authID = sub.DefaultAuthorizationID
	}

	pol := DefaultRetryPolicy()
	if sub.RetryPolicyID != nil {
		if rp, rErr := q.GetRetryPolicyByID(ctx, *sub.RetryPolicyID); rErr == nil {
			pol = toRetryPolicy(rp)
		}
	} else if rp, rErr := q.GetActiveRetryPolicy(ctx, &sub.MerchantID); rErr == nil {
		pol = toRetryPolicy(rp)
	}

	dec := EvaluateRetryDecision(now, pol, attemptNum, failureClass, outcome, failureCode, failureReason)
	if dec.RequiresReconcile && payID != nil {
		return s.handleAmbiguousOutcomeTx(ctx, tx, q, cycle.ID, inv.ID, *payID, authID, provCode, attemptNum, failureCode, failureReason)
	}

	_, _ = q.InsertBillingAttempt(ctx, walletdb.InsertBillingAttemptParams{
		BillingCycleID:        cycle.ID,
		InvoiceID:             inv.ID,
		PaymentID:             payID,
		AttemptNumber:         int32(attemptNum),
		AuthorizationID:       authID,
		ProviderCode:          provCode,
		ProviderReference:     provRef,
		Outcome:               "FAILED",
		FailureClassification: dec.FailureClassification,
		FailureCode:           failureCode,
		FailureReason:         failureReason,
		IdempotencyKey:        fmt.Sprintf("%s:att%d", cycle.IdempotencyKey, attemptNum),
		NextRetryAt:           pgTimePtr(dec.NextRetryAt),
	})

	_ = enqueueOutboxTx(ctx, q, walletevents.InvoicePaymentFailed, inv.ID, walletevents.InvoiceEvent{
		InvoiceID:      inv.ID,
		InvoiceNumber:  inv.InvoiceNumber,
		SubscriptionID: sub.ID,
		BillingCycleID: cycle.ID,
		MerchantID:     sub.MerchantID,
		CustomerID:     sub.CustomerID,
		Status:         inv.Status,
		TotalMinor:     inv.TotalMinor,
		AmountDueMinor: inv.AmountDueMinor,
		Currency:       inv.Currency,
		FailureCode:    failureCode,
		FailureReason:  failureReason,
	})

	if dec.Retryable && dec.NextRetryAt != nil {
		metricPaymentRetries.WithLabelValues(dec.FailureClassification, "scheduled").Inc()
		_, _ = q.UpdateBillingCycleReferences(ctx, walletdb.UpdateBillingCycleReferencesParams{
			Status:           string(CycleRetryScheduled),
			InvoiceID:        &inv.ID,
			PaymentID:        payID,
			AttemptCount:     int32(attemptNum),
			NextRetryAt:      pgTime(*dec.NextRetryAt),
			LastErrorClass:   dec.FailureClassification,
			LastErrorMessage: failureReason,
			ID:               cycle.ID,
		})
		if job, jErr := q.LockBillingJobByCycleID(ctx, cycle.ID); jErr == nil {
			_, _ = q.ForceBillingJobStatus(ctx, walletdb.ForceBillingJobStatusParams{
				Status:                  "WAITING_RETRY",
				AvailableAt:             *dec.NextRetryAt,
				BumpFence:               1,
				SetAttempts:             true,
				Attempts:                int32(attemptNum),
				SetError:                true,
				LastErrorClassification: dec.FailureClassification,
				LastError:               failureReason,
				ID:                      job.ID,
			})
		}

		prev := sub.Status
		if !SubscriptionStatus(sub.Status).Final() && sub.Status != string(StatusPaused) && sub.Status != string(StatusPastDue) {
			sub, err = q.UpdateSubscriptionBillingState(ctx, walletdb.UpdateSubscriptionBillingStateParams{
				Status:                   string(StatusPastDue),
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
			if err != nil {
				return err
			}
			metricSubscriptionTransitions.WithLabelValues(prev, string(StatusPastDue)).Inc()
			_ = enqueueOutboxTx(ctx, q, walletevents.SubscriptionPastDue, sub.ID, walletevents.SubscriptionEvent{
				SubscriptionID: sub.ID,
				MerchantID:     sub.MerchantID,
				CustomerID:     sub.CustomerID,
				PlanID:         sub.PlanID,
				InvoiceID:      &inv.ID,
				BillingCycleID: &cycle.ID,
				PaymentID:      payID,
				Status:         sub.Status,
				AmountMinor:    inv.TotalMinor,
				Currency:       inv.Currency,
				AttemptNumber:  attemptNum,
				NextRetryAt:    dec.NextRetryAt,
				FailureCode:    failureCode,
				FailureReason:  failureReason,
			})
		}

		_ = recordSubEventTx(ctx, q, sub, "payment.retry_scheduled", prev, sub.Status, "dunning_engine", inv.ID.String(), "scheduled payment retry", map[string]any{
			"attempt":        attemptNum,
			"next_retry_at":  dec.NextRetryAt,
			"failure_class":  dec.FailureClassification,
			"failure_reason": failureReason,
		}, "")
		_ = enqueueOutboxTx(ctx, q, walletevents.PaymentRetryScheduled, sub.ID, walletevents.SubscriptionEvent{
			SubscriptionID: sub.ID,
			MerchantID:     sub.MerchantID,
			CustomerID:     sub.CustomerID,
			PlanID:         sub.PlanID,
			InvoiceID:      &inv.ID,
			BillingCycleID: &cycle.ID,
			PaymentID:      payID,
			Status:         sub.Status,
			AmountMinor:    inv.TotalMinor,
			Currency:       inv.Currency,
			AttemptNumber:  attemptNum,
			NextRetryAt:    dec.NextRetryAt,
			FailureCode:    failureCode,
			FailureReason:  failureReason,
		})
		return nil
	}

	// Retry exhausted or permanent invalid/revoked authorization -> finalize cycle FAILED & escalate subscription.
	metricPaymentRetries.WithLabelValues(dec.FailureClassification, "exhausted").Inc()
	metricBillingCyclesTotal.WithLabelValues(cycle.BillingType, "failed").Inc()
	_, _ = q.MarkInvoiceUncollectible(ctx, inv.ID)
	_, _ = q.UpdateBillingCycleReferences(ctx, walletdb.UpdateBillingCycleReferencesParams{
		Status:           string(CycleFailed),
		InvoiceID:        &inv.ID,
		PaymentID:        payID,
		AttemptCount:     int32(attemptNum),
		LastErrorClass:   dec.FailureClassification,
		LastErrorMessage: failureReason,
		CompletedAt:      pgTime(now),
		ID:               cycle.ID,
	})
	if job, jErr := q.LockBillingJobByCycleID(ctx, cycle.ID); jErr == nil {
		_, _ = q.ForceBillingJobStatus(ctx, walletdb.ForceBillingJobStatusParams{
			Status:                  "FAILED",
			AvailableAt:             now,
			BumpFence:               1,
			SetAttempts:             true,
			Attempts:                int32(attemptNum),
			SetError:                true,
			LastErrorClassification: dec.FailureClassification,
			LastError:               failureReason,
			ID:                      job.ID,
		})
	}

	targetStatus := StatusUnpaid
	evOutbox := walletevents.SubscriptionUnpaid
	var cancelAt pgtype.Timestamptz
	if pol.FinalAction == "cancel" {
		targetStatus = StatusCancelled
		evOutbox = walletevents.SubscriptionCancelled
		cancelAt = pgTime(now)
	} else if pol.FinalAction == "expire" {
		targetStatus = StatusExpired
		evOutbox = walletevents.SubscriptionExpired
	}

	prev := sub.Status
	sub, err = q.UpdateSubscriptionBillingState(ctx, walletdb.UpdateSubscriptionBillingStateParams{
		Status:                 string(targetStatus),
		PlanID:                 sub.PlanID,
		PriceVersionID:         sub.PriceVersionID,
		AmountMinor:            sub.AmountMinor,
		BillingInterval:        sub.BillingInterval,
		IntervalCount:          sub.IntervalCount,
		CurrentPeriodStart:     sub.CurrentPeriodStart,
		CurrentPeriodEnd:       sub.CurrentPeriodEnd,
		NextBillingAt:          pgtype.Timestamptz{},
		CancelledAt:            cancelAt,
		CancellationReason:     failureReason,
		PausedAt:               sub.PausedAt,
		PauseReason:            sub.PauseReason,
		DefaultAuthorizationID: sub.DefaultAuthorizationID,
		ID:                     sub.ID,
	})
	if err != nil {
		return err
	}
	metricSubscriptionTransitions.WithLabelValues(prev, string(targetStatus)).Inc()
	_ = recordSubEventTx(ctx, q, sub, "dunning.exhausted", prev, string(targetStatus), "dunning_engine", inv.ID.String(), "dunning retry policy exhausted", map[string]any{
		"failure_class":  dec.FailureClassification,
		"failure_reason": failureReason,
		"attempts":       attemptNum,
	}, "")
	return enqueueOutboxTx(ctx, q, evOutbox, sub.ID, walletevents.SubscriptionEvent{
		SubscriptionID: sub.ID,
		MerchantID:     sub.MerchantID,
		CustomerID:     sub.CustomerID,
		PlanID:         sub.PlanID,
		InvoiceID:      &inv.ID,
		BillingCycleID: &cycle.ID,
		PaymentID:      payID,
		Status:         sub.Status,
		AmountMinor:    inv.TotalMinor,
		Currency:       inv.Currency,
		AttemptNumber:  attemptNum,
		FailureCode:    failureCode,
		FailureReason:  failureReason,
	})
}

func (s *Service) claimSpecificJob(ctx context.Context, jobID uuid.UUID, owner string, now time.Time) (walletdb.BillingJob, error) {
	var out walletdb.BillingJob
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		cur, err := q.LockBillingJobByID(ctx, jobID)
		if err != nil {
			return err
		}
		if cur.Status != "QUEUED" && cur.Status != "WAITING_RETRY" {
			return fmt.Errorf("%w: job status is %s", apperr.ErrConflict, cur.Status)
		}
		leaseExp := pgTime(now.Add(s.leaseDuration))
		out, err = q.ForceBillingJobStatus(ctx, walletdb.ForceBillingJobStatusParams{
			Status:         "CLAIMED",
			AvailableAt:    cur.AvailableAt,
			LeaseOwner:     owner,
			LeaseExpiresAt: leaseExp,
			BumpFence:      1,
			ID:             cur.ID,
		})
		return err
	})
	return out, err
}

func nextBillingAttemptNumberTx(ctx context.Context, tx pgx.Tx, cycleID uuid.UUID) (int, error) {
	var n int
	err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(attempt_number), 0)::integer + 1 FROM billing_attempts WHERE billing_cycle_id = $1`, cycleID).Scan(&n)
	if n < 1 {
		n = 1
	}
	return n, err
}

func classifyAuthErrCode(err error) string {
	switch {
	case errors.Is(err, ErrAuthorizationRevoked):
		return "revoked_mandate"
	case errors.Is(err, ErrAuthorizationExpired):
		return "expired_payment_method"
	case errors.Is(err, ErrRecurringAuthRequired):
		return "recurring_authorization_required"
	default:
		return "authorization_invalid"
	}
}

func toCheckoutPayment(p walletdb.Payment) checkout.Payment {
	var settled *time.Time
	if p.SettledAt.Valid {
		t := p.SettledAt.Time.UTC()
		settled = &t
	}
	var linkID, sessID uuid.UUID
	if p.PaymentLinkID != nil {
		linkID = *p.PaymentLinkID
	}
	if p.CheckoutSessionID != nil {
		sessID = *p.CheckoutSessionID
	}
	return checkout.Payment{
		ID:                     p.ID,
		PaymentLinkID:          linkID,
		CheckoutSessionID:      sessID,
		SubscriptionID:         p.SubscriptionID,
		BillingCycleID:         p.BillingCycleID,
		InvoiceID:              p.InvoiceID,
		PaymentAuthorizationID: p.PaymentAuthorizationID,
		MerchantID:             p.MerchantID,
		MerchantWalletID:       p.MerchantWalletID,
		CustomerID:             p.CustomerID,
		PayerWalletID:          p.PayerWalletID,
		Amount:                 p.Amount,
		Currency:               p.Currency,
		FormattedAmount:        formatMoney(p.Amount, p.Currency),
		PaymentMethod:          p.PaymentMethod,
		Provider:               p.Provider,
		ProviderReference:      p.ProviderReference,
		ProviderActionURL:      p.ProviderActionUrl,
		Region:                 p.Region,
		RoutingDecisionID:      p.RoutingDecisionID,
		AttemptCount:           p.AttemptCount,
		InternalTransactionID:  p.InternalTransactionID,
		ReceiptAssetID:         p.ReceiptAssetID,
		Status:                 p.Status,
		FailureCode:            p.FailureCode,
		FailureReason:          p.FailureReason,
		CreatedAt:              p.CreatedAt.UTC(),
		UpdatedAt:              p.UpdatedAt.UTC(),
		SettledAt:              settled,
	}
}
