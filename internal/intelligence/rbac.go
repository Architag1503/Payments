package intelligence

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/fiston-user/payments/internal/approval"
	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/fiston-user/payments/internal/platform/httpx"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Fine-grained RBAC permissions for Milestone 9 Financial Intelligence.
const (
	PermAnalyticsRead      = "analytics.read"
	PermAnalyticsExport    = "analytics.export"
	PermCategoryRead       = "category.read"
	PermCategoryManage     = "category.manage"
	PermBudgetRead         = "budget.read"
	PermBudgetManage       = "budget.manage"
	PermSavingsRead        = "savings.read"
	PermSavingsManage      = "savings.manage"
	PermAnalyticsBackfill  = "analytics.backfill"
	PermAnalyticsReconcile = "analytics.reconcile"
)

// Actor identifies an authenticated caller strictly from verified JWT claims.
type Actor struct {
	UserID           uuid.UUID
	Roles            []string
	IsPlatformAdmin  bool
	IsOpsReviewer    bool
	IsServiceAccount bool
	CorrelationID    string
}

// ActorFromRequest extracts Actor strictly from the server-verified JWT context.
// It never trusts any tenant_id or user_id supplied in headers or payloads for authorization.
func ActorFromRequest(r *http.Request) Actor {
	u, _ := authn.UserFromContext(r.Context())
	isAdmin := slices.Contains(u.Roles, "admin")
	isReviewer := slices.Contains(u.Roles, "reviewer")
	isSvc := u.ID == uuid.Nil ||
		slices.Contains(u.Roles, "service_account") ||
		slices.Contains(u.Roles, "service") ||
		slices.Contains(u.Roles, "machine")
	return Actor{
		UserID:           u.ID,
		Roles:            slices.Clone(u.Roles),
		IsPlatformAdmin:  isAdmin && !isSvc,
		IsOpsReviewer:    (isAdmin || isReviewer) && !isSvc,
		IsServiceAccount: isSvc,
		CorrelationID:    strings.TrimSpace(httpx.RequestIDFrom(r.Context())),
	}
}

// Sensitive content guards (prevent card numbers, CVVs, banking secrets inside rules/descriptions/notes).
var (
	rePAN          = regexp.MustCompile(`\b\d{12,19}\b`)
	reSensitiveKey = regexp.MustCompile(`(?i)\b(cvv|cvc|card_number|pan|pin|secret_key|private_key|account_number|iban|routing_number|swift_bic|sort_code|ifsc|sk_live|sk_test|whsec|rk_live|rk_test)(?:[=:\s_\-]|\b)`)
)

// ValidateNoSensitiveData rejects raw PANs, CVVs, banking credentials, and secrets.
func ValidateNoSensitiveData(fields ...string) error {
	for _, f := range fields {
		if strings.TrimSpace(f) == "" {
			continue
		}
		if rePAN.MatchString(f) || reSensitiveKey.MatchString(f) {
			return ErrCredentialsRefused
		}
	}
	return nil
}

// ResolveTenantTarget chooses target tenant securely:
// - By default target is actor.UserID (personal user/merchant workspace).
// - When tenantIDParam is non-empty, authorizes actor as merchant team member or platform admin/reviewer.
func (s *Service) ResolveTenantAndAuthorize(ctx context.Context, actor Actor, tenantIDRaw, requiredPerm string) (uuid.UUID, error) {
	if actor.UserID == uuid.Nil || actor.IsServiceAccount {
		return uuid.Nil, ErrPermissionDenied
	}
	targetTenant := actor.UserID
	if trimmed := strings.TrimSpace(tenantIDRaw); trimmed != "" {
		parsed, err := uuid.Parse(trimmed)
		if err != nil {
			return uuid.Nil, ErrCrossTenantDenied
		}
		targetTenant = parsed
	}
	if err := s.authorizeTenantPerm(ctx, actor, targetTenant, requiredPerm); err != nil {
		return uuid.Nil, err
	}
	return targetTenant, nil
}

func (s *Service) authorizeTenantPerm(ctx context.Context, actor Actor, tenantID uuid.UUID, perm string) error {
	if actor.UserID == uuid.Nil || actor.IsServiceAccount {
		return ErrPermissionDenied
	}
	isAdminOp := perm == PermAnalyticsBackfill || perm == PermAnalyticsReconcile
	if actor.IsPlatformAdmin {
		return nil
	}
	if isAdminOp {
		return ErrPermissionDenied
	}
	if actor.IsOpsReviewer && isReadPermission(perm) {
		return nil
	}

	// Check live merchant membership row first so suspended/revoked memberships lose access immediately.
	m, err := walletdb.New(s.store.Pool()).GetMerchantMembership(ctx, walletdb.GetMerchantMembershipParams{
		MerchantID: tenantID,
		UserID:     actor.UserID,
	})
	if err == nil {
		if m.Status != "active" {
			return ErrPermissionDenied
		}
		if membershipAllowsIntelligencePerm(m.RoleName, m.Permissions, perm) {
			return nil
		}
		return fmt.Errorf("%w: role %s lacks %s", ErrPermissionDenied, m.RoleName, perm)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}

	// Own tenant/user fallback when no restricting membership row exists.
	if actor.UserID == tenantID {
		return nil
	}
	return ErrCrossTenantDenied
}

func isReadPermission(perm string) bool {
	switch perm {
	case PermAnalyticsRead, PermCategoryRead, PermBudgetRead, PermSavingsRead:
		return true
	default:
		return false
	}
}

func membershipAllowsIntelligencePerm(role string, perms []string, perm string) bool {
	if slices.Contains(perms, perm) {
		return true
	}
	if role == approval.RoleReadOnlyAuditor {
		return isReadPermission(perm)
	}
	switch role {
	case approval.RoleMerchantOwner, approval.RoleFinanceManager:
		return perm != PermAnalyticsBackfill && perm != PermAnalyticsReconcile
	case approval.RoleFinanceMaker:
		return isReadPermission(perm) || perm == PermCategoryManage || perm == PermBudgetManage || perm == PermSavingsManage
	case approval.RoleFinanceChecker, approval.RoleSeniorApprover, approval.RoleComplianceReviewer:
		return isReadPermission(perm) || perm == PermAnalyticsExport
	case approval.RolePlatformAdmin:
		return true
	default:
		return false
	}
}
