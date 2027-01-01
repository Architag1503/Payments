package approval

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

// Domain errors mapped cleanly through Paynest HTTPX error translation.
var (
	ErrPolicyNotFound       = fmt.Errorf("approval policy %w", apperr.ErrNotFound)
	ErrRequestNotFound      = fmt.Errorf("approval request %w", apperr.ErrNotFound)
	ErrStageNotFound        = fmt.Errorf("approval stage %w", apperr.ErrNotFound)
	ErrMembershipNotFound   = fmt.Errorf("merchant membership %w", apperr.ErrNotFound)
	ErrDelegationNotFound   = fmt.Errorf("approval delegation %w", apperr.ErrNotFound)
	ErrExecutionNotFound    = fmt.Errorf("approval execution record %w", apperr.ErrNotFound)
	ErrPermissionDenied     = fmt.Errorf("%w: caller lacks required permission or role for this merchant operation", apperr.ErrForbidden)
	ErrServiceAccountDenied = fmt.Errorf("%w: service accounts cannot submit human approval decisions", apperr.ErrForbidden)
	ErrMerchantSuspended    = fmt.Errorf("%w: merchant account is suspended for approvals and execution", apperr.ErrForbidden)

	ErrInvalidTransition        = fmt.Errorf("%w: invalid approval workflow state transition", apperr.ErrConflict)
	ErrDuplicateApproverStage   = fmt.Errorf("%w: approver has already recorded a decision for this stage", apperr.ErrConflict)
	ErrDuplicateApproverRequest = fmt.Errorf("%w: policy requires distinct approvers across stages", apperr.ErrConflict)
	ErrStaleVersion             = fmt.Errorf("%w: approval request modified concurrently", apperr.ErrConflict)
	ErrOpenRequestExists        = fmt.Errorf("%w: active approval request already exists for identical operation payload", apperr.ErrConflict)

	ErrMakerCannotApprove      = apperr.NewRule("maker_checker_violation", "maker cannot approve their own financial request")
	ErrBeneficiarySelfApproval = apperr.NewRule("beneficiary_self_approval_blocked", "recipient or beneficiary owner cannot approve their own settlement")
	ErrPolicyCreatorApproval   = apperr.NewRule("policy_creator_approval_blocked", "policy author cannot approve activation of their own policy version")
	ErrStageNotActive          = apperr.NewRule("stage_not_active", "approval stage is not currently active")
	ErrApprovalExpired         = apperr.NewRule("approval_expired", "approval request has expired and cannot be approved or executed")
	ErrDigestMismatch          = apperr.NewRule("request_integrity_mismatch", "approval request payload no longer matches cryptographic snapshot digest")
	ErrNoMatchingPolicy        = apperr.NewRule("no_matching_policy", "no active approval policy matches operation, currency, and amount")
	ErrInvalidPolicy           = apperr.NewRule("invalid_approval_policy", "approval policy configuration is invalid")
	ErrCredentialsRejected     = apperr.NewRule("raw_credentials_rejected", "raw card numbers, CVVs, banking credentials, or secrets are prohibited")
)

// ApprovalRequiredError is returned cleanly when an originating service operation
// requires multi-party maker-checker approval prior to execution (HTTP 202 Accepted).
type ApprovalRequiredError struct {
	Request ApprovalRequest `json:"approval_request"`
}

func (e *ApprovalRequiredError) Error() string {
	return fmt.Sprintf("approval required: request %s (%s)", e.Request.ID, e.Request.Status)
}

// IsApprovalRequired unpacks *ApprovalRequiredError when an operation was safely gated.
func IsApprovalRequired(err error) (*ApprovalRequiredError, bool) {
	var ar *ApprovalRequiredError
	if errors.As(err, &ar) {
		return ar, true
	}
	return nil, false
}

// Domain DTOs & read models.

type MerchantControl struct {
	MerchantID    uuid.UUID  `json:"merchant_id"`
	Status        string     `json:"status"`
	SuspendReason string     `json:"suspend_reason,omitempty"`
	UpdatedBy     *uuid.UUID `json:"updated_by,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}

type MerchantMembership struct {
	ID          uuid.UUID  `json:"id"`
	MerchantID  uuid.UUID  `json:"merchant_id"`
	UserID      uuid.UUID  `json:"user_id"`
	RoleName    string     `json:"role_name"`
	Permissions []string   `json:"permissions"`
	Status      string     `json:"status"`
	GrantedBy   uuid.UUID  `json:"granted_by"`
	RevokedBy   *uuid.UUID `json:"revoked_by,omitempty"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
	Version     int64      `json:"version"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

type PolicyStageSpec struct {
	StageOrder          int32    `json:"stage_order"`
	Name                string   `json:"name"`
	AllowedRoles        []string `json:"allowed_roles"`
	RequiredPermissions []string `json:"required_permissions,omitempty"`
	ExcludedRoles       []string `json:"excluded_roles,omitempty"`
	MinApprovals        int32    `json:"min_approvals"`
	QuorumTotal         int32    `json:"quorum_total,omitempty"`
	AllowSelfApproval   bool     `json:"allow_self_approval,omitempty"`
}

type PolicyVersion struct {
	ID                          uuid.UUID         `json:"id"`
	PolicyID                    uuid.UUID         `json:"policy_id"`
	MerchantID                  uuid.UUID         `json:"merchant_id"`
	Version                     int32             `json:"version"`
	OperationType               string            `json:"operation_type"`
	Currency                    string            `json:"currency,omitempty"`
	MinAmountMinor              int64             `json:"min_amount_minor"`
	MaxAmountMinor              *int64            `json:"max_amount_minor,omitempty"`
	RiskLevels                  []string          `json:"risk_levels,omitempty"`
	Priority                    int32             `json:"priority"`
	StageMode                   string            `json:"stage_mode"`
	RequireMakerChecker         bool              `json:"require_maker_checker"`
	AllowMultiSlotSameApprover  bool              `json:"allow_multi_slot_same_approver"`
	BlockBeneficiaryApprover    bool              `json:"block_beneficiary_approver"`
	BlockPolicyCreatorApproval  bool              `json:"block_policy_creator_approval"`
	RequireActivationApproval   bool              `json:"require_activation_approval"`
	AllowControlledReevaluation bool              `json:"allow_controlled_reevaluation"`
	ApprovalTTLSeconds          int64             `json:"approval_ttl_seconds"`
	ExpiringNoticeSeconds       int64             `json:"expiring_notice_seconds"`
	EscalationAfterSeconds      int64             `json:"escalation_after_seconds"`
	EscalationRole              string            `json:"escalation_role,omitempty"`
	EffectiveFrom               time.Time         `json:"effective_from"`
	EffectiveUntil              *time.Time        `json:"effective_until,omitempty"`
	CreatedBy                   uuid.UUID         `json:"created_by"`
	ChangeReason                string            `json:"change_reason,omitempty"`
	Stages                      []PolicyStageSpec `json:"stages,omitempty"`
	CreatedAt                   time.Time         `json:"created_at"`
}

type ApprovalPolicy struct {
	ID             uuid.UUID       `json:"id"`
	MerchantID     uuid.UUID       `json:"merchant_id"`
	Name           string          `json:"name"`
	Description    string          `json:"description,omitempty"`
	OperationType  string          `json:"operation_type"`
	Currency       string          `json:"currency,omitempty"`
	Active         bool            `json:"active"`
	CurrentVersion int32           `json:"current_version"`
	ActiveVersion  *int32          `json:"active_version,omitempty"`
	CreatedBy      uuid.UUID       `json:"created_by"`
	UpdatedBy      *uuid.UUID      `json:"updated_by,omitempty"`
	Versions       []PolicyVersion `json:"versions,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

type ApprovalRequest struct {
	ID                 uuid.UUID  `json:"id"`
	MerchantID         uuid.UUID  `json:"merchant_id"`
	OperationType      string     `json:"operation_type"`
	TargetType         string     `json:"target_type"`
	TargetID           uuid.UUID  `json:"target_id"`
	AmountMinor        int64      `json:"amount_minor"`
	Currency           string     `json:"currency,omitempty"`
	RiskLevel          string     `json:"risk_level"`
	InitiatedBy        uuid.UUID  `json:"initiated_by"`
	PolicyID           uuid.UUID  `json:"policy_id"`
	PolicyVersion      int32      `json:"policy_version"`
	PolicyVersionID    uuid.UUID  `json:"policy_version_id"`
	StageMode          string     `json:"stage_mode"`
	CurrentStageOrder  int32      `json:"current_stage_order"`
	TotalStages        int32      `json:"total_stages"`
	RequestDigest      string     `json:"request_digest"`
	Status             string     `json:"status"`
	Reason             string     `json:"reason,omitempty"`
	RejectionReason    string     `json:"rejection_reason,omitempty"`
	CancellationReason string     `json:"cancellation_reason,omitempty"`
	Version            int32      `json:"version"`
	ExpiresAt          time.Time  `json:"expires_at"`
	ExpiringNotifiedAt *time.Time `json:"expiring_notified_at,omitempty"`
	EscalateAt         *time.Time `json:"escalate_at,omitempty"`
	EscalatedAt        *time.Time `json:"escalated_at,omitempty"`
	EscalatedToRole    string     `json:"escalated_to_role,omitempty"`
	ApprovedAt         *time.Time `json:"approved_at,omitempty"`
	RejectedAt         *time.Time `json:"rejected_at,omitempty"`
	ExpiredAt          *time.Time `json:"expired_at,omitempty"`
	CancelledAt        *time.Time `json:"cancelled_at,omitempty"`
	ExecutedAt         *time.Time `json:"executed_at,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

type ApprovalSnapshot struct {
	ApprovalRequestID uuid.UUID       `json:"approval_request_id"`
	MerchantID        uuid.UUID       `json:"merchant_id"`
	InitiatedBy       uuid.UUID       `json:"initiated_by"`
	OperationType     string          `json:"operation_type"`
	TargetType        string          `json:"target_type"`
	TargetID          uuid.UUID       `json:"target_id"`
	AmountMinor       int64           `json:"amount_minor"`
	Currency          string          `json:"currency,omitempty"`
	RecipientRef      string          `json:"recipient_ref,omitempty"`
	RecipientUserID   *uuid.UUID      `json:"recipient_user_id,omitempty"`
	PolicyID          uuid.UUID       `json:"policy_id"`
	PolicyVersion     int32           `json:"policy_version"`
	CanonicalParams   json.RawMessage `json:"canonical_params"`
	DigestSHA256      string          `json:"digest_sha256"`
	CreatedAt         time.Time       `json:"created_at"`
	ExpiresAt         time.Time       `json:"expires_at"`
}

type ApprovalStage struct {
	ID                  uuid.UUID  `json:"id"`
	ApprovalRequestID   uuid.UUID  `json:"approval_request_id"`
	MerchantID          uuid.UUID  `json:"merchant_id"`
	StageOrder          int32      `json:"stage_order"`
	Name                string     `json:"name"`
	AllowedRoles        []string   `json:"allowed_roles"`
	RequiredPermissions []string   `json:"required_permissions"`
	ExcludedRoles       []string   `json:"excluded_roles,omitempty"`
	RequiredApprovals   int32      `json:"required_approvals"`
	ApprovedCount       int32      `json:"approved_count"`
	AllowSelfApproval   bool       `json:"allow_self_approval"`
	Escalated           bool       `json:"escalated"`
	Status              string     `json:"status"`
	ActivatedAt         *time.Time `json:"activated_at,omitempty"`
	CompletedAt         *time.Time `json:"completed_at,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

type ApprovalDecision struct {
	ID                uuid.UUID  `json:"id"`
	ApprovalRequestID uuid.UUID  `json:"approval_request_id"`
	StageID           uuid.UUID  `json:"stage_id"`
	MerchantID        uuid.UUID  `json:"merchant_id"`
	ApproverID        uuid.UUID  `json:"approver_id"`
	DelegatedFrom     *uuid.UUID `json:"delegated_from,omitempty"`
	ActorRole         string     `json:"actor_role"`
	ActorPermissions  []string   `json:"actor_permissions"`
	Decision          string     `json:"decision"`
	Reason            string     `json:"reason,omitempty"`
	RequestDigest     string     `json:"request_digest"`
	CorrelationID     string     `json:"correlation_id,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
}

type ExecutionRecord struct {
	ID                  uuid.UUID       `json:"id"`
	ApprovalRequestID   uuid.UUID       `json:"approval_request_id"`
	MerchantID          uuid.UUID       `json:"merchant_id"`
	OperationType       string          `json:"operation_type"`
	TargetType          string          `json:"target_type"`
	TargetID            uuid.UUID       `json:"target_id"`
	IdempotencyKey      string          `json:"idempotency_key"`
	RequestDigest       string          `json:"request_digest"`
	Status              string          `json:"status"`
	AttemptCount        int32           `json:"attempt_count"`
	MaxAttempts         int32           `json:"max_attempts"`
	NextAttemptAt       time.Time       `json:"next_attempt_at"`
	FencingToken        int64           `json:"fencing_token"`
	ResultRef           string          `json:"result_ref,omitempty"`
	ExecutionLedgerTxID *uuid.UUID      `json:"execution_ledger_tx_id,omitempty"`
	ResultMetadata      json.RawMessage `json:"result_metadata,omitempty"`
	FailureCode         string          `json:"failure_code,omitempty"`
	FailureReason       string          `json:"failure_reason,omitempty"`
	CreatedAt           time.Time       `json:"created_at"`
	UpdatedAt           time.Time       `json:"updated_at"`
	CompletedAt         *time.Time      `json:"completed_at,omitempty"`
}

type ApprovalDelegation struct {
	ID             uuid.UUID  `json:"id"`
	MerchantID     uuid.UUID  `json:"merchant_id"`
	DelegatorID    uuid.UUID  `json:"delegator_id"`
	DelegateID     uuid.UUID  `json:"delegate_id"`
	OperationTypes []string   `json:"operation_types"`
	Status         string     `json:"status"`
	StartsAt       time.Time  `json:"starts_at"`
	ExpiresAt      time.Time  `json:"expires_at"`
	RevokedBy      *uuid.UUID `json:"revoked_by,omitempty"`
	RevokedAt      *time.Time `json:"revoked_at,omitempty"`
	Reason         string     `json:"reason,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

type ApprovalAuditEvent struct {
	ID                int64           `json:"id"`
	ApprovalRequestID *uuid.UUID      `json:"approval_request_id,omitempty"`
	MerchantID        uuid.UUID       `json:"merchant_id"`
	ActorID           string          `json:"actor_id"`
	ActorRole         string          `json:"actor_role,omitempty"`
	ActorPermissions  []string        `json:"actor_permissions,omitempty"`
	EventType         string          `json:"event_type"`
	FromState         string          `json:"from_state,omitempty"`
	ToState           string          `json:"to_state,omitempty"`
	Decision          string          `json:"decision,omitempty"`
	PolicyID          *uuid.UUID      `json:"policy_id,omitempty"`
	PolicyVersion     *int32          `json:"policy_version,omitempty"`
	RequestDigest     string          `json:"request_digest,omitempty"`
	ExecutionRef      string          `json:"execution_ref,omitempty"`
	Reason            string          `json:"reason,omitempty"`
	CorrelationID     string          `json:"correlation_id,omitempty"`
	Metadata          json.RawMessage `json:"metadata,omitempty"`
	CreatedAt         time.Time       `json:"created_at"`
}

type ApprovalDetail struct {
	Request   ApprovalRequest      `json:"request"`
	Snapshot  *ApprovalSnapshot    `json:"snapshot,omitempty"`
	Stages    []ApprovalStage      `json:"stages"`
	Decisions []ApprovalDecision   `json:"decisions"`
	Execution *ExecutionRecord     `json:"execution,omitempty"`
	Audit     []ApprovalAuditEvent `json:"audit"`
}

// Conversion helpers for sqlc pgtype fields.

func toTimePtr(ts pgtype.Timestamptz) *time.Time {
	if !ts.Valid {
		return nil
	}
	t := ts.Time.UTC()
	return &t
}

func pgTime(t time.Time) pgtype.Timestamptz {
	if t.IsZero() {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: t.UTC(), Valid: true}
}

func pgTimePtr(t *time.Time) pgtype.Timestamptz {
	if t == nil || t.IsZero() {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: t.UTC(), Valid: true}
}

func toInt32Ptr(v pgtype.Int4) *int32 {
	if !v.Valid {
		return nil
	}
	val := v.Int32
	return &val
}

func pgInt4Ptr(v *int32) pgtype.Int4 {
	if v == nil {
		return pgtype.Int4{}
	}
	return pgtype.Int4{Int32: *v, Valid: true}
}

func toInt64Ptr(v pgtype.Int8) *int64 {
	if !v.Valid {
		return nil
	}
	val := v.Int64
	return &val
}

func pgInt8Ptr(v *int64) pgtype.Int8 {
	if v == nil {
		return pgtype.Int8{}
	}
	return pgtype.Int8{Int64: *v, Valid: true}
}

func toControl(r walletdb.MerchantControl) MerchantControl {
	return MerchantControl{
		MerchantID:    r.MerchantID,
		Status:        r.Status,
		SuspendReason: r.SuspendReason,
		UpdatedBy:     r.UpdatedBy,
		CreatedAt:     r.CreatedAt.UTC(),
		UpdatedAt:     r.UpdatedAt.UTC(),
	}
}

func toMembership(r walletdb.MerchantMembership) MerchantMembership {
	perms := append([]string(nil), r.Permissions...)
	if perms == nil {
		perms = []string{}
	}
	return MerchantMembership{
		ID:          r.ID,
		MerchantID:  r.MerchantID,
		UserID:      r.UserID,
		RoleName:    r.RoleName,
		Permissions: perms,
		Status:      r.Status,
		GrantedBy:   r.GrantedBy,
		RevokedBy:   r.RevokedBy,
		RevokedAt:   toTimePtr(r.RevokedAt),
		Version:     r.Version,
		CreatedAt:   r.CreatedAt.UTC(),
		UpdatedAt:   r.UpdatedAt.UTC(),
	}
}

func toPolicy(r walletdb.ApprovalPolicy, versions []PolicyVersion) ApprovalPolicy {
	return ApprovalPolicy{
		ID:             r.ID,
		MerchantID:     r.MerchantID,
		Name:           r.Name,
		Description:    r.Description,
		OperationType:  r.OperationType,
		Currency:       r.Currency,
		Active:         r.Active,
		CurrentVersion: r.CurrentVersion,
		ActiveVersion:  toInt32Ptr(r.ActiveVersion),
		CreatedBy:      r.CreatedBy,
		UpdatedBy:      r.UpdatedBy,
		Versions:       versions,
		CreatedAt:      r.CreatedAt.UTC(),
		UpdatedAt:      r.UpdatedAt.UTC(),
	}
}

func toPolicyVersion(r walletdb.ApprovalPolicyVersion, stages []PolicyStageSpec) PolicyVersion {
	return PolicyVersion{
		ID:                          r.ID,
		PolicyID:                    r.PolicyID,
		MerchantID:                  r.MerchantID,
		Version:                     r.Version,
		OperationType:               r.OperationType,
		Currency:                    r.Currency,
		MinAmountMinor:              r.MinAmountMinor,
		MaxAmountMinor:              toInt64Ptr(r.MaxAmountMinor),
		RiskLevels:                  append([]string(nil), r.RiskLevels...),
		Priority:                    r.Priority,
		StageMode:                   r.StageMode,
		RequireMakerChecker:         r.RequireMakerChecker,
		AllowMultiSlotSameApprover:  r.AllowMultiSlotSameApprover,
		BlockBeneficiaryApprover:    r.BlockBeneficiaryApprover,
		BlockPolicyCreatorApproval:  r.BlockPolicyCreatorApproval,
		RequireActivationApproval:   r.RequireActivationApproval,
		AllowControlledReevaluation: r.AllowControlledReevaluation,
		ApprovalTTLSeconds:          r.ApprovalTtlSeconds,
		ExpiringNoticeSeconds:       r.ExpiringNoticeSeconds,
		EscalationAfterSeconds:      r.EscalationAfterSeconds,
		EscalationRole:              r.EscalationRole,
		EffectiveFrom:               r.EffectiveFrom.UTC(),
		EffectiveUntil:              toTimePtr(r.EffectiveUntil),
		CreatedBy:                   r.CreatedBy,
		ChangeReason:                r.ChangeReason,
		Stages:                      stages,
		CreatedAt:                   r.CreatedAt.UTC(),
	}
}

func toRequest(r walletdb.ApprovalRequest) ApprovalRequest {
	return ApprovalRequest{
		ID:                 r.ID,
		MerchantID:         r.MerchantID,
		OperationType:      r.OperationType,
		TargetType:         r.TargetType,
		TargetID:           r.TargetID,
		AmountMinor:        r.AmountMinor,
		Currency:           r.Currency,
		RiskLevel:          r.RiskLevel,
		InitiatedBy:        r.InitiatedBy,
		PolicyID:           r.PolicyID,
		PolicyVersion:      r.PolicyVersion,
		PolicyVersionID:    r.PolicyVersionID,
		StageMode:          r.StageMode,
		CurrentStageOrder:  r.CurrentStageOrder,
		TotalStages:        r.TotalStages,
		RequestDigest:      r.RequestDigest,
		Status:             r.Status,
		Reason:             r.Reason,
		RejectionReason:    r.RejectionReason,
		CancellationReason: r.CancellationReason,
		Version:            r.Version,
		ExpiresAt:          r.ExpiresAt.UTC(),
		ExpiringNotifiedAt: toTimePtr(r.ExpiringNotifiedAt),
		EscalateAt:         toTimePtr(r.EscalateAt),
		EscalatedAt:        toTimePtr(r.EscalatedAt),
		EscalatedToRole:    r.EscalatedToRole,
		ApprovedAt:         toTimePtr(r.ApprovedAt),
		RejectedAt:         toTimePtr(r.RejectedAt),
		ExpiredAt:          toTimePtr(r.ExpiredAt),
		CancelledAt:        toTimePtr(r.CancelledAt),
		ExecutedAt:         toTimePtr(r.ExecutedAt),
		CreatedAt:          r.CreatedAt.UTC(),
		UpdatedAt:          r.UpdatedAt.UTC(),
	}
}

func toSnapshot(r walletdb.ApprovalRequestSnapshot) ApprovalSnapshot {
	p := json.RawMessage(r.CanonicalParams)
	if len(p) == 0 {
		p = json.RawMessage(`{}`)
	}
	return ApprovalSnapshot{
		ApprovalRequestID: r.ApprovalRequestID,
		MerchantID:        r.MerchantID,
		InitiatedBy:       r.InitiatedBy,
		OperationType:     r.OperationType,
		TargetType:        r.TargetType,
		TargetID:          r.TargetID,
		AmountMinor:       r.AmountMinor,
		Currency:          r.Currency,
		RecipientRef:      r.RecipientRef,
		RecipientUserID:   r.RecipientUserID,
		PolicyID:          r.PolicyID,
		PolicyVersion:     r.PolicyVersion,
		CanonicalParams:   p,
		DigestSHA256:      r.DigestSha256,
		CreatedAt:         r.CreatedAt.UTC(),
		ExpiresAt:         r.ExpiresAt.UTC(),
	}
}

func toStage(r walletdb.ApprovalStage) ApprovalStage {
	return ApprovalStage{
		ID:                  r.ID,
		ApprovalRequestID:   r.ApprovalRequestID,
		MerchantID:          r.MerchantID,
		StageOrder:          r.StageOrder,
		Name:                r.Name,
		AllowedRoles:        append([]string(nil), r.AllowedRoles...),
		RequiredPermissions: append([]string(nil), r.RequiredPermissions...),
		ExcludedRoles:       append([]string(nil), r.ExcludedRoles...),
		RequiredApprovals:   r.RequiredApprovals,
		ApprovedCount:       r.ApprovedCount,
		AllowSelfApproval:   r.AllowSelfApproval,
		Escalated:           r.Escalated,
		Status:              r.Status,
		ActivatedAt:         toTimePtr(r.ActivatedAt),
		CompletedAt:         toTimePtr(r.CompletedAt),
		CreatedAt:           r.CreatedAt.UTC(),
		UpdatedAt:           r.UpdatedAt.UTC(),
	}
}

func toDecision(r walletdb.ApprovalDecision) ApprovalDecision {
	return ApprovalDecision{
		ID:                r.ID,
		ApprovalRequestID: r.ApprovalRequestID,
		StageID:           r.StageID,
		MerchantID:        r.MerchantID,
		ApproverID:        r.ApproverID,
		DelegatedFrom:     r.DelegatedFrom,
		ActorRole:         r.ActorRole,
		ActorPermissions:  append([]string(nil), r.ActorPermissions...),
		Decision:          r.Decision,
		Reason:            r.Reason,
		RequestDigest:     r.RequestDigest,
		CorrelationID:     r.CorrelationID,
		CreatedAt:         r.CreatedAt.UTC(),
	}
}

func toExecution(r walletdb.ApprovalExecutionRecord) ExecutionRecord {
	meta := json.RawMessage(r.ResultMetadata)
	if len(meta) == 0 {
		meta = json.RawMessage(`{}`)
	}
	return ExecutionRecord{
		ID:                  r.ID,
		ApprovalRequestID:   r.ApprovalRequestID,
		MerchantID:          r.MerchantID,
		OperationType:       r.OperationType,
		TargetType:          r.TargetType,
		TargetID:            r.TargetID,
		IdempotencyKey:      r.IdempotencyKey,
		RequestDigest:       r.RequestDigest,
		Status:              r.Status,
		AttemptCount:        r.AttemptCount,
		MaxAttempts:         r.MaxAttempts,
		NextAttemptAt:       r.NextAttemptAt.UTC(),
		FencingToken:        r.FencingToken,
		ResultRef:           r.ResultRef,
		ExecutionLedgerTxID: r.ExecutionLedgerTxID,
		ResultMetadata:      meta,
		FailureCode:         r.FailureCode,
		FailureReason:       r.FailureReason,
		CreatedAt:           r.CreatedAt.UTC(),
		UpdatedAt:           r.UpdatedAt.UTC(),
		CompletedAt:         toTimePtr(r.CompletedAt),
	}
}

func toDelegation(r walletdb.ApprovalDelegation) ApprovalDelegation {
	return ApprovalDelegation{
		ID:             r.ID,
		MerchantID:     r.MerchantID,
		DelegatorID:    r.DelegatorID,
		DelegateID:     r.DelegateID,
		OperationTypes: append([]string(nil), r.OperationTypes...),
		Status:         r.Status,
		StartsAt:       r.StartsAt.UTC(),
		ExpiresAt:      r.ExpiresAt.UTC(),
		RevokedBy:      r.RevokedBy,
		RevokedAt:      toTimePtr(r.RevokedAt),
		Reason:         r.Reason,
		CreatedAt:      r.CreatedAt.UTC(),
		UpdatedAt:      r.UpdatedAt.UTC(),
	}
}

func toAuditEvent(r walletdb.ApprovalAuditEvent) ApprovalAuditEvent {
	meta := json.RawMessage(r.Metadata)
	if len(meta) == 0 {
		meta = json.RawMessage(`{}`)
	}
	return ApprovalAuditEvent{
		ID:                r.ID,
		ApprovalRequestID: r.ApprovalRequestID,
		MerchantID:        r.MerchantID,
		ActorID:           r.ActorID,
		ActorRole:         r.ActorRole,
		ActorPermissions:  append([]string(nil), r.ActorPermissions...),
		EventType:         r.EventType,
		FromState:         r.FromState,
		ToState:           r.ToState,
		Decision:          r.Decision,
		PolicyID:          r.PolicyID,
		PolicyVersion:     toInt32Ptr(r.PolicyVersion),
		RequestDigest:     r.RequestDigest,
		ExecutionRef:      r.ExecutionRef,
		Reason:            r.Reason,
		CorrelationID:     r.CorrelationID,
		Metadata:          meta,
		CreatedAt:         r.CreatedAt.UTC(),
	}
}
