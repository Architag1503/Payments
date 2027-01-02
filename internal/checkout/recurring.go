package checkout

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/platform/httpx"
	"github.com/fiston-user/payments/internal/platform/telemetry"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/routing"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// RecurringChargeInput requests recurring collection for one canonical subscription billing cycle.
type RecurringChargeInput struct {
	SubscriptionID       uuid.UUID
	BillingCycleID       uuid.UUID
	InvoiceID            uuid.UUID
	AuthorizationID      uuid.UUID
	MerchantID           uuid.UUID
	MerchantWalletID     uuid.UUID
	CustomerID           uuid.UUID
	PayerWalletID        *uuid.UUID
	AmountMinor          int64
	Currency             string
	PaymentMethod        string
	ProviderHint         string // optional bound provider when token belongs strictly to a specific PSP
	AuthorizationRef     string // non-secret mandate/token reference
	Region               string
	Description          string
	AttemptNumber        int
	IdempotencyKey       string
	Scenario             string            // sandbox simulation override
	ProviderScenarios    map[string]string // per-provider sandbox fault injection
	ExpectedFencingToken int64             // optional stale-worker lease fencing guard
	CorrelationID        string
}

// RecurringChargeResult describes the verified outcome of one recurring charge execution.
type RecurringChargeResult struct {
	Payment           Payment
	ReusedExisting    bool
	RoutingDecisionID *uuid.UUID
	AttemptCount      int
	Outcome           string // SUCCEEDED | FAILED | PENDING | UNKNOWN
	FailureClass      provider.FailureClass
	AttemptOutcome    provider.AttemptOutcome
	FailureCode       string
	FailureReason     string
}

// ExecuteRecurringCharge orchestrates recurring payment collection using Paynest's
// existing payment records, Milestone 4 smart routing engine (with RequiresRecurring=true),
// circuit breakers, safe failover, ambiguous-outcome guard, and double-entry ledger.
func (s *Service) ExecuteRecurringCharge(ctx context.Context, req RecurringChargeInput) (RecurringChargeResult, error) {
	if req.SubscriptionID == uuid.Nil || req.BillingCycleID == uuid.Nil || req.InvoiceID == uuid.Nil {
		return RecurringChargeResult{}, fmt.Errorf("%w: billing cycle context is required", apperr.ErrConflict)
	}
	method := strings.ToLower(strings.TrimSpace(req.PaymentMethod))
	if method == MethodPaynestWallet {
		return s.executeRecurringWalletCharge(ctx, req)
	}
	return s.executeRecurringProviderCharge(ctx, req)
}

func (s *Service) executeRecurringWalletCharge(ctx context.Context, req RecurringChargeInput) (RecurringChargeResult, error) {
	if req.PayerWalletID == nil || *req.PayerWalletID == uuid.Nil || req.CustomerID == uuid.Nil {
		return RecurringChargeResult{}, fmt.Errorf("%w: authorized payer wallet_id is required", apperr.ErrConflict)
	}

	var out RecurringChargeResult
	var pRow walletdb.Payment
	var rejErr error

	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		cycleID := req.BillingCycleID
		if existing, err := q.GetPaymentByBillingCycleOpenOrSucceeded(ctx, &cycleID); err == nil {
			out = RecurringChargeResult{
				Payment:        toPayment(existing),
				ReusedExisting: true,
				Outcome:        recurringOutcomeFromPayment(existing),
				FailureCode:    existing.FailureCode,
				FailureReason:  existing.FailureReason,
			}
			return nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if req.ExpectedFencingToken > 0 {
			jobRow, jErr := q.LockBillingJobByCycleID(ctx, cycleID)
			if jErr != nil {
				return jErr
			}
			if jobRow.FencingToken != req.ExpectedFencingToken {
				return fmt.Errorf("%w: stale worker fencing token %d (current %d)", apperr.ErrConflict, req.ExpectedFencingToken, jobRow.FencingToken)
			}
		}

		custID := req.CustomerID
		payerW := *req.PayerWalletID
		subID := req.SubscriptionID
		invID := req.InvoiceID
		authID := req.AuthorizationID
		var err error
		pRow, err = q.CreateSubscriptionPayment(ctx, walletdb.CreateSubscriptionPaymentParams{
			MerchantID:             req.MerchantID,
			MerchantWalletID:       req.MerchantWalletID,
			CustomerID:             &custID,
			PayerWalletID:          &payerW,
			SubscriptionID:         &subID,
			BillingCycleID:         &cycleID,
			InvoiceID:              &invID,
			PaymentAuthorizationID: &authID,
			Amount:                 req.AmountMinor,
			Currency:               req.Currency,
			PaymentMethod:          MethodPaynestWallet,
			Provider:               "wallet",
			IdempotencyKey:         fmt.Sprintf("%s:att%d", req.IdempotencyKey, max(req.AttemptNumber, 1)),
			Status:                 string(StateCreated),
			Region:                 strings.ToUpper(strings.TrimSpace(req.Region)),
			TraceContext:           telemetry.Carry(ctx),
		})
		if err != nil {
			return err
		}
		_ = s.appendStateEvent(ctx, q, pRow.ID, "", string(StateCreated), "subscription_scheduler", req.BillingCycleID.String(), "recurring wallet debit created")
		pRow, err = q.UpdatePaymentProcessing(ctx, walletdb.UpdatePaymentProcessingParams{ID: pRow.ID})
		if err != nil {
			return err
		}
		_ = s.appendStateEvent(ctx, q, pRow.ID, string(StateCreated), string(StateProcessing), "subscription_scheduler", req.BillingCycleID.String(), "executing authorized wallet auto-debit")

		ledgerTx, wErr := s.wallet.WithTx(tx).SettleWalletCheckout(
			ctx, req.CustomerID, payerW, req.MerchantWalletID, pRow.ID, req.AmountMinor, req.Currency,
		)
		if wErr != nil {
			code, reason := classifyFailure(wErr)
			if code == "" {
				code = "wallet_charge_failed"
				reason = wErr.Error()
			}
			rejErr = wErr
			failed, fErr := s.failPaymentTx(ctx, tx, q, pRow, "", code, reason, "wallet_ledger", req.CustomerID.String())
			if fErr != nil {
				return fErr
			}
			out = RecurringChargeResult{
				Payment:       toPayment(failed),
				AttemptCount:  1,
				Outcome:       "FAILED",
				FailureClass:  provider.FailureCustomerDecline,
				FailureCode:   code,
				FailureReason: reason,
			}
			return nil
		}

		txID := ledgerTx.ID
		settled, sErr := q.SettlePaymentSucceeded(ctx, walletdb.SettlePaymentSucceededParams{
			InternalTransactionID: &txID,
			ID:                    pRow.ID,
		})
		if sErr != nil {
			return sErr
		}
		if s.subHook != nil {
			if hErr := s.subHook.OnSubscriptionPaymentSettled(ctx, tx, settled); hErr != nil {
				return hErr
			}
		}
		_ = s.appendStateEvent(ctx, q, settled.ID, string(StateProcessing), string(StateSucceeded), "wallet_ledger", txID.String(), "recurring wallet debit settled")
		_ = s.enqueuePaymentEvent(ctx, q, walletevents.PaymentSucceeded, settled)
		out = RecurringChargeResult{
			Payment:        toPayment(settled),
			AttemptCount:   1,
			Outcome:        "SUCCEEDED",
			AttemptOutcome: provider.OutcomeConfirmedSuccess,
		}
		return nil
	})
	if err != nil {
		return RecurringChargeResult{}, err
	}
	_ = rejErr
	return out, nil
}

func (s *Service) executeRecurringProviderCharge(ctx context.Context, req RecurringChargeInput) (RecurringChargeResult, error) {
	if s.router == nil {
		return RecurringChargeResult{}, provider.ErrProviderNotFound
	}
	cycleID := req.BillingCycleID
	if existing, err := s.q().GetPaymentByBillingCycleOpenOrSucceeded(ctx, &cycleID); err == nil {
		return RecurringChargeResult{
			Payment:        toPayment(existing),
			ReusedExisting: true,
			Outcome:        recurringOutcomeFromPayment(existing),
			FailureCode:    existing.FailureCode,
			FailureReason:  existing.FailureReason,
		}, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return RecurringChargeResult{}, err
	}

	paymentID := uuid.New()
	corrID := req.CorrelationID
	if corrID == "" {
		corrID = httpx.RequestIDFrom(ctx)
	}
	region := strings.ToUpper(strings.TrimSpace(req.Region))

	routeReq := routing.RoutingRequest{
		PaymentID:         paymentID,
		MerchantID:        req.MerchantID,
		Amount:            req.AmountMinor,
		Currency:          req.Currency,
		PaymentMethod:     strings.ToLower(strings.TrimSpace(req.PaymentMethod)),
		Region:            region,
		Environment:       s.router.Environment(),
		RequiresRecurring: true,
		IdempotencyKey:    fmt.Sprintf("%s:att%d", req.IdempotencyKey, max(req.AttemptNumber, 1)),
		CorrelationID:     corrID,
	}
	if strings.TrimSpace(req.ProviderHint) != "" {
		routeReq.AllowedProviders = []string{strings.ToLower(strings.TrimSpace(req.ProviderHint))}
	}

	decision, policyCfg, routeErr := s.router.SelectProviders(ctx, routeReq)
	if routeErr != nil {
		return RecurringChargeResult{}, routeErr
	}

	var pRow walletdb.Payment
	var reusedExisting bool
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		if existing, err := q.GetPaymentByBillingCycleOpenOrSucceeded(ctx, &cycleID); err == nil {
			reusedExisting = true
			pRow = existing
			return nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if req.ExpectedFencingToken > 0 {
			jobRow, jErr := q.LockBillingJobByCycleID(ctx, cycleID)
			if jErr != nil {
				return jErr
			}
			if jobRow.FencingToken != req.ExpectedFencingToken {
				return fmt.Errorf("%w: stale worker fencing token %d (current %d)", apperr.ErrConflict, req.ExpectedFencingToken, jobRow.FencingToken)
			}
		}

		custID := req.CustomerID
		subID := req.SubscriptionID
		invID := req.InvoiceID
		authID := req.AuthorizationID
		var err error
		pRow, err = q.CreateSubscriptionPayment(ctx, walletdb.CreateSubscriptionPaymentParams{
			MerchantID:             req.MerchantID,
			MerchantWalletID:       req.MerchantWalletID,
			CustomerID:             &custID,
			SubscriptionID:         &subID,
			BillingCycleID:         &cycleID,
			InvoiceID:              &invID,
			PaymentAuthorizationID: &authID,
			Amount:                 req.AmountMinor,
			Currency:               req.Currency,
			PaymentMethod:          routeReq.PaymentMethod,
			Provider:               decision.SelectedProvider,
			IdempotencyKey:         routeReq.IdempotencyKey,
			Status:                 string(StateCreated),
			Region:                 region,
			TraceContext:           telemetry.Carry(ctx),
		})
		if err != nil {
			return err
		}
		decision.PaymentID = pRow.ID
		savedDec, err := s.router.PersistDecisionTx(ctx, tx, decision)
		if err != nil {
			return err
		}
		decision = savedDec

		pRow, err = q.UpdatePaymentRoutingSelection(ctx, walletdb.UpdatePaymentRoutingSelectionParams{
			Provider:          decision.SelectedProvider,
			RoutingDecisionID: &decision.ID,
			AttemptDelta:      0,
			Region:            region,
			ID:                pRow.ID,
		})
		if err != nil {
			return err
		}
		if err := s.appendStateEvent(ctx, q, pRow.ID, "", string(StateCreated), "subscription_scheduler", req.BillingCycleID.String(), "recurring routed charge created"); err != nil {
			return err
		}
		pRow, err = q.UpdatePaymentProcessing(ctx, walletdb.UpdatePaymentProcessingParams{ID: pRow.ID})
		if err != nil {
			return err
		}
		if err := s.appendStateEvent(ctx, q, pRow.ID, string(StateCreated), string(StateProcessing), "routing_engine", decision.ID.String(), decision.SelectionReason); err != nil {
			return err
		}
		return s.enqueuePaymentEvent(ctx, q, walletevents.PaymentCreated, pRow)
	})
	if err != nil {
		return RecurringChargeResult{}, err
	}
	if reusedExisting {
		return RecurringChargeResult{
			Payment:        toPayment(pRow),
			ReusedExisting: true,
			Outcome:        recurringOutcomeFromPayment(pRow),
			FailureCode:    pRow.FailureCode,
			FailureReason:  pRow.FailureReason,
		}, nil
	}

	maxRounds := 1
	if policyCfg.EnableFailover && policyCfg.MaxFailoverAttempts > 1 {
		maxRounds = policyCfg.MaxFailoverAttempts
	}
	var excluded []string
	currentDecision := decision
	totalAttemptCounter := 0
	var final walletdb.Payment
	var finalClass provider.FailureClass
	var finalOutcome provider.AttemptOutcome

	for round := 0; round < maxRounds; round++ {
		candCode := currentDecision.SelectedProvider
		prov, ok := s.providers.Get(candCode)
		if !ok {
			return RecurringChargeResult{}, provider.ErrProviderNotFound
		}
		allowed, _ := s.router.Circuits().AllowRequest(ctx, candCode)
		caps, _ := s.registryCapabilitiesSafe(ctx, candCode)
		rpmOK := s.router.Metrics().ReserveRPM(candCode, caps.CapacityPerMinute)

		var attempts []provider.AttemptRecord
		var res provider.CheckoutResult
		var provErr error

		attemptIdem := fmt.Sprintf("%s:%s:r%d", pRow.ID.String(), candCode, round+1)
		acctRef := ""
		if acct, ok := s.providers.MerchantAccount(candCode, pRow.MerchantID); ok {
			acctRef = acct.ExternalAccountRef
		}
		fp := sha256Hex(fmt.Sprintf("%s|%s|%d|%s|%s|recurring", pRow.ID, candCode, pRow.Amount, pRow.Currency, pRow.PaymentMethod))
		scenario := ""
		if s.router.Environment() == provider.EnvironmentSandbox {
			scenario = req.Scenario
			if ps, hasPS := req.ProviderScenarios[candCode]; hasPS {
				scenario = ps
			}
		}

		if !allowed {
			provErr = &provider.ProviderError{
				Code:      "circuit_breaker_open",
				Message:   "provider circuit breaker prevented execution",
				Retryable: true,
				Class:     provider.FailureUnavailable,
				Outcome:   provider.OutcomePreSendFailure,
				Cause:     provider.ErrProviderUnavailable,
			}
			now := time.Now().UTC()
			attempts = append(attempts, provider.AttemptRecord{
				AttemptNumber: 1, Status: "failed", ErrorCode: "circuit_breaker_open",
				ErrorMessage: "blocked locally by circuit breaker prior to network send",
				FailureClass: provider.FailureUnavailable, Outcome: provider.OutcomePreSendFailure,
				StartedAt: now, CompletedAt: now,
			})
		} else if !rpmOK {
			provErr = &provider.ProviderError{
				Code:      "capacity_exceeded",
				Message:   "provider capacity threshold exceeded before dispatch",
				Retryable: true,
				Class:     provider.FailureRateLimited,
				Outcome:   provider.OutcomePreSendFailure,
				Cause:     provider.ErrProviderRateLimited,
			}
			now := time.Now().UTC()
			attempts = append(attempts, provider.AttemptRecord{
				AttemptNumber: 1, Status: "failed", ErrorCode: "capacity_exceeded",
				ErrorMessage: "blocked locally by capacity limit prior to network send",
				FailureClass: provider.FailureRateLimited, Outcome: provider.OutcomePreSendFailure,
				StartedAt: now, CompletedAt: now,
			})
		} else {
			execPolicy := s.policy
			if maxRounds > 1 && len(currentDecision.OrderedProviders) > 1 && execPolicy.MaxAttempts > 1 {
				execPolicy.MaxAttempts = 1
			}
			custID := req.CustomerID
			res, provErr = provider.ExecuteWithPolicy(
				ctx,
				execPolicy,
				func(rec provider.AttemptRecord) {
					attempts = append(attempts, rec)
					s.router.RecordOutcome(ctx, candCode, pRow.PaymentMethod, pRow.Currency, rec, nil)
				},
				func(out provider.CheckoutResult) (string, string) {
					st := "pending"
					if out.Status == provider.StatusSucceeded {
						st = "succeeded"
					} else if out.Status == provider.StatusFailed {
						st = "failed"
					}
					return out.ProviderReference, st
				},
				func(callCtx context.Context) (provider.CheckoutResult, error) {
					return prov.CreateCheckoutSession(callCtx, provider.CreateCheckoutRequest{
						PaymentID:          pRow.ID,
						MerchantID:         req.MerchantID,
						CustomerID:         &custID,
						MerchantAccountRef: acctRef,
						AuthorizationRef:   req.AuthorizationRef,
						Recurring:          true,
						Amount:             pRow.Amount,
						Currency:           pRow.Currency,
						PaymentMethod:      pRow.PaymentMethod,
						Region:             region,
						Description:        req.Description,
						Scenario:           scenario,
						Idempotency:        attemptIdem,
					})
				},
			)
		}

		var cls provider.FailureClass
		var outcome provider.AttemptOutcome
		if provErr != nil {
			cls, outcome, _ = provider.ClassifyError(provErr)
		} else if res.Status == provider.StatusFailed {
			cls = provider.FailureCustomerDecline
			outcome = provider.OutcomeConfirmedFailure
		} else if res.Status == provider.StatusSucceeded {
			outcome = provider.OutcomeConfirmedSuccess
		} else {
			outcome = provider.OutcomeAcceptedPending
		}

		var failoverNeeded bool
		var nextDecision routing.Decision
		var failErr error
		var savedLastAttemptID int64

		canTryNext := provErr != nil && outcome != provider.OutcomeUnknownTimeout &&
			provider.IsSafeToFailover(outcome, cls) && (round+1 < maxRounds)
		if canTryNext {
			excluded = append(excluded, candCode)
			failoverReq := routeReq
			failoverReq.PaymentID = pRow.ID
			failoverReq.ExcludeProviders = excluded
			nextDec, _, nextErr := s.router.SelectProviders(ctx, failoverReq)
			if nextErr == nil && nextDec.SelectedProvider != "" && nextDec.SelectedProvider != candCode {
				failoverNeeded = true
				nextDecision = nextDec
			} else {
				failErr = nextErr
			}
		}

		err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
			locked, err := q.LockPaymentByID(ctx, pRow.ID)
			if err != nil {
				return err
			}
			for _, a := range attempts {
				totalAttemptCounter++
				metaJSON, _ := json.Marshal(res.Metadata)
				if len(metaJSON) == 0 {
					metaJSON = []byte(`{}`)
				}
				var comp pgtype.Timestamptz
				if !a.CompletedAt.IsZero() {
					comp = pgtype.Timestamptz{Time: a.CompletedAt, Valid: true}
				}
				stTime := a.StartedAt
				if stTime.IsZero() {
					stTime = time.Now().UTC()
				}
				savedAtt, insErr := q.InsertRoutingProviderAttempt(ctx, walletdb.InsertRoutingProviderAttemptParams{
					PaymentID:           pRow.ID,
					RoutingDecisionID:   &currentDecision.ID,
					ProviderAccountID:   currentDecision.SelectedAccountID,
					Provider:            candCode,
					Operation:           "create_recurring_payment",
					AttemptNumber:       int32(totalAttemptCounter),
					RequestReference:    pRow.ID.String(),
					ResponseReference:   a.ResponseReference,
					Status:              a.Status,
					ErrorCode:           a.ErrorCode,
					ErrorMessage:        provider.RedactSensitive(a.ErrorMessage),
					ErrorClassification: string(a.FailureClass),
					IdempotencyKey:      attemptIdem,
					RequestFingerprint:  fp,
					ResponseMetadata:    metaJSON,
					LatencyMs:           int32(a.LatencyMs),
					StartedAt:           stTime,
					CompletedAt:         comp,
				})
				if insErr != nil {
					return insErr
				}
				savedLastAttemptID = savedAtt.ID
			}

			if PaymentState(locked.Status).Final() {
				final = locked
				failoverNeeded = false
				return nil
			}
			if failoverNeeded {
				nextDecision.PaymentID = pRow.ID
				nextDecision.FailoverFromAttempt = &savedLastAttemptID
				savedFailoverDec, decErr := s.router.PersistDecisionTx(ctx, tx, nextDecision)
				if decErr != nil {
					return decErr
				}
				nextDecision = savedFailoverDec
				pRow, err = q.UpdatePaymentRoutingSelection(ctx, walletdb.UpdatePaymentRoutingSelectionParams{
					Provider:          nextDecision.SelectedProvider,
					RoutingDecisionID: &nextDecision.ID,
					AttemptDelta:      int32(len(attempts)),
					ID:                locked.ID,
				})
				if err != nil {
					return err
				}
				return s.appendStateEvent(ctx, q, locked.ID, locked.Status, locked.Status, "routing_engine", candCode,
					fmt.Sprintf("safe recurring failover from %s (%s) to %s", candCode, cls, nextDecision.SelectedProvider))
			}

			locked, err = q.UpdatePaymentRoutingSelection(ctx, walletdb.UpdatePaymentRoutingSelectionParams{
				Provider:          candCode,
				RoutingDecisionID: &currentDecision.ID,
				AttemptDelta:      int32(len(attempts)),
				ID:                locked.ID,
			})
			if err != nil {
				return err
			}

			if provErr != nil {
				if outcome == provider.OutcomeUnknownTimeout {
					safeReason := provider.RedactSensitive(provErr.Error())
					if _, uErr := tx.Exec(ctx, `
						UPDATE payments
						SET failure_code = 'ambiguous_outcome',
						    failure_reason = $2,
						    updated_at = now()
						WHERE id = $1`, locked.ID, safeReason); uErr != nil {
						return uErr
					}
					locked.FailureCode = "ambiguous_outcome"
					locked.FailureReason = safeReason
					final = locked
					return s.appendStateEvent(ctx, q, locked.ID, locked.Status, locked.Status, "provider:"+candCode, attemptIdem,
						"ambiguous recurring provider timeout: failover and retry blocked pending reconciliation")
				}
				code, msg := classifyProviderFailure(provErr)
				msg = provider.RedactSensitive(msg)
				if failErr != nil {
					msg = fmt.Sprintf("%s (%v)", msg, failErr)
				}
				final, err = s.failPaymentTx(ctx, tx, q, locked, "", code, msg, "provider:"+candCode, "recurring provider invocation failed")
				return err
			}

			switch res.Status {
			case provider.StatusSucceeded:
				final, err = s.settleProviderPaymentTx(ctx, tx, q, locked, res.ProviderReference, "provider:"+candCode, "recurring provider confirmation")
				return err
			case provider.StatusFailed:
				final, err = s.failPaymentTx(ctx, tx, q, locked, res.ProviderReference, res.FailureCode, res.FailureReason, "provider:"+candCode, "recurring provider declined")
				return err
			default:
				final, err = q.UpdatePaymentPending(ctx, walletdb.UpdatePaymentPendingParams{
					ID:                locked.ID,
					ProviderReference: res.ProviderReference,
					ProviderActionUrl: res.ActionURL,
				})
				if err != nil {
					return err
				}
				return s.appendStateEvent(ctx, q, final.ID, locked.Status, string(StatePending), "provider:"+candCode, res.ProviderReference, "recurring payment pending confirmation")
			}
		})
		if err != nil {
			return RecurringChargeResult{}, err
		}
		finalClass = cls
		finalOutcome = outcome

		if failoverNeeded {
			s.router.Metrics().ObserveFailover(candCode, nextDecision.SelectedProvider, cls)
			currentDecision = nextDecision
			continue
		}
		break
	}

	out := recurringOutcomeFromPayment(final)
	if finalOutcome == provider.OutcomeUnknownTimeout {
		out = "UNKNOWN"
	}
	return RecurringChargeResult{
		Payment:           toPayment(final),
		RoutingDecisionID: final.RoutingDecisionID,
		AttemptCount:      totalAttemptCounter,
		Outcome:           out,
		FailureClass:      finalClass,
		AttemptOutcome:    finalOutcome,
		FailureCode:       final.FailureCode,
		FailureReason:     final.FailureReason,
	}, nil
}

func recurringOutcomeFromPayment(p walletdb.Payment) string {
	switch p.Status {
	case string(StateSucceeded):
		return "SUCCEEDED"
	case string(StateFailed), string(StateExpired), string(StateCancelled):
		return "FAILED"
	case string(StateProcessing):
		if p.FailureCode == "ambiguous_outcome" {
			return "UNKNOWN"
		}
		return "PENDING"
	default:
		return "PENDING"
	}
}
