// Package walletevents is the wallet's event contract: the stream other
// services read, the events in it, and what each event's data holds.
package walletevents

import (
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/fx"
	"github.com/google/uuid"
	"github.com/nats-io/nats.go/jetstream"
)

// Stream is the JetStream stream with every event the wallet publishes.
const Stream = "WALLET"

// Event types. A type names the service, what happened, and the version of
// its data. A breaking change is a new version, published next to the old one.
const (
	WalletCreated       = "wallet.wallet.created.v1"
	DepositCompleted    = "wallet.deposit.completed.v1"
	TransferCompleted   = "wallet.transfer.completed.v1"
	ConversionCompleted = "wallet.conversion.completed.v1"

	PaymentLinkCreated     = "wallet.payment_link.created.v1"
	PaymentLinkDeactivated = "wallet.payment_link.deactivated.v1"
	PaymentLinkExpired     = "wallet.payment_link.expired.v1"

	PaymentCreated        = "wallet.payment.created.v1"
	PaymentSucceeded      = "wallet.payment.succeeded.v1"
	PaymentFailed         = "wallet.payment.failed.v1"
	PaymentExpired        = "wallet.payment.expired.v1"
	PaymentCancelled      = "wallet.payment.cancelled.v1"
	PaymentRetryScheduled = "wallet.payment.retry_scheduled.v1"
	PaymentRecovered      = "wallet.payment.recovered.v1"
	PaymentRefunded       = "wallet.payment.refunded.v1"

	BudgetThresholdReached = "wallet.budget.threshold_reached.v1"
	SavingsGoalCompleted   = "wallet.savings_goal.completed.v1"

	SubscriptionCreated     = "wallet.subscription.created.v1"
	SubscriptionActivated   = "wallet.subscription.activated.v1"
	SubscriptionTrialStart  = "wallet.subscription.trial_started.v1"
	SubscriptionTrialEnding = "wallet.subscription.trial_ending.v1"
	SubscriptionRenewed     = "wallet.subscription.renewed.v1"
	SubscriptionPastDue     = "wallet.subscription.past_due.v1"
	SubscriptionPaused      = "wallet.subscription.paused.v1"
	SubscriptionResumed     = "wallet.subscription.resumed.v1"
	SubscriptionCancelled   = "wallet.subscription.cancelled.v1"
	SubscriptionExpired     = "wallet.subscription.expired.v1"
	SubscriptionUnpaid      = "wallet.subscription.unpaid.v1"
	SubscriptionPlanChanged = "wallet.subscription.plan_changed.v1"

	InvoiceCreated       = "wallet.invoice.created.v1"
	InvoiceFinalized     = "wallet.invoice.finalized.v1"
	InvoicePaid          = "wallet.invoice.paid.v1"
	InvoicePaymentFailed = "wallet.invoice.payment_failed.v1"
	InvoiceVoided        = "wallet.invoice.voided.v1"

	BillingCycleCreated   = "wallet.billing_cycle.created.v1"
	BillingCycleCompleted = "wallet.billing_cycle.completed.v1"

	EscrowCreated            = "wallet.escrow.created.v1"
	EscrowFunded             = "wallet.escrow.funded.v1"
	EscrowHeld               = "wallet.escrow.held.v1"
	EscrowPartiallyReleased  = "wallet.escrow.partially_released.v1"
	EscrowReleased           = "wallet.escrow.released.v1"
	EscrowRefundInitiated    = "wallet.escrow.refund_initiated.v1"
	EscrowPartiallyRefunded  = "wallet.escrow.partially_refunded.v1"
	EscrowRefunded           = "wallet.escrow.refunded.v1"
	EscrowDisputed           = "wallet.escrow.disputed.v1"
	EscrowDisputeResolved    = "wallet.escrow.dispute_resolved.v1"
	EscrowCancelled          = "wallet.escrow.cancelled.v1"
	EscrowExpired            = "wallet.escrow.expired.v1"

	SplitAllocated = "wallet.split.allocated.v1"

	PayoutQueued    = "wallet.payout.queued.v1"
	PayoutSucceeded = "wallet.payout.succeeded.v1"
	PayoutFailed    = "wallet.payout.failed.v1"
	PayoutReversed  = "wallet.payout.reversed.v1"

	ApprovalRequested          = "wallet.approval.requested.v1"
	ApprovalAssigned           = "wallet.approval.assigned.v1"
	ApprovalStageCompleted     = "wallet.approval.stage_completed.v1"
	ApprovalApproved           = "wallet.approval.approved.v1"
	ApprovalRejected           = "wallet.approval.rejected.v1"
	ApprovalExpiringSoon       = "wallet.approval.expiring_soon.v1"
	ApprovalExpired            = "wallet.approval.expired.v1"
	ApprovalEscalated          = "wallet.approval.escalated.v1"
	ApprovalCancelled          = "wallet.approval.cancelled.v1"
	ApprovalOverridden         = "wallet.approval.overridden.v1"
	ApprovalExecutionStarted   = "wallet.approval.execution_started.v1"
	ApprovalExecutionSucceeded = "wallet.approval.execution_succeeded.v1"
	ApprovalExecutionFailed    = "wallet.approval.execution_failed.v1"

	DisputeCreated                   = "wallet.dispute.created.v1"
	DisputeAssigned                  = "wallet.dispute.assigned.v1"
	DisputeStatusChanged             = "wallet.dispute.status_changed.v1"
	DisputeEvidenceRequested         = "wallet.dispute.evidence_requested.v1"
	DisputeEvidenceUploaded          = "wallet.dispute.evidence_uploaded.v1"
	DisputeEvidenceReviewed          = "wallet.dispute.evidence_reviewed.v1"
	DisputeEvidenceSubmitted         = "wallet.dispute.evidence_submitted.v1"
	DisputeDeadlineApproaching       = "wallet.dispute.deadline_approaching.v1"
	DisputeDeadlineEscalated         = "wallet.dispute.deadline_escalated.v1"
	DisputeDeadlineExpired           = "wallet.dispute.deadline_expired.v1"
	DisputeAdditionalInfoRequested   = "wallet.dispute.additional_info_requested.v1"
	DisputeWon                       = "wallet.dispute.won.v1"
	DisputeLost                      = "wallet.dispute.lost.v1"
	DisputePartiallyWon              = "wallet.dispute.partially_won.v1"
	DisputeWithdrawn                 = "wallet.dispute.withdrawn.v1"
	DisputeClosed                    = "wallet.dispute.closed.v1"
	DisputeAdjustmentPending         = "wallet.dispute.adjustment_pending.v1"
	DisputeAdjustmentCompleted       = "wallet.dispute.adjustment_completed.v1"
	DisputeReconciliationRequired    = "wallet.dispute.reconciliation_required.v1"
)

// Subject is the subject events of type t are published on, like
// wallet.events.transfer.completed.v1. Consumers can filter on parts of it.
func Subject(t string) string {
	return "wallet.events." + strings.TrimPrefix(t, "wallet.")
}

// StreamConfig is the WALLET stream, kept on replicas servers.
func StreamConfig(replicas int) jetstream.StreamConfig {
	return jetstream.StreamConfig{
		Name:        Stream,
		Description: "Everything that happens to wallets",
		Subjects:    []string{"wallet.events.>"},
		Storage:     jetstream.FileStorage,
		Replicas:    replicas,
		// Events stay for 30 days, read or not, so a new consumer can replay
		// history, and a broken one can catch up after a fix.
		Retention: jetstream.LimitsPolicy,
		MaxAge:    30 * 24 * time.Hour,
		MaxBytes:  1 << 30,
		Discard:   jetstream.DiscardOld,
		// A message with a Nats-Msg-Id seen in the last ten minutes is
		// acknowledged, and dropped: publishing twice stores it once.
		Duplicates: 10 * time.Minute,
	}
}

// Wallet is a wallet, as events describe it.
type Wallet struct {
	ID       uuid.UUID `json:"id"`
	OwnerID  uuid.UUID `json:"owner_id"`
	Currency string    `json:"currency"`
}

// Deposit is the data of a deposit.completed event: money came into a wallet
// from outside.
type Deposit struct {
	TransactionID uuid.UUID `json:"transaction_id"`
	Wallet        Wallet    `json:"wallet"`
	Amount        int64     `json:"amount"` // minor units of the wallet's currency
}

// Transfer is the data of a transfer.completed event: money moved from one
// wallet to another.
type Transfer struct {
	TransactionID uuid.UUID `json:"transaction_id"`
	From          Wallet    `json:"from"`
	To            Wallet    `json:"to"`
	Amount        int64     `json:"amount"`
}

// Conversion is the data of a conversion.completed event: a customer sold one
// currency for another, from one of their wallets to the other.
type Conversion struct {
	TransactionID uuid.UUID `json:"transaction_id"`
	QuoteID       uuid.UUID `json:"quote_id"`
	From          Wallet    `json:"from"`
	To            Wallet    `json:"to"`
	Sold          int64     `json:"sold"`   // minor units of From's currency
	Fee           int64     `json:"fee"`    // on top, in From's currency
	Bought        int64     `json:"bought"` // minor units of To's currency
	Rate          fx.Rate   `json:"rate"`
}

// PaymentLinkEvent is emitted on payment link lifecycle transitions.
type PaymentLinkEvent struct {
	PaymentLinkID uuid.UUID `json:"payment_link_id"`
	PublicID      string    `json:"public_id"`
	MerchantID    uuid.UUID `json:"merchant_id"`
	Amount        int64     `json:"amount"`
	Currency      string    `json:"currency"`
	Status        string    `json:"status"`
}

// PaymentEvent is emitted on checkout payment lifecycle transitions and consumed
// by webhook fan-out and notifications.
type PaymentEvent struct {
	PaymentID             uuid.UUID  `json:"payment_id"`
	PaymentLinkID         uuid.UUID  `json:"payment_link_id"`
	CheckoutSessionID     uuid.UUID  `json:"checkout_session_id"`
	MerchantID            uuid.UUID  `json:"merchant_id"`
	CustomerID            *uuid.UUID `json:"customer_id,omitempty"`
	InternalTransactionID *uuid.UUID `json:"internal_transaction_id,omitempty"`
	Amount                int64      `json:"amount"`
	Currency              string     `json:"currency"`
	PaymentMethod         string     `json:"payment_method"`
	Provider              string     `json:"provider"`
	ProviderReference     string     `json:"provider_reference,omitempty"`
	Status                string     `json:"status"`
	FailureCode           string     `json:"failure_code,omitempty"`
	FailureReason         string     `json:"failure_reason,omitempty"`
}

// SubscriptionEvent is emitted on subscription lifecycle transitions, renewals, and dunning actions.
type SubscriptionEvent struct {
	SubscriptionID   uuid.UUID  `json:"subscription_id"`
	MerchantID       uuid.UUID  `json:"merchant_id"`
	CustomerID       uuid.UUID  `json:"customer_id"`
	PlanID           uuid.UUID  `json:"plan_id"`
	InvoiceID        *uuid.UUID `json:"invoice_id,omitempty"`
	BillingCycleID   *uuid.UUID `json:"billing_cycle_id,omitempty"`
	PaymentID        *uuid.UUID `json:"payment_id,omitempty"`
	Status           string     `json:"status"`
	AmountMinor      int64      `json:"amount_minor,omitempty"`
	Currency         string     `json:"currency,omitempty"`
	AttemptNumber    int        `json:"attempt_number,omitempty"`
	NextRetryAt      *time.Time `json:"next_retry_at,omitempty"`
	CurrentPeriodEnd *time.Time `json:"current_period_end,omitempty"`
	FailureCode      string     `json:"failure_code,omitempty"`
	FailureReason    string     `json:"failure_reason,omitempty"`
	CorrelationID    string     `json:"correlation_id,omitempty"`
}

// InvoiceEvent is emitted on invoice lifecycle transitions.
type InvoiceEvent struct {
	InvoiceID      uuid.UUID  `json:"invoice_id"`
	InvoiceNumber  string     `json:"invoice_number"`
	SubscriptionID uuid.UUID  `json:"subscription_id"`
	BillingCycleID uuid.UUID  `json:"billing_cycle_id"`
	MerchantID     uuid.UUID  `json:"merchant_id"`
	CustomerID     uuid.UUID  `json:"customer_id"`
	Status         string     `json:"status"`
	TotalMinor     int64      `json:"total_minor"`
	AmountDueMinor int64      `json:"amount_due_minor"`
	Currency       string     `json:"currency"`
	FailureCode    string     `json:"failure_code,omitempty"`
	FailureReason  string     `json:"failure_reason,omitempty"`
}

// BillingCycleEvent is emitted when canonical billing cycles are created or finalized.
type BillingCycleEvent struct {
	BillingCycleID uuid.UUID  `json:"billing_cycle_id"`
	SubscriptionID uuid.UUID  `json:"subscription_id"`
	MerchantID     uuid.UUID  `json:"merchant_id"`
	BillingType    string     `json:"billing_type"`
	Status         string     `json:"status"`
	InvoiceID      *uuid.UUID `json:"invoice_id,omitempty"`
	PaymentID      *uuid.UUID `json:"payment_id,omitempty"`
}

// EscrowEvent is emitted on escrow lifecycle transitions, holds, releases, refunds, and disputes.
type EscrowEvent struct {
	EscrowID       uuid.UUID  `json:"escrow_id"`
	MerchantID     uuid.UUID  `json:"merchant_id"`
	CustomerID     *uuid.UUID `json:"customer_id,omitempty"`
	PaymentID      *uuid.UUID `json:"payment_id,omitempty"`
	ReleaseID      *uuid.UUID `json:"release_id,omitempty"`
	RefundID       *uuid.UUID `json:"refund_id,omitempty"`
	Status         string     `json:"status"`
	Amount         int64      `json:"amount,omitempty"`
	Currency       string     `json:"currency"`
	RemainingHeld  int64      `json:"remaining_held,omitempty"`
	ReleasedAmount int64      `json:"released_amount,omitempty"`
	RefundedAmount int64      `json:"refunded_amount,omitempty"`
	Reason         string     `json:"reason,omitempty"`
	CorrelationID  string     `json:"correlation_id,omitempty"`
}

// SplitAllocationEvent is emitted when split allocations are calculated and snapshotted.
type SplitAllocationEvent struct {
	EscrowID          *uuid.UUID `json:"escrow_id,omitempty"`
	EscrowReleaseID   *uuid.UUID `json:"escrow_release_id,omitempty"`
	MerchantID        uuid.UUID  `json:"merchant_id"`
	SplitConfigID     *uuid.UUID `json:"split_config_id,omitempty"`
	SplitConfigVer    int32      `json:"split_config_version,omitempty"`
	TotalAmount       int64      `json:"total_amount"`
	PlatformFeeAmount int64      `json:"platform_fee_amount"`
	Currency          string     `json:"currency"`
	AllocationCount   int        `json:"allocation_count"`
}

// PayoutEvent is emitted on beneficiary payout state transitions.
type PayoutEvent struct {
	PayoutID          uuid.UUID  `json:"payout_id"`
	EscrowID          *uuid.UUID `json:"escrow_id,omitempty"`
	MerchantID        uuid.UUID  `json:"merchant_id"`
	BeneficiaryID     uuid.UUID  `json:"beneficiary_id"`
	ProviderCode      string     `json:"provider_code,omitempty"`
	ProviderPayoutRef string     `json:"provider_payout_ref,omitempty"`
	Amount            int64      `json:"amount"`
	Currency          string     `json:"currency"`
	Status            string     `json:"status"`
	FailureCode       string     `json:"failure_code,omitempty"`
	FailureReason     string     `json:"failure_reason,omitempty"`
}

// ApprovalEvent is emitted on approval workflow, escalation, expiry, and execution transitions.
type ApprovalEvent struct {
	ApprovalRequestID uuid.UUID  `json:"approval_request_id"`
	MerchantID        uuid.UUID  `json:"merchant_id"`
	InitiatedBy       uuid.UUID  `json:"initiated_by"`
	ActorID           *uuid.UUID `json:"actor_id,omitempty"`
	AssigneeIDs       []uuid.UUID `json:"assignee_ids,omitempty"`
	OperationType     string     `json:"operation_type"`
	TargetID          uuid.UUID  `json:"target_id"`
	AmountMinor       int64      `json:"amount_minor"`
	Currency          string     `json:"currency"`
	StageOrder        int32      `json:"stage_order,omitempty"`
	StageName         string     `json:"stage_name,omitempty"`
	Status            string     `json:"status"`
	Reason            string     `json:"reason,omitempty"`
	ExecutionRef      string     `json:"execution_ref,omitempty"`
	CorrelationID     string     `json:"correlation_id,omitempty"`
}

// DisputeEvent is emitted on dispute lifecycle, evidence, deadline, submission, and financial adjustment events.
type DisputeEvent struct {
	DisputeID          uuid.UUID  `json:"dispute_id"`
	MerchantID         uuid.UUID  `json:"merchant_id"`
	CustomerID         *uuid.UUID `json:"customer_id,omitempty"`
	AssigneeID         *uuid.UUID `json:"assignee_id,omitempty"`
	PaymentID          *uuid.UUID `json:"payment_id,omitempty"`
	Category           string     `json:"category"`
	Status             string     `json:"status"`
	PreviousStatus     string     `json:"previous_status,omitempty"`
	Outcome            string     `json:"outcome,omitempty"`
	FinancialStatus    string     `json:"financial_status,omitempty"`
	NormalizedReason   string     `json:"normalized_reason"`
	ProviderCode       string     `json:"provider_code,omitempty"`
	ProviderDisputeRef string     `json:"provider_dispute_ref,omitempty"`
	Amount             int64      `json:"amount,omitempty"`
	Currency           string     `json:"currency"`
	DeadlineAt         *time.Time `json:"deadline_at,omitempty"`
	AdjustmentType     string     `json:"adjustment_type,omitempty"`
	Reason             string     `json:"reason,omitempty"`
	CorrelationID      string     `json:"correlation_id,omitempty"`
}

// PaymentRefundEvent is emitted when a checkout payment refund settles.
type PaymentRefundEvent struct {
	RefundID          uuid.UUID  `json:"refund_id"`
	PaymentID         uuid.UUID  `json:"payment_id"`
	MerchantID        uuid.UUID  `json:"merchant_id"`
	CustomerID        *uuid.UUID `json:"customer_id,omitempty"`
	DestinationType   string     `json:"destination_type"`
	Amount            int64      `json:"amount"`
	Currency          string     `json:"currency"`
	ProviderCode      string     `json:"provider_code"`
	ProviderRefundRef string     `json:"provider_refund_ref,omitempty"`
	Status            string     `json:"status"`
	Reason            string     `json:"reason,omitempty"`
}

// BudgetThresholdEvent is emitted asynchronously via outbox when a budget crosses
// a configured utilization alert threshold or exceeds 100%.
type BudgetThresholdEvent struct {
	AlertID          uuid.UUID  `json:"alert_id"`
	BudgetID         uuid.UUID  `json:"budget_id"`
	BudgetPeriodID   uuid.UUID  `json:"budget_period_id"`
	TenantID         uuid.UUID  `json:"tenant_id"`
	OwnerUserID      uuid.UUID  `json:"owner_user_id"`
	BudgetName       string     `json:"budget_name"`
	CategoryID       *uuid.UUID `json:"category_id,omitempty"`
	ThresholdPct     int        `json:"threshold_pct"`
	UtilizationBps   int64      `json:"utilization_bps"`
	SpentMinor       int64      `json:"spent_minor"`
	LimitAmountMinor int64      `json:"limit_amount_minor"`
	Currency         string     `json:"currency"`
	PeriodStart      time.Time  `json:"period_start"`
	PeriodEnd        time.Time  `json:"period_end"`
}

// SavingsGoalEvent is emitted when a savings goal reaches completion.
type SavingsGoalEvent struct {
	GoalID             uuid.UUID `json:"goal_id"`
	TenantID           uuid.UUID `json:"tenant_id"`
	OwnerUserID        uuid.UUID `json:"owner_user_id"`
	Name               string    `json:"name"`
	TargetAmountMinor  int64     `json:"target_amount_minor"`
	CurrentAmountMinor int64     `json:"current_amount_minor"`
	Currency           string    `json:"currency"`
	Status             string    `json:"status"`
}
