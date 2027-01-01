package dispute_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/fiston-user/payments/internal/dispute"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/provider/sandbox"
	"github.com/google/uuid"
)

func TestDisputeStateMachineTransitions(t *testing.T) {
	t.Parallel()
	// Valid internal lifecycle path
	if err := dispute.ValidateTransition(dispute.StatusOpen, dispute.StatusUnderReview, dispute.CategoryInternalDispute, dispute.SourceInternalReview, false); err != nil {
		t.Fatalf("OPEN->UNDER_REVIEW: %v", err)
	}
	if err := dispute.ValidateTransition(dispute.StatusUnderReview, dispute.StatusNeedsInformation, dispute.CategoryInternalDispute, dispute.SourceInternalReview, false); err != nil {
		t.Fatalf("UNDER_REVIEW->NEEDS_INFORMATION: %v", err)
	}
	if err := dispute.ValidateTransition(dispute.StatusClosed, dispute.StatusUnderReview, dispute.CategoryInternalDispute, dispute.SourceInternalReview, false); err != nil {
		t.Fatalf("internal CLOSED->UNDER_REVIEW reopen should succeed: %v", err)
	}

	// External chargebacks cannot jump directly from internal review to WON/LOST/CLOSED reopen.
	err := dispute.ValidateTransition(dispute.StatusSubmitted, dispute.StatusWon, dispute.CategoryCardChargeback, dispute.SourceInternalReview, false)
	if !errors.Is(err, dispute.ErrProviderOutcomeRequired) {
		t.Fatalf("expected ErrProviderOutcomeRequired, got %v", err)
	}
	if err := dispute.ValidateTransition(dispute.StatusSubmitted, dispute.StatusWon, dispute.CategoryCardChargeback, dispute.SourceProviderWebhook, false); err != nil {
		t.Fatalf("provider webhook SUBMITTED->WON failed: %v", err)
	}
	err = dispute.ValidateTransition(dispute.StatusClosed, dispute.StatusUnderReview, dispute.CategoryCardChargeback, dispute.SourceInternalReview, false)
	if !errors.Is(err, dispute.ErrInvalidTransition) {
		t.Fatalf("external chargeback reopen should fail, got %v", err)
	}

	// Expired late evidence submission blocked unless provider explicitly permits late submission.
	err = dispute.ValidateTransition(dispute.StatusExpired, dispute.StatusSubmissionPending, dispute.CategoryCardChargeback, dispute.SourceInternalReview, false)
	if !errors.Is(err, dispute.ErrDeadlineExpired) {
		t.Fatalf("expected ErrDeadlineExpired on EXPIRED->SUBMISSION_PENDING, got %v", err)
	}
	if err := dispute.ValidateTransition(dispute.StatusExpired, dispute.StatusSubmissionPending, dispute.CategoryCardChargeback, dispute.SourceInternalReview, true); err != nil {
		t.Fatalf("late submission permitted provider should allow transition: %v", err)
	}
}

func TestReasonClassificationAndPriority(t *testing.T) {
	t.Parallel()
	if !dispute.ValidReason(dispute.ReasonFraudulent) || dispute.ValidReason("bogus_reason") {
		t.Fatalf("unexpected ValidReason check")
	}
	// Client cannot spoof external PSP reason code on internal disputes.
	_, err := dispute.ClassifyReason(t.Context(), nil, dispute.CategoryInternalDispute, "sandbox", "sandbox_fraud", dispute.ReasonProductNotReceived, 50000, dispute.DefaultHighValueMinor)
	if !errors.Is(err, dispute.ErrReasonInvalid) {
		t.Fatalf("expected ErrReasonInvalid when internal dispute sets external code, got %v", err)
	}

	cls, err := dispute.ClassifyReason(t.Context(), nil, dispute.CategoryInternalDispute, "", "", dispute.ReasonProductNotReceived, 50000, 10_000_00)
	if err != nil || cls.Priority != "normal" || cls.NormalizedReason != dispute.ReasonProductNotReceived {
		t.Fatalf("normal classification mismatch: cls=%+v err=%v", cls, err)
	}
	clsHi, err := dispute.ClassifyReason(t.Context(), nil, dispute.CategoryInternalDispute, "", "", dispute.ReasonProductNotReceived, 20_000_00, 10_000_00)
	if err != nil || clsHi.Priority != "high" {
		t.Fatalf("expected amount escalation to high priority: cls=%+v err=%v", clsHi, err)
	}
}

func TestSensitiveCardDataRejection(t *testing.T) {
	t.Parallel()
	if err := dispute.ValidateNoSensitiveCardData("Order #ORD-9921 damaged on arrival", "tracking 1Z999AA10123"); err != nil {
		t.Fatalf("valid order note rejected: %v", err)
	}
	badInputs := []string{
		"Card used 4111111111111111",
		"cvv: 123 leaked",
		"iban: DE89370400440532013000",
		"sk_live_abc123: token",
	}
	for _, s := range badInputs {
		if err := dispute.ValidateNoSensitiveCardData(s); !errors.Is(err, dispute.ErrCredentialsRejected) {
			t.Fatalf("expected ErrCredentialsRejected for %q, got %v", s, err)
		}
	}
}

func TestProviderCapabilitiesAndSandboxDisputes(t *testing.T) {
	t.Parallel()
	reg := provider.NewRegistry()
	sandbox.RegisterConfigured(reg, sandbox.MultiProviderOptions{MultiProvider: true})

	pa, _ := reg.Get("sandbox_a")
	dpa := pa.(provider.DisputeProvider)
	ref := "dp_sb_unit_" + uuid.NewString()[:8]
	dl := time.Now().UTC().Add(48 * time.Hour)
	pa.(*sandbox.Provider).SeedDispute(provider.DisputeDetails{
		ProviderDisputeRef: ref,
		ProviderPaymentRef: "pay_1",
		Category:           "card_chargeback",
		Status:             provider.DisputeStatusEvidenceRequired,
		ProviderReasonCode: "sandbox_not_received",
		Amount:             100000,
		Currency:           "INR",
		DeadlineAt:         &dl,
	})
	det, err := dpa.GetDispute(t.Context(), ref)
	if err != nil || !det.Simulated || det.ProviderDisputeRef != ref {
		t.Fatalf("sandbox_a GetDispute: det=%+v err=%v", det, err)
	}

	// sandbox_b supports evidence submission but explicitly rejects file upload & withdrawal.
	pb, _ := reg.Get("sandbox_b")
	dpb := pb.(provider.DisputeProvider)
	if _, err := dpb.UploadEvidenceFile(t.Context(), provider.EvidenceUploadRequest{}); !errors.Is(err, provider.ErrEvidenceUploadNotSupported) {
		t.Fatalf("sandbox_b upload expected unsupported error, got %v", err)
	}
	if _, err := dpb.WithdrawDispute(t.Context(), provider.WithdrawDisputeRequest{}); !errors.Is(err, provider.ErrDisputeWithdrawalNotSupported) {
		t.Fatalf("sandbox_b withdraw expected unsupported error, got %v", err)
	}

	// sandbox_c does not support retrieval or evidence submission at all.
	pc, _ := reg.Get("sandbox_c")
	dpc := pc.(provider.DisputeProvider)
	if _, err := dpc.GetDispute(t.Context(), ref); !errors.Is(err, provider.ErrDisputeRetrievalNotSupported) {
		t.Fatalf("sandbox_c retrieval expected unsupported, got %v", err)
	}
	if _, err := dpc.SubmitDisputeEvidence(t.Context(), provider.SubmitEvidenceRequest{}); !errors.Is(err, provider.ErrEvidenceSubmissionNotSupported) {
		t.Fatalf("sandbox_c submit expected unsupported, got %v", err)
	}

	// Signed webhook verification for chargeback event.
	sbProv := pa.(*sandbox.Provider)
	hdrs, body, err := sbProv.SignWebhook(sandbox.WebhookPayload{
		EventID:            "evt_" + uuid.NewString(),
		EventType:          "chargeback.opened",
		ProviderReference:  "pay_1",
		ProviderDisputeRef: ref,
		Amount:             100000,
		Currency:           "INR",
		ReasonCode:         "sandbox_not_received",
		DeadlineAt:         dl.Format(time.RFC3339),
		FeeAmount:          15000,
		FundsWithheld:      true,
	}, time.Now().UTC())
	if err != nil {
		t.Fatalf("SignWebhook: %v", err)
	}
	evt, err := sbProv.VerifyWebhookSignature(hdrs, body, time.Now().UTC())
	if err != nil || evt.ObjectType != "dispute" || evt.ProviderDisputeRef != ref || !evt.FundsWithheld || evt.FeeAmount != 15000 {
		t.Fatalf("VerifyWebhookSignature unexpected: evt=%+v err=%v", evt, err)
	}
}

func TestClamAVAndUnavailableScanner(t *testing.T) {
	t.Parallel()
	res, err := (dispute.UnavailableScanner{}).Scan(t.Context(), "doc.pdf", "application/pdf", []byte("%PDF-1.4\n"))
	if err != nil || res.Status != "skipped_unavailable" {
		t.Fatalf("UnavailableScanner: %+v err=%v", res, err)
	}

	// Local TCP ClamAV INSTREAM stub verifying FOUND and OK handling cleanly.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				// Read ClamAV zINSTREAM\x00 header + [4B len][payload]... + [0,0,0,0] terminator.
				buf := make([]byte, 4096)
				var received bytes.Buffer
				for {
					n, rErr := conn.Read(buf)
					if n > 0 {
						received.Write(buf[:n])
						if received.Len() >= 4 && bytes.Equal(received.Bytes()[received.Len()-4:], []byte{0, 0, 0, 0}) {
							break
						}
					}
					if rErr != nil {
						break
					}
				}
				if bytes.Contains(received.Bytes(), []byte("EICAR")) {
					_, _ = conn.Write([]byte("stream: Eicar-Test-Signature FOUND\x00"))
				} else {
					_, _ = conn.Write([]byte("stream: OK\x00"))
				}
			}(c)
		}
	}()

	scanner := dispute.ClamAVScanner{Addr: ln.Addr().String(), Timeout: 2 * time.Second}
	cleanRes, err := scanner.Scan(context.Background(), "ok.txt", "text/plain", []byte("delivery receipt signed"))
	if err != nil || cleanRes.Status != "clean" {
		t.Fatalf("ClamAV clean scan failed: %+v err=%v", cleanRes, err)
	}
	badRes, err := scanner.Scan(context.Background(), "bad.txt", "text/plain", []byte("EICAR-STANDARD-ANTIVIRUS-TEST-FILE"))
	if err != nil || badRes.Status != "infected" {
		t.Fatalf("ClamAV infected scan failed: %+v err=%v", badRes, err)
	}
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

var _ = binary.BigEndian
var _ = sha256Hex
