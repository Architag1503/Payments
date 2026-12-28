package sandbox_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/provider/sandbox"
	"github.com/fiston-user/payments/internal/webhook/signature"
	"github.com/google/uuid"
)

func TestSandboxDeterministicScenariosAndWebhookVerification(t *testing.T) {
	p := sandbox.New(sandbox.Config{})
	reg := provider.NewRegistry(p)

	resolved, err := reg.ResolveMethod(sandbox.MethodCard, "INR")
	if err != nil || resolved.Name() != sandbox.ProviderName {
		t.Fatalf("ResolveMethod: %v", err)
	}
	if _, err := reg.ResolveMethod(sandbox.MethodUPI, "XXX"); !errors.Is(err, provider.ErrUnsupportedCurrency) {
		t.Fatalf("expected ErrUnsupportedCurrency, got %v", err)
	}

	// Success
	resOK, err := p.CreateCheckoutSession(t.Context(), provider.CreateCheckoutRequest{
		PaymentID: uuid.New(), Amount: 250000, Currency: "INR", PaymentMethod: sandbox.MethodCard, Scenario: sandbox.ScenarioSuccess,
	})
	if err != nil || resOK.Status != provider.StatusSucceeded {
		t.Fatalf("success scenario: %+v err=%v", resOK, err)
	}

	// Fail
	resFail, err := p.CreateCheckoutSession(t.Context(), provider.CreateCheckoutRequest{
		PaymentID: uuid.New(), Amount: 250000, Currency: "INR", PaymentMethod: sandbox.MethodUPI, Scenario: sandbox.ScenarioFail,
	})
	if err != nil || resFail.Status != provider.StatusFailed || resFail.FailureCode != "sandbox_declined" {
		t.Fatalf("fail scenario: %+v err=%v", resFail, err)
	}

	// Pending -> delayed webhook callback
	resPend, err := p.CreateCheckoutSession(t.Context(), provider.CreateCheckoutRequest{
		PaymentID: uuid.New(), Amount: 250000, Currency: "INR", PaymentMethod: sandbox.MethodCard, Scenario: sandbox.ScenarioPending,
	})
	if err != nil || resPend.Status != provider.StatusPending || resPend.ActionURL == "" {
		t.Fatalf("pending scenario: %+v err=%v", resPend, err)
	}

	now := time.Now()
	hdrs, body, err := p.SignWebhook(sandbox.WebhookPayload{
		EventID:           "evt_1",
		EventType:         "payment.succeeded",
		ProviderReference: resPend.ProviderReference,
		Amount:            250000,
		Currency:          "INR",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	evt, err := p.VerifyWebhookSignature(hdrs, body, now)
	if err != nil || evt.Status != provider.StatusSucceeded || evt.ProviderReference != resPend.ProviderReference {
		t.Fatalf("VerifyWebhookSignature: %+v err=%v", evt, err)
	}

	// Invalid signature must fail
	tampered := append([]byte(nil), body...)
	tampered[len(tampered)-2] = 'X'
	if _, err := p.VerifyWebhookSignature(hdrs, tampered, now); !errors.Is(err, provider.ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature, got %v", err)
	}

	// Expired timestamp must fail
	hdrOld, bodyOld, _ := p.SignWebhook(sandbox.WebhookPayload{
		EventID: "evt_old", EventType: "payment.succeeded", ProviderReference: resPend.ProviderReference,
	}, now.Add(-signature.Tolerance-time.Minute))
	if _, err := p.VerifyWebhookSignature(hdrOld, bodyOld, now); !errors.Is(err, provider.ErrReplayTimestamp) {
		t.Fatalf("expected ErrReplayTimestamp, got %v", err)
	}

	// Timeout policy retry tracking
	var attempts []provider.AttemptRecord
	_, err = provider.ExecuteWithPolicy(
		t.Context(),
		provider.Policy{Timeout: 50 * time.Millisecond, MaxAttempts: 2, BaseBackoff: 5 * time.Millisecond},
		func(r provider.AttemptRecord) { attempts = append(attempts, r) },
		func(r provider.CheckoutResult) (string, string) { return r.ProviderReference, "pending" },
		func(ctx context.Context) (provider.CheckoutResult, error) {
			return p.CreateCheckoutSession(ctx, provider.CreateCheckoutRequest{
				PaymentID: uuid.New(), Amount: 1000, Currency: "INR", Scenario: sandbox.ScenarioTimeout,
			})
		},
	)
	if !provider.IsRetryable(err) || len(attempts) != 2 {
		t.Fatalf("expected retryable timeout with 2 attempts, got err=%v attempts=%d", err, len(attempts))
	}
}
