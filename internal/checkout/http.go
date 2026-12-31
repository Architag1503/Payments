package checkout

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/fiston-user/payments/internal/platform/httpx"
	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/fiston-user/payments/internal/platform/storage"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/wallet"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
)

// Handler serves Payment Links, Checkout Sessions, Payments, Reporting, and Hosted Checkout HTML.
type Handler struct {
	svc      *Service
	verifier *authn.Verifier
}

// NewHandler creates a checkout HTTP handler.
func NewHandler(svc *Service, verifier *authn.Verifier) *Handler {
	return &Handler{svc: svc, verifier: verifier}
}

// RegisterAuthenticated registers merchant/authenticated routes (mounted inside verifier.Require).
func (h *Handler) RegisterAuthenticated(mux *http.ServeMux) {
	mux.Handle("POST /v1/payment-links", httpx.HandlerFunc(h.createPaymentLink))
	mux.Handle("GET /v1/payment-links", httpx.HandlerFunc(h.listPaymentLinks))
	mux.Handle("GET /v1/payment-links/{id}", httpx.HandlerFunc(h.getPaymentLink))
	mux.Handle("PATCH /v1/payment-links/{id}", httpx.HandlerFunc(h.updatePaymentLink))
	mux.Handle("POST /v1/payment-links/{id}/deactivate", httpx.HandlerFunc(h.deactivatePaymentLink))
	mux.Handle("GET /v1/payment-links/{id}/payments", httpx.HandlerFunc(h.listLinkPayments))

	mux.Handle("GET /v1/checkout/sessions/{id}", httpx.HandlerFunc(h.getSession))
	mux.Handle("GET /v1/payments", httpx.HandlerFunc(h.listPayments))
	mux.Handle("GET /v1/payments/report.csv", httpx.HandlerFunc(h.exportPaymentsCSV))
	mux.Handle("GET /v1/payments/{id}", httpx.HandlerFunc(h.getPayment))
	mux.Handle("GET /v1/payments/{id}/receipt", httpx.HandlerFunc(h.getPaymentReceipt))
	mux.Handle("POST /v1/payments/{id}/verify", httpx.HandlerFunc(h.verifyPayment))
	mux.Handle("POST /v1/payments/{id}/refund", httpx.HandlerFunc(h.refundPayment))
	mux.Handle("GET /v1/payments/{id}/refunds", httpx.HandlerFunc(h.listPaymentRefunds))
	mux.Handle("GET /v1/analytics/payments", httpx.HandlerFunc(h.analytics))
}

// RegisterPublicCheckout registers customer-facing checkout session APIs and hosted HTML routes.
// Authorization header is verified optionally so authenticated Paynest Wallet payments
// work alongside public anonymous external checkout sessions.
func (h *Handler) RegisterPublicCheckout(mux *http.ServeMux) {
	mux.Handle("POST /v1/checkout/sessions", httpx.HandlerFunc(h.createSession))
	mux.Handle("GET /v1/checkout/tokens/{token}", httpx.HandlerFunc(h.getSessionByToken))
	mux.Handle("POST /v1/checkout/sessions/{id}/pay", httpx.HandlerFunc(h.paySession))
	mux.Handle("POST /v1/checkout/tokens/{token}/pay", httpx.HandlerFunc(h.paySessionByToken))

	mux.HandleFunc("GET /pay/{public_id}", h.htmlOpenPublicLink)
	mux.HandleFunc("GET /checkout/{session_token}", h.htmlCheckoutPage)
	mux.HandleFunc("POST /checkout/{session_token}/pay", h.htmlCheckoutPay)
	mux.HandleFunc("POST /checkout/{session_token}/cancel", h.htmlCheckoutCancel)
	mux.HandleFunc("GET /checkout/sandbox/{provider_ref}", h.htmlSandboxPage)
	mux.HandleFunc("POST /checkout/sandbox/{provider_ref}/complete", h.htmlSandboxComplete)
}

func (h *Handler) optionalUser(r *http.Request) (*uuid.UUID, error) {
	authHdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if authHdr == "" {
		return nil, nil
	}
	if h.verifier == nil {
		return nil, apperr.ErrUnauthenticated
	}
	const prefix = "Bearer "
	if !strings.HasPrefix(authHdr, prefix) {
		return nil, authn.ErrInvalidToken
	}
	u, err := h.verifier.Verify(strings.TrimPrefix(authHdr, prefix))
	if err != nil {
		return nil, err
	}
	id := u.ID
	return &id, nil
}

func callerUserID(r *http.Request) uuid.UUID {
	u, _ := authn.UserID(r.Context())
	return u
}

func parseUUIDParam(r *http.Request, name string, notFoundErr error) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue(name))
	if err != nil || id == uuid.Nil {
		return uuid.Nil, notFoundErr
	}
	return id, nil
}

func (h *Handler) createPaymentLink(w http.ResponseWriter, r *http.Request) error {
	key := r.Header.Get(idempotency.KeyHeader)
	if key == "" || len(key) > 255 {
		return idempotency.ErrKeyRequired
	}
	var req CreatePaymentLinkInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	link, replayed, err := h.svc.CreatePaymentLink(r.Context(), callerUserID(r), key, req)
	if err != nil {
		return err
	}
	if replayed {
		w.Header().Set(idempotency.ReplayedHeader, "true")
	}
	w.Header().Set("Location", "/v1/payment-links/"+link.ID.String())
	httpx.WriteJSON(w, r, http.StatusCreated, link)
	return nil
}

func (h *Handler) listPaymentLinks(w http.ResponseWriter, r *http.Request) error {
	limit, err := httpx.QueryInt(r, "limit", 20)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	page, err := h.svc.ListPaymentLinks(r.Context(), callerUserID(r), ListLinksFilter{
		Status:   q.Get("status"),
		Currency: q.Get("currency"),
		Cursor:   q.Get("cursor"),
		Limit:    limit,
	})
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, page)
	return nil
}

func (h *Handler) getPaymentLink(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUIDParam(r, "id", ErrPaymentLinkNotFound)
	if err != nil {
		return err
	}
	link, err := h.svc.GetPaymentLink(r.Context(), callerUserID(r), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, link)
	return nil
}

func (h *Handler) updatePaymentLink(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUIDParam(r, "id", ErrPaymentLinkNotFound)
	if err != nil {
		return err
	}
	var req UpdatePaymentLinkInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	link, err := h.svc.UpdatePaymentLink(r.Context(), callerUserID(r), id, req)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, link)
	return nil
}

func (h *Handler) deactivatePaymentLink(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUIDParam(r, "id", ErrPaymentLinkNotFound)
	if err != nil {
		return err
	}
	link, err := h.svc.DeactivatePaymentLink(r.Context(), callerUserID(r), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, link)
	return nil
}

func (h *Handler) listLinkPayments(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUIDParam(r, "id", ErrPaymentLinkNotFound)
	if err != nil {
		return err
	}
	limit, err := httpx.QueryInt(r, "limit", 20)
	if err != nil {
		return err
	}
	items, err := h.svc.ListPaymentsByLink(r.Context(), callerUserID(r), id, limit)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"payments": items})
	return nil
}

func (h *Handler) createSession(w http.ResponseWriter, r *http.Request) error {
	userID, err := h.optionalUser(r)
	if err != nil {
		return err
	}
	var req CreateSessionInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	key := r.Header.Get(idempotency.KeyHeader)
	if len(key) > 255 {
		return idempotency.ErrKeyRequired
	}
	created, replayed, err := h.svc.CreateCheckoutSession(r.Context(), userID, key, req)
	if err != nil {
		return err
	}
	if replayed {
		w.Header().Set(idempotency.ReplayedHeader, "true")
	}
	w.Header().Set("Location", "/v1/checkout/sessions/"+created.Session.ID.String())
	httpx.WriteJSON(w, r, http.StatusCreated, created)
	return nil
}

func (h *Handler) getSession(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUIDParam(r, "id", ErrSessionNotFound)
	if err != nil {
		return err
	}
	sess, latest, err := h.svc.GetCheckoutSessionByID(r.Context(), callerUserID(r), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]any{"session": sess, "latest_payment": latest})
	return nil
}

func (h *Handler) getSessionByToken(w http.ResponseWriter, r *http.Request) error {
	view, err := h.svc.GetHostedCheckoutViewByToken(r.Context(), r.PathValue("token"))
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, view)
	return nil
}

func (h *Handler) paySession(w http.ResponseWriter, r *http.Request) error {
	userID, err := h.optionalUser(r)
	if err != nil {
		return err
	}
	id, err := parseUUIDParam(r, "id", ErrSessionNotFound)
	if err != nil {
		return err
	}
	var req PaySessionInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	return h.writePayResult(w, r, userID, id, req)
}

func (h *Handler) paySessionByToken(w http.ResponseWriter, r *http.Request) error {
	userID, err := h.optionalUser(r)
	if err != nil {
		return err
	}
	view, err := h.svc.GetHostedCheckoutViewByToken(r.Context(), r.PathValue("token"))
	if err != nil {
		return err
	}
	var req PaySessionInput
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		return err
	}
	return h.writePayResult(w, r, userID, view.Session.ID, req)
}

func (h *Handler) writePayResult(w http.ResponseWriter, r *http.Request, userID *uuid.UUID, sessionID uuid.UUID, req PaySessionInput) error {
	key := r.Header.Get(idempotency.KeyHeader)
	if key == "" || len(key) > 255 {
		return idempotency.ErrKeyRequired
	}
	p, replayed, err := h.svc.PaySession(r.Context(), userID, sessionID, key, req)
	if err != nil {
		return err
	}
	if replayed {
		w.Header().Set(idempotency.ReplayedHeader, "true")
	}
	status := http.StatusOK
	if p.Status == string(StatePending) || p.Status == string(StateProcessing) {
		status = http.StatusAccepted
	}
	httpx.WriteJSON(w, r, status, p)
	return nil
}

func (h *Handler) getPayment(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUIDParam(r, "id", ErrPaymentNotFound)
	if err != nil {
		return err
	}
	detail, err := h.svc.GetPaymentDetail(r.Context(), callerUserID(r), id)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, detail)
	return nil
}

func (h *Handler) verifyPayment(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUIDParam(r, "id", ErrPaymentNotFound)
	if err != nil {
		return err
	}
	caller := callerUserID(r)
	if _, err := h.svc.GetPaymentDetail(r.Context(), caller, id); err != nil {
		return err
	}
	p, err := h.svc.VerifyPayment(r.Context(), id, "", "api", caller.String())
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, p)
	return nil
}

func (h *Handler) getPaymentReceipt(w http.ResponseWriter, r *http.Request) error {
	id, err := parseUUIDParam(r, "id", ErrPaymentNotFound)
	if err != nil {
		return err
	}
	caller := callerUserID(r)
	detail, err := h.svc.GetPaymentDetail(r.Context(), caller, id)
	if err != nil {
		return err
	}
	if detail.Payment.Status != string(StateSucceeded) {
		return apperr.NewRule("receipt_unavailable", "receipt is only available for succeeded payments")
	}

	receipt := map[string]any{
		"receipt_id":              detail.Payment.ID,
		"payment_id":              detail.Payment.ID,
		"payment_link_id":         detail.Payment.PaymentLinkID,
		"internal_transaction_id": detail.Payment.InternalTransactionID,
		"amount":                  detail.Payment.Amount,
		"currency":                detail.Payment.Currency,
		"formatted_amount":        detail.Payment.FormattedAmount,
		"payment_method":          detail.Payment.PaymentMethod,
		"provider":                detail.Payment.Provider,
		"provider_reference":      detail.Payment.ProviderReference,
		"settled_at":              detail.Payment.SettledAt,
	}

	// Optionally archive receipt artifact in private Neon Object Storage when enabled
	// and caller is the merchant, storing only the object metadata reference.
	if h.svc.assets != nil && detail.Payment.MerchantID == caller {
		if detail.Payment.ReceiptAssetID == nil {
			raw, _ := json.MarshalIndent(receipt, "", "  ")
			asset, upErr := h.svc.assets.Upload(r.Context(), caller, wallet.UploadAssetInput{
				Category:    storage.CategoryReceipts,
				ResourceID:  detail.Payment.ID.String(),
				Filename:    "receipt-" + detail.Payment.ID.String() + ".json",
				ContentType: "application/json",
				Body:        bytes.NewReader(raw),
			})
			if upErr == nil {
				assetID := asset.ID
				if updated, attErr := h.svc.q().AttachPaymentReceipt(r.Context(), walletdb.AttachPaymentReceiptParams{
					ReceiptAssetID: &assetID,
					ID:             detail.Payment.ID,
					MerchantID:     caller,
				}); attErr == nil {
					receipt["receipt_asset_id"] = updated.ReceiptAssetID
				}
			}
		} else {
			receipt["receipt_asset_id"] = detail.Payment.ReceiptAssetID
		}
		if aid, ok := receipt["receipt_asset_id"].(*uuid.UUID); ok && aid != nil {
			if dl, dlErr := h.svc.assets.PresignedDownloadURL(r.Context(), caller, *aid); dlErr == nil {
				receipt["receipt_download_url"] = dl.DownloadURL
				receipt["receipt_download_expires_at"] = dl.ExpiresAt
			}
		}
	}
	httpx.WriteJSON(w, r, http.StatusOK, receipt)
	return nil
}

func (h *Handler) listPayments(w http.ResponseWriter, r *http.Request) error {
	f, err := parsePaymentsFilter(r)
	if err != nil {
		return err
	}
	page, err := h.svc.ListMerchantPayments(r.Context(), callerUserID(r), f)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, page)
	return nil
}

func (h *Handler) exportPaymentsCSV(w http.ResponseWriter, r *http.Request) error {
	f, err := parsePaymentsFilter(r)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="payments-report.csv"`)
	w.WriteHeader(http.StatusOK)
	return h.svc.ExportPaymentsCSV(r.Context(), w, callerUserID(r), f)
}

func (h *Handler) analytics(w http.ResponseWriter, r *http.Request) error {
	from, to, err := parseTimeWindow(r)
	if err != nil {
		return err
	}
	report, err := h.svc.GetMerchantAnalytics(r.Context(), callerUserID(r), from, to)
	if err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, report)
	return nil
}

func parsePaymentsFilter(r *http.Request) (PaymentsFilter, error) {
	limit, err := httpx.QueryInt(r, "limit", 20)
	if err != nil {
		return PaymentsFilter{}, err
	}
	from, to, err := parseTimeWindow(r)
	if err != nil {
		return PaymentsFilter{}, err
	}
	q := r.URL.Query()
	var linkID *uuid.UUID
	if raw := strings.TrimSpace(q.Get("payment_link_id")); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			var v apperr.ValidationError
			v.Add("payment_link_id", "must be a UUID")
			return PaymentsFilter{}, v.Err()
		}
		linkID = &id
	}
	return PaymentsFilter{
		Status:        q.Get("status"),
		Currency:      q.Get("currency"),
		PaymentMethod: q.Get("payment_method"),
		PaymentLinkID: linkID,
		From:          from,
		To:            to,
		Cursor:        q.Get("cursor"),
		Limit:         limit,
	}, nil
}

func parseTimeWindow(r *http.Request) (*time.Time, *time.Time, error) {
	q := r.URL.Query()
	var v apperr.ValidationError
	parseOne := func(key string, endOfDay bool) *time.Time {
		raw := strings.TrimSpace(q.Get(key))
		if raw == "" {
			return nil
		}
		if t, err := time.Parse(time.RFC3339, raw); err == nil {
			utc := t.UTC()
			return &utc
		}
		if t, err := time.Parse(time.DateOnly, raw); err == nil {
			if endOfDay {
				t = t.Add(24 * time.Hour)
			}
			utc := t.UTC()
			return &utc
		}
		v.Add(key, "must be RFC3339 or YYYY-MM-DD")
		return nil
	}
	from := parseOne("from", false)
	to := parseOne("to", true)
	if from != nil && to != nil && !to.After(*from) {
		v.Add("to", "must be after from")
	}
	if err := v.Err(); err != nil {
		return nil, nil, err
	}
	return from, to, nil
}

// HandleInternalWebhookRPC validates and applies an inbound provider callback inside checkout Service.
func (s *Service) HandleProviderWebhookHTTP(w http.ResponseWriter, r *http.Request) error {
	var evt provider.WebhookEvent
	if err := httpx.DecodeJSON(w, r, &evt); err != nil {
		return err
	}
	if err := s.HandleProviderEvent(r.Context(), evt); err != nil {
		return err
	}
	httpx.WriteJSON(w, r, http.StatusOK, map[string]bool{"ok": true})
	return nil
}
