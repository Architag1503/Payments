package approval

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// UpsertMembershipRequest assigns or updates a merchant user's RBAC role and permissions.
type UpsertMembershipRequest struct {
	UserID      uuid.UUID `json:"user_id"`
	RoleName    string    `json:"role_name"`
	Permissions []string  `json:"permissions,omitempty"`
	Status      string    `json:"status,omitempty"`
}

// UpdateMerchantControlRequest updates a merchant's active/suspended approval status.
type UpdateMerchantControlRequest struct {
	Status        string `json:"status"`
	SuspendReason string `json:"suspend_reason,omitempty"`
}

// CreateDelegationRequest configures a time-bounded approval delegation within a merchant.
type CreateDelegationRequest struct {
	DelegateID     uuid.UUID `json:"delegate_id"`
	OperationTypes []string  `json:"operation_types,omitempty"`
	StartsAt       time.Time `json:"starts_at"`
	ExpiresAt      time.Time `json:"expires_at"`
	Reason         string    `json:"reason,omitempty"`
}

// UpsertMembership creates or updates a merchant member's role and permissions.
// Security invariant: nobody (except platform_admin) may grant themselves approval or override rights,
// preventing privilege escalation from maker/policy-admin to financial approver.
func (s *Service) UpsertMembership(ctx context.Context, actor Actor, merchantID uuid.UUID, req UpsertMembershipRequest) (MerchantMembership, error) {
	if actor.IsServiceAccount || actor.UserID == uuid.Nil {
		return MerchantMembership{}, ErrPermissionDenied
	}
	if merchantID == uuid.Nil || req.UserID == uuid.Nil {
		var v apperr.ValidationError
		v.Add("user_id", "merchant_id and user_id are required")
		return MerchantMembership{}, v.Err()
	}
	role := strings.TrimSpace(req.RoleName)
	if !ValidRole(role) {
		var v apperr.ValidationError
		v.Add("role_name", "unsupported role_name")
		return MerchantMembership{}, v.Err()
	}
	status := strings.ToLower(strings.TrimSpace(req.Status))
	if status == "" {
		status = "active"
	}
	if status != "active" && status != "suspended" && status != "revoked" {
		var v apperr.ValidationError
		v.Add("status", "must be active, suspended, or revoked")
		return MerchantMembership{}, v.Err()
	}

	perms := slices.Clone(req.Permissions)
	if len(perms) == 0 {
		perms = slices.Clone(DefaultRolePermissions[role])
	}
	for _, p := range perms {
		if !ValidPermission(p) {
			var v apperr.ValidationError
			v.Add("permissions", fmt.Sprintf("unknown permission %q", p))
			return MerchantMembership{}, v.Err()
		}
	}

	// Self-escalation guard: non-admin users cannot grant themselves approval/override rights.
	if !actor.IsPlatformAdmin && actor.UserID == req.UserID {
		if slices.Contains(perms, PermRequestApprove) ||
			slices.Contains(perms, PermRequestReject) ||
			slices.Contains(perms, PermAdminOverride) {
			metricUnauthorizedAttempts.WithLabelValues("self_privilege_escalation").Inc()
			return MerchantMembership{}, fmt.Errorf("%w: cannot grant self financial approval or override permissions", ErrPermissionDenied)
		}
	}

	var out MerchantMembership
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		if !actor.IsPlatformAdmin {
			m, err := q.GetMerchantMembership(ctx, walletdb.GetMerchantMembershipParams{
				MerchantID: merchantID,
				UserID:     actor.UserID,
			})
			if err != nil {
				if !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
				// Allow merchant owner to initialize their own merchant_owner membership cleanly.
				if actor.UserID != merchantID {
					return ErrPermissionDenied
				}
			} else {
				if m.Status != "active" || m.RevokedAt.Valid {
					return ErrPermissionDenied
				}
				if m.RoleName != RoleMerchantOwner && !slices.Contains(m.Permissions, PermAdminOverride) {
					return ErrPermissionDenied
				}
			}
		}

		row, err := q.UpsertMerchantMembership(ctx, walletdb.UpsertMerchantMembershipParams{
			MerchantID:  merchantID,
			UserID:      req.UserID,
			RoleName:    role,
			Permissions: perms,
			Status:      status,
			GrantedBy:   actor.UserID,
		})
		if err != nil {
			return err
		}
		if err := s.recordAuditTx(ctx, tx, q, auditParams{
			MerchantID:       merchantID,
			ActorID:          actor.UserID.String(),
			ActorPermissions: perms,
			EventType:        "membership.upserted",
			ToState:          status,
			Reason:           fmt.Sprintf("role=%s target_user=%s", role, req.UserID),
			CorrelationID:    actor.CorrelationID,
			Metadata: map[string]any{
				"target_user_id": req.UserID,
				"role_name":      role,
				"permissions":    perms,
				"status":         status,
			},
		}); err != nil {
			return err
		}
		out = toMembership(row)
		return nil
	})
	return out, err
}

// RevokeMembership immediately revokes a user's merchant membership, blocking further decisions
// regardless of any unexpired JWT tokens still held by the client.
func (s *Service) RevokeMembership(ctx context.Context, actor Actor, merchantID, targetUserID uuid.UUID, reason string) (MerchantMembership, error) {
	if actor.IsServiceAccount || actor.UserID == uuid.Nil {
		return MerchantMembership{}, ErrPermissionDenied
	}
	var out MerchantMembership
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		if err := s.requireMerchantAdminOrOwnerTx(ctx, q, merchantID, actor); err != nil {
			return err
		}
		row, err := q.RevokeMerchantMembership(ctx, walletdb.RevokeMerchantMembershipParams{
			Status:     "revoked",
			RevokedBy:  &actor.UserID,
			MerchantID: merchantID,
			UserID:     targetUserID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrMembershipNotFound
			}
			return err
		}
		if err := s.recordAuditTx(ctx, tx, q, auditParams{
			MerchantID:    merchantID,
			ActorID:       actor.UserID.String(),
			EventType:     "membership.revoked",
			ToState:       "revoked",
			Reason:        strings.TrimSpace(reason),
			CorrelationID: actor.CorrelationID,
			Metadata:      map[string]any{"target_user_id": targetUserID},
		}); err != nil {
			return err
		}
		out = toMembership(row)
		return nil
	})
	return out, err
}

// ListMemberships returns merchant memberships visible to an authorized merchant member or admin.
func (s *Service) ListMemberships(ctx context.Context, actor Actor, merchantID uuid.UUID, status string, limit int32) ([]MerchantMembership, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []MerchantMembership
	err := s.store.InTx(ctx, func(q *walletdb.Queries) error {
		if err := s.requireTenantReadTx(ctx, q, merchantID, actor); err != nil {
			return err
		}
		rows, err := q.ListMerchantMemberships(ctx, walletdb.ListMerchantMembershipsParams{
			MerchantID: merchantID,
			Status:     strings.ToLower(strings.TrimSpace(status)),
			PageSize:   limit,
		})
		if err != nil {
			return err
		}
		out = make([]MerchantMembership, len(rows))
		for i, r := range rows {
			out[i] = toMembership(r)
		}
		return nil
	})
	return out, err
}

// UpdateMerchantControl sets a merchant's control status (active/suspended).
func (s *Service) UpdateMerchantControl(ctx context.Context, actor Actor, merchantID uuid.UUID, req UpdateMerchantControlRequest) (MerchantControl, error) {
	if !actor.IsPlatformAdmin {
		return MerchantControl{}, ErrPermissionDenied
	}
	status := strings.ToLower(strings.TrimSpace(req.Status))
	if status != "active" && status != "suspended" {
		var v apperr.ValidationError
		v.Add("status", "must be active or suspended")
		return MerchantControl{}, v.Err()
	}
	var out MerchantControl
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		row, err := q.UpsertMerchantControl(ctx, walletdb.UpsertMerchantControlParams{
			MerchantID:    merchantID,
			Status:        status,
			SuspendReason: strings.TrimSpace(req.SuspendReason),
			UpdatedBy:     &actor.UserID,
		})
		if err != nil {
			return err
		}
		if err := s.recordAuditTx(ctx, tx, q, auditParams{
			MerchantID:    merchantID,
			ActorID:       actor.UserID.String(),
			EventType:     "merchant.control_updated",
			ToState:       status,
			Reason:        strings.TrimSpace(req.SuspendReason),
			CorrelationID: actor.CorrelationID,
		}); err != nil {
			return err
		}
		out = toControl(row)
		return nil
	})
	return out, err
}

// CreateDelegation records a time-bounded delegation from actor (must be active checker/approver)
// to another active merchant member. Delegations cannot bypass maker-checker separation.
func (s *Service) CreateDelegation(ctx context.Context, actor Actor, merchantID uuid.UUID, req CreateDelegationRequest) (ApprovalDelegation, error) {
	if actor.IsServiceAccount || actor.UserID == uuid.Nil {
		return ApprovalDelegation{}, ErrPermissionDenied
	}
	if req.DelegateID == uuid.Nil || req.DelegateID == actor.UserID {
		var v apperr.ValidationError
		v.Add("delegate_id", "must specify a distinct active member user_id")
		return ApprovalDelegation{}, v.Err()
	}
	starts := req.StartsAt.UTC()
	if starts.IsZero() {
		starts = s.nowUTC()
	}
	if !req.ExpiresAt.After(starts) {
		var v apperr.ValidationError
		v.Add("expires_at", "must be strictly after starts_at")
		return ApprovalDelegation{}, v.Err()
	}
	ops := make([]string, 0, len(req.OperationTypes))
	for _, raw := range req.OperationTypes {
		op := OperationType(strings.TrimSpace(raw))
		if !op.Valid() {
			var v apperr.ValidationError
			v.Add("operation_types", fmt.Sprintf("invalid operation type %q", raw))
			return ApprovalDelegation{}, v.Err()
		}
		ops = append(ops, string(op))
	}

	var out ApprovalDelegation
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		if err := ensureMerchantActiveTx(ctx, q, merchantID); err != nil {
			return err
		}
		delegatorMem, err := requireActiveMembershipTx(ctx, q, merchantID, actor.UserID, PermRequestApprove)
		if err != nil {
			return err
		}
		if _, err := requireActiveMembershipTx(ctx, q, merchantID, req.DelegateID, PermRequestApprove); err != nil {
			var v apperr.ValidationError
			v.Add("delegate_id", "delegate must hold an active membership with approval permission")
			return v.Err()
		}
		row, err := q.CreateApprovalDelegation(ctx, walletdb.CreateApprovalDelegationParams{
			MerchantID:     merchantID,
			DelegatorID:    actor.UserID,
			DelegateID:     req.DelegateID,
			OperationTypes: ops,
			StartsAt:       starts,
			ExpiresAt:      req.ExpiresAt.UTC(),
			Reason:         strings.TrimSpace(req.Reason),
		})
		if err != nil {
			return err
		}
		if err := s.recordAuditTx(ctx, tx, q, auditParams{
			MerchantID:       merchantID,
			ActorID:          actor.UserID.String(),
			ActorRole:        delegatorMem.RoleName,
			ActorPermissions: delegatorMem.Permissions,
			EventType:        "delegation.created",
			ToState:          "active",
			Reason:           strings.TrimSpace(req.Reason),
			CorrelationID:    actor.CorrelationID,
			Metadata: map[string]any{
				"delegation_id":   row.ID,
				"delegate_id":     req.DelegateID,
				"operation_types": ops,
				"expires_at":      req.ExpiresAt.UTC(),
			},
		}); err != nil {
			return err
		}
		out = toDelegation(row)
		return nil
	})
	return out, err
}

// RevokeDelegation revokes an active delegation (callable by delegator, merchant_owner, or admin).
func (s *Service) RevokeDelegation(ctx context.Context, actor Actor, merchantID, delegationID uuid.UUID) (ApprovalDelegation, error) {
	if actor.IsServiceAccount || actor.UserID == uuid.Nil {
		return ApprovalDelegation{}, ErrPermissionDenied
	}
	var out ApprovalDelegation
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		row, err := q.RevokeApprovalDelegation(ctx, walletdb.RevokeApprovalDelegationParams{
			RevokedBy:  &actor.UserID,
			ID:         delegationID,
			MerchantID: merchantID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrDelegationNotFound
			}
			return err
		}
		if !actor.IsPlatformAdmin && row.DelegatorID != actor.UserID {
			if err := s.requireMerchantAdminOrOwnerTx(ctx, q, merchantID, actor); err != nil {
				return err
			}
		}
		if err := s.recordAuditTx(ctx, tx, q, auditParams{
			MerchantID:    merchantID,
			ActorID:       actor.UserID.String(),
			EventType:     "delegation.revoked",
			FromState:     "active",
			ToState:       "revoked",
			CorrelationID: actor.CorrelationID,
			Metadata:      map[string]any{"delegation_id": delegationID},
		}); err != nil {
			return err
		}
		out = toDelegation(row)
		return nil
	})
	return out, err
}

// ListDelegations returns delegations scoped to merchantID.
func (s *Service) ListDelegations(ctx context.Context, actor Actor, merchantID uuid.UUID, userID *uuid.UUID, limit int32) ([]ApprovalDelegation, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []ApprovalDelegation
	err := s.store.InTx(ctx, func(q *walletdb.Queries) error {
		if err := s.requireTenantReadTx(ctx, q, merchantID, actor); err != nil {
			return err
		}
		hasUser := userID != nil && *userID != uuid.Nil
		uid := uuid.Nil
		if hasUser {
			uid = *userID
		}
		rows, err := q.ListApprovalDelegations(ctx, walletdb.ListApprovalDelegationsParams{
			MerchantID: merchantID,
			HasUser:    hasUser,
			UserID:     uid,
			PageSize:   limit,
		})
		if err != nil {
			return err
		}
		out = make([]ApprovalDelegation, len(rows))
		for i, r := range rows {
			out[i] = toDelegation(r)
		}
		return nil
	})
	return out, err
}

// ---- Internal Enforcement Helpers ----

func ensureMerchantActiveTx(ctx context.Context, q *walletdb.Queries, merchantID uuid.UUID) error {
	ctrl, err := q.GetMerchantControl(ctx, merchantID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	if ctrl.Status != "active" {
		metricUnauthorizedAttempts.WithLabelValues("merchant_suspended").Inc()
		return ErrMerchantSuspended
	}
	return nil
}

func requireActiveMembershipTx(ctx context.Context, q *walletdb.Queries, merchantID, userID uuid.UUID, requiredPerm string) (walletdb.MerchantMembership, error) {
	if userID == uuid.Nil {
		metricUnauthorizedAttempts.WithLabelValues("missing_user").Inc()
		return walletdb.MerchantMembership{}, ErrPermissionDenied
	}
	m, err := q.GetMerchantMembership(ctx, walletdb.GetMerchantMembershipParams{
		MerchantID: merchantID,
		UserID:     userID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			metricUnauthorizedAttempts.WithLabelValues("not_a_member").Inc()
			return walletdb.MerchantMembership{}, ErrPermissionDenied
		}
		return walletdb.MerchantMembership{}, err
	}
	if m.Status != "active" || m.RevokedAt.Valid {
		metricUnauthorizedAttempts.WithLabelValues("revoked_membership").Inc()
		return walletdb.MerchantMembership{}, ErrPermissionDenied
	}
	if requiredPerm != "" && !slices.Contains(m.Permissions, requiredPerm) {
		metricUnauthorizedAttempts.WithLabelValues("missing_permission").Inc()
		return walletdb.MerchantMembership{}, ErrPermissionDenied
	}
	return m, nil
}

func (s *Service) requireMerchantAdminOrOwnerTx(ctx context.Context, q *walletdb.Queries, merchantID uuid.UUID, actor Actor) error {
	if actor.IsPlatformAdmin {
		return nil
	}
	m, err := requireActiveMembershipTx(ctx, q, merchantID, actor.UserID, "")
	if err != nil {
		return err
	}
	if m.RoleName == RoleMerchantOwner || slices.Contains(m.Permissions, PermAdminOverride) {
		return nil
	}
	metricUnauthorizedAttempts.WithLabelValues("not_owner_or_admin").Inc()
	return ErrPermissionDenied
}

func (s *Service) requireTenantPermissionTx(ctx context.Context, q *walletdb.Queries, merchantID uuid.UUID, actor Actor, perm string) (walletdb.MerchantMembership, error) {
	if actor.IsServiceAccount || actor.UserID == uuid.Nil {
		metricUnauthorizedAttempts.WithLabelValues("service_account").Inc()
		return walletdb.MerchantMembership{}, ErrPermissionDenied
	}
	if actor.IsPlatformAdmin {
		return walletdb.MerchantMembership{
			MerchantID:  merchantID,
			UserID:      actor.UserID,
			RoleName:    RolePlatformAdmin,
			Permissions: []string{perm},
			Status:      "active",
		}, nil
	}
	return requireActiveMembershipTx(ctx, q, merchantID, actor.UserID, perm)
}

func (s *Service) requireTenantReadTx(ctx context.Context, q *walletdb.Queries, merchantID uuid.UUID, actor Actor) error {
	if actor.IsPlatformAdmin || actor.IsOpsReviewer {
		return nil
	}
	_, err := requireActiveMembershipTx(ctx, q, merchantID, actor.UserID, PermRequestRead)
	if err != nil {
		// Allow policy readers or auditors to inspect policies/audit even if request.read omitted
		if m, err2 := requireActiveMembershipTx(ctx, q, merchantID, actor.UserID, ""); err2 == nil {
			if slices.Contains(m.Permissions, PermPolicyRead) || slices.Contains(m.Permissions, PermAuditRead) {
				return nil
			}
		}
		return err
	}
	return nil
}

type approverResolution struct {
	Member        walletdb.MerchantMembership
	EffectiveRole string
	DelegatedFrom *uuid.UUID
}

func (s *Service) resolveStageEligibilityTx(
	ctx context.Context,
	q *walletdb.Queries,
	req walletdb.ApprovalRequest,
	pv walletdb.ApprovalPolicyVersion,
	snap walletdb.ApprovalRequestSnapshot,
	stage walletdb.ApprovalStage,
	actor Actor,
	decision string,
) (approverResolution, error) {
	if actor.IsServiceAccount || actor.UserID == uuid.Nil {
		metricUnauthorizedAttempts.WithLabelValues("service_account").Inc()
		return approverResolution{}, ErrServiceAccountDenied
	}
	if err := ensureMerchantActiveTx(ctx, q, req.MerchantID); err != nil {
		return approverResolution{}, err
	}
	if stage.Status != string(StageActive) {
		metricUnauthorizedAttempts.WithLabelValues("inactive_stage").Inc()
		return approverResolution{}, ErrStageNotActive
	}

	reqPerm := PermRequestApprove
	if decision == "REJECT" {
		reqPerm = PermRequestReject
	}
	mem, err := requireActiveMembershipTx(ctx, q, req.MerchantID, actor.UserID, reqPerm)
	if err != nil {
		return approverResolution{}, err
	}

	// Verify stage-level extra permissions on live membership.
	for _, rp := range stage.RequiredPermissions {
		if !slices.Contains(mem.Permissions, rp) {
			metricUnauthorizedAttempts.WithLabelValues("stage_missing_permission").Inc()
			return approverResolution{}, ErrPermissionDenied
		}
	}

	// Maker-checker check (cannot be satisfied by initiating user).
	if pv.RequireMakerChecker && !stage.AllowSelfApproval && actor.UserID == req.InitiatedBy {
		metricUnauthorizedAttempts.WithLabelValues("maker_checker").Inc()
		return approverResolution{}, ErrMakerCannotApprove
	}

	// Beneficiary self-approval check (recipient user cannot approve their own payout/settlement).
	if pv.BlockBeneficiaryApprover && snap.RecipientUserID != nil && *snap.RecipientUserID == actor.UserID {
		metricUnauthorizedAttempts.WithLabelValues("beneficiary_self_approval").Inc()
		return approverResolution{}, ErrBeneficiarySelfApproval
	}

	// Policy creator self-approval check (author of policy version cannot activate it).
	if pv.BlockPolicyCreatorApproval || req.OperationType == string(OpPolicyActivate) {
		if targetPV, err := q.GetApprovalPolicyVersionByID(ctx, req.TargetID); err == nil && targetPV.CreatedBy == actor.UserID {
			metricUnauthorizedAttempts.WithLabelValues("policy_creator_self_approval").Inc()
			return approverResolution{}, ErrPolicyCreatorApproval
		}
	}

	effectiveRole := mem.RoleName
	var delegatedFrom *uuid.UUID

	roleMatch := func(role string) bool {
		if slices.Contains(stage.ExcludedRoles, role) {
			return false
		}
		if slices.Contains(stage.AllowedRoles, role) {
			return true
		}
		if stage.Escalated && req.EscalatedToRole != "" && role == req.EscalatedToRole {
			return true
		}
		return false
	}

	if !roleMatch(effectiveRole) {
		// Check whether an active delegation grants eligible role authority for this op.
		del, derr := q.GetActiveDelegation(ctx, walletdb.GetActiveDelegationParams{
			MerchantID:    req.MerchantID,
			DelegateID:    actor.UserID,
			Now:           s.nowUTC(),
			OperationType: req.OperationType,
		})
		if derr != nil {
			metricUnauthorizedAttempts.WithLabelValues("role_mismatch").Inc()
			return approverResolution{}, ErrPermissionDenied
		}
		// Ensure delegator cannot delegate around maker-checker / beneficiary constraints!
		if pv.RequireMakerChecker && !stage.AllowSelfApproval && del.DelegatorID == req.InitiatedBy {
			metricUnauthorizedAttempts.WithLabelValues("delegated_maker_checker").Inc()
			return approverResolution{}, ErrMakerCannotApprove
		}
		delegatorMem, merr := requireActiveMembershipTx(ctx, q, req.MerchantID, del.DelegatorID, PermRequestApprove)
		if merr != nil || !roleMatch(delegatorMem.RoleName) {
			metricUnauthorizedAttempts.WithLabelValues("delegator_ineligible").Inc()
			return approverResolution{}, ErrPermissionDenied
		}
		effectiveRole = delegatorMem.RoleName
		delID := del.DelegatorID
		delegatedFrom = &delID
	}

	// Enforce distinct approvers across stages unless explicitly permitted by policy.
	if decision == "APPROVE" && !pv.AllowMultiSlotSameApprover {
		otherCnt, cerr := q.CountApproverOtherStageVotes(ctx, walletdb.CountApproverOtherStageVotesParams{
			ApprovalRequestID: req.ID,
			ApproverID:        actor.UserID,
			StageID:           stage.ID,
		})
		if cerr != nil {
			return approverResolution{}, cerr
		}
		if otherCnt > 0 {
			metricUnauthorizedAttempts.WithLabelValues("duplicate_cross_stage_approver").Inc()
			return approverResolution{}, ErrDuplicateApproverRequest
		}
	}

	return approverResolution{
		Member:        mem,
		EffectiveRole: effectiveRole,
		DelegatedFrom: delegatedFrom,
	}, nil
}

// resolveEligibleAssigneesTx resolves active user IDs eligible to approve stage (excluding maker & blocked recipients).
func resolveEligibleAssigneesTx(ctx context.Context, q *walletdb.Queries, req walletdb.ApprovalRequest, pv walletdb.ApprovalPolicyVersion, snap walletdb.ApprovalRequestSnapshot, stage walletdb.ApprovalStage) ([]uuid.UUID, error) {
	members, err := q.ListMerchantMemberships(ctx, walletdb.ListMerchantMembershipsParams{
		MerchantID: req.MerchantID,
		Status:     "active",
		PageSize:   200,
	})
	if err != nil {
		return nil, err
	}
	var out []uuid.UUID
	for _, m := range members {
		if m.RevokedAt.Valid || !slices.Contains(m.Permissions, PermRequestApprove) {
			continue
		}
		if pv.RequireMakerChecker && !stage.AllowSelfApproval && m.UserID == req.InitiatedBy {
			continue
		}
		if pv.BlockBeneficiaryApprover && snap.RecipientUserID != nil && *snap.RecipientUserID == m.UserID {
			continue
		}
		if slices.Contains(stage.ExcludedRoles, m.RoleName) {
			continue
		}
		if !slices.Contains(stage.AllowedRoles, m.RoleName) &&
			!(stage.Escalated && req.EscalatedToRole != "" && m.RoleName == req.EscalatedToRole) {
			continue
		}
		hasStagePerms := true
		for _, rp := range stage.RequiredPermissions {
			if !slices.Contains(m.Permissions, rp) {
				hasStagePerms = false
				break
			}
		}
		if hasStagePerms {
			out = append(out, m.UserID)
		}
	}
	return out, nil
}
