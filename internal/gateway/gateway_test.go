package gateway_test

import (
	"crypto/ed25519"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/fiston-user/payments/internal/auth"
	"github.com/fiston-user/payments/internal/gateway"
	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/google/uuid"
)

func TestProxy(t *testing.T) {
	t.Parallel()
	// A fake auth service, which answers with the headers it got.
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Got-Request-ID", r.Header.Get("X-Request-ID"))
		w.Header().Set("Got-Forwarded-For", r.Header.Get("X-Forwarded-For"))
	}))
	t.Cleanup(auth.Close)
	authURL, _ := url.Parse(auth.URL)
	gw := gateway.New(gateway.Config{AuthURL: authURL, Redis: testRedis(t), IPLimit: 10,
		UserLimit: 10, Logger: slog.New(slog.DiscardHandler)})

	req := httptest.NewRequest("POST", "/v1/auth/login", nil)
	req.RemoteAddr = "203.0.113.7:51234"
	req.Header.Set("X-Request-ID", "req-42")
	req.Header.Set("X-Forwarded-For", "6.6.6.6") // made up by the client
	rr := httptest.NewRecorder()
	gw.ServeHTTP(rr, req)

	// Auth gets our request ID and the real address. The client gets one ID back.
	got := rr.Header()
	if got.Get("Got-Request-ID") != "req-42" || got.Get("Got-Forwarded-For") != "203.0.113.7" {
		t.Errorf("auth got request ID %q from %q, want req-42 from 203.0.113.7",
			got.Get("Got-Request-ID"), got.Get("Got-Forwarded-For"))
	}
	if ids := got.Values("X-Request-ID"); len(ids) != 1 {
		t.Errorf("X-Request-ID = %v, want exactly one", ids)
	}
}

func TestMilestone5SubscriptionRoutesAuthAndProxy(t *testing.T) {
	t.Parallel()
	pub, priv, _ := ed25519.GenerateKey(nil)
	signer := auth.NewSigner(priv, 5*time.Minute)
	token, _ := signer.Issue(uuid.New(), time.Now())

	walletUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Proxied-Path", r.URL.Path)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(walletUpstream.Close)
	wURL, _ := url.Parse(walletUpstream.URL)

	gw := gateway.New(gateway.Config{
		WalletAPI: wURL,
		Verifier:  authn.NewVerifier(pub),
		Redis:     testRedis(t),
		IPLimit:   50,
		UserLimit: 50,
		Logger:    slog.New(slog.DiscardHandler),
	})

	routes := []struct {
		method string
		path   string
	}{
		{"POST", "/v1/subscription-plans"},
		{"GET", "/v1/subscriptions"},
		{"GET", "/v1/invoices"},
		{"GET", "/v1/billing/summary"},
		{"GET", "/v1/admin/billing/health"},
		{"POST", "/v1/payment-authorizations"},
	}

	for _, tc := range routes {
		unauthReq := httptest.NewRequest(tc.method, tc.path, nil)
		unauthReq.RemoteAddr = "198.51.100.10:1234"
		unauthRR := httptest.NewRecorder()
		gw.ServeHTTP(unauthRR, unauthReq)
		if unauthRR.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s without token = %d, want 401", tc.method, tc.path, unauthRR.Code)
		}

		authReq := httptest.NewRequest(tc.method, tc.path, nil)
		authReq.RemoteAddr = "198.51.100.10:1234"
		authReq.Header.Set("Authorization", "Bearer "+token)
		authRR := httptest.NewRecorder()
		gw.ServeHTTP(authRR, authReq)
		if authRR.Code != http.StatusOK || authRR.Header().Get("Proxied-Path") != tc.path {
			t.Fatalf("%s %s authenticated proxy = %d path=%q, want 200 %q",
				tc.method, tc.path, authRR.Code, authRR.Header().Get("Proxied-Path"), tc.path)
		}
	}
}

func TestMilestone6EscrowAndSplitRoutesAuthAndProxy(t *testing.T) {
	t.Parallel()
	pub, priv, _ := ed25519.GenerateKey(nil)
	signer := auth.NewSigner(priv, 5*time.Minute)
	token, _ := signer.Issue(uuid.New(), time.Now())

	walletUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Proxied-Path", r.URL.Path)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(walletUpstream.Close)
	wURL, _ := url.Parse(walletUpstream.URL)

	gw := gateway.New(gateway.Config{
		WalletAPI: wURL,
		Verifier:  authn.NewVerifier(pub),
		Redis:     testRedis(t),
		IPLimit:   100,
		UserLimit: 100,
		Logger:    slog.New(slog.DiscardHandler),
	})

	id := uuid.NewString()
	routes := []struct {
		method string
		path   string
	}{
		{"POST", "/v1/escrows"},
		{"GET", "/v1/escrows"},
		{"GET", "/v1/escrows/" + id},
		{"POST", "/v1/escrows/" + id + "/pay"},
		{"POST", "/v1/escrows/" + id + "/capture"},
		{"POST", "/v1/escrows/" + id + "/confirm-funding"},
		{"POST", "/v1/escrows/" + id + "/hold"},
		{"POST", "/v1/escrows/" + id + "/release"},
		{"POST", "/v1/escrows/" + id + "/refund"},
		{"POST", "/v1/escrows/" + id + "/cancel"},
		{"POST", "/v1/escrows/" + id + "/dispute"},
		{"POST", "/v1/escrows/" + id + "/resolve-dispute"},
		{"POST", "/v1/split-configs"},
		{"GET", "/v1/split-configs"},
		{"PUT", "/v1/split-configs/" + id},
		{"POST", "/v1/split-configs/" + id + "/preview"},
		{"POST", "/v1/payment-links/" + id + "/split-config"},
		{"GET", "/v1/payments/" + id + "/allocations"},
		{"POST", "/v1/beneficiaries"},
		{"GET", "/v1/beneficiaries"},
		{"PATCH", "/v1/beneficiaries/" + id + "/status"},
		{"GET", "/v1/payouts"},
		{"GET", "/v1/payouts/" + id},
		{"POST", "/v1/payouts/" + id + "/retry"},
		{"GET", "/v1/escrow/summary"},
		{"GET", "/v1/admin/escrow/summary"},
		{"POST", "/v1/admin/escrow/reconcile"},
		{"POST", "/v1/admin/escrow/worker-tick"},
		{"GET", "/v1/wallets/" + id + "/escrow-balance"},
	}

	for _, tc := range routes {
		unauthReq := httptest.NewRequest(tc.method, tc.path, nil)
		unauthReq.RemoteAddr = "198.51.100.11:1234"
		unauthRR := httptest.NewRecorder()
		gw.ServeHTTP(unauthRR, unauthReq)
		if unauthRR.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s without token = %d, want 401", tc.method, tc.path, unauthRR.Code)
		}

		authReq := httptest.NewRequest(tc.method, tc.path, nil)
		authReq.RemoteAddr = "198.51.100.11:1234"
		authReq.Header.Set("Authorization", "Bearer "+token)
		authRR := httptest.NewRecorder()
		gw.ServeHTTP(authRR, authReq)
		if authRR.Code != http.StatusOK || authRR.Header().Get("Proxied-Path") != tc.path {
			t.Fatalf("%s %s authenticated proxy = %d path=%q, want 200 %q",
				tc.method, tc.path, authRR.Code, authRR.Header().Get("Proxied-Path"), tc.path)
		}
	}
}

func TestMilestone7ApprovalRoutesAuthAndProxy(t *testing.T) {
	t.Parallel()
	pub, priv, _ := ed25519.GenerateKey(nil)
	signer := auth.NewSigner(priv, 5*time.Minute)
	token, _ := signer.Issue(uuid.New(), time.Now())

	walletUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Proxied-Path", r.URL.Path)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(walletUpstream.Close)
	wURL, _ := url.Parse(walletUpstream.URL)

	gw := gateway.New(gateway.Config{
		WalletAPI: wURL,
		Verifier:  authn.NewVerifier(pub),
		Redis:     testRedis(t),
		IPLimit:   100,
		UserLimit: 100,
		Logger:    slog.New(slog.DiscardHandler),
	})

	id := uuid.NewString()
	routes := []struct {
		method string
		path   string
	}{
		{"POST", "/v1/payments/" + id + "/refund"},
		{"GET", "/v1/payments/" + id + "/refunds"},
		{"POST", "/v1/approval-policies"},
		{"GET", "/v1/approval-policies"},
		{"GET", "/v1/approval-policies/" + id},
		{"PUT", "/v1/approval-policies/" + id},
		{"POST", "/v1/approval-policies/" + id + "/activate"},
		{"POST", "/v1/approval-policies/" + id + "/deactivate"},
		{"POST", "/v1/approval-policies/preview"},
		{"POST", "/v1/approval-requests"},
		{"GET", "/v1/approval-requests"},
		{"GET", "/v1/approval-requests/pending"},
		{"GET", "/v1/approval-requests/" + id},
		{"POST", "/v1/approval-requests/" + id + "/approve"},
		{"POST", "/v1/approval-requests/" + id + "/reject"},
		{"POST", "/v1/approval-requests/" + id + "/cancel"},
		{"POST", "/v1/approval-requests/" + id + "/escalate"},
		{"POST", "/v1/approval-requests/" + id + "/reevaluate"},
		{"PUT", "/v1/merchants/" + id + "/memberships"},
		{"GET", "/v1/merchants/" + id + "/memberships"},
		{"DELETE", "/v1/merchants/" + id + "/memberships/" + id},
		{"POST", "/v1/approval-delegations"},
		{"GET", "/v1/approval-delegations"},
		{"GET", "/v1/approvals/metrics"},
		{"GET", "/v1/approvals/audit"},
		{"POST", "/v1/admin/approval-requests/" + id + "/override"},
		{"POST", "/v1/admin/approval-worker/tick"},
		{"PUT", "/v1/admin/merchants/" + id + "/control"},
	}

	for _, tc := range routes {
		unauthReq := httptest.NewRequest(tc.method, tc.path, nil)
		unauthReq.RemoteAddr = "198.51.100.12:1234"
		unauthRR := httptest.NewRecorder()
		gw.ServeHTTP(unauthRR, unauthReq)
		if unauthRR.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s without token = %d, want 401", tc.method, tc.path, unauthRR.Code)
		}

		authReq := httptest.NewRequest(tc.method, tc.path, nil)
		authReq.RemoteAddr = "198.51.100.12:1234"
		authReq.Header.Set("Authorization", "Bearer "+token)
		authRR := httptest.NewRecorder()
		gw.ServeHTTP(authRR, authReq)
		if authRR.Code != http.StatusOK || authRR.Header().Get("Proxied-Path") != tc.path {
			t.Fatalf("%s %s authenticated proxy = %d path=%q, want 200 %q",
				tc.method, tc.path, authRR.Code, authRR.Header().Get("Proxied-Path"), tc.path)
		}
	}
}

func TestMilestone8DisputeRoutesAuthAndProxy(t *testing.T) {
	t.Parallel()
	pub, priv, _ := ed25519.GenerateKey(nil)
	signer := auth.NewSigner(priv, 5*time.Minute)
	token, _ := signer.Issue(uuid.New(), time.Now())

	walletUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Proxied-Path", r.URL.Path)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(walletUpstream.Close)
	wURL, _ := url.Parse(walletUpstream.URL)

	gw := gateway.New(gateway.Config{
		WalletAPI: wURL,
		Verifier:  authn.NewVerifier(pub),
		Redis:     testRedis(t),
		IPLimit:   100,
		UserLimit: 100,
		Logger:    slog.New(slog.DiscardHandler),
	})

	id := uuid.NewString()
	routes := []struct {
		method string
		path   string
	}{
		{"POST", "/v1/disputes"},
		{"GET", "/v1/disputes"},
		{"GET", "/v1/disputes/deadlines"},
		{"GET", "/v1/disputes/overdue"},
		{"GET", "/v1/disputes/metrics"},
		{"GET", "/v1/disputes/" + id},
		{"POST", "/v1/disputes/" + id + "/assign"},
		{"PATCH", "/v1/disputes/" + id + "/workflow"},
		{"POST", "/v1/disputes/" + id + "/evidence"},
		{"POST", "/v1/disputes/" + id + "/submission-packages"},
		{"POST", "/v1/disputes/" + id + "/submit"},
		{"POST", "/v1/disputes/" + id + "/resolve"},
		{"POST", "/v1/disputes/" + id + "/withdraw"},
		{"POST", "/v1/disputes/" + id + "/refund"},
		{"GET", "/v1/admin/disputes/stuck-submissions"},
		{"POST", "/v1/admin/disputes/reconcile"},
		{"POST", "/v1/admin/dispute-worker/tick"},
	}

	for _, tc := range routes {
		unauthReq := httptest.NewRequest(tc.method, tc.path, nil)
		unauthReq.RemoteAddr = "198.51.100.14:1234"
		unauthRR := httptest.NewRecorder()
		gw.ServeHTTP(unauthRR, unauthReq)
		if unauthRR.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s without token = %d, want 401", tc.method, tc.path, unauthRR.Code)
		}

		authReq := httptest.NewRequest(tc.method, tc.path, nil)
		authReq.RemoteAddr = "198.51.100.14:1234"
		authReq.Header.Set("Authorization", "Bearer "+token)
		authRR := httptest.NewRecorder()
		gw.ServeHTTP(authRR, authReq)
		if authRR.Code != http.StatusOK || authRR.Header().Get("Proxied-Path") != tc.path {
			t.Fatalf("%s %s authenticated proxy = %d path=%q, want 200 %q",
				tc.method, tc.path, authRR.Code, authRR.Header().Get("Proxied-Path"), tc.path)
		}
	}
}
