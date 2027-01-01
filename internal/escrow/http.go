package escrow

import (
	"net/http"
	"strings"

	"github.com/fiston-user/payments/internal/approval"
	"github.com/fiston-user/payments/internal/checkout"
	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/fiston-user/payments/internal/platform/httpx"
	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/google/uuid"
)

// Handler exposes Milestone 6 Escrow, Split Payment, Beneficiary, Payout, and Ops REST APIs
// behind authenticated gateway verification, tenant isolation, RBAC, and idempotency checks.
type Handler struct {
	svc *Service
}

// NewHandler creates an HTTP handler for the escrow and split-payment service.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// RegisterAuthenticated attaches all /v1 escrow, split-config, beneficiary, payout, and admin endpoints.
func (h *Handler) RegisterAuthenticated(mux *http.ServeMux) {
	requireOps := authn.RequireAnyRole("admin", "reviewer")

	// Escrow arrangements & lifecycle
	mux.Handle("POST /v1/escrows", httpx.HandlerFunc(h.createEscrow))
	mux.Handle("GET /v1/escrows", httpx.HandlerFunc(h.listEscrows))
	mux.Handle("GET /v1/escrows/{id}", httpx.HandlerFunc(h.getEscrow))
	mux.Handle("POST /v1/escrows/{id}/pay", httpx.HandlerFunc(h.payEscrow))
	mux.Handle("POST /v1/escrows/{id}/capture", httpx.HandlerFunc(h.captureEscrow))
	mux.Handle("POST /v1/escrows/{id}/confirm-funding", httpx.HandlerFunc(h.confirmFunding))
	mux.Handle("POST /v1/escrows/{id}/hold", httpx.HandlerFunc(h.holdEscrow))
	mux.Handle("POST /v1/escrows/{id}/release", httpx.HandlerFunc(h.releaseEscrow))
	mux.Handle("POST /v1/escrows/{id}/refund", httpx.HandlerFunc(h.refundEscrow))
	mux.Handle("POST /v1/escrows/{id}/cancel", httpx.HandlerFunc(h.cancelEscrow))
	mux.Handle("POST /v1/escrows/{id}/dispute", httpx.HandlerFunc(h.openDispute))
	mux.Handle("POST /v1/escrows/{id}/resolve-dispute", requireOps(httpx.HandlerFunc(h.resolveDispute)))
	mux.Handle("GET /v1/escrows/{id}/history", httpx.HandlerFunc(h.getEscrowHistory))
	mux.Handle("GET /v1/escrows/{id}/releases", httpx.HandlerFunc(h.listEscrowReleases))
	mux.Handle("GET /v1/escrows/{id}/refunds", httpx.HandlerFunc(h.listEscrowRefunds))

	// Split configurations & payment link/payment allocations
	mux.Handle("POST /v1/split-configs", httpx.HandlerFunc(h.createSplitConfig))
	mux.Handle("GET /v1/split-configs", httpx.HandlerFunc(h.listSplitConfigs))
	mux.Handle("GET /v1/split-configs/{id}", httpx.HandlerFunc(h.getSplitConfig))
	mux.Handle("PUT /v1/split-configs/{id}", httpx.HandlerFunc(h.updateSplitConfig))
	mux.Handle("PATCH /v1/split-configs/{id}", httpx.HandlerFunc(h.updateSplitConfig))
	mux.Handle("POST /v1/split-configs/{id}/preview", httpx.HandlerFunc(h.previewSplitConfig))
	mux.Handle("POST /v1/payment-links/{id}/split-config", httpx.HandlerFunc(h.attachSplitToLink))
	mux.Handle("GET /v1/payments/{id}/allocations", httpx.HandlerFunc(h.getPaymentAllocations))

	// Beneficiaries
	mux.Handle("POST /v1/beneficiaries", httpx.HandlerFunc(h.createBeneficiary))
	mux.Handle("GET /v1/beneficiaries", httpx.HandlerFunc(h.listBeneficiaries))
	mux.Handle("GET /v1/beneficiaries/{id}", httpx.HandlerFunc(h.getBeneficiary))
	mux.Handle("PATCH /v1/beneficiaries/{id}/status", httpx.HandlerFunc(h.updateBeneficiaryStatus))
	mux.Handle("POST /v1/beneficiaries/{id}/deactivate", httpx.HandlerFunc(h.deactivateBeneficiary))
	mux.Handle("GET /v1/beneficiaries/{id}/settlements", httpx.HandlerFunc(h.getBeneficiarySettlements))

	// Payouts & operational visibility
	mux.Handle("GET /v1/payouts", httpx.HandlerFunc(h.listPayouts))
	mux.Handle("GET /v1/payouts/{id}", httpx.HandlerFunc(h.getPayout))
	mux.Handle("POST /v1/payouts/{id}/retry", httpx.HandlerFunc(h.retryPayout))
	mux.Handle("GET /v1/escrow/summary", httpx.HandlerFunc(h.getSummary))

	// Ops / Admin controls
	mux.Handle("GET /v1/admin/escrow/summary", requireOps(httpx.HandlerFunc(h.getAdminSummary)))
	mux.Handle("POST /v1/admin/escrow/reconcile", requireOps(httpx.HandlerFunc(h.triggerReconcile)))
	mux.Handle("POST /v1/admin/escrow/worker-tick", requireOps(httpx.HandlerFunc(h.triggerWorkerTick)))
}

func callerCtx(r *http.Request) (uuid.UUID, bool, bool) {
	u, _ := authn.UserFromContext(r.Context())
	isAdmin := authn.HasRole(r.Context(), "admin")
	isOps := isAdmin || authn.HasRole(r.Context(), "reviewer")
	return u.ID, isAdmin, isOps
}

func parseUUIDParam(r *http.Request, name string, notFound error) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue(name))
	if err != nil || id == uuid.Nil {
		return uuid.Nil, notFound
	}
	return id, nil
}

func requireIdempotencyKey(r *http.Request) (string, error) {
	key := strings.TrimSpace(r.Header.Get(idempotency.KeyHeader))
	if key == "" || len(key) > 255 {
		return "", idempotency.ErrKeyRequired
	}
	return key, nil
}

// ---- Escrow Handlers ----

func (h *Handler) createEscrow(w http.ResponseWriter, r *http.Request) error {
	key, err := requireIdempotencyKey(r)
	if err != nil {
		return err
	}
	callerID, _, _ := callerCtx(r)
	var req CreateEscrowInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	res, replayed, err := h.svc.CreateEscrow(r.Context(), callerID, key, req)
	if err != nil {
		return err
	}
	if replayed {
		w.Header().Set(idempotency.ReplayedHeader, "true")
	}
	w.Header().Set("Location", "/v1/escrows/"+res.ID.String())
	httpx.WriteJSON(w, r, http.StatusCreated, res)
	return nil
}

func (h *Handler) listEscrows(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	q := r.URL.Query()
	limit, err := httpx.QueryInt(r, "limit", 20)
	if err != nil {
		return err
	}
	items, nextCursor, err := h.svc.ListEscrows(
		r.Context(), callerID, isOps,
		q.Get("status"), q.Get("currency"), q.Get("view"), q.Get("cursor"), limit,
	)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{
		"escrows":     items,
		"next_cursor": nextCursor,
	})
	return nil
}

func (h *Handler) getEscrow(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrEscrowNotFound)
	if err != nil {
		return err
	}
	detail, err := h.svc.GetEscrowDetail(r.Context(), callerID, isOps, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, detail)
	return nil
}

func (h *Handler) payEscrow(w http.ResponseWriter, r *http.Request) error {
	key, err := requireIdempotencyKey(r)
	if err != nil {
		return err
	}
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrEscrowNotFound)
	if err != nil {
		return err
	}
	var req InitiateEscrowPaymentInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	esc, pay, replayed, err := h.svc.InitiateEscrowPayment(r.Context(), callerID, isOps, id, key, req)
	if err != nil {
		return err
	}
	if replayed {
		w.Header().Set(idempotency.ReplayedHeader, "true")
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{
		"escrow":  esc,
		"payment": pay,
	})
	return nil
}

func (h *Handler) captureEscrow(w http.ResponseWriter, r *http.Request) error {
	key, err := requireIdempotencyKey(r)
	if err != nil {
		return err
	}
	callerID, isAdmin, _ := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrEscrowNotFound)
	if err != nil {
		return err
	}
	var req struct {
		Amount int64 `json:"amount,omitempty"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	res, err := h.svc.CaptureProviderAuthorization(r.Context(), callerID, isAdmin, id, key, req.Amount)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) confirmFunding(w http.ResponseWriter, r *http.Request) error {
	key, err := requireIdempotencyKey(r)
	if err != nil {
		return err
	}
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrEscrowNotFound)
	if err != nil {
		return err
	}
	var req struct {
		PaymentID uuid.UUID `json:"payment_id,omitempty"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	res, err := h.svc.ConfirmFunding(r.Context(), callerID, isOps, id, req.PaymentID, key)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) holdEscrow(w http.ResponseWriter, r *http.Request) error {
	key, err := requireIdempotencyKey(r)
	if err != nil {
		return err
	}
	callerID, isAdmin, _ := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrEscrowNotFound)
	if err != nil {
		return err
	}
	var req struct {
		SourceWalletID *uuid.UUID `json:"source_wallet_id,omitempty"`
		Amount         int64      `json:"amount,omitempty"`
		Reason         string     `json:"reason,omitempty"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	esc, hold, replayed, err := h.svc.PlaceHold(r.Context(), callerID, isAdmin, id, key, req.SourceWalletID, req.Amount, req.Reason)
	if err != nil {
		return err
	}
	if replayed {
		w.Header().Set(idempotency.ReplayedHeader, "true")
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{
		"escrow": esc,
		"hold":   hold,
	})
	return nil
}

func (h *Handler) releaseEscrow(w http.ResponseWriter, r *http.Request) error {
	key, err := requireIdempotencyKey(r)
	if err != nil {
		return err
	}
	callerID, isAdmin, _ := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrEscrowNotFound)
	if err != nil {
		return err
	}
	var req ReleaseInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	res, err := h.svc.ReleaseFunds(r.Context(), callerID, isAdmin, id, key, req)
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

func (h *Handler) refundEscrow(w http.ResponseWriter, r *http.Request) error {
	key, err := requireIdempotencyKey(r)
	if err != nil {
		return err
	}
	callerID, isAdmin, _ := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrEscrowNotFound)
	if err != nil {
		return err
	}
	var req RefundInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	res, err := h.svc.RefundFunds(r.Context(), callerID, isAdmin, id, key, req)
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

func (h *Handler) cancelEscrow(w http.ResponseWriter, r *http.Request) error {
	callerID, isAdmin, _ := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrEscrowNotFound)
	if err != nil {
		return err
	}
	var req struct {
		Reason string `json:"reason,omitempty"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	res, err := h.svc.CancelEscrow(r.Context(), callerID, isAdmin, id, req.Reason)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) openDispute(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrEscrowNotFound)
	if err != nil {
		return err
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	res, err := h.svc.OpenDispute(r.Context(), callerID, isOps, id, req.Reason)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) resolveDispute(w http.ResponseWriter, r *http.Request) error {
	key, err := requireIdempotencyKey(r)
	if err != nil {
		return err
	}
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrEscrowNotFound)
	if err != nil {
		return err
	}
	var req ResolveDisputeInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	res, err := h.svc.ResolveDispute(r.Context(), callerID, isOps, id, key, req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) getEscrowHistory(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrEscrowNotFound)
	if err != nil {
		return err
	}
	detail, err := h.svc.GetEscrowDetail(r.Context(), callerID, isOps, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{
		"escrow_id": detail.Escrow.ID,
		"status":    detail.Escrow.Status,
		"holds":     detail.Holds,
		"events":    detail.Events,
	})
	return nil
}

func (h *Handler) listEscrowReleases(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrEscrowNotFound)
	if err != nil {
		return err
	}
	detail, err := h.svc.GetEscrowDetail(r.Context(), callerID, isOps, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{
		"escrow_id":   detail.Escrow.ID,
		"releases":    detail.Releases,
		"allocations": detail.Allocations,
	})
	return nil
}

func (h *Handler) listEscrowRefunds(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrEscrowNotFound)
	if err != nil {
		return err
	}
	detail, err := h.svc.GetEscrowDetail(r.Context(), callerID, isOps, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{
		"escrow_id": detail.Escrow.ID,
		"refunds":   detail.Refunds,
	})
	return nil
}

// ---- Split Config & Allocation Handlers ----

func (h *Handler) createSplitConfig(w http.ResponseWriter, r *http.Request) error {
	callerID, _, _ := callerCtx(r)
	var req UpsertSplitConfigInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	res, err := h.svc.CreateSplitConfiguration(r.Context(), callerID, req)
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/v1/split-configs/"+res.ID.String())
	httpx.WriteJSON(w, r, http.StatusCreated, res)
	return nil
}

func (h *Handler) listSplitConfigs(w http.ResponseWriter, r *http.Request) error {
	callerID, _, _ := callerCtx(r)
	q := r.URL.Query()
	limit, err := httpx.QueryInt(r, "limit", 50)
	if err != nil {
		return err
	}
	activeOnly := strings.EqualFold(q.Get("active"), "true")
	items, err := h.svc.ListSplitConfigurations(r.Context(), callerID, activeOnly, q.Get("currency"), limit)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"split_configs": items})
	return nil
}

func (h *Handler) getSplitConfig(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrSplitConfigNotFound)
	if err != nil {
		return err
	}
	cfg, versions, err := h.svc.GetSplitConfiguration(r.Context(), callerID, isOps, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{
		"split_config": cfg,
		"versions":     versions,
	})
	return nil
}

func (h *Handler) updateSplitConfig(w http.ResponseWriter, r *http.Request) error {
	callerID, _, _ := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrSplitConfigNotFound)
	if err != nil {
		return err
	}
	var req UpsertSplitConfigInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	res, err := h.svc.UpdateSplitConfiguration(approval.WithIdempotencyKey(r.Context(), r.Header.Get(idempotency.KeyHeader)), callerID, id, req)
	if err != nil {
		if ar, ok := approval.IsApprovalRequired(err); ok {
			return approval.WriteApprovalRequired(w, r, ar)
		}
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) previewSplitConfig(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrSplitConfigNotFound)
	if err != nil {
		return err
	}
	var req struct {
		GrossAmount int64  `json:"gross_amount"`
		Version     *int32 `json:"version,omitempty"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	res, err := h.svc.PreviewSplitAllocation(r.Context(), callerID, isOps, id, req.Version, req.GrossAmount)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) attachSplitToLink(w http.ResponseWriter, r *http.Request) error {
	callerID, _, _ := callerCtx(r)
	linkID, err := parseUUIDParam(r, "id", checkout.ErrPaymentLinkNotFound)
	if err != nil {
		return err
	}
	var req struct {
		SplitConfigID uuid.UUID `json:"split_config_id"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	if req.SplitConfigID == uuid.Nil {
		var v apperr.ValidationError
		v.Add("split_config_id", "is required")
		return v.Err()
	}
	link, err := h.svc.AttachSplitToPaymentLink(r.Context(), callerID, linkID, req.SplitConfigID)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, link)
	return nil
}

func (h *Handler) getPaymentAllocations(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	pid, err := parseUUIDParam(r, "id", checkout.ErrPaymentNotFound)
	if err != nil {
		return err
	}
	items, err := h.svc.GetPaymentAllocations(r.Context(), callerID, isOps, pid)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{
		"payment_id":  pid,
		"allocations": items,
	})
	return nil
}

// ---- Beneficiary Handlers ----

func (h *Handler) createBeneficiary(w http.ResponseWriter, r *http.Request) error {
	callerID, isAdmin, _ := callerCtx(r)
	var req CreateBeneficiaryInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	res, err := h.svc.CreateBeneficiary(r.Context(), callerID, isAdmin, req)
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/v1/beneficiaries/"+res.ID.String())
	httpx.WriteJSON(w, r, http.StatusCreated, res)
	return nil
}

func (h *Handler) listBeneficiaries(w http.ResponseWriter, r *http.Request) error {
	callerID, _, _ := callerCtx(r)
	q := r.URL.Query()
	limit, err := httpx.QueryInt(r, "limit", 50)
	if err != nil {
		return err
	}
	items, err := h.svc.ListBeneficiaries(r.Context(), callerID, q.Get("status"), q.Get("currency"), limit)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"beneficiaries": items})
	return nil
}

func (h *Handler) getBeneficiary(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrBeneficiaryNotFound)
	if err != nil {
		return err
	}
	res, err := h.svc.GetBeneficiary(r.Context(), callerID, isOps, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) updateBeneficiaryStatus(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrBeneficiaryNotFound)
	if err != nil {
		return err
	}
	var req struct {
		Status    string `json:"status,omitempty"`
		KYCStatus string `json:"kyc_status,omitempty"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	res, err := h.svc.UpdateBeneficiaryStatus(r.Context(), callerID, isOps, id, req.Status, req.KYCStatus)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) deactivateBeneficiary(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrBeneficiaryNotFound)
	if err != nil {
		return err
	}
	res, err := h.svc.UpdateBeneficiaryStatus(r.Context(), callerID, isOps, id, "inactive", "")
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) getBeneficiarySettlements(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrBeneficiaryNotFound)
	if err != nil {
		return err
	}
	ben, err := h.svc.GetBeneficiary(r.Context(), callerID, isOps, id)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	limit, err := httpx.QueryInt(r, "limit", 50)
	if err != nil {
		return err
	}
	payouts, err := h.svc.ListPayouts(r.Context(), callerID, isOps, nil, &id, q.Get("status"), limit)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{
		"beneficiary": ben,
		"payouts":     payouts,
	})
	return nil
}

// ---- Payout & Operational Handlers ----

func (h *Handler) listPayouts(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	q := r.URL.Query()
	limit, err := httpx.QueryInt(r, "limit", 50)
	if err != nil {
		return err
	}
	var escID, benID *uuid.UUID
	if s := strings.TrimSpace(q.Get("escrow_id")); s != "" {
		id, pErr := uuid.Parse(s)
		if pErr != nil || id == uuid.Nil {
			var v apperr.ValidationError
			v.Add("escrow_id", "must be a valid UUID")
			return v.Err()
		}
		escID = &id
	}
	if s := strings.TrimSpace(q.Get("beneficiary_id")); s != "" {
		id, pErr := uuid.Parse(s)
		if pErr != nil || id == uuid.Nil {
			var v apperr.ValidationError
			v.Add("beneficiary_id", "must be a valid UUID")
			return v.Err()
		}
		benID = &id
	}
	items, err := h.svc.ListPayouts(r.Context(), callerID, isOps, escID, benID, q.Get("status"), limit)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"payouts": items})
	return nil
}

func (h *Handler) getPayout(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrPayoutNotFound)
	if err != nil {
		return err
	}
	po, attempts, err := h.svc.GetPayoutDetail(r.Context(), callerID, isOps, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{
		"payout":   po,
		"attempts": attempts,
	})
	return nil
}

func (h *Handler) retryPayout(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrPayoutNotFound)
	if err != nil {
		return err
	}
	po, err := h.svc.RetryPayout(r.Context(), callerID, isOps, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, po)
	return nil
}

func (h *Handler) getSummary(w http.ResponseWriter, r *http.Request) error {
	callerID, _, _ := callerCtx(r)
	sum, err := h.svc.GetOperationalSummary(r.Context(), callerID, false, r.URL.Query().Get("currency"))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, sum)
	return nil
}

func (h *Handler) getAdminSummary(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	sum, err := h.svc.GetOperationalSummary(r.Context(), callerID, isOps, r.URL.Query().Get("currency"))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, sum)
	return nil
}

func (h *Handler) triggerReconcile(w http.ResponseWriter, r *http.Request) error {
	rec, err := h.svc.TriggerReconciliation(r.Context())
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, rec)
	return nil
}

func (h *Handler) triggerWorkerTick(w http.ResponseWriter, r *http.Request) error {
	batch, err := httpx.QueryInt(r, "batch", 50)
	if err != nil {
		return err
	}
	sum, err := h.svc.RunWorkerTick(r.Context(), "admin-manual", batch)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, sum)
	return nil
}
