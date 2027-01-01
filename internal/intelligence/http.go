package intelligence

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/fiston-user/payments/internal/platform/httpx"
	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Handler exposes Milestone 9 Financial Intelligence REST endpoints behind verifier.Require.
type Handler struct {
	svc *Service
}

// NewHandler constructs an HTTP Handler for the Financial Intelligence domain.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// RegisterAuthenticated registers all /v1 Financial Intelligence endpoints.
// Note: GET /v1/analytics/payments remains owned by internal/checkout without conflict.
func (h *Handler) RegisterAuthenticated(mux *http.ServeMux) {
	requireOps := authn.RequireAnyRole("admin", "reviewer")

	// Analytics & reporting endpoints
	mux.Handle("GET /v1/analytics/overview", httpx.HandlerFunc(h.overview))
	mux.Handle("GET /v1/analytics/cash-flow", httpx.HandlerFunc(h.cashFlow))
	mux.Handle("GET /v1/analytics/transactions", httpx.HandlerFunc(h.transactions))
	mux.Handle("GET /v1/analytics/spending", httpx.HandlerFunc(h.spending))
	mux.Handle("GET /v1/analytics/income", httpx.HandlerFunc(h.income))
	mux.Handle("GET /v1/analytics/categories", httpx.HandlerFunc(h.categoriesAnalytics))
	mux.Handle("GET /v1/analytics/trends", httpx.HandlerFunc(h.trends))
	mux.Handle("GET /v1/analytics/comparison", httpx.HandlerFunc(h.comparison))
	mux.Handle("GET /v1/analytics/fees", httpx.HandlerFunc(h.fees))
	mux.Handle("GET /v1/analytics/refunds", httpx.HandlerFunc(h.refunds))
	mux.Handle("GET /v1/analytics/export", httpx.HandlerFunc(h.export))
	mux.Handle("GET /v1/analytics/preferences", httpx.HandlerFunc(h.getPreferences))
	mux.Handle("PUT /v1/analytics/preferences", httpx.HandlerFunc(h.updatePreferences))

	// Categories
	mux.Handle("GET /v1/categories", httpx.HandlerFunc(h.listCategories))
	mux.Handle("POST /v1/categories", httpx.HandlerFunc(h.createCategory))
	mux.Handle("GET /v1/categories/{id}", httpx.HandlerFunc(h.getCategory))
	mux.Handle("PATCH /v1/categories/{id}", httpx.HandlerFunc(h.updateCategory))
	mux.Handle("DELETE /v1/categories/{id}", httpx.HandlerFunc(h.archiveCategory))

	// Transaction categorization & rules
	mux.Handle("GET /v1/transactions/{id}/category", httpx.HandlerFunc(h.getTxCategory))
	mux.Handle("PUT /v1/transactions/{id}/category", httpx.HandlerFunc(h.overrideTxCategory))
	mux.Handle("GET /v1/categorization/rules", httpx.HandlerFunc(h.listRules))
	mux.Handle("POST /v1/categorization/rules", httpx.HandlerFunc(h.createRule))
	mux.Handle("PATCH /v1/categorization/rules/{id}", httpx.HandlerFunc(h.updateRule))
	mux.Handle("DELETE /v1/categorization/rules/{id}", httpx.HandlerFunc(h.deactivateRule))

	// Budgets
	mux.Handle("POST /v1/budgets", httpx.HandlerFunc(h.createBudget))
	mux.Handle("GET /v1/budgets", httpx.HandlerFunc(h.listBudgets))
	mux.Handle("GET /v1/budgets/{id}", httpx.HandlerFunc(h.getBudget))
	mux.Handle("PATCH /v1/budgets/{id}", httpx.HandlerFunc(h.updateBudget))
	mux.Handle("POST /v1/budgets/{id}/pause", httpx.HandlerFunc(h.pauseBudget))
	mux.Handle("POST /v1/budgets/{id}/resume", httpx.HandlerFunc(h.resumeBudget))
	mux.Handle("POST /v1/budgets/{id}/archive", httpx.HandlerFunc(h.archiveBudget))
	mux.Handle("GET /v1/budgets/{id}/progress", httpx.HandlerFunc(h.budgetProgress))
	mux.Handle("GET /v1/budgets/{id}/history", httpx.HandlerFunc(h.budgetHistory))

	// Savings goals
	mux.Handle("POST /v1/savings-goals", httpx.HandlerFunc(h.createGoal))
	mux.Handle("GET /v1/savings-goals", httpx.HandlerFunc(h.listGoals))
	mux.Handle("GET /v1/savings-goals/{id}", httpx.HandlerFunc(h.getGoal))
	mux.Handle("PATCH /v1/savings-goals/{id}", httpx.HandlerFunc(h.updateGoal))
	mux.Handle("POST /v1/savings-goals/{id}/contributions", httpx.HandlerFunc(h.contributeGoal))
	mux.Handle("GET /v1/savings-goals/{id}/contributions", httpx.HandlerFunc(h.listGoalContributions))
	mux.Handle("POST /v1/savings-goals/{id}/pause", httpx.HandlerFunc(h.pauseGoal))
	mux.Handle("POST /v1/savings-goals/{id}/resume", httpx.HandlerFunc(h.resumeGoal))
	mux.Handle("POST /v1/savings-goals/{id}/complete", httpx.HandlerFunc(h.completeGoal))
	mux.Handle("POST /v1/savings-goals/{id}/cancel", httpx.HandlerFunc(h.cancelGoal))

	// Backfill & analytics reconciliation operations (ops/admin restricted)
	mux.Handle("POST /v1/admin/analytics/backfill", requireOps(httpx.HandlerFunc(h.startBackfill)))
	mux.Handle("GET /v1/admin/analytics/backfill", requireOps(httpx.HandlerFunc(h.listBackfills)))
	mux.Handle("GET /v1/admin/analytics/backfill/{id}", requireOps(httpx.HandlerFunc(h.getBackfill)))
	mux.Handle("POST /v1/admin/analytics/backfill/{id}/resume", requireOps(httpx.HandlerFunc(h.resumeBackfill)))
	mux.Handle("POST /v1/admin/analytics/reconcile", requireOps(httpx.HandlerFunc(h.runRecon)))
	mux.Handle("GET /v1/admin/analytics/reconciliation", requireOps(httpx.HandlerFunc(h.listReconRuns)))
	mux.Handle("GET /v1/admin/analytics/reconciliation/exceptions", requireOps(httpx.HandlerFunc(h.listReconExceptions)))
	mux.Handle("POST /v1/admin/analytics/reconciliation/exceptions/{id}/resolve", requireOps(httpx.HandlerFunc(h.resolveReconException)))
}

func parseQuery(r *http.Request) (AnalyticsQuery, error) {
	qp := r.URL.Query()
	var fromPtr, toPtr *time.Time
	if raw := strings.TrimSpace(qp.Get("from")); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			var v apperr.ValidationError
			v.Add("from", "must be RFC3339 timestamp")
			return AnalyticsQuery{}, v.Err()
		}
		fromPtr = &t
	}
	if raw := strings.TrimSpace(qp.Get("to")); raw != "" {
		t, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			var v apperr.ValidationError
			v.Add("to", "must be RFC3339 timestamp")
			return AnalyticsQuery{}, v.Err()
		}
		toPtr = &t
	}
	limit, offset := parsePage(r)
	return AnalyticsQuery{
		TenantIDRaw:       qp.Get("tenant_id"),
		ActorRole:         strings.TrimSpace(qp.Get("actor_role")),
		Currency:          strings.TrimSpace(qp.Get("currency")),
		ReportingCurrency: strings.TrimSpace(qp.Get("reporting_currency")),
		Preset:            PeriodPreset(strings.ToLower(strings.TrimSpace(qp.Get("period")))),
		Timezone:          strings.TrimSpace(qp.Get("tz")),
		From:              fromPtr,
		To:                toPtr,
		Granularity:       strings.TrimSpace(qp.Get("granularity")),
		Status:            strings.TrimSpace(qp.Get("status")),
		CategoryID:        strings.TrimSpace(qp.Get("category_id")),
		Limit:             limit,
		Offset:            offset,
	}, nil
}

func parsePage(r *http.Request) (int32, int32) {
	qp := r.URL.Query()
	var limit int32 = DefaultPageLimit
	var offset int32
	if raw := qp.Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = int32(n)
		}
	}
	if raw := qp.Get("offset"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			offset = int32(n)
		}
	}
	return limit, offset
}

func parseIDPath(r *http.Request, notFound error) (uuid.UUID, error) {
	id, err := uuid.Parse(strings.TrimSpace(r.PathValue("id")))
	if err != nil {
		return uuid.Nil, notFound
	}
	return id, nil
}

func (h *Handler) runIdempotent(w http.ResponseWriter, r *http.Request, req any, do func(key string) (idempotency.Response, error)) error {
	if h.svc.keys == nil {
		resp, err := do(r.Header.Get(idempotency.KeyHeader))
		if err != nil {
			return err
		}
		resp.Write(w)
		return nil
	}
	actor := ActorFromRequest(r)
	key, err := idempotency.NewKey(r, actor.UserID.String()+":intelligence", req)
	if err != nil {
		return err
	}
	resp, err := h.svc.keys.Run(r.Context(), key, func(_ pgx.Tx) (idempotency.Response, error) {
		return do(key.Value)
	})
	if err != nil {
		return err
	}
	resp.Write(w)
	return nil
}

func (h *Handler) overview(w http.ResponseWriter, r *http.Request) error {
	q, err := parseQuery(r)
	if err != nil {
		return err
	}
	res, err := h.svc.GetOverview(r.Context(), ActorFromRequest(r), q)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) cashFlow(w http.ResponseWriter, r *http.Request) error {
	q, err := parseQuery(r)
	if err != nil {
		return err
	}
	res, err := h.svc.GetCashFlow(r.Context(), ActorFromRequest(r), q)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) transactions(w http.ResponseWriter, r *http.Request) error {
	q, err := parseQuery(r)
	if err != nil {
		return err
	}
	res, err := h.svc.GetTransactions(r.Context(), ActorFromRequest(r), q)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) spending(w http.ResponseWriter, r *http.Request) error {
	q, err := parseQuery(r)
	if err != nil {
		return err
	}
	res, err := h.svc.GetSpending(r.Context(), ActorFromRequest(r), q)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) income(w http.ResponseWriter, r *http.Request) error {
	q, err := parseQuery(r)
	if err != nil {
		return err
	}
	res, err := h.svc.GetIncome(r.Context(), ActorFromRequest(r), q)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) categoriesAnalytics(w http.ResponseWriter, r *http.Request) error {
	q, err := parseQuery(r)
	if err != nil {
		return err
	}
	res, err := h.svc.GetCategoriesBreakdown(r.Context(), ActorFromRequest(r), q)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) trends(w http.ResponseWriter, r *http.Request) error {
	q, err := parseQuery(r)
	if err != nil {
		return err
	}
	res, err := h.svc.GetTrends(r.Context(), ActorFromRequest(r), q)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) comparison(w http.ResponseWriter, r *http.Request) error {
	q, err := parseQuery(r)
	if err != nil {
		return err
	}
	res, err := h.svc.GetComparison(r.Context(), ActorFromRequest(r), q)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) fees(w http.ResponseWriter, r *http.Request) error {
	q, err := parseQuery(r)
	if err != nil {
		return err
	}
	res, err := h.svc.GetFees(r.Context(), ActorFromRequest(r), q)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) refunds(w http.ResponseWriter, r *http.Request) error {
	q, err := parseQuery(r)
	if err != nil {
		return err
	}
	res, err := h.svc.GetRefunds(r.Context(), ActorFromRequest(r), q)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) export(w http.ResponseWriter, r *http.Request) error {
	q, err := parseQuery(r)
	if err != nil {
		return err
	}
	format := strings.TrimSpace(r.URL.Query().Get("format"))
	if format == "" {
		format = "csv"
	}
	body, contentType, err := h.svc.ExportAnalytics(r.Context(), ActorFromRequest(r), q, format)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", contentType)
	if strings.Contains(contentType, "csv") {
		w.Header().Set("Content-Disposition", `attachment; filename="paynest-analytics.csv"`)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
	return nil
}

func (h *Handler) getPreferences(w http.ResponseWriter, r *http.Request) error {
	pref, err := h.svc.GetPreferences(r.Context(), ActorFromRequest(r), r.URL.Query().Get("tenant_id"))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, pref)
	return nil
}

func (h *Handler) updatePreferences(w http.ResponseWriter, r *http.Request) error {
	var req AnalyticsPreferenceRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	pref, err := h.svc.UpdatePreferences(r.Context(), ActorFromRequest(r), req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, pref)
	return nil
}

func (h *Handler) listCategories(w http.ResponseWriter, r *http.Request) error {
	inc := r.URL.Query().Get("include_inactive") == "true"
	rows, err := h.svc.ListCategories(r.Context(), ActorFromRequest(r), r.URL.Query().Get("tenant_id"), inc)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"categories": rows})
	return nil
}

func (h *Handler) createCategory(w http.ResponseWriter, r *http.Request) error {
	var req CreateCategoryRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	cat, err := h.svc.CreateCategory(r.Context(), ActorFromRequest(r), req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusCreated, cat)
	return nil
}

func (h *Handler) getCategory(w http.ResponseWriter, r *http.Request) error {
	id, err := parseIDPath(r, ErrCategoryNotFound)
	if err != nil {
		return err
	}
	cat, err := h.svc.GetCategory(r.Context(), ActorFromRequest(r), r.URL.Query().Get("tenant_id"), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, cat)
	return nil
}

func (h *Handler) updateCategory(w http.ResponseWriter, r *http.Request) error {
	id, err := parseIDPath(r, ErrCategoryNotFound)
	if err != nil {
		return err
	}
	var req UpdateCategoryRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	cat, err := h.svc.UpdateCategory(r.Context(), ActorFromRequest(r), id, req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, cat)
	return nil
}

func (h *Handler) archiveCategory(w http.ResponseWriter, r *http.Request) error {
	id, err := parseIDPath(r, ErrCategoryNotFound)
	if err != nil {
		return err
	}
	cat, err := h.svc.ArchiveCategory(r.Context(), ActorFromRequest(r), r.URL.Query().Get("tenant_id"), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, cat)
	return nil
}

func (h *Handler) getTxCategory(w http.ResponseWriter, r *http.Request) error {
	id, err := parseIDPath(r, ErrFactNotFound)
	if err != nil {
		return err
	}
	res, err := h.svc.GetTransactionCategory(r.Context(), ActorFromRequest(r), r.URL.Query().Get("tenant_id"), id, r.URL.Query().Get("ref_type"))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) overrideTxCategory(w http.ResponseWriter, r *http.Request) error {
	id, err := parseIDPath(r, ErrFactNotFound)
	if err != nil {
		return err
	}
	var req OverrideTransactionCategoryRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	res, err := h.svc.OverrideTransactionCategory(r.Context(), ActorFromRequest(r), id, req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, res)
	return nil
}

func (h *Handler) listRules(w http.ResponseWriter, r *http.Request) error {
	inc := r.URL.Query().Get("include_inactive") == "true"
	rows, err := h.svc.ListRules(r.Context(), ActorFromRequest(r), r.URL.Query().Get("tenant_id"), inc)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"rules": rows})
	return nil
}

func (h *Handler) createRule(w http.ResponseWriter, r *http.Request) error {
	var req CreateRuleRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	rule, err := h.svc.CreateRule(r.Context(), ActorFromRequest(r), req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusCreated, rule)
	return nil
}

func (h *Handler) updateRule(w http.ResponseWriter, r *http.Request) error {
	id, err := parseIDPath(r, ErrRuleNotFound)
	if err != nil {
		return err
	}
	var req UpdateRuleRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	rule, err := h.svc.UpdateRule(r.Context(), ActorFromRequest(r), id, req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, rule)
	return nil
}

func (h *Handler) deactivateRule(w http.ResponseWriter, r *http.Request) error {
	id, err := parseIDPath(r, ErrRuleNotFound)
	if err != nil {
		return err
	}
	rule, err := h.svc.DeactivateRule(r.Context(), ActorFromRequest(r), r.URL.Query().Get("tenant_id"), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, rule)
	return nil
}

func (h *Handler) createBudget(w http.ResponseWriter, r *http.Request) error {
	var req CreateBudgetRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	actor := ActorFromRequest(r)
	return h.runIdempotent(w, r, req, func(key string) (idempotency.Response, error) {
		b, err := h.svc.CreateBudget(r.Context(), actor, key, req)
		if err != nil {
			return idempotency.Response{}, err
		}
		return idempotency.JSON(http.StatusCreated, b)
	})
}

func (h *Handler) listBudgets(w http.ResponseWriter, r *http.Request) error {
	limit, offset := parsePage(r)
	qp := r.URL.Query()
	rows, err := h.svc.ListBudgets(r.Context(), ActorFromRequest(r), qp.Get("tenant_id"), qp.Get("status"), qp.Get("currency"), limit, offset)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"budgets": rows, "limit": limit, "offset": offset})
	return nil
}

func (h *Handler) getBudget(w http.ResponseWriter, r *http.Request) error {
	id, err := parseIDPath(r, ErrBudgetNotFound)
	if err != nil {
		return err
	}
	b, err := h.svc.GetBudget(r.Context(), ActorFromRequest(r), r.URL.Query().Get("tenant_id"), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, b)
	return nil
}

func (h *Handler) updateBudget(w http.ResponseWriter, r *http.Request) error {
	id, err := parseIDPath(r, ErrBudgetNotFound)
	if err != nil {
		return err
	}
	var req UpdateBudgetRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	b, err := h.svc.UpdateBudget(r.Context(), ActorFromRequest(r), id, req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, b)
	return nil
}

func (h *Handler) pauseBudget(w http.ResponseWriter, r *http.Request) error {
	id, err := parseIDPath(r, ErrBudgetNotFound)
	if err != nil {
		return err
	}
	b, err := h.svc.SetBudgetStatus(r.Context(), ActorFromRequest(r), r.URL.Query().Get("tenant_id"), id, "PAUSED")
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, b)
	return nil
}

func (h *Handler) resumeBudget(w http.ResponseWriter, r *http.Request) error {
	id, err := parseIDPath(r, ErrBudgetNotFound)
	if err != nil {
		return err
	}
	b, err := h.svc.SetBudgetStatus(r.Context(), ActorFromRequest(r), r.URL.Query().Get("tenant_id"), id, "ACTIVE")
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, b)
	return nil
}

func (h *Handler) archiveBudget(w http.ResponseWriter, r *http.Request) error {
	id, err := parseIDPath(r, ErrBudgetNotFound)
	if err != nil {
		return err
	}
	b, err := h.svc.SetBudgetStatus(r.Context(), ActorFromRequest(r), r.URL.Query().Get("tenant_id"), id, "ARCHIVED")
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, b)
	return nil
}

func (h *Handler) budgetProgress(w http.ResponseWriter, r *http.Request) error {
	id, err := parseIDPath(r, ErrBudgetNotFound)
	if err != nil {
		return err
	}
	prog, err := h.svc.GetBudgetProgress(r.Context(), ActorFromRequest(r), r.URL.Query().Get("tenant_id"), id, nil)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, prog)
	return nil
}

func (h *Handler) budgetHistory(w http.ResponseWriter, r *http.Request) error {
	id, err := parseIDPath(r, ErrBudgetNotFound)
	if err != nil {
		return err
	}
	limit, _ := parsePage(r)
	rows, err := h.svc.ListBudgetHistory(r.Context(), ActorFromRequest(r), r.URL.Query().Get("tenant_id"), id, limit)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"periods": rows})
	return nil
}

func (h *Handler) createGoal(w http.ResponseWriter, r *http.Request) error {
	var req CreateGoalRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	actor := ActorFromRequest(r)
	return h.runIdempotent(w, r, req, func(key string) (idempotency.Response, error) {
		g, err := h.svc.CreateGoal(r.Context(), actor, key, req)
		if err != nil {
			return idempotency.Response{}, err
		}
		return idempotency.JSON(http.StatusCreated, g)
	})
}

func (h *Handler) listGoals(w http.ResponseWriter, r *http.Request) error {
	limit, offset := parsePage(r)
	qp := r.URL.Query()
	rows, err := h.svc.ListGoals(r.Context(), ActorFromRequest(r), qp.Get("tenant_id"), qp.Get("status"), limit, offset)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"goals": rows, "limit": limit, "offset": offset})
	return nil
}

func (h *Handler) getGoal(w http.ResponseWriter, r *http.Request) error {
	id, err := parseIDPath(r, ErrGoalNotFound)
	if err != nil {
		return err
	}
	g, err := h.svc.GetGoal(r.Context(), ActorFromRequest(r), r.URL.Query().Get("tenant_id"), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, g)
	return nil
}

func (h *Handler) updateGoal(w http.ResponseWriter, r *http.Request) error {
	id, err := parseIDPath(r, ErrGoalNotFound)
	if err != nil {
		return err
	}
	var req UpdateGoalRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	g, err := h.svc.UpdateGoal(r.Context(), ActorFromRequest(r), id, req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, g)
	return nil
}

func (h *Handler) contributeGoal(w http.ResponseWriter, r *http.Request) error {
	id, err := parseIDPath(r, ErrGoalNotFound)
	if err != nil {
		return err
	}
	var req ContributeGoalRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	actor := ActorFromRequest(r)
	return h.runIdempotent(w, r, req, func(key string) (idempotency.Response, error) {
		res, err := h.svc.Contribute(r.Context(), actor, id, key, req)
		if err != nil {
			return idempotency.Response{}, err
		}
		code := http.StatusCreated
		if res.Replayed {
			code = http.StatusOK
		}
		return idempotency.JSON(code, res)
	})
}

func (h *Handler) listGoalContributions(w http.ResponseWriter, r *http.Request) error {
	id, err := parseIDPath(r, ErrGoalNotFound)
	if err != nil {
		return err
	}
	limit, offset := parsePage(r)
	rows, err := h.svc.ListContributions(r.Context(), ActorFromRequest(r), r.URL.Query().Get("tenant_id"), id, limit, offset)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"contributions": rows, "limit": limit, "offset": offset})
	return nil
}

func (h *Handler) pauseGoal(w http.ResponseWriter, r *http.Request) error {
	return h.transitionGoal(w, r, "PAUSED")
}
func (h *Handler) resumeGoal(w http.ResponseWriter, r *http.Request) error {
	return h.transitionGoal(w, r, "ACTIVE")
}
func (h *Handler) completeGoal(w http.ResponseWriter, r *http.Request) error {
	return h.transitionGoal(w, r, "COMPLETED")
}
func (h *Handler) cancelGoal(w http.ResponseWriter, r *http.Request) error {
	return h.transitionGoal(w, r, "CANCELLED")
}

func (h *Handler) transitionGoal(w http.ResponseWriter, r *http.Request, st string) error {
	id, err := parseIDPath(r, ErrGoalNotFound)
	if err != nil {
		return err
	}
	g, err := h.svc.TransitionGoalStatus(r.Context(), ActorFromRequest(r), r.URL.Query().Get("tenant_id"), id, st)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, g)
	return nil
}

func (h *Handler) startBackfill(w http.ResponseWriter, r *http.Request) error {
	var req BackfillRequest
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	job, err := h.svc.StartBackfill(r.Context(), ActorFromRequest(r), req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusCreated, job)
	return nil
}

func (h *Handler) listBackfills(w http.ResponseWriter, r *http.Request) error {
	limit, _ := parsePage(r)
	rows, err := h.svc.ListBackfillJobs(r.Context(), ActorFromRequest(r), limit)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"jobs": rows})
	return nil
}

func (h *Handler) getBackfill(w http.ResponseWriter, r *http.Request) error {
	id, err := parseIDPath(r, ErrBackfillNotFound)
	if err != nil {
		return err
	}
	job, err := h.svc.GetBackfillJob(r.Context(), ActorFromRequest(r), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, job)
	return nil
}

func (h *Handler) resumeBackfill(w http.ResponseWriter, r *http.Request) error {
	id, err := parseIDPath(r, ErrBackfillNotFound)
	if err != nil {
		return err
	}
	job, err := h.svc.ResumeBackfill(r.Context(), ActorFromRequest(r), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, job)
	return nil
}

func (h *Handler) runRecon(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		TenantID string `json:"tenant_id,omitempty"`
	}
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	run, err := h.svc.RunReconciliation(r.Context(), ActorFromRequest(r), body.TenantID)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusCreated, run)
	return nil
}

func (h *Handler) listReconRuns(w http.ResponseWriter, r *http.Request) error {
	limit, _ := parsePage(r)
	rows, err := h.svc.ListReconciliationRuns(r.Context(), ActorFromRequest(r), r.URL.Query().Get("tenant_id"), limit)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"runs": rows})
	return nil
}

func (h *Handler) listReconExceptions(w http.ResponseWriter, r *http.Request) error {
	limit, _ := parsePage(r)
	qp := r.URL.Query()
	rows, err := h.svc.ListReconciliationExceptions(r.Context(), ActorFromRequest(r), qp.Get("tenant_id"), qp.Get("status"), limit)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"exceptions": rows})
	return nil
}

func (h *Handler) resolveReconException(w http.ResponseWriter, r *http.Request) error {
	id, err := parseIDPath(r, ErrReconExcNotFound)
	if err != nil {
		return err
	}
	var req struct {
		Status          string `json:"status"`
		ResolutionNotes string `json:"resolution_notes"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	row, err := h.svc.ResolveReconciliationException(r.Context(), ActorFromRequest(r), id, req.Status, req.ResolutionNotes)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, row)
	return nil
}
