package dispute

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/approval"
	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/fiston-user/payments/internal/platform/httpx"
	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/google/uuid"
)

// Handler exposes Milestone 8 Disputes & Chargeback Management REST APIs.
type Handler struct {
	svc *Service
}

// NewHandler constructs an HTTP Handler for the dispute domain.
func NewHandler(svc *Service) *Handler { return &Handler{svc: svc} }

// RegisterAuthenticated registers all /v1 dispute, evidence, submission, resolution, deadline,
// and operational reconciliation endpoints behind verifier.Require authentication.
func (h *Handler) RegisterAuthenticated(mux *http.ServeMux) {
	requireOps := authn.RequireAnyRole("admin", "reviewer")

	// Dispute lifecycle & investigation
	mux.Handle("POST /v1/disputes", httpx.HandlerFunc(h.createDispute))
	mux.Handle("GET /v1/disputes", httpx.HandlerFunc(h.listDisputes))
	mux.Handle("GET /v1/disputes/deadlines", httpx.HandlerFunc(h.listApproachingDeadlines))
	mux.Handle("GET /v1/disputes/overdue", httpx.HandlerFunc(h.listOverdueDisputes))
	mux.Handle("GET /v1/disputes/metrics", httpx.HandlerFunc(h.getOperationalSummary))
	mux.Handle("GET /v1/disputes/{id}", httpx.HandlerFunc(h.getDispute))
	mux.Handle("POST /v1/disputes/{id}/assign", httpx.HandlerFunc(h.assignDispute))
	mux.Handle("PATCH /v1/disputes/{id}/workflow", httpx.HandlerFunc(h.advanceWorkflow))
	mux.Handle("GET /v1/disputes/{id}/timeline", httpx.HandlerFunc(h.listTimeline))
	mux.Handle("POST /v1/disputes/{id}/notes", httpx.HandlerFunc(h.addNote))

	// Private evidence & submission packages
	mux.Handle("POST /v1/disputes/{id}/evidence/upload-url", httpx.HandlerFunc(h.requestUploadURL))
	mux.Handle("POST /v1/disputes/{id}/evidence", httpx.HandlerFunc(h.uploadEvidence))
	mux.Handle("GET /v1/disputes/{id}/evidence", httpx.HandlerFunc(h.listEvidence))
	mux.Handle("GET /v1/disputes/{id}/evidence/{eid}", httpx.HandlerFunc(h.getEvidence))
	mux.Handle("GET /v1/disputes/{id}/evidence/{eid}/access", httpx.HandlerFunc(h.accessEvidence))
	mux.Handle("GET /v1/disputes/{id}/evidence/{eid}/download", httpx.HandlerFunc(h.downloadEvidence))
	mux.Handle("POST /v1/disputes/{id}/evidence/{eid}/review", httpx.HandlerFunc(h.reviewEvidence))
	mux.Handle("DELETE /v1/disputes/{id}/evidence/{eid}", httpx.HandlerFunc(h.deleteDraftEvidence))
	mux.Handle("POST /v1/disputes/{id}/submission-packages", httpx.HandlerFunc(h.assemblePackage))
	mux.Handle("POST /v1/disputes/{id}/submit", httpx.HandlerFunc(h.submitPackage))
	mux.Handle("GET /v1/disputes/{id}/submissions/{sid}", httpx.HandlerFunc(h.getSubmission))

	// Resolution, discretionary refund & financial adjustment queries/reversals
	mux.Handle("POST /v1/disputes/{id}/resolve", httpx.HandlerFunc(h.resolveInternal))
	mux.Handle("POST /v1/disputes/{id}/withdraw", httpx.HandlerFunc(h.withdrawDispute))
	mux.Handle("POST /v1/disputes/{id}/close", httpx.HandlerFunc(h.closeDispute))
	mux.Handle("POST /v1/disputes/{id}/reopen", httpx.HandlerFunc(h.reopenInternal))
	mux.Handle("GET /v1/disputes/{id}/adjustments", httpx.HandlerFunc(h.listAdjustments))
	mux.Handle("POST /v1/disputes/{id}/refund", httpx.HandlerFunc(h.discretionaryRefund))
	mux.Handle("POST /v1/disputes/{id}/adjustments/reverse", httpx.HandlerFunc(h.reverseAdjustment))

	// Operations & reconciliation (ops/admin restricted)
	mux.Handle("GET /v1/admin/disputes/stuck-submissions", requireOps(httpx.HandlerFunc(h.listStuckSubmissions)))
	mux.Handle("POST /v1/admin/disputes/reconcile", requireOps(httpx.HandlerFunc(h.triggerReconciliation)))
	mux.Handle("GET /v1/admin/disputes/reconciliation", httpx.HandlerFunc(h.listReconciliationRecords))
	mux.Handle("POST /v1/admin/disputes/reconciliation/{rid}/resolve", requireOps(httpx.HandlerFunc(h.resolveReconRecord)))
	mux.Handle("POST /v1/admin/dispute-worker/tick", requireOps(httpx.HandlerFunc(h.workerTick)))
}

func actorFromRequest(r *http.Request) Actor {
	u, _ := authn.UserFromContext(r.Context())
	return ActorFromUser(u, httpx.RequestIDFrom(r.Context()))
}

func parseUUID(raw string, notFound error) (uuid.UUID, error) {
	id, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil || id == uuid.Nil {
		return uuid.Nil, notFound
	}
	return id, nil
}

func (h *Handler) createDispute(w http.ResponseWriter, r *http.Request) error {
	var req CreateDisputeInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	detail, err := h.svc.CreateInternalDispute(r.Context(), actorFromRequest(r), r.Header.Get(idempotency.KeyHeader), req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusCreated, detail)
	return nil
}

func (h *Handler) listDisputes(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	var f ListDisputesFilter
	if rawM := strings.TrimSpace(q.Get("merchant_id")); rawM != "" {
		id, err := parseUUID(rawM, ErrDisputeNotFound)
		if err != nil {
			return err
		}
		f.MerchantID = &id
	}
	if rawP := strings.TrimSpace(q.Get("payment_id")); rawP != "" {
		id, err := parseUUID(rawP, ErrTransactionNotFound)
		if err != nil {
			return err
		}
		f.PaymentID = &id
	}
	if rawE := strings.TrimSpace(q.Get("escrow_id")); rawE != "" {
		id, err := parseUUID(rawE, ErrTransactionNotFound)
		if err != nil {
			return err
		}
		f.EscrowID = &id
	}
	f.Status = q.Get("status")
	f.Reason = q.Get("reason")
	f.Category = q.Get("category")
	f.Cursor = q.Get("cursor")
	if lim, err := strconv.Atoi(q.Get("limit")); err == nil && lim > 0 {
		f.Limit = int32(lim)
	}
	if rawFrom := strings.TrimSpace(q.Get("from")); rawFrom != "" {
		if t, err := time.Parse(time.RFC3339, rawFrom); err == nil {
			f.From = &t
		}
	}
	if rawTo := strings.TrimSpace(q.Get("to")); rawTo != "" {
		if t, err := time.Parse(time.RFC3339, rawTo); err == nil {
			f.To = &t
		}
	}
	f.Overdue = strings.EqualFold(q.Get("overdue"), "true")
	items, next, err := h.svc.ListDisputes(r.Context(), actorFromRequest(r), f)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"items": items, "next_cursor": next})
	return nil
}

func (h *Handler) listOverdueDisputes(w http.ResponseWriter, r *http.Request) error {
	var f ListDisputesFilter
	f.Overdue = true
	if rawM := strings.TrimSpace(r.URL.Query().Get("merchant_id")); rawM != "" {
		id, err := parseUUID(rawM, ErrDisputeNotFound)
		if err != nil {
			return err
		}
		f.MerchantID = &id
	}
	items, next, err := h.svc.ListDisputes(r.Context(), actorFromRequest(r), f)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"items": items, "next_cursor": next})
	return nil
}

func (h *Handler) listApproachingDeadlines(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	var mID *uuid.UUID
	if rawM := strings.TrimSpace(q.Get("merchant_id")); rawM != "" {
		id, err := parseUUID(rawM, ErrDisputeNotFound)
		if err != nil {
			return err
		}
		mID = &id
	}
	hrs, _ := strconv.Atoi(q.Get("within_hours"))
	lim, _ := strconv.Atoi(q.Get("limit"))
	items, err := h.svc.ListApproachingDeadlines(r.Context(), actorFromRequest(r), mID, hrs, int32(lim))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"deadlines": items})
	return nil
}

func (h *Handler) getOperationalSummary(w http.ResponseWriter, r *http.Request) error {
	var mID *uuid.UUID
	if rawM := strings.TrimSpace(r.URL.Query().Get("merchant_id")); rawM != "" {
		id, err := parseUUID(rawM, ErrDisputeNotFound)
		if err != nil {
			return err
		}
		mID = &id
	}
	sum, err := h.svc.GetOperationalSummary(r.Context(), actorFromRequest(r), mID)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, sum)
	return nil
}

func (h *Handler) getDispute(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUID(r.PathValue("id"), ErrDisputeNotFound)
	if err != nil {
		return err
	}
	detail, err := h.svc.GetDisputeDetail(r.Context(), actorFromRequest(r), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, detail)
	return nil
}

func (h *Handler) assignDispute(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUID(r.PathValue("id"), ErrDisputeNotFound)
	if err != nil {
		return err
	}
	var req AssignDisputeInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	view, err := h.svc.AssignDispute(r.Context(), actorFromRequest(r), id, req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, view)
	return nil
}

func (h *Handler) advanceWorkflow(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUID(r.PathValue("id"), ErrDisputeNotFound)
	if err != nil {
		return err
	}
	var req WorkflowActionInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	view, err := h.svc.AdvanceWorkflow(r.Context(), actorFromRequest(r), id, req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, view)
	return nil
}

func (h *Handler) listTimeline(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUID(r.PathValue("id"), ErrDisputeNotFound)
	if err != nil {
		return err
	}
	items, err := h.svc.ListTimeline(r.Context(), actorFromRequest(r), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"timeline": items})
	return nil
}

func (h *Handler) addNote(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUID(r.PathValue("id"), ErrDisputeNotFound)
	if err != nil {
		return err
	}
	var req AddNoteInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	note, err := h.svc.AddNote(r.Context(), actorFromRequest(r), id, req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusCreated, note)
	return nil
}

func (h *Handler) requestUploadURL(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUID(r.PathValue("id"), ErrDisputeNotFound)
	if err != nil {
		return err
	}
	var req RequestUploadURLInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	resp, err := h.svc.RequestEvidenceUploadURL(r.Context(), actorFromRequest(r), id, req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, resp)
	return nil
}

type uploadEvidenceJSON struct {
	EvidenceID     *uuid.UUID     `json:"evidence_id,omitempty"`
	Category       string         `json:"category"`
	Filename       string         `json:"filename"`
	ContentType    string         `json:"content_type"`
	ExpectedSHA256 string         `json:"expected_sha256,omitempty"`
	DataBase64     string         `json:"data_base64"`
	Metadata       map[string]any `json:"metadata,omitempty"`
}

func (h *Handler) uploadEvidence(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUID(r.PathValue("id"), ErrDisputeNotFound)
	if err != nil {
		return err
	}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	maxBytes := h.svc.maxEvidenceBytes()
	var in UploadEvidenceInput
	if strings.HasPrefix(ct, "multipart/form-data") {
		r.Body = http.MaxBytesReader(w, r.Body, maxBytes+(512<<10))
		if err := r.ParseMultipartForm(maxBytes); err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				return httpx.NewError(http.StatusRequestEntityTooLarge, "request_too_large", "evidence upload exceeds maximum allowed size")
			}
			return httpx.NewError(http.StatusBadRequest, "invalid_multipart", "invalid multipart form upload")
		}
		if r.MultipartForm != nil {
			defer func() { _ = r.MultipartForm.RemoveAll() }()
		}
		f, hdr, err := r.FormFile("file")
		if err != nil {
			return httpx.NewError(http.StatusBadRequest, "invalid_multipart", "missing file field in multipart upload")
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				return httpx.NewError(http.StatusRequestEntityTooLarge, "request_too_large", "evidence upload exceeds maximum allowed size")
			}
			return httpx.NewError(http.StatusBadRequest, "invalid_multipart", "failed to read uploaded file")
		}
		if int64(len(data)) > maxBytes {
			return httpx.NewError(http.StatusRequestEntityTooLarge, "file_too_large", "uploaded evidence exceeds maximum allowed file size")
		}
		in.Category = r.FormValue("category")
		in.Filename = hdr.Filename
		in.ContentType = r.FormValue("content_type")
		if in.ContentType == "" {
			in.ContentType = hdr.Header.Get("Content-Type")
		}
		in.ExpectedSHA256 = r.FormValue("expected_sha256")
		if rawEvID := strings.TrimSpace(r.FormValue("evidence_id")); rawEvID != "" {
			evUUID, err := parseUUID(rawEvID, ErrEvidenceNotFound)
			if err != nil {
				return err
			}
			in.EvidenceID = &evUUID
		}
		in.Data = data
	} else {
		var body uploadEvidenceJSON
		if err := httpx.DecodeJSON(w, r, &body); err != nil {
			return err
		}
		raw, decErr := base64.StdEncoding.DecodeString(body.DataBase64)
		if decErr != nil {
			return httpx.NewError(http.StatusBadRequest, "invalid_base64", "data_base64 must be valid base64")
		}
		if int64(len(raw)) > maxBytes {
			return httpx.NewError(http.StatusRequestEntityTooLarge, "file_too_large", "uploaded evidence exceeds maximum allowed file size")
		}
		in = UploadEvidenceInput{
			EvidenceID:     body.EvidenceID,
			Category:       body.Category,
			Filename:       body.Filename,
			ContentType:    body.ContentType,
			ExpectedSHA256: body.ExpectedSHA256,
			Data:           raw,
			Metadata:       body.Metadata,
		}
	}
	ev, err := h.svc.UploadEvidence(r.Context(), actorFromRequest(r), id, in)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusCreated, ev)
	return nil
}

func (h *Handler) listEvidence(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUID(r.PathValue("id"), ErrDisputeNotFound)
	if err != nil {
		return err
	}
	detail, err := h.svc.GetDisputeDetail(r.Context(), actorFromRequest(r), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"evidence": detail.Evidence})
	return nil
}

func (h *Handler) getEvidence(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUID(r.PathValue("id"), ErrDisputeNotFound)
	if err != nil {
		return err
	}
	eid, err := parseUUID(r.PathValue("eid"), ErrEvidenceNotFound)
	if err != nil {
		return err
	}
	ev, err := h.svc.GetEvidence(r.Context(), actorFromRequest(r), id, eid)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, ev)
	return nil
}

func (h *Handler) accessEvidence(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUID(r.PathValue("id"), ErrDisputeNotFound)
	if err != nil {
		return err
	}
	eid, err := parseUUID(r.PathValue("eid"), ErrEvidenceNotFound)
	if err != nil {
		return err
	}
	resp, _, err := h.svc.AuthorizeEvidenceDownload(r.Context(), actorFromRequest(r), id, eid)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, resp)
	return nil
}

func (h *Handler) downloadEvidence(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUID(r.PathValue("id"), ErrDisputeNotFound)
	if err != nil {
		return err
	}
	eid, err := parseUUID(r.PathValue("eid"), ErrEvidenceNotFound)
	if err != nil {
		return err
	}
	resp, data, err := h.svc.AuthorizeEvidenceDownload(r.Context(), actorFromRequest(r), id, eid)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", resp.MediaType)
	w.Header().Set("Content-Disposition", `attachment; filename="`+sanitizeDispositionFilename(resp.Filename)+`"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-SHA256", resp.ContentSHA256)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
	return nil
}

func (h *Handler) reviewEvidence(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUID(r.PathValue("id"), ErrDisputeNotFound)
	if err != nil {
		return err
	}
	eid, err := parseUUID(r.PathValue("eid"), ErrEvidenceNotFound)
	if err != nil {
		return err
	}
	var req ReviewEvidenceInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	ev, err := h.svc.ReviewEvidence(r.Context(), actorFromRequest(r), id, eid, req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, ev)
	return nil
}

func (h *Handler) deleteDraftEvidence(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUID(r.PathValue("id"), ErrDisputeNotFound)
	if err != nil {
		return err
	}
	eid, err := parseUUID(r.PathValue("eid"), ErrEvidenceNotFound)
	if err != nil {
		return err
	}
	if err := h.svc.DeleteDraftEvidence(r.Context(), actorFromRequest(r), id, eid, r.URL.Query().Get("reason")); err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]string{"status": "deleted"})
	return nil
}

func (h *Handler) assemblePackage(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUID(r.PathValue("id"), ErrDisputeNotFound)
	if err != nil {
		return err
	}
	var req AssemblePackageInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	pkg, err := h.svc.AssembleSubmissionPackage(r.Context(), actorFromRequest(r), id, req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusCreated, pkg)
	return nil
}

func (h *Handler) submitPackage(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUID(r.PathValue("id"), ErrDisputeNotFound)
	if err != nil {
		return err
	}
	var req SubmitPackageInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	sub, err := h.svc.SubmitEvidencePackage(r.Context(), actorFromRequest(r), id, r.Header.Get(idempotency.KeyHeader), req)
	if ar, ok := approval.IsApprovalRequired(err); ok {
		return approval.WriteApprovalRequired(w, r, ar)
	}
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusAccepted, sub)
	return nil
}

func (h *Handler) getSubmission(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUID(r.PathValue("id"), ErrDisputeNotFound)
	if err != nil {
		return err
	}
	sid, err := parseUUID(r.PathValue("sid"), ErrSubmissionNotFound)
	if err != nil {
		return err
	}
	sub, err := h.svc.GetSubmission(r.Context(), actorFromRequest(r), id, sid)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, sub)
	return nil
}

func (h *Handler) resolveInternal(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUID(r.PathValue("id"), ErrDisputeNotFound)
	if err != nil {
		return err
	}
	var req ResolveInternalInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	view, err := h.svc.ResolveInternalDispute(r.Context(), actorFromRequest(r), id, req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, view)
	return nil
}

func (h *Handler) withdrawDispute(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUID(r.PathValue("id"), ErrDisputeNotFound)
	if err != nil {
		return err
	}
	var req WithdrawDisputeInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	view, err := h.svc.WithdrawDispute(r.Context(), actorFromRequest(r), id, r.Header.Get(idempotency.KeyHeader), req)
	if ar, ok := approval.IsApprovalRequired(err); ok {
		return approval.WriteApprovalRequired(w, r, ar)
	}
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, view)
	return nil
}

func (h *Handler) closeDispute(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUID(r.PathValue("id"), ErrDisputeNotFound)
	if err != nil {
		return err
	}
	var req struct {
		Reason string `json:"reason"`
	}
	_ = httpx.DecodeJSON(w, r, &req)
	view, err := h.svc.CloseDispute(r.Context(), actorFromRequest(r), id, req.Reason)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, view)
	return nil
}

func (h *Handler) reopenInternal(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUID(r.PathValue("id"), ErrDisputeNotFound)
	if err != nil {
		return err
	}
	var req struct {
		Reason string `json:"reason"`
	}
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	view, err := h.svc.ReopenInternalDispute(r.Context(), actorFromRequest(r), id, req.Reason)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, view)
	return nil
}

func (h *Handler) listAdjustments(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUID(r.PathValue("id"), ErrDisputeNotFound)
	if err != nil {
		return err
	}
	items, err := h.svc.ListAdjustments(r.Context(), actorFromRequest(r), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"adjustments": items})
	return nil
}

func (h *Handler) discretionaryRefund(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUID(r.PathValue("id"), ErrDisputeNotFound)
	if err != nil {
		return err
	}
	var req DiscretionaryRefundInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	adj, err := h.svc.TriggerDiscretionaryRefund(r.Context(), actorFromRequest(r), id, r.Header.Get(idempotency.KeyHeader), req)
	if ar, ok := approval.IsApprovalRequired(err); ok {
		return approval.WriteApprovalRequired(w, r, ar)
	}
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusCreated, adj)
	return nil
}

func (h *Handler) reverseAdjustment(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUID(r.PathValue("id"), ErrDisputeNotFound)
	if err != nil {
		return err
	}
	var req ReverseAdjustmentInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	adj, err := h.svc.ReverseAdjustment(r.Context(), actorFromRequest(r), id, r.Header.Get(idempotency.KeyHeader), req)
	if ar, ok := approval.IsApprovalRequired(err); ok {
		return approval.WriteApprovalRequired(w, r, ar)
	}
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusCreated, adj)
	return nil
}

func (h *Handler) listStuckSubmissions(w http.ResponseWriter, r *http.Request) error {
	lim, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	items, err := h.svc.ListStuckSubmissions(r.Context(), actorFromRequest(r), int32(lim))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"submissions": items})
	return nil
}

func (h *Handler) triggerReconciliation(w http.ResponseWriter, r *http.Request) error {
	var req TriggerReconciliationInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	rep, err := h.svc.RunProviderReconciliation(r.Context(), actorFromRequest(r), req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, rep)
	return nil
}

func (h *Handler) listReconciliationRecords(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	var mID *uuid.UUID
	if rawM := strings.TrimSpace(q.Get("merchant_id")); rawM != "" {
		id, err := parseUUID(rawM, ErrDisputeNotFound)
		if err != nil {
			return err
		}
		mID = &id
	}
	lim, _ := strconv.Atoi(q.Get("limit"))
	items, err := h.svc.ListReconciliationRecords(r.Context(), actorFromRequest(r), mID, q.Get("status"), q.Get("provider"), int32(lim))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"records": items})
	return nil
}

func (h *Handler) resolveReconRecord(w http.ResponseWriter, r *http.Request) error {
	rid, err := parseUUID(r.PathValue("rid"), ErrReconciliationNotFound)
	if err != nil {
		return err
	}
	var req ResolveReconInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	rec, err := h.svc.ResolveReconciliationRecord(r.Context(), actorFromRequest(r), rid, req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, rec)
	return nil
}

func (h *Handler) workerTick(w http.ResponseWriter, r *http.Request) error {
	dlSum, err := h.svc.ProcessDueDeadlines(r.Context(), 50)
	if err != nil {
		return err
	}
	subSum, err := h.svc.ProcessDueSubmissions(r.Context(), "admin-manual-tick", 50)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, WorkerTickSummary{
		WarningsSent:         dlSum.WarningsSent,
		DeadlinesEscalated:   dlSum.DeadlinesEscalated,
		DeadlinesExpired:     dlSum.DeadlinesExpired,
		SubmissionsProcessed: subSum.SubmissionsProcessed,
		SubmissionsRecovered: subSum.SubmissionsRecovered,
	})
	return nil
}

var _ = errors.New
var _ = bytes.MinRead

func (s *Service) maxEvidenceBytes() int64 {
	if s != nil && s.storage != nil && s.storage.MaxSizeBytes() > 0 {
		return s.storage.MaxSizeBytes()
	}
	return 10 << 20
}

func sanitizeDispositionFilename(raw string) string {
	base := filepath.Base(strings.TrimSpace(raw))
	clean := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '"' || r == '\\' || r == ';' {
			return '_'
		}
		return r
	}, base)
	if clean == "" || clean == "." || clean == ".." {
		return "evidence.bin"
	}
	return clean
}
