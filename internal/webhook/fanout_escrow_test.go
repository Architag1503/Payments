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
		walletevents.ApprovalRequested,
		walletevents.ApprovalAssigned,
		walletevents.ApprovalStageCompleted,
		walletevents.ApprovalApproved,
		walletevents.ApprovalRejected,
		walletevents.ApprovalExpiringSoon,
		walletevents.ApprovalExpired,
		walletevents.ApprovalEscalated,
		walletevents.ApprovalCancelled,
		walletevents.ApprovalOverridden,
		walletevents.ApprovalExecutionStarted,
		walletevents.ApprovalExecutionSucceeded,
		walletevents.ApprovalExecutionFailed,
		walletevents.DisputeCreated,
		walletevents.DisputeAssigned,
		walletevents.DisputeStatusChanged,
		walletevents.DisputeEvidenceRequested,
		walletevents.DisputeEvidenceUploaded,
		walletevents.DisputeEvidenceReviewed,
		walletevents.DisputeEvidenceSubmitted,
		walletevents.DisputeDeadlineApproaching,
		walletevents.DisputeDeadlineEscalated,
		walletevents.DisputeDeadlineExpired,
		walletevents.DisputeAdditionalInfoRequested,
		walletevents.DisputeWon,
		walletevents.DisputeLost,
		walletevents.DisputePartiallyWon,
		walletevents.DisputeWithdrawn,
		walletevents.DisputeClosed,
		walletevents.DisputeAdjustmentPending,
		walletevents.DisputeAdjustmentCompleted,
		walletevents.DisputeReconciliationRequired,
		walletevents.PaymentRefunded,
		walletevents.BudgetThresholdReached,
		walletevents.SavingsGoalCompleted,
	}
	for _, ev := range required {
		if !slices.Contains(EventTypes, ev) {
			t.Errorf("webhook EventTypes missing %q", ev)
		}
	}
}
