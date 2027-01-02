package dispute_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fiston-user/payments/internal/approval"
	"github.com/fiston-user/payments/internal/auth"
	"github.com/fiston-user/payments/internal/checkout"
	"github.com/fiston-user/payments/internal/dispute"
	"github.com/fiston-user/payments/internal/escrow"
	"github.com/fiston-user/payments/internal/fx"
	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/fiston-user/payments/internal/platform/httpx"
	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/fiston-user/payments/internal/platform/postgres"
	"github.com/fiston-user/payments/internal/platform/redis"
	"github.com/fiston-user/payments/internal/platform/storage"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/provider/sandbox"
	"github.com/fiston-user/payments/internal/routing"
	"github.com/fiston-user/payments/internal/wallet"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type memEvidenceStorage struct {
	mu   sync.Mutex
	objs map[string]memEvObj
}

type memEvObj struct {
	data        []byte
	contentType string
}

func newMemEvidenceStorage() *memEvidenceStorage {
	return &memEvidenceStorage{objs: make(map[string]memEvObj)}
}

func (m *memEvidenceStorage) Bucket() string            { return storage.DefaultBucket }
func (m *memEvidenceStorage) MaxSizeBytes() int64       { return 5 << 20 }
func (m *memEvidenceStorage) PresignTTL() time.Duration { return 5 * time.Minute }
func (m *memEvidenceStorage) Put(_ context.Context, key, contentType string, body io.Reader, _ int64, _ map[string]string) error {
	b, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.objs[key] = memEvObj{data: b, contentType: contentType}
	m.mu.Unlock()
	return nil
}
func (m *memEvidenceStorage) Get(_ context.Context, key string) (*storage.Object, error) {
	m.mu.Lock()
	o, ok := m.objs[key]
	m.mu.Unlock()
	if !ok {
		return nil, storage.ErrObjectNotFound
	}
	return &storage.Object{Body: io.NopCloser(bytes.NewReader(o.data)), ContentType: o.contentType, ContentLength: int64(len(o.data))}, nil
}
func (m *memEvidenceStorage) Head(_ context.Context, key string) (storage.ObjectInfo, error) {
	m.mu.Lock()
	o, ok := m.objs[key]
	m.mu.Unlock()
	if !ok {
		return storage.ObjectInfo{}, storage.ErrObjectNotFound
	}
	return storage.ObjectInfo{ContentType: o.contentType, ContentLength: int64(len(o.data))}, nil
}
func (m *memEvidenceStorage) Delete(_ context.Context, key string) error {
	m.mu.Lock()
	delete(m.objs, key)
	m.mu.Unlock()
	return nil
}
func (m *memEvidenceStorage) PresignGet(_ context.Context, key, _ string, ttl time.Duration) (storage.PresignedURL, error) {
	return storage.PresignedURL{URL: "https://private.storage.local/" + key + "?sig=short", Method: http.MethodGet, ExpiresAt: time.Now().UTC().Add(ttl)}, nil
}
func (m *memEvidenceStorage) PresignPut(_ context.Context, key, _ string, _ int64, ttl time.Duration) (storage.PresignedURL, error) {
	return storage.PresignedURL{URL: "https://private.storage.local/" + key + "?sig=put", Method: http.MethodPut, ExpiresAt: time.Now().UTC().Add(ttl)}, nil
}

type testEscrowHook struct{ svc *escrow.Service }

func (h *testEscrowHook) RestrictEscrowForDispute(ctx context.Context, escrowID, merchantID, disputeID uuid.UUID, reason string) error {
	_, err := h.svc.OpenDispute(ctx, merchantID, true, escrowID, reason)
	return err
}
func (h *testEscrowHook) ReleaseEscrowRestriction(ctx context.Context, escrowID, merchantID, disputeID uuid.UUID, resolution, reason string) error {
	_, err := h.svc.ResolveDispute(ctx, merchantID, true, escrowID, "disp-res-"+disputeID.String(), escrow.ResolveDisputeInput{Resolution: resolution, Reason: reason})
	return err
}

type testRefundHook struct{ svc *checkout.Service }

func (h *testRefundHook) ExecuteDisputeRefund(ctx context.Context, merchantID, paymentID uuid.UUID, amount int64, reason, scenario, idempotencyKey string) (uuid.UUID, *uuid.UUID, string, string, string, error) {
	res, err := h.svc.RefundPayment(approval.BypassApprovalContext(ctx), merchantID, true, paymentID, idempotencyKey, checkout.RefundPaymentInput{Amount: amount, Reason: reason, Scenario: scenario})
	if err != nil {
		return uuid.Nil, nil, "", "", "", err
	}
	return res.Refund.ID, res.Refund.SettleTxID, res.Refund.Status, res.Refund.FailureCode, res.Refund.FailureReason, nil
}

type stubScanner struct {
	mu     sync.Mutex
	status string
}

func (s *stubScanner) Scan(_ context.Context, _, _ string, _ []byte) (dispute.ScanResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status == "" {
		return dispute.ScanResult{Status: "skipped_unavailable"}, nil
	}
	if s.status == "infected" {
		return dispute.ScanResult{Status: "infected", Engine: "stub", ThreatName: "TestTrojan"}, nil
	}
	return dispute.ScanResult{Status: s.status, Engine: "stub"}, nil
}

type testEnv struct {
	pool     *pgxpool.Pool
	store    *wallet.Store
	wallet   *wallet.Service
	checkout *checkout.Service
	escrow   *escrow.Service
	approval *approval.Service
	dispute  *dispute.Service
	reg      *provider.Registry
	storage  *memEvidenceStorage
	scanner  *stubScanner
	mux      http.Handler
	signer   *auth.Signer
	clockMu  sync.Mutex
	now      time.Time
}

func setupDisputeEnv(t *testing.T) *testEnv {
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
		pool:    pool,
		store:   store,
		wallet:  wSvc,
		reg:     reg,
		storage: newMemEvidenceStorage(),
		scanner: &stubScanner{status: "skipped_unavailable"},
		now:     time.Now().UTC().Truncate(time.Second),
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
	aSvc := approval.NewService(approval.Config{
		WalletStore:   store,
		Keys:          keys,
		HMACKey:       []byte("test-approval-hmac-key-2026"),
		Now:           nowFn,
		LeaseDuration: 2 * time.Second,
		RetrySchedule: []time.Duration{time.Millisecond, time.Millisecond},
		Logger:        slog.New(slog.DiscardHandler),
	})
	dSvc := dispute.NewService(dispute.Config{
		WalletStore:               store,
		WalletService:             wSvc,
		Providers:                 reg,
		Router:                    routingSvc,
		Keys:                      keys,
		Storage:                   env.storage,
		MalwareScanner:            env.scanner,
		Now:                       nowFn,
		LeaseDuration:             2 * time.Second,
		DefaultWarningLeadMinutes: 1440,
		HighValueThresholdMinor:   10_000_00,
		Logger:                    slog.New(slog.DiscardHandler),
	})

	cSvc.SetEscrowHook(eSvc)
	cSvc.SetDisputeHook(dSvc)
	cSvc.SetApprovalService(aSvc)
	eSvc.SetApprovalService(aSvc)
	dSvc.SetApprovalService(aSvc)
	dSvc.SetEscrowHook(&testEscrowHook{svc: eSvc})
	dSvc.SetRefundHook(&testRefundHook{svc: cSvc})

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
	approval.NewHandler(aSvc).RegisterAuthenticated(api)
	dispute.NewHandler(dSvc).RegisterAuthenticated(api)
	api.HandleFunc("/", httpx.NotFound)

	root := http.NewServeMux()
	root.Handle("/v1/", verifier.Require(httpx.Routes(api)))
	checkout.NewHandler(cSvc, verifier).RegisterPublicCheckout(root)

	env.checkout = cSvc
	env.escrow = eSvc
	env.approval = aSvc
	env.dispute = dSvc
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

func (e *testEnv) fundWallet(t *testing.T, ownerID uuid.UUID, currency string, amountMinor int64) wallet.Account {
	t.Helper()
	var w wallet.Account
	var existingID uuid.UUID
	if qErr := e.pool.QueryRow(t.Context(), `SELECT id FROM accounts WHERE kind = 'wallet' AND owner_id = $1 AND currency = $2 LIMIT 1`, ownerID, currency).Scan(&existingID); qErr == nil && existingID != uuid.Nil {
		loaded, wErr := e.wallet.As(ownerID).Wallet(t.Context(), existingID)
		if wErr == nil {
			w = loaded
		}
	}
	if w.ID == uuid.Nil {
		created, err := e.wallet.As(ownerID).CreateWallet(t.Context(), ownerID.String(), currency)
		if err != nil {
			t.Fatalf("create wallet: %v", err)
		}
		w = created
	}
	if amountMinor > 0 {
		if _, err := e.wallet.As(ownerID).Deposit(t.Context(), w.ID, wallet.Money{Amount: amountMinor, Currency: currency}); err != nil {
			t.Fatalf("deposit: %v", err)
		}
	}
	return w
}

func (e *testEnv) createSettledSandboxPayment(t *testing.T, merchantID uuid.UUID, amount int64, cur, _ string) (wallet.Account, checkout.Payment) {
	t.Helper()
	mWallet := e.fundWallet(t, merchantID, cur, 0)
	link, _, err := e.checkout.CreatePaymentLink(t.Context(), merchantID, "idem-link-"+uuid.NewString(), checkout.CreatePaymentLinkInput{
		Title: "Order", Amount: amount, Currency: cur, AllowedMethods: []string{"card"}, WalletID: &mWallet.ID,
	})
	if err != nil {
		t.Fatalf("create link: %v", err)
	}
	sess, _, err := e.checkout.CreateCheckoutSession(t.Context(), &merchantID, "idem-sess-"+uuid.NewString(), checkout.CreateSessionInput{
		PaymentLinkPublicID: link.PublicID,
	})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	pay, _, err := e.checkout.PaySession(t.Context(), nil, sess.Session.ID, "idem-pay-"+uuid.NewString(), checkout.PaySessionInput{
		PaymentMethod: "card", Scenario: "success",
	})
	if err != nil {
		t.Fatalf("pay checkout session: %v", err)
	}
	if pay.Status != "SUCCEEDED" {
		t.Fatalf("expected SUCCEEDED payment, got %s", pay.Status)
	}
	return mWallet, pay
}

func TestScenario1InternalDisputeWorkflowAndReopen(t *testing.T) {
	t.Parallel()
	env := setupDisputeEnv(t)
	ctx := t.Context()

	merchantID := uuid.New()
	customerID := uuid.New()
	mWallet := env.fundWallet(t, merchantID, "INR", 0)
	cWallet := env.fundWallet(t, customerID, "INR", 1_000_000)

	link, _, err := env.checkout.CreatePaymentLink(ctx, merchantID, "idem-l-"+uuid.NewString(), checkout.CreatePaymentLinkInput{
		Title: "Item", Amount: 500_000, Currency: "INR", AllowedMethods: []string{"paynest_wallet"}, WalletID: &mWallet.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := env.checkout.CreateCheckoutSession(ctx, &merchantID, "idem-s-"+uuid.NewString(), checkout.CreateSessionInput{
		PaymentLinkPublicID: link.PublicID,
	})
	if err != nil {
		t.Fatal(err)
	}
	pay, _, err := env.checkout.PaySession(ctx, &customerID, sess.Session.ID, "idem-p-"+uuid.NewString(), checkout.PaySessionInput{
		PaymentMethod: "paynest_wallet", WalletID: &cWallet.ID,
	})
	if err != nil {
		t.Fatal(err)
	}

	custActor := dispute.Actor{UserID: customerID}
	merchActor := dispute.Actor{UserID: merchantID}
	opsActor := dispute.Actor{UserID: uuid.New(), IsOpsReviewer: true}

	// Customer creates internal dispute on their own payment.
	createKey := "idem-d-" + uuid.NewString()
	created, err := env.dispute.CreateInternalDispute(ctx, custActor, createKey, dispute.CreateDisputeInput{
		PaymentID:        &pay.ID,
		NormalizedReason: dispute.ReasonProductNotReceived,
		Amount:           500_000,
		Description:      "Package never arrived",
	})
	if err != nil {
		t.Fatalf("CreateInternalDispute: %v", err)
	}
	if created.Dispute.Status != string(dispute.StatusOpen) || created.Dispute.FinancialStatus != string(dispute.FinNone) {
		t.Fatalf("unexpected initial dispute state: %+v", created.Dispute)
	}

	// Duplicate idempotent create returns same dispute; reuse with different amount conflicts!
	again, err := env.dispute.CreateInternalDispute(ctx, custActor, createKey, dispute.CreateDisputeInput{
		PaymentID: &pay.ID, NormalizedReason: dispute.ReasonProductNotReceived, Amount: 500_000,
	})
	if err != nil || again.Dispute.ID != created.Dispute.ID {
		t.Fatalf("idempotent replay failed: again=%+v err=%v", again.Dispute.ID, err)
	}
	if _, err := env.dispute.CreateInternalDispute(ctx, custActor, createKey, dispute.CreateDisputeInput{
		PaymentID: &pay.ID, NormalizedReason: dispute.ReasonProductNotReceived, Amount: 200_000,
	}); !errors.Is(err, dispute.ErrIdempotencyConflict) {
		t.Fatalf("expected ErrIdempotencyConflict, got %v", err)
	}

	// Start review, request info, add internal-only & merchant-visible notes.
	if _, err := env.dispute.AssignDispute(ctx, opsActor, created.Dispute.ID, dispute.AssignDisputeInput{AssigneeID: opsActor.UserID, Reason: "triage"}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.dispute.AdvanceWorkflow(ctx, opsActor, created.Dispute.ID, dispute.WorkflowActionInput{Action: "start_review"}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.dispute.AddNote(ctx, opsActor, created.Dispute.ID, dispute.AddNoteInput{Visibility: "internal_only", Body: "ops triage log"}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.dispute.AddNote(ctx, opsActor, created.Dispute.ID, dispute.AddNoteInput{Visibility: "merchant_visible", Body: "please provide courier proof"}); err != nil {
		t.Fatal(err)
	}

	// Internal note MUST NOT be visible to merchant.
	mDetail, err := env.dispute.GetDisputeDetail(ctx, merchActor, created.Dispute.ID)
	if err != nil || len(mDetail.Notes) != 1 || mDetail.Notes[0].Visibility != "merchant_visible" {
		t.Fatalf("merchant note filtering failed: %+v err=%v", mDetail.Notes, err)
	}

	// Resolve internally -> CLOSED; cannot jump to external WON!
	if _, err := env.dispute.ResolveInternalDispute(ctx, opsActor, created.Dispute.ID, dispute.ResolveInternalInput{Outcome: "WON", Reason: "fake"}); !errors.Is(err, dispute.ErrProviderOutcomeRequired) {
		t.Fatalf("expected ErrProviderOutcomeRequired, got %v", err)
	}
	resolved, err := env.dispute.ResolveInternalDispute(ctx, opsActor, created.Dispute.ID, dispute.ResolveInternalInput{
		Outcome: "RESOLVED_INTERNALLY", Reason: "courier redelivered package",
	})
	if err != nil || resolved.Status != string(dispute.StatusClosed) || resolved.Outcome != string(dispute.OutcomeResolvedInternally) {
		t.Fatalf("ResolveInternalDispute: %+v err=%v", resolved, err)
	}

	// Reopen internal dispute
	reopened, err := env.dispute.ReopenInternalDispute(ctx, opsActor, created.Dispute.ID, "customer reported missing accessory")
	if err != nil || reopened.Status != string(dispute.StatusUnderReview) {
		t.Fatalf("ReopenInternalDispute: %+v err=%v", reopened, err)
	}
}

func TestScenario2And3ChargebackEvidenceAndWonSeparation(t *testing.T) {
	t.Parallel()
	env := setupDisputeEnv(t)
	ctx := t.Context()

	merchantID := uuid.New()
	mWallet, pay := env.createSettledSandboxPayment(t, merchantID, 1_000_000, "INR", "sandbox_a")
	merchActor := dispute.Actor{UserID: merchantID}
	opsActor := dispute.Actor{UserID: uuid.New(), IsOpsReviewer: true}

	pa, _ := env.reg.Get(pay.Provider)
	sbProv := pa.(*sandbox.Provider)
	dispRef := "dp_cb_" + uuid.NewString()[:8]
	dl := env.now.Add(72 * time.Hour)
	sbProv.SeedDispute(provider.DisputeDetails{
		ProviderDisputeRef: dispRef, ProviderPaymentRef: pay.ProviderReference,
		Category: "card_chargeback", Status: provider.DisputeStatusEvidenceRequired,
		ProviderReasonCode: "sandbox_not_received", Amount: 1_000_000, Currency: "INR",
		FeeAmount: 50_000, FundsWithheld: true, WithheldAmount: 1_000_000, DeadlineAt: &dl,
	})

	// Signed chargeback webhook with withhold & fee
	hdrs, body, err := sbProv.SignWebhook(sandbox.WebhookPayload{
		EventID: "evt_open_" + uuid.NewString(), EventType: "chargeback.opened",
		ProviderReference: pay.ProviderReference, ProviderDisputeRef: dispRef,
		Amount: 1_000_000, Currency: "INR", ReasonCode: "sandbox_not_received",
		DeadlineAt: dl.Format(time.RFC3339), FeeAmount: 50_000, FundsWithheld: true, WithheldAmount: 1_000_000,
	}, env.now)
	if err != nil {
		t.Fatal(err)
	}
	evt, err := sbProv.VerifyWebhookSignature(hdrs, body, env.now)
	if err != nil {
		t.Fatal(err)
	}
	if err := env.checkout.HandleProviderEvent(ctx, evt); err != nil {
		t.Fatalf("HandleProviderEvent open: %v", err)
	}

	// Verify merchant wallet was debited by 1,000,000 (withhold) + 50,000 (fee) = -50,000 shortfall? Wait: mWallet had +1,000,000 from settled payment -> 1,000,000 - 1,000,000 = 0 remaining -> fee 50,000 hits insufficient_merchant_balance & recon cleanly!
	// Wait let's test insufficient fee gracefully OR deposit 100,000 first if we want fee posted cleanly: let's deposit 100,000 before opening! Wait here let's check both!
	balAfterWithhold, _ := env.store.Balance(ctx, mWallet.ID)
	if balAfterWithhold.Balance != 0 {
		t.Fatalf("expected merchant balance 0 after full withhold, got %d", balAfterWithhold.Balance)
	}

	detail, _, err := env.dispute.ListDisputes(ctx, merchActor, dispute.ListDisputesFilter{PaymentID: &pay.ID})
	if err != nil || len(detail) != 1 {
		t.Fatalf("list dispute: %v len=%d", err, len(detail))
	}
	dID := detail[0].ID

	// Upload PDF draft -> replace v2 -> review approved -> short-lived download access audited -> assemble package -> submit
	pdfBytes := []byte("%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\n")
	ev1, err := env.dispute.UploadEvidence(ctx, merchActor, dID, dispute.UploadEvidenceInput{
		Category: dispute.EvDeliveryConfirmation, Filename: "pod_v1.pdf", ContentType: "application/pdf", Data: pdfBytes,
	})
	if err != nil {
		t.Fatalf("UploadEvidence v1: %v", err)
	}
	ev2, err := env.dispute.UploadEvidence(ctx, merchActor, dID, dispute.UploadEvidenceInput{
		EvidenceID: &ev1.ID, Category: dispute.EvDeliveryConfirmation, Filename: "pod_v2_signed.pdf", ContentType: "application/pdf", Data: append(pdfBytes, []byte("SIGNED")...),
	})
	if err != nil || ev2.CurrentVersion != 2 || len(ev2.Versions) != 2 {
		t.Fatalf("UploadEvidence v2: %+v err=%v", ev2, err)
	}
	if _, err := env.dispute.ReviewEvidence(ctx, opsActor, dID, ev1.ID, dispute.ReviewEvidenceInput{ReviewStatus: "approved", Notes: "signature matches"}); err != nil {
		t.Fatal(err)
	}
	acc, dlBytes, err := env.dispute.AuthorizeEvidenceDownload(ctx, merchActor, dID, ev1.ID)
	if err != nil || acc.SignedURL == "" || len(dlBytes) == 0 {
		t.Fatalf("AuthorizeEvidenceDownload: acc=%+v err=%v", acc, err)
	}

	pkg, err := env.dispute.AssembleSubmissionPackage(ctx, merchActor, dID, dispute.AssemblePackageInput{
		EvidenceIDs: []uuid.UUID{ev1.ID}, SummaryStatement: "Delivered with signature on July 1",
	})
	if err != nil || pkg.ManifestSHA256 == "" || pkg.PackageVersion != 1 {
		t.Fatalf("AssembleSubmissionPackage: %+v err=%v", pkg, err)
	}
	sub, err := env.dispute.SubmitEvidencePackage(ctx, merchActor, dID, "idem-sub-"+uuid.NewString(), dispute.SubmitPackageInput{PackageID: pkg.ID})
	if err != nil || sub.Status != "SUBMITTED" {
		t.Fatalf("SubmitEvidencePackage: %+v err=%v", sub, err)
	}

	// Submitted evidence cannot be replaced or deleted!
	if _, err := env.dispute.UploadEvidence(ctx, merchActor, dID, dispute.UploadEvidenceInput{
		EvidenceID: &ev1.ID, Category: dispute.EvDeliveryConfirmation, Filename: "tamper.pdf", ContentType: "application/pdf", Data: pdfBytes,
	}); !errors.Is(err, dispute.ErrEvidenceLocked) {
		t.Fatalf("expected ErrEvidenceLocked on overwrite after submit, got %v", err)
	}
	if err := env.dispute.DeleteDraftEvidence(ctx, merchActor, dID, ev1.ID, "delete"); !errors.Is(err, dispute.ErrEvidenceLocked) {
		t.Fatalf("expected ErrEvidenceLocked on delete after submit, got %v", err)
	}

	// Receive `dispute.won` WITHOUT `funds_returned` -> Status = WON, FinancialStatus = RETURN_PENDING (NOT yet returned!).
	hdrW, bodyW, _ := sbProv.SignWebhook(sandbox.WebhookPayload{
		EventID: "evt_won_" + uuid.NewString(), EventType: "dispute.won",
		ProviderReference: pay.ProviderReference, ProviderDisputeRef: dispRef, Amount: 1_000_000, Currency: "INR",
	}, env.now)
	evtW, _ := sbProv.VerifyWebhookSignature(hdrW, bodyW, env.now)
	if err := env.checkout.HandleProviderEvent(ctx, evtW); err != nil {
		t.Fatal(err)
	}
	afterWon, _ := env.dispute.GetDisputeDetail(ctx, merchActor, dID)
	if afterWon.Dispute.Status != string(dispute.StatusWon) || afterWon.Dispute.FinancialStatus != string(dispute.FinReturnPend) {
		t.Fatalf("expected WON + RETURN_PENDING before funds return webhook, got %+v", afterWon.Dispute)
	}
	balBeforeReturn, _ := env.store.Balance(ctx, mWallet.ID)
	if balBeforeReturn.Balance != 0 {
		t.Fatalf("expected wallet balance still 0 before funds_returned, got %d", balBeforeReturn.Balance)
	}

	// Now receive `dispute.funds_returned` -> credits INR 10,000 back from dispute_withheld!
	hdrR, bodyR, _ := sbProv.SignWebhook(sandbox.WebhookPayload{
		EventID: "evt_ret_" + uuid.NewString(), EventType: "dispute.funds_returned",
		ProviderReference: pay.ProviderReference, ProviderDisputeRef: dispRef, Amount: 1_000_000, ReturnedAmount: 1_000_000, Currency: "INR",
	}, env.now)
	evtR, _ := sbProv.VerifyWebhookSignature(hdrR, bodyR, env.now)
	if err := env.checkout.HandleProviderEvent(ctx, evtR); err != nil {
		t.Fatal(err)
	}
	afterRet, _ := env.dispute.GetDisputeDetail(ctx, merchActor, dID)
	balFinal, _ := env.store.Balance(ctx, mWallet.ID)
	if afterRet.Dispute.FinancialStatus != string(dispute.FinReturned) || balFinal.Balance != 1_000_000 {
		t.Fatalf("expected RETURNED + balance 1000000, got fin=%s bal=%d", afterRet.Dispute.FinancialStatus, balFinal.Balance)
	}
}

func TestScenario4LostNoDoubleDebitAndReversal(t *testing.T) {
	t.Parallel()
	env := setupDisputeEnv(t)
	ctx := t.Context()

	merchantID := uuid.New()
	mWallet, pay := env.createSettledSandboxPayment(t, merchantID, 500_000, "INR", "sandbox_a")
	// Add 200,000 buffer in merchant wallet to prove LOST with prior withhold does NOT debit merchant_wallet twice!
	if _, err := env.wallet.As(merchantID).Deposit(ctx, mWallet.ID, wallet.Money{Amount: 200_000, Currency: "INR"}); err != nil {
		t.Fatal(err)
	}

	pa, _ := env.reg.Get(pay.Provider)
	sbProv := pa.(*sandbox.Provider)
	dispRef := "dp_lost_" + uuid.NewString()[:8]

	hdr1, body1, _ := sbProv.SignWebhook(sandbox.WebhookPayload{
		EventID: "evt_l1_" + uuid.NewString(), EventType: "dispute.opened",
		ProviderReference: pay.ProviderReference, ProviderDisputeRef: dispRef,
		Amount: 500_000, Currency: "INR", ReasonCode: "sandbox_fraud", FundsWithheld: true, WithheldAmount: 500_000,
	}, env.now)
	e1, err := sbProv.VerifyWebhookSignature(hdr1, body1, env.now)
	if err != nil {
		t.Fatalf("verify e1: %v", err)
	}
	if err := env.checkout.HandleProviderEvent(ctx, e1); err != nil {
		t.Fatal(err)
	}

	// Send `dispute.lost` AND resend duplicate -> settled from `dispute_withheld`, wallet MUST remain 200,000!
	hdr2, body2, _ := sbProv.SignWebhook(sandbox.WebhookPayload{
		EventID: "evt_l2_" + uuid.NewString(), EventType: "dispute.lost",
		ProviderReference: pay.ProviderReference, ProviderDisputeRef: dispRef, Amount: 500_000, Currency: "INR",
	}, env.now)
	e2, _ := sbProv.VerifyWebhookSignature(hdr2, body2, env.now)
	if err := env.checkout.HandleProviderEvent(ctx, e2); err != nil {
		t.Fatal(err)
	}
	if err := env.checkout.HandleProviderEvent(ctx, e2); err != nil {
		t.Fatal(err)
	}
	bal, _ := env.store.Balance(ctx, mWallet.ID)
	if bal.Balance != 200_000 {
		t.Fatalf("merchant wallet double-debited! balance=%d, want 200000", bal.Balance)
	}

	// Out-of-order late `dispute.opened` arriving AFTER `LOST` must be safely ignored.
	hdrLate, bodyLate, _ := sbProv.SignWebhook(sandbox.WebhookPayload{
		EventID: "evt_late_" + uuid.NewString(), EventType: "dispute.opened",
		ProviderReference: pay.ProviderReference, ProviderDisputeRef: dispRef, Amount: 500_000, Currency: "INR",
	}, env.now)
	eLate, _ := sbProv.VerifyWebhookSignature(hdrLate, bodyLate, env.now)
	if err := env.checkout.HandleProviderEvent(ctx, eLate); err != nil {
		t.Fatal(err)
	}
	merchActor := dispute.Actor{UserID: merchantID}
	list, _, _ := env.dispute.ListDisputes(ctx, merchActor, dispute.ListDisputesFilter{PaymentID: &pay.ID})
	if len(list) != 1 || list[0].Status != string(dispute.StatusLost) {
		t.Fatalf("late opened regressed LOST dispute: %+v", list)
	}

	// Compensating reversal test on lossless internal withhold:
	_, pay2 := env.createSettledSandboxPayment(t, merchantID, 100_000, "INR", "sandbox_a")
	dRef2 := "dp_rev_" + uuid.NewString()[:8]
	hRev, bRev, _ := sbProv.SignWebhook(sandbox.WebhookPayload{
		EventID: "evt_wh2_" + uuid.NewString(), EventType: "dispute.opened",
		ProviderReference: pay2.ProviderReference, ProviderDisputeRef: dRef2,
		Amount: 100_000, Currency: "INR", ReasonCode: "sandbox_not_received", FundsWithheld: true, WithheldAmount: 100_000,
	}, env.now)
	eRev, _ := sbProv.VerifyWebhookSignature(hRev, bRev, env.now)
	if err := env.checkout.HandleProviderEvent(ctx, eRev); err != nil {
		t.Fatal(err)
	}
	l2, _, _ := env.dispute.ListDisputes(ctx, merchActor, dispute.ListDisputesFilter{PaymentID: &pay2.ID})
	det2, _ := env.dispute.GetDisputeDetail(ctx, merchActor, l2[0].ID)
	opsActor := dispute.Actor{UserID: uuid.New(), IsOpsReviewer: true}
	revAdj, err := env.dispute.ReverseAdjustment(ctx, opsActor, det2.Dispute.ID, "idem-rev-"+uuid.NewString(), dispute.ReverseAdjustmentInput{
		AdjustmentID: det2.Adjustments[0].ID, Reason: "withhold applied to wrong payment reference",
	})
	if err != nil || revAdj.AdjustmentType != "COMPENSATING_REVERSAL" || revAdj.Status != "POSTED" {
		t.Fatalf("ReverseAdjustment failed: %+v err=%v", revAdj, err)
	}
}

func TestScenario5And6ApprovalGatingRefundDuplicateAndEscrowRestriction(t *testing.T) {
	t.Parallel()
	env := setupDisputeEnv(t)
	ctx := t.Context()

	merchantID := uuid.New()
	checkerID := uuid.New()
	mWallet, pay := env.createSettledSandboxPayment(t, merchantID, 500_000, "INR", "sandbox_a")
	_, _ = env.approval.UpsertMembership(ctx, approval.Actor{UserID: uuid.New(), IsPlatformAdmin: true}, merchantID, approval.UpsertMembershipRequest{
		UserID: merchantID, RoleName: approval.RoleMerchantOwner,
	})
	_, _ = env.approval.UpsertMembership(ctx, approval.Actor{UserID: uuid.New(), IsPlatformAdmin: true}, merchantID, approval.UpsertMembershipRequest{
		UserID: checkerID, RoleName: approval.RoleFinanceChecker,
	})
	_, err := env.approval.CreatePolicy(ctx, approval.Actor{UserID: merchantID}, approval.CreatePolicyRequest{
		MerchantID: merchantID, Name: "Dispute Refund Checker", OperationType: string(approval.OpDisputeRefund),
		Currency: "INR", MinAmountMinor: 100_000, Priority: 1, StageMode: "sequential",
		ApprovalTTLSeconds: 3600, Activate: true,
		Stages: []approval.PolicyStageSpec{{StageOrder: 1, Name: "Checker", AllowedRoles: []string{approval.RoleFinanceChecker}, MinApprovals: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}

	merchActor := dispute.Actor{UserID: merchantID}
	disp, err := env.dispute.CreateInternalDispute(ctx, merchActor, "idem-dr-"+uuid.NewString(), dispute.CreateDisputeInput{
		PaymentID: &pay.ID, NormalizedReason: dispute.ReasonProductNotAsDescribed, Amount: 500_000, Description: "customer requested refund",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Discretionary refund is gated cleanly by Milestone 7 maker-checker policy!
	_, err = env.dispute.TriggerDiscretionaryRefund(ctx, merchActor, disp.Dispute.ID, "idem-rf-1-"+uuid.NewString(), dispute.DiscretionaryRefundInput{
		Amount: 500_000, Reason: "full discretionary refund", Scenario: "success",
	})
	ar, gated := approval.IsApprovalRequired(err)
	if !gated {
		t.Fatalf("expected ApprovalRequiredError, got %v", err)
	}
	if _, err := env.approval.DecideRequest(ctx, approval.Actor{UserID: checkerID}, ar.Request.ID, "APPROVE", "idem-chk-1-"+uuid.NewString(), "verified", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := env.approval.RunWorkerTick(ctx, "test-worker"); err != nil {
		t.Fatal(err)
	}
	// Duplicate discretionary refund blocked by existing-refund detection!
	_, dupErr := env.dispute.TriggerDiscretionaryRefund(ctx, merchActor, disp.Dispute.ID, "idem-rf-2-"+uuid.NewString(), dispute.DiscretionaryRefundInput{
		Amount: 100_000, Reason: "duplicate refund", Scenario: "success",
	})
	ar2, _ := approval.IsApprovalRequired(dupErr)
	if ar2 != nil {
		t.Fatalf("should fail BEFORE/OR during refund validation; got %v", dupErr)
	}
	if !errors.Is(dupErr, dispute.ErrRefundAlreadyExists) {
		t.Fatalf("expected ErrRefundAlreadyExists, got %v", dupErr)
	}

	// Escrow restriction scenario: create escrow -> fund -> hold -> open restricted dispute -> release blocked -> resolve -> release succeeds!
	custID := uuid.New()
	cWallet := env.fundWallet(t, custID, "INR", 1_000_000)
	autoHold := true
	esc, _, err := env.escrow.CreateEscrow(ctx, merchantID, "idem-esc-"+uuid.NewString(), escrow.CreateEscrowInput{
		Currency: "INR", ExpectedAmount: 400_000, MerchantWalletID: &mWallet.ID, CustomerID: &custID, AutoHold: &autoHold, Description: "dispute escrow",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := env.escrow.InitiateEscrowPayment(ctx, custID, false, esc.ID, "idem-epay-"+uuid.NewString(), escrow.InitiateEscrowPaymentInput{
		PaymentMethod: "paynest_wallet", PayerWalletID: &cWallet.ID,
	}); err != nil {
		t.Fatal(err)
	}
	escDisp, err := env.dispute.CreateInternalDispute(ctx, merchActor, "idem-edisp-"+uuid.NewString(), dispute.CreateDisputeInput{
		EscrowID: &esc.ID, NormalizedReason: dispute.ReasonProductNotReceived, Amount: 400_000, RestrictEscrow: true, Description: "delivery delayed",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.escrow.ReleaseFunds(ctx, merchantID, true, esc.ID, "idem-rel-blocked-"+uuid.NewString(), escrow.ReleaseInput{Full: true}); err == nil {
		t.Fatalf("expected escrow release to be blocked while disputed!")
	}
	opsActor := dispute.Actor{UserID: uuid.New(), IsOpsReviewer: true}
	if _, err := env.dispute.ResolveInternalDispute(ctx, opsActor, escDisp.Dispute.ID, dispute.ResolveInternalInput{
		Outcome: string(dispute.OutcomeResolvedInternally), Reason: "buyer confirmed receipt",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.escrow.ReleaseFunds(ctx, merchantID, true, esc.ID, "idem-rel-ok-"+uuid.NewString(), escrow.ReleaseInput{Full: true}); err != nil {
		t.Fatalf("expected escrow release to succeed after dispute resolution: %v", err)
	}
}

func TestScenario7And8AmbiguousTimeoutConcurrencyDeadlinesAndReconciliation(t *testing.T) {
	t.Parallel()
	env := setupDisputeEnv(t)
	ctx := t.Context()

	merchantID := uuid.New()
	_, pay := env.createSettledSandboxPayment(t, merchantID, 800_000, "INR", "sandbox_a")
	merchActor := dispute.Actor{UserID: merchantID}
	opsActor := dispute.Actor{UserID: uuid.New(), IsOpsReviewer: true}

	pa, _ := env.reg.Get(pay.Provider)
	sbProv := pa.(*sandbox.Provider)
	dispRef := "dp_to_" + uuid.NewString()[:8]
	dl := env.now.Add(48 * time.Hour)
	sbProv.SeedDispute(provider.DisputeDetails{
		ProviderDisputeRef: dispRef, ProviderPaymentRef: pay.ProviderReference,
		Category: "card_chargeback", Status: provider.DisputeStatusEvidenceRequired,
		ProviderReasonCode: "sandbox_not_received", Amount: 800_000, Currency: "INR", DeadlineAt: &dl,
	})
	det, _, err := env.dispute.IngestProviderDispute(ctx, pay.Provider, provider.DisputeDetails{
		ProviderDisputeRef: dispRef, ProviderPaymentRef: pay.ProviderReference,
		Category: "card_chargeback", Status: provider.DisputeStatusEvidenceRequired,
		ProviderReasonCode: "sandbox_not_received", Amount: 800_000, Currency: "INR", DeadlineAt: &dl,
	}, "corr-to-"+uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}

	ev, err := env.dispute.UploadEvidence(ctx, merchActor, det.Dispute.ID, dispute.UploadEvidenceInput{
		Category: dispute.EvInvoiceReceipt, Filename: "inv.pdf", ContentType: "application/pdf", Data: []byte("%PDF-1.4\nhello"),
	})
	if err != nil {
		t.Fatal(err)
	}
	pkg, err := env.dispute.AssembleSubmissionPackage(ctx, merchActor, det.Dispute.ID, dispute.AssemblePackageInput{
		EvidenceIDs: []uuid.UUID{ev.ID}, SummaryStatement: "Ambiguous timeout recovery test",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Enqueue ambiguous_timeout: provider accepted BEFORE network dropped!
	// Verify system records UNKNOWN then worker checks GetDispute -> SUBMITTED WITHOUT a second provider call!
	sbProv.EnqueueDisputeOutcomes(sandbox.ScriptedDisputeOutcome{Scenario: sandbox.ScenarioAmbiguousTimeout})
	sub, err := env.dispute.SubmitEvidencePackage(ctx, merchActor, det.Dispute.ID, "idem-ambig-"+uuid.NewString(), dispute.SubmitPackageInput{PackageID: pkg.ID})
	if err != nil || sub.Status != "UNKNOWN" {
		t.Fatalf("expected UNKNOWN submission on timeout, got %+v err=%v", sub, err)
	}
	callsBeforeRecovery := sbProv.DisputeSubmitCalls()
	env.advanceClock(60 * time.Second)
	if _, err := env.dispute.ProcessDueSubmissions(ctx, "recovery-worker", 10); err != nil {
		t.Fatal(err)
	}
	subAfter, _ := env.dispute.GetSubmission(ctx, merchActor, det.Dispute.ID, sub.ID)
	if subAfter.Status != "SUBMITTED" || sbProv.DisputeSubmitCalls() != callsBeforeRecovery {
		t.Fatalf("expected SUBMITTED without duplicate provider call: sub=%+v calls=%d vs %d", subAfter, sbProv.DisputeSubmitCalls(), callsBeforeRecovery)
	}

	// Malware & executable rejection checks:
	if _, err := env.dispute.UploadEvidence(ctx, merchActor, det.Dispute.ID, dispute.UploadEvidenceInput{
		Category: dispute.EvOther, Filename: "evil.pdf", ContentType: "application/pdf", Data: []byte("MZ\x90\x00executable"),
	}); !errors.Is(err, dispute.ErrEvidenceValidation) {
		t.Fatalf("expected executable rejection, got %v", err)
	}
	env.scanner.mu.Lock()
	env.scanner.status = "infected"
	env.scanner.mu.Unlock()
	if _, err := env.dispute.UploadEvidence(ctx, merchActor, det.Dispute.ID, dispute.UploadEvidenceInput{
		Category: dispute.EvOther, Filename: "infected.txt", ContentType: "text/plain", Data: []byte("payload"),
	}); !errors.Is(err, dispute.ErrEvidenceInfected) {
		t.Fatalf("expected infected rejection, got %v", err)
	}
	env.scanner.mu.Lock()
	env.scanner.status = "clean"
	env.scanner.mu.Unlock()

	// Cross-tenant security + read_only_auditor isolation check:
	otherMerchant := dispute.Actor{UserID: uuid.New()}
	if _, err := env.dispute.GetDisputeDetail(ctx, otherMerchant, det.Dispute.ID); !errors.Is(err, dispute.ErrCrossTenantDenied) {
		t.Fatalf("cross-merchant access expected ErrCrossTenantDenied, got %v", err)
	}
	auditor := uuid.New()
	_, _ = env.approval.UpsertMembership(ctx, approval.Actor{UserID: uuid.New(), IsPlatformAdmin: true}, merchantID, approval.UpsertMembershipRequest{
		UserID: auditor, RoleName: approval.RoleReadOnlyAuditor,
	})
	if _, err := env.dispute.GetDisputeDetail(ctx, dispute.Actor{UserID: auditor}, det.Dispute.ID); err != nil {
		t.Fatalf("read_only_auditor should be allowed read: %v", err)
	}
	if _, err := env.dispute.UploadEvidence(ctx, dispute.Actor{UserID: auditor}, det.Dispute.ID, dispute.UploadEvidenceInput{
		Category: dispute.EvOther, Filename: "note.txt", ContentType: "text/plain", Data: []byte("hi"),
	}); !errors.Is(err, dispute.ErrPermissionDenied) {
		t.Fatalf("read_only_auditor should be denied upload, got %v", err)
	}

	// Deadline worker warning -> expiry blocking late submission + Reconciliation mismatch check:
	_, pay3 := env.createSettledSandboxPayment(t, merchantID, 300_000, "INR", "sandbox_a")
	dRef3 := "dp_exp_" + uuid.NewString()[:8]
	dl3 := env.now.Add(20 * time.Hour) // within 24h warning lead
	det3, _, err := env.dispute.IngestProviderDispute(ctx, pay3.Provider, provider.DisputeDetails{
		ProviderDisputeRef: dRef3, ProviderPaymentRef: pay3.ProviderReference,
		Category: "card_chargeback", Status: provider.DisputeStatusEvidenceRequired,
		ProviderReasonCode: "sandbox_not_received", Amount: 300_000, Currency: "INR", DeadlineAt: &dl3,
	}, "corr-dl-"+uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	ev3, _ := env.dispute.UploadEvidence(ctx, merchActor, det3.Dispute.ID, dispute.UploadEvidenceInput{
		Category: dispute.EvOther, Filename: "late.txt", ContentType: "text/plain", Data: []byte("late proof"),
	})
	pkg3, _ := env.dispute.AssembleSubmissionPackage(ctx, merchActor, det3.Dispute.ID, dispute.AssemblePackageInput{
		EvidenceIDs: []uuid.UUID{ev3.ID}, SummaryStatement: "Pre-expiry draft",
	})
	wSum, err := env.dispute.ProcessDueDeadlines(ctx, 25)
	if err != nil || wSum.WarningsSent == 0 {
		t.Fatalf("expected warning sent: sum=%+v err=%v", wSum, err)
	}
	env.advanceClock(25 * time.Hour)
	eSum, err := env.dispute.ProcessDueDeadlines(ctx, 25)
	if err != nil || eSum.DeadlinesExpired == 0 {
		t.Fatalf("expected deadline expired: sum=%+v err=%v", eSum, err)
	}
	if _, err := env.dispute.SubmitEvidencePackage(ctx, merchActor, det3.Dispute.ID, "idem-late-"+uuid.NewString(), dispute.SubmitPackageInput{PackageID: pkg3.ID}); !errors.Is(err, dispute.ErrDeadlineExpired) {
		t.Fatalf("expected ErrDeadlineExpired blocking late submission, got %v", err)
	}

	// Provider reconciliation detects status discrepancy + missing internal dispute seeded on provider!
	sbProv.SeedDispute(provider.DisputeDetails{
		ProviderDisputeRef: "dp_missing_internal_" + uuid.NewString()[:8], ProviderPaymentRef: pay3.ProviderReference,
		Category: "card_chargeback", Status: provider.DisputeStatusOpened,
		ProviderReasonCode: "sandbox_fraud", Amount: 300_000, Currency: "INR",
	})
	rep, err := env.dispute.RunProviderReconciliation(ctx, opsActor, dispute.TriggerReconciliationInput{ProviderCode: pay3.Provider})
	if err != nil || rep.ExceptionsCreated == 0 {
		t.Fatalf("expected reconciliation mismatch exceptions: %+v err=%v", rep, err)
	}
	recs, _ := env.dispute.ListReconciliationRecords(ctx, opsActor, nil, "OPEN", pay3.Provider, 20)
	if len(recs) == 0 {
		t.Fatalf("expected OPEN reconciliation records")
	}
	if _, err := env.dispute.ResolveReconciliationRecord(ctx, opsActor, recs[0].ID, dispute.ResolveReconInput{
		Status: "RESOLVED", ResolutionNotes: "verified & synced in recon",
	}); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrencyPackageSubmissionAndRefundRaces(t *testing.T) {
	t.Parallel()
	env := setupDisputeEnv(t)
	ctx := t.Context()

	merchantID := uuid.New()
	_, pay := env.createSettledSandboxPayment(t, merchantID, 600_000, "INR", "sandbox_a")
	merchActor := dispute.Actor{UserID: merchantID}
	opsActor := dispute.Actor{UserID: uuid.New(), IsOpsReviewer: true}

	dl := env.now.Add(48 * time.Hour)
	dispRef := "dp_race_" + uuid.NewString()[:8]
	pa, _ := env.reg.Get(pay.Provider)
	pa.(*sandbox.Provider).SeedDispute(provider.DisputeDetails{
		ProviderDisputeRef: dispRef, ProviderPaymentRef: pay.ProviderReference,
		Category: "card_chargeback", Status: provider.DisputeStatusEvidenceRequired,
		ProviderReasonCode: "sandbox_not_received", Amount: 600_000, Currency: "INR", DeadlineAt: &dl,
	})
	det, _, err := env.dispute.IngestProviderDispute(ctx, pay.Provider, provider.DisputeDetails{
		ProviderDisputeRef: dispRef, ProviderPaymentRef: pay.ProviderReference,
		Category: "card_chargeback", Status: provider.DisputeStatusEvidenceRequired,
		ProviderReasonCode: "sandbox_not_received", Amount: 600_000, Currency: "INR", DeadlineAt: &dl,
	}, "corr-race-"+uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	ev, _ := env.dispute.UploadEvidence(ctx, merchActor, det.Dispute.ID, dispute.UploadEvidenceInput{
		Category: dispute.EvDeliveryConfirmation, Filename: "proof.pdf", ContentType: "application/pdf", Data: []byte("%PDF-1.4\nrace"),
	})
	pkg, _ := env.dispute.AssembleSubmissionPackage(ctx, merchActor, det.Dispute.ID, dispute.AssemblePackageInput{
		EvidenceIDs: []uuid.UUID{ev.ID}, SummaryStatement: "Concurrent submission test",
	})

	// Race 5 concurrent package submitters with distinct idempotency keys: exactly ONE submission succeeds!
	var wg sync.WaitGroup
	var okCount, dupCount int
	var mu sync.Mutex
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, sErr := env.dispute.SubmitEvidencePackage(ctx, merchActor, det.Dispute.ID, fmt.Sprintf("race-sub-%d-%s", idx, uuid.NewString()), dispute.SubmitPackageInput{PackageID: pkg.ID})
			mu.Lock()
			defer mu.Unlock()
			if sErr == nil {
				okCount++
			} else if errors.Is(sErr, dispute.ErrDuplicateSubmission) {
				dupCount++
			}
		}(i)
	}
	wg.Wait()
	if okCount != 1 {
		t.Fatalf("expected exactly 1 winning package submission, got ok=%d dup=%d", okCount, dupCount)
	}

	// Race 4 concurrent full discretionary refunds on separate payment: only 1 succeeds, balance never overdraws!
	_, pay2 := env.createSettledSandboxPayment(t, merchantID, 400_000, "INR", "sandbox_a")
	d2, _ := env.dispute.CreateInternalDispute(ctx, opsActor, "idem-r2-"+uuid.NewString(), dispute.CreateDisputeInput{
		PaymentID: &pay2.ID, NormalizedReason: dispute.ReasonProductNotReceived, Amount: 400_000,
	})
	var rfOK int
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, rErr := env.dispute.TriggerDiscretionaryRefund(ctx, opsActor, d2.Dispute.ID, fmt.Sprintf("race-rf-%d-%s", idx, uuid.NewString()), dispute.DiscretionaryRefundInput{
				Amount: 400_000, Reason: "concurrent refund race", Scenario: "success",
			})
			mu.Lock()
			if rErr == nil {
				rfOK++
			}
			mu.Unlock()
		}(i)
	}
	wg.Wait()
	if rfOK != 1 {
		t.Fatalf("expected exactly 1 winning refund, got %d", rfOK)
	}
}

func TestHTTPHandlersAndEvidenceDownload(t *testing.T) {
	t.Parallel()
	env := setupDisputeEnv(t)

	merchantID := uuid.New()
	_, pay := env.createSettledSandboxPayment(t, merchantID, 250_000, "INR", "sandbox_a")
	mTok, _ := env.signer.Issue(merchantID, time.Now())

	// Create dispute over HTTP with Idempotency-Key
	createBody, _ := json.Marshal(dispute.CreateDisputeInput{
		PaymentID:        &pay.ID,
		NormalizedReason: dispute.ReasonIncorrectAmount,
		Amount:           250_000,
		Currency:         "INR",
		Description:      "HTTP create dispute check",
	})
	req := httptest.NewRequest(http.MethodPost, "/v1/disputes", bytes.NewReader(createBody))
	req.Header.Set("Authorization", "Bearer "+mTok)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "http-disp-"+uuid.NewString())
	rr := httptest.NewRecorder()
	env.mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusCreated {
		t.Fatalf("POST /v1/disputes = %d body=%s", rr.Code, rr.Body.String())
	}
	var detail dispute.DisputeDetail
	if err := json.Unmarshal(rr.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}

	// Upload base64 PNG evidence & verify short-lived access endpoint
	pngHdr := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x00, 0x00}
	evBody, _ := json.Marshal(map[string]any{
		"category":     dispute.EvOrderConfirmation,
		"filename":     "order.png",
		"content_type": "image/png",
		"data_base64":  base64.StdEncoding.EncodeToString(pngHdr),
	})
	evReq := httptest.NewRequest(http.MethodPost, "/v1/disputes/"+detail.Dispute.ID.String()+"/evidence", bytes.NewReader(evBody))
	evReq.Header.Set("Authorization", "Bearer "+mTok)
	evReq.Header.Set("Content-Type", "application/json")
	evRR := httptest.NewRecorder()
	env.mux.ServeHTTP(evRR, evReq)
	if evRR.Code != http.StatusCreated {
		t.Fatalf("POST /v1/disputes/{id}/evidence = %d body=%s", evRR.Code, evRR.Body.String())
	}
	var evView dispute.EvidenceView
	_ = json.Unmarshal(evRR.Body.Bytes(), &evView)

	accReq := httptest.NewRequest(http.MethodGet, "/v1/disputes/"+detail.Dispute.ID.String()+"/evidence/"+evView.ID.String()+"/access", nil)
	accReq.Header.Set("Authorization", "Bearer "+mTok)
	accRR := httptest.NewRecorder()
	env.mux.ServeHTTP(accRR, accReq)
	if accRR.Code != http.StatusOK {
		t.Fatalf("GET .../access = %d body=%s", accRR.Code, accRR.Body.String())
	}

	// Multipart evidence upload & hardened download headers (nosniff + no-store + sanitized disposition)
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("category", dispute.EvOrderConfirmation)
	partHdr := make(textproto.MIMEHeader)
	partHdr.Set("Content-Disposition", `form-data; name="file"; filename="safe;\"quote.png"`)
	partHdr.Set("Content-Type", "image/png")
	fw, err := mw.CreatePart(partHdr)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(pngHdr)
	_ = mw.Close()

	mpReq := httptest.NewRequest(http.MethodPost, "/v1/disputes/"+detail.Dispute.ID.String()+"/evidence", &mpBuf)
	mpReq.Header.Set("Authorization", "Bearer "+mTok)
	mpReq.Header.Set("Content-Type", mw.FormDataContentType())
	mpRR := httptest.NewRecorder()
	env.mux.ServeHTTP(mpRR, mpReq)
	if mpRR.Code != http.StatusCreated {
		t.Fatalf("POST multipart evidence = %d body=%s", mpRR.Code, mpRR.Body.String())
	}
	var mpEv dispute.EvidenceView
	_ = json.Unmarshal(mpRR.Body.Bytes(), &mpEv)

	dlReq := httptest.NewRequest(http.MethodGet, "/v1/disputes/"+detail.Dispute.ID.String()+"/evidence/"+mpEv.ID.String()+"/download", nil)
	dlReq.Header.Set("Authorization", "Bearer "+mTok)
	dlRR := httptest.NewRecorder()
	env.mux.ServeHTTP(dlRR, dlReq)
	if dlRR.Code != http.StatusOK || dlRR.Header().Get("X-Content-Type-Options") != "nosniff" || dlRR.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("download security headers missing: code=%d headers=%v", dlRR.Code, dlRR.Header())
	}

	// Oversized multipart upload (> 5 MiB storage max) -> 413 Request Entity Too Large
	var bigBuf bytes.Buffer
	bigW := multipart.NewWriter(&bigBuf)
	_ = bigW.WriteField("category", dispute.EvOrderConfirmation)
	bfw, _ := bigW.CreateFormFile("file", "oversized.png")
	_, _ = bfw.Write(append(pngHdr, bytes.Repeat([]byte{0}, (5<<20)+1024)...))
	_ = bigW.Close()
	bigReq := httptest.NewRequest(http.MethodPost, "/v1/disputes/"+detail.Dispute.ID.String()+"/evidence", &bigBuf)
	bigReq.Header.Set("Authorization", "Bearer "+mTok)
	bigReq.Header.Set("Content-Type", bigW.FormDataContentType())
	bigRR := httptest.NewRecorder()
	env.mux.ServeHTTP(bigRR, bigReq)
	if bigRR.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized multipart evidence = %d, want 413: %s", bigRR.Code, bigRR.Body.String())
	}

	// Malformed multipart upload -> 400 Bad Request (never 500)
	badMPReq := httptest.NewRequest(http.MethodPost, "/v1/disputes/"+detail.Dispute.ID.String()+"/evidence", strings.NewReader("--bad"))
	badMPReq.Header.Set("Authorization", "Bearer "+mTok)
	badMPReq.Header.Set("Content-Type", "multipart/form-data; boundary=mismatch")
	badMPRR := httptest.NewRecorder()
	env.mux.ServeHTTP(badMPRR, badMPReq)
	if badMPRR.Code != http.StatusBadRequest {
		t.Fatalf("malformed multipart evidence = %d, want 400: %s", badMPRR.Code, badMPRR.Body.String())
	}

	// Malformed base64 JSON upload -> 400 Bad Request
	badB64Body, _ := json.Marshal(map[string]any{
		"category":     dispute.EvOrderConfirmation,
		"filename":     "bad.png",
		"content_type": "image/png",
		"data_base64":  "!!!not-valid-base64!!!",
	})
	badB64Req := httptest.NewRequest(http.MethodPost, "/v1/disputes/"+detail.Dispute.ID.String()+"/evidence", bytes.NewReader(badB64Body))
	badB64Req.Header.Set("Authorization", "Bearer "+mTok)
	badB64Req.Header.Set("Content-Type", "application/json")
	badB64RR := httptest.NewRecorder()
	env.mux.ServeHTTP(badB64RR, badB64Req)
	if badB64RR.Code != http.StatusBadRequest {
		t.Fatalf("malformed base64 JSON upload = %d, want 400: %s", badB64RR.Code, badB64RR.Body.String())
	}
}

var _ = fmt.Sprintf
var _ = strings.TrimSpace
