package notification

import (
	"testing"

	"github.com/fiston-user/payments/internal/platform/events"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
)

func TestComposePaymentEvents(t *testing.T) {
	merchantID := uuid.New()
	customerID := uuid.New()
	pid := uuid.New()

	okEvt, err := events.New(walletevents.PaymentSucceeded, pid, walletevents.PaymentEvent{
		PaymentID:     pid,
		MerchantID:    merchantID,
		Amount:        250000,
		Currency:      "INR",
		PaymentMethod: "paynest_wallet",
		Status:        "SUCCEEDED",
	})
	if err != nil {
		t.Fatal(err)
	}
	msg, ok, err := compose(okEvt)
	if err != nil || !ok || msg.UserID != merchantID || msg.Subject != "Payment received: 2500.00 INR" {
		t.Fatalf("PaymentSucceeded compose: msg=%+v ok=%v err=%v", msg, ok, err)
	}

	failEvt, err := events.New(walletevents.PaymentFailed, pid, walletevents.PaymentEvent{
		PaymentID:     pid,
		MerchantID:    merchantID,
		CustomerID:    &customerID,
		Amount:        250000,
		Currency:      "INR",
		PaymentMethod: "paynest_wallet",
		Status:        "FAILED",
		FailureCode:   "insufficient_funds",
		FailureReason: "insufficient wallet balance",
	})
	if err != nil {
		t.Fatal(err)
	}
	fmsg, ok, err := compose(failEvt)
	if err != nil || !ok || fmsg.UserID != customerID || fmsg.Subject != "Payment failed: 2500.00 INR" {
		t.Fatalf("PaymentFailed compose: msg=%+v ok=%v err=%v", fmsg, ok, err)
	}
}
