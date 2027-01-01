package gateway_test

import (
	"crypto/ed25519"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fiston-user/payments/internal/auth"
	"github.com/fiston-user/payments/internal/gateway"
	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/google/uuid"
)

func TestMilestone3GatewayRoutesAndSecurityHeaders(t *testing.T) {
	t.Parallel()
	walletSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Upstream", "wallet:"+r.Method+":"+r.URL.Path)
		w.WriteHeader(http.StatusOK)
	}))
	defer walletSrv.Close()

	webhookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Upstream", "webhook:"+r.Method+":"+r.URL.Path)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer webhookSrv.Close()

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signer := auth.NewSigner(priv, 10*time.Minute)
	token, err := signer.Issue(uuid.New(), time.Now())
	if err != nil {
		t.Fatal(err)
	}

	wURL, _ := url.Parse(walletSrv.URL)
	whURL, _ := url.Parse(webhookSrv.URL)
	gw := gateway.New(gateway.Config{
		WalletAPI: wURL,
		Webhooks:  whURL,
		Verifier:  authn.NewVerifier(pub),
		Redis:     testRedis(t),
		IPLimit:   20,
		UserLimit: 20,
		Logger:    slog.New(slog.DiscardHandler),
	})

	// 1. Authenticated merchant & routing routes reject unauthenticated callers with 401 and forward valid JWT.
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/v1/payment-links"},
		{http.MethodGet, "/v1/analytics/payments"},
		{http.MethodGet, "/v1/payments/report.csv"},
		{http.MethodGet, "/v1/providers"},
		{http.MethodGet, "/v1/providers/sandbox_a/health"},
		{http.MethodPost, "/v1/routing/policies"},
		{http.MethodGet, "/v1/routing/decisions"},
		{http.MethodGet, "/v1/routing/analytics"},
		{http.MethodGet, "/v1/payments/" + uuid.NewString() + "/routing"},
		{http.MethodGet, "/v1/analytics/overview"},
		{http.MethodGet, "/v1/categories"},
		{http.MethodGet, "/v1/transactions/" + uuid.NewString() + "/category"},
		{http.MethodGet, "/v1/categorization/rules"},
		{http.MethodPost, "/v1/budgets"},
		{http.MethodPost, "/v1/savings-goals"},
		{http.MethodPost, "/v1/admin/analytics/reconcile"},
	} {
		rr := httptest.NewRecorder()
		gw.ServeHTTP(rr, httptest.NewRequest(tc.method, tc.path, nil))
		if rr.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without token = %d, want 401", tc.method, tc.path, rr.Code)
		}

		reqAuth := httptest.NewRequest(tc.method, tc.path, nil)
		reqAuth.Header.Set("Authorization", "Bearer "+token)
		rrAuth := httptest.NewRecorder()
		gw.ServeHTTP(rrAuth, reqAuth)
		if rrAuth.Code != http.StatusOK || rrAuth.Header().Get("X-Upstream") != "wallet:"+tc.method+":"+tc.path {
			t.Errorf("%s %s with token = %d upstream=%q", tc.method, tc.path, rrAuth.Code, rrAuth.Header().Get("X-Upstream"))
		}
	}

	// 2. Public checkout page forwards cleanly with HTML-friendly script-free CSP.
	rrHTML := httptest.NewRecorder()
	gw.ServeHTTP(rrHTML, httptest.NewRequest(http.MethodGet, "/checkout/cs_test_token", nil))
	if rrHTML.Code != http.StatusOK || rrHTML.Header().Get("X-Upstream") != "wallet:GET:/checkout/cs_test_token" {
		t.Fatalf("GET /checkout token status=%d upstream=%q", rrHTML.Code, rrHTML.Header().Get("X-Upstream"))
	}
	if csp := rrHTML.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "form-action 'self'") {
		t.Fatalf("unexpected checkout CSP: %q", csp)
	}

	// 3. Public provider webhook forwards without JWT directly to webhook service.
	rrWH := httptest.NewRecorder()
	gw.ServeHTTP(rrWH, httptest.NewRequest(http.MethodPost, "/v1/webhooks/providers/sandbox", strings.NewReader(`{}`)))
	if rrWH.Code != http.StatusAccepted || rrWH.Header().Get("X-Upstream") != "webhook:POST:/v1/webhooks/providers/sandbox" {
		t.Fatalf("POST provider webhook status=%d upstream=%q", rrWH.Code, rrWH.Header().Get("X-Upstream"))
	}
}
