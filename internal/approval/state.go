// Package approval implements Milestone 7 Enterprise Approval Workflows,
// Versioned Policy Matching, Maker-Checker Controls, Cryptographic Request
// Snapshots, Live Server-Side RBAC Memberships, and Durable Execution Dispatch.
package approval

import (
	"context"
	"slices"
	"strings"
)

// OperationType enumerates supported financial and governance operations
// that can be protected by approval policies.
type OperationType string

const (
	OpEscrowRelease          OperationType = "escrow.release"
	OpEscrowRefund           OperationType = "escrow.refund"
	OpPayoutInitiate         OperationType = "payout.initiate"
	OpSplitConfigChange      OperationType = "split_config.change"
	OpPaymentRefund          OperationType = "payment.refund"
	OpWalletTransfer         OperationType = "wallet.transfer"
	OpSubscriptionPlanChange OperationType = "subscription.plan_change"
	OpSubscriptionCancel     OperationType = "subscription.cancel"
	OpPolicyActivate         OperationType = "policy.activate"
	OpDisputeSubmitEvidence  OperationType = "dispute.submit_evidence"
	OpDisputeWithdraw        OperationType = "dispute.withdraw"
	OpDisputeAdjustment      OperationType = "dispute.financial_adjustment"
	OpDisputeRefund          OperationType = "dispute.discretionary_refund"
)

// Valid reports whether op is a recognized real Paynest operation.
func (op OperationType) Valid() bool {
	switch op {
	case OpEscrowRelease, OpEscrowRefund, OpPayoutInitiate, OpSplitConfigChange,
		OpPaymentRefund, OpWalletTransfer, OpSubscriptionPlanChange, OpSubscriptionCancel,
		OpPolicyActivate, OpDisputeSubmitEvidence, OpDisputeWithdraw,
		OpDisputeAdjustment, OpDisputeRefund:
		return true
	default:
		return false
	}
}

// MonetaryAmountRequired reports whether amount_minor > 0 is mandatory for op.
func (op OperationType) MonetaryAmountRequired() bool {
	switch op {
	case OpSplitConfigChange, OpSubscriptionPlanChange, OpSubscriptionCancel, OpPolicyActivate,
		OpDisputeWithdraw:
		return false
	default:
		return true
	}
}

// ApprovalState represents the formal workflow state of an approval_requests record.
type ApprovalState string

const (
	StateDraft                   ApprovalState = "DRAFT"
	StatePendingApproval         ApprovalState = "PENDING_APPROVAL"
	StateInReview                ApprovalState = "IN_REVIEW"
	StateApproved                ApprovalState = "APPROVED"
	StateRejected                ApprovalState = "REJECTED"
	StateExpired                 ApprovalState = "EXPIRED"
	StateCancelled               ApprovalState = "CANCELLED"
	StateExecutionQueued         ApprovalState = "EXECUTION_QUEUED"
	StateExecuting               ApprovalState = "EXECUTING"
	StateExecutionSucceeded      ApprovalState = "EXECUTION_SUCCEEDED"
	StateExecutionFailed         ApprovalState = "EXECUTION_FAILED"
	StateExecutionRequiresReview ApprovalState = "EXECUTION_REQUIRES_REVIEW"
)

var allowedTransitions = map[ApprovalState][]ApprovalState{
	StateDraft: {
		StatePendingApproval, StateCancelled,
	},
	StatePendingApproval: {
		StatePendingApproval, StateInReview, StateApproved,
		StateRejected, StateExpired, StateCancelled, StateExecutionRequiresReview,
	},
	StateInReview: {
		StateInReview, StateApproved,
		StateRejected, StateExpired, StateCancelled, StateExecutionRequiresReview,
	},
	StateApproved: {
		StateExecutionQueued, StateExpired, StateCancelled, StateExecutionRequiresReview,
	},
	StateExecutionQueued: {
		StateExecuting, StateExecutionSucceeded, StateExecutionFailed, StateExecutionRequiresReview, StateCancelled,
	},
	StateExecuting: {
		StateExecutionQueued, StateExecutionSucceeded, StateExecutionFailed, StateExecutionRequiresReview,
	},
	StateExecutionRequiresReview: {
		StateExecutionQueued, StateExecutionSucceeded, StateExecutionFailed, StateCancelled,
	},
}

// CanBecome reports whether a transition from s to next is legally allowed.
func (s ApprovalState) CanBecome(next ApprovalState) bool {
	return slices.Contains(allowedTransitions[s], next)
}

// Terminal reports whether s allows no further workflow or execution transitions.
func (s ApprovalState) Terminal() bool {
	return s == StateRejected || s == StateExpired || s == StateCancelled ||
		s == StateExecutionSucceeded || s == StateExecutionFailed
}

// StageState tracks per-stage activation & quorum status.
type StageState string

const (
	StagePending   StageState = "PENDING"
	StageActive    StageState = "ACTIVE"
	StageCompleted StageState = "COMPLETED"
	StageRejected  StageState = "REJECTED"
	StageCancelled StageState = "CANCELLED"
	StageExpired   StageState = "EXPIRED"
)

// ExecutionState tracks durable approval_execution_records dispatch state.
type ExecutionState string

const (
	ExecQueued         ExecutionState = "QUEUED"
	ExecExecuting      ExecutionState = "EXECUTING"
	ExecSucceeded      ExecutionState = "SUCCEEDED"
	ExecFailed         ExecutionState = "FAILED"
	ExecRequiresReview ExecutionState = "REQUIRES_REVIEW"
	ExecCancelled      ExecutionState = "CANCELLED"
)

// StageMode determines how multi-level stages unlock.
const (
	StageModeSequential = "sequential"
	StageModeParallel   = "parallel"
)

// Fine-grained RBAC permissions defined cleanly across the platform.
const (
	PermPolicyRead      = "approval.policy.read"
	PermPolicyCreate    = "approval.policy.create"
	PermPolicyUpdate    = "approval.policy.update"
	PermPolicyActivate  = "approval.policy.activate"
	PermRequestCreate   = "approval.request.create"
	PermRequestRead     = "approval.request.read"
	PermRequestCancel   = "approval.request.cancel"
	PermRequestApprove  = "approval.request.approve"
	PermRequestReject   = "approval.request.reject"
	PermRequestEscalate = "approval.request.escalate"
	PermAuditRead       = "approval.audit.read"
	PermAdminOverride   = "approval.admin.override"
)

// ValidPermission checks whether perm is a known approval permission constant.
func ValidPermission(perm string) bool {
	switch perm {
	case PermPolicyRead, PermPolicyCreate, PermPolicyUpdate, PermPolicyActivate,
		PermRequestCreate, PermRequestRead, PermRequestCancel, PermRequestApprove,
		PermRequestReject, PermRequestEscalate, PermAuditRead, PermAdminOverride:
		return true
	default:
		return false
	}
}

// Role names assignable in merchant_memberships.
const (
	RoleMerchantOwner      = "merchant_owner"
	RoleFinanceMaker       = "finance_maker"
	RoleFinanceChecker     = "finance_checker"
	RoleFinanceManager     = "finance_manager"
	RoleSeniorApprover     = "senior_approver"
	RoleComplianceReviewer = "compliance_reviewer"
	RolePlatformAdmin      = "platform_admin"
	RoleReadOnlyAuditor    = "read_only_auditor"
)

// DefaultRolePermissions maps each enterprise role to its least-privilege permission set.
// Note: merchant_owner and platform_admin deliberately exclude approval.request.approve
// by default to enforce maker-checker and policy-admin separation of duties.
var DefaultRolePermissions = map[string][]string{
	RoleMerchantOwner: {
		PermPolicyRead, PermPolicyCreate, PermPolicyUpdate, PermPolicyActivate,
		PermRequestCreate, PermRequestRead, PermRequestCancel, PermAuditRead,
	},
	RoleFinanceMaker: {
		PermRequestCreate, PermRequestRead, PermRequestCancel,
	},
	RoleFinanceChecker: {
		PermRequestRead, PermRequestApprove, PermRequestReject,
	},
	RoleFinanceManager: {
		PermPolicyRead, PermRequestCreate, PermRequestRead,
		PermRequestApprove, PermRequestReject, PermRequestEscalate,
	},
	RoleSeniorApprover: {
		PermRequestRead, PermRequestApprove, PermRequestReject,
		PermRequestEscalate, PermAuditRead,
	},
	RoleComplianceReviewer: {
		PermPolicyRead, PermRequestRead, PermRequestApprove,
		PermRequestReject, PermAuditRead,
	},
	RolePlatformAdmin: {
		PermPolicyRead, PermRequestRead, PermAuditRead,
		PermRequestEscalate, PermAdminOverride,
	},
	RoleReadOnlyAuditor: {
		PermPolicyRead, PermRequestRead, PermAuditRead,
	},
}

// ValidRole reports whether role is supported in merchant_memberships.
func ValidRole(role string) bool {
	_, ok := DefaultRolePermissions[role]
	return ok
}

type (
	bypassKey   struct{}
	idempCtxKey struct{}
)

// BypassApprovalContext marks an internal execution call originating exclusively
// from the durable approval execution dispatcher after full policy satisfaction
// and SHA-256 integrity verification. Never derivable from external HTTP requests.
func BypassApprovalContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, bypassKey{}, true)
}

// WithoutApprovalBypass clears the execution bypass marker when evaluating
// nested downstream operation policies (e.g. payout.initiate inside an approved escrow.release).
func WithoutApprovalBypass(ctx context.Context) context.Context {
	return context.WithValue(ctx, bypassKey{}, false)
}

// IsApprovalBypassed reports whether ctx carries an internal trusted execution bypass marker.
func IsApprovalBypassed(ctx context.Context) bool {
	v, _ := ctx.Value(bypassKey{}).(bool)
	return v
}

// WithIdempotencyKey propagates the HTTP Idempotency-Key header through existing service signatures.
func WithIdempotencyKey(ctx context.Context, key string) context.Context {
	return context.WithValue(ctx, idempCtxKey{}, strings.TrimSpace(key))
}

// IdempotencyKeyFromContext returns the propagated Idempotency-Key or fallback if omitted.
func IdempotencyKeyFromContext(ctx context.Context, fallback string) string {
	if v, _ := ctx.Value(idempCtxKey{}).(string); v != "" {
		return v
	}
	return fallback
}
