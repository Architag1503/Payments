package checkout

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/approval"
	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/platform/audit"
	"github.com/fiston-user/payments/internal/platform/httpx"
	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/wallet"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// RefundPaymentInput triggers a full or partial refund for a settled checkout payment.
type RefundPaymentInput struct {
	Amount   int64  `json:"amount"`
	Reason   string `json:"reason,omitempty"`
	Scenario string `json:"scenario,omitempty"`
}

// PaymentRefund represents an executed or in-flight refund against a checkout payment.
type PaymentRefund struct {
	ID                  uuid.UUID  `json:"id"`
	PaymentID           uuid.UUID  `json:"payment_id"`
	MerchantID          uuid.UUID  `json:"merchant_id"`
	Amount              int64      `json:"amount"`
	Currency            string     `json:"currency"`
	DestinationType     string     `json:"destination_type"`
	DestinationWalletID *uuid.UUID `json:"destination_wallet_id,omitempty"`
	ProviderCode        string     `json:"provider_code"`
	ProviderRefundRef   string     `json:"provider_refund_ref,omitempty"`
	Status              string     `json:"status"`
	ReserveTxID         *uuid.UUID `json:"reserve_tx_id,omitempty"`
	SettleTxID          *uuid.UUID `json:"settle_tx_id,omitempty"`
	ApprovalRequestID   *uuid.UUID `json:"approval_request_id,omitempty"`
	Reason              string     `json:"reason,omitempty"`
	ActorID             string     `json:"actor_id"`
	FailureCode         string     `json:"failure_code,omitempty"`
	FailureReason       string     `json:"failure_reason,omitempty"`
	CompletedAt         *time.Time `json:"completed_at,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

// PaymentRefundResult returns the payment refund state and whether it replayed idempotently.
type PaymentRefundResult struct {
	Refund   PaymentRefund `json:"refund"`
	Payment  Payment       `json:"payment"`
	Replayed bool          `json:"replayed"`
}

// SetApprovalService wires maker-checker policy evaluation and registers OpPaymentRefund adapters.
func (s *Service) SetApprovalService(a *approval.Service) {
	s.approvals = a
	if a == nil {
		return
	}
	a.RegisterVerifier(approval.OpPaymentRefund, func(ctx context.Context, snap approval.ApprovalSnapshot) error {
		p, err := s.q().GetPaymentByID(ctx, snap.TargetID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrPaymentNotFound
			}
			return err
		}
		if p.MerchantID != snap.MerchantID || p.Currency != snap.Currency || snap.AmountMinor > p.Amount {
			return approval.ErrDigestMismatch
		}
		return nil
	})
	a.RegisterAdapter(approval.OpPaymentRefund, func(ctx context.Context, req approval.ExecutionRequest) (approval.ExecutionResult, error) {
		var params struct {
			Amount   int64  `json:"amount"`
			Reason   string `json:"reason"`
			Scenario string `json:"scenario"`
		}
		_ = json.Unmarshal(req.CanonicalParams, &params)
		if params.Amount <= 0 {
			params.Amount = req.AmountMinor
		}
		res, err := s.RefundPayment(ctx, req.MerchantID, true, req.TargetID, req.IdempotencyKey, RefundPaymentInput{
			Amount:   params.Amount,
			Reason:   params.Reason,
			Scenario: params.Scenario,
		})
		if err != nil {
			// Eligibility/balance errors are terminal to execution rather than infinitely retried.
			var v *apperr.ValidationError
			var r *apperr.RuleError
			if errors.Is(err, ErrPaymentNotFound) || errors.Is(err, wallet.ErrInsufficientFunds) || errors.As(err, &v) || errors.As(err, &r) {
				return approval.ExecutionResult{
					TerminalFailure: true,
					FailureCode:     "refund_ineligible",
					FailureReason:   err.Error(),
				}, nil
			}
			return approval.ExecutionResult{}, err
		}
		if res.Refund.Status == "FAILED" {
			return approval.ExecutionResult{
				TerminalFailure: true,
				FailureCode:     res.Refund.FailureCode,
				FailureReason:   res.Refund.FailureReason,
			}, nil
		}
		if res.Refund.Status == "UNKNOWN" {
			return approval.ExecutionResult{
				RequiresReview: true,
				ResultRef:      res.Refund.ID.String(),
				FailureCode:    "provider_timeout",
				FailureReason:  res.Refund.FailureReason,
			}, nil
		}
		return approval.ExecutionResult{
			ResultRef:  res.Refund.ID.String(),
			LedgerTxID: res.Refund.SettleTxID,
		}, nil
	})
}

// RefundPayment validates, checks approval policies (if configured), posts balanced ledger entries,
// and executes a full or partial refund for a succeeded standalone checkout payment.
func (s *Service) RefundPayment(
	ctx context.Context,
	callerID uuid.UUID,
	isAdmin bool,
	paymentID uuid.UUID,
	idempotencyKey string,
	req RefundPaymentInput,
) (PaymentRefundResult, error) {
	if strings.TrimSpace(idempotencyKey) == "" || len(idempotencyKey) > 255 {
		return PaymentRefundResult{}, idempotency.ErrKeyRequired
	}
	if req.Amount <= 0 {
		var v apperr.ValidationError
		v.Add("amount", "must be greater than zero")
		return PaymentRefundResult{}, v.Err()
	}

	var (
		out       PaymentRefundResult
		gated     *approval.ApprovalRequiredError
		needPSP   bool
		refundRow walletdb.PaymentRefund
		payRow    walletdb.Payment
	)

	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		p, err := q.LockPaymentByID(ctx, paymentID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrPaymentNotFound
		}
		if err != nil {
			return err
		}
		if !isAdmin && p.MerchantID != callerID {
			return ErrPaymentNotFound
		}
		if p.EscrowID != nil {
			return apperr.NewRule("escrow_payment_use_escrow_refund", "escrow-funded payments must be refunded via POST /v1/escrows/{id}/refund")
		}

		if existing, err := q.GetPaymentRefundByKey(ctx, walletdb.GetPaymentRefundByKeyParams{
			PaymentID:      p.ID,
			IdempotencyKey: idempotencyKey,
		}); err == nil {
			if existing.Amount != req.Amount {
				return idempotency.ErrKeyReused
			}
			out = PaymentRefundResult{
				Refund:   toPaymentRefund(existing),
				Payment:  toPayment(p),
				Replayed: true,
			}
			return nil
		}

		if p.Status != string(StateSucceeded) {
			return apperr.NewRule("payment_not_refundable", "only SUCCEEDED payments can be refunded")
		}
		already, err := q.SumActiveOrSettledPaymentRefunds(ctx, p.ID)
		if err != nil {
			return err
		}
		remaining := p.Amount - already
		if req.Amount > remaining {
			return apperr.NewRule("refund_exceeds_remaining", "refund amount exceeds remaining refundable payment balance")
		}

		// Evaluate configurable maker-checker approval policy BEFORE reserving/moving any funds.
		if s.approvals != nil && !approval.IsApprovalBypassed(ctx) {
			ar, gErr := s.approvals.CheckOrGateTx(ctx, tx, q, approval.CheckGateInput{
				MerchantID:      p.MerchantID,
				ActorID:         callerID,
				OperationType:   approval.OpPaymentRefund,
				TargetType:      "payment",
				TargetID:        p.ID,
				AmountMinor:     req.Amount,
				Currency:        p.Currency,
				RecipientRef:    actorStr(p.CustomerID),
				RecipientUserID: p.CustomerID,
				CanonicalParams: map[string]any{
					"payment_id": p.ID.String(),
					"amount":     req.Amount,
					"currency":   p.Currency,
					"reason":     strings.TrimSpace(req.Reason),
					"scenario":   strings.TrimSpace(req.Scenario),
				},
				IdempotencyKey: idempotencyKey,
				Reason:         strings.TrimSpace(req.Reason),
			})
			if gErr != nil {
				return gErr
			}
			if ar != nil {
				gated = ar
				return nil
			}
		}

		now := time.Now().UTC()
		if p.Provider == "wallet" && p.PayerWalletID != nil && *p.PayerWalletID != uuid.Nil {
			rfID := uuid.New()
			posted, err := s.wallet.WithTx(tx).PostPaymentWalletRefund(ctx, p.ID, rfID, p.MerchantWalletID, *p.PayerWalletID, req.Amount, p.Currency)
			if err != nil {
				return err
			}
			txID := posted.ID
			row, err := q.CreatePaymentRefund(ctx, walletdb.CreatePaymentRefundParams{
				PaymentID:           p.ID,
				MerchantID:          p.MerchantID,
				Amount:              req.Amount,
				Currency:            p.Currency,
				DestinationType:     "wallet",
				DestinationWalletID: p.PayerWalletID,
				ProviderCode:        "wallet",
				Status:              "SUCCEEDED",
				ReserveTxID:         &txID,
				SettleTxID:          &txID,
				IdempotencyKey:      idempotencyKey,
				Reason:              strings.TrimSpace(req.Reason),
				ActorID:             callerID.String(),
				CompletedAt:         pgtype.Timestamptz{Time: now, Valid: true},
			})
			if err != nil {
				return err
			}
			if err := wallet.EnqueueOutbox(ctx, q, walletevents.PaymentRefunded, row.ID, walletevents.PaymentRefundEvent{
				RefundID:        row.ID,
				PaymentID:       p.ID,
				MerchantID:      p.MerchantID,
				CustomerID:      p.CustomerID,
				DestinationType: "wallet",
				Amount:          req.Amount,
				Currency:        p.Currency,
				ProviderCode:    "wallet",
				Status:          "SUCCEEDED",
				Reason:          row.Reason,
			}); err != nil {
				return err
			}
			_ = audit.Record(ctx, tx, audit.Event{
				Actor:   callerID.String(),
				Action:  "payment.refunded",
				Target:  p.ID.String(),
				Details: map[string]any{"refund_id": row.ID, "amount": req.Amount, "currency": p.Currency},
			})
			out = PaymentRefundResult{Refund: toPaymentRefund(row), Payment: toPayment(p)}
			return nil
		}

		// External provider refund: verify capability & reserve refund_liability inside Tx1.
		caps, cErr := s.providers.CapabilitiesFor(ctx, p.Provider)
		if cErr != nil {
			return cErr
		}
		if !caps.SupportsRefunds || (req.Amount < p.Amount && !caps.SupportsPartialRefunds) {
			return apperr.NewRule("refund_unsupported", "payment provider does not support the requested refund")
		}
		rfID := uuid.New()
		resTx, err := s.wallet.WithTx(tx).ReservePaymentProviderRefund(ctx, p.ID, rfID, p.MerchantWalletID, req.Amount, p.Currency)
		if err != nil {
			return err
		}
		resTxID := resTx.ID
		row, err := q.CreatePaymentRefund(ctx, walletdb.CreatePaymentRefundParams{
			PaymentID:       p.ID,
			MerchantID:      p.MerchantID,
			Amount:          req.Amount,
			Currency:        p.Currency,
			DestinationType: "provider",
			ProviderCode:    p.Provider,
			Status:          "PENDING",
			ReserveTxID:     &resTxID,
			IdempotencyKey:  idempotencyKey,
			Reason:          strings.TrimSpace(req.Reason),
			ActorID:         callerID.String(),
		})
		if err != nil {
			return err
		}
		needPSP = true
		refundRow = row
		payRow = p
		out = PaymentRefundResult{Refund: toPaymentRefund(row), Payment: toPayment(p)}
		return nil
	})
	if err != nil {
		return PaymentRefundResult{}, err
	}
	if gated != nil {
		return PaymentRefundResult{}, gated
	}
	if !needPSP {
		return out, nil
	}

	// Step 2 (outside DB tx): invoke external provider refund API.
	prov, ok := s.providers.Get(payRow.Provider)
	if !ok {
		return out, nil
	}
	res, provErr := prov.RefundPayment(ctx, provider.RefundRequest{
		PaymentID:         payRow.ID,
		ProviderReference: payRow.ProviderReference,
		Amount:            refundRow.Amount,
		Currency:          refundRow.Currency,
		Partial:           refundRow.Amount < payRow.Amount,
		Reason:            refundRow.Reason,
		Idempotency:       "pay-refund:" + refundRow.ID.String(),
		Scenario:          req.Scenario,
	})

	// Step 3: Commit settlement or compensating reversal in Tx2.
	if err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		now := time.Now().UTC()
		if provErr != nil {
			_, outcome, _ := provider.ClassifyError(provErr)
			if outcome == provider.OutcomeUnknownTimeout {
				upd, err := q.UpdatePaymentRefundStatus(ctx, walletdb.UpdatePaymentRefundStatusParams{
					Status:        "UNKNOWN",
					FailureCode:   "ambiguous_refund_timeout",
					FailureReason: provider.RedactSensitive(provErr.Error()),
					ID:            refundRow.ID,
				})
				if err == nil {
					out.Refund = toPaymentRefund(upd)
				}
				return err
			}
			// Compensate refund_liability back to merchant wallet cleanly.
			compTx, err := s.wallet.WithTx(tx).CompensatePaymentProviderRefund(ctx, payRow.ID, refundRow.ID, payRow.MerchantWalletID, refundRow.Amount, refundRow.Currency)
			if err != nil {
				return err
			}
			txID := compTx.ID
			upd, err := q.UpdatePaymentRefundStatus(ctx, walletdb.UpdatePaymentRefundStatusParams{
				Status:        "FAILED",
				SettleTxID:    &txID,
				FailureCode:   "provider_refund_failed",
				FailureReason: provider.RedactSensitive(provErr.Error()),
				CompletedAt:   pgtype.Timestamptz{Time: now, Valid: true},
				ID:            refundRow.ID,
			})
			if err == nil {
				out.Refund = toPaymentRefund(upd)
			}
			return err
		}

		settleTx, err := s.wallet.WithTx(tx).SettlePaymentProviderRefund(ctx, payRow.ID, refundRow.ID, payRow.Provider, refundRow.Amount, refundRow.Currency)
		if err != nil {
			return err
		}
		txID := settleTx.ID
		upd, err := q.UpdatePaymentRefundStatus(ctx, walletdb.UpdatePaymentRefundStatusParams{
			Status:            "SUCCEEDED",
			ProviderRefundRef: res.RefundReference,
			SettleTxID:        &txID,
			CompletedAt:       pgtype.Timestamptz{Time: now, Valid: true},
			ID:                refundRow.ID,
		})
		if err != nil {
			return err
		}
		if err == nil {
			out.Refund = toPaymentRefund(upd)
		}
		if err := wallet.EnqueueOutbox(ctx, q, walletevents.PaymentRefunded, refundRow.ID, walletevents.PaymentRefundEvent{
			RefundID:          refundRow.ID,
			PaymentID:         payRow.ID,
			MerchantID:        payRow.MerchantID,
			CustomerID:        payRow.CustomerID,
			DestinationType:   "provider",
			Amount:            refundRow.Amount,
			Currency:          refundRow.Currency,
			ProviderCode:      payRow.Provider,
			ProviderRefundRef: res.RefundReference,
			Status:            "SUCCEEDED",
			Reason:            refundRow.Reason,
		}); err != nil {
			return err
		}
		_ = audit.Record(ctx, tx, audit.Event{
			Actor:   callerID.String(),
			Action:  "payment.refunded",
			Target:  payRow.ID.String(),
			Details: map[string]any{"refund_id": refundRow.ID, "provider_ref": res.RefundReference, "amount": refundRow.Amount},
		})
		return err
	}); err != nil {
		return out, err
	}
	return out, nil
}

// ListPaymentRefunds lists refunds for paymentID scoped to merchant ownership.
func (s *Service) ListPaymentRefunds(ctx context.Context, callerID uuid.UUID, paymentID uuid.UUID) ([]PaymentRefund, error) {
	p, err := s.q().GetPaymentByID(ctx, paymentID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && p.MerchantID != callerID) {
		return nil, ErrPaymentNotFound
	}
	if err != nil {
		return nil, err
	}
	rows, err := s.q().ListPaymentRefundsByPayment(ctx, paymentID)
	if err != nil {
		return nil, err
	}
	out := make([]PaymentRefund, len(rows))
	for i, r := range rows {
		out[i] = toPaymentRefund(r)
	}
	return out, nil
}

func (h *Handler) refundPayment(w http.ResponseWriter, r *http.Request) error {
	key := strings.TrimSpace(r.Header.Get(idempotency.KeyHeader))
	if key == "" || len(key) > 255 {
		return idempotency.ErrKeyRequired
	}
	id, err := parseUUIDParam(r, "id", ErrPaymentNotFound)
	if err != nil {
		return err
	}
	var req RefundPaymentInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	res, err := h.svc.RefundPayment(r.Context(), callerUserID(r), false, id, key, req)
	if err != nil {
		if ar, ok := approval.IsApprovalRequired(err); ok {
			return approval.WriteApprovalRequired(w, r, ar)
		}
		return err
	}
	if res.Replayed {
		w.Header().Set(idempotency.ReplayedHeader, "true")
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) listPaymentRefunds(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUIDParam(r, "id", ErrPaymentNotFound)
	if err != nil {
		return err
	}
	items, err := h.svc.ListPaymentRefunds(r.Context(), callerUserID(r), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"payment_id": id, "refunds": items})
	return nil
}

func toPaymentRefund(r walletdb.PaymentRefund) PaymentRefund {
	var comp *time.Time
	if r.CompletedAt.Valid {
		t := r.CompletedAt.Time.UTC()
		comp = &t
	}
	return PaymentRefund{
		ID:                  r.ID,
		PaymentID:           r.PaymentID,
		MerchantID:          r.MerchantID,
		Amount:              r.Amount,
		Currency:            r.Currency,
		DestinationType:     r.DestinationType,
		DestinationWalletID: r.DestinationWalletID,
		ProviderCode:        r.ProviderCode,
		ProviderRefundRef:   r.ProviderRefundRef,
		Status:              r.Status,
		ReserveTxID:         r.ReserveTxID,
		SettleTxID:          r.SettleTxID,
		ApprovalRequestID:   r.ApprovalRequestID,
		Reason:              r.Reason,
		ActorID:             r.ActorID,
		FailureCode:         r.FailureCode,
		FailureReason:       r.FailureReason,
		CompletedAt:         comp,
		CreatedAt:           r.CreatedAt.UTC(),
		UpdatedAt:           r.UpdatedAt.UTC(),
	}
}
