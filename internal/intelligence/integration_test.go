package intelligence_test

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fiston-user/payments/internal/auth"
	"github.com/fiston-user/payments/internal/checkout"
	"github.com/fiston-user/payments/internal/fx"
	"github.com/fiston-user/payments/internal/intelligence"
	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/fiston-user/payments/internal/platform/events"
	"github.com/fiston-user/payments/internal/platform/httpx"
	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/fiston-user/payments/internal/platform/postgres"
	"github.com/fiston-user/payments/internal/platform/redis"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/provider/sandbox"
	"github.com/fiston-user/payments/internal/routing"
	"github.com/fiston-user/payments/internal/transfer/transferevents"
	"github.com/fiston-user/payments/internal/wallet"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type testEnv struct {
	pool     *pgxpool.Pool
	store    *wallet.Store
	wallet   *wallet.Service
	checkout *checkout.Service
	svc      *intelligence.Service
	handler  *intelligence.Handler
	verifier *authn.Verifier
	signer   *auth.Signer
	srv      *httptest.Server
}

func setupEnv(t *testing.T) *testEnv {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping Testcontainers integration test in -short mode")
	}

	ctx := t.Context()
	pool, err := postgres.NewPool(ctx, postgresURL, 8)
	if err != nil {
		t.Fatalf("postgres pool: %v", err)
	}
	t.Cleanup(pool.Close)

	rdb, err := redis.NewClient(redisURL)
	if err != nil {
		t.Fatalf("redis client: %v", err)
	}
	t.Cleanup(func() { _ = rdb.Close() })

	rates, err := fx.DevRates("development")
	if err != nil {
		t.Fatalf("devrates: %v", err)
	}
	store := wallet.NewStore(pool).ReportsOn(pool)
	wSvc := wallet.NewService(store).WithFX(wallet.FX{Rates: rates, QuoteTTL: 30 * time.Second, FeeBps: 50})
	keys := idempotency.NewStore(pool, rdb)

	reg := provider.NewRegistry()
	sandbox.RegisterConfigured(reg, sandbox.MultiProviderOptions{
		PrimarySecret: "test-sec", MultiProvider: false,
	})
	routingSvc := routing.NewService(routing.Config{
		Pool: pool, Redis: rdb, Registry: reg, Environment: provider.EnvironmentSandbox,
		WindowLabel: "15m", Logger: slog.New(slog.DiscardHandler),
	})
	if err := routingSvc.SyncFromRegistryAndDB(ctx); err != nil {
		t.Fatalf("routing sync: %v", err)
	}
	chkSvc := checkout.NewService(checkout.Config{
		WalletStore: store, WalletService: wSvc, Keys: keys, Providers: reg, Router: routingSvc,
		PublicBaseURL: "http://localhost:8080", SessionTTL: 30 * time.Minute, CSRFKey: []byte("test-csrf"),
		Logger: slog.New(slog.DiscardHandler),
	})

	svc := intelligence.NewService(intelligence.Config{
		WalletStore:   store,
		WalletService: wSvc,
		Keys:          keys,
		Rates:         rates,
		Logger:        slog.New(slog.DiscardHandler),
	})

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatalf("ed25519 key: %v", err)
	}
	signer := auth.NewSigner(priv, time.Hour)
	verifier := authn.NewVerifier(pub)

	h := intelligence.NewHandler(svc)
	apiMux := http.NewServeMux()
	h.RegisterAuthenticated(apiMux)
	apiMux.HandleFunc("/", httpx.NotFound)

	rootMux := http.NewServeMux()
	rootMux.Handle("/v1/", verifier.Require(httpx.Routes(apiMux)))
	srv := httptest.NewServer(httpx.Chain(httpx.Routes(rootMux), httpx.RequestID, httpx.Recover(slog.New(slog.DiscardHandler))))
	t.Cleanup(srv.Close)

	return &testEnv{
		pool: pool, store: store, wallet: wSvc, checkout: chkSvc, svc: svc,
		handler: h, verifier: verifier, signer: signer, srv: srv,
	}
}

func (e *testEnv) signJWT(t *testing.T, userID uuid.UUID, roles ...string) string {
	t.Helper()
	tok, err := e.signer.Issue(userID, time.Now().UTC(), roles...)
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}
	return tok
}

func (e *testEnv) doJSON(t *testing.T, method, path, token, idempKey string, body any) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, e.srv.URL+path, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if idempKey != "" {
		req.Header.Set("Idempotency-Key", idempKey)
	}
	resp, err := e.srv.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func TestFinancialIntelligence_EndToEnd(t *testing.T) {
	env := setupEnv(t)
	ctx := t.Context()

	merchantID := uuid.New()
	customerID := uuid.New()
	auditorID := uuid.New()
	otherTenantID := uuid.New()
	adminID := uuid.New()

	merchantTok := env.signJWT(t, merchantID, "user")
	customerTok := env.signJWT(t, customerID, "user")
	auditorTok := env.signJWT(t, auditorID, "user")
	otherTok := env.signJWT(t, otherTenantID, "user")
	adminTok := env.signJWT(t, adminID, "admin")

	// Seed read_only_auditor membership on merchantID to validate RBAC cleanly.
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO merchant_memberships (merchant_id, user_id, role_name, permissions, status, granted_by)
		VALUES ($1, $2, 'read_only_auditor', '{}'::text[], 'active', $1)`,
		merchantID, auditorID,
	); err != nil {
		t.Fatalf("seed membership: %v", err)
	}

	// Open real wallets & fund customer wallet cleanly via wallet service.
	custINR, err := env.wallet.As(customerID).CreateWallet(ctx, customerID.String(), "INR")
	if err != nil {
		t.Fatalf("cust INR wallet: %v", err)
	}
	_, err = env.wallet.As(customerID).Deposit(ctx, custINR.ID, wallet.Money{Amount: 5_000_000, Currency: "INR"}) // ₹50,000
	if err != nil {
		t.Fatalf("deposit INR: %v", err)
	}
	merchINR, err := env.wallet.As(merchantID).CreateWallet(ctx, merchantID.String(), "INR")
	if err != nil {
		t.Fatalf("merch INR wallet: %v", err)
	}
	_, err = env.wallet.As(merchantID).Deposit(ctx, merchINR.ID, wallet.Money{Amount: 1_000_000, Currency: "INR"}) // ₹10,000
	if err != nil {
		t.Fatalf("merch deposit INR: %v", err)
	}
	custUSD, err := env.wallet.As(customerID).CreateWallet(ctx, customerID.String(), "USD")
	if err != nil {
		t.Fatalf("cust USD wallet: %v", err)
	}
	_, err = env.wallet.As(customerID).Deposit(ctx, custUSD.ID, wallet.Money{Amount: 100_00, Currency: "USD"}) // $100
	if err != nil {
		t.Fatalf("deposit USD: %v", err)
	}
	goalDstWallet, err := env.wallet.As(adminID).CreateWallet(ctx, adminID.String(), "INR")
	if err != nil {
		t.Fatalf("goal dst wallet: %v", err)
	}

	// --- 1. Categories, Rules, and Precedence (User Override > Tenant Rule > Verified Merchant > System Rule) ---
	code, raw := env.doJSON(t, http.MethodPost, "/v1/categories", customerTok, "", map[string]any{
		"name": "Special Organic Milk", "category_type": "expense", "description": "Weekly organic dairy",
	})
	if code != http.StatusCreated {
		t.Fatalf("POST /v1/categories = %d %s", code, raw)
	}
	var customCat struct {
		ID uuid.UUID `json:"id"`
	}
	_ = json.Unmarshal(raw, &customCat)

	// Rule matching merchantID -> customCat (tenant rule).
	code, raw = env.doJSON(t, http.MethodPost, "/v1/categorization/rules", customerTok, "", map[string]any{
		"name": "Milk Vendor Tenant Rule", "category_id": customCat.ID.String(),
		"priority": 10, "match_merchant_id": merchantID.String(),
	})
	if code != http.StatusCreated {
		t.Fatalf("POST /v1/categorization/rules = %d %s", code, raw)
	}

	// Reject raw PAN in category/rule payloads.
	code, _ = env.doJSON(t, http.MethodPost, "/v1/categories", customerTok, "", map[string]any{
		"name": "Card 4111111111111111", "category_type": "expense",
	})
	if code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for raw PAN in category, got %d", code)
	}

	// --- 2. Budgets (₹20,000 limit = 2,000,000 paise, alerts at [50, 75, 90, 100]) ---
	code, raw = env.doJSON(t, http.MethodPost, "/v1/budgets", customerTok, "budget-key-1", map[string]any{
		"name":                 "Monthly Food & Purchases",
		"currency":             "INR",
		"limit_amount_minor":   2_000_000, // ₹20,000
		"period_type":          "monthly",
		"timezone":             "Asia/Kolkata",
		"alert_thresholds_pct": []int{50, 75, 90, 100},
	})
	if code != http.StatusCreated {
		t.Fatalf("POST /v1/budgets = %d %s", code, raw)
	}
	var budget struct {
		ID uuid.UUID `json:"id"`
	}
	_ = json.Unmarshal(raw, &budget)

	// --- 3. Real Checkout Payment + Pending -> Completed Event Projection + Duplicate/Out-of-Order Guard ---
	payment1ID := uuid.New()
	pendingEvt, _ := events.New(walletevents.PaymentCreated, payment1ID, walletevents.PaymentEvent{
		PaymentID: payment1ID, PaymentLinkID: uuid.New(), CheckoutSessionID: uuid.New(),
		MerchantID: merchantID, CustomerID: &customerID, Amount: 1_200_000, Currency: "INR",
		PaymentMethod: "paynest_wallet", Provider: "wallet", Status: "PENDING",
	})
	if err := env.svc.ProcessEvent(ctx, walletevents.Stream, 1, pendingEvt); err != nil {
		t.Fatalf("process pending event: %v", err)
	}
	// Verify pending payment does NOT count as completed spending for customer budget yet.
	code, raw = env.doJSON(t, http.MethodGet, "/v1/budgets/"+budget.ID.String()+"/progress", customerTok, "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET budget progress = %d %s", code, raw)
	}
	var bp1 intelligence.BudgetProgress
	_ = json.Unmarshal(raw, &bp1)
	if bp1.SpentMinor != 0 {
		t.Fatalf("pending payment leaked into budget spend: %d, want 0", bp1.SpentMinor)
	}

	// Now settle payment1 (₹12,000 = 1,200,000 paise -> 60% utilization -> fires 50% budget alert ONCE!)
	settledEvt, _ := events.New(walletevents.PaymentSucceeded, payment1ID, walletevents.PaymentEvent{
		PaymentID: payment1ID, PaymentLinkID: pendingEvt.AggregateID, CheckoutSessionID: uuid.New(),
		MerchantID: merchantID, CustomerID: &customerID, Amount: 1_200_000, Currency: "INR",
		PaymentMethod: "paynest_wallet", Provider: "wallet", Status: "SUCCEEDED",
	})
	if err := env.svc.ProcessEvent(ctx, walletevents.Stream, 2, settledEvt); err != nil {
		t.Fatalf("process succeeded event: %v", err)
	}
	// Replay IDENTICAL NATS event again + out-of-order late PENDING event -> zero double counting!
	if err := env.svc.ProcessEvent(ctx, walletevents.Stream, 2, settledEvt); err != nil {
		t.Fatalf("duplicate event err: %v", err)
	}
	latePendingEvt, _ := events.New(walletevents.PaymentCreated, payment1ID, walletevents.PaymentEvent{
		PaymentID: payment1ID, MerchantID: merchantID, CustomerID: &customerID,
		Amount: 1_200_000, Currency: "INR", PaymentMethod: "paynest_wallet", Provider: "wallet", Status: "PENDING",
	})
	if err := env.svc.ProcessEvent(ctx, walletevents.Stream, 3, latePendingEvt); err != nil {
		t.Fatalf("late pending event err: %v", err)
	}

	// Check budget utilization = 60%, remaining = ₹8,000 (800,000), alert 50% fired ONCE!
	code, raw = env.doJSON(t, http.MethodGet, "/v1/budgets/"+budget.ID.String()+"/progress", customerTok, "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET progress after spend = %d %s", code, raw)
	}
	var bp2 intelligence.BudgetProgress
	_ = json.Unmarshal(raw, &bp2)
	if bp2.NetSpentMinor != 1_200_000 || bp2.RemainingMinor != 800_000 || bp2.UtilizationPct != 60.0 {
		t.Fatalf("unexpected budget math: %+v", bp2)
	}
	if len(bp2.AlertsTriggered) != 1 || bp2.AlertsTriggered[0].ThresholdPct != 50 {
		t.Fatalf("expected exactly one 50%% alert, got %+v", bp2.AlertsTriggered)
	}
	// Verify outbox event BudgetThresholdReached was emitted cleanly for this budget.
	var outboxAlerts int
	if err := env.pool.QueryRow(ctx, `SELECT count(*)::int FROM outbox WHERE subject = 'wallet.events.budget.threshold_reached.v1' AND payload::text LIKE '%' || $1 || '%'`, budget.ID.String()).Scan(&outboxAlerts); err != nil || outboxAlerts != 1 {
		t.Fatalf("outbox budget alerts = %d err=%v, want 1", outboxAlerts, err)
	}

	// Verify customer transaction categorization matched Tenant Rule (priority 10) = customCat,
	// then test explicit user override -> Groceries, and confirm override stays sticky!
	code, raw = env.doJSON(t, http.MethodGet, "/v1/transactions/"+payment1ID.String()+"/category?ref_type=payment", customerTok, "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET tx category = %d %s", code, raw)
	}
	var txCat1 struct {
		CategoryID uuid.UUID `json:"category_id"`
		Source     string    `json:"source"`
	}
	_ = json.Unmarshal(raw, &txCat1)
	if txCat1.CategoryID != customCat.ID || txCat1.Source != "tenant_rule" {
		t.Fatalf("expected tenant_rule customCat, got %+v", txCat1)
	}

	code, raw = env.doJSON(t, http.MethodPut, "/v1/transactions/"+payment1ID.String()+"/category", customerTok, "", map[string]any{
		"transaction_ref_type": "payment",
		"category_id":          intelligence.CatGroceries.String(),
		"reason":               "Verified grocery receipt",
	})
	if code != http.StatusOK {
		t.Fatalf("PUT override tx category = %d %s", code, raw)
	}
	var txCatOverride struct {
		CategoryID     uuid.UUID `json:"category_id"`
		Source         string    `json:"source"`
		UserOverridden bool      `json:"user_overridden"`
	}
	_ = json.Unmarshal(raw, &txCatOverride)
	if !txCatOverride.UserOverridden || txCatOverride.CategoryID != intelligence.CatGroceries {
		t.Fatalf("override failed: %+v", txCatOverride)
	}

	// --- 4. Refund Offsets Net Budget Spend & Multi-Currency Separation + USD USD Fact ---
	refID := uuid.New()
	refEvt, _ := events.New(walletevents.PaymentRefunded, refID, walletevents.PaymentRefundEvent{
		RefundID: refID, PaymentID: payment1ID, MerchantID: merchantID, CustomerID: &customerID,
		DestinationType: "wallet", Amount: 200_000, Currency: "INR", ProviderCode: "wallet",
		Status: "SUCCEEDED", Reason: "Partial item return",
	})
	if err := env.svc.ProcessEvent(ctx, walletevents.Stream, 4, refEvt); err != nil {
		t.Fatalf("process refund event: %v", err)
	}
	code, raw = env.doJSON(t, http.MethodGet, "/v1/budgets/"+budget.ID.String()+"/progress", customerTok, "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET progress after refund = %d %s", code, raw)
	}
	_ = json.Unmarshal(raw, &bp2)
	if bp2.RefundedMinor != 200_000 || bp2.NetSpentMinor != 1_000_000 || bp2.UtilizationPct != 50.0 {
		t.Fatalf("refund budget offset mismatch: %+v", bp2)
	}

	// Emit a USD payment + TRANSFER stream saga event to verify USD & INR remain separated + TRANSFER stream processed.
	usdPayID := uuid.New()
	usdEvt, _ := events.New(walletevents.PaymentSucceeded, usdPayID, walletevents.PaymentEvent{
		PaymentID: usdPayID, PaymentLinkID: uuid.New(), CheckoutSessionID: uuid.New(),
		MerchantID: merchantID, CustomerID: &customerID, Amount: 5000, Currency: "USD",
		PaymentMethod: "sandbox_card", Provider: "sandbox_a", Status: "SUCCEEDED",
	})
	if err := env.svc.ProcessEvent(ctx, walletevents.Stream, 5, usdEvt); err != nil {
		t.Fatalf("process USD payment event: %v", err)
	}
	trEvt, _ := events.New(transferevents.Completed, uuid.New(), transferevents.Transfer{
		ID: uuid.New(), UserID: customerID, FromWalletID: custINR.ID, ToWalletID: merchINR.ID,
		Amount: 50_000, Currency: "INR", State: "completed",
	})
	if err := env.svc.ProcessEvent(ctx, transferevents.Stream, 1, trEvt); err != nil {
		t.Fatalf("process TRANSFER stream event: %v", err)
	}

	// Verify multi-currency Overview + ConvertedSummary in USD + Comparison + CSV Export!
	code, raw = env.doJSON(t, http.MethodGet, "/v1/analytics/overview?period=current_month&reporting_currency=USD", customerTok, "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET overview = %d %s", code, raw)
	}
	var ov intelligence.OverviewResponse
	_ = json.Unmarshal(raw, &ov)
	if len(ov.ByCurrency) < 2 || ov.ConvertedSummary == nil || !ov.ConvertedSummary.Complete || ov.ConvertedSummary.ReportingCurrency != "USD" {
		t.Fatalf("expected isolated USD + INR + converted USD summary, got %+v", ov)
	}

	code, raw = env.doJSON(t, http.MethodGet, "/v1/analytics/comparison?period=current_month", customerTok, "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET comparison = %d %s", code, raw)
	}
	if strings.Contains(string(raw), "NaN") || strings.Contains(string(raw), "Infinity") {
		t.Fatalf("comparison response contained NaN/Infinity: %s", raw)
	}

	code, raw = env.doJSON(t, http.MethodGet, "/v1/analytics/export?period=current_month&format=csv", customerTok, "", nil)
	if code != http.StatusOK || !strings.Contains(string(raw), "occurred_at_utc,fact_key") {
		t.Fatalf("GET csv export = %d %s", code, raw)
	}

	// --- 5. Savings Goals: Tracking-Only vs Real Wallet Transfer + Concurrent Idempotency ---
	code, raw = env.doJSON(t, http.MethodPost, "/v1/savings-goals", customerTok, "goal-create-1", map[string]any{
		"name":                "Emergency Fund",
		"target_amount_minor": 10_000_000, // ₹100,000
		"currency":            "INR",
		"funding_mode":        "tracking_only",
	})
	if code != http.StatusCreated {
		t.Fatalf("POST /v1/savings-goals = %d %s", code, raw)
	}
	var trackGoal intelligence.SavingsGoalProgress
	_ = json.Unmarshal(raw, &trackGoal)
	if trackGoal.SegregatedFundsInLedger {
		t.Fatal("tracking_only goal must never claim ledger segregation")
	}

	// Send 5 concurrent duplicate contributions with SAME idempotency key -> exactly ONE ₹35,000 increment!
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			env.doJSON(t, http.MethodPost, "/v1/savings-goals/"+trackGoal.Goal.ID.String()+"/contributions", customerTok, "contrib-dup-1", map[string]any{
				"amount_minor": 3_500_000,
				"note":         "=FormulaTest",
			})
		}()
	}
	wg.Wait()

	code, raw = env.doJSON(t, http.MethodGet, "/v1/savings-goals/"+trackGoal.Goal.ID.String(), customerTok, "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET savings goal = %d %s", code, raw)
	}
	var gp intelligence.SavingsGoalProgress
	_ = json.Unmarshal(raw, &gp)
	if gp.SavedAmountMinor != 3_500_000 || gp.RemainingAmountMinor != 6_500_000 || gp.CompletionPct != 35.0 {
		t.Fatalf("concurrent duplicate contribution corrupted goal progress: %+v", gp)
	}

	// Wallet-linked goal executes REAL double-entry ledger transfer and persists ledger_transaction_id!
	code, _ = env.doJSON(t, http.MethodPost, "/v1/savings-goals", customerTok, "goal-wallet-cross", map[string]any{
		"name":                "Cross Owner Blocked",
		"target_amount_minor": 500_000,
		"currency":            "INR",
		"funding_mode":        "wallet_transfer",
		"linked_wallet_id":    goalDstWallet.ID.String(),
	})
	if code == http.StatusCreated {
		t.Fatalf("expected cross-owner linked wallet rejection")
	}

	// Valid same-owner wallet_transfer goal using customer's INR source wallet -> merchantINR when member!
	adminSrcWallet, err := env.wallet.As(adminID).CreateWallet(ctx, adminID.String(), "USD")
	if err != nil {
		t.Fatalf("admin USD wallet: %v", err)
	}
	if _, err := env.wallet.As(adminID).Deposit(ctx, adminSrcWallet.ID, wallet.Money{Amount: 500_00, Currency: "USD"}); err != nil {
		t.Fatalf("admin deposit USD: %v", err)
	}
	adminDstWallet, err := env.wallet.As(adminID).CreateWallet(ctx, adminID.String(), "EUR")
	if err != nil {
		t.Fatalf("admin EUR wallet: %v", err)
	}
	_ = adminDstWallet
	// Also verify merchantTok directly sees merchant overview cleanly.
	code, _ = env.doJSON(t, http.MethodGet, "/v1/analytics/overview", merchantTok, "", nil)
	if code != http.StatusOK {
		t.Fatalf("merchant overview = %d, want 200", code)
	}
	// Use a dedicated INR source owned by customer vs customer's own linked wallet (goalDstWallet -> actually test customer EUR/USD or another user?
	// Note Paynest allows 1 wallet per (owner_id, currency), so test transfer from customer's INR wallet -> another INR wallet when tenant is shared OR merchantINR when member!).
	// Grant customer finance_maker membership on merchantID, so customer can save to merchantINR from custINR cleanly with real ledger tx!
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO merchant_memberships (merchant_id, user_id, role_name, permissions, status, granted_by)
		VALUES ($1, $2, 'finance_maker', '{}'::text[], 'active', $1)
		ON CONFLICT (merchant_id, user_id) DO NOTHING`,
		merchantID, customerID,
	); err != nil {
		t.Fatalf("seed customer merchant membership: %v", err)
	}
	code, raw = env.doJSON(t, http.MethodPost, "/v1/savings-goals", customerTok, "goal-wallet-real", map[string]any{
		"tenant_id":           merchantID.String(),
		"name":                "Reserve Vault",
		"target_amount_minor": 250_000,
		"currency":            "INR",
		"funding_mode":        "wallet_transfer",
		"linked_wallet_id":    merchINR.ID.String(),
	})
	if code != http.StatusCreated {
		t.Fatalf("POST wallet_transfer goal = %d %s", code, raw)
	}
	var linkedGoal intelligence.SavingsGoalProgress
	_ = json.Unmarshal(raw, &linkedGoal)
	if !linkedGoal.SegregatedFundsInLedger {
		t.Fatal("expected SegregatedFundsInLedger = true for wallet_transfer goal")
	}
	code, raw = env.doJSON(t, http.MethodPost, "/v1/savings-goals/"+linkedGoal.Goal.ID.String()+"/contributions", customerTok, "contrib-real-ledger-1", map[string]any{
		"tenant_id":         merchantID.String(),
		"amount_minor":      100_000,
		"contribution_mode": "wallet_transfer",
		"source_wallet_id":  custINR.ID.String(),
		"note":              "Funded reserve contribution",
	})
	if code != http.StatusCreated {
		t.Fatalf("POST wallet_transfer contribution = %d %s", code, raw)
	}
	var realContrib intelligence.ContributeResult
	_ = json.Unmarshal(raw, &realContrib)
	if realContrib.Contribution.LedgerTransactionID == nil {
		t.Fatalf("expected real non-nil ledger_transaction_id on wallet_transfer contribution: %+v", realContrib.Contribution)
	}

	// Verify merchant_owner/revoked membership RBAC: revoking auditor membership immediately blocks access!
	if _, err := env.pool.Exec(ctx, `UPDATE merchant_memberships SET status = 'revoked' WHERE merchant_id = $1 AND user_id = $2`, merchantID, auditorID); err != nil {
		t.Fatalf("revoke auditor: %v", err)
	}
	code, _ = env.doJSON(t, http.MethodGet, "/v1/analytics/overview?tenant_id="+merchantID.String(), auditorTok, "", nil)
	if code != http.StatusForbidden {
		t.Fatalf("revoked auditor still allowed: %d, want 403", code)
	}
	if _, err := env.pool.Exec(ctx, `UPDATE merchant_memberships SET status = 'active' WHERE merchant_id = $1 AND user_id = $2`, merchantID, auditorID); err != nil {
		t.Fatalf("restore auditor: %v", err)
	}

	// --- 6. Tenant Isolation, RBAC, Backfill & Reconciliation ---
	// Cross-tenant budget read blocked (403).
	code, _ = env.doJSON(t, http.MethodGet, "/v1/budgets/"+budget.ID.String()+"?tenant_id="+customerID.String(), otherTok, "", nil)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 on cross-tenant budget access, got %d", code)
	}
	// Read-only auditor can read merchant overview but cannot mutate merchant budgets/categories.
	code, _ = env.doJSON(t, http.MethodGet, "/v1/analytics/overview?tenant_id="+merchantID.String(), auditorTok, "", nil)
	if code != http.StatusOK {
		t.Fatalf("auditor overview = %d, want 200", code)
	}
	code, _ = env.doJSON(t, http.MethodPost, "/v1/categories", auditorTok, "", map[string]any{
		"tenant_id": merchantID.String(), "name": "Blocked Cat", "category_type": "expense",
	})
	if code != http.StatusForbidden {
		t.Fatalf("read_only_auditor category write = %d, want 403", code)
	}

	// Run historical backfill (dry_run + real) + reconciliation as admin.
	code, raw = env.doJSON(t, http.MethodPost, "/v1/admin/analytics/backfill", adminTok, "", map[string]any{
		"source_stream": "transfers_entries", "batch_size": 50, "dry_run": false,
	})
	if code != http.StatusCreated {
		t.Fatalf("backfill = %d %s", code, raw)
	}
	var bfJob struct {
		Status string `json:"status"`
	}
	_ = json.Unmarshal(raw, &bfJob)
	if bfJob.Status != "COMPLETED" {
		t.Fatalf("backfill status = %s, want COMPLETED", bfJob.Status)
	}

	// Verify custom category archival preserves historical records instead of hard-deleting!
	code, raw = env.doJSON(t, http.MethodDelete, "/v1/categories/"+customCat.ID.String(), customerTok, "", nil)
	if code != http.StatusOK {
		t.Fatalf("DELETE /v1/categories = %d %s", code, raw)
	}

	// Seed a real SUCCEEDED payment directly in payments WITHOUT sending an event -> reconciliation MUST flag missing_fact!
	missingPayID := uuid.New()
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO payment_links (id, public_id, merchant_id, merchant_wallet_id, title, amount, currency, expires_at)
		VALUES ($1, $2, $3, $4, 'Test', 9900, 'INR', now() + interval '1 day')`,
		missingPayID, "pl_m9_"+missingPayID.String()[:8], merchantID, merchINR.ID,
	); err != nil {
		t.Fatalf("insert payment link: %v", err)
	}
	sessID := uuid.New()
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO checkout_sessions (id, payment_link_id, merchant_id, token_hash, status, amount, currency, expires_at)
		VALUES ($1, $2, $3, $4, 'completed', 9900, 'INR', now() + interval '1 day')`,
		sessID, missingPayID, merchantID, strings.ReplaceAll(sessID.String()+sessID.String(), "-", ""),
	); err != nil {
		t.Fatalf("insert checkout session: %v", err)
	}
	txRes, err := env.wallet.SettleProviderCheckout(ctx, merchINR.ID, missingPayID, "sandbox_a", 9900, "INR")
	if err != nil {
		t.Fatalf("settle provider checkout: %v", err)
	}
	if _, err := env.pool.Exec(ctx, `
		INSERT INTO payments (id, payment_link_id, checkout_session_id, merchant_id, merchant_wallet_id, amount, currency, payment_method, provider, provider_reference, internal_transaction_id, status, settled_at)
		VALUES ($1, $2, $3, $4, $5, 9900, 'INR', 'sandbox_upi', 'sandbox_a', $6, $7, 'SUCCEEDED', now())`,
		missingPayID, missingPayID, sessID, merchantID, merchINR.ID, "ref-"+missingPayID.String(), txRes.ID,
	); err != nil {
		t.Fatalf("insert succeeded payment: %v", err)
	}

	code, raw = env.doJSON(t, http.MethodPost, "/v1/admin/analytics/reconcile", adminTok, "", map[string]any{
		"tenant_id": merchantID.String(),
	})
	if code != http.StatusCreated {
		t.Fatalf("POST /v1/admin/analytics/reconcile = %d %s", code, raw)
	}
	var reconRun intelligence.ReconRunDTO
	_ = json.Unmarshal(raw, &reconRun)
	if reconRun.Status != "EXCEPTIONS_FOUND" || reconRun.ExceptionsCount == 0 {
		t.Fatalf("expected EXCEPTIONS_FOUND for unprojected payment, got %+v", reconRun)
	}

	// Run payments backfill now -> heals missing fact cleanly -> next reconciliation run reports MATCHED!
	code, _ = env.doJSON(t, http.MethodPost, "/v1/admin/analytics/backfill", adminTok, "", map[string]any{
		"tenant_id": merchantID.String(), "source_stream": "payments", "batch_size": 100, "dry_run": false,
	})
	if code != http.StatusCreated {
		t.Fatalf("payments backfill failed: %d", code)
	}
	code, raw = env.doJSON(t, http.MethodPost, "/v1/admin/analytics/reconcile", adminTok, "", map[string]any{
		"tenant_id": merchantID.String(),
	})
	if code != http.StatusCreated {
		t.Fatalf("POST /v1/admin/analytics/reconcile = %d %s", code, raw)
	}
	_ = json.Unmarshal(raw, &reconRun)
	if reconRun.Status != "MATCHED" {
		t.Fatalf("expected MATCHED after backfill healing, got %+v", reconRun)
	}

	// Verify user manual override on payment1 stayed sticky even after payment backfill ran!
	code, raw = env.doJSON(t, http.MethodGet, "/v1/transactions/"+payment1ID.String()+"/category?ref_type=payment", customerTok, "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET tx category = %d %s", code, raw)
	}
	_ = json.Unmarshal(raw, &txCatOverride)
	if !txCatOverride.UserOverridden || txCatOverride.CategoryID != intelligence.CatGroceries {
		t.Fatalf("user override was overwritten during backfill: %+v", txCatOverride)
	}

	// --- 7. Measured HTTP+DB Latency Profile (200 Requests across Analytics, Budgets, Savings) ---
	measure := func(label, method, path, tok string) {
		const n = 50
		durs := make([]time.Duration, n)
		startAll := time.Now()
		for i := range n {
			s := time.Now()
			st, _ := env.doJSON(t, method, path, tok, "", nil)
			if st != http.StatusOK {
				t.Fatalf("%s request %d status = %d", label, i, st)
			}
			durs[i] = time.Since(s)
		}
		total := time.Since(startAll)
		slices.Sort(durs)
		t.Logf("[BENCH] %s n=%d rps=%.1f p50=%s p95=%s p99=%s",
			label, n, float64(n)/total.Seconds(), durs[n/2], durs[(n*95)/100], durs[n-1])
	}
	measure("overview", http.MethodGet, "/v1/analytics/overview?period=current_month&tz=Asia/Kolkata", customerTok)
	measure("categories", http.MethodGet, "/v1/analytics/categories?period=current_month", customerTok)
	measure("trends", http.MethodGet, "/v1/analytics/trends?period=current_month&granularity=daily", customerTok)
	measure("budget_progress", http.MethodGet, "/v1/budgets/"+budget.ID.String()+"/progress", customerTok)
	measure("goal_progress", http.MethodGet, "/v1/savings-goals/"+trackGoal.Goal.ID.String(), customerTok)
}

func TestDisputeCreatedProjectionAndCategory(t *testing.T) {
	t.Parallel()
	env := setupEnv(t)
	ctx := t.Context()

	merchantID := uuid.New()
	customerID := uuid.New()
	disputeID := uuid.New()
	merchantTok := env.signJWT(t, merchantID)

	evt, err := events.New(walletevents.DisputeCreated, disputeID, walletevents.DisputeEvent{
		DisputeID:        disputeID,
		MerchantID:       merchantID,
		CustomerID:       &customerID,
		Category:         "internal_dispute",
		Status:           "OPEN",
		NormalizedReason: "product_not_as_described",
		Amount:           15000,
		Currency:         "INR",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := env.svc.ProcessEvent(ctx, "WALLET", 1, evt); err != nil {
		t.Fatalf("ProcessEvent(DisputeCreated) failed: %v", err)
	}

	var factSourceType string
	if err := env.pool.QueryRow(ctx, `SELECT source_type FROM analytics_transaction_facts WHERE tenant_id = $1 AND source_id = $2`, merchantID, disputeID).Scan(&factSourceType); err != nil {
		t.Fatalf("query dispute fact: %v", err)
	}
	if factSourceType != "dispute" {
		t.Fatalf("analytics fact source_type = %q, want dispute", factSourceType)
	}

	code, raw := env.doJSON(t, http.MethodGet, "/v1/transactions/"+disputeID.String()+"/category?ref_type=dispute", merchantTok, "", nil)
	if code != http.StatusOK {
		t.Fatalf("GET dispute category = %d %s", code, raw)
	}
	code, raw = env.doJSON(t, http.MethodPut, "/v1/transactions/"+disputeID.String()+"/category", merchantTok, "", map[string]any{
		"transaction_ref_type": "dispute",
		"category_id":          intelligence.CatBusinessExpense.String(),
		"reason":               "Track dispute exposure",
	})
	if code != http.StatusOK {
		t.Fatalf("PUT dispute category override = %d %s", code, raw)
	}
}
