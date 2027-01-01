package approval

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fiston-user/payments/internal/platform/audit"
	"github.com/fiston-user/payments/internal/platform/authn"
	"github.com/fiston-user/payments/internal/platform/idempotency"
	"github.com/fiston-user/payments/internal/wallet"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// Config configures the Milestone 7 Enterprise Approval Workflow Service.
type Config struct {
	WalletStore   *wallet.Store
	Keys          *idempotency.Store
	HMACKey       []byte
	Now           func() time.Time
	LeaseDuration time.Duration
	RetrySchedule []time.Duration
	Logger        *slog.Logger
}

// Actor identifies the authenticated caller evaluated strictly server-side.
type Actor struct {
	UserID           uuid.UUID
	IsPlatformAdmin  bool
	IsOpsReviewer    bool
	IsServiceAccount bool
	CorrelationID    string
}

// ActorFromUser builds an Actor from an authenticated authn.User.
func ActorFromUser(u authn.User, corrID string) Actor {
	isAdmin := slices.Contains(u.Roles, "admin")
	isReviewer := slices.Contains(u.Roles, "reviewer")
	isSvc := u.ID == uuid.Nil ||
		slices.Contains(u.Roles, "service_account") ||
		slices.Contains(u.Roles, "service") ||
		slices.Contains(u.Roles, "machine")
	return Actor{
		UserID:           u.ID,
		IsPlatformAdmin:  isAdmin && !isSvc,
		IsOpsReviewer:    isReviewer && !isSvc,
		IsServiceAccount: isSvc,
		CorrelationID:    strings.TrimSpace(corrID),
	}
}

// ExecutionRequest is dispatched to the originating service once all approval
// stages are complete and cryptographic integrity has passed.
type ExecutionRequest struct {
	ApprovalRequestID uuid.UUID       `json:"approval_request_id"`
	MerchantID        uuid.UUID       `json:"merchant_id"`
	OperationType     OperationType   `json:"operation_type"`
	TargetType        string          `json:"target_type"`
	TargetID          uuid.UUID       `json:"target_id"`
	AmountMinor       int64           `json:"amount_minor"`
	Currency          string          `json:"currency"`
	InitiatedBy       uuid.UUID       `json:"initiated_by"`
	ApprovedBy        []uuid.UUID     `json:"approved_by"`
	CanonicalParams   json.RawMessage `json:"canonical_params"`
	RequestDigest     string          `json:"request_digest"`
	IdempotencyKey    string          `json:"idempotency_key"`
}

// ExecutionResult captures the outcome reported by the originating financial service.
type ExecutionResult struct {
	ResultRef       string          `json:"result_ref,omitempty"`
	LedgerTxID      *uuid.UUID      `json:"ledger_tx_id,omitempty"`
	Metadata        json.RawMessage `json:"metadata,omitempty"`
	TerminalFailure bool            `json:"terminal_failure,omitempty"`
	RequiresReview  bool            `json:"requires_review,omitempty"`
	FailureCode     string          `json:"failure_code,omitempty"`
	FailureReason   string          `json:"failure_reason,omitempty"`
}

// ExecutionAdapter executes an already-approved financial operation inside its
// originating service after revalidating live balances, status, and eligibility.
type ExecutionAdapter func(ctx context.Context, req ExecutionRequest) (ExecutionResult, error)

// TargetVerifier validates before execution that live mutable target state
// (e.g. amount, recipient, destination) has not diverged from snap.
type TargetVerifier func(ctx context.Context, snap ApprovalSnapshot) error

// Service manages versioned policies, maker-checker approval lifecycles,
// live merchant RBAC, snapshot verification, and durable execution dispatch.
type Service struct {
	store         *wallet.Store
	keys          *idempotency.Store
	hmacKey       []byte
	leaseDuration time.Duration
	retrySchedule []time.Duration
	logger        *slog.Logger

	mu        sync.RWMutex
	adapters  map[OperationType]ExecutionAdapter
	verifiers map[OperationType]TargetVerifier

	clockMu sync.RWMutex
	nowFn   func() time.Time
}

// NewService constructs an approval Service.
func NewService(cfg Config) *Service {
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	lease := cfg.LeaseDuration
	if lease <= 0 {
		lease = 30 * time.Second
	}
	sched := cfg.RetrySchedule
	if len(sched) == 0 {
		sched = []time.Duration{5 * time.Second, 30 * time.Second, 2 * time.Minute, 10 * time.Minute}
	}
	log := cfg.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	key := append([]byte(nil), cfg.HMACKey...)
	if len(key) == 0 {
		log.Warn("approval hmac key not set; using ephemeral development key")
		sum := sha256.Sum256([]byte("paynest-dev-approval-snapshot-key"))
		key = sum[:]
	}

	s := &Service{
		store:         cfg.WalletStore,
		keys:          cfg.Keys,
		hmacKey:       key,
		leaseDuration: lease,
		retrySchedule: sched,
		logger:        log,
		adapters:      make(map[OperationType]ExecutionAdapter),
		verifiers:     make(map[OperationType]TargetVerifier),
		nowFn:         nowFn,
	}
	// Built-in execution handler for activating newly governed policy versions.
	s.RegisterAdapter(OpPolicyActivate, s.executePolicyActivation)
	return s
}

// RegisterAdapter registers the originating service callback for op.
func (s *Service) RegisterAdapter(op OperationType, fn ExecutionAdapter) {
	if fn == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.adapters[op] = fn
}

// RegisterVerifier registers an optional live integrity verifier for op.
func (s *Service) RegisterVerifier(op OperationType, fn TargetVerifier) {
	if fn == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.verifiers[op] = fn
}

func (s *Service) adapterFor(op OperationType) (ExecutionAdapter, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	fn, ok := s.adapters[op]
	return fn, ok
}

func (s *Service) verifierFor(op OperationType) (TargetVerifier, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	fn, ok := s.verifiers[op]
	return fn, ok
}

// SetClock overrides the service clock (used for deterministic expiry/escalation tests).
func (s *Service) SetClock(fn func() time.Time) {
	s.clockMu.Lock()
	defer s.clockMu.Unlock()
	if fn == nil {
		s.nowFn = func() time.Time { return time.Now().UTC() }
		return
	}
	s.nowFn = fn
}

func (s *Service) nowUTC() time.Time {
	s.clockMu.RLock()
	fn := s.nowFn
	s.clockMu.RUnlock()
	return fn().UTC()
}

type auditParams struct {
	ApprovalRequestID *uuid.UUID
	MerchantID        uuid.UUID
	ActorID           string
	ActorRole         string
	ActorPermissions  []string
	EventType         string
	FromState         string
	ToState           string
	Decision          string
	PolicyID          *uuid.UUID
	PolicyVersion     *int32
	RequestDigest     string
	ExecutionRef      string
	Reason            string
	CorrelationID     string
	Metadata          any
}

func (s *Service) recordAuditTx(ctx context.Context, tx pgx.Tx, q *walletdb.Queries, p auditParams) error {
	metaBytes := []byte(`{}`)
	if p.Metadata != nil {
		b, err := json.Marshal(p.Metadata)
		if err != nil {
			return err
		}
		if reRawPAN.Match(b) || reSensitiveKey.Match(b) {
			return ErrCredentialsRejected
		}
		metaBytes = b
	}
	perms := append([]string(nil), p.ActorPermissions...)
	if perms == nil {
		perms = []string{}
	}
	if _, err := q.InsertApprovalAuditEvent(ctx, walletdb.InsertApprovalAuditEventParams{
		ApprovalRequestID: p.ApprovalRequestID,
		MerchantID:        p.MerchantID,
		ActorID:           p.ActorID,
		ActorRole:         p.ActorRole,
		ActorPermissions:  perms,
		EventType:         p.EventType,
		FromState:         p.FromState,
		ToState:           p.ToState,
		Decision:          p.Decision,
		PolicyID:          p.PolicyID,
		PolicyVersion:     pgInt4Ptr(p.PolicyVersion),
		RequestDigest:     p.RequestDigest,
		ExecutionRef:      p.ExecutionRef,
		Reason:            p.Reason,
		CorrelationID:     p.CorrelationID,
		Metadata:          metaBytes,
	}); err != nil {
		return fmt.Errorf("insert approval audit event: %w", err)
	}
	target := p.MerchantID.String()
	if p.ApprovalRequestID != nil {
		target = p.ApprovalRequestID.String()
	}
	if tx != nil {
		if err := audit.Record(ctx, tx, audit.Event{
			Actor:  p.ActorID,
			Action: "approval." + p.EventType,
			Target: target,
			Details: map[string]any{
				"merchant_id": p.MerchantID,
				"from_state":  p.FromState,
				"to_state":    p.ToState,
				"decision":    p.Decision,
				"reason":      p.Reason,
			},
		}); err != nil {
			return err
		}
	}
	return nil
}

func enqueueOutboxTx(ctx context.Context, q *walletdb.Queries, eventType string, req walletdb.ApprovalRequest, actorID *uuid.UUID, assignees []uuid.UUID, stageOrder int32, stageName, reason, execRef, corrID string) error {
	return wallet.EnqueueOutbox(ctx, q, eventType, req.ID, walletevents.ApprovalEvent{
		ApprovalRequestID: req.ID,
		MerchantID:        req.MerchantID,
		InitiatedBy:       req.InitiatedBy,
		ActorID:           actorID,
		AssigneeIDs:       assignees,
		OperationType:     req.OperationType,
		TargetID:          req.TargetID,
		AmountMinor:       req.AmountMinor,
		Currency:          req.Currency,
		StageOrder:        stageOrder,
		StageName:         stageName,
		Status:            req.Status,
		Reason:            reason,
		ExecutionRef:      execRef,
		CorrelationID:     corrID,
	})
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func nonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func nonNilSlice(s []string) []string {
	if s == nil {
		return []string{}
	}
	return slices.Clone(s)
}

func encodeCursor(t time.Time, id uuid.UUID) string {
	return base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%d|%s", t.UTC().UnixNano(), id.String())))
}

func decodeCursor(cursor string) (bool, time.Time, uuid.UUID, error) {
	c := strings.TrimSpace(cursor)
	if c == "" {
		return false, time.Time{}, uuid.Nil, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return false, time.Time{}, uuid.Nil, err
	}
	parts := strings.SplitN(string(b), "|", 2)
	if len(parts) != 2 {
		return false, time.Time{}, uuid.Nil, errors.New("invalid cursor")
	}
	var ns int64
	if _, err := fmt.Sscan(parts[0], &ns); err != nil {
		return false, time.Time{}, uuid.Nil, err
	}
	id, err := uuid.Parse(parts[1])
	if err != nil {
		return false, time.Time{}, uuid.Nil, err
	}
	return true, time.Unix(0, ns).UTC(), id, nil
}

// helper ensuring pgtype imports don't drift
var _ = pgtype.Int4{}
