package checkout

import (
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/google/uuid"
)

var checkoutTmpl = template.Must(template.New("checkout").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width,initial-scale=1">
  <title>Paynest Checkout — {{.Title}}</title>
  <style>
    :root { color-scheme: dark; }
    * { box-sizing: border-box; }
    body {
      margin: 0; font-family: ui-sans-serif, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
      background: radial-gradient(circle at top right, #162244 0%, #070B18 55%);
      color: #F5F7FF; min-height: 100vh; display: flex; align-items: center; justify-content: center; padding: 24px;
    }
    .shell {
      width: 100%; max-width: 480px; background: #111A30; border: 1px solid rgba(148,163,184,0.16);
      border-radius: 16px; padding: 28px; box-shadow: 0 24px 64px rgba(0,0,0,0.45);
    }
    .brand { display: flex; align-items: center; gap: 10px; font-weight: 700; letter-spacing: 0.02em; font-size: 16px; color: #F5F7FF; margin-bottom: 20px; }
    .meta { color: #9AA8C4; font-size: 13px; margin-bottom: 4px; }
    h1 { font-size: 20px; margin: 4px 0 8px; }
    .amount { font-size: 32px; font-weight: 700; font-variant-numeric: tabular-nums; margin: 12px 0; color: #43D9F5; }
    .desc { color: #9AA8C4; font-size: 14px; line-height: 1.5; margin-bottom: 20px; }
    .badge { display: inline-block; padding: 4px 10px; border-radius: 999px; font-size: 12px; font-weight: 600; background: #17223B; color: #F5F7FF; border: 1px solid rgba(148,163,184,0.2); margin-bottom: 16px; }
    .badge.ok { background: rgba(53,214,160,0.14); color: #35D6A0; border-color: rgba(53,214,160,0.35); }
    .badge.err { background: rgba(241,109,131,0.14); color: #F16D83; border-color: rgba(241,109,131,0.35); }
    .card { background: #0C1224; border: 1px solid rgba(148,163,184,0.14); border-radius: 12px; padding: 16px; margin-top: 14px; }
    label { display: block; font-size: 12px; color: #9AA8C4; margin-bottom: 6px; margin-top: 10px; }
    input, select {
      width: 100%; padding: 10px 12px; border-radius: 8px; border: 1px solid rgba(148,163,184,0.22);
      background: #17223B; color: #F5F7FF; font-size: 14px;
    }
    button {
      width: 100%; margin-top: 14px; padding: 12px; border-radius: 10px; border: 0; cursor: pointer;
      background: linear-gradient(135deg, #4F8CFF, #815BFF); color: #fff; font-weight: 600; font-size: 14px;
    }
    button.secondary { background: #17223B; border: 1px solid rgba(148,163,184,0.24); margin-top: 10px; }
    .notice { background: rgba(241,109,131,0.12); border: 1px solid rgba(241,109,131,0.3); color: #F16D83; padding: 12px; border-radius: 10px; font-size: 13px; margin-bottom: 14px; }
    .mono { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 12px; color: #9AA8C4; word-break: break-all; }
    .note { font-size: 12px; color: #9AA8C4; margin-top: 14px; }
  </style>
</head>
<body>
  <main class="shell">
    <div class="brand">
      <svg width="24" height="24" viewBox="0 0 24 24" fill="none" aria-hidden="true">
        <rect width="24" height="24" rx="6" fill="#4F8CFF"/>
        <path d="M8 17V7h5.2a3.3 3.3 0 0 1 0 6.6H8" stroke="#fff" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"/>
      </svg>
      <span>Paynest Hosted Checkout</span>
    </div>

    <div class="meta">{{.MerchantDisplay}}</div>
    <h1>{{.Title}}</h1>
    {{if .Description}}<p class="desc">{{.Description}}</p>{{end}}
    <div class="amount">{{.FormattedAmount}}</div>
    <div class="badge {{.StatusClass}}">Session: {{.View.Session.Status}}{{if .View.LatestPayment}} · Payment: {{.View.LatestPayment.Status}}{{end}}</div>

    {{if .ErrorMessage}}<div class="notice" role="alert">{{.ErrorMessage}}</div>{{end}}

    {{if .IsCompleted}}
      <div class="card">
        <div><strong>Payment confirmed</strong></div>
        <div class="mono" style="margin-top:8px">Payment ID: {{.View.LatestPayment.ID}}</div>
        <div class="mono">Method: {{.View.LatestPayment.PaymentMethod}}</div>
        {{if .View.LatestPayment.InternalTransactionID}}
          <div class="mono">Ledger TX: {{.View.LatestPayment.InternalTransactionID}}</div>
        {{end}}
      </div>
    {{else if .IsTerminalClosed}}
      <div class="notice">This checkout session is {{.View.Session.Status}} and can no longer accept payments.</div>
    {{else}}
      {{if .HasWalletMethod}}
      <form class="card" method="post" action="/checkout/{{.View.RawToken}}/pay">
        <input type="hidden" name="csrf_token" value="{{.View.CSRFToken}}">
        <input type="hidden" name="payment_method" value="paynest_wallet">
        <input type="hidden" name="idempotency_key" value="{{.WalletIdempotency}}">
        <strong>Pay with Paynest Wallet</strong>
        {{if .HasAuthenticator}}
          <label for="email">Paynest Account Email</label>
          <input id="email" name="email" type="email" required placeholder="customer@example.com">
          <label for="password">Password</label>
          <input id="password" name="password" type="password" required>
        {{end}}
        <label for="wallet_id">Payer Wallet ID ({{.View.Session.Currency}})</label>
        <input id="wallet_id" name="wallet_id" required placeholder="UUID of your {{.View.Session.Currency}} wallet">
        <button type="submit">Pay {{.FormattedAmount}} from Wallet</button>
      </form>
      {{end}}

      {{if .ExternalMethods}}
      <form class="card" method="post" action="/checkout/{{.View.RawToken}}/pay">
        <input type="hidden" name="csrf_token" value="{{.View.CSRFToken}}">
        <input type="hidden" name="idempotency_key" value="{{.ProviderIdempotency}}">
        <strong>External Checkout (Sandbox Provider)</strong>
        <label for="payment_method">Payment Method</label>
        <select id="payment_method" name="payment_method">
          {{range .ExternalMethods}}
            <option value="{{.}}">{{.}}</option>
          {{end}}
        </select>
        <label for="customer_email">Receipt Email (optional)</label>
        <input id="customer_email" name="customer_email" type="email" value="{{.View.Session.CustomerEmail}}" placeholder="customer@example.com">
        <button type="submit">Continue to Provider Authorization</button>
      </form>
      {{end}}

      {{if .View.LatestPayment}}
        {{if eq .View.LatestPayment.Status "PENDING"}}
        <form method="post" action="/checkout/{{.View.RawToken}}/cancel">
          <input type="hidden" name="csrf_token" value="{{.View.CSRFToken}}">
          <button class="secondary" type="submit">Cancel Pending Attempt</button>
        </form>
        {{end}}
      {{end}}
      <p class="note">Paynest never collects or stores raw card numbers or CVVs on hosted checkout.</p>
    {{end}}
  </main>
</body>
</html>`))

var sandboxTmpl = template.Must(template.New("sandbox").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width,initial-scale=1">
  <title>Sandbox Payment Gateway Authorization</title>
  <style>
    body { margin:0; font-family: ui-sans-serif, -apple-system, sans-serif; background:#080D1A; color:#F5F7FF; display:flex; align-items:center; justify-content:center; min-height:100vh; padding:24px; }
    .box { max-width:440px; width:100%; background:#111A30; border:1px solid rgba(148,163,184,0.16); border-radius:16px; padding:28px; }
    h1 { font-size:18px; margin:0 0 8px; }
    .amt { font-size:28px; font-weight:700; color:#43D9F5; margin:12px 0; font-variant-numeric: tabular-nums; }
    .mono { font-family: ui-monospace, monospace; font-size:12px; color:#9AA8C4; word-break:break-all; margin-bottom:14px; }
    button { width:100%; padding:12px; border-radius:10px; border:0; font-weight:600; cursor:pointer; margin-top:10px; font-size:14px; }
    .ok { background:#35D6A0; color:#052219; }
    .fail { background:#F16D83; color:#2B0710; }
  </style>
</head>
<body>
  <main class="box">
    <h1>Sandbox Hosted Payment Authorization</h1>
    <div class="amt">{{.FormattedAmount}}</div>
    <div class="mono">Reference: {{.Payment.ProviderReference}}<br>Method: {{.Payment.PaymentMethod}} · Status: {{.Payment.Status}}</div>
    <p style="font-size:13px;color:#9AA8C4">Simulated test provider — zero real money moves. Confirmation triggers server-side verification.</p>
    <form method="post" action="/checkout/sandbox/{{.Payment.ProviderReference}}/complete">
      <input type="hidden" name="session_token" value="{{.SessionToken}}">
      <input type="hidden" name="csrf_token" value="{{.CSRFToken}}">
      <button class="ok" name="outcome" value="success" type="submit">Simulate Payment Success</button>
      <button class="fail" name="outcome" value="fail" type="submit">Simulate Payment Failure</button>
    </form>
  </main>
</body>
</html>`))

type htmlCheckoutData struct {
	View                HostedCheckoutView
	MerchantDisplay     string
	Title               string
	Description         string
	FormattedAmount     string
	StatusClass         string
	ErrorMessage        string
	IsCompleted         bool
	IsTerminalClosed    bool
	HasWalletMethod     bool
	HasAuthenticator    bool
	ExternalMethods     []string
	WalletIdempotency   string
	ProviderIdempotency string
}

func (h *Handler) htmlOpenPublicLink(w http.ResponseWriter, r *http.Request) {
	created, err := h.svc.OpenSessionByPublicID(r.Context(), r.PathValue("public_id"))
	if err != nil {
		writeHTMLError(w, http.StatusNotFound, "Payment Link Unavailable", err.Error())
		return
	}
	http.Redirect(w, r, "/checkout/"+created.SessionToken, http.StatusSeeOther)
}

func (h *Handler) htmlCheckoutPage(w http.ResponseWriter, r *http.Request) {
	h.renderCheckout(w, r, r.PathValue("session_token"), r.URL.Query().Get("error"))
}

func (h *Handler) renderCheckout(w http.ResponseWriter, r *http.Request, token, errMsg string) {
	view, err := h.svc.GetHostedCheckoutViewByToken(r.Context(), token)
	if err != nil {
		writeHTMLError(w, http.StatusNotFound, "Checkout Session Not Found", "This checkout link is invalid or no longer available.")
		return
	}
	title := view.Title
	if title == "" {
		title = "Payment Request"
	}
	statusClass := ""
	if view.Session.Status == string(SessionCompleted) {
		statusClass = "ok"
	} else if view.Session.Status == string(SessionExpired) || view.Session.Status == string(SessionCancelled) {
		statusClass = "err"
	}

	var ext []string
	hasWallet := slices.Contains(view.AvailableMethods, MethodPaynestWallet)
	for _, m := range view.AvailableMethods {
		if m != MethodPaynestWallet {
			ext = append(ext, m)
		}
	}

	data := htmlCheckoutData{
		View:                view,
		MerchantDisplay:     view.MerchantDisplay,
		Title:               title,
		Description:         view.Description,
		FormattedAmount:     view.FormattedAmount,
		StatusClass:         statusClass,
		ErrorMessage:        errMsg,
		IsCompleted:         view.Session.Status == string(SessionCompleted) && view.LatestPayment != nil && view.LatestPayment.Status == string(StateSucceeded),
		IsTerminalClosed:    view.Session.Status == string(SessionExpired) || view.Session.Status == string(SessionCancelled),
		HasWalletMethod:     hasWallet,
		HasAuthenticator:    h.svc.auth != nil,
		ExternalMethods:     ext,
		WalletIdempotency:   uuid.NewString(),
		ProviderIdempotency: uuid.NewString(),
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_ = checkoutTmpl.Execute(w, data)
}

func (h *Handler) htmlCheckoutPay(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("session_token")
	view, err := h.svc.GetHostedCheckoutViewByToken(r.Context(), token)
	if err != nil {
		writeHTMLError(w, http.StatusNotFound, "Checkout Session Not Found", "Invalid session.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		h.renderCheckout(w, r, token, "Invalid form submission.")
		return
	}
	hash := HashToken(token)
	if !h.svc.CheckCSRF(hash, r.FormValue("csrf_token")) {
		writeHTMLError(w, http.StatusForbidden, "Forbidden", "Invalid security token; please reload the checkout page.")
		return
	}

	method := strings.TrimSpace(r.FormValue("payment_method"))
	idemKey := strings.TrimSpace(r.FormValue("idempotency_key"))
	if idemKey == "" {
		idemKey = uuid.NewString()
	}

	var customerID *uuid.UUID
	var walletID *uuid.UUID
	scenario := "pending"

	if method == MethodPaynestWallet {
		if h.svc.auth == nil {
			h.renderCheckout(w, r, token, "Browser wallet sign-in is disabled; pay via authenticated /v1/checkout/sessions/{id}/pay API.")
			return
		}
		uid, _, authErr := h.svc.auth.LoginUser(r.Context(), r.FormValue("email"), r.FormValue("password"))
		if authErr != nil {
			h.renderCheckout(w, r, token, "Invalid Paynest account credentials.")
			return
		}
		wid, wErr := uuid.Parse(strings.TrimSpace(r.FormValue("wallet_id")))
		if wErr != nil {
			h.renderCheckout(w, r, token, "Please enter a valid payer wallet UUID.")
			return
		}
		customerID = &uid
		walletID = &wid
		scenario = ""
	}

	p, _, payErr := h.svc.PaySession(r.Context(), customerID, view.Session.ID, idemKey, PaySessionInput{
		PaymentMethod: method,
		WalletID:      walletID,
		Scenario:      scenario,
		CustomerEmail: r.FormValue("customer_email"),
	})
	if payErr != nil {
		h.renderCheckout(w, r, token, payErr.Error())
		return
	}
	if p.Status == string(StatePending) && p.ProviderActionURL != "" {
		http.Redirect(w, r, p.ProviderActionURL+"?session_token="+url.QueryEscape(token), http.StatusSeeOther)
		return
	}
	http.Redirect(w, r, "/checkout/"+token, http.StatusSeeOther)
}

func (h *Handler) htmlCheckoutCancel(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("session_token")
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil || !h.svc.CheckCSRF(HashToken(token), r.FormValue("csrf_token")) {
		writeHTMLError(w, http.StatusForbidden, "Forbidden", "Invalid security token.")
		return
	}
	_ = h.svc.CancelSessionByToken(r.Context(), token)
	http.Redirect(w, r, "/checkout/"+token, http.StatusSeeOther)
}

func (h *Handler) htmlSandboxPage(w http.ResponseWriter, r *http.Request) {
	ref := r.PathValue("provider_ref")
	p, err := h.svc.GetPaymentByAnyProviderRef(r.Context(), ref)
	if err != nil {
		writeHTMLError(w, http.StatusNotFound, "Sandbox Session Not Found", "Unknown payment reference.")
		return
	}
	sessionToken := strings.TrimSpace(r.URL.Query().Get("session_token"))
	csrf := ""
	if sessionToken != "" {
		csrf = computeCSRF(h.svc.csrfKey, HashToken(sessionToken))
	} else {
		csrf = computeCSRF(h.svc.csrfKey, ref)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = sandboxTmpl.Execute(w, struct {
		Payment         Payment
		FormattedAmount string
		SessionToken    string
		CSRFToken       string
	}{
		Payment:         p,
		FormattedAmount: formatMinor(p.Amount, p.Currency),
		SessionToken:    sessionToken,
		CSRFToken:       csrf,
	})
}

func (h *Handler) htmlSandboxComplete(w http.ResponseWriter, r *http.Request) {
	ref := r.PathValue("provider_ref")
	p, err := h.svc.GetPaymentByAnyProviderRef(r.Context(), ref)
	if err != nil {
		writeHTMLError(w, http.StatusNotFound, "Sandbox Session Not Found", "Unknown payment reference.")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		writeHTMLError(w, http.StatusBadRequest, "Bad Request", "Malformed form.")
		return
	}
	sessionToken := strings.TrimSpace(r.FormValue("session_token"))
	expectedScope := ref
	if sessionToken != "" {
		expectedScope = HashToken(sessionToken)
	}
	if !h.svc.CheckCSRF(expectedScope, r.FormValue("csrf_token")) {
		writeHTMLError(w, http.StatusForbidden, "Forbidden", "Invalid CSRF token.")
		return
	}

	outcome := strings.TrimSpace(r.FormValue("outcome"))
	if _, verErr := h.svc.VerifyPayment(r.Context(), p.ID, outcome, "provider_sandbox_ui", p.ProviderReference); verErr != nil {
		if sessionToken != "" {
			http.Redirect(w, r, "/checkout/"+sessionToken+"?error="+url.QueryEscape(verErr.Error()), http.StatusSeeOther)
			return
		}
		writeHTMLError(w, http.StatusUnprocessableEntity, "Verification Failed", verErr.Error())
		return
	}
	if sessionToken != "" {
		http.Redirect(w, r, "/checkout/"+sessionToken, http.StatusSeeOther)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = fmt.Fprintf(w, "<html><body><p>Payment verified: outcome=%s</p></body></html>", template.HTMLEscapeString(outcome))
}

func writeHTMLError(w http.ResponseWriter, status int, heading, msg string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, "<!doctype html><html><body style='font-family:sans-serif;background:#070B18;color:#F5F7FF;padding:40px'><h1>%s</h1><p>%s</p></body></html>",
		template.HTMLEscapeString(heading), template.HTMLEscapeString(msg))
}

var _ = idempotency.KeyHeader
