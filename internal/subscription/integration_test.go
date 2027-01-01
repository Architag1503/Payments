package subscription_test

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/fiston-user/payments/internal/auth"
	"github.com/fiston-user/payments/internal/checkout"
	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/fiston-user/payments/internal/platform/httpx"
	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/fiston-user/payments/internal/platform/postgres"
	"github.com/fiston-user/payments/internal/platform/redis"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/provider/sandbox"
	"github.com/fiston-user/payments/internal/routing"
	"github.com/fiston-user/payments/internal/subscription"
	"github.com/fiston-user/payments/internal/wallet"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	goredis "github.com/redis/go-redis/v9"
)

type subEnv struct {
	pool     *pgxpool.Pool
	rdb      *goredis.Client
	store    *wallet.Store
	wSvc     *wallet.Service
	reg      *provider.Registry
	sbxA     *sandbox.Provider
	sbxB     *sandbox.Provider
	sbxC     *sandbox.Provider
	router   *routing.Service
	chk      *checkout.Service
	sub      *subscription.Service
	signer   *auth.Signer
	verifier *authn.Verifier
	mux      http.Handler
	mu       sync.Mutex
	now      time.Time
}

func newSubEnv(t *testing.T, startNow time.Time) *subEnv {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test requires Docker Postgres and Redis")
	}
	pool, err := postgres.NewPool(t.Context(), postgresURL, 10)
	if err != nil {
		t.Fatalf("connect postgres: %v", err)
	}
	t.Cleanup(pool.Close)

	rdb, err := redis.NewClient(redisURL)
	if err != nil {
		t.Fatalf("connect redis: %v", err)
	}
	t.Cleanup(func() { rdb.Close() })

	_, err = pool.Exec(t.Context(), `
		TRUNCATE TABLE
			billing_attempts, invoice_line_items, invoices, invoice_sequences,
			billing_jobs, billing_cycles, subscription_events, subscriptions,
			subscription_prices, subscription_plans, payment_authorizations, retry_policies,
			provider_attempts, routing_decisions, payments, checkout_sessions, payment_links,
			routing_policy_versions, routing_policies, provider_fee_schedules,
			provider_accounts, provider_circuit_states, circuit_breaker_events,
			provider_health_snapshots, audit_log, providers, outbox
		RESTART IDENTITY CASCADE`)
	if err != nil {
		t.Fatalf("reset tables: %v", err)
	}
	_, err = pool.Exec(t.Context(), `
		INSERT INTO retry_policies (
			name, scope, merchant_id, retry_offsets_seconds, max_retries,
			grace_period_seconds, final_action, version, active
		) VALUES (
			'default-dunning-schedule', 'platform_default', NULL,
			ARRAY[86400, 259200, 432000], 3, 777600, 'mark_unpaid', 1, true
		)`)
	if err != nil {
		t.Fatalf("seed default retry policy: %v", err)
	}
	_ = rdb.FlushDB(t.Context()).Err()

	sbxA := sandbox.New(sandbox.Config{
		Name:              "sandbox_a",
		DisplayName:       "Sandbox PSP Alpha",
		Currencies:        []string{"INR", "USD", "EUR"},
		Methods:           []string{"card", "upi", "sandbox_card", "sandbox_upi"},
		Regions:           []string{"GLOBAL", "IN", "US", "EU"},
		Priority:          2,
		SupportsRefunds:   true,
		SupportsCapture:   true,
		SupportsRecurring: true,
	})
	sbxB := sandbox.New(sandbox.Config{
		Name:              "sandbox_b",
		DisplayName:       "Sandbox PSP Beta",
		Currencies:        []string{"INR", "USD", "EUR", "GBP"},
		Methods:           []string{"card", "upi", "sandbox_card", "sandbox_upi"},
		Regions:           []string{"GLOBAL", "IN", "US", "EU", "GB"},
		Priority:          3,
		SupportsRefunds:   true,
		SupportsRecurring: true,
	})
	// Priority 1, INR & card enabled, BUT SupportsRecurring=false: must be filtered out for subscriptions!
	sbxC := sandbox.New(sandbox.Config{
		Name:              "sandbox_c",
		DisplayName:       "Sandbox PSP Gamma (One-Time Only)",
		Currencies:        []string{"INR", "USD", "EUR"},
		Methods:           []string{"card", "sandbox_card"},
		Regions:           []string{"GLOBAL", "IN", "US", "EU"},
		Priority:          1,
		SupportsRecurring: false,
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
	// Configure safe cross-provider failover across eligible recurring providers by default.
	adminActor := uuid.New()
	pol, err := router.CreatePolicy(t.Context(), adminActor, true, routing.CreatePolicyInput{
		Name:     "recurring-default-failover",
		Scope:    routing.ScopePlatformDefault,
		Strategy: routing.StrategyPriority,
		Config: routing.PolicyConfig{
			EnableFailover:      true,
			MaxFailoverAttempts: 2,
		},
	})
	if err != nil {
		t.Fatalf("CreatePolicy failover: %v", err)
	}
	if _, err := router.ActivatePolicy(t.Context(), adminActor, true, pol.ID, true, "enable failover for test"); err != nil {
		t.Fatalf("ActivatePolicy failover: %v", err)
	}

	chk := checkout.NewService(checkout.Config{
		WalletStore:   store,
		WalletService: wSvc,
		Keys:          keys,
		Providers:     reg,
		Router:        router,
		ProviderPolicy: provider.Policy{
			Timeout:     500 * time.Millisecond,
			MaxAttempts: 1,
			BaseBackoff: 5 * time.Millisecond,
			MaxBackoff:  50 * time.Millisecond,
		},
		Logger: slog.New(slog.DiscardHandler),
	})

	env := &subEnv{
		pool:   pool,
		rdb:    rdb,
		store:  store,
		wSvc:   wSvc,
		reg:    reg,
		sbxA:   sbxA,
		sbxB:   sbxB,
		sbxC:   sbxC,
		router: router,
		chk:    chk,
		now:    startNow.UTC(),
	}
	subSvc := subscription.NewService(subscription.Config{
		WalletStore:   store,
		WalletService: wSvc,
		Checkout:      chk,
		Providers:     reg,
		Router:        router,
		Keys:          keys,
		Now:           env.Now,
		LeaseDuration: 15 * time.Second,
		Logger:        slog.New(slog.DiscardHandler),
	})
	chk.SetSubscriptionHook(subSvc)
	env.sub = subSvc

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	env.signer = auth.NewSigner(priv, 15*time.Minute)
	env.verifier = authn.NewVerifier(pub)

	api := http.NewServeMux()
	subscription.NewHandler(subSvc).RegisterAuthenticated(api)
	api.HandleFunc("/", httpx.NotFound)
	env.mux = env.verifier.Require(httpx.Routes(api))
	return env
}

func (e *subEnv) Now() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.now
}

func (e *subEnv) SetNow(t time.Time) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.now = t.UTC()
}

func (e *subEnv) Advance(d time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.now = e.now.Add(d)
}

func (e *subEnv) Token(id uuid.UUID, roles ...string) string {
	tok, _ := e.signer.Issue(id, time.Now(), roles...)
	return tok
}

func (e *subEnv) Balance(t *testing.T, wID uuid.UUID) int64 {
	t.Helper()
	b, err := e.wSvc.Balance(t.Context(), wID)
	if err != nil {
		t.Fatalf("balance %s: %v", wID, err)
	}
	return b.Balance
}

func doJSONReq(t *testing.T, h http.Handler, method, path, tok string, hdrs map[string]string, body any) (int, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, r)
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdrs {
		req.Header.Set(k, v)
	}
	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, req)
	return rr.Code, rr.Body.Bytes()
}

func TestMilestone5ScenariosAB_LifecycleRenewalPriceSnapshot(t *testing.T) {
	env := newSubEnv(t, time.Date(2026, 1, 31, 10, 0, 0, 0, time.UTC))
	merchantID, customerID := uuid.New(), uuid.New()
	merchWallet, err := env.wSvc.CreateWallet(t.Context(), merchantID.String(), "INR")
	if err != nil {
		t.Fatal(err)
	}

	// Non-recurring / one-time consent MUST be rejected for subscriptions.
	oneTimeAuth, err := env.sub.CreateAuthorization(t.Context(), merchantID, subscription.CreateAuthorizationInput{
		CustomerID:          customerID,
		PaymentMethod:       "card",
		ProviderTokenRef:    "one_time_tok_1",
		Currency:            "INR",
		RecurringAuthorized: false,
		ConsentScope:        "one_time",
	})
	if err != nil {
		t.Fatalf("CreateAuthorization one_time: %v", err)
	}
	plan, priceV1, err := env.sub.CreatePlan(t.Context(), merchantID, subscription.CreatePlanInput{
		Name:            "Pro Monthly",
		WalletID:        &merchWallet.ID,
		BillingInterval: "monthly",
		IntervalCount:   1,
		Currency:        "INR",
		AmountMinor:     49900, // INR 499.00
	})
	if err != nil || priceV1.Version != 1 {
		t.Fatalf("CreatePlan: %+v %v", plan, err)
	}
	if _, _, err := env.sub.CreateSubscription(t.Context(), merchantID, "bad-auth", subscription.CreateSubscriptionInput{
		CustomerID:      customerID,
		PlanID:          plan.ID,
		AuthorizationID: oneTimeAuth.ID,
	}); !errors.Is(err, subscription.ErrRecurringAuthRequired) {
		t.Fatalf("expected ErrRecurringAuthRequired for one_time auth, got %v", err)
	}
	// Raw PAN/CVV must be rejected.
	if _, err := env.sub.CreateAuthorization(t.Context(), merchantID, subscription.CreateAuthorizationInput{
		CustomerID: customerID, PaymentMethod: "card", ProviderTokenRef: "4111111111111111",
		Currency: "INR", RecurringAuthorized: true, ConsentScope: "recurring_subscription",
	}); err == nil {
		t.Fatal("expected raw PAN to be rejected")
	}

	// Scenario A: Establish recurring authorization & create subscription -> ACTIVE, Invoice #1 PAID.
	recAuth, err := env.sub.CreateAuthorization(t.Context(), merchantID, subscription.CreateAuthorizationInput{
		CustomerID:          customerID,
		CustomerEmail:       "alice@paynest.local",
		PaymentMethod:       "card",
		ProviderTokenRef:    "mandate_tok_a_1",
		Currency:            "INR",
		RecurringAuthorized: true,
		ConsentScope:        "recurring_subscription",
	})
	if err != nil {
		t.Fatalf("CreateAuthorization recurring: %v", err)
	}

	detail, replayed, err := env.sub.CreateSubscription(t.Context(), merchantID, "sub-a-1", subscription.CreateSubscriptionInput{
		CustomerID:      customerID,
		CustomerEmail:   "alice@paynest.local",
		CustomerName:    "Alice",
		PlanID:          plan.ID,
		AuthorizationID: recAuth.ID,
		Scenario:        "success",
	})
	if err != nil || replayed {
		t.Fatalf("CreateSubscription: err=%v replayed=%v", err, replayed)
	}
	if detail.Subscription.Status != string(subscription.StatusActive) {
		t.Fatalf("subscription status = %s, want ACTIVE", detail.Subscription.Status)
	}
	if detail.Payment == nil || detail.Payment.Provider != "sandbox_a" {
		t.Fatalf("expected smart routing to exclude sandbox_c (SupportsRecurring=false) and select sandbox_a, got %+v", detail.Payment)
	}
	if detail.Invoice == nil || detail.Invoice.Status != string(subscription.InvoicePaid) || detail.Invoice.TotalMinor != 49900 {
		t.Fatalf("expected PAID invoice 49900 INR, got %+v", detail.Invoice)
	}
	if bal := env.Balance(t, merchWallet.ID); bal != 49900 {
		t.Fatalf("merchant balance = %d, want 49900", bal)
	}
	// Jan 31 anchor clamps first renewal date to Feb 28!
	if wantNext := time.Date(2026, 2, 28, 10, 0, 0, 0, time.UTC); detail.Subscription.NextBillingAt == nil || !detail.Subscription.NextBillingAt.Equal(wantNext) {
		t.Fatalf("NextBillingAt = %v, want Feb 28 (%s)", detail.Subscription.NextBillingAt, wantNext)
	}

	// Update plan price -> v2 (79900 INR). Existing subscription & Invoice #1 must remain 49900!
	newAmt := int64(79900)
	_, priceV2, err := env.sub.UpdatePlan(t.Context(), merchantID, plan.ID, subscription.UpdatePlanInput{AmountMinor: &newAmt})
	if err != nil || priceV2 == nil || priceV2.Version != 2 {
		t.Fatalf("UpdatePlan v2: %+v err=%v", priceV2, err)
	}

	// Scenario B: Advance clock to Feb 28 -> automatic renewal collects INR 49900 (v1 snapshot)
	// and sets next billing back to Mar 31!
	env.SetNow(time.Date(2026, 2, 28, 10, 0, 0, 0, time.UTC))
	sum, err := env.sub.RunSchedulerTick(t.Context(), "worker-1", 10)
	if err != nil || sum.CyclesDiscovered != 1 || sum.JobsProcessed != 1 {
		t.Fatalf("renewal tick: sum=%+v err=%v", sum, err)
	}
	subAfter, err := env.sub.GetSubscription(t.Context(), merchantID, false, detail.Subscription.ID)
	if err != nil {
		t.Fatal(err)
	}
	if wantMar31 := time.Date(2026, 3, 31, 10, 0, 0, 0, time.UTC); subAfter.NextBillingAt == nil || !subAfter.NextBillingAt.Equal(wantMar31) {
		t.Fatalf("expected anchor restored to Mar 31 (%s), got %v", wantMar31, subAfter.NextBillingAt)
	}
	if bal := env.Balance(t, merchWallet.ID); bal != 99800 {
		t.Fatalf("merchant balance after renewal = %d, want 99800", bal)
	}
	invs, _, err := env.sub.ListInvoices(t.Context(), merchantID, false, subscription.InvoicesFilter{SubscriptionID: &detail.Subscription.ID})
	if err != nil || len(invs) != 2 || invs[0].TotalMinor != 49900 || invs[1].TotalMinor != 49900 {
		t.Fatalf("expected 2 PAID invoices each 49900 INR honoring v1 snapshot, got %+v err=%v", invs, err)
	}

	// VoidInvoice must forbid voiding PAID invoice; DB trigger must reject tampering!
	if _, err := env.sub.VoidInvoice(t.Context(), merchantID, false, invs[0].ID, "bad"); !errors.Is(err, subscription.ErrInvoiceCannotVoid) {
		t.Fatalf("expected ErrInvoiceCannotVoid for PAID invoice, got %v", err)
	}
	if _, err := env.pool.Exec(t.Context(), `UPDATE invoices SET total_minor = 100 WHERE id = $1`, invs[0].ID); err == nil {
		t.Fatal("expected DB immutability trigger to reject mutation of PAID invoice")
	}
}

func TestMilestone5ScenariosCD_ConcurrentSchedulerAndCrashRecovery(t *testing.T) {
	env := newSubEnv(t, time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC))
	merchantID, customerID := uuid.New(), uuid.New()
	merchWallet, _ := env.wSvc.CreateWallet(t.Context(), merchantID.String(), "INR")
	plan, _, _ := env.sub.CreatePlan(t.Context(), merchantID, subscription.CreatePlanInput{
		Name: "Trial-Then-Monthly", WalletID: &merchWallet.ID, BillingInterval: "monthly",
		Currency: "INR", AmountMinor: 49900, TrialDays: 7,
	})
	authz, _ := env.sub.CreateAuthorization(t.Context(), merchantID, subscription.CreateAuthorizationInput{
		CustomerID: customerID, PaymentMethod: "card", ProviderTokenRef: "mandate_tok_c1",
		Currency: "INR", RecurringAuthorized: true, ConsentScope: "recurring_subscription",
	})

	// Test idempotent subscription creation under concurrent duplicate calls!
	var wgCreate sync.WaitGroup
	results := make([]subscription.CreateSubscriptionDetail, 5)
	errs := make([]error, 5)
	for i := range 5 {
		wgCreate.Add(1)
		go func(idx int) {
			defer wgCreate.Done()
			d, _, e := env.sub.CreateSubscription(t.Context(), merchantID, "idem-create-sub", subscription.CreateSubscriptionInput{
				CustomerID: customerID, PlanID: plan.ID, AuthorizationID: authz.ID,
			})
			results[idx] = d
			errs[idx] = e
		}(i)
	}
	wgCreate.Wait()
	subID := uuid.Nil
	for i, e := range errs {
		if e != nil && !errors.Is(e, subscription.ErrDuplicateActiveSub) {
			t.Fatalf("goroutine %d unexpected err: %v", i, e)
		}
		if results[i].Subscription.ID != uuid.Nil {
			if subID == uuid.Nil {
				subID = results[i].Subscription.ID
			} else if results[i].Subscription.ID != subID {
				t.Fatalf("concurrent duplicate CreateSubscription minted two subscriptions: %s != %s", results[i].Subscription.ID, subID)
			}
		}
	}
	if bal := env.Balance(t, merchWallet.ID); bal != 0 {
		t.Fatalf("trialing subscription should not charge before trial ends; balance=%d", bal)
	}

	// Scenario C: Trial ends -> 8 schedulers/workers race concurrently on the exact due subscription!
	env.Advance(7 * 24 * time.Hour)
	var wgRace sync.WaitGroup
	for i := range 8 {
		wgRace.Add(1)
		go func(workerIdx int) {
			defer wgRace.Done()
			_, _ = env.sub.RunSchedulerTick(t.Context(), fmt.Sprintf("worker-%d", workerIdx), 10)
		}(i)
	}
	wgRace.Wait()

	if bal := env.Balance(t, merchWallet.ID); bal != 49900 {
		t.Fatalf("concurrent schedulers charged %d instead of exactly 49900 once!", bal)
	}
	cycles, _, _ := env.sub.ListBillingCycles(t.Context(), merchantID, false, &subID, "", nil, nil, "", 20)
	if len(cycles) != 1 || cycles[0].BillingType != string(subscription.BillingTrialConversion) || cycles[0].Status != string(subscription.CycleSucceeded) {
		t.Fatalf("expected 1 canonical trial_conversion SUCCEEDED cycle, got %+v", cycles)
	}

	// Scenario D1: Worker creates invoice and crashes while holding CLAIMED lease; lease expires -> worker 2 reuses exact invoice & settles once!
	env.SetNow(env.Now().Add(31 * 24 * time.Hour))
	disc, _, err := env.sub.DiscoverDueSubscriptions(t.Context(), 10)
	if err != nil || disc != 1 {
		t.Fatalf("discover cycle 2: disc=%d err=%v", disc, err)
	}
	cycles, _, _ = env.sub.ListBillingCycles(t.Context(), merchantID, false, &subID, "", nil, nil, "", 20)
	cycle2 := cycles[0]
	// Simulate partial worker crash: Claim job, create Invoice, hold expired lease.
	var inv2ID uuid.UUID
	var inv2Num string
	err = env.store.RunTx(t.Context(), func(tx pgx.Tx, q *walletdb.Queries) error {
		subRow, _ := q.GetSubscriptionByID(t.Context(), subID)
		planRow, _ := q.GetSubscriptionPlanByID(t.Context(), plan.ID)
		cycRow, _ := q.GetBillingCycleByID(t.Context(), cycle2.ID)
		inv, iErr := env.sub.CreateOrReuseInvoiceTx(t.Context(), q, subRow, planRow, cycRow, subRow.AmountMinor, "subscription", "Crash before payment test")
		if iErr != nil {
			return iErr
		}
		inv2ID, inv2Num = inv.ID, inv.InvoiceNumber
		_, _ = q.UpdateBillingCycleReferences(t.Context(), walletdb.UpdateBillingCycleReferencesParams{
			Status: string(subscription.CycleInvoiced), InvoiceID: &inv2ID, ID: cycRow.ID,
		})
		// Mark job CLAIMED with already-expired lease by crashed worker-dead.
		jRow, _ := q.LockBillingJobByCycleID(t.Context(), cycRow.ID)
		_, _ = tx.Exec(t.Context(), `
			UPDATE billing_jobs
			SET status = 'CLAIMED', lease_owner = 'crashed-worker', lease_expires_at = $2, fencing_token = 5
			WHERE id = $1`, jRow.ID, env.Now().Add(-1*time.Minute))
		return nil
	})
	if err != nil {
		t.Fatalf("inject crash state: %v", err)
	}

	callsBefore := env.sbxA.Calls()
	recSum, err := env.sub.RunSchedulerTick(t.Context(), "recovery-worker", 10)
	if err != nil || recSum.LeasesRecovered != 1 || recSum.JobsProcessed != 1 {
		t.Fatalf("crash recovery tick: sum=%+v err=%v", recSum, err)
	}
	if calls := env.sbxA.Calls() - callsBefore; calls != 1 {
		t.Fatalf("expected exactly 1 provider call after recovering post-invoice crash, got %d", calls)
	}
	reloadedInv, _, _ := env.sub.GetInvoice(t.Context(), merchantID, false, inv2ID)
	if reloadedInv.InvoiceNumber != inv2Num || reloadedInv.Status != string(subscription.InvoicePaid) {
		t.Fatalf("crash recovery failed to reuse original invoice %s: %+v", inv2Num, reloadedInv)
	}
	if bal := env.Balance(t, merchWallet.ID); bal != 99800 {
		t.Fatalf("merchant balance after crash recovery = %d, want 99800", bal)
	}
}

func TestMilestone5ScenariosEF_FailureDunningFailoverAndAmbiguousWebhook(t *testing.T) {
	env := newSubEnv(t, time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC))
	merchantID, custID := uuid.New(), uuid.New()
	merchWallet, _ := env.wSvc.CreateWallet(t.Context(), merchantID.String(), "INR")
	plan, _, _ := env.sub.CreatePlan(t.Context(), merchantID, subscription.CreatePlanInput{
		Name: "Resilient Pro", WalletID: &merchWallet.ID, BillingInterval: "monthly",
		Currency: "INR", AmountMinor: 100_000,
	})
	authz, _ := env.sub.CreateAuthorization(t.Context(), merchantID, subscription.CreateAuthorizationInput{
		CustomerID: custID, PaymentMethod: "card", ProviderTokenRef: "mandate_tok_ef",
		Currency: "INR", RecurringAuthorized: true, ConsentScope: "recurring_subscription",
	})
	detail, _, err := env.sub.CreateSubscription(t.Context(), merchantID, "sub-ef", subscription.CreateSubscriptionInput{
		CustomerID: custID, PlanID: plan.ID, AuthorizationID: authz.ID, Scenario: "success",
	})
	if err != nil {
		t.Fatal(err)
	}
	subID := detail.Subscription.ID

	// Scenario E: Next cycle due May 1 -> both sandbox_a & sandbox_b decline (insufficient_funds).
	// Subscription becomes PAST_DUE and Retry 1 is scheduled for +1d!
	env.SetNow(time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC))
	env.sbxA.EnqueueOutcomes(sandbox.ScriptedOutcome{
		Scenario: sandbox.ScenarioFail, FailureCode: "insufficient_funds", FailureReason: "insufficient funds",
	})
	_, _ = env.sub.RunSchedulerTick(t.Context(), "w1", 10)

	subPast, _ := env.sub.GetSubscription(t.Context(), merchantID, false, subID)
	if subPast.Status != string(subscription.StatusPastDue) {
		t.Fatalf("expected PAST_DUE after decline, got %s", subPast.Status)
	}
	cycles, _, _ := env.sub.ListBillingCycles(t.Context(), merchantID, false, &subID, "", nil, nil, "", 10)
	cycMay := cycles[0]
	if cycMay.Status != string(subscription.CycleRetryScheduled) || cycMay.NextRetryAt == nil {
		t.Fatalf("expected RETRY_SCHEDULED cycle, got %+v", cycMay)
	}

	// Retry 1 due (+24h): sandbox_a returns definitive 503 pre-send/unavailable -> smart routing fails over safely to sandbox_b -> succeeds!
	env.SetNow(cycMay.NextRetryAt.Add(time.Second))
	env.sbxA.EnqueueOutcomes(sandbox.ScriptedOutcome{Scenario: sandbox.ScenarioUnavailable})
	env.sbxB.EnqueueOutcomes(sandbox.ScriptedOutcome{Scenario: sandbox.ScenarioSuccess})
	sum, err := env.sub.RunSchedulerTick(t.Context(), "w2", 10)
	if err != nil || sum.JobsProcessed != 1 {
		t.Fatalf("retry recovery tick: %+v err=%v", sum, err)
	}
	subRecovered, _ := env.sub.GetSubscription(t.Context(), merchantID, false, subID)
	if subRecovered.Status != string(subscription.StatusActive) {
		t.Fatalf("expected recovered ACTIVE after failover retry, got %s", subRecovered.Status)
	}
	// Total balance: Apr (100_000) + May recovery (100_000) = 200_000.
	if bal := env.Balance(t, merchWallet.ID); bal != 200_000 {
		t.Fatalf("balance after failover retry = %d, want 200000", bal)
	}

	// Scenario F: June 1 -> sandbox_a suffers AMBIGUOUS timeout after charging; Paynest MUST NOT retry or failover to sandbox_b!
	env.SetNow(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
	sbxBCallsBefore := env.sbxB.Calls()
	env.sbxA.EnqueueOutcomes(sandbox.ScriptedOutcome{
		Scenario: sandbox.ScenarioAmbiguousTimeout, VerifyResolution: sandbox.ScenarioSuccess,
	})
	_, _ = env.sub.RunSchedulerTick(t.Context(), "w3", 10)
	if env.sbxB.Calls() != sbxBCallsBefore {
		t.Fatalf("ambiguous timeout triggered forbidden failover to sandbox_b! calls before=%d after=%d", sbxBCallsBefore, env.sbxB.Calls())
	}
	cycles, _, _ = env.sub.ListBillingCycles(t.Context(), merchantID, false, &subID, "", nil, nil, "", 10)
	cycJune := cycles[0]
	if cycJune.Status != string(subscription.CycleAmbiguousPending) || cycJune.PaymentID == nil {
		t.Fatalf("expected AMBIGUOUS_PENDING cycle with PaymentID, got %+v", cycJune)
	}
	// Admin manual retry button must strictly refuse retrying while ambiguous!
	jobs, _ := env.sub.ListAdminBillingJobs(t.Context(), &merchantID, "AWAITING_RECONCILIATION", 10)
	if len(jobs) != 1 {
		t.Fatalf("expected 1 AWAITING_RECONCILIATION job, got %+v", jobs)
	}
	if _, err := env.sub.AdminRetryJob(t.Context(), uuid.New(), jobs[0].ID); !errors.Is(err, subscription.ErrAmbiguousInProgress) {
		t.Fatalf("expected ErrAmbiguousInProgress from AdminRetryJob, got %v", err)
	}

	// Now simulate duplicate signed async webhook from sandbox_a arriving twice -> settles invoice & subscription ONCE!
	pDetail, err := env.chk.GetPaymentDetail(t.Context(), merchantID, *cycJune.PaymentID)
	if err != nil {
		t.Fatal(err)
	}
	dupEvt := provider.WebhookEvent{
		Provider:          "sandbox_a",
		EventID:           "evt_ambig_june_1",
		EventType:         "payment.succeeded",
		ProviderReference: "sandbox_a_" + pDetail.Payment.ID.String(),
		Status:            provider.StatusSucceeded,
		Amount:            100_000,
		Currency:          "INR",
	}
	if err := env.chk.HandleProviderEvent(t.Context(), dupEvt); err != nil {
		t.Fatalf("HandleProviderEvent #1: %v", err)
	}
	if err := env.chk.HandleProviderEvent(t.Context(), dupEvt); err != nil {
		t.Fatalf("HandleProviderEvent #2 (duplicate): %v", err)
	}
	if bal := env.Balance(t, merchWallet.ID); bal != 300_000 {
		t.Fatalf("balance after ambiguous webhook resolution = %d, want 300000", bal)
	}
	subJune, _ := env.sub.GetSubscription(t.Context(), merchantID, false, subID)
	if wantJuly := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC); subJune.NextBillingAt == nil || !subJune.NextBillingAt.Equal(wantJuly) {
		t.Fatalf("expected July 1 next billing after June ambiguous webhook settlement, got %v", subJune.NextBillingAt)
	}
	_ = walletevents.PaymentRecovered
}

func TestMilestone5ScenariosGHI_CancelProrationCatchupAndSecurityRBAC(t *testing.T) {
	env := newSubEnv(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	merchantID, customerID, otherMerchant := uuid.New(), uuid.New(), uuid.New()
	merchWallet, _ := env.wSvc.CreateWallet(t.Context(), merchantID.String(), "INR")

	basicPlan, _, _ := env.sub.CreatePlan(t.Context(), merchantID, subscription.CreatePlanInput{
		Name: "Basic INR", WalletID: &merchWallet.ID, BillingInterval: "monthly",
		Currency: "INR", AmountMinor: 10_000, // 100.00
	})
	proPlan, _, _ := env.sub.CreatePlan(t.Context(), merchantID, subscription.CreatePlanInput{
		Name: "Pro INR", WalletID: &merchWallet.ID, BillingInterval: "monthly",
		Currency: "INR", AmountMinor: 20_000, // 200.00
	})
	authz, _ := env.sub.CreateAuthorization(t.Context(), merchantID, subscription.CreateAuthorizationInput{
		CustomerID: customerID, PaymentMethod: "card", ProviderTokenRef: "mandate_tok_ghi",
		Currency: "INR", RecurringAuthorized: true, ConsentScope: "recurring_subscription",
	})

	detail, _, err := env.sub.CreateSubscription(t.Context(), merchantID, "sub-ghi", subscription.CreateSubscriptionInput{
		CustomerID: customerID, PlanID: basicPlan.ID, AuthorizationID: authz.ID,
		ProrationPolicy: "immediate", CatchupPolicy: "charge_single_catchup", Scenario: "success",
	})
	if err != nil {
		t.Fatal(err)
	}
	subID := detail.Subscription.ID

	// Scenario H: Advance 16 days (~half month: Jan 1 -> Jan 16 in 31-day Jan -> slightly under half) -> immediate upgrade Basic -> Pro!
	env.SetNow(time.Date(2026, 1, 16, 12, 0, 0, 0, time.UTC))
	upRes, err := env.sub.ChangePlan(t.Context(), merchantID, false, subID, subscription.ChangePlanInput{
		NewPlanID: proPlan.ID, ProrationPolicy: "immediate", Scenario: "success",
	})
	if err != nil || !upRes.Immediate || upRes.Proration == nil || upRes.Proration.NetAmountMinor != 5000 {
		t.Fatalf("expected immediate proration net 5000 minor (50.00 INR), got %+v err=%v", upRes, err)
	}
	if upRes.Invoice == nil || upRes.Invoice.Status != string(subscription.InvoicePaid) {
		t.Fatalf("expected paid proration adjustment invoice, got %+v", upRes.Invoice)
	}
	// Balance = 10,000 + 5,000 = 15,000! And original Invoice #1 must remain 10,000 untouched.
	if bal := env.Balance(t, merchWallet.ID); bal != 15_000 {
		t.Fatalf("balance after immediate proration upgrade = %d, want 15000", bal)
	}

	// Scenario I: Missed scheduler recovery! Stop scheduler across Feb & Mar -> resume on Mar 15!
	env.SetNow(time.Date(2026, 3, 15, 0, 0, 0, 0, time.UTC))
	sumCatch, err := env.sub.RunSchedulerTick(t.Context(), "catchup-worker", 10)
	if err != nil || sumCatch.CyclesDiscovered != 1 || sumCatch.JobsProcessed != 1 {
		t.Fatalf("missed scheduler catch-up tick: %+v err=%v", sumCatch, err)
	}
	if bal := env.Balance(t, merchWallet.ID); bal != 35_000 {
		t.Fatalf("balance after catchup renewal at pro 20,000 = %d, want 35000", bal)
	}

	// Pause & Resume lifecycle check.
	paused, err := env.sub.PauseSubscription(t.Context(), merchantID, false, subID, "holiday pause")
	if err != nil || paused.Status != string(subscription.StatusPaused) {
		t.Fatalf("PauseSubscription failed: %+v err=%v", paused, err)
	}
	env.Advance(5 * 24 * time.Hour)
	resumed, err := env.sub.ResumeSubscription(t.Context(), merchantID, false, subID)
	if err != nil || resumed.Status != string(subscription.StatusActive) {
		t.Fatalf("ResumeSubscription failed: %+v err=%v", resumed, err)
	}

	// Scenario G: Cancel at period end keeps entitlement until CurrentPeriodEnd, then cancels without renewal.
	schedCancel, err := env.sub.CancelSubscription(t.Context(), customerID, false, subID, false, "customer cancelled at period end")
	if err != nil || !schedCancel.CancelAtPeriodEnd || schedCancel.Status != string(subscription.StatusActive) {
		t.Fatalf("CancelAtPeriodEnd failed: %+v err=%v", schedCancel, err)
	}
	env.SetNow(schedCancel.CurrentPeriodEnd.Add(time.Minute))
	sumCancel, err := env.sub.RunSchedulerTick(t.Context(), "cancel-worker", 10)
	if err != nil || sumCancel.SubscriptionsMoved != 1 || sumCancel.CyclesDiscovered != 0 {
		t.Fatalf("period-end cancel tick failed: %+v err=%v", sumCancel, err)
	}
	finalSub, _ := env.sub.GetSubscription(t.Context(), merchantID, false, subID)
	if finalSub.Status != string(subscription.StatusCancelled) {
		t.Fatalf("expected CANCELLED at period end, got %s", finalSub.Status)
	}
	// Balance remains 35,000 — NO charge emitted after cancellation!
	if bal := env.Balance(t, merchWallet.ID); bal != 35_000 {
		t.Fatalf("expected no renewal charge after cancellation; bal=%d", bal)
	}

	// HTTP Tenant Isolation & Admin RBAC checks:
	otherTok := env.Token(otherMerchant)
	revTok := env.Token(uuid.New(), "reviewer")
	adminTok := env.Token(uuid.New(), "admin")
	merchTok := env.Token(merchantID)

	if code, _ := doJSONReq(t, env.mux, "GET", "/v1/subscriptions/"+subID.String(), otherTok, nil, nil); code != http.StatusNotFound {
		t.Fatalf("cross-tenant GET subscription status = %d, want 404", code)
	}
	if code, _ := doJSONReq(t, env.mux, "GET", "/v1/admin/billing/reconciliation", merchTok, nil, nil); code != http.StatusForbidden {
		t.Fatalf("merchant hitting admin reconciliation = %d, want 403", code)
	}
	if code, _ := doJSONReq(t, env.mux, "GET", "/v1/admin/billing/reconciliation", revTok, nil, nil); code != http.StatusOK {
		t.Fatalf("reviewer reading admin reconciliation = %d, want 200", code)
	}
	if code, _ := doJSONReq(t, env.mux, "POST", "/v1/admin/billing/jobs/"+uuid.NewString()+"/retry", revTok, nil, nil); code != http.StatusForbidden {
		t.Fatalf("reviewer attempting admin retry = %d, want 403", code)
	}
	if code, body := doJSONReq(t, env.mux, "GET", "/v1/admin/billing/reconciliation", adminTok, nil, nil); code != http.StatusOK {
		t.Fatalf("admin reconciliation = %d %s", code, body)
	}

	// Mandatory Ledger & Billing Reconciliation Invariant Verification:
	recReport, err := env.sub.AdminBillingReconciliation(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if healthy, _ := recReport["healthy"].(bool); !healthy {
		t.Fatalf("reconciliation reported unhealthy state: %+v", recReport)
	}
}

func TestMilestone5WalletAutoDebitStaleFenceAndRetryExhaustion(t *testing.T) {
	env := newSubEnv(t, time.Date(2026, 2, 1, 9, 0, 0, 0, time.UTC))
	merchantID, custID := uuid.New(), uuid.New()
	merchWallet, _ := env.wSvc.CreateWallet(t.Context(), merchantID.String(), "INR")
	custWallet, _ := env.wSvc.CreateWallet(t.Context(), custID.String(), "INR")
	_, _ = env.wSvc.Deposit(t.Context(), custWallet.ID, wallet.Money{Amount: 100_000, Currency: "INR"})

	// 1. Authorized paynest_wallet recurring subscription debits customer wallet & credits merchant wallet atomically.
	walletAuth, err := env.sub.CreateAuthorization(t.Context(), merchantID, subscription.CreateAuthorizationInput{
		CustomerID:          custID,
		PaymentMethod:       checkout.MethodPaynestWallet,
		WalletID:            &custWallet.ID,
		Currency:            "INR",
		RecurringAuthorized: true,
		ConsentScope:        "recurring_subscription",
	})
	if err != nil {
		t.Fatalf("wallet auth create: %v", err)
	}
	planW, _, _ := env.sub.CreatePlan(t.Context(), merchantID, subscription.CreatePlanInput{
		Name: "Wallet Plan INR", WalletID: &merchWallet.ID, BillingInterval: "monthly",
		Currency: "INR", AmountMinor: 49900,
	})
	subW, _, err := env.sub.CreateSubscription(t.Context(), merchantID, "sub-wallet-1", subscription.CreateSubscriptionInput{
		CustomerID: custID, PlanID: planW.ID, AuthorizationID: walletAuth.ID,
	})
	if err != nil || subW.Subscription.Status != string(subscription.StatusActive) {
		t.Fatalf("wallet subscription create: %+v err=%v", subW, err)
	}
	if gotCust := env.Balance(t, custWallet.ID); gotCust != 50100 {
		t.Fatalf("customer wallet balance = %d, want 50100", gotCust)
	}
	if gotMerch := env.Balance(t, merchWallet.ID); gotMerch != 49900 {
		t.Fatalf("merchant wallet balance = %d, want 49900", gotMerch)
	}

	// 2. Crash after payment SUCCEEDED (stale job recovery must sync without charging a second time).
	env.Advance(30 * 24 * time.Hour)
	_, _, err = env.sub.DiscoverDueSubscriptions(t.Context(), 10)
	if err != nil {
		t.Fatal(err)
	}
	cycles, _, _ := env.sub.ListBillingCycles(t.Context(), merchantID, false, &subW.Subscription.ID, "", nil, nil, "", 10)
	cycW := cycles[0]
	var subRowW walletdb.Subscription
	var cycRowW walletdb.BillingCycle
	var invWID uuid.UUID
	err = env.store.RunTx(t.Context(), func(tx pgx.Tx, q *walletdb.Queries) error {
		subRow, _ := q.GetSubscriptionByID(t.Context(), subW.Subscription.ID)
		planRow, _ := q.GetSubscriptionPlanByID(t.Context(), planW.ID)
		cycRow, _ := q.GetBillingCycleByID(t.Context(), cycW.ID)
		inv, iErr := env.sub.CreateOrReuseInvoiceTx(t.Context(), q, subRow, planRow, cycRow, subRow.AmountMinor, "subscription", "Crash after wallet debit test")
		if iErr != nil {
			return iErr
		}
		_, _ = q.UpdateBillingCycleReferences(t.Context(), walletdb.UpdateBillingCycleReferencesParams{
			Status: string(subscription.CycleProcessing), InvoiceID: &inv.ID, AttemptCount: 1, ID: cycRow.ID,
		})
		subRowW = subRow
		cycRowW = cycRow
		invWID = inv.ID
		return nil
	})
	if err != nil {
		t.Fatalf("prepare prior debit invoice: %v", err)
	}
	// Debit via ExecuteRecurringCharge outside DB tx BEFORE job marked COMPLETE (crash simulation).
	res, eErr := env.chk.ExecuteRecurringCharge(t.Context(), checkout.RecurringChargeInput{
		SubscriptionID:   subRowW.ID,
		BillingCycleID:   cycRowW.ID,
		InvoiceID:        invWID,
		AuthorizationID:  walletAuth.ID,
		MerchantID:       subRowW.MerchantID,
		MerchantWalletID: subRowW.MerchantWalletID,
		CustomerID:       subRowW.CustomerID,
		PayerWalletID:    &custWallet.ID,
		AmountMinor:      subRowW.AmountMinor,
		Currency:         subRowW.Currency,
		PaymentMethod:    checkout.MethodPaynestWallet,
		IdempotencyKey:   cycRowW.IdempotencyKey,
	})
	if eErr != nil || res.Outcome != "SUCCEEDED" {
		t.Fatalf("simulate prior debit failed: %+v %v", res, eErr)
	}
	// Force job back into CLAIMED with expired lease to simulate crash right before job finalization!
	err = env.store.RunTx(t.Context(), func(tx pgx.Tx, q *walletdb.Queries) error {
		jRow, _ := q.LockBillingJobByCycleID(t.Context(), cycRowW.ID)
		_, _ = tx.Exec(t.Context(), `
			UPDATE billing_jobs SET status = 'CLAIMED', lease_owner = 'crashed-w', lease_expires_at = $2, fencing_token = 9
			WHERE id = $1`, jRow.ID, env.Now().Add(-1*time.Minute))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotCust := env.Balance(t, custWallet.ID); gotCust != 200 {
		t.Fatalf("customer wallet balance before recovery = %d, want 200", gotCust)
	}
	// Run recovery tick -> lease recovered, worker sees existing SUCCEEDED payment, ZERO extra debit!
	if _, err := env.sub.RunSchedulerTick(t.Context(), "recovery-after-pay", 10); err != nil {
		t.Fatal(err)
	}
	if gotCust := env.Balance(t, custWallet.ID); gotCust != 200 {
		t.Fatalf("customer wallet charged twice on post-payment crash recovery! got=%d want=200", gotCust)
	}

	// 3. Merchant custom RetryPolicy exhaustion (max_retries=1) -> marks UNPAID + UNCOLLECTIBLE.
	merch2, cust2 := uuid.New(), uuid.New()
	mW2, _ := env.wSvc.CreateWallet(t.Context(), merch2.String(), "INR")
	rPol, err := env.sub.CreateRetryPolicy(t.Context(), merch2, false, &merch2, "strict-1-retry", []int32{3600}, 1, 2, "mark_unpaid")
	if err != nil {
		t.Fatal(err)
	}
	plan2, _, _ := env.sub.CreatePlan(t.Context(), merch2, subscription.CreatePlanInput{
		Name: "Strict Retry Plan", WalletID: &mW2.ID, BillingInterval: "monthly",
		Currency: "INR", AmountMinor: 49900,
	})
	auth2, _ := env.sub.CreateAuthorization(t.Context(), merch2, subscription.CreateAuthorizationInput{
		CustomerID: cust2, PaymentMethod: "card", ProviderTokenRef: "mandate_tok_exh",
		Currency: "INR", RecurringAuthorized: true, ConsentScope: "recurring_subscription",
	})
	// Both sandbox_a and sandbox_b fail initial attempt & retry -> exhaustion!
	env.sbxA.EnqueueOutcomes(sandbox.ScriptedOutcome{Scenario: sandbox.ScenarioFail, FailureCode: "insufficient_funds", FailureReason: "declined"})
	subExh, _, err := env.sub.CreateSubscription(t.Context(), merch2, "sub-exh-1", subscription.CreateSubscriptionInput{
		CustomerID: cust2, PlanID: plan2.ID, AuthorizationID: auth2.ID, RetryPolicyID: &rPol.ID,
	})
	if err != nil || subExh.Subscription.Status != string(subscription.StatusPastDue) {
		t.Fatalf("expected PAST_DUE on initial decline, got %+v err=%v", subExh, err)
	}
	// Advance past 1h retry offset -> Retry 1 also declines -> retries exhausted -> UNPAID!
	env.Advance(2 * time.Hour)
	env.sbxA.EnqueueOutcomes(sandbox.ScriptedOutcome{Scenario: sandbox.ScenarioFail, FailureCode: "insufficient_funds", FailureReason: "still insufficient"})
	_, _ = env.sub.RunSchedulerTick(t.Context(), "exhaust-worker", 10)
	finalExh, _ := env.sub.GetSubscription(t.Context(), merch2, false, subExh.Subscription.ID)
	if finalExh.Status != string(subscription.StatusUnpaid) {
		t.Fatalf("expected UNPAID after retry exhaustion, got %s", finalExh.Status)
	}
	exhInvs, _, _ := env.sub.ListInvoices(t.Context(), merch2, false, subscription.InvoicesFilter{SubscriptionID: &finalExh.ID})
	if len(exhInvs) != 1 || exhInvs[0].Status != string(subscription.InvoiceUncollectible) {
		t.Fatalf("expected UNCOLLECTIBLE invoice upon exhaustion, got %+v", exhInvs)
	}

	// 4. Verify CatchupSkipMissed advances period past missed interval without charging skipped cycles.
	merch3, cust3 := uuid.New(), uuid.New()
	mW3, _ := env.wSvc.CreateWallet(t.Context(), merch3.String(), "INR")
	plan3, _, _ := env.sub.CreatePlan(t.Context(), merch3, subscription.CreatePlanInput{
		Name: "Skip Missed Plan", WalletID: &mW3.ID, BillingInterval: "monthly",
		Currency: "INR", AmountMinor: 25_000,
	})
	auth3, _ := env.sub.CreateAuthorization(t.Context(), merch3, subscription.CreateAuthorizationInput{
		CustomerID: cust3, PaymentMethod: "card", ProviderTokenRef: "mandate_tok_skip",
		Currency: "INR", RecurringAuthorized: true, ConsentScope: "recurring_subscription",
	})
	subSkip, _, _ := env.sub.CreateSubscription(t.Context(), merch3, "sub-skip-1", subscription.CreateSubscriptionInput{
		CustomerID: cust3, PlanID: plan3.ID, AuthorizationID: auth3.ID, CatchupPolicy: "skip_missed", Scenario: "success",
	})
	env.Advance(95 * 24 * time.Hour)
	_, _ = env.sub.RunSchedulerTick(t.Context(), "skip-worker", 10)
	if bal := env.Balance(t, mW3.ID); bal != 25_000 {
		t.Fatalf("CatchupSkipMissed should advance period without retroactive charges; balance=%d want=25000", bal)
	}
	skipAfter, _ := env.sub.GetSubscription(t.Context(), merch3, false, subSkip.Subscription.ID)
	if skipAfter.NextBillingAt == nil || !skipAfter.NextBillingAt.After(env.Now()) {
		t.Fatalf("expected CatchupSkipMissed next billing aligned > now (%s), got %v", env.Now(), skipAfter.NextBillingAt)
	}
}
