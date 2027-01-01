package approval

import (
	"net/http"
	"strings"

	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/fiston-user/payments/internal/platform/httpx"
	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/google/uuid"
)

// Handler exposes Milestone 7 Enterprise Approval Policy, Request, Checker,
// Membership/RBAC, Delegation, and Operational REST endpoints.
type Handler struct {
	svc *Service
}

// NewHandler constructs an HTTP handler for the approval domain.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// WriteApprovalRequired writes HTTP 202 Accepted cleanly whenever a financial operation
// is gated behind multi-party approval before execution.
func WriteApprovalRequired(w http.ResponseWriter, r *http.Request, ar *ApprovalRequiredError) error {
	w.Header().Set("Location", "/v1/approval-requests/"+ar.Request.ID.String())
	httpx.WriteJSON(w, r, http.StatusAccepted, map[string]any{
		"status":              "APPROVAL_REQUIRED",
		"approval_request_id": ar.Request.ID,
		"approval_request":    ar.Request,
	})
	return nil
}

// RegisterAuthenticated attaches all /v1 approval, RBAC, delegation, and admin endpoints.
func (h *Handler) RegisterAuthenticated(mux *http.ServeMux) {
	requireOps := authn.RequireAnyRole("admin", "reviewer")
	requireAdmin := authn.RequireAnyRole("admin")

	// Policies (versioned & deterministic)
	mux.Handle("POST /v1/approval-policies", httpx.HandlerFunc(h.createPolicy))
	mux.Handle("GET /v1/approval-policies", httpx.HandlerFunc(h.listPolicies))
	mux.Handle("GET /v1/approval-policies/{id}", httpx.HandlerFunc(h.getPolicy))
	mux.Handle("PUT /v1/approval-policies/{id}", httpx.HandlerFunc(h.updatePolicy))
	mux.Handle("POST /v1/approval-policies/{id}/activate", httpx.HandlerFunc(h.activatePolicy))
	mux.Handle("POST /v1/approval-policies/{id}/deactivate", httpx.HandlerFunc(h.deactivatePolicy))
	mux.Handle("POST /v1/approval-policies/preview", httpx.HandlerFunc(h.previewPolicy))

	// Approval requests & history
	mux.Handle("POST /v1/approval-requests", httpx.HandlerFunc(h.createRequest))
	mux.Handle("GET /v1/approval-requests", httpx.HandlerFunc(h.listRequests))
	mux.Handle("GET /v1/approval-requests/pending", httpx.HandlerFunc(h.listPendingForUser))
	mux.Handle("GET /v1/approval-requests/{id}", httpx.HandlerFunc(h.getRequest))
	mux.Handle("GET /v1/approval-requests/{id}/history", httpx.HandlerFunc(h.getRequestHistory))
	mux.Handle("GET /v1/approval-requests/{id}/stage", httpx.HandlerFunc(h.getRequestStages))
	mux.Handle("GET /v1/approval-requests/{id}/eligible-approvers", httpx.HandlerFunc(h.getEligibleApprovers))
	mux.Handle("GET /v1/approval-requests/{id}/execution", httpx.HandlerFunc(h.getRequestExecution))
	mux.Handle("POST /v1/approval-requests/{id}/cancel", httpx.HandlerFunc(h.cancelRequest))
	mux.Handle("POST /v1/approval-requests/{id}/escalate", httpx.HandlerFunc(h.escalateRequest))
	mux.Handle("POST /v1/approval-requests/{id}/reevaluate", httpx.HandlerFunc(h.reevaluateRequest))

	// Checker decisions (identity derived exclusively from authenticated server context)
	mux.Handle("POST /v1/approval-requests/{id}/approve", httpx.HandlerFunc(h.approveRequest))
	mux.Handle("POST /v1/approval-requests/{id}/reject", httpx.HandlerFunc(h.rejectRequest))

	// Merchant RBAC memberships, controls & time-limited delegations
	mux.Handle("PUT /v1/merchants/{merchant_id}/memberships", httpx.HandlerFunc(h.upsertMembership))
	mux.Handle("GET /v1/merchants/{merchant_id}/memberships", httpx.HandlerFunc(h.listMemberships))
	mux.Handle("DELETE /v1/merchants/{merchant_id}/memberships/{user_id}", httpx.HandlerFunc(h.revokeMembership))
	mux.Handle("PUT /v1/admin/merchants/{merchant_id}/control", requireAdmin(httpx.HandlerFunc(h.updateMerchantControl)))
	mux.Handle("POST /v1/approval-delegations", httpx.HandlerFunc(h.createDelegation))
	mux.Handle("GET /v1/approval-delegations", httpx.HandlerFunc(h.listDelegations))
	mux.Handle("DELETE /v1/approval-delegations/{id}", httpx.HandlerFunc(h.revokeDelegation))

	// Metrics, audit & administrative operations
	mux.Handle("GET /v1/approvals/metrics", httpx.HandlerFunc(h.getMetrics))
	mux.Handle("GET /v1/approvals/audit", httpx.HandlerFunc(h.listAudit))
	mux.Handle("POST /v1/admin/approval-requests/{id}/override", requireOps(httpx.HandlerFunc(h.adminOverride)))
	mux.Handle("POST /v1/admin/approval-requests/{id}/execute", requireOps(httpx.HandlerFunc(h.executeNow)))
	mux.Handle("POST /v1/admin/approval-worker/tick", requireOps(httpx.HandlerFunc(h.workerTick)))
}

func actorFromRequest(r *http.Request) Actor {
	u, _ := authn.UserFromContext(r.Context())
	return ActorFromUser(u, httpx.RequestIDFrom(r.Context()))
}

func parseUUIDParam(r *http.Request, name string, notFound error) (uuid.UUID, error) {
	id, err := uuid.Parse(strings.TrimSpace(r.PathValue(name)))
	if err != nil || id == uuid.Nil {
		return uuid.Nil, notFound
	}
	return id, nil
}

func parseOptionalUUIDQuery(r *http.Request, key string) (*uuid.UUID, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(key))
	if raw == "" {
		return nil, nil
	}
	id, err := uuid.Parse(raw)
	if err != nil || id == uuid.Nil {
		var v apperr.ValidationError
		v.Add(key, "must be a valid UUID")
		return nil, v.Err()
	}
	return &id, nil
}

func requireIdempKey(r *http.Request) (string, error) {
	k := strings.TrimSpace(r.Header.Get(idempotency.KeyHeader))
	if k == "" || len(k) > 255 {
		return "", idempotency.ErrKeyRequired
	}
	return k, nil
}

func (h *Handler) resolveMerchantParam(r *http.Request, bodyMerchant uuid.UUID, actor Actor) uuid.UUID {
	if bodyMerchant != uuid.Nil {
		return bodyMerchant
	}
	if q := strings.TrimSpace(r.URL.Query().Get("merchant_id")); q != "" {
		if id, err := uuid.Parse(q); err == nil {
			return id
		}
	}
	return actor.UserID
}

// ---- Policies ----

func (h *Handler) createPolicy(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	var req CreatePolicyRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	req.MerchantID = h.resolveMerchantParam(r, req.MerchantID, actor)
	res, err := h.svc.CreatePolicy(r.Context(), actor, req)
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/v1/approval-policies/"+res.ID.String())
	httpx.WriteJSON(w, r, http.StatusCreated, res)
	return nil
}

func (h *Handler) listPolicies(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	mID := h.resolveMerchantParam(r, uuid.Nil, actor)
	limit, err := httpx.QueryInt(r, "limit", 50)
	if err != nil {
		return err
	}
	activeOnly := strings.EqualFold(r.URL.Query().Get("active_only"), "true")
	items, err := h.svc.ListPolicies(r.Context(), actor, mID, r.URL.Query().Get("operation_type"), activeOnly, int32(limit))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"policies": items})
	return nil
}

func (h *Handler) getPolicy(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	id, err := parseUUIDParam(r, "id", ErrPolicyNotFound)
	if err != nil {
		return err
	}
	mID := h.resolveMerchantParam(r, uuid.Nil, actor)
	res, err := h.svc.GetPolicy(r.Context(), actor, mID, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) updatePolicy(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	id, err := parseUUIDParam(r, "id", ErrPolicyNotFound)
	if err != nil {
		return err
	}
	var body struct {
		MerchantID uuid.UUID `json:"merchant_id"`
		UpdatePolicyRequest
	}
	if err := httpx.DecodeJSON(w, r, &body); err != nil {
		return err
	}
	mID := h.resolveMerchantParam(r, body.MerchantID, actor)
	res, err := h.svc.UpdatePolicy(r.Context(), actor, mID, id, body.UpdatePolicyRequest)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) activatePolicy(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	id, err := parseUUIDParam(r, "id", ErrPolicyNotFound)
	if err != nil {
		return err
	}
	var body struct {
		MerchantID uuid.UUID `json:"merchant_id"`
		Version    int32     `json:"version"`
		Reason     string    `json:"reason"`
	}
	if r.ContentLength != 0 {
		if err := httpx.DecodeJSON(w, r, &body); err != nil {
			return err
		}
	}
	mID := h.resolveMerchantParam(r, body.MerchantID, actor)
	idempKey := strings.TrimSpace(r.Header.Get(idempotency.KeyHeader))
	res, err := h.svc.ActivatePolicyVersion(r.Context(), actor, mID, id, body.Version, idempKey, body.Reason)
	if err != nil {
		if ar, ok := IsApprovalRequired(err); ok {
			return WriteApprovalRequired(w, r, ar)
		}
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) deactivatePolicy(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	id, err := parseUUIDParam(r, "id", ErrPolicyNotFound)
	if err != nil {
		return err
	}
	var body struct {
		MerchantID uuid.UUID `json:"merchant_id"`
		Reason     string    `json:"reason"`
	}
	if r.ContentLength != 0 {
		if err := httpx.DecodeJSON(w, r, &body); err != nil {
			return err
		}
	}
	mID := h.resolveMerchantParam(r, body.MerchantID, actor)
	res, err := h.svc.DeactivatePolicy(r.Context(), actor, mID, id, body.Reason)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) previewPolicy(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	var req PolicyPreviewRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	req.MerchantID = h.resolveMerchantParam(r, req.MerchantID, actor)
	res, err := h.svc.PreviewPolicy(r.Context(), actor, req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

// ---- Approval Requests & Decisions ----

func (h *Handler) createRequest(w http.ResponseWriter, r *http.Request) error {
	key, err := requireIdempKey(r)
	if err != nil {
		return err
	}
	actor := actorFromRequest(r)
	var req CreateRequestInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	req.MerchantID = h.resolveMerchantParam(r, req.MerchantID, actor)
	detail, err := h.svc.CreateApprovalRequest(r.Context(), actor, req, key)
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/v1/approval-requests/"+detail.Request.ID.String())
	httpx.WriteJSON(w, r, http.StatusCreated, detail)
	return nil
}

func (h *Handler) listRequests(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	mID, err := parseOptionalUUIDQuery(r, "merchant_id")
	if err != nil {
		return err
	}
	initID, err := parseOptionalUUIDQuery(r, "initiated_by")
	if err != nil {
		return err
	}
	limit, err := httpx.QueryInt(r, "limit", 50)
	if err != nil {
		return err
	}
	if mID == nil && !actor.IsPlatformAdmin && !actor.IsOpsReviewer {
		id := actor.UserID
		mID = &id
	}
	q := r.URL.Query()
	page, err := h.svc.ListApprovalRequests(r.Context(), actor, ListRequestsFilter{
		MerchantID:    mID,
		InitiatedBy:   initID,
		Status:        q.Get("status"),
		OperationType: q.Get("operation_type"),
		Cursor:        q.Get("cursor"),
		Limit:         int32(limit),
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, page)
	return nil
}

func (h *Handler) listPendingForUser(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	limit, err := httpx.QueryInt(r, "limit", 50)
	if err != nil {
		return err
	}
	items, err := h.svc.ListPendingApprovalsForUser(r.Context(), actor, int32(limit))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"pending_approvals": items})
	return nil
}

func (h *Handler) getRequest(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	id, err := parseUUIDParam(r, "id", ErrRequestNotFound)
	if err != nil {
		return err
	}
	detail, err := h.svc.GetApprovalRequest(r.Context(), actor, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, detail)
	return nil
}

func (h *Handler) getRequestHistory(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	id, err := parseUUIDParam(r, "id", ErrRequestNotFound)
	if err != nil {
		return err
	}
	detail, err := h.svc.GetApprovalRequest(r.Context(), actor, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{
		"approval_request_id": id,
		"decisions":           detail.Decisions,
		"audit":               detail.Audit,
	})
	return nil
}

func (h *Handler) getRequestStages(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	id, err := parseUUIDParam(r, "id", ErrRequestNotFound)
	if err != nil {
		return err
	}
	detail, err := h.svc.GetApprovalRequest(r.Context(), actor, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{
		"approval_request_id": id,
		"current_stage_order": detail.Request.CurrentStageOrder,
		"stage_mode":          detail.Request.StageMode,
		"stages":              detail.Stages,
	})
	return nil
}

func (h *Handler) getEligibleApprovers(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	id, err := parseUUIDParam(r, "id", ErrRequestNotFound)
	if err != nil {
		return err
	}
	ids, err := h.svc.ListEligibleApprovers(r.Context(), actor, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{
		"approval_request_id": id,
		"eligible_user_ids":   ids,
	})
	return nil
}

func (h *Handler) getRequestExecution(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	id, err := parseUUIDParam(r, "id", ErrRequestNotFound)
	if err != nil {
		return err
	}
	detail, err := h.svc.GetApprovalRequest(r.Context(), actor, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{
		"approval_request_id": id,
		"request_status":      detail.Request.Status,
		"execution":           detail.Execution,
	})
	return nil
}

func (h *Handler) approveRequest(w http.ResponseWriter, r *http.Request) error {
	return h.decide(w, r, "APPROVE")
}

func (h *Handler) rejectRequest(w http.ResponseWriter, r *http.Request) error {
	return h.decide(w, r, "REJECT")
}

func (h *Handler) decide(w http.ResponseWriter, r *http.Request, decision string) error {
	key, err := requireIdempKey(r)
	if err != nil {
		return err
	}
	actor := actorFromRequest(r)
	id, err := parseUUIDParam(r, "id", ErrRequestNotFound)
	if err != nil {
		return err
	}
	var body struct {
		Reason  string     `json:"reason"`
		StageID *uuid.UUID `json:"stage_id"`
	}
	if r.ContentLength != 0 {
		if err := httpx.DecodeJSON(w, r, &body); err != nil {
			return err
		}
	}
	detail, err := h.svc.DecideRequest(r.Context(), actor, id, decision, key, body.Reason, body.StageID)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, detail)
	return nil
}

func (h *Handler) cancelRequest(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	id, err := parseUUIDParam(r, "id", ErrRequestNotFound)
	if err != nil {
		return err
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if r.ContentLength != 0 {
		if err := httpx.DecodeJSON(w, r, &body); err != nil {
			return err
		}
	}
	detail, err := h.svc.CancelRequest(r.Context(), actor, id, body.Reason)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, detail)
	return nil
}

func (h *Handler) escalateRequest(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	id, err := parseUUIDParam(r, "id", ErrRequestNotFound)
	if err != nil {
		return err
	}
	var body struct {
		EscalatedToRole string `json:"escalated_to_role"`
		Reason          string `json:"reason"`
	}
	if r.ContentLength != 0 {
		if err := httpx.DecodeJSON(w, r, &body); err != nil {
			return err
		}
	}
	detail, err := h.svc.EscalateRequest(r.Context(), actor, id, body.EscalatedToRole, body.Reason)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, detail)
	return nil
}

func (h *Handler) reevaluateRequest(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	id, err := parseUUIDParam(r, "id", ErrRequestNotFound)
	if err != nil {
		return err
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if r.ContentLength != 0 {
		if err := httpx.DecodeJSON(w, r, &body); err != nil {
			return err
		}
	}
	detail, err := h.svc.ReevaluateRequest(r.Context(), actor, id, body.Reason)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, detail)
	return nil
}

// ---- Memberships, Controls & Delegations ----

func (h *Handler) upsertMembership(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	mID, err := parseUUIDParam(r, "merchant_id", ErrPermissionDenied)
	if err != nil {
		return err
	}
	var req UpsertMembershipRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	res, err := h.svc.UpsertMembership(r.Context(), actor, mID, req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) listMemberships(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	mID, err := parseUUIDParam(r, "merchant_id", ErrPermissionDenied)
	if err != nil {
		return err
	}
	limit, err := httpx.QueryInt(r, "limit", 50)
	if err != nil {
		return err
	}
	items, err := h.svc.ListMemberships(r.Context(), actor, mID, r.URL.Query().Get("status"), int32(limit))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"memberships": items})
	return nil
}

func (h *Handler) revokeMembership(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	mID, err := parseUUIDParam(r, "merchant_id", ErrPermissionDenied)
	if err != nil {
		return err
	}
	uID, err := parseUUIDParam(r, "user_id", ErrMembershipNotFound)
	if err != nil {
		return err
	}
	res, err := h.svc.RevokeMembership(r.Context(), actor, mID, uID, r.URL.Query().Get("reason"))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) updateMerchantControl(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	mID, err := parseUUIDParam(r, "merchant_id", ErrPermissionDenied)
	if err != nil {
		return err
	}
	var req UpdateMerchantControlRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	res, err := h.svc.UpdateMerchantControl(r.Context(), actor, mID, req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) createDelegation(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	var body struct {
		MerchantID uuid.UUID `json:"merchant_id"`
		CreateDelegationRequest
	}
	if err := httpx.DecodeJSON(w, r, &body); err != nil {
		return err
	}
	mID := h.resolveMerchantParam(r, body.MerchantID, actor)
	res, err := h.svc.CreateDelegation(r.Context(), actor, mID, body.CreateDelegationRequest)
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/v1/approval-delegations/"+res.ID.String())
	httpx.WriteJSON(w, r, http.StatusCreated, res)
	return nil
}

func (h *Handler) listDelegations(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	mID := h.resolveMerchantParam(r, uuid.Nil, actor)
	uID, err := parseOptionalUUIDQuery(r, "user_id")
	if err != nil {
		return err
	}
	limit, err := httpx.QueryInt(r, "limit", 50)
	if err != nil {
		return err
	}
	items, err := h.svc.ListDelegations(r.Context(), actor, mID, uID, int32(limit))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"delegations": items})
	return nil
}

func (h *Handler) revokeDelegation(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	id, err := parseUUIDParam(r, "id", ErrDelegationNotFound)
	if err != nil {
		return err
	}
	mID := h.resolveMerchantParam(r, uuid.Nil, actor)
	res, err := h.svc.RevokeDelegation(r.Context(), actor, mID, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

// ---- Metrics, Audit & Admin Ops ----

func (h *Handler) getMetrics(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	mID, err := parseOptionalUUIDQuery(r, "merchant_id")
	if err != nil {
		return err
	}
	if mID == nil && !actor.IsPlatformAdmin && !actor.IsOpsReviewer {
		id := actor.UserID
		mID = &id
	}
	res, err := h.svc.GetSummaryMetrics(r.Context(), actor, mID)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) listAudit(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	mID, err := parseOptionalUUIDQuery(r, "merchant_id")
	if err != nil {
		return err
	}
	reqID, err := parseOptionalUUIDQuery(r, "approval_request_id")
	if err != nil {
		return err
	}
	limit, err := httpx.QueryInt(r, "limit", 100)
	if err != nil {
		return err
	}
	if mID == nil && reqID == nil && !actor.IsPlatformAdmin && !actor.IsOpsReviewer {
		id := actor.UserID
		mID = &id
	}
	items, err := h.svc.ListAuditEvents(r.Context(), actor, mID, reqID, int32(limit))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"events": items})
	return nil
}

func (h *Handler) adminOverride(w http.ResponseWriter, r *http.Request) error {
	if _, err := requireIdempKey(r); err != nil {
		return err
	}
	actor := actorFromRequest(r)
	id, err := parseUUIDParam(r, "id", ErrRequestNotFound)
	if err != nil {
		return err
	}
	var body struct {
		Reason string `json:"reason"`
	}
	if err := httpx.DecodeJSON(w, r, &body); err != nil {
		return err
	}
	detail, err := h.svc.AdminOverride(r.Context(), actor, id, body.Reason)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, detail)
	return nil
}

func (h *Handler) executeNow(w http.ResponseWriter, r *http.Request) error {
	actor := actorFromRequest(r)
	id, err := parseUUIDParam(r, "id", ErrRequestNotFound)
	if err != nil {
		return err
	}
	rec, err := h.svc.ExecuteRequestNow(r.Context(), actor, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, rec)
	return nil
}

func (h *Handler) workerTick(w http.ResponseWriter, r *http.Request) error {
	sum, err := h.svc.RunWorkerTick(r.Context(), "admin-http-tick")
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, sum)
	return nil
}
