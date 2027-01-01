package provider

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// ProviderCapabilityError explicitly signals that a provider adapter does not support
// a requested dispute/chargeback operation, preventing silent simulation of unsupported actions.
type ProviderCapabilityError struct {
	Capability string
	Message    string
}

func (e *ProviderCapabilityError) Error() string {
	return fmt.Sprintf("unsupported provider capability %q: %s", e.Capability, e.Message)
}

// Dispute capability errors returned explicitly by adapters that do not support a dispute workflow.
var (
	ErrDisputeRetrievalNotSupported      = &ProviderCapabilityError{Capability: "dispute_retrieval", Message: "provider does not support dispute retrieval"}
	ErrDisputeStatusLookupNotSupported   = &ProviderCapabilityError{Capability: "dispute_status_lookup", Message: "provider does not support dispute status lookup"}
	ErrEvidenceSubmissionNotSupported    = &ProviderCapabilityError{Capability: "evidence_submission", Message: "provider does not support dispute evidence submission"}
	ErrEvidenceUploadNotSupported        = &ProviderCapabilityError{Capability: "evidence_file_uploads", Message: "provider does not support dispute evidence file upload"}
	ErrEvidenceUpdateNotSupported        = &ProviderCapabilityError{Capability: "evidence_submission_updates", Message: "provider does not support updating submitted dispute evidence"}
	ErrDisputeWithdrawalNotSupported     = &ProviderCapabilityError{Capability: "dispute_withdrawal", Message: "provider does not support dispute withdrawal"}
	ErrDisputeFeeLookupNotSupported      = &ProviderCapabilityError{Capability: "dispute_fee_info", Message: "provider does not support dispute fee retrieval"}
	ErrDisputeReconciliationNotSupported = &ProviderCapabilityError{Capability: "dispute_reconciliation", Message: "provider does not support dispute reconciliation"}

	ErrDisputeNotFound = &ProviderError{
		Code:    "dispute_not_found",
		Message: "provider dispute reference not found",
		Class:   FailureInvalidRequest,
		Outcome: OutcomeDefiniteRejection,
	}
	ErrDisputeDeadlineExpired = &ProviderError{
		Code:    "dispute_deadline_expired",
		Message: "provider dispute submission deadline has passed",
		Class:   FailureInvalidRequest,
		Outcome: OutcomeDefiniteRejection,
	}
	ErrEvidencePackageLocked = &ProviderError{
		Code:    "evidence_package_locked",
		Message: "submitted dispute evidence cannot be modified",
		Class:   FailureInvalidRequest,
		Outcome: OutcomeDefiniteRejection,
	}
)

// Normalized provider dispute status constants (kept independent from internal workflow statuses).
const (
	DisputeStatusOpened            = "OPENED"
	DisputeStatusEvidenceRequired  = "EVIDENCE_REQUIRED"
	DisputeStatusEvidenceSubmitted = "EVIDENCE_SUBMITTED"
	DisputeStatusUnderReview       = "UNDER_REVIEW"
	DisputeStatusNeedsInfo         = "NEEDS_INFO"
	DisputeStatusWon               = "WON"
	DisputeStatusLost              = "LOST"
	DisputeStatusPartiallyWon      = "PARTIALLY_WON"
	DisputeStatusWithdrawn         = "WITHDRAWN"
	DisputeStatusClosed            = "CLOSED"
)

// DisputeDetails describes normalized dispute metadata fetched from an external provider.
type DisputeDetails struct {
	Provider                  string         `json:"provider"`
	ProviderDisputeRef        string         `json:"provider_dispute_ref"`
	ProviderPaymentRef        string         `json:"provider_payment_ref"`
	Category                  string         `json:"category"` // provider_dispute | card_chargeback
	Status                    string         `json:"status"`
	ProviderReasonCode        string         `json:"provider_reason_code"`
	ProviderReasonDescription string         `json:"provider_reason_description"`
	Network                   string         `json:"network,omitempty"`
	Amount                    int64          `json:"amount"`
	Currency                  string         `json:"currency"`
	FeeAmount                 int64          `json:"fee_amount"`
	FeeCurrency               string         `json:"fee_currency,omitempty"`
	FundsWithheld             bool           `json:"funds_withheld"`
	WithheldAmount            int64          `json:"withheld_amount"`
	ReturnedAmount            int64          `json:"returned_amount"`
	WonAmount                 int64          `json:"won_amount,omitempty"`
	LostAmount                int64          `json:"lost_amount,omitempty"`
	DeadlineAt                *time.Time     `json:"deadline_at,omitempty"`
	DeadlineTimezone          string         `json:"deadline_timezone,omitempty"`
	AllowsLateSubmission      bool           `json:"allows_late_submission"`
	CreatedAt                 time.Time      `json:"created_at"`
	UpdatedAt                 time.Time      `json:"updated_at"`
	Simulated                 bool           `json:"simulated"`
	Metadata                  map[string]any `json:"metadata,omitempty"`
}

// EvidenceUploadRequest uploads a single validated evidence artifact to a provider when supported.
type EvidenceUploadRequest struct {
	DisputeID          uuid.UUID `json:"dispute_id"`
	ProviderDisputeRef string    `json:"provider_dispute_ref"`
	EvidenceID         uuid.UUID `json:"evidence_id"`
	VersionID          uuid.UUID `json:"version_id"`
	Category           string    `json:"category"`
	Filename           string    `json:"filename"`
	ContentType        string    `json:"content_type"`
	Content            []byte    `json:"-"`
	SHA256             string    `json:"sha256"`
	IdempotencyKey     string    `json:"idempotency_key"`
}

// EvidenceUploadResult identifies a file staged or uploaded at the provider.
type EvidenceUploadResult struct {
	Provider        string         `json:"provider"`
	ProviderFileRef string         `json:"provider_file_ref"`
	Simulated       bool           `json:"simulated"`
	Metadata        map[string]any `json:"metadata,omitempty"`
}

// EvidenceFileRef references one immutable evidence version attached to a submission package.
type EvidenceFileRef struct {
	EvidenceID      uuid.UUID `json:"evidence_id"`
	VersionID       uuid.UUID `json:"version_id"`
	Category        string    `json:"category"`
	ProviderFileRef string    `json:"provider_file_ref,omitempty"`
	Filename        string    `json:"filename"`
	ContentType     string    `json:"content_type"`
	SHA256          string    `json:"sha256"`
	Description     string    `json:"description,omitempty"`
}

// SubmitEvidenceRequest submits an immutable evidence package for an external provider dispute.
type SubmitEvidenceRequest struct {
	DisputeID          uuid.UUID         `json:"dispute_id"`
	PackageID          uuid.UUID         `json:"package_id"`
	PackageVersion     int               `json:"package_version"`
	ManifestDigest     string            `json:"manifest_digest"`
	ProviderDisputeRef string            `json:"provider_dispute_ref"`
	ProviderPaymentRef string            `json:"provider_payment_ref"`
	IdempotencyKey     string            `json:"idempotency_key"`
	SummaryStatement   string            `json:"summary_statement"`
	Files              []EvidenceFileRef `json:"files"`
	Scenario           string            `json:"scenario,omitempty"`
	Metadata           map[string]any    `json:"metadata,omitempty"`
}

// SubmitEvidenceResult captures provider submission acceptance and reference metadata.
type SubmitEvidenceResult struct {
	Provider              string         `json:"provider"`
	ProviderSubmissionRef string         `json:"provider_submission_ref"`
	Status                string         `json:"status"` // accepted | pending | rejected | unknown
	SubmittedAt           time.Time      `json:"submitted_at"`
	FailureCode           string         `json:"failure_code,omitempty"`
	FailureReason         string         `json:"failure_reason,omitempty"`
	Retryable             bool           `json:"retryable"`
	Simulated             bool           `json:"simulated"`
	Metadata              map[string]any `json:"metadata,omitempty"`
}

// WithdrawDisputeRequest asks a supporting provider to concede/withdraw a dispute.
type WithdrawDisputeRequest struct {
	DisputeID          uuid.UUID `json:"dispute_id"`
	ProviderDisputeRef string    `json:"provider_dispute_ref"`
	IdempotencyKey     string    `json:"idempotency_key"`
	Reason             string    `json:"reason"`
	Scenario           string    `json:"scenario,omitempty"`
}

// WithdrawDisputeResult captures provider acknowledgment of dispute withdrawal.
type WithdrawDisputeResult struct {
	Provider    string         `json:"provider"`
	ProviderRef string         `json:"provider_ref"`
	Status      string         `json:"status"`
	Simulated   bool           `json:"simulated"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}

// DisputeReconciliationItem captures authoritative provider-side dispute state for reconciliation.
type DisputeReconciliationItem struct {
	Provider           string         `json:"provider"`
	ProviderDisputeRef string         `json:"provider_dispute_ref"`
	ProviderPaymentRef string         `json:"provider_payment_ref"`
	Status             string         `json:"status"`
	ReasonCode         string         `json:"reason_code"`
	Amount             int64          `json:"amount"`
	Currency           string         `json:"currency"`
	FeeAmount          int64          `json:"fee_amount"`
	FeeCurrency        string         `json:"fee_currency,omitempty"`
	WithheldAmount     int64          `json:"withheld_amount"`
	ReturnedAmount     int64          `json:"returned_amount"`
	SubmissionRef      string         `json:"submission_ref,omitempty"`
	DeadlineAt         *time.Time     `json:"deadline_at,omitempty"`
	UpdatedAt          time.Time      `json:"updated_at"`
	Simulated          bool           `json:"simulated"`
	Metadata           map[string]any `json:"metadata,omitempty"`
}

// DisputeProvider is optionally implemented by PaymentProvider adapters that expose
// provider-managed disputes, card-network chargebacks, or evidence submissions.
// Implementations MUST honor ProviderCapabilities and return explicit
// ProviderCapabilityError values when an operation is unsupported.
type DisputeProvider interface {
	GetDispute(ctx context.Context, providerDisputeRef string) (DisputeDetails, error)
	UploadEvidenceFile(ctx context.Context, req EvidenceUploadRequest) (EvidenceUploadResult, error)
	SubmitDisputeEvidence(ctx context.Context, req SubmitEvidenceRequest) (SubmitEvidenceResult, error)
	UpdateDisputeEvidence(ctx context.Context, req SubmitEvidenceRequest) (SubmitEvidenceResult, error)
	WithdrawDispute(ctx context.Context, req WithdrawDisputeRequest) (WithdrawDisputeResult, error)
	ListDisputeReconciliations(ctx context.Context, from, to time.Time) ([]DisputeReconciliationItem, error)
}
