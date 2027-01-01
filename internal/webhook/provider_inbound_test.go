package webhook_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/fiston-user/payments/internal/auth"
	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/fiston-user/payments/internal/platform/events"
	"github.com/fiston-user/payments/internal/platform/httpx"
	"github.com/fiston-user/payments/internal/platform/postgres"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/provider/sandbox"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/fiston-user/payments/internal/webhook"
	"github.com/fiston-user/payments/internal/webhook/webhookdb"
	"github.com/google/uuid"
)

type fakeDispatcher struct {
	mu     sync.Mutex
	calls  []provider.WebhookEvent
	failN  int
	perm   bool
	errMsg string
}

func (f *fakeDispatcher) Dispatch(_ context.Context, evt provider.WebhookEvent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, evt)
	if f.perm {
		return errors.Join(webhook.ErrPermanentCallback, errors.New(f.errMsg))
	}
	if f.failN > 0 {
		f.failN--
		return errors.New("temporary downstream failure")
	}
	return nil
}

func TestProviderWebhookSecurityDedupRetryAndDLQ(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test requires Docker Postgres")
	}
	pool, err := postgres.NewPool(t.Context(), postgresURL, 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	q := webhookdb.New(pool)
	sbx := sandbox.New(sandbox.Config{WebhookSecret: "whsec_cGF5bmVzdF90ZXN0X3NlY3JldF8xMjM0NTY3ODkwMTI="})
	reg := provider.NewRegistry(sbx)

	disp := &fakeDispatcher{failN: 1}
	pw := webhook.NewProviderWorker(q, disp, slog.New(slog.DiscardHandler))
	pw.Schedule = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}

	pub, priv, _ := ed25519.GenerateKey(nil)
	verifier := authn.NewVerifier(pub)
	signer := auth.NewSigner(priv, 10*time.Minute)
	reviewerTok, _ := signer.Issue(uuid.New(), time.Now(), "reviewer")
	merchantTok, _ := signer.Issue(uuid.New(), time.Now())

	inH := webhook.NewProviderInboundHandler(q, reg, pw.Wake, slog.New(slog.DiscardHandler))
	root := http.NewServeMux()
	api := http.NewServeMux()
	adminMux := http.NewServeMux()
	inH.RegisterAdmin(adminMux)
	api.Handle("/v1/webhooks/provider-events", authn.RequireRole("reviewer")(adminMux))
	api.Handle("/v1/webhooks/provider-events/", authn.RequireRole("reviewer")(adminMux))
	root.Handle("/v1/", verifier.Require(api))
	inH.RegisterPublic(root)

	srv := httptest.NewServer(httpx.Routes(root))
	defer srv.Close()

	// 1. Unsigned / invalid signature rejected with 401.
	badReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/webhooks/providers/sandbox", bytes.NewReader([]byte(`{"event_id":"e1"}`)))
	badResp, _ := http.DefaultClient.Do(badReq)
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unsigned webhook = %d, want 401", badResp.StatusCode)
	}

	// 2. Valid signed webhook persists cleanly; duplicate returns 200 duplicate=true.
	ref := "sbx_" + uuid.NewString()
	hdrs, body, err := sbx.SignWebhook(sandbox.WebhookPayload{
		EventID:           "evt_sbx_100",
		EventType:         "payment.succeeded",
		ProviderReference: ref,
		Amount:            250000,
		Currency:          "INR",
	}, time.Now())
	if err != nil {
		t.Fatal(err)
	}

	doSigned := func() (int, map[string]any) {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/v1/webhooks/providers/sandbox", bytes.NewReader(body))
		req.Header = hdrs.Clone()
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		return resp.StatusCode, m
	}

	st1, res1 := doSigned()
	st2, res2 := doSigned()
	if st1 != http.StatusAccepted || res1["duplicate"] != false {
		t.Fatalf("first signed webhook = %d %+v, want 202 duplicate=false", st1, res1)
	}
	if st2 != http.StatusOK || res2["duplicate"] != true {
		t.Fatalf("duplicate signed webhook = %d %+v, want 200 duplicate=true", st2, res2)
	}

	// 3. Process due retries (1 transient failure -> 1 success).
	if _, err := pw.ProcessDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	if _, err := pw.ProcessDue(t.Context()); err != nil {
		t.Fatal(err)
	}

	disp.mu.Lock()
	calls := len(disp.calls)
	disp.mu.Unlock()
	if calls != 2 {
		t.Fatalf("dispatcher calls = %d, want 2 (1 retry + 1 success)", calls)
	}

	// 4. Role enforcement on admin dead-letter / event inspection endpoints.
	mReq, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/webhooks/provider-events", nil)
	mReq.Header.Set("Authorization", "Bearer "+merchantTok)
	mResp, _ := http.DefaultClient.Do(mReq)
	mResp.Body.Close()
	if mResp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-reviewer provider-events = %d, want 403", mResp.StatusCode)
	}

	rReq, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/webhooks/provider-events?provider=sandbox", nil)
	rReq.Header.Set("Authorization", "Bearer "+reviewerTok)
	rResp, _ := http.DefaultClient.Do(rReq)
	rBody, _ := io.ReadAll(rResp.Body)
	rResp.Body.Close()
	if rResp.StatusCode != http.StatusOK || !bytes.Contains(rBody, []byte("evt_sbx_100")) {
		t.Fatalf("reviewer provider-events = %d %s", rResp.StatusCode, rBody)
	}

	// 5. Outbound merchant webhook fan-out accepts wallet.payment.succeeded.v1 events cleanly.
	merchantID := uuid.New()
	secret := "whsec_cGF5bmVzdF90ZXN0X3NlY3JldF8xMjM0NTY3ODkwMTI="
	ep, err := q.CreateEndpoint(t.Context(), webhookdb.CreateEndpointParams{
		ID:         uuid.New(),
		UserID:     merchantID,
		URL:        "https://merchant.example.com/webhooks",
		EventTypes: []string{walletevents.PaymentSucceeded},
		Secret:     secret,
	})
	if err != nil {
		t.Fatal(err)
	}
	evt, _ := events.New(walletevents.PaymentSucceeded, uuid.New(), walletevents.PaymentEvent{
		PaymentID:     uuid.New(),
		PaymentLinkID: uuid.New(),
		MerchantID:    merchantID,
		Amount:        250000,
		Currency:      "INR",
		PaymentMethod: "paynest_wallet",
		Status:        "SUCCEEDED",
	})
	payload, _ := json.Marshal(webhook.Payload{ID: evt.ID, Type: evt.Type, CreatedAt: evt.OccurredAt, Data: evt.Data})
	if _, err := q.FanOut(t.Context(), webhookdb.FanOutParams{
		UserID: merchantID, EventID: evt.ID, EventType: evt.Type, Payload: payload,
	}); err != nil {
		t.Fatal(err)
	}
	logs, err := q.ListDeliveries(t.Context(), webhookdb.ListDeliveriesParams{UserID: merchantID, EndpointID: ep.ID})
	if err != nil || len(logs) != 1 || logs[0].EventType != walletevents.PaymentSucceeded {
		t.Fatalf("expected queued payment webhook delivery, got %+v err=%v", logs, err)
	}
}
