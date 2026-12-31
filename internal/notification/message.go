// Package notification tells users what happened to their money. It reacts
// to the events other services publish: nobody calls it.
package notification

import (
	"encoding/json"
	"fmt"

	"github.com/fiston-user/payments/internal/platform/events"
	"github.com/fiston-user/payments/internal/transfer/transferevents"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
)

// A Message is an email to one user, about one event.
type Message struct {
	EventID uuid.UUID
	UserID  uuid.UUID
	To      string // the user's address, from Users
	Subject string
	Body    string
}

// A PermanentError won't go away if we try again, like an event that doesn't
// decode, or a user who doesn't exist. Any other error might.
type PermanentError struct {
	Err error
}

func (e *PermanentError) Error() string { return e.Err.Error() }
func (e *PermanentError) Unwrap() error { return e.Err }

// Permanent marks err as one that retries can't fix.
func Permanent(err error) error {
	return &PermanentError{Err: err}
}

// compose writes the message an event deserves. It returns false for events
// we don't tell anyone about.
func compose(evt events.Event) (Message, bool, error) {
	m := Message{EventID: evt.ID}
	switch evt.Type {
	case transferevents.Completed, transferevents.Failed, transferevents.ReviewRequired:
		var t transferevents.Transfer
		if err := json.Unmarshal(evt.Data, &t); err != nil {
			return m, false, Permanent(fmt.Errorf("decode %s: %w", evt.Type, err))
		}
		m.UserID = t.UserID
		if evt.Type == transferevents.Completed {
			m.Subject = "You sent " + money(t.Amount, t.Currency)
			m.Body = "Your transfer went through. Transfer ID: " + t.ID.String()
		} else if evt.Type == transferevents.ReviewRequired {
			m.Subject = "Your transfer of " + money(t.Amount, t.Currency) + " is being reviewed"
			m.Body = "The money is set aside while we check it. We'll email you when it's decided."
		} else {
			m.Subject = "Your transfer of " + money(t.Amount, t.Currency) + " didn't go through"
			m.Body = "Reason: " + t.FailureReason + ". Nothing left your wallet."
		}
	case walletevents.TransferCompleted:
		var t walletevents.Transfer
		if err := json.Unmarshal(evt.Data, &t); err != nil {
			return m, false, Permanent(fmt.Errorf("decode %s: %w", evt.Type, err))
		}
		m.UserID = t.To.OwnerID
		m.Subject = "You received " + money(t.Amount, t.To.Currency)
		m.Body = "It's in your wallet, ready to spend."
	case walletevents.PaymentSucceeded:
		var p walletevents.PaymentEvent
		if err := json.Unmarshal(evt.Data, &p); err != nil {
			return m, false, Permanent(fmt.Errorf("decode %s: %w", evt.Type, err))
		}
		m.UserID = p.MerchantID
		m.Subject = "Payment received: " + money(p.Amount, p.Currency)
		m.Body = "Payment " + p.PaymentID.String() + " succeeded via " + p.PaymentMethod + "."
	case walletevents.PaymentFailed:
		var p walletevents.PaymentEvent
		if err := json.Unmarshal(evt.Data, &p); err != nil {
			return m, false, Permanent(fmt.Errorf("decode %s: %w", evt.Type, err))
		}
		target := p.MerchantID
		if p.CustomerID != nil {
			target = *p.CustomerID
		}
		m.UserID = target
		m.Subject = "Payment failed: " + money(p.Amount, p.Currency)
		m.Body = "Payment " + p.PaymentID.String() + " failed (" + p.FailureCode + "): " + p.FailureReason
	case walletevents.SubscriptionCreated, walletevents.SubscriptionActivated,
		walletevents.SubscriptionTrialStart, walletevents.SubscriptionTrialEnding,
		walletevents.SubscriptionRenewed, walletevents.SubscriptionPastDue,
		walletevents.SubscriptionPaused, walletevents.SubscriptionResumed,
		walletevents.SubscriptionCancelled, walletevents.SubscriptionExpired,
		walletevents.SubscriptionUnpaid, walletevents.PaymentRetryScheduled,
		walletevents.PaymentRecovered:
		var s walletevents.SubscriptionEvent
		if err := json.Unmarshal(evt.Data, &s); err != nil {
			return m, false, Permanent(fmt.Errorf("decode %s: %w", evt.Type, err))
		}
		m.UserID = s.CustomerID
		if m.UserID == uuid.Nil {
			m.UserID = s.MerchantID
		}
		switch evt.Type {
		case walletevents.SubscriptionCreated:
			m.Subject = "Subscription created"
			m.Body = "Your subscription " + s.SubscriptionID.String() + " has been created."
		case walletevents.SubscriptionTrialStart:
			m.Subject = "Your subscription trial has started"
			m.Body = "Trial active for subscription " + s.SubscriptionID.String() + "."
		case walletevents.SubscriptionTrialEnding:
			m.Subject = "Your subscription trial is ending soon"
			m.Body = "Billing will begin soon for subscription " + s.SubscriptionID.String() + "."
		case walletevents.SubscriptionActivated:
			m.Subject = "Subscription activated: " + money(s.AmountMinor, s.Currency)
			m.Body = "Subscription " + s.SubscriptionID.String() + " is now active."
		case walletevents.SubscriptionRenewed:
			m.Subject = "Subscription renewed: " + money(s.AmountMinor, s.Currency)
			m.Body = "Subscription " + s.SubscriptionID.String() + " renewed successfully."
		case walletevents.SubscriptionPastDue:
			m.Subject = "Action needed: subscription payment past due"
			m.Body = fmt.Sprintf("Payment failed for subscription %s (%s). Next retry scheduled.", s.SubscriptionID, s.FailureReason)
		case walletevents.PaymentRetryScheduled:
			m.Subject = "Scheduled retry for subscription payment"
			m.Body = fmt.Sprintf("Retry attempt scheduled for subscription %s (%s).", s.SubscriptionID, money(s.AmountMinor, s.Currency))
		case walletevents.PaymentRecovered:
			m.Subject = "Subscription payment recovered"
			m.Body = fmt.Sprintf("Payment of %s recovered; subscription %s is active again.", money(s.AmountMinor, s.Currency), s.SubscriptionID)
		case walletevents.SubscriptionPaused:
			m.Subject = "Subscription paused"
			m.Body = "Subscription " + s.SubscriptionID.String() + " is paused."
		case walletevents.SubscriptionResumed:
			m.Subject = "Subscription resumed"
			m.Body = "Subscription " + s.SubscriptionID.String() + " has been resumed."
		case walletevents.SubscriptionCancelled, walletevents.SubscriptionExpired:
			m.Subject = "Subscription ended (" + s.Status + ")"
			m.Body = "Subscription " + s.SubscriptionID.String() + " has ended."
		case walletevents.SubscriptionUnpaid:
			m.Subject = "Subscription unpaid after failed retries"
			m.Body = "Subscription " + s.SubscriptionID.String() + " was marked UNPAID after retries exhausted."
		}
	case walletevents.InvoiceFinalized, walletevents.InvoicePaid, walletevents.InvoicePaymentFailed:
		var inv walletevents.InvoiceEvent
		if err := json.Unmarshal(evt.Data, &inv); err != nil {
			return m, false, Permanent(fmt.Errorf("decode %s: %w", evt.Type, err))
		}
		m.UserID = inv.CustomerID
		if m.UserID == uuid.Nil {
			m.UserID = inv.MerchantID
		}
		switch evt.Type {
		case walletevents.InvoiceFinalized:
			m.Subject = fmt.Sprintf("Invoice %s ready: %s", inv.InvoiceNumber, money(inv.TotalMinor, inv.Currency))
			m.Body = fmt.Sprintf("Invoice %s has been generated for %s.", inv.InvoiceNumber, money(inv.TotalMinor, inv.Currency))
		case walletevents.InvoicePaid:
			m.Subject = fmt.Sprintf("Invoice %s paid", inv.InvoiceNumber)
			m.Body = fmt.Sprintf("Thank you. Invoice %s for %s has been paid.", inv.InvoiceNumber, money(inv.TotalMinor, inv.Currency))
		case walletevents.InvoicePaymentFailed:
			m.Subject = fmt.Sprintf("Payment failed for invoice %s", inv.InvoiceNumber)
			m.Body = fmt.Sprintf("Collection failed on invoice %s (%s): %s", inv.InvoiceNumber, inv.FailureCode, inv.FailureReason)
		}
	case walletevents.EscrowFunded, walletevents.EscrowHeld,
		walletevents.EscrowPartiallyReleased, walletevents.EscrowReleased,
		walletevents.EscrowPartiallyRefunded, walletevents.EscrowRefunded,
		walletevents.EscrowDisputed, walletevents.EscrowDisputeResolved,
		walletevents.EscrowExpired, walletevents.EscrowCancelled:
		var esc walletevents.EscrowEvent
		if err := json.Unmarshal(evt.Data, &esc); err != nil {
			return m, false, Permanent(fmt.Errorf("decode %s: %w", evt.Type, err))
		}
		m.UserID = esc.MerchantID
		switch evt.Type {
		case walletevents.EscrowFunded:
			m.Subject = "Escrow funded: " + money(esc.Amount, esc.Currency)
			m.Body = "Escrow " + esc.EscrowID.String() + " received funding of " + money(esc.Amount, esc.Currency) + "."
		case walletevents.EscrowHeld:
			m.Subject = "Escrow funds held: " + money(esc.Amount, esc.Currency)
			m.Body = "Escrow " + esc.EscrowID.String() + " now holds " + money(esc.RemainingHeld, esc.Currency) + "."
		case walletevents.EscrowPartiallyReleased:
			m.Subject = "Escrow partially released: " + money(esc.Amount, esc.Currency)
			m.Body = fmt.Sprintf("Escrow %s released %s (%s remaining).", esc.EscrowID, money(esc.Amount, esc.Currency), money(esc.RemainingHeld, esc.Currency))
		case walletevents.EscrowReleased:
			m.Subject = "Escrow released: " + money(esc.Amount, esc.Currency)
			m.Body = "Escrow " + esc.EscrowID.String() + " has released all eligible funds."
		case walletevents.EscrowPartiallyRefunded, walletevents.EscrowRefunded:
			m.Subject = "Escrow refunded: " + money(esc.Amount, esc.Currency)
			m.Body = fmt.Sprintf("Escrow %s refunded %s (reason: %s).", esc.EscrowID, money(esc.Amount, esc.Currency), esc.Reason)
		case walletevents.EscrowDisputed:
			m.Subject = "Escrow disputed: " + esc.EscrowID.String()
			m.Body = fmt.Sprintf("Escrow %s entered dispute restriction (%s remaining held). Reason: %s", esc.EscrowID, money(esc.RemainingHeld, esc.Currency), esc.Reason)
		case walletevents.EscrowDisputeResolved:
			m.Subject = "Escrow dispute resolved: " + esc.EscrowID.String()
			m.Body = fmt.Sprintf("Dispute resolved on escrow %s (%s).", esc.EscrowID, esc.Status)
		case walletevents.EscrowExpired, walletevents.EscrowCancelled:
			m.Subject = fmt.Sprintf("Escrow %s (%s)", esc.EscrowID, esc.Status)
			m.Body = fmt.Sprintf("Escrow %s ended with status %s.", esc.EscrowID, esc.Status)
		}
	case walletevents.PayoutSucceeded, walletevents.PayoutFailed, walletevents.PayoutReversed:
		var po walletevents.PayoutEvent
		if err := json.Unmarshal(evt.Data, &po); err != nil {
			return m, false, Permanent(fmt.Errorf("decode %s: %w", evt.Type, err))
		}
		m.UserID = po.MerchantID
		switch evt.Type {
		case walletevents.PayoutSucceeded:
			m.Subject = "Beneficiary payout succeeded: " + money(po.Amount, po.Currency)
			m.Body = fmt.Sprintf("Payout %s of %s settled via %s (%s).", po.PayoutID, money(po.Amount, po.Currency), po.ProviderCode, po.ProviderPayoutRef)
		case walletevents.PayoutFailed:
			m.Subject = "Beneficiary payout failed: " + money(po.Amount, po.Currency)
			m.Body = fmt.Sprintf("Payout %s failed (%s): %s", po.PayoutID, po.FailureCode, po.FailureReason)
		case walletevents.PayoutReversed:
			m.Subject = "Beneficiary payout reversed: " + money(po.Amount, po.Currency)
			m.Body = fmt.Sprintf("Payout %s of %s was reversed by %s (%s).", po.PayoutID, money(po.Amount, po.Currency), po.ProviderCode, po.FailureReason)
		}
	case walletevents.ApprovalRequested, walletevents.ApprovalAssigned,
		walletevents.ApprovalStageCompleted, walletevents.ApprovalApproved,
		walletevents.ApprovalRejected, walletevents.ApprovalExpiringSoon,
		walletevents.ApprovalExpired, walletevents.ApprovalEscalated,
		walletevents.ApprovalCancelled, walletevents.ApprovalOverridden,
		walletevents.ApprovalExecutionStarted, walletevents.ApprovalExecutionSucceeded,
		walletevents.ApprovalExecutionFailed:
		var ap walletevents.ApprovalEvent
		if err := json.Unmarshal(evt.Data, &ap); err != nil {
			return m, false, Permanent(fmt.Errorf("decode %s: %w", evt.Type, err))
		}
		target := ap.InitiatedBy
		if len(ap.AssigneeIDs) > 0 && (evt.Type == walletevents.ApprovalAssigned || evt.Type == walletevents.ApprovalExpiringSoon) {
			target = ap.AssigneeIDs[0]
		}
		if target == uuid.Nil {
			target = ap.MerchantID
		}
		m.UserID = target
		switch evt.Type {
		case walletevents.ApprovalRequested:
			m.Subject = fmt.Sprintf("Approval request created for %s", ap.OperationType)
			m.Body = fmt.Sprintf("Approval request %s (%s) created and awaiting verification in Paynest.", ap.ApprovalRequestID, money(ap.AmountMinor, ap.Currency))
		case walletevents.ApprovalAssigned:
			m.Subject = fmt.Sprintf("Action required: approval stage %d (%s)", ap.StageOrder, ap.StageName)
			m.Body = fmt.Sprintf("You have an approval task %s for %s. Sign in to review.", ap.ApprovalRequestID, ap.OperationType)
		case walletevents.ApprovalStageCompleted:
			m.Subject = fmt.Sprintf("Approval stage %d completed", ap.StageOrder)
			m.Body = fmt.Sprintf("Stage %s completed for approval request %s.", ap.StageName, ap.ApprovalRequestID)
		case walletevents.ApprovalApproved:
			m.Subject = fmt.Sprintf("Approval granted for %s", ap.OperationType)
			m.Body = fmt.Sprintf("Approval request %s has passed all policy checks and is queued for execution.", ap.ApprovalRequestID)
		case walletevents.ApprovalRejected:
			m.Subject = fmt.Sprintf("Approval request rejected: %s", ap.OperationType)
			m.Body = fmt.Sprintf("Approval request %s was rejected (%s).", ap.ApprovalRequestID, ap.Reason)
		case walletevents.ApprovalExpiringSoon:
			m.Subject = fmt.Sprintf("Approval request expiring soon: %s", ap.ApprovalRequestID)
			m.Body = fmt.Sprintf("Approval request %s for %s will expire shortly unless reviewed.", ap.ApprovalRequestID, ap.OperationType)
		case walletevents.ApprovalExpired:
			m.Subject = fmt.Sprintf("Approval request expired: %s", ap.OperationType)
			m.Body = fmt.Sprintf("Approval request %s expired without execution.", ap.ApprovalRequestID)
		case walletevents.ApprovalEscalated:
			m.Subject = fmt.Sprintf("Approval request escalated: %s", ap.OperationType)
			m.Body = fmt.Sprintf("Approval request %s was escalated to role %s.", ap.ApprovalRequestID, ap.StageName)
		case walletevents.ApprovalCancelled:
			m.Subject = fmt.Sprintf("Approval request cancelled: %s", ap.OperationType)
			m.Body = fmt.Sprintf("Approval request %s was cancelled (%s).", ap.ApprovalRequestID, ap.Reason)
		case walletevents.ApprovalOverridden:
			m.Subject = fmt.Sprintf("Administrative override on approval %s", ap.ApprovalRequestID)
			m.Body = fmt.Sprintf("Authorized administrative override applied to %s (%s).", ap.OperationType, ap.Reason)
		case walletevents.ApprovalExecutionStarted:
			m.Subject = fmt.Sprintf("Approved execution started: %s", ap.OperationType)
			m.Body = fmt.Sprintf("Originating service execution started for approval request %s.", ap.ApprovalRequestID)
		case walletevents.ApprovalExecutionSucceeded:
			m.Subject = fmt.Sprintf("Approved execution succeeded: %s", ap.OperationType)
			m.Body = fmt.Sprintf("Approval request %s executed cleanly (ref: %s).", ap.ApprovalRequestID, ap.ExecutionRef)
		case walletevents.ApprovalExecutionFailed:
			m.Subject = fmt.Sprintf("Approved execution failed: %s", ap.OperationType)
			m.Body = fmt.Sprintf("Execution for approval request %s did not succeed (%s).", ap.ApprovalRequestID, ap.Reason)
		}
	default:
		return m, false, nil
	}
	return m, true, nil
}

// money formats minor units for people: 1500 USD is 15.00 USD. The yen has no
// minor units.
func money(amount int64, currency string) string {
	if currency == "JPY" {
		return fmt.Sprintf("%d JPY", amount)
	}
	return fmt.Sprintf("%d.%02d %s", amount/100, amount%100, currency)
}
