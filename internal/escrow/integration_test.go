package escrow_test

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/fiston-user/payments/internal/auth"
	"github.com/fiston-user/payments/internal/checkout"
	"github.com/fiston-user/payments/internal/escrow"
	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/fiston-user/payments/internal/platform/httpx"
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

type escrowEnv struct {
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
	esc      *escrow.Service
	signer   *auth.Signer
	verifier *authn.Verifier
	mux      http.Handler
	mu       sync.Mutex
	now      time.Time
}

var initRoutingOnce sync.Once

func newEscrowEnv(t *testing.T, startNow time.Time) *escrowEnv {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test requires Docker Postgres and Redis")
	}
	pool, err := postgres.NewPool(t.Context(), postgresURL, 16)
	if err != nil {
		t.Fatalf("connect postgres: %v", err)
	}
	t.Cleanup(pool.Close)

	rdb, err := redis.NewClient(redisURL)
	if err != nil {
		t.Fatalf("connect redis: %v", err)
	}
	t.Cleanup(func() { rdb.Close() })
	_ = rdb.FlushDB(t.Context()).Err()

	sbxA := sandbox.New(sandbox.Config{
		Name:                         "sandbox_a",
		DisplayName:                  "Sandbox PSP Alpha (Full Escrow + Payouts)",
		Currencies:                   []string{"INR", "USD", "EUR", "GBP", "JPY"},
		Methods:                      []string{"card", "upi", "sandbox_card", "sandbox_upi"},
		Regions:                      []string{"GLOBAL", "IN", "US", "EU", "GB", "JP"},
		Priority:                     1,
		SupportsRefunds:              true,
		SupportsPartialRefunds:       true,
		SupportsCapture:              true,
		SupportsDelayedCapture:       true,
		SupportsPartialCapture:       true,
		SupportsAuthorization:        true,
		SupportsRecurring:            true,
		SupportsSplitSettlement:      true,
		SupportsManagedBeneficiaries: true,
		SupportsPayouts:              true,
		SupportsPayoutStatusLookup:   true,
		SupportsPayoutReversal:       true,
	})
	sbxB := sandbox.New(sandbox.Config{
		Name:                       "sandbox_b",
		DisplayName:                "Sandbox PSP Beta (Delayed Capture)",
		Currencies:                 []string{"INR", "USD", "EUR", "GBP"},
		Methods:                    []string{"card", "upi", "sandbox_card", "sandbox_upi"},
		Regions:                    []string{"GLOBAL", "IN", "US", "EU", "GB"},
		Priority:                   2,
		SupportsRefunds:            true,
		SupportsAuthorization:      true,
		SupportsDelayedCapture:     true,
		SupportsPayouts:            true,
		SupportsPayoutStatusLookup: false,
	})
	sbxC := sandbox.New(sandbox.Config{
		Name:                    "sandbox_c",
		DisplayName:             "Sandbox PSP Gamma (No Payouts / No Delayed Capture)",
		Currencies:              []string{"INR", "USD", "EUR"},
		Methods:                 []string{"card", "sandbox_card"},
		Regions:                 []string{"GLOBAL", "IN", "US", "EU"},
		Priority:                3,
		SupportsRefunds:         false,
		SupportsDelayedCapture:  false,
		SupportsAuthorization:   false,
		SupportsSplitSettlement: false,
		SupportsPayouts:         false,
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
		t.Fatalf("sync routing providers: %v", err)
	}
	// Configure priority routing once per shared test container, preferring sandbox_a.
	var routeInitErr error
	initRoutingOnce.Do(func() {
		adminID := uuid.New()
		_, routeInitErr = router.CreatePolicy(t.Context(), adminID, true, routing.CreatePolicyInput{
			Name:     "escrow-test-policy",
			Scope:    routing.ScopePlatformDefault,
			Strategy: routing.StrategyPriority,
			Config:   routing.PolicyConfig{EnableFailover: true, MaxFailoverAttempts: 2},
			Activate: true,
		})
	})
	if routeInitErr != nil {
		t.Fatalf("create routing policy: %v", routeInitErr)
	}

	chk := checkout.NewService(checkout.Config{
		WalletStore:   store,
		WalletService: wSvc,
		Keys:          keys,
		Providers:     reg,
		Router:        router,
		PublicBaseURL: "http://localhost:8080",
		SessionTTL:    30 * time.Minute,
		Logger:        slog.New(slog.DiscardHandler),
	})

	env := &escrowEnv{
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

	esc := escrow.NewService(escrow.Config{
		WalletStore:   store,
		WalletService: wSvc,
		Checkout:      chk,
		Providers:     reg,
		Router:        router,
		Keys:          keys,
		Now:           env.clock,
		LeaseDuration: 10 * time.Second,
		RetrySchedule: []time.Duration{time.Second, 2 * time.Second},
		Logger:        slog.New(slog.DiscardHandler),
	})
	chk.SetEscrowHook(esc)
	env.esc = esc

	pub, priv, _ := ed25519.GenerateKey(nil)
	env.signer = auth.NewSigner(priv, 10*time.Minute)
	env.verifier = authn.NewVerifier(pub)

	api := http.NewServeMux()
	wallet.NewHandler(wSvc, keys).Register(api)
	checkout.NewHandler(chk, env.verifier).RegisterAuthenticated(api)
	escrow.NewHandler(esc).RegisterAuthenticated(api)
	root := http.NewServeMux()
	root.Handle("/v1/", env.verifier.Require(httpx.Routes(api)))
	env.mux = httpx.Chain(httpx.Routes(root), httpx.RequestID, httpx.Recover(slog.New(slog.DiscardHandler)))
	return env
}

func (e *escrowEnv) clock() time.Time {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.now
}

func (e *escrowEnv) advance(d time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.now = e.now.Add(d)
}

func (e *escrowEnv) mustWallet(t *testing.T, ownerID uuid.UUID, currency string, depositMinor int64) wallet.Account {
	t.Helper()
	w, err := e.wSvc.CreateWallet(t.Context(), ownerID.String(), currency)
	if err != nil {
		t.Fatalf("create wallet: %v", err)
	}
	if depositMinor > 0 {
		if _, err := e.wSvc.As(ownerID).Deposit(t.Context(), w.ID, wallet.Money{Amount: depositMinor, Currency: currency}); err != nil {
			t.Fatalf("deposit: %v", err)
		}
	}
	return w
}

func (e *escrowEnv) assertReconciled(t *testing.T) {
	t.Helper()
	rec, err := e.store.Reconcile(t.Context())
	if err != nil {
		t.Fatalf("Reconcile error: %v", err)
	}
	if len(rec.Discrepancies) > 0 {
		t.Fatalf("double-entry reconciliation discrepancies (%d): %+v", len(rec.Discrepancies), rec.Discrepancies)
	}
}

func boolPtr(v bool) *bool { return &v }

func TestScenario1And2_BasicEscrowHoldIsolationPartialReleaseAndReplay(t *testing.T) {
	e := newEscrowEnv(t, time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
	ctx := t.Context()

	merchantID := uuid.New()
	customerID := uuid.New()
	recipientID := uuid.New()
	mWallet := e.mustWallet(t, merchantID, "INR", 0)
	cWallet := e.mustWallet(t, customerID, "INR", 1_500_000) // INR 15,000.00
	rWallet := e.mustWallet(t, recipientID, "INR", 0)

	esc, replayed, err := e.esc.CreateEscrow(ctx, merchantID, "s1-create", escrow.CreateEscrowInput{
		ExpectedAmount:   1_000_000, // INR 10,000.00
		Currency:         "INR",
		MerchantWalletID: &mWallet.ID,
		CustomerID:       &customerID,
		PayerWalletID:    &cWallet.ID,
		Title:            "Scenario 1 Basic Escrow",
		FundingMode:      string(escrow.FundingInternalLedgerHold),
		AutoHold:         boolPtr(true),
	})
	if err != nil || replayed || esc.Status != string(escrow.StateCreated) {
		t.Fatalf("CreateEscrow = (%+v, %v, %v)", esc, replayed, err)
	}

	// Idempotent key reuse with different amount must conflict.
	if _, _, err := e.esc.CreateEscrow(ctx, merchantID, "s1-create", escrow.CreateEscrowInput{
		ExpectedAmount: 2_000_000, Currency: "INR",
	}); !errors.Is(err, idempotency.ErrKeyReused) {
		t.Fatalf("expected ErrKeyReused on payload mismatch, got %v", err)
	}

	// Customer pays escrow INR 10,000.00 -> held cleanly in ledger.
	esc, pay, replayed, err := e.esc.InitiateEscrowPayment(ctx, customerID, false, esc.ID, "s1-pay", escrow.InitiateEscrowPaymentInput{
		PaymentMethod: checkout.MethodPaynestWallet,
		CustomerID:    &customerID,
		PayerWalletID: &cWallet.ID,
	})
	if err != nil || replayed {
		t.Fatalf("InitiateEscrowPayment = (%+v, %+v, %v, %v)", esc, pay, replayed, err)
	}
	if esc.Status != string(escrow.StateHeld) || esc.HeldAmount != 1_000_000 || esc.RemainingEligible != 1_000_000 {
		t.Fatalf("expected HELD 1000000, got %+v", esc)
	}

	// Customer wallet available balance dropped to INR 5,000.00; merchant sees INR 10,000.00 held in escrow (unspendable).
	cbd, err := e.wSvc.As(customerID).BalanceBreakdown(ctx, cWallet.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cbd.AvailableBalance != 500_000 || cbd.TotalBalance != 500_000 {
		t.Fatalf("unexpected customer balance breakdown: %+v", cbd)
	}
	if _, err := e.wSvc.As(customerID).Transfer(ctx, cWallet.ID.String(), rWallet.ID.String(), wallet.Money{Amount: 600_000, Currency: "INR"}); !errors.Is(err, wallet.ErrInsufficientFunds) {
		t.Fatalf("expected ErrInsufficientFunds trying to spend held funds, got %v", err)
	}

	mbBefore, err := e.wSvc.As(merchantID).BalanceBreakdown(ctx, mWallet.ID)
	if err != nil {
		t.Fatal(err)
	}
	if mbBefore.AvailableBalance != 0 || mbBefore.EscrowHeldBalance != 1_000_000 || mbBefore.HeldBalance != 1_000_000 || mbBefore.TotalBalance != 1_000_000 {
		t.Fatalf("unexpected merchant balance breakdown before release: %+v", mbBefore)
	}

	// Merchant cannot spend unreleased escrow balance.
	if _, err := e.wSvc.As(merchantID).Transfer(ctx, mWallet.ID.String(), rWallet.ID.String(), wallet.Money{Amount: 100_000, Currency: "INR"}); !errors.Is(err, wallet.ErrInsufficientFunds) {
		t.Fatalf("merchant spent unreleased escrow: got %v", err)
	}

	// Scenario 2: Partial release INR 4,000.00, check remaining INR 6,000.00, reject over-release, release remaining INR 6,000.00.
	rel1, err := e.esc.ReleaseFunds(ctx, merchantID, false, esc.ID, "s2-rel-1", escrow.ReleaseInput{
		Amount: 400_000,
		Reason: "Milestone 1 accepted",
	})
	if err != nil {
		t.Fatalf("ReleaseFunds partial: %v", err)
	}
	if rel1.Escrow.Status != string(escrow.StatePartiallyReleased) || rel1.Escrow.ReleasedAmount != 400_000 || rel1.Escrow.RemainingEligible != 600_000 {
		t.Fatalf("unexpected partial release state: %+v", rel1.Escrow)
	}
	if _, err := e.esc.ReleaseFunds(ctx, merchantID, false, esc.ID, "s2-rel-over", escrow.ReleaseInput{Amount: 700_000}); !errors.Is(err, escrow.ErrInsufficientHeld) {
		t.Fatalf("over-release must fail with ErrInsufficientHeld, got %v", err)
	}

	rel2, err := e.esc.ReleaseFunds(ctx, merchantID, false, esc.ID, "s2-rel-2", escrow.ReleaseInput{
		Full:   true,
		Reason: "Final delivery",
	})
	if err != nil {
		t.Fatalf("ReleaseFunds final: %v", err)
	}
	if rel2.Escrow.Status != string(escrow.StateReleased) || rel2.Escrow.RemainingEligible != 0 || rel2.Escrow.ReleasedAmount != 1_000_000 {
		t.Fatalf("unexpected final release state: %+v", rel2.Escrow)
	}
	// Duplicate idempotent release must replay without crediting merchant again.
	rel2Replay, err := e.esc.ReleaseFunds(ctx, merchantID, false, esc.ID, "s2-rel-2", escrow.ReleaseInput{Full: true, Reason: "Final delivery"})
	if err != nil || !rel2Replay.Replayed {
		t.Fatalf("expected replayed release, got (%+v, %v)", rel2Replay, err)
	}
	// Duplicate release with new key on settled escrow must fail.
	if _, err := e.esc.ReleaseFunds(ctx, merchantID, false, esc.ID, "s2-rel-dup-key", escrow.ReleaseInput{Amount: 100}); !errors.Is(err, escrow.ErrInsufficientHeld) && !errors.Is(err, escrow.ErrInvalidTransition) {
		t.Fatalf("duplicate release on RELEASED escrow succeeded unexpectedly: %v", err)
	}

	mb, _ := e.wSvc.As(merchantID).BalanceBreakdown(ctx, mWallet.ID)
	if mb.AvailableBalance != 1_000_000 {
		t.Fatalf("merchant wallet balance = %d, want 1000000", mb.AvailableBalance)
	}
	e.assertReconciled(t)
}

func TestScenario3And4And5And6_SplitsSnapshotsPayoutFailureAndAmbiguousTimeout(t *testing.T) {
	e := newEscrowEnv(t, time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
	ctx := t.Context()

	merchantID := uuid.New()
	vendorID := uuid.New()
	customerID := uuid.New()
	mWallet := e.mustWallet(t, merchantID, "INR", 0)
	vWallet := e.mustWallet(t, vendorID, "INR", 0)
	cWallet := e.mustWallet(t, customerID, "INR", 5_000_000)

	benA, err := e.esc.CreateBeneficiary(ctx, merchantID, false, escrow.CreateBeneficiaryInput{
		DisplayName:     "Beneficiary A Wallet",
		BeneficiaryType: "vendor",
		SettlementMode:  "wallet",
		WalletID:        &vWallet.ID,
		Currency:        "INR",
		KYCStatus:       "verified",
	})
	if err != nil {
		t.Fatal(err)
	}
	benB, err := e.esc.CreateBeneficiary(ctx, merchantID, false, escrow.CreateBeneficiaryInput{
		DisplayName:            "Beneficiary B Bank Payout",
		BeneficiaryType:        "partner",
		SettlementMode:         "provider_payout",
		Currency:               "INR",
		ProviderCode:           "sandbox_a",
		ProviderBeneficiaryRef: "ben_tok_sandbox_a_partner_b",
		PayoutMethod:           "sandbox_bank_transfer",
		KYCStatus:              "verified",
	})
	if err != nil {
		t.Fatal(err)
	}
	benM, err := e.esc.CreateBeneficiary(ctx, merchantID, false, escrow.CreateBeneficiaryInput{
		DisplayName:     "Merchant Share",
		BeneficiaryType: "merchant",
		SettlementMode:  "wallet",
		WalletID:        &mWallet.ID,
		Currency:        "INR",
		KYCStatus:       "verified",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Unsupported provider payout capability must be rejected immediately.
	if _, err := e.esc.CreateBeneficiary(ctx, merchantID, false, escrow.CreateBeneficiaryInput{
		DisplayName:            "Unsupported Payout PSP",
		BeneficiaryType:        "partner",
		SettlementMode:         "provider_payout",
		Currency:               "INR",
		ProviderCode:           "sandbox_c",
		ProviderBeneficiaryRef: "ben_tok_c",
		KYCStatus:              "verified",
	}); !errors.Is(err, escrow.ErrUnsupportedCap) {
		t.Fatalf("expected ErrUnsupportedCap for sandbox_c payout beneficiary, got %v", err)
	}

	// Scenario 3: 50% / 30% / 20% versioned split config; edit to v2 must not affect pinned v1 escrow!
	splitCfg, err := e.esc.CreateSplitConfiguration(ctx, merchantID, escrow.UpsertSplitConfigInput{
		Name:     "Scenario 3 Split 50-30-20",
		Currency: "INR",
		Rules: []escrow.SplitRuleInput{
			{BeneficiaryID: benA.ID, AllocationType: "percentage", PercentageBps: 5000, Priority: 1},
			{BeneficiaryID: benB.ID, AllocationType: "percentage", PercentageBps: 3000, Priority: 2},
			{BeneficiaryID: benM.ID, AllocationType: "percentage", PercentageBps: 2000, Priority: 3},
		},
	})
	if err != nil || splitCfg.CurrentVersion != 1 {
		t.Fatalf("CreateSplitConfiguration = (%+v, %v)", splitCfg, err)
	}

	esc3, _, err := e.esc.CreateEscrow(ctx, merchantID, "s3-create", escrow.CreateEscrowInput{
		ExpectedAmount:   1_000_000, // INR 10,000.00
		Currency:         "INR",
		MerchantWalletID: &mWallet.ID,
		CustomerID:       &customerID,
		PayerWalletID:    &cWallet.ID,
		SplitConfigID:    &splitCfg.ID,
		AutoHold:         boolPtr(true),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Edit config to v2 (10% / 10% / 80%) AFTER escrow creation -> esc3 remains pinned to v1!
	v2, err := e.esc.UpdateSplitConfiguration(ctx, merchantID, splitCfg.ID, escrow.UpsertSplitConfigInput{
		Name:     "Edited Split v2",
		Currency: "INR",
		Rules: []escrow.SplitRuleInput{
			{BeneficiaryID: benA.ID, AllocationType: "percentage", PercentageBps: 1000, Priority: 1},
			{BeneficiaryID: benB.ID, AllocationType: "percentage", PercentageBps: 1000, Priority: 2},
			{BeneficiaryID: benM.ID, AllocationType: "percentage", PercentageBps: 8000, Priority: 3},
		},
	})
	if err != nil || v2.CurrentVersion != 2 {
		t.Fatalf("UpdateSplitConfiguration = (%+v, %v)", v2, err)
	}

	esc3, _, _, err = e.esc.InitiateEscrowPayment(ctx, customerID, false, esc3.ID, "s3-pay", escrow.InitiateEscrowPaymentInput{
		PaymentMethod: checkout.MethodPaynestWallet,
		CustomerID:    &customerID,
		PayerWalletID: &cWallet.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Scenario 5: Inject payout failure first, then ambiguous timeout resolved via LookupPayoutStatus (Scenario 6)!
	e.sbxA.EnqueuePayoutOutcomes(
		sandbox.ScriptedOutcome{Scenario: sandbox.ScenarioFail, FailureCode: "bank_rejected", FailureReason: "beneficiary rail temporary outage"},
		sandbox.ScriptedOutcome{Scenario: sandbox.ScenarioAmbiguousTimeout, VerifyResolution: sandbox.ScenarioSuccess},
	)

	rel3, err := e.esc.ReleaseFunds(ctx, merchantID, false, esc3.ID, "s3-rel", escrow.ReleaseInput{
		Full:   true,
		Reason: "Shipped",
	})
	if err != nil {
		t.Fatalf("ReleaseFunds split: %v", err)
	}
	if len(rel3.Allocations) != 3 {
		t.Fatalf("allocations count = %d, want 3", len(rel3.Allocations))
	}
	if rel3.Allocations[0].Amount != 500_000 || rel3.Allocations[1].Amount != 300_000 || rel3.Allocations[2].Amount != 200_000 {
		t.Fatalf("v1 snapshot violated! got %+v", rel3.Allocations)
	}
	// Wallet shares settled immediately while benB payout stays QUEUED awaiting worker.
	vb, _ := e.wSvc.As(vendorID).BalanceBreakdown(ctx, vWallet.ID)
	if vb.AvailableBalance != 500_000 {
		t.Fatalf("vendor wallet balance = %d, want 500000", vb.AvailableBalance)
	}

	// Worker attempt 1 -> Scenario 5 Failure -> payout MUST remain FAILED (not settled!).
	if _, err := e.esc.RunWorkerTick(ctx, "worker-1", 10); err != nil {
		t.Fatal(err)
	}
	var po escrow.PayoutInstruction
	var foundBenB bool
	for _, cand := range rel3.Payouts {
		if cand.SettlementMode == "provider_payout" {
			po = cand
			foundBenB = true
			break
		}
	}
	if !foundBenB {
		t.Fatalf("expected provider_payout instruction for Ben B in %+v", rel3.Payouts)
	}
	po, atts, err := e.esc.GetPayoutDetail(ctx, merchantID, false, po.ID)
	if err != nil {
		t.Fatal(err)
	}
	if po.Status != string(escrow.PayoutFailed) || len(atts) != 1 {
		t.Fatalf("expected FAILED after 1 attempt, got status=%s attempts=%d", po.Status, len(atts))
	}
	e.assertReconciled(t) // beneficiary_payable matches non-settled payout!

	// Advance past retry backoff -> worker attempt 2 hits Scenario 6 Ambiguous Timeout -> UNKNOWN!
	e.advance(5 * time.Second)
	sum2, err := e.esc.RunWorkerTick(ctx, "worker-1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if sum2.PayoutsClaimed != 1 {
		t.Fatalf("expected 1 retry payout claimed, got %+v", sum2)
	}
	po, _, _ = e.esc.GetPayoutDetail(ctx, merchantID, false, po.ID)
	if po.Status != string(escrow.PayoutUnknown) {
		t.Fatalf("expected UNKNOWN after ambiguous timeout, got %s", po.Status)
	}
	e.assertReconciled(t)

	// Next recovery/retry checks LookupPayoutStatus BEFORE retrying CreatePayout -> discovers SUCCEEDED!
	e.advance(5 * time.Second)
	po, err = e.esc.RetryPayout(ctx, merchantID, false, po.ID)
	if err != nil {
		t.Fatalf("RetryPayout lookup recovery: %v", err)
	}
	if po.Status != string(escrow.PayoutSucceeded) || po.SettlementTxID == nil {
		t.Fatalf("expected LookupPayoutStatus to settle SUCCEEDED without duplicate payout, got %+v", po)
	}

	// Test Payout Reversal Webhook compensating ledger entry!
	if err := e.esc.HandleProviderWebhook(ctx, provider.WebhookEvent{
		Provider:          "sandbox_a",
		EventID:           "evt_rev_" + uuid.NewString(),
		ObjectType:        "payout",
		ProviderReference: po.ProviderPayoutRef,
		Status:            "REVERSED",
		FailureCode:       "account_closed",
		FailureReason:     "beneficiary account closed",
	}); err != nil {
		t.Fatalf("HandleProviderWebhook reversed: %v", err)
	}
	poAfterRev, _, _ := e.esc.GetPayoutDetail(ctx, merchantID, false, po.ID)
	if poAfterRev.Status != string(escrow.PayoutReversed) || poAfterRev.ReversalTxID == nil {
		t.Fatalf("expected REVERSED with reversal_tx_id, got %+v", poAfterRev)
	}
	e.assertReconciled(t)

	// Test Payment Link inheritance + Payment Allocations endpoint + Fixed/Platform fee scenario (Scenario 4).
	link, _, err := e.chk.CreatePaymentLink(ctx, merchantID, "s4-link", checkout.CreatePaymentLinkInput{
		Amount:         100_000,
		Currency:       "INR",
		Title:          "Fixed+Fee Split Link",
		AllowedMethods: []string{checkout.MethodPaynestWallet},
		Reusable:       false,
	})
	if err != nil {
		t.Fatal(err)
	}
	fixedCfg, err := e.esc.CreateSplitConfiguration(ctx, merchantID, escrow.UpsertSplitConfigInput{
		Name:            "Scenario 4 Mixed Fixed + Fee",
		Currency:        "INR",
		PlatformFeeBps:  250,
		PlatformFeeMode: escrow.PlatformFeeDeductBeforeSplit,
		RemainderPolicy: escrow.RemainderMerchant,
		Rules: []escrow.SplitRuleInput{
			{BeneficiaryID: benA.ID, AllocationType: "fixed", FixedAmountMinor: 40_000, Priority: 1},
			{BeneficiaryID: benM.ID, AllocationType: "remainder", Priority: 2},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.esc.AttachSplitToPaymentLink(ctx, merchantID, link.ID, fixedCfg.ID); err != nil {
		t.Fatal(err)
	}
	esc4, _, err := e.esc.CreateEscrow(ctx, merchantID, "s4-esc", escrow.CreateEscrowInput{
		ExpectedAmount:   100_000,
		Currency:         "INR",
		MerchantWalletID: &mWallet.ID,
		CustomerID:       &customerID,
		PayerWalletID:    &cWallet.ID,
		PaymentLinkID:    &link.ID,
		AutoHold:         boolPtr(true),
	})
	if err != nil || esc4.SplitConfigID == nil || *esc4.SplitConfigID != fixedCfg.ID {
		t.Fatalf("escrow failed to inherit PaymentLink split config: %+v err=%v", esc4, err)
	}
	sess, _, err := e.chk.CreateCheckoutSession(ctx, &customerID, "s4-sess", checkout.CreateSessionInput{PaymentLinkPublicID: link.PublicID})
	if err != nil {
		t.Fatal(err)
	}
	pay4, _, err := e.chk.PaySession(ctx, &customerID, sess.Session.ID, "s4-sess-pay", checkout.PaySessionInput{
		PaymentMethod: checkout.MethodPaynestWallet,
		WalletID:      &cWallet.ID,
	})
	if err != nil || pay4.Status != string(checkout.StateSucceeded) {
		t.Fatalf("checkout PaySession on PaymentLink-linked escrow: %+v err=%v", pay4, err)
	}
	// Reload escrow -> OnEscrowPaymentSettled MUST have transitioned it to HELD automatically!
	det4, err := e.esc.GetEscrowDetail(ctx, merchantID, false, esc4.ID)
	if err != nil || det4.Escrow.Status != string(escrow.StateHeld) {
		t.Fatalf("expected Hosted Checkout to atomically fund & hold linked escrow: %+v err=%v", det4, err)
	}
	rel4, err := e.esc.ReleaseFunds(ctx, merchantID, false, esc4.ID, "s4-rel", escrow.ReleaseInput{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	if rel4.Release.PlatformFeeAmount != 2500 || rel4.Release.DistributableAmount != 97500 {
		t.Fatalf("unexpected fee/distributable: %+v", rel4.Release)
	}
	allocs4, err := e.esc.GetPaymentAllocations(ctx, merchantID, false, pay4.ID)
	if err != nil || len(allocs4) != 3 { // benA 40000 + benM 57500 + platform_fee 2500
		t.Fatalf("GetPaymentAllocations = (%d, %v)", len(allocs4), err)
	}
	e.assertReconciled(t)
}

func TestScenario7And8And9_WebhooksConcurrencyDisputesRefundsAndFailureInjection(t *testing.T) {
	e := newEscrowEnv(t, time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
	ctx := t.Context()

	merchantID := uuid.New()
	customerID := uuid.New()
	otherMerchantID := uuid.New()
	adminID := uuid.New()
	mWallet := e.mustWallet(t, merchantID, "INR", 0)
	cWallet := e.mustWallet(t, customerID, "INR", 2_000_000)

	// Scenario 7: Provider payment + duplicate webhooks deliver once and verify delayed capture!
	escDelay, _, err := e.esc.CreateEscrow(ctx, merchantID, "s7-auth", escrow.CreateEscrowInput{
		ExpectedAmount:   500_000,
		Currency:         "INR",
		MerchantWalletID: &mWallet.ID,
		CustomerID:       &customerID,
		FundingMode:      string(escrow.FundingProviderAuthHold),
		AutoHold:         boolPtr(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	escDelay, _, _, err = e.esc.InitiateEscrowPayment(ctx, customerID, false, escDelay.ID, "s7-auth-pay", escrow.InitiateEscrowPaymentInput{
		PaymentMethod: "card",
	})
	if err != nil || escDelay.AuthStatus != "AUTHORIZED" || escDelay.Status != string(escrow.StateAwaitingPayment) {
		t.Fatalf("expected AUTHORIZED awaiting capture (not settled funds!), got %+v err=%v", escDelay, err)
	}
	// Partial/Full capture settles provider_clearing -> escrow_holds.
	escDelay, err = e.esc.CaptureProviderAuthorization(ctx, merchantID, false, escDelay.ID, "s7-cap", 500_000)
	if err != nil || escDelay.Status != string(escrow.StateHeld) || escDelay.HeldAmount != 500_000 {
		t.Fatalf("CaptureProviderAuthorization = (%+v, %v)", escDelay, err)
	}
	e.assertReconciled(t)

	// Test Pending provider webhook funding + duplicate webhook idempotency.
	escWh, _, err := e.esc.CreateEscrow(ctx, merchantID, "s7-wh-esc", escrow.CreateEscrowInput{
		ExpectedAmount: 300_000, Currency: "INR", MerchantWalletID: &mWallet.ID, CustomerID: &customerID,
		FundingMode: string(escrow.FundingInternalLedgerHold), AutoHold: boolPtr(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	escWh, payWh, _, err := e.esc.InitiateEscrowPayment(ctx, customerID, false, escWh.ID, "s7-wh-pay", escrow.InitiateEscrowPaymentInput{
		PaymentMethod: "upi",
		Scenario:      sandbox.ScenarioPending,
	})
	if err != nil || payWh.Status != string(checkout.StatePending) {
		t.Fatalf("expected PENDING payment, got %+v err=%v", payWh, err)
	}
	// Deliver same succeeded payment webhook TWICE!
	whEvt := provider.WebhookEvent{
		Provider: payWh.Provider, EventID: "evt_wh_pay_1", ObjectType: "payment",
		ProviderReference: payWh.ProviderReference, Status: provider.StatusSucceeded, Amount: 300_000, Currency: "INR",
	}
	if err := e.chk.HandleProviderEvent(ctx, whEvt); err != nil {
		t.Fatalf("first webhook failed: %v", err)
	}
	if err := e.chk.HandleProviderEvent(ctx, whEvt); err != nil {
		t.Fatalf("duplicate webhook errored: %v", err)
	}
	detWh, _ := e.esc.GetEscrowDetail(ctx, merchantID, false, escWh.ID)
	if detWh.Escrow.FundedAmount != 300_000 || detWh.Escrow.HeldAmount != 300_000 || detWh.Escrow.Status != string(escrow.StateHeld) {
		t.Fatalf("duplicate webhook mutated funded/held totals: %+v", detWh.Escrow)
	}

	// Scenario 8: Concurrent Release Race Condition (2 goroutines releasing 700,000 each from 1,000,000!).
	escRace, _, _ := e.esc.CreateEscrow(ctx, merchantID, "s8-create", escrow.CreateEscrowInput{
		ExpectedAmount: 1_000_000, Currency: "INR", MerchantWalletID: &mWallet.ID,
		CustomerID: &customerID, PayerWalletID: &cWallet.ID, AutoHold: boolPtr(true),
	})
	escRace, _, _, err = e.esc.InitiateEscrowPayment(ctx, customerID, false, escRace.ID, "s8-pay", escrow.InitiateEscrowPaymentInput{
		PaymentMethod: checkout.MethodPaynestWallet, CustomerID: &customerID, PayerWalletID: &cWallet.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	start := make(chan struct{})
	relErrs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			_, relErrs[idx] = e.esc.ReleaseFunds(ctx, merchantID, false, escRace.ID, fmtKey("s8-race", idx), escrow.ReleaseInput{Amount: 700_000})
		}(i)
	}
	close(start)
	wg.Wait()

	var okCount, errCount int
	for _, rErr := range relErrs {
		if rErr == nil {
			okCount++
		} else {
			errCount++
		}
	}
	if okCount != 1 || errCount != 1 {
		t.Fatalf("concurrent release race: ok=%d err=%d (%v)", okCount, errCount, relErrs)
	}

	// Scenario 9: Dispute restriction + RBAC enforcement + Resolution + Wallet Refund on remaining 300,000!
	escRace, err = e.esc.OpenDispute(ctx, customerID, false, escRace.ID, "quality mismatch")
	if err != nil || escRace.Status != string(escrow.StateDisputed) {
		t.Fatalf("OpenDispute = (%+v, %v)", escRace, err)
	}
	if _, err := e.esc.ReleaseFunds(ctx, merchantID, false, escRace.ID, "s9-rel-blocked", escrow.ReleaseInput{Amount: 100_000}); !errors.Is(err, escrow.ErrEscrowDisputed) {
		t.Fatalf("expected ErrEscrowDisputed on release during dispute, got %v", err)
	}
	if _, err := e.esc.ResolveDispute(ctx, merchantID, false, escRace.ID, "s9-res-unauth", escrow.ResolveDisputeInput{Resolution: "resume", Reason: "self resolve"}); !errors.Is(err, escrow.ErrUnauthorizedAction) {
		t.Fatalf("non-ops user resolved dispute: %v", err)
	}
	escRace, err = e.esc.ResolveDispute(ctx, adminID, true, escRace.ID, "s9-res-ops", escrow.ResolveDisputeInput{Resolution: "resume", Reason: "evidence approved"})
	if err != nil || escRace.Status != string(escrow.StatePartiallyReleased) {
		t.Fatalf("ResolveDispute resume = (%+v, %v)", escRace, err)
	}
	rfRes, err := e.esc.RefundFunds(ctx, merchantID, false, escRace.ID, "s9-refund", escrow.RefundInput{Full: true, Reason: "partial refund after dispute"})
	if err != nil || rfRes.Escrow.Status != string(escrow.StateRefunded) || rfRes.Refund.Amount != 300_000 {
		t.Fatalf("RefundFunds = (%+v, %v)", rfRes, err)
	}
	e.assertReconciled(t)

	// Failure injection: real expired payout lease recovery + expired escrow worker sweep + HTTP RBAC / Tenant Isolation!
	benLease, err := e.esc.CreateBeneficiary(ctx, merchantID, false, escrow.CreateBeneficiaryInput{
		DisplayName: "Lease Test Ben", BeneficiaryType: "partner", SettlementMode: "provider_payout",
		Currency: "INR", ProviderCode: "sandbox_a", ProviderBeneficiaryRef: "tok_lease_ben", KYCStatus: "verified",
	})
	if err != nil {
		t.Fatal(err)
	}
	cfgLease, err := e.esc.CreateSplitConfiguration(ctx, merchantID, escrow.UpsertSplitConfigInput{
		Name: "Lease Test Split", Currency: "INR",
		Rules: []escrow.SplitRuleInput{{BeneficiaryID: benLease.ID, AllocationType: "remainder", Priority: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	escLease, _, err := e.esc.CreateEscrow(ctx, merchantID, "s9-lease-esc", escrow.CreateEscrowInput{
		ExpectedAmount: 50_000, Currency: "INR", MerchantWalletID: &mWallet.ID,
		SplitConfigID: &cfgLease.ID, CustomerID: &customerID, PayerWalletID: &cWallet.ID, AutoHold: boolPtr(true),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := e.esc.InitiateEscrowPayment(ctx, customerID, false, escLease.ID, "s9-lease-pay", escrow.InitiateEscrowPaymentInput{
		PaymentMethod: checkout.MethodPaynestWallet, CustomerID: &customerID, PayerWalletID: &cWallet.ID,
	}); err != nil {
		t.Fatal(err)
	}
	relLease, err := e.esc.ReleaseFunds(ctx, merchantID, false, escLease.ID, "s9-lease-rel", escrow.ReleaseInput{Full: true})
	if err != nil || len(relLease.Payouts) != 1 {
		t.Fatalf("release lease escrow = (%+v, %v)", relLease, err)
	}
	// Simulate a crashed worker leaving PROCESSING + expired lease_expires_at on DB!
	if _, err := e.pool.Exec(ctx, `
		UPDATE payout_instructions
		SET status = 'PROCESSING', lease_owner = 'crashed-worker', lease_expires_at = $2, fencing_token = 42
		WHERE id = $1`, relLease.Payouts[0].ID, e.clock().Add(-5*time.Minute)); err != nil {
		t.Fatal(err)
	}

	// Create an unfunded escrow expiring in 1h, advance controllable test clock past expiry, then run WorkerTick!
	if _, _, err := e.esc.CreateEscrow(ctx, merchantID, "s9-exp-past", escrow.CreateEscrowInput{
		ExpectedAmount: 10_000, Currency: "INR", ExpiresAt: timePtr(e.clock().Add(time.Hour)),
	}); err != nil {
		t.Fatal(err)
	}
	e.advance(2 * time.Hour)
	ws, err := e.esc.RunWorkerTick(ctx, "recovery-worker", 20)
	if err != nil || ws.ExpiredEscrows < 1 || ws.LeasesRecovered < 1 {
		t.Fatalf("expected expired>=1 and lease_recovered>=1, got (%+v, %v)", ws, err)
	}
	e.assertReconciled(t)

	// HTTP Tenant Isolation (IDOR) & RBAC checks through full authn + HTTP handler.
	merchTok, _ := e.signer.Issue(merchantID, time.Now())
	otherTok, _ := e.signer.Issue(otherMerchantID, time.Now())
	opsTok, _ := e.signer.Issue(adminID, time.Now(), "reviewer")

	// Other merchant tries to read merchantID's escrow -> 404 Not Found.
	reqIDOR, _ := http.NewRequest("GET", "/v1/escrows/"+escWh.ID.String(), nil)
	reqIDOR.Header.Set("Authorization", "Bearer "+otherTok)
	rrIDOR := httptest.NewRecorder()
	e.mux.ServeHTTP(rrIDOR, reqIDOR)
	if rrIDOR.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant GET /v1/escrows/{id} = %d, want 404", rrIDOR.Code)
	}

	// Merchant tries to hit admin reconciliation -> 403 Forbidden.
	reqRBAC, _ := http.NewRequest("POST", "/v1/admin/escrow/reconcile", nil)
	reqRBAC.Header.Set("Authorization", "Bearer "+merchTok)
	rrRBAC := httptest.NewRecorder()
	e.mux.ServeHTTP(rrRBAC, reqRBAC)
	if rrRBAC.Code != http.StatusForbidden {
		t.Fatalf("merchant POST /v1/admin/escrow/reconcile = %d, want 403", rrRBAC.Code)
	}

	// Raw credential in POST /v1/beneficiaries -> 422 Unprocessable Entity.
	badBody, _ := json.Marshal(map[string]any{
		"display_name": "Bad Ben", "beneficiary_type": "partner", "settlement_mode": "provider_payout",
		"currency": "INR", "provider_code": "sandbox_a", "provider_beneficiary_ref": "ifsc=HDFC0001234",
	})
	reqCred, _ := http.NewRequest("POST", "/v1/beneficiaries", bytes.NewReader(badBody))
	reqCred.Header.Set("Authorization", "Bearer "+merchTok)
	rrCred := httptest.NewRecorder()
	e.mux.ServeHTTP(rrCred, reqCred)
	if rrCred.Code != http.StatusUnprocessableEntity {
		t.Fatalf("raw credential rejected code = %d, want 422", rrCred.Code)
	}

	// Ops reviewer runs POST /v1/admin/escrow/reconcile -> 200 OK.
	reqRec, _ := http.NewRequest("POST", "/v1/admin/escrow/reconcile", nil)
	reqRec.Header.Set("Authorization", "Bearer "+opsTok)
	rrRec := httptest.NewRecorder()
	e.mux.ServeHTTP(rrRec, reqRec)
	if rrRec.Code != http.StatusOK {
		t.Fatalf("ops POST /v1/admin/escrow/reconcile = %d body=%s", rrRec.Code, rrRec.Body.String())
	}
	var recOut wallet.Reconciliation
	_ = json.Unmarshal(rrRec.Body.Bytes(), &recOut)
	if len(recOut.Discrepancies) != 0 {
		t.Fatalf("reconcile discrepancies = %+v", recOut.Discrepancies)
	}

	// Also verify WALLET balance breakdown endpoint via HTTP!
	reqBal, _ := http.NewRequest("GET", "/v1/wallets/"+cWallet.ID.String()+"/escrow-balance", nil)
	custTok, _ := e.signer.Issue(customerID, time.Now())
	reqBal.Header.Set("Authorization", "Bearer "+custTok)
	rrBal := httptest.NewRecorder()
	e.mux.ServeHTTP(rrBal, reqBal)
	if rrBal.Code != http.StatusOK {
		t.Fatalf("GET escrow-balance = %d body=%s", rrBal.Code, rrBal.Body.String())
	}
}

func fmtKey(prefix string, i int) string {
	return prefix + "-" + string(rune('a'+i))
}

func timePtr(t time.Time) *time.Time { return &t }
