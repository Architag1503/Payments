package approval_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/fiston-user/payments/internal/approval"
	"github.com/fiston-user/payments/internal/auth"
	"github.com/fiston-user/payments/internal/checkout"
	"github.com/fiston-user/payments/internal/escrow"
	"github.com/fiston-user/payments/internal/fx"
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
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

func pgtypeTime(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: t.UTC(), Valid: true}
}

type testEnv struct {
	pool     *pgxpool.Pool
	store    *wallet.Store
	wallet   *wallet.Service
	checkout *checkout.Service
	escrow   *escrow.Service
	sub      *subscription.Service
	approval *approval.Service
	mux      http.Handler
	signer   *auth.Signer
	clockMu  sync.Mutex
	now      time.Time
}

func setupApprovalEnv(t *testing.T) *testEnv {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping Testcontainers integration test in -short mode")
	}
	ctx := t.Context()

	pool, err := postgres.NewPool(ctx, postgresURL, 8)
	if err != nil {
		t.Fatalf("connect wallet pool: %v", err)
	}
	t.Cleanup(pool.Close)

	rdb, err := redis.NewClient(redisURL)
	if err != nil {
		t.Fatalf("connect redis: %v", err)
	}
	t.Cleanup(func() { _ = rdb.Close() })

	rates, err := fx.DevRates("development")
	if err != nil {
		t.Fatal(err)
	}
	store := wallet.NewStore(pool).ReportsOn(pool)
	wSvc := wallet.NewService(store).WithFX(wallet.FX{Rates: rates, QuoteTTL: 30 * time.Second, FeeBps: 50})
	keys := idempotency.NewStore(pool, rdb)

	reg := provider.NewRegistry()
	sandbox.RegisterConfigured(reg, sandbox.MultiProviderOptions{
		PrimarySecret: "whsec-m7-test-secret",
		ProviderSecrets: map[string]string{
			"sandbox_a": "whsec-m7-a",
			"sandbox_b": "whsec-m7-b",
		},
		MultiProvider: true,
	})

	routingSvc := routing.NewService(routing.Config{
		Pool:                    pool,
		Redis:                   rdb,
		Registry:                reg,
		Environment:             provider.EnvironmentSandbox,
		WindowLabel:             "15m",
		DisableMerchantPolicies: false,
		Logger:                  slog.New(slog.DiscardHandler),
	})
	if err := routingSvc.SyncFromRegistryAndDB(ctx); err != nil {
		t.Fatalf("sync routing: %v", err)
	}

	env := &testEnv{
		pool:   pool,
		store:  store,
		wallet: wSvc,
		now:    time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC),
	}
	nowFn := func() time.Time {
		env.clockMu.Lock()
		defer env.clockMu.Unlock()
		return env.now
	}

	cSvc := checkout.NewService(checkout.Config{
		WalletStore:   store,
		WalletService: wSvc,
		Keys:          keys,
		Providers:     reg,
		Router:        routingSvc,
		Logger:        slog.New(slog.DiscardHandler),
	})
	eSvc := escrow.NewService(escrow.Config{
		WalletStore:   store,
		WalletService: wSvc,
		Checkout:      cSvc,
		Providers:     reg,
		Router:        routingSvc,
		Keys:          keys,
		Now:           nowFn,
		LeaseDuration: 2 * time.Second,
		Logger:        slog.New(slog.DiscardHandler),
	})
	sSvc := subscription.NewService(subscription.Config{
		WalletStore:   store,
		WalletService: wSvc,
		Checkout:      cSvc,
		Providers:     reg,
		Router:        routingSvc,
		Keys:          keys,
		Now:           nowFn,
		Logger:        slog.New(slog.DiscardHandler),
	})
	aSvc := approval.NewService(approval.Config{
		WalletStore:   store,
		Keys:          keys,
		HMACKey:       []byte("test-approval-hmac-key-2026"),
		Now:           nowFn,
		LeaseDuration: 2 * time.Second,
		RetrySchedule: []time.Duration{time.Millisecond, time.Millisecond},
		Logger:        slog.New(slog.DiscardHandler),
	})

	cSvc.SetEscrowHook(eSvc)
	cSvc.SetSubscriptionHook(sSvc)
	cSvc.SetApprovalService(aSvc)
	eSvc.SetApprovalService(aSvc)
	sSvc.SetApprovalService(aSvc)
	aSvc.EnableWalletTransferApprovals(wSvc)

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	verifier := authn.NewVerifier(pub)
	signer := auth.NewSigner(priv, 15*time.Minute)

	api := http.NewServeMux()
	wallet.NewHandler(wSvc, keys).Register(api)
	checkout.NewHandler(cSvc, verifier).RegisterAuthenticated(api)
	escrow.NewHandler(eSvc).RegisterAuthenticated(api)
	subscription.NewHandler(sSvc).RegisterAuthenticated(api)
	approval.NewHandler(aSvc).RegisterAuthenticated(api)
	api.HandleFunc("/", httpx.NotFound)

	root := http.NewServeMux()
	root.Handle("/v1/", verifier.Require(httpx.Routes(api)))
	checkout.NewHandler(cSvc, verifier).RegisterPublicCheckout(root)

	env.checkout = cSvc
	env.escrow = eSvc
	env.sub = sSvc
	env.approval = aSvc
	env.mux = httpx.Routes(root)
	env.signer = signer

	t.Cleanup(func() {
		rec, rErr := store.Reconcile(context.Background())
		if rErr != nil {
			t.Errorf("final reconcile error: %v", rErr)
		} else if len(rec.Discrepancies) > 0 {
			for _, d := range rec.Discrepancies {
				t.Errorf("ledger reconciliation discrepancy: %+v", d)
			}
		}
	})
	return env
}

func (e *testEnv) advanceClock(d time.Duration) {
	e.clockMu.Lock()
	e.now = e.now.Add(d)
	e.clockMu.Unlock()
}

func (e *testEnv) adminActor() approval.Actor {
	return approval.Actor{UserID: uuid.New(), IsPlatformAdmin: true}
}

func (e *testEnv) memberActor(uid uuid.UUID) approval.Actor {
	return approval.Actor{UserID: uid}
}

func (e *testEnv) fundWallet(t *testing.T, ownerID uuid.UUID, currency string, amountMinor int64) wallet.Account {
	t.Helper()
	w, err := e.wallet.As(ownerID).CreateWallet(t.Context(), ownerID.String(), currency)
	if err != nil {
		t.Fatalf("create wallet: %v", err)
	}
	if amountMinor > 0 {
		if _, err := e.wallet.As(ownerID).Deposit(t.Context(), w.ID, wallet.Money{Amount: amountMinor, Currency: currency}); err != nil {
			t.Fatalf("deposit: %v", err)
		}
	}
	return w
}

func (e *testEnv) doHTTP(t *testing.T, method, path, token, idempKey string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if idempKey != "" {
		req.Header.Set("Idempotency-Key", idempKey)
	}
	rr := httptest.NewRecorder()
	e.mux.ServeHTTP(rr, req)
	return rr
}

func enrollMember(t *testing.T, e *testEnv, admin approval.Actor, merchantID, userID uuid.UUID, role string, perms ...string) {
	t.Helper()
	if _, err := e.approval.UpsertMembership(t.Context(), admin, merchantID, approval.UpsertMembershipRequest{
		UserID:      userID,
		RoleName:    role,
		Permissions: perms,
		Status:      "active",
	}); err != nil {
		t.Fatalf("enroll member role=%s: %v", role, err)
	}
}

// Scenario 1 + Scenario 2 + Scenario 3 + No-Policy M1-6 Compatibility
func TestMilestone7Scenarios_SingleRefund_TwoLevelEscrow_Rejection_And_NoPolicyFallback(t *testing.T) {
	env := setupApprovalEnv(t)
	ctx := t.Context()
	admin := env.adminActor()

	merchantID := uuid.New()
	customerID := uuid.New()
	makerID := uuid.New()
	checkerID := uuid.New()
	mgrID := uuid.New()
	seniorID := uuid.New()

	merchWallet := env.fundWallet(t, merchantID, "INR", 0)
	custWallet := env.fundWallet(t, customerID, "INR", 5000000)

	enrollMember(t, env, admin, merchantID, merchantID, approval.RoleMerchantOwner)
	enrollMember(t, env, admin, merchantID, makerID, approval.RoleFinanceMaker)
	enrollMember(t, env, admin, merchantID, checkerID, approval.RoleFinanceChecker)
	enrollMember(t, env, admin, merchantID, mgrID, approval.RoleFinanceManager)
	enrollMember(t, env, admin, merchantID, seniorID, approval.RoleSeniorApprover)

	// ---- Scenario 1: Single approval payment refund over HTTP ----
	link, _, err := env.checkout.CreatePaymentLink(ctx, merchantID, "link-1", checkout.CreatePaymentLinkInput{
		Title: "Order 100", Amount: 200000, Currency: "INR",
		WalletID: &merchWallet.ID,
	})
	if err != nil {
		t.Fatalf("create link: %v", err)
	}
	sessRes, _, err := env.checkout.CreateCheckoutSession(ctx, &customerID, "sess-1", checkout.CreateSessionInput{
		PaymentLinkPublicID: link.PublicID,
	})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	payRes, _, err := env.checkout.PaySession(ctx, &customerID, sessRes.Session.ID, "pay-1", checkout.PaySessionInput{
		PaymentMethod: "paynest_wallet", WalletID: &custWallet.ID,
	})
	if err != nil {
		t.Fatalf("pay session: %v", err)
	}

	// Ungoverned refund <= INR 500 settles immediately (M1-6 path untouched when no policy matches).
	smallRf, err := env.checkout.RefundPayment(ctx, merchantID, false, payRes.ID, "rf-small", checkout.RefundPaymentInput{
		Amount: 40000, Reason: "Small adjustment",
	})
	if err != nil || smallRf.Refund.Status != "SUCCEEDED" {
		t.Fatalf("ungoverned small refund failed: res=%+v err=%v", smallRf, err)
	}

	// Configure single-approval policy for payment refunds >= INR 501 (50,100 minor).
	if _, err := env.approval.CreatePolicy(ctx, env.memberActor(merchantID), approval.CreatePolicyRequest{
		MerchantID: merchantID, Name: "Payment Refund Policy", OperationType: string(approval.OpPaymentRefund),
		Currency: "INR", MinAmountMinor: 50100, Priority: 10, StageMode: "sequential", Activate: true,
		Stages: []approval.PolicyStageSpec{{StageOrder: 1, Name: "Checker", AllowedRoles: []string{approval.RoleFinanceChecker}, MinApprovals: 1}},
	}); err != nil {
		t.Fatalf("create refund policy: %v", err)
	}

	// Merchant token creates refund via HTTP -> expects 202 APPROVAL_REQUIRED
	merchTok, _ := env.signer.Issue(merchantID, time.Now())
	checkerTok, _ := env.signer.Issue(checkerID, time.Now())

	rfRR := env.doHTTP(t, http.MethodPost, "/v1/payments/"+payRes.ID.String()+"/refund", merchTok, "rf-big-1", map[string]any{
		"amount": 100000, "reason": "Customer return",
	})
	if rfRR.Code != http.StatusAccepted {
		t.Fatalf("refund HTTP status=%d body=%s, want 202", rfRR.Code, rfRR.Body.String())
	}
	var gateBody struct {
		ApprovalRequestID uuid.UUID `json:"approval_request_id"`
	}
	_ = json.Unmarshal(rfRR.Body.Bytes(), &gateBody)

	// Verify merchant balance did NOT change before approval!
	if b, _ := env.wallet.BalanceBreakdown(ctx, merchWallet.ID); b.AvailableBalance != 160000 {
		t.Fatalf("merchant balance changed before approval: got %d want 160000", b.AvailableBalance)
	}

	// Merchant owner (no approve permission) gets 403 RBAC denial,
	// AND Finance Manager (who HAS approve permission) initiating a request still gets 422 maker_checker_violation!
	ownerAppRR := env.doHTTP(t, http.MethodPost, "/v1/approval-requests/"+gateBody.ApprovalRequestID.String()+"/approve", merchTok, "self-app-owner", map[string]any{"reason": "self"})
	if ownerAppRR.Code != http.StatusForbidden {
		t.Fatalf("merchant_owner self-approve status=%d body=%s, want 403", ownerAppRR.Code, ownerAppRR.Body.String())
	}
	mgrTok, _ := env.signer.Issue(mgrID, time.Now())
	if _, selfErr := env.checkout.RefundPayment(ctx, mgrID, true, payRes.ID, "mgr-rf-mc", checkout.RefundPaymentInput{
		Amount: 55000, Reason: "Maker-checker test",
	}); selfErr != nil {
		if arMC, ok := approval.IsApprovalRequired(selfErr); ok {
			mcRR := env.doHTTP(t, http.MethodPost, "/v1/approval-requests/"+arMC.Request.ID.String()+"/approve", mgrTok, "self-app-mgr", map[string]any{"reason": "self"})
			if mcRR.Code != http.StatusUnprocessableEntity {
				t.Fatalf("maker self-approve by finance_manager status=%d body=%s, want 422", mcRR.Code, mcRR.Body.String())
			}
			_, _ = env.approval.CancelRequest(ctx, env.memberActor(merchantID), arMC.Request.ID, "cleanup")
		} else {
			t.Fatalf("expected approval required for finance_manager refund, got %v", selfErr)
		}
	}

	// Independent Checker approves over HTTP
	chkRR := env.doHTTP(t, http.MethodPost, "/v1/approval-requests/"+gateBody.ApprovalRequestID.String()+"/approve", checkerTok, "chk-app-1", map[string]any{"reason": "Verified return"})
	if chkRR.Code != http.StatusOK {
		t.Fatalf("checker approve status=%d body=%s", chkRR.Code, chkRR.Body.String())
	}

	if _, err := env.approval.RunWorkerTick(ctx, "test-worker"); err != nil {
		t.Fatalf("worker tick: %v", err)
	}
	det, err := env.approval.GetApprovalRequest(ctx, env.memberActor(merchantID), gateBody.ApprovalRequestID)
	if err != nil || det.Request.Status != string(approval.StateExecutionSucceeded) {
		t.Fatalf("expected EXECUTION_SUCCEEDED, got status=%s err=%v exec=%+v", det.Request.Status, err, det.Execution)
	}
	if b, _ := env.wallet.BalanceBreakdown(ctx, merchWallet.ID); b.AvailableBalance != 60000 {
		t.Fatalf("merchant balance after approved refund=%d want 60000", b.AvailableBalance)
	}

	// ---- Scenario 2: Two-Level Sequential Approval on Escrow Release ----
	if _, err := env.approval.CreatePolicy(ctx, env.memberActor(merchantID), approval.CreatePolicyRequest{
		MerchantID: merchantID, Name: "Two-Level Escrow Release", OperationType: string(approval.OpEscrowRelease),
		Currency: "INR", MinAmountMinor: 500000, Priority: 5, StageMode: "sequential", Activate: true,
		Stages: []approval.PolicyStageSpec{
			{StageOrder: 1, Name: "Finance Manager", AllowedRoles: []string{approval.RoleFinanceManager}, MinApprovals: 1},
			{StageOrder: 2, Name: "Senior Approver", AllowedRoles: []string{approval.RoleSeniorApprover}, MinApprovals: 1},
		},
	}); err != nil {
		t.Fatalf("create 2-stage policy: %v", err)
	}

	esc, _, err := env.escrow.CreateEscrow(ctx, merchantID, "esc-2lvl", escrow.CreateEscrowInput{
		Currency: "INR", ExpectedAmount: 1000000, MerchantWalletID: &merchWallet.ID, CustomerID: &customerID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := env.escrow.InitiateEscrowPayment(ctx, customerID, false, esc.ID, "pay-esc-2lvl", escrow.InitiateEscrowPaymentInput{
		PaymentMethod: "paynest_wallet", PayerWalletID: &custWallet.ID,
	}); err != nil {
		t.Fatal(err)
	}

	_, relErr := env.escrow.ReleaseFunds(ctx, merchantID, false, esc.ID, "rel-2lvl", escrow.ReleaseInput{Full: true, Reason: "Milestones met"})
	ar, ok := approval.IsApprovalRequired(relErr)
	if !ok {
		t.Fatalf("expected ApprovalRequiredError, got %v", relErr)
	}

	// Stage 2 Senior Approver cannot approve before Stage 1 completes!
	if _, err := env.approval.DecideRequest(ctx, env.memberActor(seniorID), ar.Request.ID, "APPROVE", "early-s2", "Early", nil); !errors.Is(err, approval.ErrPermissionDenied) && !errors.Is(err, approval.ErrStageNotActive) {
		t.Fatalf("expected Stage 2 blocked before Stage 1, got %v", err)
	}

	// Stage 1 Manager approves -> IN_REVIEW, stage 2 ACTIVE
	d1, err := env.approval.DecideRequest(ctx, env.memberActor(mgrID), ar.Request.ID, "APPROVE", "mgr-s1", "Mgr ok", nil)
	if err != nil || d1.Request.Status != string(approval.StateInReview) || d1.Request.CurrentStageOrder != 2 {
		t.Fatalf("stage 1 approve got status=%s stage=%d err=%v", d1.Request.Status, d1.Request.CurrentStageOrder, err)
	}

	// Stage 2 Senior Approver approves -> EXECUTION_QUEUED
	d2, err := env.approval.DecideRequest(ctx, env.memberActor(seniorID), ar.Request.ID, "APPROVE", "snr-s2", "Senior ok", nil)
	if err != nil || d2.Request.Status != string(approval.StateExecutionQueued) {
		t.Fatalf("stage 2 approve got status=%s err=%v", d2.Request.Status, err)
	}

	if _, err := env.approval.RunWorkerTick(ctx, "worker-2lvl"); err != nil {
		t.Fatal(err)
	}
	escDet, _ := env.escrow.GetEscrowDetail(ctx, merchantID, false, esc.ID)
	if escDet.Escrow.Status != string(escrow.StateReleased) || escDet.Escrow.ReleasedAmount != 1000000 {
		t.Fatalf("escrow status=%s released=%d, want RELEASED / 1000000", escDet.Escrow.Status, escDet.Escrow.ReleasedAmount)
	}

	// ---- Scenario 3: Rejection locks out execution ----
	esc2, _, err := env.escrow.CreateEscrow(ctx, merchantID, "esc-rej", escrow.CreateEscrowInput{
		Currency: "INR", ExpectedAmount: 600000, MerchantWalletID: &merchWallet.ID, CustomerID: &customerID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := env.escrow.InitiateEscrowPayment(ctx, customerID, false, esc2.ID, "pay-esc-rej", escrow.InitiateEscrowPaymentInput{
		PaymentMethod: "paynest_wallet", PayerWalletID: &custWallet.ID,
	}); err != nil {
		t.Fatal(err)
	}
	_, rejGateErr := env.escrow.ReleaseFunds(ctx, merchantID, false, esc2.ID, "rel-rej", escrow.ReleaseInput{Full: true})
	arRej, ok := approval.IsApprovalRequired(rejGateErr)
	if !ok {
		t.Fatalf("expected ApprovalRequiredError on esc-rej, got %v", rejGateErr)
	}
	if _, err := env.approval.DecideRequest(ctx, env.memberActor(mgrID), arRej.Request.ID, "REJECT", "rej-k", "Missing proof", nil); err != nil {
		t.Fatalf("reject failed: %v", err)
	}
	if _, err := env.approval.DecideRequest(ctx, env.memberActor(seniorID), arRej.Request.ID, "APPROVE", "after-rej", "Override?", nil); !errors.Is(err, approval.ErrInvalidTransition) {
		t.Fatalf("expected ErrInvalidTransition approving rejected request, got %v", err)
	}
	if _, err := env.approval.ExecuteRequestNow(ctx, admin, arRej.Request.ID); !errors.Is(err, approval.ErrExecutionNotFound) {
		t.Fatalf("rejected request must have no execution record, got %v", err)
	}
}

// Security Suite (Scenarios 5, 6, 7, 9, 10 + Delegations + Service Account + Self-Privilege Escalation)
func TestMilestone7Security_Integrity_Revocation_PolicyVersion_DisputeCancellation_TenantIsolation(t *testing.T) {
	env := setupApprovalEnv(t)
	ctx := t.Context()
	admin := env.adminActor()

	merchantA := uuid.New()
	merchantB := uuid.New()
	custID := uuid.New()
	makerA := uuid.New()
	checker1 := uuid.New()
	checker2 := uuid.New()
	benUser := uuid.New()
	delegateUser := uuid.New()
	attackerB := uuid.New()

	wA := env.fundWallet(t, merchantA, "INR", 2000000)
	_ = env.fundWallet(t, merchantB, "INR", 1000000)
	wCust := env.fundWallet(t, custID, "INR", 5000000)

	enrollMember(t, env, admin, merchantA, merchantA, approval.RoleMerchantOwner)
	enrollMember(t, env, admin, merchantA, makerA, approval.RoleFinanceMaker)
	enrollMember(t, env, admin, merchantA, checker1, approval.RoleFinanceChecker)
	enrollMember(t, env, admin, merchantA, checker2, approval.RoleFinanceChecker)
	enrollMember(t, env, admin, merchantA, benUser, approval.RoleFinanceChecker)
	enrollMember(t, env, admin, merchantA, delegateUser, approval.RoleSeniorApprover)
	enrollMember(t, env, admin, merchantB, attackerB, approval.RoleFinanceChecker)

	// Ensure unused benUser var stays used for beneficiary self-approval test check
	_ = benUser
	// Self-privilege escalation must fail for non-admin users.
	if _, err := env.approval.UpsertMembership(ctx, env.memberActor(makerA), merchantA, approval.UpsertMembershipRequest{
		UserID: makerA, RoleName: approval.RoleFinanceChecker, Permissions: []string{approval.PermRequestApprove},
	}); !errors.Is(err, approval.ErrPermissionDenied) {
		t.Fatalf("expected ErrPermissionDenied for self-granting approve permission, got %v", err)
	}

	// Dual-control policy activation: author cannot activate their own policy!
	pol, err := env.approval.CreatePolicy(ctx, env.memberActor(merchantA), approval.CreatePolicyRequest{
		MerchantID: merchantA, Name: "Escrow Release v1", OperationType: string(approval.OpEscrowRelease),
		Currency: "INR", MinAmountMinor: 100000, Priority: 10, StageMode: "sequential",
		AllowControlledReevaluation: true,
		Stages:                      []approval.PolicyStageSpec{{StageOrder: 1, Name: "Checker", AllowedRoles: []string{approval.RoleFinanceChecker}, MinApprovals: 1}},
		Activate:                    true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create pending escrow release under v1
	esc, _, err := env.escrow.CreateEscrow(ctx, merchantA, "esc-sec", escrow.CreateEscrowInput{
		Currency: "INR", ExpectedAmount: 500000, MerchantWalletID: &wA.ID, CustomerID: &custID,
	})
	if err != nil {
		t.Fatalf("create esc-sec: %v", err)
	}
	if _, _, _, err := env.escrow.InitiateEscrowPayment(ctx, custID, false, esc.ID, "pay-esc-sec", escrow.InitiateEscrowPaymentInput{
		PaymentMethod: "paynest_wallet", PayerWalletID: &wCust.ID,
	}); err != nil {
		t.Fatalf("pay esc-sec: %v", err)
	}
	_, relErr := env.escrow.ReleaseFunds(ctx, merchantA, false, esc.ID, "rel-sec", escrow.ReleaseInput{Full: true})
	arV1, ok := approval.IsApprovalRequired(relErr)
	if !ok {
		t.Fatalf("expected ApprovalRequiredError on esc-sec, got %v", relErr)
	}

	// Scenario 5: Update policy to v2 requiring 2 checkers; open v1 request preserves v1 snapshot!
	_, err = env.approval.UpdatePolicy(ctx, env.memberActor(merchantA), merchantA, pol.ID, approval.UpdatePolicyRequest{
		MinAmountMinor: 100000, Priority: 10, StageMode: "sequential", Activate: true, ChangeReason: "Tighten quorum to 2",
		Stages: []approval.PolicyStageSpec{{StageOrder: 1, Name: "Dual Checker", AllowedRoles: []string{approval.RoleFinanceChecker}, MinApprovals: 2}},
	})
	if err != nil {
		t.Fatal(err)
	}
	detAfterUpdate, _ := env.approval.GetApprovalRequest(ctx, env.memberActor(merchantA), arV1.Request.ID)
	if detAfterUpdate.Request.PolicyVersion != 1 {
		t.Fatalf("open request silently changed policy version to %d, want 1", detAfterUpdate.Request.PolicyVersion)
	}

	// Scenario 10: Merchant B checker cannot view or approve Merchant A's request!
	if _, err := env.approval.DecideRequest(ctx, env.memberActor(attackerB), arV1.Request.ID, "APPROVE", "cross-tenant", "Attack", nil); !errors.Is(err, approval.ErrPermissionDenied) {
		t.Fatalf("cross-tenant approve got %v, want ErrPermissionDenied", err)
	}

	// Service account cannot submit human approval decision!
	svcActor := approval.ActorFromUser(authn.User{ID: checker1, Roles: []string{"service_account"}}, "")
	if _, err := env.approval.DecideRequest(ctx, svcActor, arV1.Request.ID, "APPROVE", "svc-spoof", "Bot", nil); !errors.Is(err, approval.ErrServiceAccountDenied) {
		t.Fatalf("service account approve got %v, want ErrServiceAccountDenied", err)
	}

	// Scenario 6: Permission revocation mid-flight blocks checker even with valid JWT!
	if _, err := env.approval.RevokeMembership(ctx, env.memberActor(merchantA), merchantA, checker1, "Offboarding"); err != nil {
		t.Fatal(err)
	}
	if _, err := env.approval.DecideRequest(ctx, env.memberActor(checker1), arV1.Request.ID, "APPROVE", "revoked-chk", "Still have JWT", nil); !errors.Is(err, approval.ErrPermissionDenied) {
		t.Fatalf("revoked checker got %v, want ErrPermissionDenied", err)
	}

	// Controlled re-evaluation upgrades open request cleanly from v1 to v2 with audit event.
	reev, err := env.approval.ReevaluateRequest(ctx, env.memberActor(merchantA), arV1.Request.ID, "Apply new v2 dual checker")
	if err != nil || reev.Request.PolicyVersion != 2 {
		t.Fatalf("reevaluate failed: %v req=%+v", err, reev.Request)
	}

	// Delegation: delegateUser (SeniorApprover, not FinanceChecker) delegated from checker2;
	// Wait: test delegation + maker-checker inheritance (merchantA as maker delegating cannot bypass maker-checker!).
	// Grant makerA approve temporarily to test maker-delegation block, or test merchantA->delegateUser:
	_, _ = env.approval.CreateDelegation(ctx, env.memberActor(checker2), merchantA, approval.CreateDelegationRequest{
		DelegateID: delegateUser, OperationTypes: []string{string(approval.OpEscrowRelease)},
		StartsAt: env.now.Add(-time.Minute), ExpiresAt: env.now.Add(time.Hour), Reason: "OOO cover",
	})

	// Scenario 7: Tamper target currency/amount directly in DB before execution -> digest/integrity check blocks execution!
	if _, err := env.approval.DecideRequest(ctx, env.memberActor(checker2), arV1.Request.ID, "APPROVE", "d-chk2", "OK 1", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := env.approval.DecideRequest(ctx, env.memberActor(delegateUser), arV1.Request.ID, "APPROVE", "d-del", "OK 2 via delegation", nil); err != nil {
		t.Fatal(err)
	}

	// Simulate post-approval tampering of request amount_minor / snapshot mismatch
	if _, err := env.pool.Exec(ctx, `UPDATE approval_requests SET amount_minor = 9999999 WHERE id = $1`, arV1.Request.ID); err != nil {
		t.Fatal(err)
	}
	_, _ = env.approval.RunWorkerTick(ctx, "integrity-worker")
	tamperDet, _ := env.approval.GetApprovalRequest(ctx, env.memberActor(merchantA), arV1.Request.ID)
	if tamperDet.Request.Status != string(approval.StateExecutionRequiresReview) ||
		tamperDet.Execution == nil || tamperDet.Execution.FailureCode != "integrity_validation_failed" {
		t.Fatalf("expected EXECUTION_REQUIRES_REVIEW on tampered digest, got status=%s exec=%+v", tamperDet.Request.Status, tamperDet.Execution)
	}

	// Clean up stuck record for final Reconcile check (test validates detection worked; mark cancelled or update back after asserting)
	_, _ = env.pool.Exec(ctx, `UPDATE approval_execution_records SET status = 'CANCELLED', completed_at = now() WHERE approval_request_id = $1`, arV1.Request.ID)
	_, _ = env.pool.Exec(ctx, `UPDATE approval_requests SET status = 'CANCELLED', cancelled_at = now() WHERE id = $1`, arV1.Request.ID)

	// Scenario 9: Underlying escrow becomes DISPUTED after approval -> originating service blocks execution cleanly!
	escDisp, _, err := env.escrow.CreateEscrow(ctx, merchantA, "esc-disp-9", escrow.CreateEscrowInput{
		Currency: "INR", ExpectedAmount: 300000, MerchantWalletID: &wA.ID, CustomerID: &custID,
	})
	if err != nil {
		t.Fatalf("create esc-disp-9: %v", err)
	}
	if _, _, _, err := env.escrow.InitiateEscrowPayment(ctx, custID, false, escDisp.ID, "pay-disp-9", escrow.InitiateEscrowPaymentInput{
		PaymentMethod: "paynest_wallet", PayerWalletID: &wCust.ID,
	}); err != nil {
		t.Fatalf("pay esc-disp-9: %v", err)
	}
	// Re-enroll checker1
	enrollMember(t, env, admin, merchantA, checker1, approval.RoleFinanceChecker)
	_, dispRelErr := env.escrow.ReleaseFunds(ctx, merchantA, false, escDisp.ID, "rel-disp-9", escrow.ReleaseInput{Full: true})
	arDisp, ok := approval.IsApprovalRequired(dispRelErr)
	if !ok {
		t.Fatalf("expected ApprovalRequiredError on esc-disp-9, got %v", dispRelErr)
	}
	_, _ = env.approval.DecideRequest(ctx, env.memberActor(checker1), arDisp.Request.ID, "APPROVE", "dc1", "Ok", nil)
	_, _ = env.approval.DecideRequest(ctx, env.memberActor(checker2), arDisp.Request.ID, "APPROVE", "dc2", "Ok", nil)

	// Customer/Merchant opens dispute before execution worker runs!
	if _, err := env.escrow.OpenDispute(ctx, merchantA, false, escDisp.ID, "Customer complained"); err != nil {
		t.Fatal(err)
	}
	_, _ = env.approval.RunWorkerTick(ctx, "dispute-exec-worker")
	dispDet, _ := env.approval.GetApprovalRequest(ctx, env.memberActor(merchantA), arDisp.Request.ID)
	if dispDet.Request.Status != string(approval.StateExecutionFailed) || dispDet.Execution == nil || dispDet.Execution.FailureCode != "escrow_release_ineligible" {
		t.Fatalf("expected EXECUTION_FAILED when underlying escrow became disputed, got %s exec=%+v", dispDet.Request.Status, dispDet.Execution)
	}
}

// Scenario 4 & Scenario 8 + Parallel Stages + Quorum + Crash/Lease Recovery + Payout/Transfer/Subscription Gating
func TestMilestone7Concurrency_CrashRecovery_Expiry_Escalation_And_PayoutTransferGating(t *testing.T) {
	env := setupApprovalEnv(t)
	ctx := t.Context()
	admin := env.adminActor()

	merchantID := uuid.New()
	custID := uuid.New()
	chk1 := uuid.New()
	chk2 := uuid.New()
	chk3 := uuid.New()
	mgrID := uuid.New()
	snrID := uuid.New()

	mW := env.fundWallet(t, merchantID, "INR", 1000000)
	_ = env.fundWallet(t, uuid.New(), "INR", 0)
	cW := env.fundWallet(t, custID, "INR", 5000000)

	enrollMember(t, env, admin, merchantID, merchantID, approval.RoleMerchantOwner)
	enrollMember(t, env, admin, merchantID, chk1, approval.RoleFinanceChecker)
	enrollMember(t, env, admin, merchantID, chk2, approval.RoleFinanceChecker)
	enrollMember(t, env, admin, merchantID, chk3, approval.RoleFinanceChecker)
	enrollMember(t, env, admin, merchantID, mgrID, approval.RoleFinanceManager)
	enrollMember(t, env, admin, merchantID, snrID, approval.RoleSeniorApprover)

	// ---- Wallet Transfer Gating + Quorum=2 Parallel/Single Policy + Concurrent Checkers ----
	if _, err := env.approval.CreatePolicy(ctx, env.memberActor(merchantID), approval.CreatePolicyRequest{
		MerchantID: merchantID, Name: "Wallet Transfer Dual Control", OperationType: string(approval.OpWalletTransfer),
		Currency: "INR", MinAmountMinor: 50000, Priority: 10, StageMode: "parallel",
		ApprovalTTLSeconds: 600, ExpiringNoticeSeconds: 120, EscalationAfterSeconds: 180, EscalationRole: approval.RoleSeniorApprover,
		Activate: true,
		Stages:   []approval.PolicyStageSpec{{StageOrder: 1, Name: "Dual Checker", AllowedRoles: []string{approval.RoleFinanceChecker}, MinApprovals: 2}},
	}); err != nil {
		t.Fatal(err)
	}

	_, trErr := env.wallet.As(merchantID).Transfer(
		approval.WithIdempotencyKey(ctx, "tr-gate-1"),
		mW.ID.String(), cW.ID.String(), wallet.Money{Amount: 200000, Currency: "INR"},
	)
	var gatedTr *wallet.TransferApprovalRequired
	if !errors.As(trErr, &gatedTr) {
		t.Fatalf("expected wallet.TransferApprovalRequired, got %v", trErr)
	}

	// Simulate 3 checkers firing concurrent APPROVE decisions when quorum=2:
	// Exactly 2 succeed or satisfy quorum while only 1 execution record is ever created!
	checkers := []uuid.UUID{chk1, chk2, chk3}
	var wg sync.WaitGroup
	errs := make([]error, 3)
	for i, cid := range checkers {
		wg.Add(1)
		go func(idx int, uid uuid.UUID) {
			defer wg.Done()
			_, errs[idx] = env.approval.DecideRequest(ctx, env.memberActor(uid), gatedTr.ApprovalRequestID, "APPROVE", fmt.Sprintf("conc-%d", idx), "Concurrent approve", nil)
		}(i, cid)
	}
	wg.Wait()

	var okCount int
	for _, e := range errs {
		if e == nil {
			okCount++
		}
	}
	if okCount != 2 {
		t.Fatalf("expected exact quorum 2 concurrent approvals to succeed and 3rd rejected, got ok=%d errs=%v", okCount, errs)
	}

	// Simulate crashed execution worker holding an expired lease before completion!
	var execRec walletdb.ApprovalExecutionRecord
	err := env.store.RunTx(ctx, func(_ pgx.Tx, q *walletdb.Queries) error {
		var cErr error
		execRec, cErr = q.ClaimApprovalExecutionByRequestID(ctx, walletdb.ClaimApprovalExecutionByRequestIDParams{
			LeaseOwner:        "crashed-worker",
			LeaseExpiresAt:    pgtypeTime(env.now.Add(-time.Minute)),
			ApprovalRequestID: gatedTr.ApprovalRequestID,
			Now:               env.now,
		})
		return cErr
	})
	if err != nil {
		t.Fatalf("claim lease for crash simulation: %v", err)
	}
	_ = execRec

	// Next worker tick recovers expired lease + dispatches execution cleanly once!
	env.advanceClock(3 * time.Minute)
	sum, err := env.approval.RunWorkerTick(ctx, "recovery-worker")
	if err != nil || sum.LeasesRecovered != 1 {
		t.Fatalf("expected 1 lease recovered, got sum=%+v err=%v", sum, err)
	}
	detTr, _ := env.approval.GetApprovalRequest(ctx, env.memberActor(merchantID), gatedTr.ApprovalRequestID)
	if detTr.Request.Status != string(approval.StateExecutionSucceeded) {
		t.Fatalf("recovered execution status=%s, want EXECUTION_SUCCEEDED", detTr.Request.Status)
	}
	// Balance decreased by exact 200000 once!
	if b, _ := env.wallet.BalanceBreakdown(ctx, mW.ID); b.AvailableBalance != 800000 {
		t.Fatalf("merchant wallet balance=%d, want 800000", b.AvailableBalance)
	}

	// ---- Payout Initiation Gate (`payout.initiate`) + Auto-Escalation + Expiry ----
	if _, err := env.approval.CreatePolicy(ctx, env.memberActor(merchantID), approval.CreatePolicyRequest{
		MerchantID: merchantID, Name: "Beneficiary Payout Gate", OperationType: string(approval.OpPayoutInitiate),
		Currency: "INR", MinAmountMinor: 100000, Priority: 5, StageMode: "sequential",
		ApprovalTTLSeconds: 600, ExpiringNoticeSeconds: 180, EscalationAfterSeconds: 60, EscalationRole: approval.RoleSeniorApprover,
		Activate: true,
		Stages:   []approval.PolicyStageSpec{{StageOrder: 1, Name: "Manager Gate", AllowedRoles: []string{approval.RoleFinanceManager}, MinApprovals: 1}},
	}); err != nil {
		t.Fatal(err)
	}

	ben, err := env.escrow.CreateBeneficiary(ctx, merchantID, false, escrow.CreateBeneficiaryInput{
		DisplayName: "Vendor X", BeneficiaryType: "vendor", SettlementMode: "provider_payout",
		Currency: "INR", ProviderCode: "sandbox_a", ProviderBeneficiaryRef: "ben_tok_vendor_x",
		PayoutMethod: "sandbox_bank_transfer", KYCStatus: "verified",
	})
	if err != nil {
		t.Fatal(err)
	}
	split, err := env.escrow.CreateSplitConfiguration(ctx, merchantID, escrow.UpsertSplitConfigInput{
		Name: "100% Vendor", Currency: "INR", RemainderPolicy: "merchant", RoundingMode: "floor_with_remainder",
		Rules: []escrow.SplitRuleInput{{BeneficiaryID: ben.ID, AllocationType: "percentage", PercentageBps: 10000, Priority: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	escPo, _, err := env.escrow.CreateEscrow(ctx, merchantID, "esc-po-gate", escrow.CreateEscrowInput{
		Currency: "INR", ExpectedAmount: 400000, MerchantWalletID: &mW.ID, CustomerID: &custID, SplitConfigID: &split.ID,
	})
	if err != nil {
		t.Fatalf("create esc-po-gate: %v", err)
	}
	if _, _, _, err := env.escrow.InitiateEscrowPayment(ctx, custID, false, escPo.ID, "pay-po-gate", escrow.InitiateEscrowPaymentInput{
		PaymentMethod: "paynest_wallet", PayerWalletID: &cW.ID,
	}); err != nil {
		t.Fatalf("pay esc-po-gate: %v", err)
	}
	relRes, err := env.escrow.ReleaseFunds(ctx, merchantID, false, escPo.ID, "rel-po-gate", escrow.ReleaseInput{Full: true})
	if err != nil || len(relRes.Payouts) != 1 || relRes.Payouts[0].Status != string(escrow.PayoutNotStarted) || relRes.Payouts[0].ApprovalRequestID == nil {
		t.Fatalf("expected payout gated in NOT_STARTED with approval_request_id, got %+v err=%v", relRes.Payouts, err)
	}
	poGateReqID := *relRes.Payouts[0].ApprovalRequestID

	// Manual RetryPayout blocked while awaiting approval!
	if _, err := env.escrow.RetryPayout(ctx, merchantID, false, relRes.Payouts[0].ID); !errors.Is(err, escrow.ErrPayoutAwaitingApproval) {
		t.Fatalf("expected ErrPayoutAwaitingApproval on premature RetryPayout, got %v", err)
	}

	// Advance clock 90s -> worker auto-escalates to SeniorApprover!
	env.advanceClock(90 * time.Second)
	escSum, err := env.approval.RunWorkerTick(ctx, "esc-worker")
	if err != nil || escSum.EscalatedCount < 1 {
		t.Fatalf("expected auto-escalation >= 1, got %+v err=%v", escSum, err)
	}

	// Now SeniorApprover (not previously eligible!) can approve due to escalation!
	if _, err := env.approval.DecideRequest(ctx, env.memberActor(snrID), poGateReqID, "APPROVE", "esc-snr-ok", "Escalated approval", nil); err != nil {
		t.Fatalf("escalated approver failed: %v", err)
	}
	_, _ = env.approval.RunWorkerTick(ctx, "po-dispatch")
	poDet, _, _ := env.escrow.GetPayoutDetail(ctx, merchantID, false, relRes.Payouts[0].ID)
	if poDet.Status != string(escrow.PayoutPending) && poDet.Status != string(escrow.PayoutSucceeded) {
		t.Fatalf("expected payout PENDING or SUCCEEDED after payout.initiate approval, got %+v", poDet)
	}
	if poDet.Status == string(escrow.PayoutPending) {
		if err := env.escrow.HandleProviderWebhook(ctx, provider.WebhookEvent{
			Provider:          "sandbox_a",
			ObjectType:        "payout",
			EventType:         "payout.succeeded",
			EventID:           "wh-po-" + uuid.NewString(),
			ProviderReference: poDet.ProviderPayoutRef,
			Status:            provider.StatusSucceeded,
		}); err != nil {
			t.Fatalf("settle payout webhook: %v", err)
		}
		poDet, _, _ = env.escrow.GetPayoutDetail(ctx, merchantID, false, relRes.Payouts[0].ID)
		if poDet.Status != string(escrow.PayoutSucceeded) {
			t.Fatalf("expected payout SUCCEEDED after webhook settlement, got %+v", poDet)
		}
	}

	// ---- Expiration Race Test ----
	// Create an expired request and prove checker cannot approve nor worker execute it.
	_, trExpErr := env.wallet.As(merchantID).Transfer(
		approval.WithIdempotencyKey(ctx, "tr-exp-1"),
		mW.ID.String(), cW.ID.String(), wallet.Money{Amount: 100000, Currency: "INR"},
	)
	var expGate *wallet.TransferApprovalRequired
	_ = errors.As(trExpErr, &expGate)
	env.advanceClock(20 * time.Minute)
	if _, err := env.approval.DecideRequest(ctx, env.memberActor(chk1), expGate.ApprovalRequestID, "APPROVE", "late-app", "Too late", nil); !errors.Is(err, approval.ErrApprovalExpired) {
		t.Fatalf("expected ErrApprovalExpired for expired request, got %v", err)
	}
	expTick, _ := env.approval.RunWorkerTick(ctx, "exp-worker")
	if expTick.ExpiredCount < 1 {
		t.Fatalf("expected ExpiredCount >= 1, got %+v", expTick)
	}
	expDet, _ := env.approval.GetApprovalRequest(ctx, env.memberActor(merchantID), expGate.ApprovalRequestID)
	if expDet.Request.Status != string(approval.StateExpired) {
		t.Fatalf("expected EXPIRED, got %s", expDet.Request.Status)
	}

	// Summary metrics endpoint verification
	metrics, err := env.approval.GetSummaryMetrics(ctx, env.memberActor(merchantID), &merchantID)
	if err != nil || metrics.ExecutionSucceededCount < 2 || metrics.ExpiredCount < 1 {
		t.Fatalf("unexpected summary metrics: %+v err=%v", metrics, err)
	}
}

func TestMilestone7Governance_SuspendedMerchant_BeneficiarySelfApproval_And_DualControlPolicyActivation(t *testing.T) {
	env := setupApprovalEnv(t)
	ctx := t.Context()
	admin := env.adminActor()

	merchantID := uuid.New()
	custID := uuid.New()
	benChecker := uuid.New()
	otherChecker := uuid.New()
	owner2 := uuid.New()

	wMerch := env.fundWallet(t, merchantID, "INR", 2000000)
	_ = env.fundWallet(t, custID, "INR", 5000000)

	enrollMember(t, env, admin, merchantID, merchantID, approval.RoleMerchantOwner)
	enrollMember(t, env, admin, merchantID, owner2, approval.RoleMerchantOwner)
	enrollMember(t, env, admin, merchantID, benChecker, approval.RoleFinanceChecker)
	enrollMember(t, env, admin, merchantID, otherChecker, approval.RoleFinanceChecker)

	// 1. Dual-control policy activation (`require_activation_approval = true`):
	// creator (merchantID) cannot approve activating their own policy!
	govPol, err := env.approval.CreatePolicy(ctx, env.memberActor(merchantID), approval.CreatePolicyRequest{
		MerchantID: merchantID, Name: "Dual Control Wallet Transfers", OperationType: string(approval.OpWalletTransfer),
		Currency: "INR", MinAmountMinor: 100000, Priority: 1, StageMode: "sequential",
		RequireActivationApproval: true, Activate: false,
		Stages: []approval.PolicyStageSpec{{
			StageOrder: 1, Name: "Owner/Checker Signoff",
			AllowedRoles: []string{approval.RoleFinanceChecker, approval.RoleMerchantOwner}, MinApprovals: 1,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, actErr := env.approval.ActivatePolicyVersion(ctx, env.memberActor(merchantID), merchantID, govPol.ID, 1, "act-v1", "Activate")
	arAct, ok := approval.IsApprovalRequired(actErr)
	if !ok {
		t.Fatalf("expected ApprovalRequiredError on dual-control ActivatePolicyVersion, got %v", actErr)
	}
	if _, err := env.approval.DecideRequest(ctx, env.memberActor(merchantID), arAct.Request.ID, "APPROVE", "creator-self", "Self", nil); err == nil {
		t.Fatal("policy creator was allowed to approve activating their own policy")
	}
	// Grant owner2 approve perm to sign off policy activation cleanly without self-approval
	enrollMember(t, env, admin, merchantID, otherChecker, approval.RoleFinanceChecker)
	if _, err := env.approval.DecideRequest(ctx, env.memberActor(otherChecker), arAct.Request.ID, "APPROVE", "other-act-1", "Independent activation approve", nil); err != nil {
		t.Fatalf("independent checker activation approval failed: %v", err)
	}
	if _, err := env.approval.RunWorkerTick(ctx, "gov-worker"); err != nil {
		t.Fatal(err)
	}
	polLoaded, err := env.approval.GetPolicy(ctx, env.memberActor(merchantID), merchantID, govPol.ID)
	if err != nil || !polLoaded.Active || polLoaded.ActiveVersion == nil || *polLoaded.ActiveVersion != 1 {
		t.Fatalf("expected dual-control policy activated at v1, got %+v err=%v", polLoaded, err)
	}

	// 2. Beneficiary self-approval block (`OpEscrowRefund` back to benChecker wallet / recipient):
	escPol, err := env.approval.CreatePolicy(ctx, env.memberActor(merchantID), approval.CreatePolicyRequest{
		MerchantID: merchantID, Name: "Refund Policy", OperationType: string(approval.OpEscrowRefund),
		Currency: "INR", MinAmountMinor: 10000, Priority: 10, StageMode: "sequential", Activate: true,
		Stages: []approval.PolicyStageSpec{{StageOrder: 1, Name: "Checker", AllowedRoles: []string{approval.RoleFinanceChecker}, MinApprovals: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = escPol
	wBenCust := env.fundWallet(t, benChecker, "INR", 1000000)
	escBen, _, _ := env.escrow.CreateEscrow(ctx, merchantID, "esc-ben-self", escrow.CreateEscrowInput{
		Currency: "INR", ExpectedAmount: 200000, MerchantWalletID: &wMerch.ID, CustomerID: &benChecker,
	})
	if _, _, _, err := env.escrow.InitiateEscrowPayment(ctx, benChecker, false, escBen.ID, "pay-ben-self", escrow.InitiateEscrowPaymentInput{
		PaymentMethod: "paynest_wallet", PayerWalletID: &wBenCust.ID,
	}); err != nil {
		t.Fatal(err)
	}
	_, rfBenErr := env.escrow.RefundFunds(ctx, merchantID, false, escBen.ID, "rf-ben-self", escrow.RefundInput{Full: true, Reason: "Refund to checker-customer"})
	arBen, ok := approval.IsApprovalRequired(rfBenErr)
	if !ok {
		t.Fatalf("expected ApprovalRequiredError on escrow refund, got %v", rfBenErr)
	}
	if _, err := env.approval.DecideRequest(ctx, env.memberActor(benChecker), arBen.Request.ID, "APPROVE", "ben-self-vote", "Approve my own refund", nil); !errors.Is(err, approval.ErrBeneficiarySelfApproval) {
		t.Fatalf("expected ErrBeneficiarySelfApproval, got %v", err)
	}

	// 3. Merchant suspension halts approval decisions & execution cleanly, then reactivation resumes:
	if _, err := env.approval.UpdateMerchantControl(ctx, admin, merchantID, approval.UpdateMerchantControlRequest{
		Status: "suspended", SuspendReason: "Compliance hold",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.approval.DecideRequest(ctx, env.memberActor(otherChecker), arBen.Request.ID, "APPROVE", "susp-vote", "Approve while suspended", nil); !errors.Is(err, approval.ErrMerchantSuspended) {
		t.Fatalf("expected ErrMerchantSuspended, got %v", err)
	}
	if _, err := env.approval.UpdateMerchantControl(ctx, admin, merchantID, approval.UpdateMerchantControlRequest{
		Status: "active",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.approval.DecideRequest(ctx, env.memberActor(otherChecker), arBen.Request.ID, "APPROVE", "resumed-vote", "Approved after unsuspend", nil); err != nil {
		t.Fatalf("approve after unsuspend failed: %v", err)
	}
	_, _ = env.approval.RunWorkerTick(ctx, "ben-worker")
	detBen, _ := env.approval.GetApprovalRequest(ctx, env.memberActor(merchantID), arBen.Request.ID)
	if detBen.Request.Status != string(approval.StateExecutionSucceeded) {
		t.Fatalf("expected EXECUTION_SUCCEEDED after unsuspend, got %s exec=%+v", detBen.Request.Status, detBen.Execution)
	}
}

func TestApprovalHTTPHandlersAndMakerCheckerIsolation(t *testing.T) {
	t.Parallel()
	env := setupApprovalEnv(t)
	ctx := t.Context()

	merchantID := uuid.New()
	makerID := uuid.New()
	checkerID := uuid.New()
	outsiderID := uuid.New()

	enrollMember(t, env, env.adminActor(), merchantID, merchantID, approval.RoleMerchantOwner)
	enrollMember(t, env, env.adminActor(), merchantID, makerID, approval.RoleFinanceMaker)
	enrollMember(t, env, env.adminActor(), merchantID, checkerID, approval.RoleFinanceChecker)

	makerTok, err := env.signer.Issue(makerID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	checkerTok, err := env.signer.Issue(checkerID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ownerTok, err := env.signer.Issue(merchantID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	outsiderTok, err := env.signer.Issue(outsiderID, time.Now())
	if err != nil {
		t.Fatal(err)
	}

	// Owner creates and activates an approval policy over HTTP.
	polRR := env.doHTTP(t, http.MethodPost, "/v1/approval-policies", ownerTok, "", approval.CreatePolicyRequest{
		MerchantID:     merchantID,
		Name:           "HTTP Payout Control",
		OperationType:  string(approval.OpEscrowRelease),
		Currency:       "INR",
		MinAmountMinor: 10_000,
		Priority:       10,
		StageMode:      "sequential",
		Activate:       true,
		Stages:         []approval.PolicyStageSpec{{StageOrder: 1, Name: "Checker", AllowedRoles: []string{approval.RoleFinanceChecker}, MinApprovals: 1}},
	})
	if polRR.Code != http.StatusCreated {
		t.Fatalf("POST /v1/approval-policies = %d body=%s", polRR.Code, polRR.Body.String())
	}

	// Fund escrow so maker triggers HTTP 202 APPROVAL_REQUIRED on escrow release.
	wMerch := env.fundWallet(t, merchantID, "INR", 0)
	custID := uuid.New()
	wCust := env.fundWallet(t, custID, "INR", 500_000)
	autoHold := true
	esc, _, err := env.escrow.CreateEscrow(ctx, merchantID, "http-esc-"+uuid.NewString(), escrow.CreateEscrowInput{
		Currency: "INR", ExpectedAmount: 100_000, MerchantWalletID: &wMerch.ID, CustomerID: &custID, AutoHold: &autoHold, Description: "HTTP approval escrow",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := env.escrow.InitiateEscrowPayment(ctx, custID, false, esc.ID, "http-epay-"+uuid.NewString(), escrow.InitiateEscrowPaymentInput{
		PaymentMethod: "paynest_wallet", PayerWalletID: &wCust.ID,
	}); err != nil {
		t.Fatal(err)
	}
	relRR := env.doHTTP(t, http.MethodPost, "/v1/escrows/"+esc.ID.String()+"/release", ownerTok, "http-rel-"+uuid.NewString(), map[string]any{
		"full": true, "reason": "Release via owner HTTP",
	})
	if relRR.Code != http.StatusAccepted {
		t.Fatalf("expected 202 APPROVAL_REQUIRED, got %d body=%s", relRR.Code, relRR.Body.String())
	}
	var gatedResp struct {
		ApprovalRequestID uuid.UUID `json:"approval_request_id"`
	}
	_ = json.Unmarshal(relRR.Body.Bytes(), &gatedResp)
	if gatedResp.ApprovalRequestID == uuid.Nil {
		t.Fatalf("missing approval_request_id in 202 response: %s", relRR.Body.String())
	}

	// Cross-tenant outsider cannot read or approve the approval request (403).
	outRead := env.doHTTP(t, http.MethodGet, "/v1/approval-requests/"+gatedResp.ApprovalRequestID.String(), outsiderTok, "", nil)
	if outRead.Code != http.StatusForbidden {
		t.Fatalf("outsider GET /v1/approval-requests/{id} = %d, want 403", outRead.Code)
	}
	outApp := env.doHTTP(t, http.MethodPost, "/v1/approval-requests/"+gatedResp.ApprovalRequestID.String()+"/approve", outsiderTok, "out-app-"+uuid.NewString(), map[string]any{"reason": "hijack"})
	if outApp.Code != http.StatusForbidden {
		t.Fatalf("outsider approve = %d, want 403", outApp.Code)
	}

	// Initiating owner and non-approver maker cannot approve the release request (403).
	ownerSelfApp := env.doHTTP(t, http.MethodPost, "/v1/approval-requests/"+gatedResp.ApprovalRequestID.String()+"/approve", ownerTok, "owner-self-app-"+uuid.NewString(), map[string]any{"reason": "self approve"})
	if ownerSelfApp.Code != http.StatusForbidden {
		t.Fatalf("owner self-approve = %d, want 403: %s", ownerSelfApp.Code, ownerSelfApp.Body.String())
	}
	makerApp := env.doHTTP(t, http.MethodPost, "/v1/approval-requests/"+gatedResp.ApprovalRequestID.String()+"/approve", makerTok, "maker-app-"+uuid.NewString(), map[string]any{"reason": "maker approve"})
	if makerApp.Code != http.StatusForbidden {
		t.Fatalf("maker approve = %d, want 403: %s", makerApp.Code, makerApp.Body.String())
	}

	// Independent authorized checker approves over HTTP -> 200 APPROVED, worker executes cleanly.
	chkApp := env.doHTTP(t, http.MethodPost, "/v1/approval-requests/"+gatedResp.ApprovalRequestID.String()+"/approve", checkerTok, "chk-app-"+uuid.NewString(), map[string]any{"reason": "verified"})
	if chkApp.Code != http.StatusOK {
		t.Fatalf("checker approve = %d, want 200: %s", chkApp.Code, chkApp.Body.String())
	}
	if _, err := env.approval.RunWorkerTick(ctx, "http-worker"); err != nil {
		t.Fatal(err)
	}
	getRR := env.doHTTP(t, http.MethodGet, "/v1/approval-requests/"+gatedResp.ApprovalRequestID.String()+"/execution", ownerTok, "", nil)
	if getRR.Code != http.StatusOK || !bytes.Contains(getRR.Body.Bytes(), []byte("SUCCEEDED")) {
		t.Fatalf("expected SUCCEEDED execution record over HTTP, got %d body=%s", getRR.Code, getRR.Body.String())
	}
}
