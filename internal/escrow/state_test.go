package escrow

import (
	"context"
	"errors"
	"testing"

	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/provider/sandbox"
	"github.com/google/uuid"
)

func TestEscrowAndPayoutStateMachines(t *testing.T) {
	t.Parallel()

	// Valid transitions.
	validEscrow := [][2]EscrowState{
		{StateCreated, StateAwaitingPayment},
		{StateCreated, StateFunded},
		{StateCreated, StateHeld},
		{StateCreated, StateCancelled},
		{StateCreated, StateExpired},
		{StateFunded, StateHeld},
		{StateHeld, StatePartiallyReleased},
		{StateHeld, StateReleased},
		{StateHeld, StateRefunded},
		{StateHeld, StateDisputed},
		{StatePartiallyReleased, StateReleased},
		{StatePartiallyReleased, StatePartiallyRefunded},
		{StatePartiallyReleased, StateDisputed},
		{StateDisputed, StateHeld},
		{StateDisputed, StateReleased},
		{StateDisputed, StateRefunded},
	}
	for _, pair := range validEscrow {
		if !pair[0].CanBecome(pair[1]) {
			t.Errorf("%s -> %s should be allowed", pair[0], pair[1])
		}
	}

	// Forbidden transitions (cannot skip backward, reopen released/refunded/cancelled, or directly release from CREATED).
	invalidEscrow := [][2]EscrowState{
		{StateCreated, StateReleased},
		{StateCreated, StateDisputed},
		{StateReleased, StateHeld},
		{StateReleased, StateRefunded},
		{StateRefunded, StateHeld},
		{StateCancelled, StateFunded},
		{StateExpired, StateHeld},
		{StateFailed, StateHeld},
	}
	for _, pair := range invalidEscrow {
		if pair[0].CanBecome(pair[1]) {
			t.Errorf("%s -> %s must NOT be allowed", pair[0], pair[1])
		}
	}

	// Payout state machine invariants.
	if !PayoutUnknown.CanBecome(PayoutSucceeded) || !PayoutUnknown.CanBecome(PayoutPending) {
		t.Error("UNKNOWN must allow resolution to PENDING or SUCCEEDED")
	}
	if !PayoutSucceeded.CanBecome(PayoutReversed) {
		t.Error("SUCCEEDED should allow REVERSED")
	}
	if PayoutSucceeded.CanBecome(PayoutFailed) {
		t.Error("SUCCEEDED must NOT transition back to FAILED")
	}
	if PayoutCancelled.CanBecome(PayoutSucceeded) {
		t.Error("CANCELLED must be terminal")
	}
}

func TestRejectRawCredentialsAndSandboxCapabilities(t *testing.T) {
	t.Parallel()

	badInputs := []string{
		"4111111111111111",
		"account_number=1234567890",
		"iban:DE89370400440532013000",
		"secret_key_live_123",
		"ifsc=HDFC0001234",
		"cvv=999",
	}
	for _, bad := range badInputs {
		if err := rejectRawCredentials(bad); !errors.Is(err, ErrCredentialRejected) {
			t.Errorf("rejectRawCredentials(%q) = %v, want ErrCredentialRejected", bad, err)
		}
	}
	if err := rejectRawCredentials("ben_tok_sandbox_verified_01"); err != nil {
		t.Errorf("clean token rejected unexpectedly: %v", err)
	}

	// Verify sandbox capability matrix distinguishes supported vs unsupported operations explicitly.
	sbxNoPayout := sandbox.New(sandbox.Config{
		Name:                    "sandbox_c",
		SupportsDelayedCapture:  false,
		SupportsPayouts:         false,
		SupportsSplitSettlement: false,
	})
	caps, err := sbxNoPayout.Capabilities(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if caps.SupportsPayouts || caps.SupportsDelayedCapture || caps.SupportsSplitSettlement {
		t.Fatalf("expected disabled capabilities, got %+v", caps)
	}
	if _, err := sbxNoPayout.CreatePayout(context.Background(), provider.PayoutRequest{
		PayoutID: uuid.New(), BeneficiaryID: uuid.New(), ProviderBeneficiaryRef: "tok_1", Amount: 100, Currency: "INR",
	}); !errors.Is(err, provider.ErrPayoutNotSupported) {
		t.Fatalf("got %v, want ErrPayoutNotSupported", err)
	}
	if _, err := sbxNoPayout.AuthorizePayment(context.Background(), provider.AuthorizeRequest{
		PaymentID: uuid.New(), Amount: 100, Currency: "INR",
	}); !errors.Is(err, provider.ErrDelayedCaptureNotSupported) {
		t.Fatalf("got %v, want ErrDelayedCaptureNotSupported", err)
	}
	if _, err := sbxNoPayout.ExecuteSplitSettlement(context.Background(), provider.SplitSettlementRequest{
		PaymentID: uuid.New(), TotalAmount: 100, Currency: "INR",
	}); !errors.Is(err, provider.ErrSplitSettlementNotSupported) {
		t.Fatalf("got %v, want ErrSplitSettlementNotSupported", err)
	}
}
