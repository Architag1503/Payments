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
