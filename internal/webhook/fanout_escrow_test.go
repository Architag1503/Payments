package webhook

import (
	"slices"
	"testing"

	"github.com/fiston-user/payments/internal/wallet/walletevents"
)

func TestEscrowWebhookEventTypesRegistered(t *testing.T) {
	t.Parallel()
	required := []string{
		walletevents.EscrowCreated,
		walletevents.EscrowFunded,
		walletevents.EscrowHeld,
		walletevents.EscrowPartiallyReleased,
		walletevents.EscrowReleased,
		walletevents.EscrowPartiallyRefunded,
		walletevents.EscrowRefunded,
		walletevents.EscrowDisputed,
		walletevents.EscrowDisputeResolved,
		walletevents.EscrowCancelled,
		walletevents.EscrowExpired,
		walletevents.SplitAllocated,
		walletevents.PayoutQueued,
		walletevents.PayoutSucceeded,
		walletevents.PayoutFailed,
		walletevents.PayoutReversed,
	}
	for _, ev := range required {
		if !slices.Contains(EventTypes, ev) {
			t.Errorf("webhook EventTypes missing %q", ev)
		}
	}
}
