package routing

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/fiston-user/payments/internal/platform/httpx"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/google/uuid"
)

// Handler exposes Smart Routing administration, policy, health, metrics, and decision APIs.
type Handler struct {
	svc *Service
}

// NewHandler creates a routing HTTP Handler.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// RegisterAuthenticated registers all routing endpoints onto an authenticated ServeMux
// (mounted behind verifier.Require). Platform mutations strictly enforce admin role,
// operational reads enforce admin or reviewer, and merchant policy/decision queries
// enforce tenant isolation.
func (h *Handler) RegisterAuthenticated(mux *http.ServeMux) {
	requireOps := authn.RequireAnyRole("admin", "reviewer")
	requireAdmin := authn.RequireRole("admin")

	mux.Handle("GET /v1/providers", requireOps(httpx.HandlerFunc(h.listProviders)))
	mux.Handle("GET /v1/providers/{id}", requireOps(httpx.HandlerFunc(h.getProvider)))
	mux.Handle("GET /v1/providers/{id}/health", requireOps(httpx.HandlerFunc(h.getProviderHealth)))
	mux.Handle("GET /v1/providers/{id}/metrics", requireOps(httpx.HandlerFunc(h.getProviderMetrics)))
	mux.Handle("GET /v1/providers/{id}/attempts", requireOps(httpx.HandlerFunc(h.listProviderAttempts)))
	mux.Handle("GET /v1/providers/{id}/fee-schedules", requireOps(httpx.HandlerFunc(h.listFeeSchedules)))

	mux.Handle("POST /v1/providers/{id}/enable", requireAdmin(httpx.HandlerFunc(h.enableProvider)))
	mux.Handle("POST /v1/providers/{id}/disable", requireAdmin(httpx.HandlerFunc(h.disableProvider)))
	mux.Handle("PUT /v1/providers/{id}/capabilities", requireAdmin(httpx.HandlerFunc(h.updateCapabilities)))
	mux.Handle("PUT /v1/providers/{id}/circuit-breaker", requireAdmin(httpx.HandlerFunc(h.configureCircuit)))
	mux.Handle("POST /v1/providers/{id}/circuit-breaker/reset", requireAdmin(httpx.HandlerFunc(h.resetCircuit)))
	mux.Handle("POST /v1/providers/{id}/fee-schedules", requireAdmin(httpx.HandlerFunc(h.setFeeSchedule)))
	mux.Handle("POST /v1/providers/{id}/accounts", requireAdmin(httpx.HandlerFunc(h.upsertMerchantAccount)))

	mux.Handle("POST /v1/routing/policies", httpx.HandlerFunc(h.createPolicy))
	mux.Handle("GET /v1/routing/policies", httpx.HandlerFunc(h.listPolicies))
	mux.Handle("GET /v1/routing/policies/{id}", httpx.HandlerFunc(h.getPolicy))
	mux.Handle("PATCH /v1/routing/policies/{id}", httpx.HandlerFunc(h.updatePolicy))
	mux.Handle("POST /v1/routing/policies/{id}/activate", httpx.HandlerFunc(h.activatePolicy))
	mux.Handle("POST /v1/routing/policies/{id}/deactivate", httpx.HandlerFunc(h.deactivatePolicy))
	mux.Handle("GET /v1/routing/policies/{id}/versions", httpx.HandlerFunc(h.listPolicyVersions))
	mux.Handle("GET /v1/routing/policies/{id}/distribution", httpx.HandlerFunc(h.getPolicyDistribution))

	mux.Handle("GET /v1/routing/analytics", httpx.HandlerFunc(h.getRoutingAnalytics))
	mux.Handle("GET /v1/routing/decisions", httpx.HandlerFunc(h.listDecisions))
	mux.Handle("GET /v1/routing/decisions/{id}", httpx.HandlerFunc(h.getDecision))
	mux.Handle("GET /v1/payments/{id}/routing", httpx.HandlerFunc(h.getPaymentRouting))
}

func callerInfo(r *http.Request) (uuid.UUID, bool, bool) {
	u, _ := authn.UserFromContext(r.Context())
	isAdmin := authn.HasRole(r.Context(), "admin")
	isReviewer := authn.HasRole(r.Context(), "reviewer")
	return u.ID, isAdmin, isAdmin || isReviewer
}

func (h *Handler) listProviders(w http.ResponseWriter, r *http.Request) error {
	items, err := h.svc.ListProviderSummaries(r.Context())
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"providers": items})
	return nil
}

func (h *Handler) getProvider(w http.ResponseWriter, r *http.Request) error {
	code, err := h.svc.ResolveProviderCode(r.Context(), r.PathValue("id"))
	if err != nil {
		return h.mapNotFound(err)
	}
	detail, err := h.svc.GetProviderDetail(r.Context(), code)
	if err != nil {
		return h.mapNotFound(err)
	}
	httpx.WriteJSON(w, r, http.StatusOK, detail)
	return nil
}

func (h *Handler) getProviderHealth(w http.ResponseWriter, r *http.Request) error {
	code, err := h.svc.ResolveProviderCode(r.Context(), r.PathValue("id"))
	if err != nil {
		return h.mapNotFound(err)
	}
	sum, err := h.svc.GetProviderSummary(r.Context(), code)
	if err != nil {
		return h.mapNotFound(err)
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{
		"provider_code": code,
		"enabled":       sum.Capabilities.Enabled,
		"environment":   sum.Capabilities.Environment,
		"circuit":       sum.Circuit,
		"metrics":       sum.Metrics,
	})
	return nil
}

func (h *Handler) getProviderMetrics(w http.ResponseWriter, r *http.Request) error {
	code, err := h.svc.ResolveProviderCode(r.Context(), r.PathValue("id"))
	if err != nil {
		return h.mapNotFound(err)
	}
	res, err := h.svc.GetProviderMetrics(r.Context(), code)
	if err != nil {
		return h.mapNotFound(err)
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) listProviderAttempts(w http.ResponseWriter, r *http.Request) error {
	code, err := h.svc.ResolveProviderCode(r.Context(), r.PathValue("id"))
	if err != nil {
		return h.mapNotFound(err)
	}
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	from, to, err := parseTimeBounds(r)
	if err != nil {
		return err
	}
	items, err := h.svc.ListProviderAttempts(r.Context(), code, q.Get("status"), from, to, limit)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"provider_code": code, "attempts": items})
	return nil
}

func (h *Handler) enableProvider(w http.ResponseWriter, r *http.Request) error {
	return h.toggleProvider(w, r, true)
}

func (h *Handler) disableProvider(w http.ResponseWriter, r *http.Request) error {
	return h.toggleProvider(w, r, false)
}

func (h *Handler) toggleProvider(w http.ResponseWriter, r *http.Request, enabled bool) error {
	code, err := h.svc.ResolveProviderCode(r.Context(), r.PathValue("id"))
	if err != nil {
		return h.mapNotFound(err)
	}
	callerID, _, _ := callerInfo(r)
	caps, err := h.svc.SetProviderEnabled(r.Context(), callerID.String(), code, enabled)
	if err != nil {
		return h.mapNotFound(err)
	}
	httpx.WriteJSON(w, r, http.StatusOK, caps)
	return nil
}

func (h *Handler) updateCapabilities(w http.ResponseWriter, r *http.Request) error {
	code, err := h.svc.ResolveProviderCode(r.Context(), r.PathValue("id"))
	if err != nil {
		return h.mapNotFound(err)
	}
	var req UpdateProviderCapabilitiesInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	callerID, _, _ := callerInfo(r)
	caps, err := h.svc.UpdateCapabilities(r.Context(), callerID.String(), code, req)
	if err != nil {
		return h.mapNotFound(err)
	}
	httpx.WriteJSON(w, r, http.StatusOK, caps)
	return nil
}

type configureCircuitRequest struct {
	FailureThreshold         int    `json:"failure_threshold"`
	FailureWindow            string `json:"failure_window"`
	OpenDuration             string `json:"open_duration"`
	HalfOpenMaxProbes        int    `json:"half_open_max_probes"`
	RecoverySuccessThreshold int    `json:"recovery_success_threshold"`
}

func (h *Handler) configureCircuit(w http.ResponseWriter, r *http.Request) error {
	code, err := h.svc.ResolveProviderCode(r.Context(), r.PathValue("id"))
	if err != nil {
		return h.mapNotFound(err)
	}
	var req configureCircuitRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	cfg := DefaultCircuitConfig()
	var v apperr.ValidationError
	if req.FailureThreshold != 0 {
		if req.FailureThreshold < 2 || req.FailureThreshold > 100 {
			v.Add("failure_threshold", "must be between 2 and 100")
		}
		cfg.FailureThreshold = req.FailureThreshold
	}
	if req.FailureWindow != "" {
		d, err := time.ParseDuration(req.FailureWindow)
		if err != nil || d < 5*time.Second || d > 24*time.Hour {
			v.Add("failure_window", "must be a valid Go duration between 5s and 24h")
		} else {
			cfg.FailureWindow = d
		}
	}
	if req.OpenDuration != "" {
		d, err := time.ParseDuration(req.OpenDuration)
		if err != nil || d < 5*time.Second || d > time.Hour {
			v.Add("open_duration", "must be a valid Go duration between 5s and 1h")
		} else {
			cfg.OpenDuration = d
		}
	}
	if req.HalfOpenMaxProbes != 0 {
		if req.HalfOpenMaxProbes < 1 || req.HalfOpenMaxProbes > 10 {
			v.Add("half_open_max_probes", "must be between 1 and 10")
		}
		cfg.HalfOpenMaxProbes = req.HalfOpenMaxProbes
	}
	if req.RecoverySuccessThreshold != 0 {
		if req.RecoverySuccessThreshold < 1 || req.RecoverySuccessThreshold > cfg.HalfOpenMaxProbes {
			v.Add("recovery_success_threshold", "must be between 1 and half_open_max_probes")
		}
		cfg.RecoverySuccessThreshold = req.RecoverySuccessThreshold
	}
	if err := v.Err(); err != nil {
		return err
	}
	callerID, _, _ := callerInfo(r)
	saved, err := h.svc.ConfigureCircuit(r.Context(), callerID.String(), code, cfg)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, saved)
	return nil
}

func (h *Handler) resetCircuit(w http.ResponseWriter, r *http.Request) error {
	code, err := h.svc.ResolveProviderCode(r.Context(), r.PathValue("id"))
	if err != nil {
		return h.mapNotFound(err)
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if err := decodeOptionalJSON(w, r, &req); err != nil {
		return err
	}
	callerID, _, _ := callerInfo(r)
	snap, err := h.svc.ResetCircuit(r.Context(), callerID.String(), code, req.Reason)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, snap)
	return nil
}

func (h *Handler) listFeeSchedules(w http.ResponseWriter, r *http.Request) error {
	code, err := h.svc.ResolveProviderCode(r.Context(), r.PathValue("id"))
	if err != nil {
		return h.mapNotFound(err)
	}
	if h.svc.pool == nil {
		httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"fee_schedules": []any{}})
		return nil
	}
	rows, err := h.svc.store.q().ListProviderFeeSchedules(r.Context(), code)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"provider_code": code, "fee_schedules": rows})
	return nil
}

func (h *Handler) setFeeSchedule(w http.ResponseWriter, r *http.Request) error {
	code, err := h.svc.ResolveProviderCode(r.Context(), r.PathValue("id"))
	if err != nil {
		return h.mapNotFound(err)
	}
	var req FeeScheduleInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	var v apperr.ValidationError
	if len(strings.TrimSpace(req.Currency)) != 3 {
		v.Add("currency", "must be 3-letter ISO currency code")
	}
	if strings.TrimSpace(req.PaymentMethod) == "" {
		v.Add("payment_method", "is required")
	}
	if req.PercentageBps < 0 || req.PercentageBps > 10000 {
		v.Add("percentage_bps", "must be between 0 and 10000")
	}
	if req.FixedFee < 0 {
		v.Add("fixed_fee", "must be >= 0")
	}
	if err := v.Err(); err != nil {
		return err
	}
	callerID, _, _ := callerInfo(r)
	created, err := h.svc.Store().SetFeeSchedule(r.Context(), code, callerID.String(), req)
	if err != nil {
		return h.mapNotFound(err)
	}
	httpx.WriteJSON(w, r, http.StatusCreated, created)
	return nil
}

func (h *Handler) upsertMerchantAccount(w http.ResponseWriter, r *http.Request) error {
	code, err := h.svc.ResolveProviderCode(r.Context(), r.PathValue("id"))
	if err != nil {
		return h.mapNotFound(err)
	}
	var req UpsertMerchantAccountInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	callerID, _, _ := callerInfo(r)
	acct, err := h.svc.UpsertMerchantAccount(r.Context(), callerID.String(), code, req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, acct)
	return nil
}

func (h *Handler) createPolicy(w http.ResponseWriter, r *http.Request) error {
	callerID, isAdmin, _ := callerInfo(r)
	var req CreatePolicyInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	created, err := h.svc.CreatePolicy(r.Context(), callerID, isAdmin, req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusCreated, created)
	return nil
}

func (h *Handler) listPolicies(w http.ResponseWriter, r *http.Request) error {
	callerID, _, canViewAll := callerInfo(r)
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	activeOnly := q.Get("active") == "true"
	var filterMerchant *uuid.UUID
	if midStr := strings.TrimSpace(q.Get("merchant_id")); midStr != "" {
		id, err := uuid.Parse(midStr)
		if err != nil {
			var v apperr.ValidationError
			v.Add("merchant_id", "must be a valid UUID")
			return v.Err()
		}
		filterMerchant = &id
	}
	items, err := h.svc.ListPolicies(r.Context(), callerID, canViewAll, q.Get("scope"), activeOnly, filterMerchant, limit)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"policies": items})
	return nil
}

func (h *Handler) getPolicy(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUIDParam(r, "id", ErrPolicyNotFound)
	if err != nil {
		return err
	}
	callerID, _, canViewAll := callerInfo(r)
	p, err := h.svc.GetPolicy(r.Context(), callerID, canViewAll, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, p)
	return nil
}

func (h *Handler) updatePolicy(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUIDParam(r, "id", ErrPolicyNotFound)
	if err != nil {
		return err
	}
	var req UpdatePolicyInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	callerID, isAdmin, _ := callerInfo(r)
	updated, err := h.svc.UpdatePolicy(r.Context(), callerID, isAdmin, id, req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, updated)
	return nil
}

func (h *Handler) activatePolicy(w http.ResponseWriter, r *http.Request) error {
	return h.setPolicyActivation(w, r, true)
}

func (h *Handler) deactivatePolicy(w http.ResponseWriter, r *http.Request) error {
	return h.setPolicyActivation(w, r, false)
}

func (h *Handler) setPolicyActivation(w http.ResponseWriter, r *http.Request, active bool) error {
	id, err := parseUUIDParam(r, "id", ErrPolicyNotFound)
	if err != nil {
		return err
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if err := decodeOptionalJSON(w, r, &req); err != nil {
		return err
	}
	callerID, isAdmin, _ := callerInfo(r)
	p, err := h.svc.ActivatePolicy(r.Context(), callerID, isAdmin, id, active, req.Reason)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, p)
	return nil
}

func (h *Handler) getPolicyDistribution(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUIDParam(r, "id", ErrPolicyNotFound)
	if err != nil {
		return err
	}
	from, to, err := parseTimeBounds(r)
	if err != nil {
		return err
	}
	callerID, _, canViewAll := callerInfo(r)
	res, err := h.svc.GetPolicyDistribution(r.Context(), callerID, canViewAll, id, from, to)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) getRoutingAnalytics(w http.ResponseWriter, r *http.Request) error {
	callerID, _, canViewAll := callerInfo(r)
	from, to, err := parseTimeBounds(r)
	if err != nil {
		return err
	}
	var filterMerchant *uuid.UUID
	if midStr := strings.TrimSpace(r.URL.Query().Get("merchant_id")); midStr != "" {
		id, err := uuid.Parse(midStr)
		if err != nil {
			var v apperr.ValidationError
			v.Add("merchant_id", "must be a valid UUID")
			return v.Err()
		}
		filterMerchant = &id
	}
	res, err := h.svc.GetRoutingAnalytics(r.Context(), callerID, canViewAll, filterMerchant, from, to)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) listPolicyVersions(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUIDParam(r, "id", ErrPolicyNotFound)
	if err != nil {
		return err
	}
	callerID, _, canViewAll := callerInfo(r)
	vers, err := h.svc.ListPolicyVersions(r.Context(), callerID, canViewAll, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"policy_id": id, "versions": vers})
	return nil
}

func (h *Handler) listDecisions(w http.ResponseWriter, r *http.Request) error {
	callerID, _, canViewAll := callerInfo(r)
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	from, to, err := parseTimeBounds(r)
	if err != nil {
		return err
	}
	var filterMerchant *uuid.UUID
	if midStr := strings.TrimSpace(q.Get("merchant_id")); midStr != "" {
		id, err := uuid.Parse(midStr)
		if err != nil {
			var v apperr.ValidationError
			v.Add("merchant_id", "must be a valid UUID")
			return v.Err()
		}
		filterMerchant = &id
	}
	page, err := h.svc.ListDecisions(r.Context(), callerID, canViewAll, DecisionsFilter{
		MerchantID:   filterMerchant,
		ProviderCode: q.Get("provider"),
		Strategy:     q.Get("strategy"),
		From:         from,
		To:           to,
		Cursor:       q.Get("cursor"),
		Limit:        limit,
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, page)
	return nil
}

func (h *Handler) getDecision(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUIDParam(r, "id", ErrDecisionNotFound)
	if err != nil {
		return err
	}
	callerID, _, canViewAll := callerInfo(r)
	d, err := h.svc.GetDecision(r.Context(), callerID, canViewAll, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, d)
	return nil
}

func (h *Handler) getPaymentRouting(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUIDParam(r, "id", fmt.Errorf("payment %w", apperr.ErrNotFound))
	if err != nil {
		return err
	}
	callerID, _, canViewAll := callerInfo(r)
	res, err := h.svc.GetPaymentRouting(r.Context(), callerID, canViewAll, id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body == nil || r.ContentLength == 0 {
		return nil
	}
	err := httpx.DecodeJSON(w, r, dst)
	if err != nil && !errors.Is(err, io.EOF) && !strings.Contains(err.Error(), "body must not be empty") {
		return err
	}
	return nil
}

func (h *Handler) mapNotFound(err error) error {
	if err == provider.ErrProviderNotFound {
		return fmt.Errorf("provider %w", apperr.ErrNotFound)
	}
	return err
}

func parseUUIDParam(r *http.Request, name string, notFoundErr error) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue(name))
	if err != nil || id == uuid.Nil {
		return uuid.Nil, notFoundErr
	}
	return id, nil
}

func parseTimeBounds(r *http.Request) (*time.Time, *time.Time, error) {
	q := r.URL.Query()
	var fromPtr, toPtr *time.Time
	var v apperr.ValidationError
	if s := strings.TrimSpace(q.Get("from")); s != "" {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			v.Add("from", "must be RFC3339")
		} else {
			fromPtr = &t
		}
	}
	if s := strings.TrimSpace(q.Get("to")); s != "" {
		t, err := time.Parse(time.RFC3339, s)
		if err != nil {
			v.Add("to", "must be RFC3339")
		} else {
			toPtr = &t
		}
	}
	if err := v.Err(); err != nil {
		return nil, nil, err
	}
	return fromPtr, toPtr, nil
}
