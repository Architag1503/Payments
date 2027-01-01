// Package escrow implements Milestone 6 Escrow Arrangements, Ledger-Backed Holds,
// Deterministic Split Payment Allocations, Beneficiary Payout Orchestration,
// Disputes, Refunds, and Durable Failure Recovery within Paynest.
package escrow

import "slices"

// EscrowState represents a formal escrow arrangement lifecycle state.
type EscrowState string

const (
	StateCreated           EscrowState = "CREATED"
	StateAwaitingPayment   EscrowState = "AWAITING_PAYMENT"
	StateFunded            EscrowState = "FUNDED"
	StateHeld              EscrowState = "HELD"
	StatePartiallyReleased EscrowState = "PARTIALLY_RELEASED"
	StateReleasePending    EscrowState = "RELEASE_PENDING"
	StateReleased          EscrowState = "RELEASED"
	StateRefundPending     EscrowState = "REFUND_PENDING"
	StatePartiallyRefunded EscrowState = "PARTIALLY_REFUNDED"
	StateRefunded          EscrowState = "REFUNDED"
	StateDisputed          EscrowState = "DISPUTED"
	StateExpired           EscrowState = "EXPIRED"
	StateCancelled         EscrowState = "CANCELLED"
	StateFailed            EscrowState = "FAILED"
)

var escrowTransitions = map[EscrowState][]EscrowState{
	StateCreated: {
		StateAwaitingPayment, StateFunded, StateHeld,
		StateCancelled, StateExpired, StateFailed,
	},
	StateAwaitingPayment: {
		StateAwaitingPayment, StateFunded, StateHeld,
		StateCancelled, StateExpired, StateFailed,
	},
	StateFunded: {
		StateHeld, StateRefundPending, StatePartiallyRefunded, StateRefunded, StateDisputed,
	},
	StateHeld: {
		StateReleasePending, StatePartiallyReleased, StateReleased,
		StateRefundPending, StatePartiallyRefunded, StateRefunded, StateDisputed,
	},
	StateReleasePending: {
		StatePartiallyReleased, StateReleased, StateHeld, StatePartiallyRefunded, StateDisputed,
	},
	StatePartiallyReleased: {
		StateReleasePending, StatePartiallyReleased, StateReleased,
		StateRefundPending, StatePartiallyRefunded, StateRefunded, StateDisputed,
	},
	StateRefundPending: {
		StatePartiallyRefunded, StateRefunded, StateHeld, StateFunded,
		StatePartiallyReleased, StateDisputed,
	},
	StatePartiallyRefunded: {
		StateReleasePending, StatePartiallyReleased, StateReleased,
		StateRefundPending, StatePartiallyRefunded, StateRefunded, StateDisputed,
	},
	StateDisputed: {
		StateFunded, StateHeld, StatePartiallyReleased, StatePartiallyRefunded,
		StateReleasePending, StateReleased, StateRefundPending, StateRefunded,
	},
}

// CanBecome reports whether an escrow in state s may legally transition to next.
func (s EscrowState) CanBecome(next EscrowState) bool {
	return slices.Contains(escrowTransitions[s], next)
}

// Final reports whether s is a terminal escrow state.
func (s EscrowState) Final() bool {
	return len(escrowTransitions[s]) == 0
}

// Valid reports whether s is a recognized escrow state.
func (s EscrowState) Valid() bool {
	if s.Final() {
		return s == StateReleased || s == StateRefunded || s == StateExpired || s == StateCancelled || s == StateFailed
	}
	_, ok := escrowTransitions[s]
	return ok
}

// PayoutStatus represents the beneficiary payout lifecycle state.
type PayoutStatus string

const (
	PayoutNotStarted             PayoutStatus = "NOT_STARTED"
	PayoutQueued                 PayoutStatus = "QUEUED"
	PayoutProcessing             PayoutStatus = "PROCESSING"
	PayoutPending                PayoutStatus = "PENDING"
	PayoutSucceeded              PayoutStatus = "SUCCEEDED"
	PayoutFailed                 PayoutStatus = "FAILED"
	PayoutUnknown                PayoutStatus = "UNKNOWN"
	PayoutRequiresReconciliation PayoutStatus = "REQUIRES_RECONCILIATION"
	PayoutReversed               PayoutStatus = "REVERSED"
	PayoutCancelled              PayoutStatus = "CANCELLED"
)

var payoutTransitions = map[PayoutStatus][]PayoutStatus{
	PayoutNotStarted: {PayoutQueued, PayoutProcessing, PayoutSucceeded, PayoutCancelled},
	PayoutQueued:     {PayoutProcessing, PayoutSucceeded, PayoutFailed, PayoutUnknown, PayoutCancelled},
	PayoutProcessing: {PayoutPending, PayoutSucceeded, PayoutFailed, PayoutUnknown, PayoutRequiresReconciliation, PayoutQueued},
	PayoutPending:    {PayoutSucceeded, PayoutFailed, PayoutUnknown, PayoutRequiresReconciliation},
	PayoutFailed:     {PayoutQueued, PayoutProcessing, PayoutCancelled},
	PayoutUnknown:    {PayoutPending, PayoutSucceeded, PayoutFailed, PayoutQueued, PayoutRequiresReconciliation},
	PayoutRequiresReconciliation: {
		PayoutPending, PayoutSucceeded, PayoutFailed, PayoutQueued, PayoutCancelled,
	},
	PayoutSucceeded: {PayoutReversed},
}

// CanBecome reports whether a payout in state s can transition to next.
func (s PayoutStatus) CanBecome(next PayoutStatus) bool {
	return slices.Contains(payoutTransitions[s], next)
}

// Final reports whether s allows no non-reversal automatic retry transitions.
func (s PayoutStatus) Final() bool {
	return s == PayoutSucceeded || s == PayoutReversed || s == PayoutCancelled
}

// RefundStatus tracks external/internal escrow refund execution.
type RefundStatus string

const (
	RefundPending                RefundStatus = "PENDING"
	RefundProcessing             RefundStatus = "PROCESSING"
	RefundSucceeded              RefundStatus = "SUCCEEDED"
	RefundFailed                 RefundStatus = "FAILED"
	RefundUnknown                RefundStatus = "UNKNOWN"
	RefundRequiresReconciliation RefundStatus = "REQUIRES_RECONCILIATION"
)
