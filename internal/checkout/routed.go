package checkout

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/platform/httpx"
	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/fiston-user/payments/internal/platform/telemetry"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/routing"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func (s *Service) executeRoutedProviderPayment(
	ctx context.Context,
	customerID *uuid.UUID,
	sessionID uuid.UUID,
	idempotencyKey string,
	req PaySessionInput,
) (Payment, bool, error) {
	if idempotencyKey != "" {
		existing, err := s.lookupPaymentBySessionAndKey(ctx, sessionID, idempotencyKey)
		if err == nil {
			if existing.PaymentMethod != req.PaymentMethod {
				return Payment{}, false, idempotency.ErrKeyReused
			}
			return existing, true, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return Payment{}, false, err
		}
	}

	// Pre-read session metadata cleanly so initial routing evaluation executes without holding row locks.
	sessSnap, err := s.q().GetCheckoutSessionByID(ctx, sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Payment{}, false, ErrSessionNotFound
	}
	if err != nil {
		return Payment{}, false, err
	}
	paymentID := uuid.New()
	corrID := httpx.RequestIDFrom(ctx)
	region := strings.ToUpper(strings.TrimSpace(req.Region))

	routeReq := routing.RoutingRequest{
		PaymentID:          paymentID,
		MerchantID:         sessSnap.MerchantID,
		Amount:             sessSnap.Amount,
		Currency:           sessSnap.Currency,
		PaymentMethod:      req.PaymentMethod,
		Region:             region,
		Environment:        s.router.Environment(),
		RiskClassification: strings.ToLower(strings.TrimSpace(req.RiskClassification)),
		IdempotencyKey:     idempotencyKey,
		CorrelationID:      corrID,
	}

	// Stage 1-9: Evaluate smart routing policy, capabilities, circuits, and strategy.
	decision, policyCfg, routeErr := s.router.SelectProviders(ctx, routeReq)
	if routeErr != nil {
		return Payment{}, false, routeErr
	}

	// Step 1 Tx: Lock checkout session & link, persist initial payment (CREATED -> PROCESSING)
	// alongside immutable initial routing_decision record before any outbound provider call.
	var pRow walletdb.Payment
	var linkRow walletdb.PaymentLink
	err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		sess, link, err := s.lockCheckoutTargets(ctx, q, sessionID, req.PaymentMethod)
		if err != nil {
			return err
		}
		linkRow = link

		if _, err := q.MarkCheckoutSessionProcessing(ctx, walletdb.MarkCheckoutSessionProcessingParams{
			ID:             sess.ID,
			CustomerID:     derefUUID(customerID),
			CustomerEmail:  strings.TrimSpace(req.CustomerEmail),
			CustomerName:   strings.TrimSpace(req.CustomerName),
			SelectedMethod: req.PaymentMethod,
		}); err != nil {
			return ErrSessionInactive
		}

		pRow, err = q.CreatePayment(ctx, walletdb.CreatePaymentParams{
			PaymentLinkID:     &link.ID,
			CheckoutSessionID: &sess.ID,
			MerchantID:        link.MerchantID,
			MerchantWalletID:  link.MerchantWalletID,
			CustomerID:        customerID,
			Amount:            sess.Amount,
			Currency:          sess.Currency,
			PaymentMethod:     req.PaymentMethod,
			Provider:          decision.SelectedProvider,
			IdempotencyKey:    idempotencyKey,
			Status:            string(StateCreated),
			TraceContext:      telemetry.Carry(ctx),
		})
		if err != nil {
			return err
		}
		// Ensure RoutingDecision links to actual committed DB payment.ID cleanly.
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

		if err := s.appendStateEvent(ctx, q, pRow.ID, "", string(StateCreated), "customer", actorStr(customerID), "routed checkout payment created"); err != nil {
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
		if errors.Is(err, ErrCheckoutConflict) && idempotencyKey != "" {
			if existing, lookErr := s.lookupPaymentBySessionAndKey(ctx, sessionID, idempotencyKey); lookErr == nil {
				if existing.PaymentMethod != req.PaymentMethod {
					return Payment{}, false, idempotency.ErrKeyReused
				}
				return existing, true, nil
			}
		}
		return Payment{}, false, err
	}

	// Step 2: Execute routed provider(s) outside DB locks with circuit protection and safe failover.
	maxRounds := 1
	if policyCfg.EnableFailover && policyCfg.MaxFailoverAttempts > 1 {
		maxRounds = policyCfg.MaxFailoverAttempts
	}
	var excluded []string
	currentDecision := decision
	totalAttemptCounter := 0
	var final walletdb.Payment
	startAll := time.Now()

	for round := 0; round < maxRounds; round++ {
		candCode := currentDecision.SelectedProvider
		prov, ok := s.providers.Get(candCode)
		if !ok {
			return Payment{}, false, provider.ErrProviderNotFound
		}

		// Re-check atomic circuit breaker permit (protects HALF_OPEN concurrency budget across replicas).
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
		fp := sha256Hex(fmt.Sprintf("%s|%s|%d|%s|%s", pRow.ID, candCode, pRow.Amount, pRow.Currency, pRow.PaymentMethod))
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
				AttemptNumber: 1,
				Status:        "failed",
				ErrorCode:     "circuit_breaker_open",
				ErrorMessage:  "blocked locally by circuit breaker prior to network send",
				FailureClass:  provider.FailureUnavailable,
				Outcome:       provider.OutcomePreSendFailure,
				StartedAt:     now,
				CompletedAt:   now,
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
				AttemptNumber: 1,
				Status:        "failed",
				ErrorCode:     "capacity_exceeded",
				ErrorMessage:  "blocked locally by capacity limit prior to network send",
				FailureClass:  provider.FailureRateLimited,
				Outcome:       provider.OutcomePreSendFailure,
				StartedAt:     now,
				CompletedAt:   now,
			})
		} else {
			execPolicy := s.policy
			if maxRounds > 1 && len(currentDecision.OrderedProviders) > 1 && execPolicy.MaxAttempts > 1 {
				// Avoid compounding retries on the same provider when safe cross-provider failover candidates exist.
				execPolicy.MaxAttempts = 1
			}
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
						SessionID:          sessionID,
						PaymentLinkID:      linkRow.ID,
						MerchantID:         linkRow.MerchantID,
						MerchantAccountRef: acctRef,
						Amount:             pRow.Amount,
						Currency:           pRow.Currency,
						PaymentMethod:      pRow.PaymentMethod,
						Region:             region,
						Description:        linkRow.Description,
						Scenario:           scenario,
						Idempotency:        attemptIdem,
					})
				},
			)
		}

		// Persist all attempt records and decide settlement, ambiguous hold, or safe failover.
		var failoverNeeded bool
		var nextDecision routing.Decision
		var failErr error

		var cls provider.FailureClass
		var outcome provider.AttemptOutcome
		if provErr != nil {
			cls, outcome, _ = provider.ClassifyError(provErr)
		} else if res.Status == provider.StatusFailed {
			cls = provider.FailureCustomerDecline
			outcome = provider.OutcomeConfirmedFailure
		}

		// Persist attempts & inspect whether safe failover should switch to next eligible provider.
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
					Operation:           "create_checkout_session",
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
					fmt.Sprintf("safe failover from %s (%s) to %s", candCode, cls, nextDecision.SelectedProvider))
			}

			// Keep attempt count updated on final round.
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
					// NON-NEGOTIABLE: never blindly failover on ambiguous timeout; stay PROCESSING for verification.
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
						"ambiguous provider timeout: failover blocked; awaiting upstream verification or webhook")
				}
				code, msg := classifyProviderFailure(provErr)
				msg = provider.RedactSensitive(msg)
				if failErr != nil {
					msg = fmt.Sprintf("%s (%v)", msg, failErr)
				}
				final, err = s.failPaymentTx(ctx, tx, q, locked, "", code, msg, "provider:"+candCode, "provider invocation failed")
				return err
			}

			switch res.Status {
			case provider.StatusSucceeded:
				final, err = s.settleProviderPaymentTx(ctx, tx, q, locked, res.ProviderReference, "provider:"+candCode, "provider synchronous confirmation")
				return err
			case provider.StatusFailed:
				final, err = s.failPaymentTx(ctx, tx, q, locked, res.ProviderReference, res.FailureCode, res.FailureReason, "provider:"+candCode, "provider declined payment")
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
				return s.appendStateEvent(ctx, q, final.ID, locked.Status, string(StatePending), "provider:"+candCode, res.ProviderReference, "awaiting customer authorization or webhook")
			}
		})
		if err != nil {
			return Payment{}, false, err
		}

		if failoverNeeded {
			s.router.Metrics().ObserveFailover(candCode, nextDecision.SelectedProvider, cls)
			currentDecision = nextDecision
			continue
		}
		break
	}

	metricPaymentDuration.WithLabelValues(final.PaymentMethod, final.Status).Observe(time.Since(startAll).Seconds())
	metricPaymentsTotal.WithLabelValues(final.PaymentMethod, final.Provider, final.Currency, final.Status).Inc()
	return toPayment(final), false, nil
}

func (s *Service) registryCapabilitiesSafe(ctx context.Context, code string) (provider.ProviderCapabilities, error) {
	if s.providers == nil {
		return provider.ProviderCapabilities{}, provider.ErrProviderNotFound
	}
	return s.providers.CapabilitiesFor(ctx, code)
}

func sha256Hex(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}
