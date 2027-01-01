package escrow

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/fx"
	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

// Domain errors mapped consistently to Paynest HTTP status codes.
var (
	ErrEscrowNotFound      = fmt.Errorf("escrow arrangement %w", apperr.ErrNotFound)
	ErrBeneficiaryNotFound = fmt.Errorf("beneficiary %w", apperr.ErrNotFound)
	ErrSplitConfigNotFound = fmt.Errorf("split configuration %w", apperr.ErrNotFound)
	ErrReleaseNotFound     = fmt.Errorf("escrow release %w", apperr.ErrNotFound)
	ErrRefundNotFound      = fmt.Errorf("escrow refund %w", apperr.ErrNotFound)
	ErrPayoutNotFound      = fmt.Errorf("payout instruction %w", apperr.ErrNotFound)

	ErrInvalidTransition  = fmt.Errorf("%w: invalid escrow state transition", apperr.ErrConflict)
	ErrAlreadyFunded      = fmt.Errorf("%w: escrow arrangement already funded", apperr.ErrConflict)
	ErrDuplicatePayment   = fmt.Errorf("%w: active or settled payment already attached to escrow", apperr.ErrConflict)
	ErrStaleFence         = fmt.Errorf("%w: stale worker fencing token", apperr.ErrConflict)
	ErrForbiddenTenant    = fmt.Errorf("%w: tenant access denied", apperr.ErrForbidden)
	ErrUnauthorizedAction = fmt.Errorf("%w: caller is not authorized for this escrow operation", apperr.ErrForbidden)

	ErrEscrowDisputed        = apperr.NewRule("escrow_disputed", "escrow arrangement is restricted under active dispute")
	ErrEscrowNotFunded       = apperr.NewRule("escrow_not_funded", "escrow arrangement does not have confirmed funding")
	ErrEscrowExpired         = apperr.NewRule("escrow_expired", "escrow arrangement or authorization has expired")
	ErrInsufficientHeld      = apperr.NewRule("insufficient_held_funds", "requested amount exceeds remaining eligible held balance")
	ErrOverAllocation        = apperr.NewRule("over_allocation", "split allocations exceed distributable amount")
	ErrUnderAllocation       = apperr.NewRule("under_allocation", "split allocations do not cover distributable amount")
	ErrInvalidSplitConfig    = apperr.NewRule("invalid_split_config", "split configuration rules are invalid or ambiguous")
	ErrBeneficiaryIneligible = apperr.NewRule("beneficiary_ineligible", "beneficiary is inactive or lacks verified payout KYC status")
	ErrCredentialRejected    = apperr.NewRule("raw_credentials_rejected", "raw card numbers, CVVs, banking credentials, or provider secrets must never be stored")
	ErrUnsupportedCap        = apperr.NewRule("unsupported_provider_capability", "selected provider does not support the required capability")
	ErrPayoutNotRetryable    = apperr.NewRule("payout_not_retryable", "payout status does not permit blind retry")
)

var (
	reRawPAN       = regexp.MustCompile(`\b\d{12,19}\b`)
	reSensitiveKey = regexp.MustCompile(`(?i)\b(cvv|cvc|card_number|pan|pin|secret_key|private_key|account_number|iban|routing_number|swift_bic|sort_code|ifsc|sk_live|sk_test|rzp_live)(?:[=:\s_\-]|\b)`)
)

// rejectRawCredentials blocks accidental storage of raw PANs, CVVs, banking credentials, or provider secrets.
func rejectRawCredentials(val string) error {
	if strings.TrimSpace(val) == "" {
		return nil
	}
	if reRawPAN.MatchString(val) || reSensitiveKey.MatchString(val) {
		return ErrCredentialRejected
	}
	return nil
}

// FundingModel distinguishes internal Paynest ledger holds from provider-side delayed capture.
type FundingModel string

const (
	FundingInternalLedgerHold FundingModel = "internal_ledger_hold"
	FundingProviderAuthHold   FundingModel = "provider_auth_hold"
)

// SettlementModel distinguishes Paynest-orchestrated payouts from native provider split settlement.
type SettlementModel string

const (
	SettlementPaynestOrchestrated SettlementModel = "paynest_orchestrated"
	SettlementProviderSplit       SettlementModel = "provider_split"
)

// Beneficiary represents a payout or wallet split recipient (no raw bank credentials).
type Beneficiary struct {
	ID                     uuid.UUID       `json:"id"`
	MerchantID             uuid.UUID       `json:"merchant_id"`
	DisplayName            string          `json:"display_name"`
	BeneficiaryType        string          `json:"beneficiary_type"`
	SettlementMode         string          `json:"settlement_mode"`
	WalletID               *uuid.UUID      `json:"wallet_id,omitempty"`
	Currency               string          `json:"currency"`
	ProviderCode           string          `json:"provider_code,omitempty"`
	ProviderBeneficiaryRef string          `json:"provider_beneficiary_ref,omitempty"`
	PayoutMethod           string          `json:"payout_method,omitempty"`
	KYCStatus              string          `json:"kyc_status"`
	Status                 string          `json:"status"`
	Metadata               json.RawMessage `json:"metadata,omitempty"`
	CreatedAt              time.Time       `json:"created_at"`
	UpdatedAt              time.Time       `json:"updated_at"`
}

// SplitRuleInput defines one beneficiary allocation rule within a split configuration.
type SplitRuleInput struct {
	BeneficiaryID    uuid.UUID `json:"beneficiary_id"`
	AllocationType   string    `json:"allocation_type"` // percentage | fixed | remainder
	PercentageBps    int32     `json:"percentage_bps,omitempty"`
	PercentageExact  string    `json:"percentage_exact,omitempty"`
	FixedAmountMinor int64     `json:"fixed_amount_minor,omitempty"`
	Priority         int32     `json:"priority,omitempty"`
}

// SplitConfiguration represents a merchant-owned versioned split setup.
type SplitConfiguration struct {
	ID                     uuid.UUID          `json:"id"`
	MerchantID             uuid.UUID          `json:"merchant_id"`
	Name                   string             `json:"name"`
	Description            string             `json:"description,omitempty"`
	Currency               string             `json:"currency"`
	Active                 bool               `json:"active"`
	CurrentVersion         int32              `json:"current_version"`
	PlatformFeeBps         int32              `json:"platform_fee_bps"`
	PlatformFeeFixedMinor  int64              `json:"platform_fee_fixed_minor"`
	PlatformFeeMode        string             `json:"platform_fee_mode"`
	RemainderPolicy        string             `json:"remainder_policy"`
	RemainderBeneficiaryID *uuid.UUID         `json:"remainder_beneficiary_id,omitempty"`
	RoundingMode           string             `json:"rounding_mode"`
	EffectiveAt            time.Time          `json:"effective_at"`
	Rules                  []SplitRuleSummary `json:"rules,omitempty"`
	CreatedAt              time.Time          `json:"created_at"`
	UpdatedAt              time.Time          `json:"updated_at"`
}

// SplitRuleSummary exposes a persisted split configuration rule.
type SplitRuleSummary struct {
	ID               uuid.UUID `json:"id"`
	BeneficiaryID    uuid.UUID `json:"beneficiary_id"`
	AllocationType   string    `json:"allocation_type"`
	PercentageBps    int32     `json:"percentage_bps,omitempty"`
	PercentageExact  string    `json:"percentage_exact,omitempty"`
	FixedAmountMinor int64     `json:"fixed_amount_minor,omitempty"`
	Priority         int32     `json:"priority"`
}

// EscrowArrangement represents an escrow hold & disbursement arrangement.
type EscrowArrangement struct {
	ID                   uuid.UUID       `json:"id"`
	MerchantID           uuid.UUID       `json:"merchant_id"`
	MerchantWalletID     uuid.UUID       `json:"merchant_wallet_id"`
	CustomerID           *uuid.UUID      `json:"customer_id,omitempty"`
	PayerWalletID        *uuid.UUID      `json:"payer_wallet_id,omitempty"`
	PaymentLinkID        *uuid.UUID      `json:"payment_link_id,omitempty"`
	PrimaryPaymentID     *uuid.UUID      `json:"primary_payment_id,omitempty"`
	SplitConfigID        *uuid.UUID      `json:"split_config_id,omitempty"`
	SplitConfigVersion   *int32          `json:"split_config_version,omitempty"`
	Title                string          `json:"title,omitempty"`
	Description          string          `json:"description,omitempty"`
	Currency             string          `json:"currency"`
	ExpectedAmount       int64           `json:"expected_amount"`
	FundedAmount         int64           `json:"funded_amount"`
	HeldAmount           int64           `json:"held_amount"`
	ReleasedAmount       int64           `json:"released_amount"`
	RefundedAmount       int64           `json:"refunded_amount"`
	PendingReleaseAmount int64           `json:"pending_release_amount"`
	PendingRefundAmount  int64           `json:"pending_refund_amount"`
	RemainingEligible    int64           `json:"remaining_eligible_amount"`
	FormattedExpected    string          `json:"formatted_expected_amount"`
	FundingMode          string          `json:"funding_mode"`
	SettlementMode       string          `json:"settlement_mode"`
	AutoHold             bool            `json:"auto_hold"`
	Status               string          `json:"status"`
	PreDisputeStatus     string          `json:"pre_dispute_status,omitempty"`
	DisputeReason        string          `json:"dispute_reason,omitempty"`
	DisputedAt           *time.Time      `json:"disputed_at,omitempty"`
	DisputeResolvedAt    *time.Time      `json:"dispute_resolved_at,omitempty"`
	DisputeResolution    string          `json:"dispute_resolution,omitempty"`
	ProviderCode         string          `json:"provider_code,omitempty"`
	ProviderAuthRef      string          `json:"provider_auth_ref,omitempty"`
	AuthStatus           string          `json:"auth_status,omitempty"`
	AuthExpiresAt        *time.Time      `json:"auth_expires_at,omitempty"`
	ReleaseCondition     string          `json:"release_condition"`
	FundingTxID          *uuid.UUID      `json:"funding_tx_id,omitempty"`
	ExpiresAt            time.Time       `json:"expires_at"`
	FundedAt             *time.Time      `json:"funded_at,omitempty"`
	HeldAt               *time.Time      `json:"held_at,omitempty"`
	CancelledAt          *time.Time      `json:"cancelled_at,omitempty"`
	ExpiredAt            *time.Time      `json:"expired_at,omitempty"`
	Version              int32           `json:"version"`
	Metadata             json.RawMessage `json:"metadata,omitempty"`
	CreatedAt            time.Time       `json:"created_at"`
	UpdatedAt            time.Time       `json:"updated_at"`
}

// RemainingEligible calculates the exact remaining funded balance eligible for release or refund.
func RemainingEligible(e walletdb.EscrowArrangement) int64 {
	rem := e.FundedAmount - e.ReleasedAmount - e.RefundedAmount - e.PendingReleaseAmount - e.PendingRefundAmount
	if rem < 0 {
		return 0
	}
	return rem
}

// EscrowHold is a ledger-backed hold record.
type EscrowHold struct {
	ID              uuid.UUID  `json:"id"`
	EscrowID        uuid.UUID  `json:"escrow_id"`
	SourceAccountID uuid.UUID  `json:"source_account_id"`
	WalletID        *uuid.UUID `json:"wallet_id,omitempty"`
	Amount          int64      `json:"amount"`
	RemainingAmount int64      `json:"remaining_amount"`
	Currency        string     `json:"currency"`
	Status          string     `json:"status"`
	HoldTxID        uuid.UUID  `json:"hold_tx_id"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// EscrowRelease is an immutable release record.
type EscrowRelease struct {
	ID                  uuid.UUID  `json:"id"`
	EscrowID            uuid.UUID  `json:"escrow_id"`
	MerchantID          uuid.UUID  `json:"merchant_id"`
	Amount              int64      `json:"amount"`
	PlatformFeeAmount   int64      `json:"platform_fee_amount"`
	DistributableAmount int64      `json:"distributable_amount"`
	Currency            string     `json:"currency"`
	ReleaseType         string     `json:"release_type"`
	Status              string     `json:"status"`
	SplitConfigID       *uuid.UUID `json:"split_config_id,omitempty"`
	SplitConfigVersion  *int32     `json:"split_config_version,omitempty"`
	LedgerTxID          *uuid.UUID `json:"ledger_tx_id,omitempty"`
	ActorType           string     `json:"actor_type"`
	ActorID             string     `json:"actor_id"`
	Reason              string     `json:"reason,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
	CompletedAt         *time.Time `json:"completed_at,omitempty"`
}

// EscrowRefund tracks full or partial refunds from an escrow arrangement.
type EscrowRefund struct {
	ID                  uuid.UUID  `json:"id"`
	EscrowID            uuid.UUID  `json:"escrow_id"`
	MerchantID          uuid.UUID  `json:"merchant_id"`
	PaymentID           *uuid.UUID `json:"payment_id,omitempty"`
	Amount              int64      `json:"amount"`
	Currency            string     `json:"currency"`
	RefundType          string     `json:"refund_type"`
	DestinationType     string     `json:"destination_type"`
	DestinationWalletID *uuid.UUID `json:"destination_wallet_id,omitempty"`
	ProviderCode        string     `json:"provider_code,omitempty"`
	ProviderRefundRef   string     `json:"provider_refund_ref,omitempty"`
	Status              string     `json:"status"`
	ReserveTxID         *uuid.UUID `json:"reserve_tx_id,omitempty"`
	SettleTxID          *uuid.UUID `json:"settle_tx_id,omitempty"`
	FailureCode         string     `json:"failure_code,omitempty"`
	FailureReason       string     `json:"failure_reason,omitempty"`
	AttemptCount        int32      `json:"attempt_count"`
	ActorType           string     `json:"actor_type"`
	ActorID             string     `json:"actor_id"`
	Reason              string     `json:"reason,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
	CompletedAt         *time.Time `json:"completed_at,omitempty"`
}

// SplitAllocationSnapshot is an immutable historical allocation line.
type SplitAllocationSnapshot struct {
	ID                 uuid.UUID       `json:"id"`
	EscrowID           *uuid.UUID      `json:"escrow_id,omitempty"`
	EscrowReleaseID    *uuid.UUID      `json:"escrow_release_id,omitempty"`
	PaymentID          *uuid.UUID      `json:"payment_id,omitempty"`
	MerchantID         uuid.UUID       `json:"merchant_id"`
	SplitConfigID      *uuid.UUID      `json:"split_config_id,omitempty"`
	SplitConfigVersion *int32          `json:"split_config_version,omitempty"`
	BeneficiaryID      *uuid.UUID      `json:"beneficiary_id,omitempty"`
	BeneficiaryType    string          `json:"beneficiary_type"`
	SettlementMode     string          `json:"settlement_mode"`
	TargetWalletID     *uuid.UUID      `json:"target_wallet_id,omitempty"`
	AllocationType     string          `json:"allocation_type"`
	AllocationValue    string          `json:"allocation_value"`
	Amount             int64           `json:"amount"`
	Currency           string          `json:"currency"`
	Priority           int32           `json:"priority"`
	IsRemainder        bool            `json:"is_remainder"`
	RuleSnapshot       json.RawMessage `json:"rule_snapshot,omitempty"`
	CreatedAt          time.Time       `json:"created_at"`
}

// PayoutInstruction represents a beneficiary settlement obligation & execution status.
type PayoutInstruction struct {
	ID                     uuid.UUID       `json:"id"`
	EscrowID               *uuid.UUID      `json:"escrow_id,omitempty"`
	EscrowReleaseID        *uuid.UUID      `json:"escrow_release_id,omitempty"`
	SplitAllocationID      uuid.UUID       `json:"split_allocation_id"`
	MerchantID             uuid.UUID       `json:"merchant_id"`
	BeneficiaryID          uuid.UUID       `json:"beneficiary_id"`
	SettlementMode         string          `json:"settlement_mode"`
	WalletID               *uuid.UUID      `json:"wallet_id,omitempty"`
	ProviderCode           string          `json:"provider_code,omitempty"`
	ProviderBeneficiaryRef string          `json:"provider_beneficiary_ref,omitempty"`
	PayoutMethod           string          `json:"payout_method,omitempty"`
	Amount                 int64           `json:"amount"`
	Currency               string          `json:"currency"`
	Status                 string          `json:"status"`
	ProviderPayoutRef      string          `json:"provider_payout_ref,omitempty"`
	IdempotencyKey         string          `json:"idempotency_key"`
	ReserveTxID            *uuid.UUID      `json:"reserve_tx_id,omitempty"`
	SettlementTxID         *uuid.UUID      `json:"settlement_tx_id,omitempty"`
	ReversalTxID           *uuid.UUID      `json:"reversal_tx_id,omitempty"`
	ApprovalRequestID      *uuid.UUID      `json:"approval_request_id,omitempty"`
	AttemptCount           int32           `json:"attempt_count"`
	MaxAttempts            int32           `json:"max_attempts"`
	NextAttemptAt          *time.Time      `json:"next_attempt_at,omitempty"`
	FailureCode            string          `json:"failure_code,omitempty"`
	FailureReason          string          `json:"failure_reason,omitempty"`
	SafeMetadata           json.RawMessage `json:"safe_metadata,omitempty"`
	CreatedAt              time.Time       `json:"created_at"`
	UpdatedAt              time.Time       `json:"updated_at"`
	CompletedAt            *time.Time      `json:"completed_at,omitempty"`
}

// PayoutAttempt records an individual payout execution or status lookup attempt.
type PayoutAttempt struct {
	ID                  int64           `json:"id"`
	PayoutID            uuid.UUID       `json:"payout_id"`
	AttemptNumber       int32           `json:"attempt_number"`
	ProviderCode        string          `json:"provider_code"`
	Operation           string          `json:"operation"`
	IdempotencyKey      string          `json:"idempotency_key"`
	ProviderPayoutRef   string          `json:"provider_payout_ref,omitempty"`
	Status              string          `json:"status"`
	ErrorCode           string          `json:"error_code,omitempty"`
	ErrorMessage        string          `json:"error_message,omitempty"`
	ErrorClassification string          `json:"error_classification,omitempty"`
	ResponseMetadata    json.RawMessage `json:"response_metadata,omitempty"`
	LatencyMs           int32           `json:"latency_ms"`
	CreatedAt           time.Time       `json:"created_at"`
}

// EscrowEvent records an immutable escrow state transition or workflow action.
type EscrowEvent struct {
	ID            int64           `json:"id"`
	EscrowID      uuid.UUID       `json:"escrow_id"`
	MerchantID    uuid.UUID       `json:"merchant_id"`
	EventType     string          `json:"event_type"`
	FromStatus    string          `json:"from_status"`
	ToStatus      string          `json:"to_status"`
	ActorType     string          `json:"actor_type"`
	ActorID       string          `json:"actor_id,omitempty"`
	Reason        string          `json:"reason,omitempty"`
	Metadata      json.RawMessage `json:"metadata,omitempty"`
	CorrelationID string          `json:"correlation_id,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
}

func formatMinor(amt int64, cur string) string {
	s, err := fx.Format(amt, cur)
	if err != nil {
		return fmt.Sprintf("%d %s", amt, cur)
	}
	return s + " " + cur
}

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

func pgInt4Val(v int32) pgtype.Int4 {
	return pgtype.Int4{Int32: v, Valid: true}
}

func derefUUID(id *uuid.UUID) uuid.UUID {
	if id == nil {
		return uuid.Nil
	}
	return *id
}

func toBeneficiary(r walletdb.Beneficiary) Beneficiary {
	meta := json.RawMessage(r.Metadata)
	if len(meta) == 0 {
		meta = json.RawMessage(`{}`)
	}
	return Beneficiary{
		ID:                     r.ID,
		MerchantID:             r.MerchantID,
		DisplayName:            r.DisplayName,
		BeneficiaryType:        r.BeneficiaryType,
		SettlementMode:         r.SettlementMode,
		WalletID:               r.WalletID,
		Currency:               r.Currency,
		ProviderCode:           r.ProviderCode,
		ProviderBeneficiaryRef: r.ProviderBeneficiaryRef,
		PayoutMethod:           r.PayoutMethod,
		KYCStatus:              r.KycStatus,
		Status:                 r.Status,
		Metadata:               meta,
		CreatedAt:              r.CreatedAt.UTC(),
		UpdatedAt:              r.UpdatedAt.UTC(),
	}
}

func toEscrow(r walletdb.EscrowArrangement) EscrowArrangement {
	meta := json.RawMessage(r.Metadata)
	if len(meta) == 0 {
		meta = json.RawMessage(`{}`)
	}
	return EscrowArrangement{
		ID:                   r.ID,
		MerchantID:           r.MerchantID,
		MerchantWalletID:     r.MerchantWalletID,
		CustomerID:           r.CustomerID,
		PayerWalletID:        r.PayerWalletID,
		PaymentLinkID:        r.PaymentLinkID,
		PrimaryPaymentID:     r.PrimaryPaymentID,
		SplitConfigID:        r.SplitConfigID,
		SplitConfigVersion:   toInt32Ptr(r.SplitConfigVersion),
		Title:                r.Title,
		Description:          r.Description,
		Currency:             r.Currency,
		ExpectedAmount:       r.ExpectedAmount,
		FundedAmount:         r.FundedAmount,
		HeldAmount:           r.HeldAmount,
		ReleasedAmount:       r.ReleasedAmount,
		RefundedAmount:       r.RefundedAmount,
		PendingReleaseAmount: r.PendingReleaseAmount,
		PendingRefundAmount:  r.PendingRefundAmount,
		RemainingEligible:    RemainingEligible(r),
		FormattedExpected:    formatMinor(r.ExpectedAmount, r.Currency),
		FundingMode:          r.FundingMode,
		SettlementMode:       r.SettlementMode,
		AutoHold:             r.AutoHold,
		Status:               r.Status,
		PreDisputeStatus:     r.PreDisputeStatus,
		DisputeReason:        r.DisputeReason,
		DisputedAt:           toTimePtr(r.DisputedAt),
		DisputeResolvedAt:    toTimePtr(r.DisputeResolvedAt),
		DisputeResolution:    r.DisputeResolution,
		ProviderCode:         r.ProviderCode,
		ProviderAuthRef:      r.ProviderAuthRef,
		AuthStatus:           r.AuthStatus,
		AuthExpiresAt:        toTimePtr(r.AuthExpiresAt),
		ReleaseCondition:     r.ReleaseCondition,
		FundingTxID:          r.FundingTxID,
		ExpiresAt:            r.ExpiresAt.UTC(),
		FundedAt:             toTimePtr(r.FundedAt),
		HeldAt:               toTimePtr(r.HeldAt),
		CancelledAt:          toTimePtr(r.CancelledAt),
		ExpiredAt:            toTimePtr(r.ExpiredAt),
		Version:              r.Version,
		Metadata:             meta,
		CreatedAt:            r.CreatedAt.UTC(),
		UpdatedAt:            r.UpdatedAt.UTC(),
	}
}

func toEscrowHold(r walletdb.EscrowHold) EscrowHold {
	return EscrowHold{
		ID:              r.ID,
		EscrowID:        r.EscrowID,
		SourceAccountID: r.SourceAccountID,
		WalletID:        r.WalletID,
		Amount:          r.Amount,
		RemainingAmount: r.RemainingAmount,
		Currency:        r.Currency,
		Status:          r.Status,
		HoldTxID:        r.HoldTxID,
		CreatedAt:       r.CreatedAt.UTC(),
		UpdatedAt:       r.UpdatedAt.UTC(),
	}
}

func toEscrowRelease(r walletdb.EscrowRelease) EscrowRelease {
	return EscrowRelease{
		ID:                  r.ID,
		EscrowID:            r.EscrowID,
		MerchantID:          r.MerchantID,
		Amount:              r.Amount,
		PlatformFeeAmount:   r.PlatformFeeAmount,
		DistributableAmount: r.DistributableAmount,
		Currency:            r.Currency,
		ReleaseType:         r.ReleaseType,
		Status:              r.Status,
		SplitConfigID:       r.SplitConfigID,
		SplitConfigVersion:  toInt32Ptr(r.SplitConfigVersion),
		LedgerTxID:          r.LedgerTxID,
		ActorType:           r.ActorType,
		ActorID:             r.ActorID,
		Reason:              r.Reason,
		CreatedAt:           r.CreatedAt.UTC(),
		CompletedAt:         toTimePtr(r.CompletedAt),
	}
}

func toEscrowRefund(r walletdb.EscrowRefund) EscrowRefund {
	return EscrowRefund{
		ID:                  r.ID,
		EscrowID:            r.EscrowID,
		MerchantID:          r.MerchantID,
		PaymentID:           r.PaymentID,
		Amount:              r.Amount,
		Currency:            r.Currency,
		RefundType:          r.RefundType,
		DestinationType:     r.DestinationType,
		DestinationWalletID: r.DestinationWalletID,
		ProviderCode:        r.ProviderCode,
		ProviderRefundRef:   r.ProviderRefundRef,
		Status:              r.Status,
		ReserveTxID:         r.ReserveTxID,
		SettleTxID:          r.SettleTxID,
		FailureCode:         r.FailureCode,
		FailureReason:       r.FailureReason,
		AttemptCount:        r.AttemptCount,
		ActorType:           r.ActorType,
		ActorID:             r.ActorID,
		Reason:              r.Reason,
		CreatedAt:           r.CreatedAt.UTC(),
		CompletedAt:         toTimePtr(r.CompletedAt),
	}
}

func toSplitAllocation(r walletdb.SplitAllocation) SplitAllocationSnapshot {
	snap := json.RawMessage(r.RuleSnapshot)
	if len(snap) == 0 {
		snap = json.RawMessage(`{}`)
	}
	return SplitAllocationSnapshot{
		ID:                 r.ID,
		EscrowID:           r.EscrowID,
		EscrowReleaseID:    r.EscrowReleaseID,
		PaymentID:          r.PaymentID,
		MerchantID:         r.MerchantID,
		SplitConfigID:      r.SplitConfigID,
		SplitConfigVersion: toInt32Ptr(r.SplitConfigVersion),
		BeneficiaryID:      r.BeneficiaryID,
		BeneficiaryType:    r.BeneficiaryType,
		SettlementMode:     r.SettlementMode,
		TargetWalletID:     r.TargetWalletID,
		AllocationType:     r.AllocationType,
		AllocationValue:    r.AllocationValue,
		Amount:             r.Amount,
		Currency:           r.Currency,
		Priority:           r.Priority,
		IsRemainder:        r.IsRemainder,
		RuleSnapshot:       snap,
		CreatedAt:          r.CreatedAt.UTC(),
	}
}

func toPayout(r walletdb.PayoutInstruction) PayoutInstruction {
	meta := json.RawMessage(r.SafeMetadata)
	if len(meta) == 0 {
		meta = json.RawMessage(`{}`)
	}
	return PayoutInstruction{
		ID:                     r.ID,
		EscrowID:               r.EscrowID,
		EscrowReleaseID:        r.EscrowReleaseID,
		SplitAllocationID:      r.SplitAllocationID,
		MerchantID:             r.MerchantID,
		BeneficiaryID:          r.BeneficiaryID,
		SettlementMode:         r.SettlementMode,
		WalletID:               r.WalletID,
		ProviderCode:           r.ProviderCode,
		ProviderBeneficiaryRef: r.ProviderBeneficiaryRef,
		PayoutMethod:           r.PayoutMethod,
		Amount:                 r.Amount,
		Currency:               r.Currency,
		Status:                 r.Status,
		ProviderPayoutRef:      r.ProviderPayoutRef,
		IdempotencyKey:         r.IdempotencyKey,
		ReserveTxID:            r.ReserveTxID,
		SettlementTxID:         r.SettlementTxID,
		ReversalTxID:           r.ReversalTxID,
		ApprovalRequestID:      r.ApprovalRequestID,
		AttemptCount:           r.AttemptCount,
		MaxAttempts:            r.MaxAttempts,
		NextAttemptAt:          toTimePtr(r.NextAttemptAt),
		FailureCode:            r.FailureCode,
		FailureReason:          r.FailureReason,
		SafeMetadata:           meta,
		CreatedAt:              r.CreatedAt.UTC(),
		UpdatedAt:              r.UpdatedAt.UTC(),
		CompletedAt:            toTimePtr(r.CompletedAt),
	}
}

func toPayoutAttempt(r walletdb.PayoutAttempt) PayoutAttempt {
	meta := json.RawMessage(r.ResponseMetadata)
	if len(meta) == 0 {
		meta = json.RawMessage(`{}`)
	}
	return PayoutAttempt{
		ID:                  r.ID,
		PayoutID:            r.PayoutID,
		AttemptNumber:       r.AttemptNumber,
		ProviderCode:        r.ProviderCode,
		Operation:           r.Operation,
		IdempotencyKey:      r.IdempotencyKey,
		ProviderPayoutRef:   r.ProviderPayoutRef,
		Status:              r.Status,
		ErrorCode:           r.ErrorCode,
		ErrorMessage:        r.ErrorMessage,
		ErrorClassification: r.ErrorClassification,
		ResponseMetadata:    meta,
		LatencyMs:           r.LatencyMs,
		CreatedAt:           r.CreatedAt.UTC(),
	}
}

func toEscrowEvent(r walletdb.EscrowEvent) EscrowEvent {
	meta := json.RawMessage(r.Metadata)
	if len(meta) == 0 {
		meta = json.RawMessage(`{}`)
	}
	return EscrowEvent{
		ID:            r.ID,
		EscrowID:      r.EscrowID,
		MerchantID:    r.MerchantID,
		EventType:     r.EventType,
		FromStatus:    r.FromStatus,
		ToStatus:      r.ToStatus,
		ActorType:     r.ActorType,
		ActorID:       r.ActorID,
		Reason:        r.Reason,
		Metadata:      meta,
		CorrelationID: r.CorrelationID,
		CreatedAt:     r.CreatedAt.UTC(),
	}
}
