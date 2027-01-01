package dispute

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/fiston-user/payments/internal/approval"
	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Actor identifies the authenticated caller verified exclusively server-side.
type Actor struct {
	UserID           uuid.UUID
	Roles            []string
	IsPlatformAdmin  bool
	IsOpsReviewer    bool
	IsServiceAccount bool
	CorrelationID    string
}

// ActorFromUser converts an authenticated authn.User into an internal dispute Actor.
func ActorFromUser(u authn.User, corrID string) Actor {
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
		CorrelationID:    strings.TrimSpace(corrID),
	}
}

// ActorRoleLabel returns a concise non-PII role summary for immutable audit/history logs.
func (a Actor) ActorRoleLabel() string {
	if a.IsPlatformAdmin {
		return "platform_admin"
	}
	if a.IsOpsReviewer {
		return "ops_reviewer"
	}
	if len(a.Roles) > 0 {
		return strings.Join(a.Roles, ",")
	}
	return "user"
}

type authScope string

const (
	scopeRead            authScope = "read"
	scopeCreate          authScope = "create"
	scopeManageWorkflow  authScope = "manage_workflow"
	scopeUploadEvidence  authScope = "upload_evidence"
	scopeReviewEvidence  authScope = "review_evidence"
	scopeSubmitEvidence  authScope = "submit_evidence"
	scopeResolveInternal authScope = "resolve_internal"
	scopeFinancialAction authScope = "financial_action"
)

var (
	reRawPAN       = regexp.MustCompile(`\b\d{12,19}\b`)
	reSensitiveKey = regexp.MustCompile(`(?i)\b(cvv|cvc|card_number|pan|pin|secret_key|private_key|account_number|iban|routing_number|swift_bic|sort_code|ifsc|sk_live|sk_test|rk_live|rk_test|rzp_live|whsec)(?:[=:\s_\-]|\b)`)
)

// ValidateNoSensitiveCardData rejects raw card numbers, CVVs, banking credentials,
// and secrets from descriptions, notes, or evidence metadata.
func ValidateNoSensitiveCardData(fields ...string) error {
	for _, f := range fields {
		if strings.TrimSpace(f) == "" {
			continue
		}
		if reRawPAN.MatchString(f) || reSensitiveKey.MatchString(f) {
			metricSecurityEventsTotal.WithLabelValues("raw_credentials_rejected").Inc()
			return ErrCredentialsRejected
		}
	}
	return nil
}

// authorizeMerchantScopeTx verifies tenant isolation and RBAC strictly from server-side
// JWT identity and live merchant_memberships rows (revoked memberships immediately lose access).
func authorizeMerchantScopeTx(
	ctx context.Context,
	q *walletdb.Queries,
	actor Actor,
	merchantID uuid.UUID,
	customerID *uuid.UUID,
	scope authScope,
) (string, error) {
	if actor.UserID == uuid.Nil || actor.IsServiceAccount {
		metricSecurityEventsTotal.WithLabelValues("unauthenticated_or_service").Inc()
		return "", ErrPermissionDenied
	}
	// Platform ops admin/reviewer may operate across merchants for authorized scopes.
	if actor.IsPlatformAdmin || (actor.IsOpsReviewer && scope != scopeFinancialAction) {
		return actor.ActorRoleLabel(), nil
	}
	// Ops reviewer may review evidence, resolve internal disputes, start investigations, etc.
	if actor.IsOpsReviewer {
		return actor.ActorRoleLabel(), nil
	}

	// Customer access: only permitted to read or open an internal dispute on their OWN transaction.
	if customerID != nil && *customerID == actor.UserID && merchantID != actor.UserID {
		if scope == scopeRead || scope == scopeCreate {
			return "customer", nil
		}
		metricSecurityEventsTotal.WithLabelValues("customer_action_denied").Inc()
		return "", ErrPermissionDenied
	}

	// Check live merchant_memberships first so revoked owners/members lose access immediately.
	m, err := q.GetMerchantMembership(ctx, walletdb.GetMerchantMembershipParams{
		MerchantID: merchantID,
		UserID:     actor.UserID,
	})
	if err == nil {
		if m.Status != "active" {
			metricSecurityEventsTotal.WithLabelValues("revoked_membership").Inc()
			return "", ErrPermissionDenied
		}
		if !membershipAllowsScope(m.RoleName, m.Permissions, scope) {
			metricSecurityEventsTotal.WithLabelValues("rbac_scope_denied").Inc()
			return "", fmt.Errorf("%w: role %s lacks dispute scope %s", ErrPermissionDenied, m.RoleName, scope)
		}
		return m.RoleName, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}

	// Direct merchant tenant owner fallback when no explicit membership row exists yet.
	if actor.UserID == merchantID {
		return approval.RoleMerchantOwner, nil
	}

	metricSecurityEventsTotal.WithLabelValues("cross_tenant_denied").Inc()
	return "", ErrCrossTenantDenied
}

func membershipAllowsScope(role string, perms []string, scope authScope) bool {
	if role == approval.RoleReadOnlyAuditor {
		return scope == scopeRead
	}
	switch scope {
	case scopeRead:
		return true
	case scopeCreate, scopeManageWorkflow, scopeUploadEvidence:
		switch role {
		case approval.RoleMerchantOwner, approval.RolePlatformAdmin, approval.RoleFinanceManager,
			approval.RoleFinanceMaker, approval.RoleFinanceChecker, approval.RoleSeniorApprover,
			approval.RoleComplianceReviewer:
			return true
		}
		return slices.Contains(perms, approval.PermRequestCreate)
	case scopeReviewEvidence:
		switch role {
		case approval.RoleMerchantOwner, approval.RolePlatformAdmin, approval.RoleFinanceManager,
			approval.RoleFinanceChecker, approval.RoleSeniorApprover, approval.RoleComplianceReviewer:
			return true
		}
		return slices.Contains(perms, approval.PermRequestApprove)
	case scopeSubmitEvidence, scopeResolveInternal, scopeFinancialAction:
		switch role {
		case approval.RoleMerchantOwner, approval.RolePlatformAdmin, approval.RoleFinanceManager,
			approval.RoleSeniorApprover, approval.RoleComplianceReviewer:
			return true
		}
		return slices.Contains(perms, approval.PermRequestApprove)
	default:
		return false
	}
}
