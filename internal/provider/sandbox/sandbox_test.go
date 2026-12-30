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

func TestProviderCapabilitiesRegistryAndOutcomeClassification(t *testing.T) {
	sbxA := sandbox.New(sandbox.Config{
		Name:              "sandbox_a",
		Currencies:        []string{"INR", "USD"},
		Methods:           []string{"card", "upi"},
		Regions:           []string{"IN"},
		MinAmount:         100,
		MaxAmount:         500_000,
		Priority:          1,
		SupportsRefunds:   true,
		SupportsCapture:   true,
		SupportsRecurring: false,
	})
	sbxB := sandbox.New(sandbox.Config{
		Name:       "sandbox_b",
		Currencies: []string{"USD", "EUR"},
		Methods:    []string{"card"},
		Regions:    []string{"US", "EU"},
		Priority:   2,
	})

	reg := provider.NewRegistry(sbxA)
	if err := reg.RegisterStrict(sbxA); !errors.Is(err, provider.ErrDuplicateProvider) {
		t.Fatalf("expected ErrDuplicateProvider on duplicate registration, got %v", err)
	}
	if err := reg.RegisterStrict(sbxB); err != nil {
		t.Fatalf("RegisterStrict sbxB: %v", err)
	}

	capsA, err := reg.CapabilitiesFor(t.Context(), "sandbox_a")
	if err != nil {
		t.Fatal(err)
	}
	if err := capsA.ValidateEligibility(provider.EligibilityCheck{
		Method: "card", Currency: "INR", Region: "IN", Amount: 250_000, Environment: provider.EnvironmentSandbox,
	}); err != nil {
		t.Fatalf("expected eligible for IN/INR/card: %v", err)
	}
	if err := capsA.ValidateEligibility(provider.EligibilityCheck{
		Method: "card", Currency: "INR", Region: "US", Amount: 250_000, Environment: provider.EnvironmentSandbox,
	}); !errors.Is(err, provider.ErrUnsupportedRegion) {
		t.Fatalf("expected ErrUnsupportedRegion for US on IN provider, got %v", err)
	}
	if err := capsA.ValidateEligibility(provider.EligibilityCheck{
		Method: "card", Currency: "INR", Region: "IN", Amount: 10, Environment: provider.EnvironmentSandbox,
	}); !errors.Is(err, provider.ErrAmountOutOfBounds) {
		t.Fatalf("expected ErrAmountOutOfBounds, got %v", err)
	}

	// Disabling highest-priority provider falls back ResolveMethod to sbxB for USD/card.
	if err := reg.SetEnabled("sandbox_a", false); err != nil {
		t.Fatal(err)
	}
	p, err := reg.ResolveMethod("card", "USD")
	if err != nil || p.Name() != "sandbox_b" {
		t.Fatalf("expected fallback to sandbox_b when sandbox_a disabled, got %v %v", p, err)
	}

	// Ambiguous timeout must NOT retry blindly and must resolve via VerifyPayment/FetchPayment.
	pid := uuid.New()
	var ambAttempts []provider.AttemptRecord
	_, ambErr := provider.ExecuteWithPolicy(
		t.Context(),
		provider.Policy{Timeout: 50 * time.Millisecond, MaxAttempts: 3, BaseBackoff: time.Millisecond},
		func(r provider.AttemptRecord) { ambAttempts = append(ambAttempts, r) },
		func(r provider.CheckoutResult) (string, string) { return r.ProviderReference, "pending" },
		func(ctx context.Context) (provider.CheckoutResult, error) {
			return sbxA.CreateCheckoutSession(ctx, provider.CreateCheckoutRequest{
				PaymentID: pid, Amount: 250_000, Currency: "INR", PaymentMethod: "card", Scenario: sandbox.ScenarioAmbiguousTimeout,
			})
		},
	)
	if !errors.Is(ambErr, provider.ErrAmbiguousOutcome) || len(ambAttempts) != 1 || ambAttempts[0].Status != "unknown" {
		t.Fatalf("ambiguous outcome handling failed: err=%v attempts=%+v", ambErr, ambAttempts)
	}
	cls, out, _ := provider.ClassifyError(ambErr)
	if provider.IsSafeToFailover(out, cls) {
		t.Fatal("ambiguous timeout must never allow blind failover")
	}
	st, err := sbxA.VerifyPayment(t.Context(), provider.VerifyRequest{PaymentID: pid})
	if err != nil || st.Status != provider.StatusSucceeded {
		t.Fatalf("expected VerifyPayment to discover SUCCEEDED after ambiguous timeout, got %+v err=%v", st, err)
	}
}

func TestExponentialBackoffRetryAfterAndRedaction(t *testing.T) {
	p := sandbox.New(sandbox.Config{Name: "sandbox_rl"})
	p.EnqueueOutcomes(
		sandbox.ScriptedOutcome{Scenario: sandbox.ScenarioRateLimited, RetryAfter: 35 * time.Millisecond},
		sandbox.ScriptedOutcome{Scenario: sandbox.ScenarioSuccess},
	)

	start := time.Now()
	var attempts []provider.AttemptRecord
	res, err := provider.ExecuteWithPolicy(
		t.Context(),
		provider.Policy{Timeout: time.Second, MaxAttempts: 3, BaseBackoff: 5 * time.Millisecond, MaxBackoff: 200 * time.Millisecond},
		func(r provider.AttemptRecord) { attempts = append(attempts, r) },
		func(r provider.CheckoutResult) (string, string) { return r.ProviderReference, "succeeded" },
		func(ctx context.Context) (provider.CheckoutResult, error) {
			return p.CreateCheckoutSession(ctx, provider.CreateCheckoutRequest{
				PaymentID: uuid.New(), Amount: 1000, Currency: "INR", PaymentMethod: "card",
			})
		},
	)
	elapsed := time.Since(start)
	if err != nil || res.Status != provider.StatusSucceeded || len(attempts) != 2 {
		t.Fatalf("expected retry recovery after 429, got res=%+v err=%v attempts=%d", res, err, len(attempts))
	}
	if elapsed < 30*time.Millisecond {
		t.Fatalf("expected Retry-After delay >= 30ms, got %s", elapsed)
	}

	raw := "upstream rejected Bearer secret.jwt.token and api_key=sk_test_1234567890"
	clean := provider.RedactSensitive(raw)
	if clean == raw || len(clean) == 0 {
		t.Fatalf("RedactSensitive failed: %q", clean)
	}

	reg := provider.NewRegistry()
	names := sandbox.RegisterConfigured(reg, sandbox.MultiProviderOptions{MultiProvider: true})
	if len(names) != 4 {
		t.Fatalf("expected 4 configured sandboxes (a,b,c,primary), got %v", names)
	}
	// Verify SetEnabled overrides ApplyCapabilityOverride cleanly.
	capsA, err := reg.CapabilitiesFor(t.Context(), "sandbox_a")
	if err != nil {
		t.Fatal(err)
	}
	if err := reg.ApplyCapabilityOverride("sandbox_a", capsA); err != nil {
		t.Fatal(err)
	}
	if err := reg.SetEnabled("sandbox_a", false); err != nil {
		t.Fatal(err)
	}
	updatedA, err := reg.CapabilitiesFor(t.Context(), "sandbox_a")
	if err != nil || updatedA.Enabled {
		t.Fatalf("expected sandbox_a Enabled=false after SetEnabled(false) with override, got %+v err=%v", updatedA, err)
	}

	// Verify recurring capability defaults: sandbox_a/sandbox_b/sandbox enabled, sandbox_c disabled.
	capsRecA, _ := reg.CapabilitiesFor(t.Context(), "sandbox_a")
	capsRecC, _ := reg.CapabilitiesFor(t.Context(), "sandbox_c")
	if !capsRecA.SupportsRecurring || capsRecC.SupportsRecurring {
		t.Fatalf("unexpected recurring capabilities: a=%v c=%v", capsRecA.SupportsRecurring, capsRecC.SupportsRecurring)
	}
	if err := capsRecC.ValidateEligibility(provider.EligibilityCheck{
		Method: "card", Currency: "USD", Region: "US", Amount: 5000, Environment: provider.EnvironmentSandbox, RequiresRecurring: true,
	}); !errors.Is(err, provider.ErrRecurringNotSupported) {
		t.Fatalf("expected ErrRecurringNotSupported for sandbox_c, got %v", err)
	}

	sbxRec := sandbox.New(sandbox.Config{Name: "sandbox_rec", SupportsRecurring: true})
	if _, err := sbxRec.CreateCheckoutSession(t.Context(), provider.CreateCheckoutRequest{
		PaymentID: uuid.New(), Amount: 49900, Currency: "INR", PaymentMethod: "card", Recurring: true,
	}); err == nil {
		t.Fatal("expected error when recurring request omits AuthorizationRef")
	}
	resRevoked, err := sbxRec.CreateCheckoutSession(t.Context(), provider.CreateCheckoutRequest{
		PaymentID: uuid.New(), Amount: 49900, Currency: "INR", PaymentMethod: "card", Recurring: true, AuthorizationRef: "revoked_tok_1",
	})
	if err != nil || resRevoked.FailureCode != "revoked_mandate" {
		t.Fatalf("expected revoked_mandate failure, got %+v err=%v", resRevoked, err)
	}
}
