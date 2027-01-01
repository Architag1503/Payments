package checkout_test

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fiston-user/payments/internal/auth"
	"github.com/fiston-user/payments/internal/checkout"
	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/fiston-user/payments/internal/platform/postgres"
	"github.com/fiston-user/payments/internal/platform/redis"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/provider/sandbox"
	"github.com/fiston-user/payments/internal/routing"
	"github.com/fiston-user/payments/internal/wallet"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	goredis "github.com/redis/go-redis/v9"
)

type routedTestEnv struct {
	pool     *pgxpool.Pool
	rdb      *goredis.Client
	store    *wallet.Store
	wSvc     *wallet.Service
	reg      *provider.Registry
	sbxA     *sandbox.Provider
	sbxB     *sandbox.Provider
	sbxC     *sandbox.Provider
	router   *routing.Service
	svc      *checkout.Service
	signer   *auth.Signer
	verifier *authn.Verifier
	mux      http.Handler
	nowMu    sync.Mutex
	now      time.Time
}

func newRoutedEnv(t *testing.T) *routedTestEnv {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test requires Docker Postgres and Redis")
	}
	pool, err := postgres.NewPool(t.Context(), postgresURL, 8)
	if err != nil {
		t.Fatalf("connect wallet postgres: %v", err)
	}
	t.Cleanup(pool.Close)

	rdb, err := redis.NewClient(redisURL)
	if err != nil {
		t.Fatalf("connect redis: %v", err)
	}
	t.Cleanup(func() { rdb.Close() })

	// Clean routing tables so independent tests have deterministic initial state.
	_, err = pool.Exec(t.Context(), `
		TRUNCATE TABLE
			provider_attempts, routing_decisions, payments, checkout_sessions, payment_links,
			routing_policy_versions, routing_policies, provider_fee_schedules,
			provider_accounts, provider_circuit_states, circuit_breaker_events,
			provider_health_snapshots, audit_log, providers
		RESTART IDENTITY CASCADE`)
	if err != nil {
		t.Fatalf("reset routing tables: %v", err)
	}
	_ = rdb.FlushDB(t.Context()).Err()

	sbxA := sandbox.New(sandbox.Config{
		Name:              "sandbox_a",
		DisplayName:       "Sandbox PSP Alpha",
		Currencies:        []string{"INR", "USD", "EUR"},
		Methods:           []string{"card", "upi", "sandbox_card", "sandbox_upi"},
		Regions:           []string{"GLOBAL", "IN", "US", "EU"},
		Priority:          1,
		SupportsRefunds:   true,
		SupportsCapture:   true,
		CapacityPerMinute: 1000,
	})
	sbxB := sandbox.New(sandbox.Config{
		Name:              "sandbox_b",
		DisplayName:       "Sandbox PSP Beta",
		Currencies:        []string{"INR", "USD", "EUR", "GBP"},
		Methods:           []string{"card", "upi", "sandbox_card", "sandbox_upi"},
		Regions:           []string{"GLOBAL", "IN", "US", "EU", "GB"},
		Priority:          2,
		SupportsRefunds:   true,
		CapacityPerMinute: 1000,
	})
	sbxC := sandbox.New(sandbox.Config{
		Name:              "sandbox_c",
		DisplayName:       "Sandbox PSP Gamma",
		Currencies:        []string{"USD", "EUR"},
		Methods:           []string{"card", "sandbox_card"},
		Regions:           []string{"US", "EU"},
		MinAmount:         100,
		MaxAmount:         10_000_000,
		Priority:          3,
		CapacityPerMinute: 500,
	})

	reg := provider.NewRegistry(sbxA, sbxB, sbxC)
	store := wallet.NewStore(pool)
	wSvc := wallet.NewService(store)
	keys := idempotency.NewStore(pool, rdb)

	router := routing.NewService(routing.Config{
		Pool:        pool,
		Redis:       rdb,
		Registry:    reg,
		Environment: provider.EnvironmentSandbox,
		WindowLabel: "15m",
		Logger:      slog.New(slog.DiscardHandler),
	})
	if err := router.SyncFromRegistryAndDB(t.Context()); err != nil {
		t.Fatalf("SyncFromRegistryAndDB: %v", err)
	}

	env := &routedTestEnv{
		pool:   pool,
		rdb:    rdb,
		store:  store,
		wSvc:   wSvc,
		reg:    reg,
		sbxA:   sbxA,
		sbxB:   sbxB,
		sbxC:   sbxC,
		router: router,
		now:    time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC),
	}
	clock := func() time.Time {
		env.nowMu.Lock()
		defer env.nowMu.Unlock()
		return env.now
	}
	router.Circuits().SetClock(clock)
	router.Metrics().SetClock(clock)

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	env.signer = auth.NewSigner(priv, 15*time.Minute)
	env.verifier = authn.NewVerifier(pub)

	env.svc = checkout.NewService(checkout.Config{
		WalletStore:    store,
		WalletService:  wSvc,
		Keys:           keys,
		Providers:      reg,
		Router:         router,
		PublicBaseURL:  "http://localhost:8080",
		SessionTTL:     30 * time.Minute,
		ProviderPolicy: provider.Policy{Timeout: 500 * time.Millisecond, MaxAttempts: 2, BaseBackoff: 5 * time.Millisecond},
		CSRFKey:        []byte("test-csrf-secret-key-0123456789"),
		Logger:         slog.New(slog.DiscardHandler),
	})

	ch := checkout.NewHandler(env.svc, env.verifier)
	rh := routing.NewHandler(router)
	root := http.NewServeMux()
	api := http.NewServeMux()
	ch.RegisterAuthenticated(api)
	rh.RegisterAuthenticated(api)
	root.Handle("/v1/", env.verifier.Require(api))
	ch.RegisterPublicCheckout(root)
	env.mux = root
	return env
}

func (e *routedTestEnv) advance(d time.Duration) {
	e.nowMu.Lock()
	e.now = e.now.Add(d)
	e.nowMu.Unlock()
}

func (e *routedTestEnv) createMerchant(t *testing.T, currency string, roles ...string) (uuid.UUID, uuid.UUID, string) {
	t.Helper()
	uid := uuid.New()
	w, err := e.wSvc.CreateWallet(t.Context(), uid.String(), currency)
	if err != nil {
		t.Fatalf("CreateWallet: %v", err)
	}
	tok, err := e.signer.Issue(uid, time.Now(), roles...)
	if err != nil {
		t.Fatal(err)
	}
	return uid, w.ID, tok
}

func (e *routedTestEnv) balanceOf(t *testing.T, walletID uuid.UUID) int64 {
	t.Helper()
	b, err := e.wSvc.Balance(t.Context(), walletID)
	if err != nil {
		t.Fatal(err)
	}
	return b.Balance
}

func (e *routedTestEnv) createLinkAndSession(t *testing.T, merchantID uuid.UUID, amount int64, currency string, methods []string) (checkout.PaymentLink, checkout.CheckoutSessionCreated) {
	t.Helper()
	link, _, err := e.svc.CreatePaymentLink(t.Context(), merchantID, uuid.NewString(), checkout.CreatePaymentLinkInput{
		Amount:         amount,
		Currency:       currency,
		Title:          "Smart Routed Checkout",
		AllowedMethods: methods,
		Reusable:       true,
	})
	if err != nil {
		t.Fatalf("CreatePaymentLink: %v", err)
	}
	sess, _, err := e.svc.CreateCheckoutSession(t.Context(), nil, "", checkout.CreateSessionInput{
		PaymentLinkPublicID: link.PublicID,
	})
	if err != nil {
		t.Fatalf("CreateCheckoutSession: %v", err)
	}
	return link, sess
}

func TestMilestone4SandboxScenariosAtoG(t *testing.T) {
	env := newRoutedEnv(t)
	adminID := uuid.New()
	merchantID, merchantWalletID, merchantTok := env.createMerchant(t, "INR")
	_, err := env.router.ConfigureCircuit(t.Context(), adminID.String(), "sandbox_a", routing.CircuitConfig{
		FailureThreshold:         3,
		FailureWindow:            60 * time.Second,
		OpenDuration:             30 * time.Second,
		HalfOpenMaxProbes:        2,
		RecoverySuccessThreshold: 2,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Enable failover via active platform default policy.
	_, err = env.router.CreatePolicy(t.Context(), adminID, true, routing.CreatePolicyInput{
		Name:     "platform-priority-failover",
		Scope:    routing.ScopePlatformDefault,
		Strategy: routing.StrategyPriority,
		Activate: true,
		Config: routing.PolicyConfig{
			EnableFailover:      true,
			MaxFailoverAttempts: 2,
		},
	})
	if err != nil {
		t.Fatalf("CreatePolicy platform default: %v", err)
	}

	// ---- Scenario A: Normal routing -> sandbox_a (priority 1) succeeds ----
	link, sessA := env.createLinkAndSession(t, merchantID, 100_000, "INR", []string{"card", "upi"})
	pA, _, err := env.svc.PaySession(t.Context(), nil, sessA.Session.ID, uuid.NewString(), checkout.PaySessionInput{
		PaymentMethod: "card",
		Region:        "IN",
		Scenario:      sandbox.ScenarioSuccess,
	})
	if err != nil || pA.Status != string(checkout.StateSucceeded) || pA.Provider != "sandbox_a" {
		t.Fatalf("Scenario A failed: p=%+v err=%v", pA, err)
	}
	if env.balanceOf(t, merchantWalletID) != 100_000 {
		t.Fatalf("Scenario A balance = %d, want 100000", env.balanceOf(t, merchantWalletID))
	}
	// Decision audit confirms sandbox_c was excluded (INR not supported).
	routeInfoA, err := env.router.GetPaymentRouting(t.Context(), merchantID, false, pA.ID)
	if err != nil {
		t.Fatal(err)
	}
	decsA := routeInfoA["decisions"].([]routing.Decision)
	if len(decsA) != 1 || decsA[0].SelectedProvider != "sandbox_a" || len(decsA[0].Ineligible) != 1 {
		t.Fatalf("Scenario A routing decision mismatch: %+v", decsA)
	}

	// ---- Scenario B: Safe provider failover (sandbox_a definite failure -> sandbox_b succeeds once) ----
	sessB, _, _ := env.svc.CreateCheckoutSession(t.Context(), nil, "", checkout.CreateSessionInput{PaymentLinkPublicID: link.PublicID})
	pB, _, err := env.svc.PaySession(t.Context(), nil, sessB.Session.ID, uuid.NewString(), checkout.PaySessionInput{
		PaymentMethod: "card",
		Region:        "IN",
		ProviderScenarios: map[string]string{
			"sandbox_a": sandbox.ScenarioUnavailable,
			"sandbox_b": sandbox.ScenarioSuccess,
		},
	})
	if err != nil || pB.Status != string(checkout.StateSucceeded) || pB.Provider != "sandbox_b" {
		t.Fatalf("Scenario B failover failed: p=%+v err=%v", pB, err)
	}
	if env.balanceOf(t, merchantWalletID) != 200_000 {
		t.Fatalf("Scenario B duplicate or missing credit: balance=%d, want 200000", env.balanceOf(t, merchantWalletID))
	}
	detailB, err := env.svc.GetPaymentDetail(t.Context(), merchantID, pB.ID)
	if err != nil || len(detailB.Attempts) != 2 || detailB.Attempts[0].Provider != "sandbox_a" || detailB.Attempts[1].Provider != "sandbox_b" {
		t.Fatalf("Scenario B attempts mismatch: %+v err=%v", detailB.Attempts, err)
	}
	if detailB.Attempts[0].IdempotencyKey == detailB.Attempts[1].IdempotencyKey {
		t.Fatalf("Scenario B reused idempotency key across providers: %q", detailB.Attempts[0].IdempotencyKey)
	}
	routeInfoB, _ := env.router.GetPaymentRouting(t.Context(), merchantID, false, pB.ID)
	decsB := routeInfoB["decisions"].([]routing.Decision)
	if len(decsB) != 2 || decsB[1].FailoverFromAttempt == nil {
		t.Fatalf("Scenario B expected 2 linked routing decisions, got %+v", decsB)
	}

	// ---- Scenario C: Circuit breaker opens after threshold (2 more failures -> 3 total on sandbox_a) ----
	for range 2 {
		sess, _, _ := env.svc.CreateCheckoutSession(t.Context(), nil, "", checkout.CreateSessionInput{PaymentLinkPublicID: link.PublicID})
		p, _, err := env.svc.PaySession(t.Context(), nil, sess.Session.ID, uuid.NewString(), checkout.PaySessionInput{
			PaymentMethod: "card",
			Region:        "IN",
			ProviderScenarios: map[string]string{
				"sandbox_a": sandbox.ScenarioTimeout,
				"sandbox_b": sandbox.ScenarioSuccess,
			},
		})
		if err != nil || p.Status != string(checkout.StateSucceeded) {
			t.Fatalf("Scenario C setup payment failed: p=%+v err=%v", p, err)
		}
	}
	if snap := env.router.Circuits().Snapshot(t.Context(), "sandbox_a"); snap.State != routing.CircuitOpen {
		t.Fatalf("Scenario C expected sandbox_a circuit OPEN, got %s", snap.State)
	}
	// Verify sandbox_a is NEVER invoked while its circuit is OPEN; traffic MUST route directly to sandbox_b.
	sbxACallsBefore := env.sbxA.Calls()
	sessC, _, _ := env.svc.CreateCheckoutSession(t.Context(), nil, "", checkout.CreateSessionInput{PaymentLinkPublicID: link.PublicID})
	pC, _, err := env.svc.PaySession(t.Context(), nil, sessC.Session.ID, uuid.NewString(), checkout.PaySessionInput{
		PaymentMethod: "card",
		Region:        "IN",
		Scenario:      sandbox.ScenarioSuccess,
	})
	if err != nil || pC.Provider != "sandbox_b" || pC.AttemptCount != 1 || env.sbxA.Calls() != sbxACallsBefore {
		t.Fatalf("Scenario C expected direct route to sandbox_b without calling sandbox_a: p=%+v err=%v callsBefore=%d callsAfter=%d", pC, err, sbxACallsBefore, env.sbxA.Calls())
	}

	// ---- Scenario D: Provider recovery (OPEN -> HALF_OPEN -> CLOSED) ----
	env.advance(31 * time.Second)
	for range 2 {
		sess, _, _ := env.svc.CreateCheckoutSession(t.Context(), nil, "", checkout.CreateSessionInput{PaymentLinkPublicID: link.PublicID})
		p, _, err := env.svc.PaySession(t.Context(), nil, sess.Session.ID, uuid.NewString(), checkout.PaySessionInput{
			PaymentMethod: "card",
			Region:        "IN",
			Scenario:      sandbox.ScenarioSuccess,
		})
		if err != nil || p.Status != string(checkout.StateSucceeded) {
			t.Fatalf("Scenario D probe payment failed: p=%+v err=%v", p, err)
		}
	}
	if snap := env.router.Circuits().Snapshot(t.Context(), "sandbox_a"); snap.State != routing.CircuitClosed {
		t.Fatalf("Scenario D expected sandbox_a circuit CLOSED after 2 probes, got %s", snap.State)
	}

	// ---- Scenario E: Cost-aware routing with verified fee schedules ----
	if _, err := env.router.Store().SetFeeSchedule(t.Context(), "sandbox_a", adminID.String(), routing.FeeScheduleInput{
		Currency: "INR", PaymentMethod: "card", PercentageBps: 250, FixedFee: 500,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.router.Store().SetFeeSchedule(t.Context(), "sandbox_b", adminID.String(), routing.FeeScheduleInput{
		Currency: "INR", PaymentMethod: "card", PercentageBps: 110, FixedFee: 100,
	}); err != nil {
		t.Fatal(err)
	}
	_, err = env.router.CreatePolicy(t.Context(), merchantID, false, routing.CreatePolicyInput{
		Name:          "merchant-inr-cost",
		Scope:         routing.ScopeMerchantMethod,
		PaymentMethod: "card",
		Strategy:      routing.StrategyCost,
		Activate:      true,
		Config:        routing.PolicyConfig{EnableFailover: true, MaxFailoverAttempts: 2},
	})
	if err != nil {
		t.Fatalf("Scenario E create merchant cost policy: %v", err)
	}
	sessE, _, _ := env.svc.CreateCheckoutSession(t.Context(), nil, "", checkout.CreateSessionInput{PaymentLinkPublicID: link.PublicID})
	pE, _, err := env.svc.PaySession(t.Context(), nil, sessE.Session.ID, uuid.NewString(), checkout.PaySessionInput{
		PaymentMethod: "card",
		Region:        "IN",
		Scenario:      sandbox.ScenarioSuccess,
	})
	if err != nil || pE.Provider != "sandbox_b" || pE.Status != string(checkout.StateSucceeded) {
		t.Fatalf("Scenario E expected cost-aware choice sandbox_b, got p=%+v err=%v", pE, err)
	}

	// ---- Scenario F: Unknown payment outcome never blindly fails over; resolves via VerifyPayment AND Webhook ----
	// Force merchant back to priority so sandbox_a runs first.
	_, err = env.router.CreatePolicy(t.Context(), merchantID, false, routing.CreatePolicyInput{
		Name:          "merchant-priority",
		Scope:         routing.ScopeMerchantMethod,
		PaymentMethod: "card",
		Strategy:      routing.StrategyPriority,
		Activate:      true,
		Config:        routing.PolicyConfig{EnableFailover: true, MaxFailoverAttempts: 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	balBeforeF := env.balanceOf(t, merchantWalletID)
	sessF1, _, _ := env.svc.CreateCheckoutSession(t.Context(), nil, "", checkout.CreateSessionInput{PaymentLinkPublicID: link.PublicID})
	pF1, _, err := env.svc.PaySession(t.Context(), nil, sessF1.Session.ID, uuid.NewString(), checkout.PaySessionInput{
		PaymentMethod:     "card",
		Region:            "IN",
		ProviderScenarios: map[string]string{"sandbox_a": sandbox.ScenarioAmbiguousTimeout, "sandbox_b": sandbox.ScenarioSuccess},
	})
	if err != nil || pF1.Status != string(checkout.StateProcessing) || pF1.FailureCode != "ambiguous_outcome" || pF1.Provider != "sandbox_a" {
		t.Fatalf("Scenario F1 expected PROCESSING/ambiguous_outcome on sandbox_a, got p=%+v err=%v", pF1, err)
	}
	if env.balanceOf(t, merchantWalletID) != balBeforeF {
		t.Fatalf("Scenario F1 moved ledger prematurely")
	}
	// Resolve F1 via VerifyPayment (reconcile ambiguous outcome -> SUCCEEDED once).
	verifiedF1, err := env.svc.VerifyPayment(t.Context(), pF1.ID, "", "system", "verify")
	if err != nil || verifiedF1.Status != string(checkout.StateSucceeded) || verifiedF1.Provider != "sandbox_a" {
		t.Fatalf("Scenario F1 VerifyPayment failed: p=%+v err=%v", verifiedF1, err)
	}
	if env.balanceOf(t, merchantWalletID) != balBeforeF+100_000 {
		t.Fatalf("Scenario F1 balance mismatch after verify: %d", env.balanceOf(t, merchantWalletID))
	}

	// Path F2: Ambiguous outcome resolved via verified inbound webhook callback (and duplicate webhook is a no-op).
	sessF2, _, _ := env.svc.CreateCheckoutSession(t.Context(), nil, "", checkout.CreateSessionInput{PaymentLinkPublicID: link.PublicID})
	pF2, _, err := env.svc.PaySession(t.Context(), nil, sessF2.Session.ID, uuid.NewString(), checkout.PaySessionInput{
		PaymentMethod:     "card",
		Region:            "IN",
		ProviderScenarios: map[string]string{"sandbox_a": sandbox.ScenarioAmbiguousTimeout},
	})
	if err != nil || pF2.Status != string(checkout.StateProcessing) {
		t.Fatalf("Scenario F2 expected PROCESSING, got %+v err=%v", pF2, err)
	}
	whEvt := provider.WebhookEvent{
		Provider:          "sandbox_a",
		EventID:           "evt_f2_1",
		EventType:         "payment.succeeded",
		ProviderReference: "sandbox_a_" + pF2.ID.String(),
		Status:            provider.StatusSucceeded,
		Amount:            100_000,
		Currency:          "INR",
	}
	if err := env.svc.HandleProviderEvent(t.Context(), whEvt); err != nil {
		t.Fatalf("Scenario F2 HandleProviderEvent: %v", err)
	}
	if err := env.svc.HandleProviderEvent(t.Context(), whEvt); err != nil {
		t.Fatalf("Scenario F2 duplicate HandleProviderEvent: %v", err)
	}
	if env.balanceOf(t, merchantWalletID) != balBeforeF+200_000 {
		t.Fatalf("Scenario F2 balance mismatch (duplicate webhook charged twice?): %d", env.balanceOf(t, merchantWalletID))
	}

	// ---- Scenario G: No eligible providers -> cleanly rejected with zero ledger movement ----
	for _, code := range []string{"sandbox_a", "sandbox_b", "sandbox_c"} {
		if _, err := env.router.SetProviderEnabled(t.Context(), adminID.String(), code, false); err != nil {
			t.Fatal(err)
		}
	}
	sessG, _, _ := env.svc.CreateCheckoutSession(t.Context(), nil, "", checkout.CreateSessionInput{PaymentLinkPublicID: link.PublicID})
	balBeforeG := env.balanceOf(t, merchantWalletID)
	if _, _, err := env.svc.PaySession(t.Context(), nil, sessG.Session.ID, uuid.NewString(), checkout.PaySessionInput{
		PaymentMethod: "card",
		Region:        "IN",
		Scenario:      sandbox.ScenarioSuccess,
	}); !errors.Is(err, routing.ErrNoEligibleProvider) {
		t.Fatalf("Scenario G expected ErrNoEligibleProvider, got %v", err)
	}
	if env.balanceOf(t, merchantWalletID) != balBeforeG {
		t.Fatalf("Scenario G unexpectedly mutated wallet balance")
	}

	// Check SnapshotRefreshJob + analytics API response cleanly.
	if _, err := env.router.SnapshotRefreshJob(slog.New(slog.DiscardHandler))(t.Context()); err != nil {
		t.Fatalf("SnapshotRefreshJob: %v", err)
	}
	reqAn, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/routing/analytics", nil)
	reqAn.Header.Set("Authorization", "Bearer "+merchantTok)
	rrAn := httptest.NewRecorder()
	env.mux.ServeHTTP(rrAn, reqAn)
	if rrAn.Code != http.StatusOK || !strings.Contains(rrAn.Body.String(), `"total_decisions"`) {
		t.Fatalf("GET /v1/routing/analytics = %d %s", rrAn.Code, rrAn.Body.String())
	}

	rec, err := env.store.Reconcile(t.Context())
	if err != nil || len(rec.Discrepancies) > 0 {
		t.Fatalf("post-scenario Reconcile discrepancies: %+v err=%v", rec.Discrepancies, err)
	}
}

func TestMilestone4CustomerDeclineIsolationAndRBAC(t *testing.T) {
	env := newRoutedEnv(t)
	adminID, _, adminTok := env.createMerchant(t, "INR", "admin")
	_, _, reviewerTok := env.createMerchant(t, "INR", "reviewer")
	merchantID, merchantWalletID, merchantTok := env.createMerchant(t, "INR")
	otherMerchantID, _, otherTok := env.createMerchant(t, "INR")

	_, _ = env.router.ConfigureCircuit(t.Context(), adminID.String(), "sandbox_a", routing.CircuitConfig{
		FailureThreshold: 3, FailureWindow: time.Minute, OpenDuration: 30 * time.Second, HalfOpenMaxProbes: 2, RecoverySuccessThreshold: 2,
	})

	// 1. Repeated customer declines MUST NOT failover and MUST NOT open circuit breaker.
	link, _ := env.createLinkAndSession(t, merchantID, 50_000, "INR", []string{"card"})
	for range 5 {
		sess, _, _ := env.svc.CreateCheckoutSession(t.Context(), nil, "", checkout.CreateSessionInput{PaymentLinkPublicID: link.PublicID})
		p, _, err := env.svc.PaySession(t.Context(), nil, sess.Session.ID, uuid.NewString(), checkout.PaySessionInput{
			PaymentMethod: "card",
			Region:        "IN",
			Scenario:      sandbox.ScenarioFail,
		})
		if err != nil || p.Status != string(checkout.StateFailed) || p.Provider != "sandbox_a" || p.AttemptCount != 1 {
			t.Fatalf("expected single-attempt FAILED on sandbox_a without failover, got %+v err=%v", p, err)
		}
	}
	if snap := env.router.Circuits().Snapshot(t.Context(), "sandbox_a"); snap.State != routing.CircuitClosed {
		t.Fatalf("customer declines opened circuit breaker: %+v", snap)
	}
	if env.balanceOf(t, merchantWalletID) != 0 {
		t.Fatalf("declined payments moved ledger money")
	}

	// 2. RBAC & Tenant Isolation via HTTP API.
	srv := httptest.NewServer(env.mux)
	defer srv.Close()

	doReq := func(method, path, tok, body string) (int, []byte) {
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req, _ := http.NewRequestWithContext(t.Context(), method, srv.URL+path, rdr)
		req.Header.Set("Authorization", "Bearer "+tok)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, b
	}

	// Merchant cannot access platform ops endpoints or create platform policies.
	if st, _ := doReq(http.MethodGet, "/v1/providers", merchantTok, ""); st != http.StatusForbidden {
		t.Fatalf("merchant GET /v1/providers = %d, want 403", st)
	}
	if st, _ := doReq(http.MethodPost, "/v1/providers/sandbox_a/disable", reviewerTok, ""); st != http.StatusForbidden {
		t.Fatalf("reviewer POST disable = %d, want 403", st)
	}
	if st, _ := doReq(http.MethodGet, "/v1/providers", reviewerTok, ""); st != http.StatusOK {
		t.Fatalf("reviewer GET /v1/providers = %d, want 200", st)
	}
	if st, _ := doReq(http.MethodPost, "/v1/routing/policies", merchantTok, `{"name":"bad","scope":"platform_default","strategy":"priority","config":{}}`); st != http.StatusForbidden {
		t.Fatalf("merchant creating platform_default policy = %d, want 403", st)
	}
	// Invalid flapping circuit breaker config rejected with 422.
	if st, _ := doReq(http.MethodPut, "/v1/providers/sandbox_a/circuit-breaker", adminTok, `{"failure_threshold":1,"open_duration":"10ms"}`); st != http.StatusUnprocessableEntity {
		t.Fatalf("flapping circuit config = %d, want 422", st)
	}

	// Merchant creates own policy -> updates -> checks versions -> other merchant is denied.
	st, polBody := doReq(http.MethodPost, "/v1/routing/policies", merchantTok, `{"name":"m-pref","scope":"merchant","strategy":"priority","activate":true,"config":{"provider_priorities":{"sandbox_b":1,"sandbox_a":2}}}`)
	if st != http.StatusCreated {
		t.Fatalf("merchant create policy = %d %s", st, polBody)
	}
	var createdPol routing.Policy
	_ = json.Unmarshal(polBody, &createdPol)

	if st, _ := doReq(http.MethodPatch, "/v1/routing/policies/"+createdPol.ID.String(), merchantTok, `{"name":"m-pref-v2","reason":"adjust priorities"}`); st != http.StatusOK {
		t.Fatalf("merchant patch policy = %d", st)
	}
	st, versBody := doReq(http.MethodGet, "/v1/routing/policies/"+createdPol.ID.String()+"/versions", merchantTok, "")
	if st != http.StatusOK || !strings.Contains(string(versBody), `"version":2`) {
		t.Fatalf("policy versions = %d %s", st, versBody)
	}
	if st, _ := doReq(http.MethodGet, "/v1/routing/policies/"+createdPol.ID.String(), otherTok, ""); st != http.StatusNotFound {
		t.Fatalf("cross-tenant GET policy = %d, want 404", st)
	}
	if st, _ := doReq(http.MethodGet, "/v1/routing/decisions?merchant_id="+merchantID.String(), otherTok, ""); st != http.StatusForbidden {
		t.Fatalf("cross-tenant query filter decisions = %d, want 403", st)
	}
	_ = otherMerchantID

	// Manual admin circuit reset writes audit_log and circuit_breaker_events.
	if st, _ := doReq(http.MethodPost, "/v1/providers/sandbox_a/circuit-breaker/reset", adminTok, `{"reason":"manual check"}`); st != http.StatusOK {
		t.Fatalf("admin reset circuit = %d", st)
	}
	var auditCount int
	if err := env.pool.QueryRow(t.Context(), `SELECT count(*)::int FROM audit_log WHERE action = 'routing.provider.circuit_breaker.reset' AND target = 'sandbox_a'`).Scan(&auditCount); err != nil || auditCount != 1 {
		t.Fatalf("expected 1 audit_log reset row, got %d err=%v", auditCount, err)
	}
}

func TestMilestone4ConcurrencyAndFinancialInvariants(t *testing.T) {
	env := newRoutedEnv(t)
	merchantID, merchantWalletID, _ := env.createMerchant(t, "INR")

	link, _, err := env.svc.CreatePaymentLink(t.Context(), merchantID, uuid.NewString(), checkout.CreatePaymentLinkInput{
		Amount:         75_000,
		Currency:       "INR",
		AllowedMethods: []string{"card"},
		Reusable:       true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create 12 independent checkout sessions and pay concurrently while updating policy in parallel.
	const n = 12
	sessions := make([]checkout.CheckoutSessionCreated, n)
	for i := range n {
		s, _, err := env.svc.CreateCheckoutSession(t.Context(), nil, "", checkout.CreateSessionInput{PaymentLinkPublicID: link.PublicID})
		if err != nil {
			t.Fatal(err)
		}
		sessions[i] = s
	}

	pol, err := env.router.CreatePolicy(t.Context(), merchantID, false, routing.CreatePolicyInput{
		Name:     "concurrent-weighted",
		Scope:    routing.ScopeMerchant,
		Strategy: routing.StrategyWeighted,
		Activate: true,
		Config: routing.PolicyConfig{
			ProviderWeights: map[string]int{"sandbox_a": 60, "sandbox_b": 40},
			EnableFailover:  true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	var succeeded atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})

	// Concurrent policy update goroutine.
	wg.Go(func() {
		<-start
		for range 4 {
			_, _ = env.router.UpdatePolicy(t.Context(), merchantID, false, pol.ID, routing.UpdatePolicyInput{
				Config: &routing.PolicyConfig{
					ProviderWeights: map[string]int{"sandbox_a": 50, "sandbox_b": 50},
					EnableFailover:  true,
				},
				Reason: "concurrent weight tweak",
			})
			time.Sleep(2 * time.Millisecond)
		}
	})

	// Concurrent duplicate idempotency-key race on session 0.
	dupKey := uuid.NewString()
	dupPayments := make([]uuid.UUID, 4)
	for i := range 4 {
		wg.Go(func() {
			<-start
			p, _, err := env.svc.PaySession(t.Context(), nil, sessions[0].Session.ID, dupKey, checkout.PaySessionInput{
				PaymentMethod: "card",
				Region:        "IN",
				Scenario:      sandbox.ScenarioSuccess,
			})
			if err != nil {
				t.Errorf("duplicate idempotency caller %d unexpected error: %v", i, err)
				return
			}
			if p.Status == string(checkout.StateSucceeded) || p.Status == string(checkout.StateProcessing) {
				dupPayments[i] = p.ID
			}
		})
	}

	// Remaining sessions paid concurrently with unique keys.
	for i := 1; i < n; i++ {
		wg.Go(func() {
			<-start
			p, _, err := env.svc.PaySession(t.Context(), nil, sessions[i].Session.ID, uuid.NewString(), checkout.PaySessionInput{
				PaymentMethod: "card",
				Region:        "IN",
				Scenario:      sandbox.ScenarioSuccess,
			})
			if err != nil {
				t.Errorf("session %d pay error: %v", i, err)
				return
			}
			if p.Status == string(checkout.StateSucceeded) {
				succeeded.Add(1)
			}
		})
	}

	close(start)
	wg.Wait()

	// Exactly 1 payment for session 0 + 11 payments for sessions 1..11 = 12 * 75,000 = 900,000.
	if succeeded.Load() != n-1 {
		t.Fatalf("succeeded unique sessions = %d, want %d", succeeded.Load(), n-1)
	}
	if dupPayments[0] == uuid.Nil {
		t.Fatalf("expected duplicate idempotency-key session 0 to succeed, got %v", dupPayments)
	}
	for i, id := range dupPayments {
		if id != dupPayments[0] {
			t.Fatalf("duplicate idempotency-key caller %d returned %v, want %v", i, id, dupPayments[0])
		}
	}
	var session0Count int
	if err := env.pool.QueryRow(t.Context(), `SELECT count(*)::int FROM payments WHERE checkout_session_id = $1`, sessions[0].Session.ID).Scan(&session0Count); err != nil || session0Count != 1 {
		t.Fatalf("expected exactly 1 payment row for session 0, got %d (err=%v)", session0Count, err)
	}
	if env.balanceOf(t, merchantWalletID) != int64(n)*75_000 {
		t.Fatalf("final merchant balance = %d, want %d", env.balanceOf(t, merchantWalletID), int64(n)*75_000)
	}

	// Historical routing decisions remain intact and never altered by later policy updates.
	var decCount int
	if err := env.pool.QueryRow(t.Context(), `SELECT count(*)::int FROM routing_decisions WHERE merchant_id = $1`, merchantID).Scan(&decCount); err != nil || decCount < n {
		t.Fatalf("routing_decisions count = %d, want >= %d (err=%v)", decCount, n, err)
	}

	rec, err := env.store.Reconcile(t.Context())
	if err != nil || len(rec.Discrepancies) > 0 {
		t.Fatalf("post-concurrency Reconcile discrepancies: %+v err=%v", rec.Discrepancies, err)
	}
}
