package subscription

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/approval"
	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/fiston-user/payments/internal/platform/httpx"
	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/google/uuid"
)

// Handler exposes Milestone 5 Subscription, Invoice, Authorization, Billing,
// and Administrative Operations APIs behind authenticated gateway & JWT RBAC checks.
type Handler struct {
	svc *Service
}

// NewHandler creates a subscription HTTP Handler.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// RegisterAuthenticated attaches all /v1 subscription, invoice, billing, and admin endpoints.
func (h *Handler) RegisterAuthenticated(mux *http.ServeMux) {
	requireOps := authn.RequireAnyRole("admin", "reviewer")
	requireAdmin := authn.RequireRole("admin")

	// Authorizations & retry policies
	mux.Handle("POST /v1/payment-authorizations", httpx.HandlerFunc(h.createAuthorization))
	mux.Handle("GET /v1/payment-authorizations", httpx.HandlerFunc(h.listAuthorizations))
	mux.Handle("GET /v1/payment-authorizations/{id}", httpx.HandlerFunc(h.getAuthorization))
	mux.Handle("POST /v1/payment-authorizations/{id}/revoke", httpx.HandlerFunc(h.revokeAuthorization))

	mux.Handle("POST /v1/retry-policies", httpx.HandlerFunc(h.createRetryPolicy))
	mux.Handle("GET /v1/retry-policies/active", httpx.HandlerFunc(h.getActiveRetryPolicy))

	// Subscription plans
	mux.Handle("POST /v1/subscription-plans", httpx.HandlerFunc(h.createPlan))
	mux.Handle("GET /v1/subscription-plans", httpx.HandlerFunc(h.listPlans))
	mux.Handle("GET /v1/subscription-plans/{id}", httpx.HandlerFunc(h.getPlan))
	mux.Handle("PATCH /v1/subscription-plans/{id}", httpx.HandlerFunc(h.updatePlan))
	mux.Handle("POST /v1/subscription-plans/{id}/archive", httpx.HandlerFunc(h.archivePlan))
	mux.Handle("POST /v1/subscription-plans/{id}/activate", httpx.HandlerFunc(h.activatePlan))
	mux.Handle("POST /v1/subscription-plans/{id}/deactivate", httpx.HandlerFunc(h.deactivatePlan))
	mux.Handle("GET /v1/subscription-plans/{id}/subscriptions", httpx.HandlerFunc(h.listPlanSubscriptions))

	// Subscriptions
	mux.Handle("POST /v1/subscriptions", httpx.HandlerFunc(h.createSubscription))
	mux.Handle("GET /v1/subscriptions", httpx.HandlerFunc(h.listSubscriptions))
	mux.Handle("GET /v1/subscriptions/{id}", httpx.HandlerFunc(h.getSubscription))
	mux.Handle("POST /v1/subscriptions/{id}/cancel", httpx.HandlerFunc(h.cancelSubscription))
	mux.Handle("POST /v1/subscriptions/{id}/pause", httpx.HandlerFunc(h.pauseSubscription))
	mux.Handle("POST /v1/subscriptions/{id}/resume", httpx.HandlerFunc(h.resumeSubscription))
	mux.Handle("POST /v1/subscriptions/{id}/change-plan", httpx.HandlerFunc(h.changePlan))
	mux.Handle("GET /v1/subscriptions/{id}/invoices", httpx.HandlerFunc(h.listSubscriptionInvoices))
	mux.Handle("GET /v1/subscriptions/{id}/events", httpx.HandlerFunc(h.listSubscriptionEvents))

	// Invoices
	mux.Handle("GET /v1/invoices", httpx.HandlerFunc(h.listInvoices))
	mux.Handle("GET /v1/invoices/{id}", httpx.HandlerFunc(h.getInvoice))
	mux.Handle("GET /v1/invoices/{id}/line-items", httpx.HandlerFunc(h.listInvoiceLineItems))
	mux.Handle("POST /v1/invoices/{id}/void", httpx.HandlerFunc(h.voidInvoice))

	// Billing visibility & merchant analytics
	mux.Handle("GET /v1/billing/cycles", httpx.HandlerFunc(h.listBillingCycles))
	mux.Handle("GET /v1/billing/cycles/{id}", httpx.HandlerFunc(h.getBillingCycle))
	mux.Handle("GET /v1/billing/attempts", httpx.HandlerFunc(h.listBillingAttempts))
	mux.Handle("GET /v1/billing/summary", httpx.HandlerFunc(h.getBillingSummary))

	// Admin & Ops controls
	mux.Handle("GET /v1/admin/billing/jobs", requireOps(httpx.HandlerFunc(h.listAdminJobs)))
	mux.Handle("GET /v1/admin/billing/jobs/{id}", requireOps(httpx.HandlerFunc(h.getAdminJob)))
	mux.Handle("POST /v1/admin/billing/jobs/{id}/retry", requireAdmin(httpx.HandlerFunc(h.adminRetryJob)))
	mux.Handle("GET /v1/admin/billing/health", requireOps(httpx.HandlerFunc(h.adminBillingHealth)))
	mux.Handle("GET /v1/admin/billing/reconciliation", requireOps(httpx.HandlerFunc(h.adminBillingReconciliation)))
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

func parseTimeBounds(r *http.Request) (*time.Time, *time.Time, error) {
	q := r.URL.Query()
	var from, to *time.Time
	var v apperr.ValidationError
	if s := strings.TrimSpace(q.Get("from")); s != "" {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			v.Add("from", "must be RFC3339")
		} else {
			u := t.UTC()
			from = &u
		}
	}
	if s := strings.TrimSpace(q.Get("to")); s != "" {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			v.Add("to", "must be RFC3339")
		} else {
			u := t.UTC()
			to = &u
		}
	}
	if err := v.Err(); err != nil {
		return nil, nil, err
	}
	return from, to, nil
}

func (h *Handler) createAuthorization(w http.ResponseWriter, r *http.Request) error {
	callerID, _, _ := callerCtx(r)
	var req CreateAuthorizationInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	if req.CustomerID == uuid.Nil {
		req.CustomerID = callerID
	}
	authz, err := h.svc.CreateAuthorization(r.Context(), callerID, req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusCreated, authz)
	return nil
}

func (h *Handler) listAuthorizations(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	merchID := callerID
	custID := uuid.Nil
	if strings.EqualFold(q.Get("view"), "customer") {
		merchID = uuid.Nil
		custID = callerID
	} else if cStr := strings.TrimSpace(q.Get("customer_id")); cStr != "" {
		if cid, err := uuid.Parse(cStr); err == nil {
			custID = cid
		}
	}
	if isOps && q.Get("all") == "true" {
		merchID = uuid.Nil
	}
	items, err := h.svc.ListAuthorizations(r.Context(), merchID, custID, q.Get("status"), limit)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"authorizations": items})
	return nil
}

func (h *Handler) getAuthorization(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrAuthorizationNotFound)
	if err != nil {
		return err
	}
	authz, err := h.svc.GetAuthorization(r.Context(), callerID, isOps, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, authz)
	return nil
}

func (h *Handler) revokeAuthorization(w http.ResponseWriter, r *http.Request) error {
	callerID, _, _ := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrAuthorizationNotFound)
	if err != nil {
		return err
	}
	authz, err := h.svc.RevokeAuthorization(r.Context(), callerID, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, authz)
	return nil
}

func (h *Handler) createRetryPolicy(w http.ResponseWriter, r *http.Request) error {
	callerID, isAdmin, _ := callerCtx(r)
	var req struct {
		Scope               string  `json:"scope,omitempty"`
		Name                string  `json:"name"`
		RetryOffsetsSeconds []int32 `json:"retry_offsets_seconds"`
		MaxRetries          int32   `json:"max_retries"`
		GracePeriodDays     int32   `json:"grace_period_days"`
		FinalAction         string  `json:"final_action"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	var merchID *uuid.UUID
	if req.Scope != "platform_default" {
		mid := callerID
		merchID = &mid
	}
	pol, err := h.svc.CreateRetryPolicy(r.Context(), callerID, isAdmin, merchID, req.Name, req.RetryOffsetsSeconds, req.MaxRetries, req.GracePeriodDays, req.FinalAction)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusCreated, pol)
	return nil
}

func (h *Handler) getActiveRetryPolicy(w http.ResponseWriter, r *http.Request) error {
	callerID, _, _ := callerCtx(r)
	row, err := h.svc.q().GetActiveRetryPolicy(r.Context(), &callerID)
	if err != nil {
		httpx.WriteJSON(w, r, http.StatusOK, DefaultRetryPolicy())
		return nil
	}
	httpx.WriteJSON(w, r, http.StatusOK, toRetryPolicy(row))
	return nil
}

func (h *Handler) createPlan(w http.ResponseWriter, r *http.Request) error {
	callerID, _, _ := callerCtx(r)
	var req CreatePlanInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	plan, price, err := h.svc.CreatePlan(r.Context(), callerID, req)
	if err != nil {
		return err
	}
	w.Header().Set("Location", "/v1/subscription-plans/"+plan.ID.String())
	httpx.WriteJSON(w, r, http.StatusCreated, map[string]any{
		"plan":          plan,
		"price_version": price,
	})
	return nil
}

func (h *Handler) listPlans(w http.ResponseWriter, r *http.Request) error {
	callerID, _, _ := callerCtx(r)
	q := r.URL.Query()
	limit, err := httpx.QueryInt(r, "limit", 20)
	if err != nil {
		return err
	}
	items, next, err := h.svc.ListPlans(r.Context(), callerID, q.Get("status"), q.Get("currency"), q.Get("cursor"), limit)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"plans": items, "next_cursor": next})
	return nil
}

func (h *Handler) getPlan(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrPlanNotFound)
	if err != nil {
		return err
	}
	plan, prices, err := h.svc.GetPlan(r.Context(), callerID, isOps, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"plan": plan, "price_versions": prices})
	return nil
}

func (h *Handler) updatePlan(w http.ResponseWriter, r *http.Request) error {
	callerID, _, _ := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrPlanNotFound)
	if err != nil {
		return err
	}
	var req UpdatePlanInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	plan, newPrice, err := h.svc.UpdatePlan(r.Context(), callerID, id, req)
	if err != nil {
		return err
	}
	resp := map[string]any{"plan": plan}
	if newPrice != nil {
		resp["new_price_version"] = newPrice
	}
	httpx.WriteJSON(w, r, http.StatusOK, resp)
	return nil
}

func (h *Handler) archivePlan(w http.ResponseWriter, r *http.Request) error {
	callerID, _, _ := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrPlanNotFound)
	if err != nil {
		return err
	}
	plan, err := h.svc.ArchivePlan(r.Context(), callerID, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, plan)
	return nil
}

func (h *Handler) activatePlan(w http.ResponseWriter, r *http.Request) error {
	callerID, _, _ := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrPlanNotFound)
	if err != nil {
		return err
	}
	plan, err := h.svc.ActivatePlan(r.Context(), callerID, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, plan)
	return nil
}

func (h *Handler) deactivatePlan(w http.ResponseWriter, r *http.Request) error {
	callerID, _, _ := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrPlanNotFound)
	if err != nil {
		return err
	}
	plan, err := h.svc.DeactivatePlan(r.Context(), callerID, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, plan)
	return nil
}

func (h *Handler) listPlanSubscriptions(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrPlanNotFound)
	if err != nil {
		return err
	}
	if _, _, err := h.svc.GetPlan(r.Context(), callerID, isOps, id); err != nil {
		return err
	}
	q := r.URL.Query()
	limit, err := httpx.QueryInt(r, "limit", 20)
	if err != nil {
		return err
	}
	items, next, err := h.svc.ListSubscriptions(r.Context(), callerID, isOps, SubscriptionsFilter{
		PlanID: &id,
		Status: q.Get("status"),
		Cursor: q.Get("cursor"),
		Limit:  limit,
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"subscriptions": items, "next_cursor": next})
	return nil
}

func (h *Handler) createSubscription(w http.ResponseWriter, r *http.Request) error {
	callerID, _, _ := callerCtx(r)
	key := r.Header.Get(idempotency.KeyHeader)
	if key == "" || len(key) > 255 {
		return idempotency.ErrKeyRequired
	}
	var req CreateSubscriptionInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	detail, replayed, err := h.svc.CreateSubscription(r.Context(), callerID, key, req)
	if err != nil {
		return err
	}
	if replayed {
		w.Header().Set(idempotency.ReplayedHeader, "true")
	}
	w.Header().Set("Location", "/v1/subscriptions/"+detail.Subscription.ID.String())
	httpx.WriteJSON(w, r, http.StatusCreated, detail)
	return nil
}

func (h *Handler) listSubscriptions(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	q := r.URL.Query()
	limit, err := httpx.QueryInt(r, "limit", 20)
	if err != nil {
		return err
	}
	var planID, custID *uuid.UUID
	if pStr := strings.TrimSpace(q.Get("plan_id")); pStr != "" {
		if id, pErr := uuid.Parse(pStr); pErr == nil {
			planID = &id
		}
	}
	if cStr := strings.TrimSpace(q.Get("customer_id")); cStr != "" {
		if id, cErr := uuid.Parse(cStr); cErr == nil {
			custID = &id
		}
	}
	items, next, err := h.svc.ListSubscriptions(r.Context(), callerID, isOps, SubscriptionsFilter{
		PlanID:     planID,
		CustomerID: custID,
		Status:     q.Get("status"),
		Cursor:     q.Get("cursor"),
		Limit:      limit,
		AsCustomer: strings.EqualFold(q.Get("view"), "customer"),
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"subscriptions": items, "next_cursor": next})
	return nil
}

func (h *Handler) getSubscription(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrSubscriptionNotFound)
	if err != nil {
		return err
	}
	sub, err := h.svc.GetSubscription(r.Context(), callerID, isOps, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, sub)
	return nil
}

func (h *Handler) cancelSubscription(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrSubscriptionNotFound)
	if err != nil {
		return err
	}
	var req struct {
		Immediate bool   `json:"immediate"`
		Reason    string `json:"reason"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	sub, err := h.svc.CancelSubscription(approval.WithIdempotencyKey(r.Context(), r.Header.Get(idempotency.KeyHeader)), callerID, isOps, id, req.Immediate, req.Reason)
	if err != nil {
		if ar, ok := approval.IsApprovalRequired(err); ok {
			return approval.WriteApprovalRequired(w, r, ar)
		}
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, sub)
	return nil
}

func (h *Handler) pauseSubscription(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrSubscriptionNotFound)
	if err != nil {
		return err
	}
	var req struct {
		Reason string `json:"reason"`
	}
	_ = httpx.DecodeJSON(w, r, &req)
	sub, err := h.svc.PauseSubscription(r.Context(), callerID, isOps, id, req.Reason)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, sub)
	return nil
}

func (h *Handler) resumeSubscription(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrSubscriptionNotFound)
	if err != nil {
		return err
	}
	sub, err := h.svc.ResumeSubscription(r.Context(), callerID, isOps, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, sub)
	return nil
}

func (h *Handler) changePlan(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrSubscriptionNotFound)
	if err != nil {
		return err
	}
	var req ChangePlanInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	res, err := h.svc.ChangePlan(approval.WithIdempotencyKey(r.Context(), r.Header.Get(idempotency.KeyHeader)), callerID, isOps, id, req)
	if err != nil {
		if ar, ok := approval.IsApprovalRequired(err); ok {
			return approval.WriteApprovalRequired(w, r, ar)
		}
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) listSubscriptionInvoices(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrSubscriptionNotFound)
	if err != nil {
		return err
	}
	sub, err := h.svc.GetSubscription(r.Context(), callerID, isOps, id)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	limit, err := httpx.QueryInt(r, "limit", 20)
	if err != nil {
		return err
	}
	asCust := sub.CustomerID == callerID && sub.MerchantID != callerID && !isOps
	items, next, err := h.svc.ListInvoices(r.Context(), callerID, isOps, InvoicesFilter{
		SubscriptionID: &id,
		Status:         q.Get("status"),
		Cursor:         q.Get("cursor"),
		Limit:          limit,
		AsCustomer:     asCust,
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"invoices": items, "next_cursor": next})
	return nil
}

func (h *Handler) listSubscriptionEvents(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrSubscriptionNotFound)
	if err != nil {
		return err
	}
	events, err := h.svc.ListSubscriptionEvents(r.Context(), callerID, isOps, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"events": events})
	return nil
}

func (h *Handler) listInvoices(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	q := r.URL.Query()
	limit, err := httpx.QueryInt(r, "limit", 20)
	if err != nil {
		return err
	}
	from, to, err := parseTimeBounds(r)
	if err != nil {
		return err
	}
	var subID, custID *uuid.UUID
	if s := strings.TrimSpace(q.Get("subscription_id")); s != "" {
		if id, pErr := uuid.Parse(s); pErr == nil {
			subID = &id
		}
	}
	if s := strings.TrimSpace(q.Get("customer_id")); s != "" {
		if id, cErr := uuid.Parse(s); cErr == nil {
			custID = &id
		}
	}
	items, next, err := h.svc.ListInvoices(r.Context(), callerID, isOps, InvoicesFilter{
		SubscriptionID: subID,
		CustomerID:     custID,
		Status:         q.Get("status"),
		From:           from,
		To:             to,
		Cursor:         q.Get("cursor"),
		Limit:          limit,
		AsCustomer:     strings.EqualFold(q.Get("view"), "customer"),
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"invoices": items, "next_cursor": next})
	return nil
}

func (h *Handler) getInvoice(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrInvoiceNotFound)
	if err != nil {
		return err
	}
	inv, items, err := h.svc.GetInvoice(r.Context(), callerID, isOps, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"invoice": inv, "line_items": items})
	return nil
}

func (h *Handler) listInvoiceLineItems(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrInvoiceNotFound)
	if err != nil {
		return err
	}
	items, err := h.svc.ListInvoiceLineItems(r.Context(), callerID, isOps, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"line_items": items})
	return nil
}

func (h *Handler) voidInvoice(w http.ResponseWriter, r *http.Request) error {
	callerID, isAdmin, _ := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrInvoiceNotFound)
	if err != nil {
		return err
	}
	var req struct {
		Reason string `json:"reason"`
	}
	_ = httpx.DecodeJSON(w, r, &req)
	inv, err := h.svc.VoidInvoice(r.Context(), callerID, isAdmin, id, req.Reason)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, inv)
	return nil
}

func (h *Handler) listBillingCycles(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	q := r.URL.Query()
	limit, err := httpx.QueryInt(r, "limit", 20)
	if err != nil {
		return err
	}
	from, to, err := parseTimeBounds(r)
	if err != nil {
		return err
	}
	var subID *uuid.UUID
	if s := strings.TrimSpace(q.Get("subscription_id")); s != "" {
		if id, pErr := uuid.Parse(s); pErr == nil {
			subID = &id
		}
	}
	items, next, err := h.svc.ListBillingCycles(r.Context(), callerID, isOps, subID, q.Get("status"), from, to, q.Get("cursor"), limit)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"cycles": items, "next_cursor": next})
	return nil
}

func (h *Handler) getBillingCycle(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrCycleNotFound)
	if err != nil {
		return err
	}
	cyc, err := h.svc.GetBillingCycle(r.Context(), callerID, isOps, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, cyc)
	return nil
}

func (h *Handler) listBillingAttempts(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	q := r.URL.Query()
	limit, err := httpx.QueryInt(r, "limit", 50)
	if err != nil {
		return err
	}
	var cycID *uuid.UUID
	if s := strings.TrimSpace(q.Get("billing_cycle_id")); s != "" {
		if id, cErr := uuid.Parse(s); cErr == nil {
			cycID = &id
		}
	}
	items, err := h.svc.ListBillingAttempts(r.Context(), callerID, isOps, cycID, q.Get("outcome"), limit)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"attempts": items})
	return nil
}

func (h *Handler) getBillingSummary(w http.ResponseWriter, r *http.Request) error {
	callerID, _, isOps := callerCtx(r)
	targetMerchant := callerID
	if isOps {
		if mStr := strings.TrimSpace(r.URL.Query().Get("merchant_id")); mStr != "" {
			if mid, err := uuid.Parse(mStr); err == nil {
				targetMerchant = mid
			}
		}
	}
	sum, err := h.svc.GetBillingSummary(r.Context(), targetMerchant, isOps)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, sum)
	return nil
}

func (h *Handler) listAdminJobs(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	var mid *uuid.UUID
	if s := strings.TrimSpace(q.Get("merchant_id")); s != "" {
		if id, err := uuid.Parse(s); err == nil {
			mid = &id
		}
	}
	jobs, err := h.svc.ListAdminBillingJobs(r.Context(), mid, q.Get("status"), limit)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"jobs": jobs})
	return nil
}

func (h *Handler) getAdminJob(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUIDParam(r, "id", ErrJobNotFound)
	if err != nil {
		return err
	}
	job, err := h.svc.GetAdminBillingJob(r.Context(), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, job)
	return nil
}

func (h *Handler) adminRetryJob(w http.ResponseWriter, r *http.Request) error {
	callerID, _, _ := callerCtx(r)
	id, err := parseUUIDParam(r, "id", ErrJobNotFound)
	if err != nil {
		return err
	}
	job, err := h.svc.AdminRetryJob(r.Context(), callerID, id)
	if err != nil {
		if errors.Is(err, ErrCycleSettledOrActive) {
			return err
		}
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, job)
	return nil
}

func (h *Handler) adminBillingHealth(w http.ResponseWriter, r *http.Request) error {
	res, err := h.svc.AdminBillingHealth(r.Context())
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) adminBillingReconciliation(w http.ResponseWriter, r *http.Request) error {
	res, err := h.svc.AdminBillingReconciliation(r.Context())
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}
