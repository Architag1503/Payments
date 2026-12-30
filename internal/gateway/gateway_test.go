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
