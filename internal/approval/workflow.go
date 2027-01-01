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
	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// CheckGateInput captures the operation metadata inspected against merchant approval policies.
type CheckGateInput struct {
	MerchantID      uuid.UUID
	ActorID         uuid.UUID
	OperationType   OperationType
	TargetType      string
	TargetID        uuid.UUID
	AmountMinor     int64
	Currency        string
	RiskLevel       string
	RecipientRef    string
	RecipientUserID *uuid.UUID
	CanonicalParams any
	IdempotencyKey  string
	Reason          string
	CorrelationID   string
}

// CreateRequestInput creates a standalone approval request via REST API.
type CreateRequestInput struct {
	MerchantID      uuid.UUID       `json:"merchant_id"`
	OperationType   string          `json:"operation_type"`
	TargetType      string          `json:"target_type"`
	TargetID        uuid.UUID       `json:"target_id"`
	AmountMinor     int64           `json:"amount_minor"`
	Currency        string          `json:"currency,omitempty"`
	RiskLevel       string          `json:"risk_level,omitempty"`
	RecipientRef    string          `json:"recipient_ref,omitempty"`
	RecipientUserID *uuid.UUID      `json:"recipient_user_id,omitempty"`
	OperationParams json.RawMessage `json:"operation_params,omitempty"`
	Reason          string          `json:"reason,omitempty"`
}

// ListRequestsFilter filters paginated approval requests.
type ListRequestsFilter struct {
	MerchantID    *uuid.UUID
	InitiatedBy   *uuid.UUID
	Status        string
	OperationType string
	Cursor        string
	Limit         int32
}

// RequestPage returns paginated approval requests.
type RequestPage struct {
	Items      []ApprovalRequest `json:"items"`
	NextCursor string            `json:"next_cursor,omitempty"`
}

// WorkerTickSummary reports expired, escalated, and dispatched counts per tick.
type WorkerTickSummary struct {
	LeasesRecovered int `json:"leases_recovered"`
	ExpiringNotices int `json:"expiring_notices"`
	ExpiredCount    int `json:"expired_count"`
	EscalatedCount  int `json:"escalated_count"`
	DispatchedCount int `json:"dispatched_count"`
}

// CheckOrGateTx evaluates whether an operation triggers an active approval policy inside an
// originating service's database transaction. If no active policy matches (or ctx carries
// BypassApprovalContext), it returns (nil, nil) so existing execution proceeds synchronously.
func (s *Service) CheckOrGateTx(ctx context.Context, tx pgx.Tx, q *walletdb.Queries, in CheckGateInput) (*ApprovalRequiredError, error) {
	if IsApprovalBypassed(ctx) {
		return nil, nil
	}
	if !in.OperationType.Valid() {
		return nil, fmt.Errorf("%w: invalid operation %q", ErrInvalidPolicy, in.OperationType)
	}
	if in.OperationType.MonetaryAmountRequired() && in.AmountMinor <= 0 {
		var v apperr.ValidationError
		v.Add("amount_minor", "must be positive")
		return nil, v.Err()
	}

	pv, stRows, matched, err := s.matchActivePolicyTx(ctx, q, in.MerchantID, in.OperationType, in.Currency, in.AmountMinor, in.RiskLevel)
	if err != nil {
		return nil, err
	}
	if !matched {
		return nil, nil
	}

	if err := ensureMerchantActiveTx(ctx, q, in.MerchantID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.IdempotencyKey) == "" {
		return nil, idempotency.ErrKeyRequired
	}

	req, err := s.insertApprovalRequestWithPolicyTx(ctx, tx, q, pv, stRows, in)
	if err != nil {
		return nil, err
	}
	return &ApprovalRequiredError{Request: req}, nil
}

// CreateApprovalRequest creates an approval request explicitly through POST /v1/approval-requests.
func (s *Service) CreateApprovalRequest(ctx context.Context, actor Actor, in CreateRequestInput, idempKey string) (ApprovalDetail, error) {
	if strings.TrimSpace(idempKey) == "" {
		return ApprovalDetail{}, idempotency.ErrKeyRequired
	}
	op := OperationType(strings.ToLower(strings.TrimSpace(in.OperationType)))
	if !op.Valid() {
		var v apperr.ValidationError
		v.Add("operation_type", "unsupported operation_type")
		return ApprovalDetail{}, v.Err()
	}
	cur := strings.ToUpper(strings.TrimSpace(in.Currency))
	if op.MonetaryAmountRequired() {
		if in.AmountMinor <= 0 {
			var v apperr.ValidationError
			v.Add("amount_minor", "must be > 0")
			return ApprovalDetail{}, v.Err()
		}
		if _, ok := fx.Currency(cur); !ok {
			var v apperr.ValidationError
			v.Add("currency", "unsupported currency")
			return ApprovalDetail{}, v.Err()
		}
	}
	if in.MerchantID == uuid.Nil || in.TargetID == uuid.Nil || strings.TrimSpace(in.TargetType) == "" {
		var v apperr.ValidationError
		v.Add("target_id", "merchant_id, target_type, and target_id are required")
		return ApprovalDetail{}, v.Err()
	}

	var reqID uuid.UUID
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		if _, err := s.requireTenantPermissionTx(ctx, q, in.MerchantID, actor, PermRequestCreate); err != nil {
			return err
		}
		if err := ensureMerchantActiveTx(ctx, q, in.MerchantID); err != nil {
			return err
		}
		pv, stRows, matched, err := s.matchActivePolicyTx(ctx, q, in.MerchantID, op, cur, in.AmountMinor, in.RiskLevel)
		if err != nil {
			return err
		}
		if !matched {
			return ErrNoMatchingPolicy
		}
		req, err := s.insertApprovalRequestWithPolicyTx(ctx, tx, q, pv, stRows, CheckGateInput{
			MerchantID:      in.MerchantID,
			ActorID:         actor.UserID,
			OperationType:   op,
			TargetType:      in.TargetType,
			TargetID:        in.TargetID,
			AmountMinor:     in.AmountMinor,
			Currency:        cur,
			RiskLevel:       in.RiskLevel,
			RecipientRef:    in.RecipientRef,
			RecipientUserID: in.RecipientUserID,
			CanonicalParams: in.OperationParams,
			IdempotencyKey:  idempKey,
			Reason:          in.Reason,
			CorrelationID:   actor.CorrelationID,
		})
		if err != nil {
			return err
		}
		reqID = req.ID
		return nil
	})
	if err != nil {
		return ApprovalDetail{}, err
	}
	return s.GetApprovalRequest(ctx, actor, reqID)
}

func (s *Service) insertApprovalRequestWithPolicyTx(
	ctx context.Context,
	tx pgx.Tx,
	q *walletdb.Queries,
	pv walletdb.ApprovalPolicyVersion,
	stRows []walletdb.ApprovalPolicyStage,
	in CheckGateInput,
) (ApprovalRequest, error) {
	if len(stRows) == 0 {
		return ApprovalRequest{}, fmt.Errorf("%w: matched policy version has no stages", ErrInvalidPolicy)
	}

	rawParams, err := marshalCanonicalParams(in.CanonicalParams)
	if err != nil {
		return ApprovalRequest{}, err
	}
	cur := strings.ToUpper(strings.TrimSpace(in.Currency))
	cleanParams, canonicalPayload, digestHex, hmacHex, err := BuildCanonicalDigest(SnapshotPayload{
		MerchantID:      in.MerchantID,
		InitiatedBy:     in.ActorID,
		OperationType:   string(in.OperationType),
		TargetType:      in.TargetType,
		TargetID:        in.TargetID,
		AmountMinor:     in.AmountMinor,
		Currency:        cur,
		RecipientRef:    in.RecipientRef,
		RecipientUserID: in.RecipientUserID,
		PolicyID:        pv.PolicyID,
		PolicyVersion:   pv.Version,
		CanonicalParams: rawParams,
	}, s.hmacKey)
	if err != nil {
		return ApprovalRequest{}, err
	}

	// Idempotent replay check via unique (merchant_id, idempotency_key).
	if existing, err := q.GetApprovalRequestByIdempKey(ctx, walletdb.GetApprovalRequestByIdempKeyParams{
		MerchantID:     in.MerchantID,
		IdempotencyKey: in.IdempotencyKey,
	}); err == nil {
		if existing.RequestDigest != digestHex {
			return ApprovalRequest{}, idempotency.ErrKeyReused
		}
		metricDuplicatesPrevented.WithLabelValues("request_idempotency").Inc()
		return toRequest(existing), nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return ApprovalRequest{}, err
	}

	// Prevent opening duplicate active approval requests for the same canonical operation payload.
	if openDup, err := q.GetOpenApprovalRequestByDigest(ctx, walletdb.GetOpenApprovalRequestByDigestParams{
		MerchantID:    in.MerchantID,
		OperationType: string(in.OperationType),
		TargetID:      in.TargetID,
		RequestDigest: digestHex,
	}); err == nil && openDup.ID != uuid.Nil {
		metricDuplicatesPrevented.WithLabelValues("open_digest_dedup").Inc()
		return ApprovalRequest{}, ErrOpenRequestExists
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return ApprovalRequest{}, err
	}

	now := s.nowUTC()
	expiresAt := now.Add(time.Duration(pv.ApprovalTtlSeconds) * time.Second)
	var escalateAt *time.Time
	if pv.EscalationAfterSeconds > 0 {
		t := now.Add(time.Duration(pv.EscalationAfterSeconds) * time.Second)
		escalateAt = &t
	}
	risk := strings.ToLower(strings.TrimSpace(in.RiskLevel))
	if risk == "" {
		risk = "medium"
	}

	reqRow, err := q.CreateApprovalRequest(ctx, walletdb.CreateApprovalRequestParams{
		MerchantID:        in.MerchantID,
		OperationType:     string(in.OperationType),
		TargetType:        strings.ToLower(strings.TrimSpace(in.TargetType)),
		TargetID:          in.TargetID,
		AmountMinor:       in.AmountMinor,
		Currency:          cur,
		RiskLevel:         risk,
		InitiatedBy:       in.ActorID,
		PolicyID:          pv.PolicyID,
		PolicyVersion:     pv.Version,
		PolicyVersionID:   pv.ID,
		StageMode:         pv.StageMode,
		CurrentStageOrder: 1,
		TotalStages:       int32(len(stRows)),
		RequestDigest:     digestHex,
		DigestHmac:        hmacHex,
		Status:            string(StatePendingApproval),
		IdempotencyKey:    in.IdempotencyKey,
		Reason:            strings.TrimSpace(in.Reason),
		ExpiresAt:         expiresAt,
		EscalateAt:        pgTimePtr(escalateAt),
	})
	if err != nil {
		return ApprovalRequest{}, err
	}

	snapRow, err := q.InsertApprovalRequestSnapshot(ctx, walletdb.InsertApprovalRequestSnapshotParams{
		ApprovalRequestID: reqRow.ID,
		MerchantID:        in.MerchantID,
		InitiatedBy:       in.ActorID,
		OperationType:     string(in.OperationType),
		TargetType:        strings.ToLower(strings.TrimSpace(in.TargetType)),
		TargetID:          in.TargetID,
		AmountMinor:       in.AmountMinor,
		Currency:          cur,
		RecipientRef:      strings.TrimSpace(in.RecipientRef),
		RecipientUserID:   in.RecipientUserID,
		PolicyID:          pv.PolicyID,
		PolicyVersion:     pv.Version,
		CanonicalParams:   cleanParams,
		CanonicalPayload:  canonicalPayload,
		DigestSha256:      digestHex,
		DigestHmac:        hmacHex,
		ExpiresAt:         expiresAt,
	})
	if err != nil {
		return ApprovalRequest{}, err
	}

	var assignees []uuid.UUID
	var firstStageName string
	for i, ps := range stRows {
		stageStatus := StagePending
		var actAt *time.Time
		if pv.StageMode == StageModeParallel || i == 0 {
			stageStatus = StageActive
			actAt = &now
		}
		stRow, err := q.InsertApprovalStage(ctx, walletdb.InsertApprovalStageParams{
			ApprovalRequestID:   reqRow.ID,
			MerchantID:          in.MerchantID,
			StageOrder:          ps.StageOrder,
			Name:                ps.Name,
			AllowedRoles:        nonNilSlice(ps.AllowedRoles),
			RequiredPermissions: nonNilSlice(ps.RequiredPermissions),
			ExcludedRoles:       nonNilSlice(ps.ExcludedRoles),
			RequiredApprovals:   ps.MinApprovals,
			AllowSelfApproval:   ps.AllowSelfApproval,
			Status:              string(stageStatus),
			ActivatedAt:         pgTimePtr(actAt),
		})
		if err != nil {
			return ApprovalRequest{}, err
		}
		if stageStatus == StageActive {
			if firstStageName == "" {
				firstStageName = stRow.Name
			}
			ids, err := resolveEligibleAssigneesTx(ctx, q, reqRow, pv, snapRow, stRow)
			if err != nil {
				return ApprovalRequest{}, err
			}
			for _, id := range ids {
				if !slices.Contains(assignees, id) {
					assignees = append(assignees, id)
				}
			}
		}
	}

	for _, ev := range []string{"request.created", "policy.selected", "approval.assigned"} {
		if err := s.recordAuditTx(ctx, tx, q, auditParams{
			ApprovalRequestID: &reqRow.ID,
			MerchantID:        in.MerchantID,
			ActorID:           in.ActorID.String(),
			EventType:         ev,
			ToState:           reqRow.Status,
			PolicyID:          &pv.PolicyID,
			PolicyVersion:     &pv.Version,
			RequestDigest:     digestHex,
			Reason:            strings.TrimSpace(in.Reason),
			CorrelationID:     in.CorrelationID,
			Metadata: map[string]any{
				"operation_type": reqRow.OperationType,
				"target_id":      reqRow.TargetID,
				"amount_minor":   reqRow.AmountMinor,
				"currency":       reqRow.Currency,
			},
		}); err != nil {
			return ApprovalRequest{}, err
		}
	}

	if err := enqueueOutboxTx(ctx, q, walletevents.ApprovalRequested, reqRow, &in.ActorID, assignees, 1, firstStageName, in.Reason, "", in.CorrelationID); err != nil {
		return ApprovalRequest{}, err
	}
	if len(assignees) > 0 {
		if err := enqueueOutboxTx(ctx, q, walletevents.ApprovalAssigned, reqRow, &in.ActorID, assignees, 1, firstStageName, in.Reason, "", in.CorrelationID); err != nil {
			return ApprovalRequest{}, err
		}
	}

	metricRequestsCreated.WithLabelValues(reqRow.OperationType, reqRow.Currency).Inc()
	return toRequest(reqRow), nil
}

// DecideRequest records an APPROVE or REJECT decision from an independent verified checker.
func (s *Service) DecideRequest(ctx context.Context, actor Actor, requestID uuid.UUID, decision, idempKey, reason string, stageID *uuid.UUID) (ApprovalDetail, error) {
	if strings.TrimSpace(idempKey) == "" {
		return ApprovalDetail{}, idempotency.ErrKeyRequired
	}
	dec := strings.ToUpper(strings.TrimSpace(decision))
	if dec != "APPROVE" && dec != "REJECT" {
		var v apperr.ValidationError
		v.Add("decision", "must be APPROVE or REJECT")
		return ApprovalDetail{}, v.Err()
	}
	if dec == "REJECT" && strings.TrimSpace(reason) == "" {
		var v apperr.ValidationError
		v.Add("reason", "rejection reason is required")
		return ApprovalDetail{}, v.Err()
	}

	var idempReplay bool
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		reqRow, err := q.LockApprovalRequestByID(ctx, requestID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrRequestNotFound
			}
			return err
		}

		// Idempotent replay check before mutating or failing on post-decision state.
		existingDecs, err := q.ListApprovalDecisions(ctx, requestID)
		if err != nil {
			return err
		}
		for _, d := range existingDecs {
			if d.IdempotencyKey == idempKey {
				if d.ApproverID != actor.UserID || d.Decision != dec {
					return idempotency.ErrKeyReused
				}
				metricDuplicatesPrevented.WithLabelValues("decision_idempotency").Inc()
				idempReplay = true
				return nil
			}
		}

		if reqRow.Status != string(StatePendingApproval) && reqRow.Status != string(StateInReview) {
			return fmt.Errorf("%w: cannot record decision in state %s", ErrInvalidTransition, reqRow.Status)
		}

		now := s.nowUTC()
		if !now.Before(reqRow.ExpiresAt) {
			return ErrApprovalExpired
		}

		pv, err := q.GetApprovalPolicyVersionByID(ctx, reqRow.PolicyVersionID)
		if err != nil {
			return err
		}
		snap, err := q.GetApprovalRequestSnapshot(ctx, reqRow.ID)
		if err != nil {
			return err
		}
		if reqRow.MerchantID != snap.MerchantID || reqRow.OperationType != snap.OperationType ||
			reqRow.TargetType != snap.TargetType || reqRow.TargetID != snap.TargetID ||
			reqRow.AmountMinor != snap.AmountMinor || reqRow.Currency != snap.Currency ||
			reqRow.InitiatedBy != snap.InitiatedBy {
			metricIntegrityFailures.WithLabelValues(reqRow.OperationType).Inc()
			return fmt.Errorf("%w: request header diverged from immutable snapshot", ErrDigestMismatch)
		}
		if err := VerifySnapshotIntegrity(SnapshotPayload{
			MerchantID:      snap.MerchantID,
			InitiatedBy:     snap.InitiatedBy,
			OperationType:   snap.OperationType,
			TargetType:      snap.TargetType,
			TargetID:        snap.TargetID,
			AmountMinor:     snap.AmountMinor,
			Currency:        snap.Currency,
			RecipientRef:    snap.RecipientRef,
			RecipientUserID: snap.RecipientUserID,
			PolicyID:        snap.PolicyID,
			PolicyVersion:   snap.PolicyVersion,
			CanonicalParams: snap.CanonicalParams,
		}, reqRow.RequestDigest, reqRow.DigestHmac, s.hmacKey); err != nil {
			metricIntegrityFailures.WithLabelValues(reqRow.OperationType).Inc()
			return err
		}

		stages, err := q.ListApprovalStages(ctx, reqRow.ID)
		if err != nil {
			return err
		}
		activeStage, err := s.pickEligibleStageTx(ctx, q, reqRow, pv, snap, stages, actor, dec, stageID)
		if err != nil {
			return err
		}

		res, err := s.resolveStageEligibilityTx(ctx, q, reqRow, pv, snap, activeStage, actor, dec)
		if err != nil {
			return err
		}

		lockedStage, err := q.LockApprovalStageByID(ctx, activeStage.ID)
		if err != nil {
			return err
		}
		if lockedStage.Status != string(StageActive) {
			return ErrStageNotActive
		}

		if _, err := q.InsertApprovalDecision(ctx, walletdb.InsertApprovalDecisionParams{
			ApprovalRequestID: reqRow.ID,
			StageID:           lockedStage.ID,
			MerchantID:        reqRow.MerchantID,
			ApproverID:        actor.UserID,
			DelegatedFrom:     res.DelegatedFrom,
			ActorRole:         res.EffectiveRole,
			ActorPermissions:  nonNilSlice(res.Member.Permissions),
			Decision:          dec,
			Reason:            strings.TrimSpace(reason),
			RequestDigest:     reqRow.RequestDigest,
			IdempotencyKey:    idempKey,
			CorrelationID:     actor.CorrelationID,
		}); err != nil {
			if isUniqueViolation(err) {
				metricDuplicatesPrevented.WithLabelValues("stage_duplicate").Inc()
				return ErrDuplicateApproverStage
			}
			return err
		}

		metricDecisionsTotal.WithLabelValues(reqRow.OperationType, dec).Inc()

		if dec == "REJECT" {
			return s.applyRejectionTx(ctx, tx, q, reqRow, lockedStage, res, actor, now, reason)
		}
		return s.applyApprovalProgressTx(ctx, tx, q, reqRow, pv, snap, lockedStage, stages, res, actor, now, reason)
	})
	if err != nil {
		return ApprovalDetail{}, err
	}
	_ = idempReplay
	return s.GetApprovalRequest(ctx, actor, requestID)
}

func (s *Service) pickEligibleStageTx(
	ctx context.Context,
	q *walletdb.Queries,
	req walletdb.ApprovalRequest,
	pv walletdb.ApprovalPolicyVersion,
	snap walletdb.ApprovalRequestSnapshot,
	stages []walletdb.ApprovalStage,
	actor Actor,
	decision string,
	stageID *uuid.UUID,
) (walletdb.ApprovalStage, error) {
	if stageID != nil && *stageID != uuid.Nil {
		for _, st := range stages {
			if st.ID == *stageID {
				return st, nil
			}
		}
		return walletdb.ApprovalStage{}, ErrStageNotFound
	}
	var active []walletdb.ApprovalStage
	for _, st := range stages {
		if st.Status == string(StageActive) {
			active = append(active, st)
		}
	}
	if len(active) == 0 {
		return walletdb.ApprovalStage{}, ErrStageNotActive
	}
	if len(active) == 1 || req.StageMode == StageModeSequential {
		return active[0], nil
	}
	// In parallel stage mode, select the first active stage where actor has not voted and is eligible.
	var firstErr error
	for _, st := range active {
		if _, err := s.resolveStageEligibilityTx(ctx, q, req, pv, snap, st, actor, decision); err == nil {
			return st, nil
		} else if firstErr == nil {
			firstErr = err
		}
	}
	if firstErr != nil {
		return walletdb.ApprovalStage{}, firstErr
	}
	return active[0], nil
}

func (s *Service) applyRejectionTx(
	ctx context.Context,
	tx pgx.Tx,
	q *walletdb.Queries,
	reqRow walletdb.ApprovalRequest,
	lockedStage walletdb.ApprovalStage,
	res approverResolution,
	actor Actor,
	now time.Time,
	reason string,
) error {
	fromState := reqRow.Status
	if _, err := q.UpdateApprovalStageProgress(ctx, walletdb.UpdateApprovalStageProgressParams{
		ApprovedCount: lockedStage.ApprovedCount,
		Status:        string(StageRejected),
		Escalated:     lockedStage.Escalated,
		CompletedAt:   pgTime(now),
		ID:            lockedStage.ID,
	}); err != nil {
		return err
	}
	updated, err := q.UpdateApprovalRequestState(ctx, walletdb.UpdateApprovalRequestStateParams{
		Status:            string(StateRejected),
		CurrentStageOrder: reqRow.CurrentStageOrder,
		PolicyID:          reqRow.PolicyID,
		PolicyVersion:     reqRow.PolicyVersion,
		PolicyVersionID:   reqRow.PolicyVersionID,
		StageMode:         reqRow.StageMode,
		TotalStages:       reqRow.TotalStages,
		RejectionReason:   strings.TrimSpace(reason),
		RejectedAt:        pgTime(now),
		ID:                reqRow.ID,
		ExpectedVersion:   reqRow.Version,
	})
	if err != nil {
		return err
	}
	if err := s.recordAuditTx(ctx, tx, q, auditParams{
		ApprovalRequestID: &reqRow.ID,
		MerchantID:        reqRow.MerchantID,
		ActorID:           actor.UserID.String(),
		ActorRole:         res.EffectiveRole,
		ActorPermissions:  res.Member.Permissions,
		EventType:         "approval.rejected",
		FromState:         fromState,
		ToState:           string(StateRejected),
		Decision:          "REJECT",
		PolicyID:          &reqRow.PolicyID,
		PolicyVersion:     &reqRow.PolicyVersion,
		RequestDigest:     reqRow.RequestDigest,
		Reason:            strings.TrimSpace(reason),
		CorrelationID:     actor.CorrelationID,
	}); err != nil {
		return err
	}
	return enqueueOutboxTx(ctx, q, walletevents.ApprovalRejected, updated, &actor.UserID, nil, lockedStage.StageOrder, lockedStage.Name, reason, "", actor.CorrelationID)
}

func (s *Service) applyApprovalProgressTx(
	ctx context.Context,
	tx pgx.Tx,
	q *walletdb.Queries,
	reqRow walletdb.ApprovalRequest,
	pv walletdb.ApprovalPolicyVersion,
	snap walletdb.ApprovalRequestSnapshot,
	lockedStage walletdb.ApprovalStage,
	allStages []walletdb.ApprovalStage,
	res approverResolution,
	actor Actor,
	now time.Time,
	reason string,
) error {
	fromState := reqRow.Status
	newCount := lockedStage.ApprovedCount + 1
	stageCompleted := newCount >= lockedStage.RequiredApprovals
	stageStatus := lockedStage.Status
	var stageCompAt pgtype.Timestamptz
	if stageCompleted {
		stageStatus = string(StageCompleted)
		stageCompAt = pgTime(now)
	}

	if _, err := q.UpdateApprovalStageProgress(ctx, walletdb.UpdateApprovalStageProgressParams{
		ApprovedCount: newCount,
		Status:        stageStatus,
		Escalated:     lockedStage.Escalated,
		CompletedAt:   stageCompAt,
		ID:            lockedStage.ID,
	}); err != nil {
		return err
	}

	if err := s.recordAuditTx(ctx, tx, q, auditParams{
		ApprovalRequestID: &reqRow.ID,
		MerchantID:        reqRow.MerchantID,
		ActorID:           actor.UserID.String(),
		ActorRole:         res.EffectiveRole,
		ActorPermissions:  res.Member.Permissions,
		EventType:         "approval.submitted",
		FromState:         fromState,
		ToState:           fromState,
		Decision:          "APPROVE",
		PolicyID:          &reqRow.PolicyID,
		PolicyVersion:     &reqRow.PolicyVersion,
		RequestDigest:     reqRow.RequestDigest,
		Reason:            strings.TrimSpace(reason),
		CorrelationID:     actor.CorrelationID,
		Metadata: map[string]any{
			"stage_id":       lockedStage.ID,
			"stage_order":    lockedStage.StageOrder,
			"delegated_from": res.DelegatedFrom,
		},
	}); err != nil {
		return err
	}

	if !stageCompleted {
		_, err := q.UpdateApprovalRequestState(ctx, walletdb.UpdateApprovalRequestStateParams{
			Status:            string(StateInReview),
			CurrentStageOrder: reqRow.CurrentStageOrder,
			PolicyID:          reqRow.PolicyID,
			PolicyVersion:     reqRow.PolicyVersion,
			PolicyVersionID:   reqRow.PolicyVersionID,
			StageMode:         reqRow.StageMode,
			TotalStages:       reqRow.TotalStages,
			ID:                reqRow.ID,
			ExpectedVersion:   reqRow.Version,
		})
		return err
	}

	metricStageCompletions.WithLabelValues(reqRow.OperationType, reqRow.StageMode).Inc()

	if err := s.recordAuditTx(ctx, tx, q, auditParams{
		ApprovalRequestID: &reqRow.ID,
		MerchantID:        reqRow.MerchantID,
		ActorID:           actor.UserID.String(),
		ActorRole:         res.EffectiveRole,
		EventType:         "stage.completed",
		FromState:         fromState,
		ToState:           string(StateInReview),
		PolicyID:          &reqRow.PolicyID,
		PolicyVersion:     &reqRow.PolicyVersion,
		RequestDigest:     reqRow.RequestDigest,
		CorrelationID:     actor.CorrelationID,
		Metadata:          map[string]any{"stage_order": lockedStage.StageOrder, "stage_name": lockedStage.Name},
	}); err != nil {
		return err
	}

	// Determine next stage or whether all stages have now completed.
	var nextStage *walletdb.ApprovalStage
	allCompleted := true
	for i := range allStages {
		st := allStages[i]
		if st.ID == lockedStage.ID {
			continue
		}
		if st.Status != string(StageCompleted) && st.Status != string(StageCancelled) {
			allCompleted = false
			if st.Status == string(StagePending) && nextStage == nil {
				copySt := st
				nextStage = &copySt
			}
		}
	}

	if !allCompleted {
		curOrder := reqRow.CurrentStageOrder
		var assignees []uuid.UUID
		var stageName string
		if reqRow.StageMode == StageModeSequential && nextStage != nil {
			activated, err := q.UpdateApprovalStageProgress(ctx, walletdb.UpdateApprovalStageProgressParams{
				ApprovedCount: nextStage.ApprovedCount,
				Status:        string(StageActive),
				Escalated:     nextStage.Escalated,
				ActivatedAt:   pgTime(now),
				ID:            nextStage.ID,
			})
			if err != nil {
				return err
			}
			curOrder = activated.StageOrder
			stageName = activated.Name
			assignees, _ = resolveEligibleAssigneesTx(ctx, q, reqRow, pv, snap, activated)
		}
		updated, err := q.UpdateApprovalRequestState(ctx, walletdb.UpdateApprovalRequestStateParams{
			Status:            string(StateInReview),
			CurrentStageOrder: curOrder,
			PolicyID:          reqRow.PolicyID,
			PolicyVersion:     reqRow.PolicyVersion,
			PolicyVersionID:   reqRow.PolicyVersionID,
			StageMode:         reqRow.StageMode,
			TotalStages:       reqRow.TotalStages,
			ID:                reqRow.ID,
			ExpectedVersion:   reqRow.Version,
		})
		if err != nil {
			return err
		}
		if err := enqueueOutboxTx(ctx, q, walletevents.ApprovalStageCompleted, updated, &actor.UserID, nil, lockedStage.StageOrder, lockedStage.Name, "", "", actor.CorrelationID); err != nil {
			return err
		}
		if len(assignees) > 0 {
			return enqueueOutboxTx(ctx, q, walletevents.ApprovalAssigned, updated, &actor.UserID, assignees, curOrder, stageName, "", "", actor.CorrelationID)
		}
		return nil
	}

	// All stages satisfied: first transition cleanly to APPROVED, then queue durable execution!
	approvedRow, err := q.UpdateApprovalRequestState(ctx, walletdb.UpdateApprovalRequestStateParams{
		Status:            string(StateApproved),
		CurrentStageOrder: reqRow.TotalStages,
		PolicyID:          reqRow.PolicyID,
		PolicyVersion:     reqRow.PolicyVersion,
		PolicyVersionID:   reqRow.PolicyVersionID,
		StageMode:         reqRow.StageMode,
		TotalStages:       reqRow.TotalStages,
		ApprovedAt:        pgTime(now),
		ID:                reqRow.ID,
		ExpectedVersion:   reqRow.Version,
	})
	if err != nil {
		return err
	}
	metricApprovalDuration.WithLabelValues(reqRow.OperationType).Observe(now.Sub(reqRow.CreatedAt).Seconds())

	if err := s.recordAuditTx(ctx, tx, q, auditParams{
		ApprovalRequestID: &reqRow.ID,
		MerchantID:        reqRow.MerchantID,
		ActorID:           actor.UserID.String(),
		ActorRole:         res.EffectiveRole,
		EventType:         "request.approved",
		FromState:         fromState,
		ToState:           string(StateApproved),
		PolicyID:          &reqRow.PolicyID,
		PolicyVersion:     &reqRow.PolicyVersion,
		RequestDigest:     reqRow.RequestDigest,
		CorrelationID:     actor.CorrelationID,
	}); err != nil {
		return err
	}
	if err := enqueueOutboxTx(ctx, q, walletevents.ApprovalApproved, approvedRow, &actor.UserID, nil, lockedStage.StageOrder, lockedStage.Name, "", "", actor.CorrelationID); err != nil {
		return err
	}

	return s.queueExecutionInstructionTx(ctx, tx, q, approvedRow, now, actor.UserID.String(), actor.CorrelationID)
}

func (s *Service) queueExecutionInstructionTx(
	ctx context.Context,
	tx pgx.Tx,
	q *walletdb.Queries,
	reqRow walletdb.ApprovalRequest,
	now time.Time,
	actorID, corrID string,
) error {
	if _, err := q.CreateApprovalExecutionRecord(ctx, walletdb.CreateApprovalExecutionRecordParams{
		ApprovalRequestID: reqRow.ID,
		MerchantID:        reqRow.MerchantID,
		OperationType:     reqRow.OperationType,
		TargetType:        reqRow.TargetType,
		TargetID:          reqRow.TargetID,
		IdempotencyKey:    fmt.Sprintf("approval-exec:%s:%s", reqRow.ID, reqRow.RequestDigest[:16]),
		RequestDigest:     reqRow.RequestDigest,
		Status:            string(ExecQueued),
		NextAttemptAt:     now,
	}); err != nil {
		if !isUniqueViolation(err) {
			return err
		}
	}
	if _, err := q.UpdateApprovalRequestState(ctx, walletdb.UpdateApprovalRequestStateParams{
		Status:            string(StateExecutionQueued),
		CurrentStageOrder: reqRow.CurrentStageOrder,
		PolicyID:          reqRow.PolicyID,
		PolicyVersion:     reqRow.PolicyVersion,
		PolicyVersionID:   reqRow.PolicyVersionID,
		StageMode:         reqRow.StageMode,
		TotalStages:       reqRow.TotalStages,
		ID:                reqRow.ID,
		ExpectedVersion:   reqRow.Version,
	}); err != nil {
		return err
	}
	return s.recordAuditTx(ctx, tx, q, auditParams{
		ApprovalRequestID: &reqRow.ID,
		MerchantID:        reqRow.MerchantID,
		ActorID:           actorID,
		EventType:         "execution.queued",
		FromState:         string(StateApproved),
		ToState:           string(StateExecutionQueued),
		PolicyID:          &reqRow.PolicyID,
		PolicyVersion:     &reqRow.PolicyVersion,
		RequestDigest:     reqRow.RequestDigest,
		CorrelationID:     corrID,
	})
}

// CancelRequest cancels a pre-execution approval request safely.
func (s *Service) CancelRequest(ctx context.Context, actor Actor, requestID uuid.UUID, reason string) (ApprovalDetail, error) {
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		reqRow, err := q.LockApprovalRequestByID(ctx, requestID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrRequestNotFound
			}
			return err
		}
		mem, err := s.requireTenantPermissionTx(ctx, q, reqRow.MerchantID, actor, PermRequestCancel)
		if err != nil {
			return err
		}
		if !actor.IsPlatformAdmin && reqRow.InitiatedBy != actor.UserID && mem.RoleName != RoleMerchantOwner {
			return ErrPermissionDenied
		}
		if reqRow.Status != string(StateDraft) &&
			reqRow.Status != string(StatePendingApproval) &&
			reqRow.Status != string(StateInReview) &&
			reqRow.Status != string(StateApproved) &&
			reqRow.Status != string(StateExecutionQueued) {
			return fmt.Errorf("%w: cannot cancel request in state %s", ErrInvalidTransition, reqRow.Status)
		}

		// If queued for execution, cancel any unstarted execution record inside the same lock.
		if exRow, err := q.GetApprovalExecutionByRequestID(ctx, reqRow.ID); err == nil {
			if exRow.Status == string(ExecExecuting) || exRow.Status == string(ExecSucceeded) {
				return fmt.Errorf("%w: execution already %s", ErrInvalidTransition, exRow.Status)
			}
			_, _ = q.UpdateApprovalExecutionWithFence(ctx, walletdb.UpdateApprovalExecutionWithFenceParams{
				Status:        string(ExecCancelled),
				AttemptCount:  exRow.AttemptCount,
				NextAttemptAt: exRow.NextAttemptAt,
				FailureCode:   "request_cancelled",
				FailureReason: nonEmpty(strings.TrimSpace(reason), "cancelled"),
				CompletedAt:   pgTime(s.nowUTC()),
				ID:            exRow.ID,
				FencingToken:  exRow.FencingToken,
			})
		}

		now := s.nowUTC()
		stages, err := q.ListApprovalStages(ctx, reqRow.ID)
		if err != nil {
			return err
		}
		for _, st := range stages {
			if st.Status == string(StageActive) || st.Status == string(StagePending) {
				if _, err := q.UpdateApprovalStageProgress(ctx, walletdb.UpdateApprovalStageProgressParams{
					ApprovedCount: st.ApprovedCount,
					Status:        string(StageCancelled),
					Escalated:     st.Escalated,
					CompletedAt:   pgTime(now),
					ID:            st.ID,
				}); err != nil {
					return err
				}
			}
		}

		fromState := reqRow.Status
		updated, err := q.UpdateApprovalRequestState(ctx, walletdb.UpdateApprovalRequestStateParams{
			Status:             string(StateCancelled),
			CurrentStageOrder:  reqRow.CurrentStageOrder,
			PolicyID:           reqRow.PolicyID,
			PolicyVersion:      reqRow.PolicyVersion,
			PolicyVersionID:    reqRow.PolicyVersionID,
			StageMode:          reqRow.StageMode,
			TotalStages:        reqRow.TotalStages,
			CancellationReason: nonEmpty(strings.TrimSpace(reason), "cancelled"),
			CancelledAt:        pgTime(now),
			ID:                 reqRow.ID,
			ExpectedVersion:    reqRow.Version,
		})
		if err != nil {
			return err
		}

		if err := s.recordAuditTx(ctx, tx, q, auditParams{
			ApprovalRequestID: &reqRow.ID,
			MerchantID:        reqRow.MerchantID,
			ActorID:           actor.UserID.String(),
			ActorRole:         mem.RoleName,
			EventType:         "request.cancelled",
			FromState:         fromState,
			ToState:           string(StateCancelled),
			RequestDigest:     reqRow.RequestDigest,
			Reason:            strings.TrimSpace(reason),
			CorrelationID:     actor.CorrelationID,
		}); err != nil {
			return err
		}
		return enqueueOutboxTx(ctx, q, walletevents.ApprovalCancelled, updated, &actor.UserID, nil, reqRow.CurrentStageOrder, "", reason, "", actor.CorrelationID)
	})
	if err != nil {
		return ApprovalDetail{}, err
	}
	return s.GetApprovalRequest(ctx, actor, requestID)
}

// EscalateRequest escalates a pending request to targetRole (or the policy's configured escalation role).
func (s *Service) EscalateRequest(ctx context.Context, actor Actor, requestID uuid.UUID, targetRole, reason string) (ApprovalDetail, error) {
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		reqRow, err := q.LockApprovalRequestByID(ctx, requestID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrRequestNotFound
			}
			return err
		}
		mem, err := s.requireTenantPermissionTx(ctx, q, reqRow.MerchantID, actor, PermRequestEscalate)
		if err != nil {
			return err
		}
		if reqRow.Status != string(StatePendingApproval) && reqRow.Status != string(StateInReview) {
			return fmt.Errorf("%w: cannot escalate in state %s", ErrInvalidTransition, reqRow.Status)
		}
		pv, err := q.GetApprovalPolicyVersionByID(ctx, reqRow.PolicyVersionID)
		if err != nil {
			return err
		}
		role := strings.TrimSpace(targetRole)
		if role == "" {
			role = pv.EscalationRole
		}
		if !ValidRole(role) {
			var v apperr.ValidationError
			v.Add("escalated_to_role", "valid role required for escalation")
			return v.Err()
		}

		now := s.nowUTC()
		updated, err := q.MarkApprovalEscalated(ctx, walletdb.MarkApprovalEscalatedParams{
			Now:             pgTime(now),
			EscalatedToRole: role,
			ID:              reqRow.ID,
		})
		if err != nil {
			return err
		}
		stages, err := q.ListApprovalStages(ctx, reqRow.ID)
		if err != nil {
			return err
		}
		for _, st := range stages {
			if st.Status == string(StageActive) {
				if _, err := q.UpdateApprovalStageProgress(ctx, walletdb.UpdateApprovalStageProgressParams{
					ApprovedCount: st.ApprovedCount,
					Status:        st.Status,
					Escalated:     true,
					ID:            st.ID,
				}); err != nil {
					return err
				}
			}
		}

		metricEscalatedTotal.WithLabelValues(reqRow.OperationType).Inc()
		if err := s.recordAuditTx(ctx, tx, q, auditParams{
			ApprovalRequestID: &reqRow.ID,
			MerchantID:        reqRow.MerchantID,
			ActorID:           actor.UserID.String(),
			ActorRole:         mem.RoleName,
			EventType:         "request.escalated",
			FromState:         reqRow.Status,
			ToState:           reqRow.Status,
			Reason:            nonEmpty(strings.TrimSpace(reason), "manual escalation to "+role),
			CorrelationID:     actor.CorrelationID,
			Metadata:          map[string]any{"escalated_to_role": role},
		}); err != nil {
			return err
		}
		return enqueueOutboxTx(ctx, q, walletevents.ApprovalEscalated, updated, &actor.UserID, nil, reqRow.CurrentStageOrder, role, reason, "", actor.CorrelationID)
	})
	if err != nil {
		return ApprovalDetail{}, err
	}
	return s.GetApprovalRequest(ctx, actor, requestID)
}

// ReevaluateRequest migrates a pending request to the merchant's current active policy
// ONLY when authorized under PermPolicyActivate / PermAdminOverride and permitted by policy.
func (s *Service) ReevaluateRequest(ctx context.Context, actor Actor, requestID uuid.UUID, reason string) (ApprovalDetail, error) {
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		reqRow, err := q.LockApprovalRequestByID(ctx, requestID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrRequestNotFound
			}
			return err
		}
		mem, err := s.requireTenantPermissionTx(ctx, q, reqRow.MerchantID, actor, PermPolicyActivate)
		if err != nil {
			return err
		}
		if reqRow.Status != string(StatePendingApproval) && reqRow.Status != string(StateInReview) {
			return fmt.Errorf("%w: only pending requests can be re-evaluated", ErrInvalidTransition)
		}
		oldPV, err := q.GetApprovalPolicyVersionByID(ctx, reqRow.PolicyVersionID)
		if err != nil {
			return err
		}
		if !oldPV.AllowControlledReevaluation && !actor.IsPlatformAdmin {
			return fmt.Errorf("%w: policy v%d does not permit controlled re-evaluation", ErrInvalidPolicy, oldPV.Version)
		}
		newPV, newStages, matched, err := s.matchActivePolicyTx(ctx, q, reqRow.MerchantID, OperationType(reqRow.OperationType), reqRow.Currency, reqRow.AmountMinor, reqRow.RiskLevel)
		if err != nil {
			return err
		}
		if !matched {
			return ErrNoMatchingPolicy
		}

		// Close superseded stages before instantiating the new policy version's stages.
		oldStages, err := q.ListApprovalStages(ctx, reqRow.ID)
		if err != nil {
			return err
		}
		now := s.nowUTC()
		maxOrder := int32(0)
		for _, st := range oldStages {
			if st.StageOrder > maxOrder {
				maxOrder = st.StageOrder
			}
			if st.Status == string(StageActive) || st.Status == string(StagePending) {
				if _, err := q.UpdateApprovalStageProgress(ctx, walletdb.UpdateApprovalStageProgressParams{
					ApprovedCount: st.ApprovedCount,
					Status:        string(StageCancelled),
					Escalated:     st.Escalated,
					CompletedAt:   pgTime(now),
					ID:            st.ID,
				}); err != nil {
					return err
				}
			}
		}

		for i, ps := range newStages {
			stStatus := StagePending
			var actAt *time.Time
			if newPV.StageMode == StageModeParallel || i == 0 {
				stStatus = StageActive
				actAt = &now
			}
			if _, err := q.InsertApprovalStage(ctx, walletdb.InsertApprovalStageParams{
				ApprovalRequestID:   reqRow.ID,
				MerchantID:          reqRow.MerchantID,
				StageOrder:          maxOrder + ps.StageOrder,
				Name:                fmt.Sprintf("v%d:%s", newPV.Version, ps.Name),
				AllowedRoles:        nonNilSlice(ps.AllowedRoles),
				RequiredPermissions: nonNilSlice(ps.RequiredPermissions),
				ExcludedRoles:       nonNilSlice(ps.ExcludedRoles),
				RequiredApprovals:   ps.MinApprovals,
				AllowSelfApproval:   ps.AllowSelfApproval,
				Status:              string(stStatus),
				ActivatedAt:         pgTimePtr(actAt),
			}); err != nil {
				return err
			}
		}

		if _, err := q.UpdateApprovalRequestState(ctx, walletdb.UpdateApprovalRequestStateParams{
			Status:            string(StatePendingApproval),
			CurrentStageOrder: maxOrder + 1,
			PolicyID:          newPV.PolicyID,
			PolicyVersion:     newPV.Version,
			PolicyVersionID:   newPV.ID,
			StageMode:         newPV.StageMode,
			TotalStages:       int32(len(newStages)),
			ID:                reqRow.ID,
			ExpectedVersion:   reqRow.Version,
		}); err != nil {
			return err
		}

		return s.recordAuditTx(ctx, tx, q, auditParams{
			ApprovalRequestID: &reqRow.ID,
			MerchantID:        reqRow.MerchantID,
			ActorID:           actor.UserID.String(),
			ActorRole:         mem.RoleName,
			EventType:         "request.reevaluated",
			FromState:         reqRow.Status,
			ToState:           string(StatePendingApproval),
			PolicyID:          &newPV.PolicyID,
			PolicyVersion:     &newPV.Version,
			Reason:            strings.TrimSpace(reason),
			CorrelationID:     actor.CorrelationID,
			Metadata: map[string]any{
				"old_policy_version": oldPV.Version,
				"new_policy_version": newPV.Version,
			},
		})
	})
	if err != nil {
		return ApprovalDetail{}, err
	}
	return s.GetApprovalRequest(ctx, actor, requestID)
}

// AdminOverride submits an explicitly authorized administrative override with audit event.
func (s *Service) AdminOverride(ctx context.Context, actor Actor, requestID uuid.UUID, reason string) (ApprovalDetail, error) {
	if actor.IsServiceAccount || actor.UserID == uuid.Nil {
		return ApprovalDetail{}, ErrServiceAccountDenied
	}
	if strings.TrimSpace(reason) == "" {
		var v apperr.ValidationError
		v.Add("reason", "explicit audit reason is required for administrative override")
		return ApprovalDetail{}, v.Err()
	}

	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		reqRow, err := q.LockApprovalRequestByID(ctx, requestID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrRequestNotFound
			}
			return err
		}
		mem, err := s.requireTenantPermissionTx(ctx, q, reqRow.MerchantID, actor, PermAdminOverride)
		if err != nil {
			return err
		}
		if reqRow.InitiatedBy == actor.UserID {
			metricUnauthorizedAttempts.WithLabelValues("maker_override").Inc()
			return ErrMakerCannotApprove
		}
		if reqRow.Status != string(StatePendingApproval) &&
			reqRow.Status != string(StateInReview) &&
			reqRow.Status != string(StateExecutionRequiresReview) {
			return fmt.Errorf("%w: cannot override request in state %s", ErrInvalidTransition, reqRow.Status)
		}

		now := s.nowUTC()
		fromState := reqRow.Status
		approvedRow, err := q.UpdateApprovalRequestState(ctx, walletdb.UpdateApprovalRequestStateParams{
			Status:            string(StateApproved),
			CurrentStageOrder: reqRow.TotalStages,
			PolicyID:          reqRow.PolicyID,
			PolicyVersion:     reqRow.PolicyVersion,
			PolicyVersionID:   reqRow.PolicyVersionID,
			StageMode:         reqRow.StageMode,
			TotalStages:       reqRow.TotalStages,
			ApprovedAt:        pgTime(now),
			ID:                reqRow.ID,
			ExpectedVersion:   reqRow.Version,
		})
		if err != nil {
			return err
		}

		if err := s.recordAuditTx(ctx, tx, q, auditParams{
			ApprovalRequestID: &reqRow.ID,
			MerchantID:        reqRow.MerchantID,
			ActorID:           actor.UserID.String(),
			ActorRole:         mem.RoleName,
			ActorPermissions:  mem.Permissions,
			EventType:         "request.admin_override",
			FromState:         fromState,
			ToState:           string(StateApproved),
			Decision:          "OVERRIDE",
			PolicyID:          &reqRow.PolicyID,
			PolicyVersion:     &reqRow.PolicyVersion,
			RequestDigest:     reqRow.RequestDigest,
			Reason:            strings.TrimSpace(reason),
			CorrelationID:     actor.CorrelationID,
		}); err != nil {
			return err
		}
		if err := enqueueOutboxTx(ctx, q, walletevents.ApprovalOverridden, approvedRow, &actor.UserID, nil, reqRow.CurrentStageOrder, "", reason, "", actor.CorrelationID); err != nil {
			return err
		}
		return s.queueExecutionInstructionTx(ctx, tx, q, approvedRow, now, actor.UserID.String(), actor.CorrelationID)
	})
	if err != nil {
		return ApprovalDetail{}, err
	}
	return s.GetApprovalRequest(ctx, actor, requestID)
}

// GetApprovalRequest returns full request detail, snapshot, stages, decisions, execution, and audit log.
func (s *Service) GetApprovalRequest(ctx context.Context, actor Actor, requestID uuid.UUID) (ApprovalDetail, error) {
	var out ApprovalDetail
	err := s.store.InTx(ctx, func(q *walletdb.Queries) error {
		reqRow, err := q.GetApprovalRequestByID(ctx, requestID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrRequestNotFound
			}
			return err
		}
		if err := s.requireTenantReadTx(ctx, q, reqRow.MerchantID, actor); err != nil {
			return err
		}
		out.Request = toRequest(reqRow)

		if snapRow, err := q.GetApprovalRequestSnapshot(ctx, requestID); err == nil {
			sn := toSnapshot(snapRow)
			out.Snapshot = &sn
		}
		stRows, err := q.ListApprovalStages(ctx, requestID)
		if err != nil {
			return err
		}
		out.Stages = make([]ApprovalStage, len(stRows))
		for i, r := range stRows {
			out.Stages[i] = toStage(r)
		}
		decRows, err := q.ListApprovalDecisions(ctx, requestID)
		if err != nil {
			return err
		}
		out.Decisions = make([]ApprovalDecision, len(decRows))
		for i, r := range decRows {
			out.Decisions[i] = toDecision(r)
		}
		if execRow, err := q.GetApprovalExecutionByRequestID(ctx, requestID); err == nil {
			ex := toExecution(execRow)
			out.Execution = &ex
		}
		audRows, err := q.ListApprovalAuditEvents(ctx, walletdb.ListApprovalAuditEventsParams{
			HasRequest:        true,
			ApprovalRequestID: requestID,
			HasMerchant:       false,
			MerchantID:        uuid.Nil,
			PageSize:          200,
		})
		if err != nil {
			return err
		}
		out.Audit = make([]ApprovalAuditEvent, len(audRows))
		for i, r := range audRows {
			out.Audit[i] = toAuditEvent(r)
		}
		return nil
	})
	return out, err
}

// ListApprovalRequests lists approval requests filtered by merchant, status, op, or initiator.
func (s *Service) ListApprovalRequests(ctx context.Context, actor Actor, f ListRequestsFilter) (RequestPage, error) {
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	hasCursor, curTime, curID, err := decodeCursor(f.Cursor)
	if err != nil {
		var v apperr.ValidationError
		v.Add("cursor", "invalid pagination cursor")
		return RequestPage{}, v.Err()
	}

	var out RequestPage
	err = s.store.InTx(ctx, func(q *walletdb.Queries) error {
		hasMerchant := f.MerchantID != nil && *f.MerchantID != uuid.Nil
		mID := uuid.Nil
		if hasMerchant {
			mID = *f.MerchantID
			if err := s.requireTenantReadTx(ctx, q, mID, actor); err != nil {
				return err
			}
		} else if !actor.IsPlatformAdmin && !actor.IsOpsReviewer {
			return ErrPermissionDenied
		}
		hasInit := f.InitiatedBy != nil && *f.InitiatedBy != uuid.Nil
		initID := uuid.Nil
		if hasInit {
			initID = *f.InitiatedBy
		}
		rows, err := q.ListApprovalRequests(ctx, walletdb.ListApprovalRequestsParams{
			HasMerchant:     hasMerchant,
			MerchantID:      mID,
			Status:          strings.ToUpper(strings.TrimSpace(f.Status)),
			OperationType:   strings.ToLower(strings.TrimSpace(f.OperationType)),
			HasInitiator:    hasInit,
			InitiatedBy:     initID,
			HasCursor:       hasCursor,
			CursorCreatedAt: curTime,
			CursorID:        curID,
			PageSize:        limit + 1,
		})
		if err != nil {
			return err
		}
		if int32(len(rows)) > limit {
			last := rows[limit-1]
			out.NextCursor = encodeCursor(last.CreatedAt, last.ID)
			rows = rows[:limit]
		}
		out.Items = make([]ApprovalRequest, len(rows))
		for i, r := range rows {
			out.Items[i] = toRequest(r)
		}
		return nil
	})
	return out, err
}

// ListPendingApprovalsForUser lists active tasks awaiting actor's decision across active memberships.
func (s *Service) ListPendingApprovalsForUser(ctx context.Context, actor Actor, limit int32) ([]ApprovalRequest, error) {
	if actor.IsServiceAccount || actor.UserID == uuid.Nil {
		return nil, ErrPermissionDenied
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var out []ApprovalRequest
	err := s.store.InTx(ctx, func(q *walletdb.Queries) error {
		rows, err := q.ListPendingApprovalsForMember(ctx, walletdb.ListPendingApprovalsForMemberParams{
			UserID:   actor.UserID,
			PageSize: limit,
		})
		if err != nil {
			return err
		}
		out = make([]ApprovalRequest, 0, len(rows))
		for _, r := range rows {
			if r.InitiatedBy == actor.UserID {
				continue
			}
			out = append(out, toRequest(r))
		}
		return nil
	})
	return out, err
}

// ListEligibleApprovers returns live active user IDs eligible to approve the current active stage(s).
func (s *Service) ListEligibleApprovers(ctx context.Context, actor Actor, requestID uuid.UUID) ([]uuid.UUID, error) {
	var out []uuid.UUID
	err := s.store.InTx(ctx, func(q *walletdb.Queries) error {
		reqRow, err := q.GetApprovalRequestByID(ctx, requestID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrRequestNotFound
			}
			return err
		}
		if err := s.requireTenantReadTx(ctx, q, reqRow.MerchantID, actor); err != nil {
			return err
		}
		pv, err := q.GetApprovalPolicyVersionByID(ctx, reqRow.PolicyVersionID)
		if err != nil {
			return err
		}
		snap, err := q.GetApprovalRequestSnapshot(ctx, reqRow.ID)
		if err != nil {
			return err
		}
		stages, err := q.ListApprovalStages(ctx, reqRow.ID)
		if err != nil {
			return err
		}
		for _, st := range stages {
			if st.Status != string(StageActive) {
				continue
			}
			ids, err := resolveEligibleAssigneesTx(ctx, q, reqRow, pv, snap, st)
			if err != nil {
				return err
			}
			for _, id := range ids {
				if !slices.Contains(out, id) {
					out = append(out, id)
				}
			}
		}
		return nil
	})
	return out, err
}

// GetSummaryMetrics returns approval backlog & execution metrics for ops dashboards.
func (s *Service) GetSummaryMetrics(ctx context.Context, actor Actor, merchantID *uuid.UUID) (walletdb.GetApprovalSummaryMetricsRow, error) {
	hasM := merchantID != nil && *merchantID != uuid.Nil
	mID := uuid.Nil
	if hasM {
		mID = *merchantID
	} else if !actor.IsPlatformAdmin && !actor.IsOpsReviewer {
		return walletdb.GetApprovalSummaryMetricsRow{}, ErrPermissionDenied
	}
	var res walletdb.GetApprovalSummaryMetricsRow
	err := s.store.InTx(ctx, func(q *walletdb.Queries) error {
		if hasM {
			if err := s.requireTenantReadTx(ctx, q, mID, actor); err != nil {
				return err
			}
		}
		var err error
		res, err = q.GetApprovalSummaryMetrics(ctx, walletdb.GetApprovalSummaryMetricsParams{
			HasMerchant: hasM,
			MerchantID:  mID,
		})
		return err
	})
	return res, err
}

// ListAuditEvents returns immutable approval audit records scoped by merchant or request.
func (s *Service) ListAuditEvents(ctx context.Context, actor Actor, merchantID *uuid.UUID, requestID *uuid.UUID, limit int32) ([]ApprovalAuditEvent, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var out []ApprovalAuditEvent
	err := s.store.InTx(ctx, func(q *walletdb.Queries) error {
		hasReq := requestID != nil && *requestID != uuid.Nil
		reqID := uuid.Nil
		if hasReq {
			reqID = *requestID
		}
		hasM := merchantID != nil && *merchantID != uuid.Nil
		mID := uuid.Nil
		if hasM {
			mID = *merchantID
			if !actor.IsPlatformAdmin && !actor.IsOpsReviewer {
				if _, err := requireActiveMembershipTx(ctx, q, mID, actor.UserID, PermAuditRead); err != nil {
					return err
				}
			}
		} else if !actor.IsPlatformAdmin && !actor.IsOpsReviewer {
			return ErrPermissionDenied
		}
		rows, err := q.ListApprovalAuditEvents(ctx, walletdb.ListApprovalAuditEventsParams{
			HasRequest:        hasReq,
			ApprovalRequestID: reqID,
			HasMerchant:       hasM,
			MerchantID:        mID,
			PageSize:          limit,
		})
		if err != nil {
			return err
		}
		out = make([]ApprovalAuditEvent, len(rows))
		for i, r := range rows {
			out[i] = toAuditEvent(r)
		}
		return nil
	})
	return out, err
}

// ---- Durable Worker Loops: Lease Recovery, Expiry Warnings, Expiry, Escalation, and Execution Dispatch ----

// RunWorkerTick performs one complete durable sweep: lease recovery, expiry notices,
// request expiration, escalation, and fenced execution dispatch without holding open DB transactions.
func (s *Service) RunWorkerTick(ctx context.Context, workerID string) (WorkerTickSummary, error) {
	if strings.TrimSpace(workerID) == "" {
		workerID = "approval-worker"
	}
	var sum WorkerTickSummary
	now := s.nowUTC()

	// 1. Recover crashed workers' expired leases cleanly.
	if err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		recovered, err := q.RecoverExpiredApprovalLeases(ctx, now)
		if err != nil {
			return err
		}
		sum.LeasesRecovered = len(recovered)
		for _, rec := range recovered {
			metricLeaseRecoveries.Inc()
			_ = s.recordAuditTx(ctx, tx, q, auditParams{
				ApprovalRequestID: &rec.ApprovalRequestID,
				MerchantID:        rec.MerchantID,
				ActorID:           workerID,
				EventType:         "execution.lease_recovered",
				FromState:         string(ExecExecuting),
				ToState:           string(ExecQueued),
				Reason:            "worker lease expired before completion; requeued",
			})
		}
		return nil
	}); err != nil {
		return sum, err
	}

	// 2. Expiring soon warnings (per policy ExpiringNoticeSeconds).
	if err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		candidates, err := q.ListRequestsDueForExpiringNotice(ctx, walletdb.ListRequestsDueForExpiringNoticeParams{
			Now:          now,
			NoticeCutoff: now.Add(24 * time.Hour),
			BatchSize:    50,
		})
		if err != nil {
			return err
		}
		for _, r := range candidates {
			pv, err := q.GetApprovalPolicyVersionByID(ctx, r.PolicyVersionID)
			if err != nil || pv.ExpiringNoticeSeconds <= 0 {
				continue
			}
			threshold := now.Add(time.Duration(pv.ExpiringNoticeSeconds) * time.Second)
			if r.ExpiresAt.After(threshold) {
				continue
			}
			if _, err := q.MarkApprovalExpiringNotified(ctx, walletdb.MarkApprovalExpiringNotifiedParams{
				ID:  r.ID,
				Now: pgTime(now),
			}); err != nil {
				return err
			}
			_ = enqueueOutboxTx(ctx, q, walletevents.ApprovalExpiringSoon, r, nil, nil, r.CurrentStageOrder, "", "approval request expiring soon", "", "")
			sum.ExpiringNotices++
		}
		return nil
	}); err != nil {
		return sum, err
	}

	// 3. Expire overdue unexecuted approval requests.
	if err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		due, err := q.ClaimDueExpiredApprovalRequests(ctx, walletdb.ClaimDueExpiredApprovalRequestsParams{
			Now:       now,
			BatchSize: 50,
		})
		if err != nil {
			return err
		}
		for _, r := range due {
			stages, _ := q.ListApprovalStages(ctx, r.ID)
			for _, st := range stages {
				if st.Status == string(StageActive) || st.Status == string(StagePending) {
					_, _ = q.UpdateApprovalStageProgress(ctx, walletdb.UpdateApprovalStageProgressParams{
						ApprovedCount: st.ApprovedCount,
						Status:        string(StageExpired),
						Escalated:     st.Escalated,
						CompletedAt:   pgTime(now),
						ID:            st.ID,
					})
				}
			}
			updated, err := q.UpdateApprovalRequestState(ctx, walletdb.UpdateApprovalRequestStateParams{
				Status:            string(StateExpired),
				CurrentStageOrder: r.CurrentStageOrder,
				PolicyID:          r.PolicyID,
				PolicyVersion:     r.PolicyVersion,
				PolicyVersionID:   r.PolicyVersionID,
				StageMode:         r.StageMode,
				TotalStages:       r.TotalStages,
				ExpiredAt:         pgTime(now),
				ID:                r.ID,
				ExpectedVersion:   r.Version,
			})
			if err != nil {
				return err
			}
			metricExpiredTotal.WithLabelValues(r.OperationType).Inc()
			_ = s.recordAuditTx(ctx, tx, q, auditParams{
				ApprovalRequestID: &r.ID,
				MerchantID:        r.MerchantID,
				ActorID:           workerID,
				EventType:         "request.expired",
				FromState:         r.Status,
				ToState:           string(StateExpired),
				RequestDigest:     r.RequestDigest,
				Reason:            "approval ttl elapsed",
			})
			_ = enqueueOutboxTx(ctx, q, walletevents.ApprovalExpired, updated, nil, nil, r.CurrentStageOrder, "", "approval ttl elapsed", "", "")
			sum.ExpiredCount++
		}
		return nil
	}); err != nil {
		return sum, err
	}

	// 4. Escalate overdue pending requests according to policy.
	if err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		due, err := q.ClaimDueEscalationRequests(ctx, walletdb.ClaimDueEscalationRequestsParams{
			Now:       now,
			BatchSize: 50,
		})
		if err != nil {
			return err
		}
		for _, r := range due {
			pv, err := q.GetApprovalPolicyVersionByID(ctx, r.PolicyVersionID)
			if err != nil || pv.EscalationRole == "" {
				continue
			}
			updated, err := q.MarkApprovalEscalated(ctx, walletdb.MarkApprovalEscalatedParams{
				Now:             pgTime(now),
				EscalatedToRole: pv.EscalationRole,
				ID:              r.ID,
			})
			if err != nil {
				return err
			}
			stages, _ := q.ListApprovalStages(ctx, r.ID)
			for _, st := range stages {
				if st.Status == string(StageActive) {
					_, _ = q.UpdateApprovalStageProgress(ctx, walletdb.UpdateApprovalStageProgressParams{
						ApprovedCount: st.ApprovedCount,
						Status:        st.Status,
						Escalated:     true,
						ID:            st.ID,
					})
				}
			}
			metricEscalatedTotal.WithLabelValues(r.OperationType).Inc()
			_ = s.recordAuditTx(ctx, tx, q, auditParams{
				ApprovalRequestID: &r.ID,
				MerchantID:        r.MerchantID,
				ActorID:           workerID,
				EventType:         "request.escalated_auto",
				FromState:         r.Status,
				ToState:           r.Status,
				Reason:            "escalation deadline reached; routed to " + pv.EscalationRole,
			})
			_ = enqueueOutboxTx(ctx, q, walletevents.ApprovalEscalated, updated, nil, nil, r.CurrentStageOrder, pv.EscalationRole, "auto escalation", "", "")
			sum.EscalatedCount++
		}
		return nil
	}); err != nil {
		return sum, err
	}

	// 5. Claim due execution instructions and execute each outside any DB transaction.
	var claimed []walletdb.ApprovalExecutionRecord
	if err := s.store.RunTx(ctx, func(_ pgx.Tx, q *walletdb.Queries) error {
		rows, err := q.ClaimDueApprovalExecutions(ctx, walletdb.ClaimDueApprovalExecutionsParams{
			Now:            now,
			BatchSize:      20,
			LeaseOwner:     workerID,
			LeaseExpiresAt: pgTime(now.Add(s.leaseDuration)),
		})
		if err != nil {
			return err
		}
		claimed = rows
		return nil
	}); err != nil {
		return sum, err
	}

	for _, rec := range claimed {
		if err := s.executeClaimedRecord(ctx, workerID, rec); err != nil {
			s.logger.Warn("approval execution failed", "request_id", rec.ApprovalRequestID, "err", err)
		}
		sum.DispatchedCount++
	}

	s.refreshOperationalGauges(ctx)
	return sum, nil
}

// ExecuteRequestNow deterministically claims and dispatches an approved request's execution instruction.
func (s *Service) ExecuteRequestNow(ctx context.Context, actor Actor, requestID uuid.UUID) (ExecutionRecord, error) {
	now := s.nowUTC()
	var claimed walletdb.ApprovalExecutionRecord
	err := s.store.RunTx(ctx, func(_ pgx.Tx, q *walletdb.Queries) error {
		reqRow, err := q.GetApprovalRequestByID(ctx, requestID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrRequestNotFound
			}
			return err
		}
		if err := s.requireTenantReadTx(ctx, q, reqRow.MerchantID, actor); err != nil {
			return err
		}
		row, err := q.ClaimApprovalExecutionByRequestID(ctx, walletdb.ClaimApprovalExecutionByRequestIDParams{
			LeaseOwner:        nonEmpty(actor.UserID.String(), "manual-dispatch"),
			LeaseExpiresAt:    pgTime(now.Add(s.leaseDuration)),
			ApprovalRequestID: requestID,
			Now:               now,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrExecutionNotFound
			}
			return err
		}
		claimed = row
		return nil
	})
	if err != nil {
		return ExecutionRecord{}, err
	}
	if err := s.executeClaimedRecord(ctx, nonEmpty(actor.UserID.String(), "manual-dispatch"), claimed); err != nil {
		return ExecutionRecord{}, err
	}
	var final ExecutionRecord
	if err := s.store.InTx(ctx, func(q *walletdb.Queries) error {
		r, err := q.GetApprovalExecutionByID(ctx, claimed.ID)
		if err != nil {
			return err
		}
		final = toExecution(r)
		return nil
	}); err != nil {
		return ExecutionRecord{}, err
	}
	return final, nil
}

func (s *Service) executeClaimedRecord(ctx context.Context, workerID string, rec walletdb.ApprovalExecutionRecord) error {
	var (
		reqRow    walletdb.ApprovalRequest
		snapRow   walletdb.ApprovalRequestSnapshot
		approvers []uuid.UUID
		ctrlErr   error
	)
	if err := s.store.InTx(ctx, func(q *walletdb.Queries) error {
		var err error
		reqRow, err = q.GetApprovalRequestByID(ctx, rec.ApprovalRequestID)
		if err != nil {
			return err
		}
		snapRow, err = q.GetApprovalRequestSnapshot(ctx, rec.ApprovalRequestID)
		if err != nil {
			return err
		}
		decs, err := q.ListApprovalDecisions(ctx, rec.ApprovalRequestID)
		if err != nil {
			return err
		}
		for _, d := range decs {
			if d.Decision == "APPROVE" {
				approvers = append(approvers, d.ApproverID)
			}
		}
		ctrlErr = ensureMerchantActiveTx(ctx, q, reqRow.MerchantID)
		return nil
	}); err != nil {
		return err
	}

	// Refuse execution if merchant became suspended before execution.
	if ctrlErr != nil {
		return s.finalizeExecutionOutcome(ctx, workerID, rec, reqRow, ExecutionResult{
			RequiresReview: true,
			FailureCode:    "merchant_suspended",
			FailureReason:  ctrlErr.Error(),
		}, nil)
	}

	// Refuse execution if underlying approval was already rejected, cancelled, or expired.
	if reqRow.Status == string(StateRejected) || reqRow.Status == string(StateCancelled) || reqRow.Status == string(StateExpired) ||
		(reqRow.Status == string(StateApproved) && !s.nowUTC().Before(reqRow.ExpiresAt)) {
		return s.finalizeExecutionOutcome(ctx, workerID, rec, reqRow, ExecutionResult{
			TerminalFailure: true,
			FailureCode:     "approval_not_executable",
			FailureReason:   fmt.Sprintf("approval request is not executable (status=%s)", reqRow.Status),
		}, nil)
	}

	snap := toSnapshot(snapRow)

	// Recompute & verify cryptographic snapshot digest + HMAC AND header consistency prior to execution.
	if reqRow.MerchantID != snapRow.MerchantID || reqRow.OperationType != snapRow.OperationType ||
		reqRow.TargetType != snapRow.TargetType || reqRow.TargetID != snapRow.TargetID ||
		reqRow.AmountMinor != snapRow.AmountMinor || reqRow.Currency != snapRow.Currency ||
		reqRow.InitiatedBy != snapRow.InitiatedBy {
		metricIntegrityFailures.WithLabelValues(rec.OperationType).Inc()
		return s.finalizeExecutionOutcome(ctx, workerID, rec, reqRow, ExecutionResult{
			RequiresReview: true,
			FailureCode:    "integrity_validation_failed",
			FailureReason:  "request header diverged from immutable snapshot",
		}, nil)
	}
	if err := VerifySnapshotIntegrity(SnapshotPayload{
		MerchantID:      snapRow.MerchantID,
		InitiatedBy:     snapRow.InitiatedBy,
		OperationType:   snapRow.OperationType,
		TargetType:      snapRow.TargetType,
		TargetID:        snapRow.TargetID,
		AmountMinor:     snapRow.AmountMinor,
		Currency:        snapRow.Currency,
		RecipientRef:    snapRow.RecipientRef,
		RecipientUserID: snapRow.RecipientUserID,
		PolicyID:        snapRow.PolicyID,
		PolicyVersion:   snapRow.PolicyVersion,
		CanonicalParams: snapRow.CanonicalParams,
	}, rec.RequestDigest, snapRow.DigestHmac, s.hmacKey); err != nil {
		metricIntegrityFailures.WithLabelValues(rec.OperationType).Inc()
		return s.finalizeExecutionOutcome(ctx, workerID, rec, reqRow, ExecutionResult{
			RequiresReview: true,
			FailureCode:    "integrity_validation_failed",
			FailureReason:  err.Error(),
		}, nil)
	}

	// Run optional live database verifier to catch mid-flight target mutations (e.g. amount/beneficiary tampering).
	op := OperationType(rec.OperationType)
	if verifier, ok := s.verifierFor(op); ok {
		if verr := verifier(ctx, snap); verr != nil {
			metricIntegrityFailures.WithLabelValues(rec.OperationType).Inc()
			return s.finalizeExecutionOutcome(ctx, workerID, rec, reqRow, ExecutionResult{
				RequiresReview: true,
				FailureCode:    "integrity_validation_failed",
				FailureReason:  verr.Error(),
			}, nil)
		}
	}

	adapter, ok := s.adapterFor(op)
	if !ok {
		return s.finalizeExecutionOutcome(ctx, workerID, rec, reqRow, ExecutionResult{
			RequiresReview: true,
			FailureCode:    "missing_execution_adapter",
			FailureReason:  "no execution adapter registered for operation " + rec.OperationType,
		}, nil)
	}

	// Record execution_started event before invoking external/service callback without holding a DB tx!
	_ = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		cur, err := q.LockApprovalRequestByID(ctx, reqRow.ID)
		if err != nil {
			return err
		}
		if cur.Status == string(StateExecutionQueued) || cur.Status == string(StateExecuting) || cur.Status == string(StateExecutionRequiresReview) {
			updated, _ := q.UpdateApprovalRequestState(ctx, walletdb.UpdateApprovalRequestStateParams{
				Status:            string(StateExecuting),
				CurrentStageOrder: cur.CurrentStageOrder,
				PolicyID:          cur.PolicyID,
				PolicyVersion:     cur.PolicyVersion,
				PolicyVersionID:   cur.PolicyVersionID,
				StageMode:         cur.StageMode,
				TotalStages:       cur.TotalStages,
				ID:                cur.ID,
				ExpectedVersion:   cur.Version,
			})
			_ = enqueueOutboxTx(ctx, q, walletevents.ApprovalExecutionStarted, updated, nil, nil, cur.CurrentStageOrder, "", "", rec.ID.String(), "")
		}
		return nil
	})

	// Execute against originating service using BypassApprovalContext outside DB tx!
	execRes, execErr := adapter(BypassApprovalContext(ctx), ExecutionRequest{
		ApprovalRequestID: reqRow.ID,
		MerchantID:        reqRow.MerchantID,
		OperationType:     op,
		TargetType:        reqRow.TargetType,
		TargetID:          reqRow.TargetID,
		AmountMinor:       reqRow.AmountMinor,
		Currency:          reqRow.Currency,
		InitiatedBy:       reqRow.InitiatedBy,
		ApprovedBy:        approvers,
		CanonicalParams:   snap.CanonicalParams,
		RequestDigest:     rec.RequestDigest,
		IdempotencyKey:    rec.IdempotencyKey,
	})
	return s.finalizeExecutionOutcome(ctx, workerID, rec, reqRow, execRes, execErr)
}

func (s *Service) finalizeExecutionOutcome(
	ctx context.Context,
	workerID string,
	rec walletdb.ApprovalExecutionRecord,
	reqRow walletdb.ApprovalRequest,
	execRes ExecutionResult,
	execErr error,
) error {
	now := s.nowUTC()
	nextAttempt := rec.AttemptCount + 1
	metaBytes := []byte(`{}`)
	if len(execRes.Metadata) > 0 {
		metaBytes = execRes.Metadata
	}

	var (
		execStatus string
		reqStatus  string
		failCode   string
		failReason string
		nextAt     = now
		compAt     pgtype.Timestamptz
		execAt     pgtype.Timestamptz
	)

	switch {
	case execErr == nil && !execRes.TerminalFailure && !execRes.RequiresReview && execRes.FailureCode == "":
		execStatus = string(ExecSucceeded)
		reqStatus = string(StateExecutionSucceeded)
		compAt = pgTime(now)
		execAt = pgTime(now)
		metricExecutionsTotal.WithLabelValues(rec.OperationType, "succeeded").Inc()
		if reqRow.ApprovedAt.Valid {
			metricExecutionQueueLatency.WithLabelValues(rec.OperationType).Observe(now.Sub(reqRow.ApprovedAt.Time).Seconds())
		}
	case execRes.RequiresReview:
		execStatus = string(ExecRequiresReview)
		reqStatus = string(StateExecutionRequiresReview)
		failCode = nonEmpty(execRes.FailureCode, "requires_review")
		failReason = execRes.FailureReason
		metricExecutionsTotal.WithLabelValues(rec.OperationType, "requires_review").Inc()
	case execRes.TerminalFailure || nextAttempt >= rec.MaxAttempts:
		execStatus = string(ExecFailed)
		reqStatus = string(StateExecutionFailed)
		compAt = pgTime(now)
		failCode = nonEmpty(execRes.FailureCode, "execution_failed")
		failReason = nonEmpty(execRes.FailureReason, errString(execErr))
		metricExecutionsTotal.WithLabelValues(rec.OperationType, "failed").Inc()
	default:
		// Retryable transient failure.
		execStatus = string(ExecFailed)
		reqStatus = string(StateExecutionQueued)
		idx := int(nextAttempt - 1)
		if idx >= len(s.retrySchedule) {
			idx = len(s.retrySchedule) - 1
		}
		nextAt = now.Add(s.retrySchedule[idx])
		failCode = nonEmpty(execRes.FailureCode, "transient_error")
		failReason = nonEmpty(execRes.FailureReason, errString(execErr))
		metricExecutionsTotal.WithLabelValues(rec.OperationType, "retry_scheduled").Inc()
	}

	return s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		// Fencing-token check guarantees an expired lease holder cannot overwrite a newer worker's state!
		if _, err := q.UpdateApprovalExecutionWithFence(ctx, walletdb.UpdateApprovalExecutionWithFenceParams{
			Status:              execStatus,
			AttemptCount:        nextAttempt,
			NextAttemptAt:       nextAt,
			ResultRef:           execRes.ResultRef,
			ExecutionLedgerTxID: execRes.LedgerTxID,
			ResultMetadata:      metaBytes,
			FailureCode:         failCode,
			FailureReason:       failReason,
			CompletedAt:         compAt,
			ID:                  rec.ID,
			FencingToken:        rec.FencingToken,
		}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				metricDuplicatesPrevented.WithLabelValues("fencing_token").Inc()
				return nil
			}
			return err
		}

		cur, err := q.LockApprovalRequestByID(ctx, reqRow.ID)
		if err != nil {
			return err
		}
		updated, err := q.UpdateApprovalRequestState(ctx, walletdb.UpdateApprovalRequestStateParams{
			Status:            reqStatus,
			CurrentStageOrder: cur.CurrentStageOrder,
			PolicyID:          cur.PolicyID,
			PolicyVersion:     cur.PolicyVersion,
			PolicyVersionID:   cur.PolicyVersionID,
			StageMode:         cur.StageMode,
			TotalStages:       cur.TotalStages,
			ExecutedAt:        execAt,
			ID:                cur.ID,
			ExpectedVersion:   cur.Version,
		})
		if err != nil {
			return err
		}

		eventType := "execution.succeeded"
		outboxType := walletevents.ApprovalExecutionSucceeded
		if execStatus != string(ExecSucceeded) {
			eventType = "execution.failed"
			if failCode == "integrity_validation_failed" {
				eventType = "integrity.validation_failed"
			}
			outboxType = walletevents.ApprovalExecutionFailed
		}
		if err := s.recordAuditTx(ctx, tx, q, auditParams{
			ApprovalRequestID: &reqRow.ID,
			MerchantID:        reqRow.MerchantID,
			ActorID:           workerID,
			EventType:         eventType,
			FromState:         cur.Status,
			ToState:           reqStatus,
			RequestDigest:     rec.RequestDigest,
			ExecutionRef:      nonEmpty(execRes.ResultRef, rec.ID.String()),
			Reason:            failReason,
		}); err != nil {
			return err
		}
		return enqueueOutboxTx(ctx, q, outboxType, updated, nil, nil, cur.CurrentStageOrder, "", failReason, execRes.ResultRef, "")
	})
}

func marshalCanonicalParams(raw any) (json.RawMessage, error) {
	if raw == nil {
		return json.RawMessage(`{}`), nil
	}
	if rm, ok := raw.(json.RawMessage); ok {
		if len(rm) == 0 {
			return json.RawMessage(`{}`), nil
		}
		return rm, nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
