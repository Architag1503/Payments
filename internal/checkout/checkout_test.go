package checkout_test

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fiston-user/payments/internal/auth"
	"github.com/fiston-user/payments/internal/checkout"
	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/fiston-user/payments/internal/platform/postgres"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/provider/sandbox"
	"github.com/fiston-user/payments/internal/wallet"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type testEnv struct {
	pool     *pgxpool.Pool
	store    *wallet.Store
	wSvc     *wallet.Service
	svc      *checkout.Service
	sandbox  *sandbox.Provider
	signer   *auth.Signer
	verifier *authn.Verifier
	mux      http.Handler
}

func newEnv(t *testing.T) *testEnv {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test requires Docker Postgres")
	}
	pool, err := postgres.NewPool(t.Context(), postgresURL, 8)
	if err != nil {
		t.Fatalf("connect wallet postgres: %v", err)
	}
	t.Cleanup(pool.Close)

	store := wallet.NewStore(pool)
	wSvc := wallet.NewService(store)
	keys := idempotency.NewStore(pool, nil)
	sbx := sandbox.New(sandbox.Config{TimeoutDelay: 80 * time.Millisecond})
	reg := provider.NewRegistry(sbx)

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signer := auth.NewSigner(priv, 15*time.Minute)
	verifier := authn.NewVerifier(pub)

	svc := checkout.NewService(checkout.Config{
		WalletStore:    store,
		WalletService:  wSvc,
		Keys:           keys,
		Providers:      reg,
		PublicBaseURL:  "http://localhost:8080",
		SessionTTL:     30 * time.Minute,
		ProviderPolicy: provider.Policy{Timeout: 30 * time.Millisecond, MaxAttempts: 2, BaseBackoff: 5 * time.Millisecond},
		CSRFKey:        []byte("test-csrf-secret-key-0123456789"),
		Logger:         slog.New(slog.DiscardHandler),
	})

	h := checkout.NewHandler(svc, verifier)
	root := http.NewServeMux()
	api := http.NewServeMux()
	h.RegisterAuthenticated(api)
	root.Handle("/v1/", verifier.Require(api))
	h.RegisterPublicCheckout(root)

	return &testEnv{
		pool:     pool,
		store:    store,
		wSvc:     wSvc,
		svc:      svc,
		sandbox:  sbx,
		signer:   signer,
		verifier: verifier,
		mux:      root,
	}
}

func (e *testEnv) createFundedUser(t *testing.T, currency string, depositMinor int64) (uuid.UUID, uuid.UUID, string) {
	t.Helper()
	uid := uuid.New()
	w, err := e.wSvc.CreateWallet(t.Context(), uid.String(), currency)
	if err != nil {
		t.Fatalf("CreateWallet %s: %v", currency, err)
	}
	if depositMinor > 0 {
		if _, err := e.wSvc.Deposit(t.Context(), w.ID, wallet.Money{Amount: depositMinor, Currency: currency}); err != nil {
			t.Fatalf("Deposit %d %s: %v", depositMinor, currency, err)
		}
	}
	tok, err := e.signer.Issue(uid, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return uid, w.ID, tok
}

func (e *testEnv) balanceOf(t *testing.T, walletID uuid.UUID) int64 {
	t.Helper()
	b, err := e.wSvc.Balance(t.Context(), walletID)
	if err != nil {
		t.Fatalf("Balance %s: %v", walletID, err)
	}
	return b.Balance
}

func TestPaymentLinkINRAndAtomicWalletCheckout(t *testing.T) {
	t.Parallel()
	env := newEnv(t)

	merchantID, merchantWalletID, merchantTok := env.createFundedUser(t, "INR", 0)
	customerID, customerWalletID, _ := env.createFundedUser(t, "INR", 500_000) // INR 5,000.00
	otherMerchantID, _, otherTok := env.createFundedUser(t, "INR", 0)
	_ = otherMerchantID

	// 1. Create INR 2,500.00 Payment Link via HTTP API + Idempotency-Key.
	srv := httptest.NewServer(env.mux)
	defer srv.Close()

	body := `{"amount":250000,"currency":"INR","title":"Pro Plan","description":"Annual subscription <script>alert(1)</script>","reusable":false}`
	idem := uuid.NewString()
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/payment-links", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+merchantTok)
	req.Header.Set("Idempotency-Key", idem)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create link status = %d, want 201: %s", resp.StatusCode, raw)
	}
	var link checkout.PaymentLink
	if err := json.Unmarshal(raw, &link); err != nil {
		t.Fatal(err)
	}
	if link.Amount != 250000 || link.Currency != "INR" || !strings.HasPrefix(link.PublicID, "pl_") {
		t.Fatalf("unexpected link: %+v", link)
	}

	// Idempotency replay returns identical link with Idempotent-Replayed header.
	req2, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/payment-links", strings.NewReader(body))
	req2.Header.Set("Authorization", "Bearer "+merchantTok)
	req2.Header.Set("Idempotency-Key", idem)
	req2.Header.Set("Content-Type", "application/json")
	resp2, _ := http.DefaultClient.Do(req2)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusCreated || resp2.Header.Get(idempotency.ReplayedHeader) != "true" {
		t.Fatalf("expected idempotent replay, got status=%d header=%q", resp2.StatusCode, resp2.Header.Get(idempotency.ReplayedHeader))
	}

	// Cross-tenant isolation: another merchant sees 404.
	reqOther, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/payment-links/"+link.ID.String(), nil)
	reqOther.Header.Set("Authorization", "Bearer "+otherTok)
	respOther, _ := http.DefaultClient.Do(reqOther)
	respOther.Body.Close()
	if respOther.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-tenant GET payment link = %d, want 404", respOther.StatusCode)
	}

	// 2. Customer creates checkout session via public_id; DB stores only hash, never raw token.
	created, replayed, err := env.svc.CreateCheckoutSession(t.Context(), nil, "sess-key-1", checkout.CreateSessionInput{
		PaymentLinkPublicID: link.PublicID,
		CustomerEmail:       "buyer@example.com",
	})
	if err != nil || replayed || !strings.HasPrefix(created.SessionToken, "cs_") {
		t.Fatalf("CreateCheckoutSession: err=%v replayed=%v", err, replayed)
	}
	var dbTokenHash string
	if err := env.pool.QueryRow(t.Context(), `SELECT token_hash FROM checkout_sessions WHERE id = $1`, created.Session.ID).Scan(&dbTokenHash); err != nil {
		t.Fatal(err)
	}
	if dbTokenHash == created.SessionToken || len(dbTokenHash) != 64 {
		t.Fatalf("session token stored improperly in DB: len=%d", len(dbTokenHash))
	}

	// Anonymous session creation via internal UUID must fail (enumeration protection).
	if _, _, err := env.svc.CreateCheckoutSession(t.Context(), nil, "", checkout.CreateSessionInput{
		PaymentLinkID: &link.ID,
	}); !errors.Is(err, checkout.ErrPaymentLinkNotFound) {
		t.Fatalf("anonymous UUID session creation = %v, want ErrPaymentLinkNotFound", err)
	}

	// 3. Hosted checkout HTML escapes XSS payloads and hides card PAN/CVV fields.
	htmlResp, err := http.Get(srv.URL + "/checkout/" + created.SessionToken)
	if err != nil {
		t.Fatal(err)
	}
	htmlBytes, _ := io.ReadAll(htmlResp.Body)
	htmlResp.Body.Close()
	htmlBody := string(htmlBytes)
	if htmlResp.StatusCode != http.StatusOK || !strings.Contains(htmlBody, "2500.00 INR") || strings.Contains(htmlBody, "<script>alert(1)</script>") {
		t.Fatalf("unexpected hosted checkout HTML: status=%d hasXSS=%v", htmlResp.StatusCode, strings.Contains(htmlBody, "<script>alert(1)</script>"))
	}

	// 4. Reject wallet payment without customer JWT.
	if _, _, err := env.svc.PaySession(t.Context(), nil, created.Session.ID, "pay-no-auth", checkout.PaySessionInput{
		PaymentMethod: checkout.MethodPaynestWallet,
		WalletID:      &customerWalletID,
	}); err == nil {
		t.Fatal("expected unauthenticated error for paynest_wallet without customer JWT")
	}

	// 5. Execute atomic Paynest Wallet payment.
	payIdem := "pay-wallet-1"
	p, replayed, err := env.svc.PaySession(t.Context(), &customerID, created.Session.ID, payIdem, checkout.PaySessionInput{
		PaymentMethod: checkout.MethodPaynestWallet,
		WalletID:      &customerWalletID,
	})
	if err != nil || replayed || p.Status != string(checkout.StateSucceeded) || p.InternalTransactionID == nil {
		t.Fatalf("wallet pay failed: p=%+v replayed=%v err=%v", p, replayed, err)
	}
	if got := env.balanceOf(t, customerWalletID); got != 250_000 {
		t.Fatalf("customer wallet balance = %d, want 250000", got)
	}
	if got := env.balanceOf(t, merchantWalletID); got != 250_000 {
		t.Fatalf("merchant wallet balance = %d, want 250000", got)
	}

	// Duplicate retry with same Idempotency-Key replays exact response with zero extra debit.
	pReplay, replayed, err := env.svc.PaySession(t.Context(), &customerID, created.Session.ID, payIdem, checkout.PaySessionInput{
		PaymentMethod: checkout.MethodPaynestWallet,
		WalletID:      &customerWalletID,
	})
	if err != nil || !replayed || pReplay.ID != p.ID || env.balanceOf(t, customerWalletID) != 250_000 {
		t.Fatalf("wallet idempotent replay failed: p=%+v replayed=%v err=%v", pReplay, replayed, err)
	}

	// Single-use link is now completed and rejects new sessions.
	updatedLink, err := env.svc.GetPaymentLink(t.Context(), merchantID, link.ID)
	if err != nil || updatedLink.Status != string(checkout.LinkCompleted) {
		t.Fatalf("expected single-use link completed, got %+v err=%v", updatedLink, err)
	}
	if _, _, err := env.svc.CreateCheckoutSession(t.Context(), nil, "", checkout.CreateSessionInput{
		PaymentLinkPublicID: link.PublicID,
	}); !errors.Is(err, checkout.ErrPaymentLinkInactive) {
		t.Fatalf("expected ErrPaymentLinkInactive on completed link, got %v", err)
	}

	// 6. Verify ledger & checkout reconciliation pass with zero discrepancies.
	rec, err := env.store.Reconcile(t.Context())
	if err != nil || len(rec.Discrepancies) > 0 {
		t.Fatalf("Reconcile discrepancies: %+v err=%v", rec.Discrepancies, err)
	}

	// 7. Verify Merchant Analytics SQL aggregation & CSV report export.
	report, err := env.svc.GetMerchantAnalytics(t.Context(), merchantID, nil, nil)
	if err != nil || report.Counts.SucceededCount != 1 || len(report.Currencies) != 1 || report.Currencies[0].SucceededVolume != 250_000 {
		t.Fatalf("analytics mismatch: %+v err=%v", report, err)
	}
	var csvBuf bytes.Buffer
	if err := env.svc.ExportPaymentsCSV(t.Context(), &csvBuf, merchantID, checkout.PaymentsFilter{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(csvBuf.String(), p.ID.String()) || !strings.Contains(csvBuf.String(), "2500.00") {
		t.Fatalf("CSV report missing payment row: %s", csvBuf.String())
	}
}

func TestWalletCheckoutConcurrencyAndFailureSafety(t *testing.T) {
	t.Parallel()
	env := newEnv(t)

	merchantID, merchantWalletID, _ := env.createFundedUser(t, "INR", 0)
	customerID, customerWalletID, _ := env.createFundedUser(t, "INR", 250_000) // enough for ONE 2500 INR payment

	link, _, err := env.svc.CreatePaymentLink(t.Context(), merchantID, uuid.NewString(), checkout.CreatePaymentLinkInput{
		Amount:      250_000,
		Currency:    "INR",
		Description: "Reusable link race test",
		Reusable:    true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Open 5 distinct sessions against the reusable link and pay concurrently.
	sessions := make([]checkout.CheckoutSessionCreated, 5)
	for i := range 5 {
		s, _, err := env.svc.CreateCheckoutSession(t.Context(), nil, "", checkout.CreateSessionInput{PaymentLinkPublicID: link.PublicID})
		if err != nil {
			t.Fatal(err)
		}
		sessions[i] = s
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make([]error, 5)
	for i := range 5 {
		wg.Go(func() {
			<-start
			_, _, errs[i] = env.svc.PaySession(t.Context(), &customerID, sessions[i].Session.ID, uuid.NewString(), checkout.PaySessionInput{
				PaymentMethod: checkout.MethodPaynestWallet,
				WalletID:      &customerWalletID,
			})
		})
	}
	close(start)
	wg.Wait()

	var succeeded, insufficient int
	for _, e := range errs {
		switch {
		case e == nil:
			succeeded++
		case errors.Is(e, wallet.ErrInsufficientFunds):
			insufficient++
		default:
			t.Fatalf("unexpected concurrent pay error: %v", e)
		}
	}
	if succeeded != 1 || insufficient != 4 {
		t.Fatalf("concurrency race: succeeded=%d insufficient=%d, want 1 and 4", succeeded, insufficient)
	}
	if env.balanceOf(t, customerWalletID) != 0 || env.balanceOf(t, merchantWalletID) != 250_000 {
		t.Fatalf("final balances wrong: customer=%d merchant=%d", env.balanceOf(t, customerWalletID), env.balanceOf(t, merchantWalletID))
	}

	// Frozen wallet, currency mismatch, and unauthorized wallet reject cleanly without moving money.
	usdWallet, err := env.wSvc.CreateWallet(t.Context(), customerID.String(), "USD")
	if err != nil {
		t.Fatal(err)
	}
	sBad, _, _ := env.svc.CreateCheckoutSession(t.Context(), nil, "", checkout.CreateSessionInput{PaymentLinkPublicID: link.PublicID})
	if _, _, err := env.svc.PaySession(t.Context(), &customerID, sBad.Session.ID, uuid.NewString(), checkout.PaySessionInput{
		PaymentMethod: checkout.MethodPaynestWallet,
		WalletID:      &usdWallet.ID,
	}); !errors.Is(err, wallet.ErrCurrencyMismatch) {
		t.Fatalf("expected ErrCurrencyMismatch for USD wallet on INR link, got %v", err)
	}
	_, foreignINRWallet, _ := env.createFundedUser(t, "INR", 500_000)
	if _, _, err := env.svc.PaySession(t.Context(), &customerID, sBad.Session.ID, uuid.NewString(), checkout.PaySessionInput{
		PaymentMethod: checkout.MethodPaynestWallet,
		WalletID:      &foreignINRWallet,
	}); !errors.Is(err, wallet.ErrWalletNotFound) {
		t.Fatalf("expected ErrWalletNotFound for another user's INR wallet, got %v", err)
	}
	if _, err := env.pool.Exec(t.Context(), `UPDATE accounts SET frozen = true WHERE id = $1`, customerWalletID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.svc.PaySession(t.Context(), &customerID, sBad.Session.ID, uuid.NewString(), checkout.PaySessionInput{
		PaymentMethod: checkout.MethodPaynestWallet,
		WalletID:      &customerWalletID,
	}); !errors.Is(err, wallet.ErrWalletFrozen) {
		t.Fatalf("expected ErrWalletFrozen for frozen wallet, got %v", err)
	}

	rec, err := env.store.Reconcile(t.Context())
	if err != nil || len(rec.Discrepancies) > 0 {
		t.Fatalf("post-concurrency Reconcile failed: %+v err=%v", rec.Discrepancies, err)
	}
}

func TestSandboxProviderLifecycleCallbacksAndExpiration(t *testing.T) {
	t.Parallel()
	env := newEnv(t)

	merchantID, merchantWalletID, _ := env.createFundedUser(t, "INR", 0)
	link, _, err := env.svc.CreatePaymentLink(t.Context(), merchantID, uuid.NewString(), checkout.CreatePaymentLinkInput{
		Amount:      250_000,
		Currency:    "INR",
		Description: "Sandbox checkout link",
		Reusable:    true,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Timeout simulation records 2 attempts and marks FAILED.
	sessTimeout, _, _ := env.svc.CreateCheckoutSession(t.Context(), nil, "", checkout.CreateSessionInput{PaymentLinkPublicID: link.PublicID})
	pTO, _, err := env.svc.PaySession(t.Context(), nil, sessTimeout.Session.ID, uuid.NewString(), checkout.PaySessionInput{
		PaymentMethod: sandbox.MethodCard,
		Scenario:      sandbox.ScenarioTimeout,
	})
	if err != nil || pTO.Status != string(checkout.StateFailed) || pTO.FailureCode != "sandbox_timeout" {
		t.Fatalf("timeout scenario: %+v err=%v", pTO, err)
	}
	detailTO, err := env.svc.GetPaymentDetail(t.Context(), merchantID, pTO.ID)
	if err != nil || len(detailTO.Attempts) != 2 {
		t.Fatalf("expected 2 timeout provider attempts, got %+v err=%v", detailTO.Attempts, err)
	}

	// 2. Pending sandbox -> amount mismatch webhook ignored -> valid succeeded callback -> duplicate/late failed ignored!
	sessPend, _, _ := env.svc.CreateCheckoutSession(t.Context(), nil, "", checkout.CreateSessionInput{PaymentLinkPublicID: link.PublicID})
	pPend, _, err := env.svc.PaySession(t.Context(), nil, sessPend.Session.ID, uuid.NewString(), checkout.PaySessionInput{
		PaymentMethod: sandbox.MethodUPI,
		Scenario:      sandbox.ScenarioPending,
	})
	if err != nil || pPend.Status != string(checkout.StatePending) || pPend.ProviderReference == "" {
		t.Fatalf("pending scenario: %+v err=%v", pPend, err)
	}
	if env.balanceOf(t, merchantWalletID) != 0 {
		t.Fatalf("merchant credited prematurely while PENDING!")
	}

	// Amount mismatch callback must not settle.
	if err := env.svc.HandleProviderEvent(t.Context(), provider.WebhookEvent{
		Provider:          sandbox.ProviderName,
		EventID:           "evt-mismatch",
		EventType:         "payment.succeeded",
		ProviderReference: pPend.ProviderReference,
		Status:            provider.StatusSucceeded,
		Amount:            100,
		Currency:          "INR",
	}); !errors.Is(err, checkout.ErrAmountMismatch) {
		t.Fatalf("expected ErrAmountMismatch, got %v", err)
	}

	// Valid succeeded callback settles atomically.
	if err := env.svc.HandleProviderEvent(t.Context(), provider.WebhookEvent{
		Provider:          sandbox.ProviderName,
		EventID:           "evt-ok-1",
		EventType:         "payment.succeeded",
		ProviderReference: pPend.ProviderReference,
		Status:            provider.StatusSucceeded,
		Amount:            250_000,
		Currency:          "INR",
	}); err != nil {
		t.Fatalf("HandleProviderEvent succeeded: %v", err)
	}
	if env.balanceOf(t, merchantWalletID) != 250_000 {
		t.Fatalf("merchant balance = %d, want 250000", env.balanceOf(t, merchantWalletID))
	}

	// Late conflicting failure callback cannot reverse terminal SUCCEEDED.
	if err := env.svc.HandleProviderEvent(t.Context(), provider.WebhookEvent{
		Provider:          sandbox.ProviderName,
		EventID:           "evt-late-fail",
		EventType:         "payment.failed",
		ProviderReference: pPend.ProviderReference,
		Status:            provider.StatusFailed,
		FailureCode:       "late_failure",
		FailureReason:     "delayed network glitch",
	}); err != nil {
		t.Fatalf("late conflicting callback returned err: %v", err)
	}
	finalDetail, _ := env.svc.GetPaymentDetail(t.Context(), merchantID, pPend.ID)
	if finalDetail.Payment.Status != string(checkout.StateSucceeded) || env.balanceOf(t, merchantWalletID) != 250_000 {
		t.Fatalf("terminal state overwritten or balance changed: %+v", finalDetail.Payment)
	}

	// 3. Expiration sweep transitions overdue payment link.
	if _, err := env.pool.Exec(t.Context(), `UPDATE payment_links SET expires_at = now() - interval '1 minute' WHERE id = $1`, link.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.ExpirationJob(slog.New(slog.DiscardHandler))(t.Context()); err != nil {
		t.Fatal(err)
	}
	expiredLink, err := env.svc.GetPaymentLink(t.Context(), merchantID, link.ID)
	if err != nil || expiredLink.Status != string(checkout.LinkExpired) {
		t.Fatalf("expected expired link after job, got %+v err=%v", expiredLink, err)
	}

	rec, err := env.store.Reconcile(t.Context())
	if err != nil || len(rec.Discrepancies) > 0 {
		t.Fatalf("Reconcile failed: %+v err=%v", rec.Discrepancies, err)
	}
}
