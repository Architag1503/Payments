package main

import (
	"context"
	"strings"

	"github.com/fiston-user/payments/internal/approval"
	"github.com/fiston-user/payments/internal/checkout"
	"github.com/fiston-user/payments/internal/escrow"
	"github.com/google/uuid"
)

type disputeEscrowBridge struct {
	svc *escrow.Service
}

func (b *disputeEscrowBridge) RestrictEscrowForDispute(ctx context.Context, escrowID, merchantID, disputeID uuid.UUID, reason string) error {
	if b == nil || b.svc == nil || escrowID == uuid.Nil {
		return nil
	}
	_, err := b.svc.OpenDispute(ctx, merchantID, true, escrowID, reason)
	return err
}

func (b *disputeEscrowBridge) ReleaseEscrowRestriction(ctx context.Context, escrowID, merchantID, disputeID uuid.UUID, resolution, reason string) error {
	if b == nil || b.svc == nil || escrowID == uuid.Nil {
		return nil
	}
	res := strings.ToLower(strings.TrimSpace(resolution))
	if res == "" {
		res = "resume"
	}
	_, err := b.svc.ResolveDispute(ctx, merchantID, true, escrowID, "disp-res-"+disputeID.String(), escrow.ResolveDisputeInput{
		Resolution: res,
		Reason:     reason,
	})
	return err
}

type disputeRefundBridge struct {
	svc *checkout.Service
}

func (b *disputeRefundBridge) ExecuteDisputeRefund(ctx context.Context, merchantID, paymentID uuid.UUID, amount int64, reason, scenario, idempotencyKey string) (uuid.UUID, *uuid.UUID, string, string, string, error) {
	res, err := b.svc.RefundPayment(approval.BypassApprovalContext(ctx), merchantID, true, paymentID, idempotencyKey, checkout.RefundPaymentInput{
		Amount:   amount,
		Reason:   reason,
		Scenario: scenario,
	})
	if err != nil {
		return uuid.Nil, nil, "", "", "", err
	}
	return res.Refund.ID, res.Refund.SettleTxID, res.Refund.Status, res.Refund.FailureCode, res.Refund.FailureReason, nil
}
