package approval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/fx"
	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// CreatePolicyRequest defines a version-1 configurable approval policy.
type CreatePolicyRequest struct {
	MerchantID                  uuid.UUID         `json:"merchant_id"`
	Name                        string            `json:"name"`
	Description                 string            `json:"description,omitempty"`
	OperationType               string            `json:"operation_type"`
	Currency                    string            `json:"currency,omitempty"`
	MinAmountMinor              int64             `json:"min_amount_minor"`
	MaxAmountMinor              *int64            `json:"max_amount_minor,omitempty"`
	RiskLevels                  []string          `json:"risk_levels,omitempty"`
	Priority                    int32             `json:"priority"`
	StageMode                   string            `json:"stage_mode"`
	RequireMakerChecker         *bool             `json:"require_maker_checker,omitempty"`
	AllowMultiSlotSameApprover  bool              `json:"allow_multi_slot_same_approver"`
	BlockBeneficiaryApprover    *bool             `json:"block_beneficiary_approver,omitempty"`
	BlockPolicyCreatorApproval  *bool             `json:"block_policy_creator_approval,omitempty"`
	RequireActivationApproval   bool              `json:"require_activation_approval"`
	AllowControlledReevaluation bool              `json:"allow_controlled_reevaluation"`
	ApprovalTTLSeconds          int64             `json:"approval_ttl_seconds"`
	ExpiringNoticeSeconds       int64             `json:"expiring_notice_seconds"`
	EscalationAfterSeconds      int64             `json:"escalation_after_seconds"`
	EscalationRole              string            `json:"escalation_role,omitempty"`
	EffectiveFrom               time.Time         `json:"effective_from,omitempty"`
	EffectiveUntil              *time.Time        `json:"effective_until,omitempty"`
	Activate                    bool              `json:"activate"`
	ChangeReason                string            `json:"change_reason,omitempty"`
	Stages                      []PolicyStageSpec `json:"stages"`
}

// UpdatePolicyRequest appends an immutable new version onto an existing policy.
type UpdatePolicyRequest struct {
	Name                        string            `json:"name,omitempty"`
	Description                 string            `json:"description,omitempty"`
	MinAmountMinor              int64             `json:"min_amount_minor"`
	MaxAmountMinor              *int64            `json:"max_amount_minor,omitempty"`
	RiskLevels                  []string          `json:"risk_levels,omitempty"`
	Priority                    int32             `json:"priority"`
	StageMode                   string            `json:"stage_mode"`
	RequireMakerChecker         *bool             `json:"require_maker_checker,omitempty"`
	AllowMultiSlotSameApprover  bool              `json:"allow_multi_slot_same_approver"`
	BlockBeneficiaryApprover    *bool             `json:"block_beneficiary_approver,omitempty"`
	BlockPolicyCreatorApproval  *bool             `json:"block_policy_creator_approval,omitempty"`
	RequireActivationApproval   bool              `json:"require_activation_approval"`
	AllowControlledReevaluation bool              `json:"allow_controlled_reevaluation"`
	ApprovalTTLSeconds          int64             `json:"approval_ttl_seconds"`
	ExpiringNoticeSeconds       int64             `json:"expiring_notice_seconds"`
	EscalationAfterSeconds      int64             `json:"escalation_after_seconds"`
	EscalationRole              string            `json:"escalation_role,omitempty"`
	EffectiveFrom               time.Time         `json:"effective_from,omitempty"`
	EffectiveUntil              *time.Time        `json:"effective_until,omitempty"`
	Activate                    bool              `json:"activate"`
	ChangeReason                string            `json:"change_reason,omitempty"`
	Stages                      []PolicyStageSpec `json:"stages"`
}

// PolicyPreviewRequest tests which active policy matches a hypothetical operation.
type PolicyPreviewRequest struct {
	MerchantID    uuid.UUID `json:"merchant_id"`
	OperationType string    `json:"operation_type"`
	Currency      string    `json:"currency,omitempty"`
	AmountMinor   int64     `json:"amount_minor"`
	RiskLevel     string    `json:"risk_level,omitempty"`
}

// PolicyPreviewResponse describes whether an operation triggers approval and under which rules.
type PolicyPreviewResponse struct {
	ApprovalRequired bool           `json:"approval_required"`
	MatchedPolicy    *PolicyVersion `json:"matched_policy,omitempty"`
}

type normalizedPolicySpec struct {
	op                          OperationType
	currency                    string
	minAmount                   int64
	maxAmount                   *int64
	riskLevels                  []string
	priority                    int32
	stageMode                   string
	requireMakerChecker         bool
	allowMultiSlot              bool
	blockBeneficiary            bool
	blockPolicyCreator          bool
	requireActivationApproval   bool
	allowControlledReevaluation bool
	ttlSec                      int64
	noticeSec                   int64
	escalateSec                 int64
	escalationRole              string
	effectiveFrom               time.Time
	effectiveUntil              *time.Time
	stages                      []PolicyStageSpec
}

func validatePolicySpec(
	now time.Time,
	opStr, curStr string,
	minAmt int64,
	maxAmt *int64,
	risks []string,
	priority int32,
	stageMode string,
	reqMakerChecker, blockBenef, blockCreator *bool,
	allowMultiSlot, reqActApproval, allowReeval bool,
	ttlSec, noticeSec, escalateSec int64,
	escRole string,
	effFrom time.Time,
	effUntil *time.Time,
	stages []PolicyStageSpec,
) (normalizedPolicySpec, error) {
	var v apperr.ValidationError

	op := OperationType(strings.ToLower(strings.TrimSpace(opStr)))
	if !op.Valid() {
		v.Add("operation_type", "unsupported operation_type")
	}
	cur := strings.ToUpper(strings.TrimSpace(curStr))
	if op.MonetaryAmountRequired() && cur == "" {
		v.Add("currency", "currency is required for monetary operation policies")
	}
	if cur != "" {
		if _, ok := fx.Currency(cur); !ok {
			v.Add("currency", "unsupported ISO currency")
		}
	}
	if minAmt < 0 {
		v.Add("min_amount_minor", "cannot be negative")
	}
	if maxAmt != nil && *maxAmt < minAmt {
		v.Add("max_amount_minor", "must be >= min_amount_minor")
	}

	mode := strings.ToLower(strings.TrimSpace(stageMode))
	if mode == "" {
		mode = StageModeSequential
	}
	if mode != StageModeSequential && mode != StageModeParallel {
		v.Add("stage_mode", "must be sequential or parallel")
	}

	if ttlSec <= 0 {
		ttlSec = 86400
	}
	if ttlSec < 60 || ttlSec > 90*86400 {
		v.Add("approval_ttl_seconds", "must be between 60 and 7776000 seconds")
	}
	if noticeSec < 0 || noticeSec >= ttlSec {
		v.Add("expiring_notice_seconds", "must be >= 0 and < approval_ttl_seconds")
	}
	if escalateSec < 0 || escalateSec >= ttlSec {
		v.Add("escalation_after_seconds", "must be >= 0 and < approval_ttl_seconds")
	}
	escRole = strings.TrimSpace(escRole)
	if escalateSec > 0 && !ValidRole(escRole) {
		v.Add("escalation_role", "valid escalation_role required when escalation_after_seconds > 0")
	}
	if escRole != "" && !ValidRole(escRole) {
		v.Add("escalation_role", "invalid role")
	}
	if effFrom.IsZero() {
		effFrom = now
	}
	if effUntil != nil && !effUntil.After(effFrom) {
		v.Add("effective_until", "must be after effective_from")
	}
	if priority == 0 {
		priority = 100
	}
	if len(stages) == 0 {
		v.Add("stages", "at least one approval stage is required")
	}

	normRisks := make([]string, 0, len(risks))
	for _, r := range risks {
		lr := strings.ToLower(strings.TrimSpace(r))
		if lr != "low" && lr != "medium" && lr != "high" {
			v.Add("risk_levels", "allowed values: low, medium, high")
			break
		}
		normRisks = append(normRisks, lr)
	}

	normStages := make([]PolicyStageSpec, len(stages))
	for i, st := range stages {
		order := int32(i + 1)
		if st.StageOrder != 0 && st.StageOrder != order {
			v.Add("stages", fmt.Sprintf("stage %d must have sequential stage_order=%d", i, order))
		}
		name := strings.TrimSpace(st.Name)
		if name == "" {
			v.Add("stages", fmt.Sprintf("stage %d requires a name", order))
		}
		if st.MinApprovals < 1 {
			v.Add("stages", fmt.Sprintf("stage %d min_approvals must be >= 1", order))
		}
		if st.QuorumTotal != 0 && st.QuorumTotal < st.MinApprovals {
			v.Add("stages", fmt.Sprintf("stage %d quorum_total must be >= min_approvals", order))
		}
		if len(st.AllowedRoles) == 0 {
			v.Add("stages", fmt.Sprintf("stage %d must specify at least one allowed_roles entry", order))
		}
		for _, r := range st.AllowedRoles {
			if !ValidRole(r) {
				v.Add("stages", fmt.Sprintf("stage %d invalid role %q", order, r))
			}
		}
		for _, r := range st.ExcludedRoles {
			if !ValidRole(r) {
				v.Add("stages", fmt.Sprintf("stage %d invalid excluded role %q", order, r))
			}
		}
		for _, p := range st.RequiredPermissions {
			if !ValidPermission(p) {
				v.Add("stages", fmt.Sprintf("stage %d invalid permission %q", order, p))
			}
		}
		qt := st.QuorumTotal
		if qt == 0 {
			qt = st.MinApprovals
		}
		normStages[i] = PolicyStageSpec{
			StageOrder:          order,
			Name:                name,
			AllowedRoles:        nonNilSlice(st.AllowedRoles),
			RequiredPermissions: nonNilSlice(st.RequiredPermissions),
			ExcludedRoles:       nonNilSlice(st.ExcludedRoles),
			MinApprovals:        st.MinApprovals,
			QuorumTotal:         qt,
			AllowSelfApproval:   st.AllowSelfApproval,
		}
	}

	if err := v.Err(); err != nil {
		return normalizedPolicySpec{}, err
	}

	rmc := true
	if reqMakerChecker != nil {
		rmc = *reqMakerChecker
	}
	bb := true
	if blockBenef != nil {
		bb = *blockBenef
	}
	bc := true
	if blockCreator != nil {
		bc = *blockCreator
	}

	return normalizedPolicySpec{
		op:                          op,
		currency:                    cur,
		minAmount:                   minAmt,
		maxAmount:                   maxAmt,
		riskLevels:                  normRisks,
		priority:                    priority,
		stageMode:                   mode,
		requireMakerChecker:         rmc,
		allowMultiSlot:              allowMultiSlot,
		blockBeneficiary:            bb,
		blockPolicyCreator:          bc,
		requireActivationApproval:   reqActApproval,
		allowControlledReevaluation: allowReeval,
		ttlSec:                      ttlSec,
		noticeSec:                   noticeSec,
		escalateSec:                 escalateSec,
		escalationRole:              escRole,
		effectiveFrom:               effFrom.UTC(),
		effectiveUntil:              effUntil,
		stages:                      normStages,
	}, nil
}

// CreatePolicy creates a versioned merchant approval policy and its immutable version 1.
func (s *Service) CreatePolicy(ctx context.Context, actor Actor, req CreatePolicyRequest) (ApprovalPolicy, error) {
	if req.MerchantID == uuid.Nil {
		var v apperr.ValidationError
		v.Add("merchant_id", "is required")
		return ApprovalPolicy{}, v.Err()
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		var v apperr.ValidationError
		v.Add("name", "is required")
		return ApprovalPolicy{}, v.Err()
	}
	now := s.nowUTC()
	spec, err := validatePolicySpec(
		now, req.OperationType, req.Currency, req.MinAmountMinor, req.MaxAmountMinor,
		req.RiskLevels, req.Priority, req.StageMode,
		req.RequireMakerChecker, req.BlockBeneficiaryApprover, req.BlockPolicyCreatorApproval,
		req.AllowMultiSlotSameApprover, req.RequireActivationApproval, req.AllowControlledReevaluation,
		req.ApprovalTTLSeconds, req.ExpiringNoticeSeconds, req.EscalationAfterSeconds, req.EscalationRole,
		req.EffectiveFrom, req.EffectiveUntil, req.Stages,
	)
	if err != nil {
		return ApprovalPolicy{}, err
	}

	var out ApprovalPolicy
	err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		mem, err := s.requireTenantPermissionTx(ctx, q, req.MerchantID, actor, PermPolicyCreate)
		if err != nil {
			return err
		}

		activeNow := req.Activate && !spec.requireActivationApproval
		if req.Activate && spec.requireActivationApproval {
			// Require PermPolicyActivate unless dual-control activation creates a pending activation request.
			if !actor.IsPlatformAdmin && !slices.Contains(mem.Permissions, PermPolicyActivate) {
				activeNow = false
			}
		} else if activeNow && !actor.IsPlatformAdmin && !slices.Contains(mem.Permissions, PermPolicyActivate) {
			return ErrPermissionDenied
		}

		var actVer *int32
		if activeNow {
			one := int32(1)
			actVer = &one
		}

		pRow, err := q.CreateApprovalPolicy(ctx, walletdb.CreateApprovalPolicyParams{
			MerchantID:    req.MerchantID,
			Name:          name,
			Description:   strings.TrimSpace(req.Description),
			OperationType: string(spec.op),
			Currency:      spec.currency,
			Active:        activeNow,
			ActiveVersion: pgInt4Ptr(actVer),
			CreatedBy:     actor.UserID,
		})
		if err != nil {
			return err
		}

		pv, stageSpecs, err := insertPolicyVersionTx(ctx, q, pRow.ID, req.MerchantID, 1, spec, actor.UserID, req.ChangeReason)
		if err != nil {
			return err
		}

		if err := s.recordAuditTx(ctx, tx, q, auditParams{
			MerchantID:       req.MerchantID,
			ActorID:          actor.UserID.String(),
			ActorRole:        mem.RoleName,
			ActorPermissions: mem.Permissions,
			EventType:        "policy.created",
			ToState:          fmt.Sprintf("v1:active=%v", activeNow),
			PolicyID:         &pRow.ID,
			PolicyVersion:    &pv.Version,
			Reason:           strings.TrimSpace(req.ChangeReason),
			CorrelationID:    actor.CorrelationID,
		}); err != nil {
			return err
		}

		out = toPolicy(pRow, []PolicyVersion{toPolicyVersion(pv, stageSpecs)})
		return nil
	})
	return out, err
}

// UpdatePolicy appends an immutable version onto an existing policy without altering
// historical versions or snapshots already bound to open approval requests.
func (s *Service) UpdatePolicy(ctx context.Context, actor Actor, merchantID, policyID uuid.UUID, req UpdatePolicyRequest) (ApprovalPolicy, error) {
	now := s.nowUTC()
	var out ApprovalPolicy

	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		mem, err := s.requireTenantPermissionTx(ctx, q, merchantID, actor, PermPolicyUpdate)
		if err != nil {
			return err
		}
		pRow, err := q.LockApprovalPolicyByID(ctx, policyID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrPolicyNotFound
			}
			return err
		}
		if pRow.MerchantID != merchantID {
			return ErrPolicyNotFound
		}

		spec, err := validatePolicySpec(
			now, pRow.OperationType, pRow.Currency, req.MinAmountMinor, req.MaxAmountMinor,
			req.RiskLevels, req.Priority, req.StageMode,
			req.RequireMakerChecker, req.BlockBeneficiaryApprover, req.BlockPolicyCreatorApproval,
			req.AllowMultiSlotSameApprover, req.RequireActivationApproval, req.AllowControlledReevaluation,
			req.ApprovalTTLSeconds, req.ExpiringNoticeSeconds, req.EscalationAfterSeconds, req.EscalationRole,
			req.EffectiveFrom, req.EffectiveUntil, req.Stages,
		)
		if err != nil {
			return err
		}

		newVerNum := pRow.CurrentVersion + 1
		pv, stageSpecs, err := insertPolicyVersionTx(ctx, q, pRow.ID, merchantID, newVerNum, spec, actor.UserID, req.ChangeReason)
		if err != nil {
			return err
		}

		active := pRow.Active
		actVer := toInt32Ptr(pRow.ActiveVersion)
		if req.Activate && !spec.requireActivationApproval {
			if !actor.IsPlatformAdmin && !slices.Contains(mem.Permissions, PermPolicyActivate) {
				return ErrPermissionDenied
			}
			active = true
			actVer = &newVerNum
		}

		updatedPolicy, err := q.UpdateApprovalPolicyVersionPointers(ctx, walletdb.UpdateApprovalPolicyVersionPointersParams{
			Name:           nonEmpty(strings.TrimSpace(req.Name), pRow.Name),
			Description:    nonEmpty(strings.TrimSpace(req.Description), pRow.Description),
			Active:         active,
			CurrentVersion: newVerNum,
			ActiveVersion:  pgInt4Ptr(actVer),
			UpdatedBy:      &actor.UserID,
			ID:             pRow.ID,
			MerchantID:     merchantID,
		})
		if err != nil {
			return err
		}

		if err := s.recordAuditTx(ctx, tx, q, auditParams{
			MerchantID:       merchantID,
			ActorID:          actor.UserID.String(),
			ActorRole:        mem.RoleName,
			ActorPermissions: mem.Permissions,
			EventType:        "policy.version_created",
			ToState:          fmt.Sprintf("v%d", newVerNum),
			PolicyID:         &pRow.ID,
			PolicyVersion:    &newVerNum,
			Reason:           strings.TrimSpace(req.ChangeReason),
			CorrelationID:    actor.CorrelationID,
		}); err != nil {
			return err
		}

		out = toPolicy(updatedPolicy, []PolicyVersion{toPolicyVersion(pv, stageSpecs)})
		return nil
	})
	return out, err
}

// ActivatePolicyVersion activates a specific immutable policy version.
// If the version requires activation approval (or another active policy.activate policy applies),
// an OpPolicyActivate approval request is created and returned via *ApprovalRequiredError.
func (s *Service) ActivatePolicyVersion(ctx context.Context, actor Actor, merchantID, policyID uuid.UUID, version int32, idempKey, reason string) (ApprovalPolicy, error) {
	var (
		out   ApprovalPolicy
		gated *ApprovalRequiredError
	)
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		var mem walletdb.MerchantMembership
		var err error
		if !IsApprovalBypassed(ctx) {
			mem, err = s.requireTenantPermissionTx(ctx, q, merchantID, actor, PermPolicyActivate)
			if err != nil {
				return err
			}
		}

		pRow, err := q.LockApprovalPolicyByID(ctx, policyID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrPolicyNotFound
			}
			return err
		}
		if pRow.MerchantID != merchantID {
			return ErrPolicyNotFound
		}
		if version <= 0 {
			version = pRow.CurrentVersion
		}
		pv, err := q.GetApprovalPolicyVersion(ctx, walletdb.GetApprovalPolicyVersionParams{
			PolicyID: pRow.ID,
			Version:  version,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrPolicyNotFound
			}
			return err
		}

		if !IsApprovalBypassed(ctx) {
			// Gate through policy.activate if dual-control policy activation is enabled.
			if reqErr, gErr := s.CheckOrGateTx(ctx, tx, q, CheckGateInput{
				MerchantID:    merchantID,
				ActorID:       actor.UserID,
				OperationType: OpPolicyActivate,
				TargetType:    "approval_policy_version",
				TargetID:      pv.ID,
				AmountMinor:   0,
				Currency:      "",
				RiskLevel:     "medium",
				CanonicalParams: map[string]any{
					"policy_id": pRow.ID.String(),
					"version":   version,
				},
				IdempotencyKey: idempKey,
				Reason:         reason,
			}); gErr != nil {
				return gErr
			} else if reqErr != nil {
				gated = reqErr
				return nil
			}

			// Even without an external policy.activate rule, if version explicitly requires activation approval,
			// create a governed self-bootstrapped approval request using this version's stage rules (creator excluded!).
			if pv.RequireActivationApproval {
				ar, err := s.createGovernanceActivationRequestTx(ctx, tx, q, actor, pRow, pv, idempKey, reason)
				if err != nil {
					return err
				}
				gated = ar
				return nil
			}
		}

		updated, err := q.UpdateApprovalPolicyVersionPointers(ctx, walletdb.UpdateApprovalPolicyVersionPointersParams{
			Name:           pRow.Name,
			Description:    pRow.Description,
			Active:         true,
			CurrentVersion: pRow.CurrentVersion,
			ActiveVersion:  pgInt4Ptr(&version),
			UpdatedBy:      &actor.UserID,
			ID:             pRow.ID,
			MerchantID:     merchantID,
		})
		if err != nil {
			return err
		}
		if err := s.recordAuditTx(ctx, tx, q, auditParams{
			MerchantID:       merchantID,
			ActorID:          nonEmpty(actor.UserID.String(), "system"),
			ActorRole:        mem.RoleName,
			ActorPermissions: mem.Permissions,
			EventType:        "policy.activated",
			ToState:          fmt.Sprintf("v%d", version),
			PolicyID:         &pRow.ID,
			PolicyVersion:    &version,
			Reason:           strings.TrimSpace(reason),
			CorrelationID:    actor.CorrelationID,
		}); err != nil {
			return err
		}

		stRows, err := q.ListApprovalPolicyStages(ctx, pv.ID)
		if err != nil {
			return err
		}
		out = toPolicy(updated, []PolicyVersion{toPolicyVersion(pv, toStageSpecs(stRows))})
		return nil
	})
	if err != nil {
		return ApprovalPolicy{}, err
	}
	if gated != nil {
		return ApprovalPolicy{}, gated
	}
	return out, nil
}

func (s *Service) createGovernanceActivationRequestTx(
	ctx context.Context,
	tx pgx.Tx,
	q *walletdb.Queries,
	actor Actor,
	pRow walletdb.ApprovalPolicy,
	pv walletdb.ApprovalPolicyVersion,
	idempKey, reason string,
) (*ApprovalRequiredError, error) {
	if strings.TrimSpace(idempKey) == "" {
		idempKey = fmt.Sprintf("policy-activate:%s:v%d", pRow.ID, pv.Version)
	}
	stRows, err := q.ListApprovalPolicyStages(ctx, pv.ID)
	if err != nil {
		return nil, err
	}
	req, err := s.insertApprovalRequestWithPolicyTx(ctx, tx, q, pv, stRows, CheckGateInput{
		MerchantID:    pRow.MerchantID,
		ActorID:       actor.UserID,
		OperationType: OpPolicyActivate,
		TargetType:    "approval_policy_version",
		TargetID:      pv.ID,
		AmountMinor:   0,
		Currency:      "",
		RiskLevel:     "medium",
		CanonicalParams: map[string]any{
			"policy_id": pRow.ID.String(),
			"version":   pv.Version,
		},
		IdempotencyKey: idempKey,
		Reason:         reason,
	})
	if err != nil {
		return nil, err
	}
	return &ApprovalRequiredError{Request: req}, nil
}

func (s *Service) executePolicyActivation(ctx context.Context, req ExecutionRequest) (ExecutionResult, error) {
	var p struct {
		PolicyID string `json:"policy_id"`
		Version  int32  `json:"version"`
	}
	if err := json.Unmarshal(req.CanonicalParams, &p); err != nil {
		return ExecutionResult{TerminalFailure: true, FailureCode: "invalid_params", FailureReason: err.Error()}, nil
	}
	policyID, err := uuid.Parse(p.PolicyID)
	if err != nil {
		return ExecutionResult{TerminalFailure: true, FailureCode: "invalid_policy_id", FailureReason: err.Error()}, nil
	}
	var updatedVersion int32
	if err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		pRow, err := q.LockApprovalPolicyByID(ctx, policyID)
		if err != nil {
			return err
		}
		if pRow.MerchantID != req.MerchantID {
			return ErrPolicyNotFound
		}
		pv, err := q.GetApprovalPolicyVersion(ctx, walletdb.GetApprovalPolicyVersionParams{
			PolicyID: policyID,
			Version:  p.Version,
		})
		if err != nil {
			return err
		}
		if pv.ID != req.TargetID {
			return ErrDigestMismatch
		}
		_, err = q.UpdateApprovalPolicyVersionPointers(ctx, walletdb.UpdateApprovalPolicyVersionPointersParams{
			Name:           pRow.Name,
			Description:    pRow.Description,
			Active:         true,
			CurrentVersion: pRow.CurrentVersion,
			ActiveVersion:  pgInt4Ptr(&p.Version),
			UpdatedBy:      &req.InitiatedBy,
			ID:             pRow.ID,
			MerchantID:     req.MerchantID,
		})
		updatedVersion = p.Version
		return err
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, ErrPolicyNotFound) || errors.Is(err, ErrDigestMismatch) {
			return ExecutionResult{TerminalFailure: true, FailureCode: "policy_activation_invalid", FailureReason: err.Error()}, nil
		}
		return ExecutionResult{}, err
	}
	return ExecutionResult{
		ResultRef: fmt.Sprintf("policy:%s:v%d", policyID, updatedVersion),
	}, nil
}

// DeactivatePolicy marks a policy inactive so future requests stop matching it.
func (s *Service) DeactivatePolicy(ctx context.Context, actor Actor, merchantID, policyID uuid.UUID, reason string) (ApprovalPolicy, error) {
	var out ApprovalPolicy
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		mem, err := s.requireTenantPermissionTx(ctx, q, merchantID, actor, PermPolicyActivate)
		if err != nil {
			return err
		}
		pRow, err := q.LockApprovalPolicyByID(ctx, policyID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrPolicyNotFound
			}
			return err
		}
		if pRow.MerchantID != merchantID {
			return ErrPolicyNotFound
		}
		updated, err := q.UpdateApprovalPolicyVersionPointers(ctx, walletdb.UpdateApprovalPolicyVersionPointersParams{
			Name:           pRow.Name,
			Description:    pRow.Description,
			Active:         false,
			CurrentVersion: pRow.CurrentVersion,
			ActiveVersion:  pRow.ActiveVersion,
			UpdatedBy:      &actor.UserID,
			ID:             pRow.ID,
			MerchantID:     merchantID,
		})
		if err != nil {
			return err
		}
		if err := s.recordAuditTx(ctx, tx, q, auditParams{
			MerchantID:       merchantID,
			ActorID:          actor.UserID.String(),
			ActorRole:        mem.RoleName,
			ActorPermissions: mem.Permissions,
			EventType:        "policy.deactivated",
			FromState:        "active",
			ToState:          "inactive",
			PolicyID:         &pRow.ID,
			PolicyVersion:    toInt32Ptr(pRow.ActiveVersion),
			Reason:           strings.TrimSpace(reason),
			CorrelationID:    actor.CorrelationID,
		}); err != nil {
			return err
		}
		out = toPolicy(updated, nil)
		return nil
	})
	return out, err
}

// GetPolicy returns a policy with all immutable historical versions and stage definitions.
func (s *Service) GetPolicy(ctx context.Context, actor Actor, merchantID, policyID uuid.UUID) (ApprovalPolicy, error) {
	var out ApprovalPolicy
	err := s.store.InTx(ctx, func(q *walletdb.Queries) error {
		if err := s.requireTenantReadTx(ctx, q, merchantID, actor); err != nil {
			return err
		}
		pRow, err := q.GetApprovalPolicyByID(ctx, policyID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrPolicyNotFound
			}
			return err
		}
		if !actor.IsPlatformAdmin && !actor.IsOpsReviewer && pRow.MerchantID != merchantID {
			return ErrPolicyNotFound
		}
		vers, err := q.ListApprovalPolicyVersions(ctx, pRow.ID)
		if err != nil {
			return err
		}
		verDTOs := make([]PolicyVersion, len(vers))
		for i, v := range vers {
			stRows, err := q.ListApprovalPolicyStages(ctx, v.ID)
			if err != nil {
				return err
			}
			verDTOs[i] = toPolicyVersion(v, toStageSpecs(stRows))
		}
		out = toPolicy(pRow, verDTOs)
		return nil
	})
	return out, err
}

// ListPolicies returns approval policies for merchantID.
func (s *Service) ListPolicies(ctx context.Context, actor Actor, merchantID uuid.UUID, opType string, activeOnly bool, limit int32) ([]ApprovalPolicy, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []ApprovalPolicy
	err := s.store.InTx(ctx, func(q *walletdb.Queries) error {
		if err := s.requireTenantReadTx(ctx, q, merchantID, actor); err != nil {
			return err
		}
		rows, err := q.ListApprovalPolicies(ctx, walletdb.ListApprovalPoliciesParams{
			MerchantID:    merchantID,
			OperationType: strings.ToLower(strings.TrimSpace(opType)),
			ActiveOnly:    activeOnly,
			PageSize:      limit,
		})
		if err != nil {
			return err
		}
		out = make([]ApprovalPolicy, len(rows))
		for i, r := range rows {
			out[i] = toPolicy(r, nil)
		}
		return nil
	})
	return out, err
}

// PreviewPolicy performs a read-only dry-run policy match for operation, currency, amount, and risk.
func (s *Service) PreviewPolicy(ctx context.Context, actor Actor, req PolicyPreviewRequest) (PolicyPreviewResponse, error) {
	op := OperationType(strings.ToLower(strings.TrimSpace(req.OperationType)))
	if !op.Valid() {
		var v apperr.ValidationError
		v.Add("operation_type", "unsupported operation_type")
		return PolicyPreviewResponse{}, v.Err()
	}
	var out PolicyPreviewResponse
	err := s.store.InTx(ctx, func(q *walletdb.Queries) error {
		if err := s.requireTenantReadTx(ctx, q, req.MerchantID, actor); err != nil {
			return err
		}
		pv, stRows, matched, err := s.matchActivePolicyTx(ctx, q, req.MerchantID, op, req.Currency, req.AmountMinor, req.RiskLevel)
		if err != nil || !matched {
			return err
		}
		v := toPolicyVersion(pv, toStageSpecs(stRows))
		out = PolicyPreviewResponse{
			ApprovalRequired: true,
			MatchedPolicy:    &v,
		}
		return nil
	})
	return out, err
}

func (s *Service) matchActivePolicyTx(
	ctx context.Context,
	q *walletdb.Queries,
	merchantID uuid.UUID,
	op OperationType,
	currency string,
	amountMinor int64,
	riskLevel string,
) (walletdb.ApprovalPolicyVersion, []walletdb.ApprovalPolicyStage, bool, error) {
	risk := strings.ToLower(strings.TrimSpace(riskLevel))
	if risk == "" {
		risk = "medium"
	}
	cur := strings.ToUpper(strings.TrimSpace(currency))
	pv, err := q.SelectApplicableApprovalPolicy(ctx, walletdb.SelectApplicableApprovalPolicyParams{
		MerchantID:    merchantID,
		OperationType: string(op),
		Currency:      cur,
		AmountMinor:   amountMinor,
		RiskLevel:     risk,
		Now:           s.nowUTC(),
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return walletdb.ApprovalPolicyVersion{}, nil, false, nil
		}
		return walletdb.ApprovalPolicyVersion{}, nil, false, err
	}
	stages, err := q.ListApprovalPolicyStages(ctx, pv.ID)
	if err != nil {
		return walletdb.ApprovalPolicyVersion{}, nil, false, err
	}
	return pv, stages, true, nil
}

func insertPolicyVersionTx(
	ctx context.Context,
	q *walletdb.Queries,
	policyID, merchantID uuid.UUID,
	version int32,
	spec normalizedPolicySpec,
	createdBy uuid.UUID,
	reason string,
) (walletdb.ApprovalPolicyVersion, []PolicyStageSpec, error) {
	pv, err := q.InsertApprovalPolicyVersion(ctx, walletdb.InsertApprovalPolicyVersionParams{
		PolicyID:                    policyID,
		MerchantID:                  merchantID,
		Version:                     version,
		OperationType:               string(spec.op),
		Currency:                    spec.currency,
		MinAmountMinor:              spec.minAmount,
		MaxAmountMinor:              pgInt8Ptr(spec.maxAmount),
		RiskLevels:                  nonNilSlice(spec.riskLevels),
		Priority:                    spec.priority,
		StageMode:                   spec.stageMode,
		RequireMakerChecker:         spec.requireMakerChecker,
		AllowMultiSlotSameApprover:  spec.allowMultiSlot,
		BlockBeneficiaryApprover:    spec.blockBeneficiary,
		BlockPolicyCreatorApproval:  spec.blockPolicyCreator,
		RequireActivationApproval:   spec.requireActivationApproval,
		AllowControlledReevaluation: spec.allowControlledReevaluation,
		ApprovalTtlSeconds:          spec.ttlSec,
		ExpiringNoticeSeconds:       spec.noticeSec,
		EscalationAfterSeconds:      spec.escalateSec,
		EscalationRole:              spec.escalationRole,
		EffectiveFrom:               spec.effectiveFrom,
		EffectiveUntil:              pgTimePtr(spec.effectiveUntil),
		CreatedBy:                   createdBy,
		ChangeReason:                strings.TrimSpace(reason),
	})
	if err != nil {
		return walletdb.ApprovalPolicyVersion{}, nil, err
	}
	for _, st := range spec.stages {
		if _, err := q.InsertApprovalPolicyStage(ctx, walletdb.InsertApprovalPolicyStageParams{
			PolicyVersionID:     pv.ID,
			StageOrder:          st.StageOrder,
			Name:                st.Name,
			AllowedRoles:        nonNilSlice(st.AllowedRoles),
			RequiredPermissions: nonNilSlice(st.RequiredPermissions),
			ExcludedRoles:       nonNilSlice(st.ExcludedRoles),
			MinApprovals:        st.MinApprovals,
			QuorumTotal:         st.QuorumTotal,
			AllowSelfApproval:   st.AllowSelfApproval,
		}); err != nil {
			return walletdb.ApprovalPolicyVersion{}, nil, err
		}
	}
	return pv, spec.stages, nil
}

func toStageSpecs(rows []walletdb.ApprovalPolicyStage) []PolicyStageSpec {
	out := make([]PolicyStageSpec, len(rows))
	for i, r := range rows {
		out[i] = PolicyStageSpec{
			StageOrder:          r.StageOrder,
			Name:                r.Name,
			AllowedRoles:        append([]string(nil), r.AllowedRoles...),
			RequiredPermissions: append([]string(nil), r.RequiredPermissions...),
			ExcludedRoles:       append([]string(nil), r.ExcludedRoles...),
			MinApprovals:        r.MinApprovals,
			QuorumTotal:         r.QuorumTotal,
			AllowSelfApproval:   r.AllowSelfApproval,
		}
	}
	return out
}
