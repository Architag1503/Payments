// Package checkout implements Milestone 3 Payment Links, Hosted Checkout
// sessions, payment state management, atomic wallet checkout settlement,
// external provider orchestration, merchant reporting, and expiration workers.
package checkout

import "slices"

// PaymentMethod constants supported by Milestone 3 checkout.
const (
	MethodPaynestWallet = "paynest_wallet"
	MethodSandboxCard   = "sandbox_card"
	MethodSandboxUPI    = "sandbox_upi"
)

// PaymentState represents a formal payment lifecycle state.
type PaymentState string

const (
	StateCreated    PaymentState = "CREATED"
	StatePending    PaymentState = "PENDING"
	StateProcessing PaymentState = "PROCESSING"
	StateSucceeded  PaymentState = "SUCCEEDED"
	StateFailed     PaymentState = "FAILED"
	StateExpired    PaymentState = "EXPIRED"
	StateCancelled  PaymentState = "CANCELLED"
)

var paymentTransitions = map[PaymentState][]PaymentState{
	StateCreated:    {StateProcessing, StatePending, StateFailed, StateExpired, StateCancelled},
	StatePending:    {StateProcessing, StateSucceeded, StateFailed, StateExpired, StateCancelled},
	StateProcessing: {StateSucceeded, StatePending, StateFailed, StateExpired},
}

// CanBecome reports whether a payment in state s can legally transition to next.
func (s PaymentState) CanBecome(next PaymentState) bool {
	return slices.Contains(paymentTransitions[s], next)
}

// Final reports whether s is a terminal payment state that must never be overwritten.
func (s PaymentState) Final() bool {
	return len(paymentTransitions[s]) == 0
}

// LinkState represents payment_links status values.
type LinkState string

const (
	LinkActive      LinkState = "active"
	LinkCompleted   LinkState = "completed"
	LinkExpired     LinkState = "expired"
	LinkDeactivated LinkState = "deactivated"
)

// SessionState represents checkout_sessions status values.
type SessionState string

const (
	SessionOpen       SessionState = "open"
	SessionProcessing SessionState = "processing"
	SessionCompleted  SessionState = "completed"
	SessionExpired    SessionState = "expired"
	SessionCancelled  SessionState = "cancelled"
)
