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

	subEvt, _ := events.New(walletevents.SubscriptionPastDue, pid, walletevents.SubscriptionEvent{
		SubscriptionID: pid, MerchantID: merchantID, CustomerID: customerID,
		AmountMinor: 49900, Currency: "INR", Status: "PAST_DUE", FailureReason: "card declined",
	})
	smsg, ok, err := compose(subEvt)
	if err != nil || !ok || smsg.UserID != customerID {
		t.Fatalf("SubscriptionPastDue compose failed: %+v ok=%v err=%v", smsg, ok, err)
	}

	invEvt, _ := events.New(walletevents.InvoicePaid, pid, walletevents.InvoiceEvent{
		InvoiceID: pid, InvoiceNumber: "INV-1234-000001", MerchantID: merchantID, CustomerID: customerID,
		TotalMinor: 49900, Currency: "INR", Status: "PAID",
	})
	imsg, ok, err := compose(invEvt)
	if err != nil || !ok || imsg.Subject != "Invoice INV-1234-000001 paid" {
		t.Fatalf("InvoicePaid compose failed: %+v ok=%v err=%v", imsg, ok, err)
	}

	escEvt, _ := events.New(walletevents.EscrowHeld, pid, walletevents.EscrowEvent{
		EscrowID: pid, MerchantID: merchantID, Amount: 1000000, RemainingHeld: 1000000, Currency: "INR", Status: "HELD",
	})
	emsg, ok, err := compose(escEvt)
	if err != nil || !ok || emsg.UserID != merchantID || emsg.Subject != "Escrow funds held: 10000.00 INR" {
		t.Fatalf("EscrowHeld compose failed: %+v ok=%v err=%v", emsg, ok, err)
	}

	poEvt, _ := events.New(walletevents.PayoutSucceeded, pid, walletevents.PayoutEvent{
		PayoutID: pid, MerchantID: merchantID, BeneficiaryID: customerID, ProviderCode: "sandbox_a",
		ProviderPayoutRef: "po_123", Amount: 300000, Currency: "INR", Status: "SUCCEEDED",
	})
	pmsg, ok, err := compose(poEvt)
	if err != nil || !ok || pmsg.UserID != merchantID || pmsg.Subject != "Beneficiary payout succeeded: 3000.00 INR" {
		t.Fatalf("PayoutSucceeded compose failed: %+v ok=%v err=%v", pmsg, ok, err)
	}

	apEvt, _ := events.New(walletevents.ApprovalAssigned, pid, walletevents.ApprovalEvent{
		ApprovalRequestID: pid, MerchantID: merchantID, InitiatedBy: customerID,
		AssigneeIDs: []uuid.UUID{customerID}, OperationType: "escrow.release",
		TargetID: pid, AmountMinor: 1000000, Currency: "INR", StageOrder: 1, StageName: "Finance Checker", Status: "PENDING_APPROVAL",
	})
	amsg, ok, err := compose(apEvt)
	if err != nil || !ok || amsg.UserID != customerID || amsg.Subject != "Action required: approval stage 1 (Finance Checker)" {
		t.Fatalf("ApprovalAssigned compose failed: %+v ok=%v err=%v", amsg, ok, err)
	}

	dispEvt, _ := events.New(walletevents.DisputeEvidenceRequested, pid, walletevents.DisputeEvent{
		DisputeID: pid, MerchantID: merchantID, Category: "card_chargeback",
		Status: "EVIDENCE_REQUIRED", NormalizedReason: "product_not_received",
		Amount: 100000, Currency: "INR",
	})
	dmsg, ok, err := compose(dispEvt)
	if err != nil || !ok || dmsg.UserID != merchantID || !contains(dmsg.Subject, "Evidence required for dispute") {
		t.Fatalf("DisputeEvidenceRequested compose failed: %+v ok=%v err=%v", dmsg, ok, err)
	}

	bEvt, _ := events.New(walletevents.BudgetThresholdReached, pid, walletevents.BudgetThresholdEvent{
		AlertID: pid, BudgetID: pid, BudgetPeriodID: pid, TenantID: customerID, OwnerUserID: customerID,
		BudgetName: "Monthly Groceries", ThresholdPct: 75, UtilizationBps: 7600,
		SpentMinor: 1520000, LimitAmountMinor: 2000000, Currency: "INR",
	})
	bmsg, ok, err := compose(bEvt)
	if err != nil || !ok || bmsg.UserID != customerID || !contains(bmsg.Subject, "Budget alert (75%)") {
		t.Fatalf("BudgetThresholdReached compose failed: %+v ok=%v err=%v", bmsg, ok, err)
	}

	gEvt, _ := events.New(walletevents.SavingsGoalCompleted, pid, walletevents.SavingsGoalEvent{
		GoalID: pid, TenantID: customerID, OwnerUserID: customerID,
		Name: "Emergency Fund", TargetAmountMinor: 10000000, CurrentAmountMinor: 10000000, Currency: "INR", Status: "COMPLETED",
	})
	gmsg, ok, err := compose(gEvt)
	if err != nil || !ok || gmsg.UserID != customerID || !contains(gmsg.Subject, "Savings goal completed") {
		t.Fatalf("SavingsGoalCompleted compose failed: %+v ok=%v err=%v", gmsg, ok, err)
	}
}

func contains(s, sub string) bool { return len(s) >= len(sub) && (s == sub || indexStr(s, sub) >= 0) }
func indexStr(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
