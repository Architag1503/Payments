package subscription

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/fiston-user/payments/internal/approval"
	"github.com/jackc/pgx/v5"
)

// SetApprovalService wires configurable policy checks & registers OpSubscriptionPlanChange
// and OpSubscriptionCancel execution adapters and verifiers.
func (s *Service) SetApprovalService(a *approval.Service) {
	s.approvals = a
	if a == nil {
		return
	}

	a.RegisterVerifier(approval.OpSubscriptionPlanChange, func(ctx context.Context, snap approval.ApprovalSnapshot) error {
		sub, err := s.q().GetSubscriptionByID(ctx, snap.TargetID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSubscriptionNotFound
		}
		if err != nil {
			return err
		}
		if sub.MerchantID != snap.MerchantID || sub.Currency != snap.Currency {
			return approval.ErrDigestMismatch
		}
		return nil
	})
	a.RegisterAdapter(approval.OpSubscriptionPlanChange, func(ctx context.Context, req approval.ExecutionRequest) (approval.ExecutionResult, error) {
		var p ChangePlanInput
		if err := json.Unmarshal(req.CanonicalParams, &p); err != nil {
			return approval.ExecutionResult{TerminalFailure: true, FailureCode: "invalid_params", FailureReason: err.Error()}, nil
		}
		res, err := s.ChangePlan(ctx, req.MerchantID, true, req.TargetID, p)
		if err != nil {
			if errors.Is(err, ErrSubscriptionNotFound) || errors.Is(err, ErrPlanNotFound) ||
				errors.Is(err, ErrPlanInactive) || errors.Is(err, ErrInvalidTransition) {
				return approval.ExecutionResult{TerminalFailure: true, FailureCode: "plan_change_ineligible", FailureReason: err.Error()}, nil
			}
			return approval.ExecutionResult{}, err
		}
		return approval.ExecutionResult{ResultRef: res.Subscription.ID.String()}, nil
	})

	a.RegisterVerifier(approval.OpSubscriptionCancel, func(ctx context.Context, snap approval.ApprovalSnapshot) error {
		sub, err := s.q().GetSubscriptionByID(ctx, snap.TargetID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrSubscriptionNotFound
		}
		if err != nil {
			return err
		}
		if sub.MerchantID != snap.MerchantID || sub.Currency != snap.Currency {
			return approval.ErrDigestMismatch
		}
		return nil
	})
	a.RegisterAdapter(approval.OpSubscriptionCancel, func(ctx context.Context, req approval.ExecutionRequest) (approval.ExecutionResult, error) {
		var p struct {
			Immediate bool   `json:"immediate"`
			Reason    string `json:"reason"`
		}
		_ = json.Unmarshal(req.CanonicalParams, &p)
		sub, err := s.CancelSubscription(ctx, req.MerchantID, true, req.TargetID, p.Immediate, p.Reason)
		if err != nil {
			if errors.Is(err, ErrSubscriptionNotFound) || errors.Is(err, ErrInvalidTransition) {
				return approval.ExecutionResult{TerminalFailure: true, FailureCode: "cancel_ineligible", FailureReason: err.Error()}, nil
			}
			return approval.ExecutionResult{}, err
		}
		return approval.ExecutionResult{ResultRef: sub.ID.String()}, nil
	})
}
