package dispute

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/google/uuid"
)

// Domain errors mapped deterministically by httpx.WriteError.
var (
	ErrDisputeNotFound         = fmt.Errorf("dispute %w", apperr.ErrNotFound)
	ErrEvidenceNotFound        = fmt.Errorf("dispute evidence %w", apperr.ErrNotFound)
	ErrPackageNotFound         = fmt.Errorf("submission package %w", apperr.ErrNotFound)
	ErrSubmissionNotFound      = fmt.Errorf("dispute submission %w", apperr.ErrNotFound)
	ErrDeadlineNotFound        = fmt.Errorf("dispute deadline %w", apperr.ErrNotFound)
	ErrAdjustmentNotFound      = fmt.Errorf("dispute adjustment %w", apperr.ErrNotFound)
	ErrReconciliationNotFound  = fmt.Errorf("reconciliation record %w", apperr.ErrNotFound)
	ErrTransactionNotFound     = fmt.Errorf("referenced transaction %w", apperr.ErrNotFound)
	ErrCrossTenantDenied       = fmt.Errorf("%w: cross-merchant dispute access denied", apperr.ErrForbidden)
	ErrPermissionDenied        = fmt.Errorf("%w: caller lacks required permission or role for dispute operation", apperr.ErrForbidden)
	ErrProviderOutcomeRequired = apperr.NewRule("provider_outcome_required", "external dispute outcomes must come from verified provider responses, webhooks, or reconciliation")
	ErrReasonInvalid           = apperr.NewRule("invalid_dispute_reason", "invalid or mismatched dispute reason classification")
	ErrAmountInvalid           = apperr.NewRule("invalid_dispute_amount", "dispute or adjustment amount is invalid or exceeds eligible transaction amount")
	ErrIdempotencyConflict     = apperr.NewRule("idempotency_conflict", "idempotency key reused with a different request payload")
	ErrEvidenceLocked          = apperr.NewRule("evidence_locked", "evidence has already been submitted to a provider and cannot be modified or deleted")
	ErrEvidenceInfected        = apperr.NewRule("evidence_malware_detected", "evidence rejected because malware scanner reported an infection")
	ErrEvidenceValidation      = apperr.NewRule("evidence_validation_failed", "evidence failed file content, size, media type, or digest validation")
	ErrPackageLocked           = apperr.NewRule("submission_package_locked", "submission package is locked or already submitted")
	ErrDuplicateSubmission     = fmt.Errorf("%w: evidence package submission already exists", apperr.ErrConflict)
	ErrDeadlineExpired         = apperr.NewRule("dispute_deadline_expired", "dispute response deadline has passed and late submissions are not allowed")
	ErrEscrowBlocked           = apperr.NewRule("escrow_dispute_restriction_active", "escrow has an unresolved dispute restriction")
	ErrRefundAlreadyExists     = fmt.Errorf("%w: transaction is already fully refunded or has an active covering refund", apperr.ErrConflict)
	ErrDisputeAlreadySettled   = apperr.NewRule("dispute_already_settled", "duplicate financial adjustment blocked for already settled dispute")
	ErrCapabilityUnsupported   = apperr.NewRule("provider_capability_unsupported", "payment provider does not support this dispute operation")
	ErrStorageUnavailable      = apperr.NewRule("evidence_storage_unavailable", "private object storage is not configured for dispute evidence")
	ErrCredentialsRejected     = apperr.NewRule("raw_credentials_rejected", "raw card numbers, CVVs, banking credentials, or secrets are prohibited")
)

// Evidence category constants matching DB constraint.
const (
	EvInvoiceReceipt          = "invoice_receipt"
	EvOrderConfirmation       = "order_confirmation"
	EvDeliveryConfirmation    = "delivery_confirmation"
	EvTrackingInfo            = "tracking_info"
	EvCustomerCommunication   = "customer_communication"
	EvRefundConfirmation      = "refund_confirmation"
	EvCancellationConfirm     = "cancellation_confirmation"
	EvTermsAndConditions      = "terms_and_conditions"
	EvServiceFulfillment      = "service_fulfillment"
	EvSubscriptionAuth        = "subscription_authorization"
	EvTransactionDocument     = "transaction_document"
	EvOther                   = "other"
)

// ValidEvidenceCategory reports whether c is a valid dispute evidence category.
func ValidEvidenceCategory(c string) bool {
	switch c {
	case EvInvoiceReceipt, EvOrderConfirmation, EvDeliveryConfirmation, EvTrackingInfo,
		EvCustomerCommunication, EvRefundConfirmation, EvCancellationConfirm,
		EvTermsAndConditions, EvServiceFulfillment, EvSubscriptionAuth,
		EvTransactionDocument, EvOther:
		return true
	default:
		return false
	}
}

// CreateDisputeInput creates an internal customer or merchant dispute bound to verified Paynest transactions.
type CreateDisputeInput struct {
	MerchantID          uuid.UUID  `json:"merchant_id,omitempty"`
	Category            string     `json:"category,omitempty"` // default: internal_dispute
	PaymentID           *uuid.UUID `json:"payment_id,omitempty"`
	RefundID            *uuid.UUID `json:"refund_id,omitempty"`
	PaymentLinkID       *uuid.UUID `json:"payment_link_id,omitempty"`
	CheckoutSessionID   *uuid.UUID `json:"checkout_session_id,omitempty"`
	SubscriptionID      *uuid.UUID `json:"subscription_id,omitempty"`
	InvoiceID           *uuid.UUID `json:"invoice_id,omitempty"`
	BillingCycleID      *uuid.UUID `json:"billing_cycle_id,omitempty"`
	EscrowID            *uuid.UUID `json:"escrow_id,omitempty"`
	EscrowReleaseID     *uuid.UUID `json:"escrow_release_id,omitempty"`
	EscrowRefundID      *uuid.UUID `json:"escrow_refund_id,omitempty"`
	SplitAllocationID   *uuid.UUID `json:"split_allocation_id,omitempty"`
	PayoutID            *uuid.UUID `json:"payout_id,omitempty"`
	NormalizedReason    string     `json:"normalized_reason"`
	ProviderReasonCode  string     `json:"provider_reason_code,omitempty"`
	Amount              int64      `json:"amount,omitempty"`
	Currency            string     `json:"currency,omitempty"`
	Description         string     `json:"description,omitempty"`
	RestrictEscrow      bool       `json:"restrict_escrow,omitempty"`
	ResponseDueHours    int        `json:"response_due_hours,omitempty"`
	InternalReviewHours int        `json:"internal_review_hours,omitempty"`
}

// AssignDisputeInput assigns an authorized reviewer to a dispute.
type AssignDisputeInput struct {
	AssigneeID uuid.UUID `json:"assignee_id"`
	Reason     string    `json:"reason,omitempty"`
}

// WorkflowActionInput transitions internal review workflows or requests information.
type WorkflowActionInput struct {
	Action             string     `json:"action"` // start_review | request_info | mark_evidence_in_progress | mark_ready
	Reason             string     `json:"reason,omitempty"`
	DueAt              *time.Time `json:"due_at,omitempty"`
	WarningLeadMinutes int        `json:"warning_lead_minutes,omitempty"`
}

// AddNoteInput adds an internal ops or merchant-visible note to a dispute.
type AddNoteInput struct {
	Visibility string `json:"visibility,omitempty"` // internal_only | merchant_visible
	Body       string `json:"body"`
}

// RequestUploadURLInput requests a short-lived private upload slot for dispute evidence.
type RequestUploadURLInput struct {
	Category    string `json:"category"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	FileSize    int64  `json:"file_size"`
	SHA256      string `json:"sha256,omitempty"`
}

// UploadURLResponse describes a private signed upload target and expected version binding.
type UploadURLResponse struct {
	UploadURL   string    `json:"upload_url,omitempty"`
	ObjectKey   string    `json:"object_key"`
	Bucket      string    `json:"bucket"`
	ExpiresAt   time.Time `json:"expires_at"`
	MaxSize     int64     `json:"max_size_bytes"`
	ContentType string    `json:"content_type"`
}

// UploadEvidenceInput uploads validated binary evidence content via private storage.
type UploadEvidenceInput struct {
	EvidenceID     *uuid.UUID `json:"evidence_id,omitempty"` // set to upload a new draft version for an existing evidence record
	Category       string     `json:"category"`
	Filename       string     `json:"filename"`
	ContentType    string     `json:"content_type"`
	ExpectedSHA256 string     `json:"expected_sha256,omitempty"`
	Data           []byte     `json:"data"`
	Metadata       map[string]any `json:"metadata,omitempty"`
}

// ReviewEvidenceInput approves or rejects an uploaded evidence item prior to submission.
type ReviewEvidenceInput struct {
	ReviewStatus string `json:"review_status"` // approved | rejected
	Notes        string `json:"notes,omitempty"`
}

// AssemblePackageInput builds an immutable versioned evidence submission package.
type AssemblePackageInput struct {
	EvidenceIDs      []uuid.UUID `json:"evidence_ids"`
	SummaryStatement string      `json:"summary_statement"`
}

// SubmitPackageInput triggers submission of a prepared package through the provider adapter.
type SubmitPackageInput struct {
	PackageID uuid.UUID `json:"package_id"`
	IsUpdate  bool      `json:"is_update,omitempty"`
	Scenario  string    `json:"scenario,omitempty"` // optional deterministic sandbox failure/timeout simulation
}

// ResolveInternalInput resolves an eligible internal dispute (blocked for provider/card disputes).
type ResolveInternalInput struct {
	Outcome string `json:"outcome"` // RESOLVED_INTERNALLY | CLOSED_WITHOUT_FINANCIAL_ADJUSTMENT | REFUNDED
	Reason  string `json:"reason"`
	Amount  int64  `json:"amount,omitempty"`
}

// WithdrawDisputeInput concedes/withdraws a dispute (gated by M7 approval if configured).
type WithdrawDisputeInput struct {
	Reason   string `json:"reason"`
	Scenario string `json:"scenario,omitempty"`
}

// DiscretionaryRefundInput requests a refund against a disputed transaction (never automatic on open).
type DiscretionaryRefundInput struct {
	Amount   int64  `json:"amount"`
	Reason   string `json:"reason"`
	Scenario string `json:"scenario,omitempty"`
}

// ReverseAdjustmentInput posts a compensating double-entry reversal of an adjustment.
type ReverseAdjustmentInput struct {
	AdjustmentID uuid.UUID `json:"adjustment_id"`
	Reason       string    `json:"reason"`
}

// TriggerReconciliationInput triggers dispute reconciliation against a provider or window.
type TriggerReconciliationInput struct {
	ProviderCode string     `json:"provider_code"`
	From         *time.Time `json:"from,omitempty"`
	To           *time.Time `json:"to,omitempty"`
}

// ResolveReconInput acknowledges or resolves a reconciliation discrepancy record.
type ResolveReconInput struct {
	Status          string `json:"status"` // ACKNOWLEDGED | RESOLVED | IGNORED
	ResolutionNotes string `json:"resolution_notes"`
}

// ListDisputesFilter filters paginated disputes cleanly with cursor or offset pagination.
type ListDisputesFilter struct {
	MerchantID *uuid.UUID
	Status     string
	Reason     string
	Category   string
	PaymentID  *uuid.UUID
	EscrowID   *uuid.UUID
	From       *time.Time
	To         *time.Time
	Overdue    bool
	Limit      int32
	Cursor     string
}

// DisputeView is the JSON API projection of a dispute row.
type DisputeView struct {
	ID                    uuid.UUID       `json:"id"`
	MerchantID            uuid.UUID       `json:"merchant_id"`
	CustomerID            *uuid.UUID      `json:"customer_id,omitempty"`
	Category              string          `json:"dispute_category"`
	Status                string          `json:"status"`
	Outcome               string          `json:"outcome,omitempty"`
	OutcomeSource         string          `json:"outcome_source,omitempty"`
	FinancialStatus       string          `json:"financial_status"`
	NormalizedReason      string          `json:"normalized_reason"`
	ProviderCode          string          `json:"provider_code,omitempty"`
	ProviderDisputeRef    string          `json:"provider_dispute_ref,omitempty"`
	ProviderReasonCode    string          `json:"provider_reason_code,omitempty"`
	ProviderReasonDesc    string          `json:"provider_reason_desc,omitempty"`
	Network               string          `json:"network,omitempty"`
	Priority              string          `json:"priority"`
	Severity              string          `json:"severity"`
	Amount                int64           `json:"amount"`
	WonAmount             int64           `json:"won_amount"`
	LostAmount            int64           `json:"lost_amount"`
	FeeAmount             int64           `json:"fee_amount"`
	Currency              string          `json:"currency"`
	PaymentID             *uuid.UUID      `json:"payment_id,omitempty"`
	RefundID              *uuid.UUID      `json:"refund_id,omitempty"`
	PaymentLinkID         *uuid.UUID      `json:"payment_link_id,omitempty"`
	CheckoutSessionID     *uuid.UUID      `json:"checkout_session_id,omitempty"`
	SubscriptionID        *uuid.UUID      `json:"subscription_id,omitempty"`
	InvoiceID             *uuid.UUID      `json:"invoice_id,omitempty"`
	BillingCycleID        *uuid.UUID      `json:"billing_cycle_id,omitempty"`
	EscrowID              *uuid.UUID      `json:"escrow_id,omitempty"`
	EscrowReleaseID       *uuid.UUID      `json:"escrow_release_id,omitempty"`
	EscrowRefundID        *uuid.UUID      `json:"escrow_refund_id,omitempty"`
	SplitAllocationID     *uuid.UUID      `json:"split_allocation_id,omitempty"`
	PayoutID              *uuid.UUID      `json:"payout_id,omitempty"`
	AssignedTo            *uuid.UUID      `json:"assigned_to,omitempty"`
	AssignedAt            *time.Time      `json:"assigned_at,omitempty"`
	PrimaryDeadlineAt     *time.Time      `json:"primary_deadline_at,omitempty"`
	PrimaryDeadlineSource string          `json:"primary_deadline_source,omitempty"`
	TransactionSnapshot   json.RawMessage `json:"transaction_snapshot,omitempty"`
	ProviderMetadata      json.RawMessage `json:"provider_metadata,omitempty"`
	ResolutionReason      string          `json:"resolution_reason,omitempty"`
	ResolutionRef         string          `json:"resolution_ref,omitempty"`
	ResolvedAt            *time.Time      `json:"resolved_at,omitempty"`
	ClosedAt              *time.Time      `json:"closed_at,omitempty"`
	Version               int64           `json:"version"`
	CreatedAt             time.Time       `json:"created_at"`
	UpdatedAt             time.Time       `json:"updated_at"`
}

// DisputeDetail bundles a dispute with references, timeline, evidence, packages, submissions, deadlines, adjustments, and notes.
type DisputeDetail struct {
	Dispute     DisputeView      `json:"dispute"`
	References  []ReferenceView  `json:"references,omitempty"`
	Timeline    []HistoryView    `json:"timeline,omitempty"`
	Evidence    []EvidenceView   `json:"evidence,omitempty"`
	Packages    []PackageView    `json:"packages,omitempty"`
	Submissions []SubmissionView `json:"submissions,omitempty"`
	Deadlines   []DeadlineView   `json:"deadlines,omitempty"`
	Adjustments []AdjustmentView `json:"adjustments,omitempty"`
	Notes       []NoteView       `json:"notes,omitempty"`
}

type ReferenceView struct {
	ID         uuid.UUID       `json:"id"`
	EntityType string          `json:"entity_type"`
	EntityID   uuid.UUID       `json:"entity_id"`
	Snapshot   json.RawMessage `json:"snapshot"`
	CreatedAt  time.Time       `json:"created_at"`
}

type HistoryView struct {
	ID            int64           `json:"id"`
	EventType     string          `json:"event_type"`
	FromStatus    string          `json:"from_status,omitempty"`
	ToStatus      string          `json:"to_status,omitempty"`
	ActorType     string          `json:"actor_type"`
	ActorID       string          `json:"actor_id,omitempty"`
	ActorRole     string          `json:"actor_role,omitempty"`
	Reason        string          `json:"reason,omitempty"`
	Metadata      json.RawMessage `json:"metadata,omitempty"`
	CorrelationID string          `json:"correlation_id,omitempty"`
	CreatedAt     time.Time       `json:"created_at"`
}

type EvidenceVersionView struct {
	ID                uuid.UUID       `json:"id"`
	Version           int32           `json:"version"`
	OriginalFilename  string          `json:"original_filename"`
	MediaType         string          `json:"media_type"`
	FileSize          int64           `json:"file_size"`
	ContentSHA256     string          `json:"content_sha256"`
	MalwareScanStatus string          `json:"malware_scan_status"`
	MalwareScanEngine string          `json:"malware_scan_engine,omitempty"`
	UploadedBy        string          `json:"uploaded_by"`
	Metadata          json.RawMessage `json:"metadata,omitempty"`
	CreatedAt         time.Time       `json:"created_at"`
}

type EvidenceView struct {
	ID               uuid.UUID             `json:"id"`
	DisputeID        uuid.UUID             `json:"dispute_id"`
	EvidenceCategory string                `json:"evidence_category"`
	CurrentVersion   int32                 `json:"current_version"`
	Locked           bool                  `json:"locked"`
	ReviewStatus     string                `json:"review_status"`
	ReviewedBy       *uuid.UUID            `json:"reviewed_by,omitempty"`
	ReviewedAt       *time.Time            `json:"reviewed_at,omitempty"`
	ReviewNotes      string                `json:"review_notes,omitempty"`
	Status           string                `json:"status"`
	CreatedBy        string                `json:"created_by"`
	Versions         []EvidenceVersionView `json:"versions,omitempty"`
	CreatedAt        time.Time             `json:"created_at"`
	UpdatedAt        time.Time             `json:"updated_at"`
}

type EvidenceAccessResponse struct {
	EvidenceID        uuid.UUID `json:"evidence_id"`
	EvidenceVersionID uuid.UUID `json:"evidence_version_id"`
	Filename          string    `json:"filename"`
	MediaType         string    `json:"media_type"`
	FileSize          int64     `json:"file_size"`
	ContentSHA256     string    `json:"content_sha256"`
	SignedURL         string    `json:"signed_url,omitempty"`
	ExpiresAt         time.Time `json:"expires_at"`
}

type PackageView struct {
	ID                 uuid.UUID       `json:"id"`
	DisputeID          uuid.UUID       `json:"dispute_id"`
	PackageVersion     int32           `json:"package_version"`
	Manifest           json.RawMessage `json:"manifest"`
	ManifestSHA256     string          `json:"manifest_sha256"`
	EvidenceVersionIDs []uuid.UUID     `json:"evidence_version_ids"`
	SummaryStatement   string          `json:"summary_statement,omitempty"`
	Status             string          `json:"status"`
	ApprovalRequestID  *uuid.UUID      `json:"approval_request_id,omitempty"`
	Locked             bool            `json:"locked"`
	CreatedBy          string          `json:"created_by"`
	SubmittedAt        *time.Time      `json:"submitted_at,omitempty"`
	CreatedAt          time.Time       `json:"created_at"`
}

type SubmissionView struct {
	ID                    uuid.UUID       `json:"id"`
	DisputeID             uuid.UUID       `json:"dispute_id"`
	PackageID             uuid.UUID       `json:"package_id"`
	ProviderCode          string          `json:"provider_code"`
	Status                string          `json:"status"`
	ProviderSubmissionRef string          `json:"provider_submission_ref,omitempty"`
	AttemptCount          int32           `json:"attempt_count"`
	MaxAttempts           int32           `json:"max_attempts"`
	ErrorCode             string          `json:"error_code,omitempty"`
	ErrorMessage          string          `json:"error_message,omitempty"`
	ResponseMetadata      json.RawMessage `json:"response_metadata,omitempty"`
	ApprovalRequestID     *uuid.UUID      `json:"approval_request_id,omitempty"`
	SubmittedAt           *time.Time      `json:"submitted_at,omitempty"`
	CreatedAt             time.Time       `json:"created_at"`
	UpdatedAt             time.Time       `json:"updated_at"`
}

type DeadlineView struct {
	ID                 uuid.UUID  `json:"id"`
	DisputeID          uuid.UUID  `json:"dispute_id"`
	DeadlineType       string     `json:"deadline_type"`
	Source             string     `json:"source"`
	DueAt              time.Time  `json:"due_at"`
	SourceTimezone     string     `json:"source_timezone"`
	WarningLeadMinutes int32      `json:"warning_lead_minutes"`
	WarningSentAt      *time.Time `json:"warning_sent_at,omitempty"`
	EscalatedAt        *time.Time `json:"escalated_at,omitempty"`
	ExpiredAt          *time.Time `json:"expired_at,omitempty"`
	Status             string     `json:"status"`
	CreatedAt          time.Time  `json:"created_at"`
}

type AdjustmentView struct {
	ID                    uuid.UUID  `json:"id"`
	DisputeID             uuid.UUID  `json:"dispute_id"`
	AdjustmentType        string     `json:"adjustment_type"`
	Status                string     `json:"status"`
	Source                string     `json:"source"`
	Amount                int64      `json:"amount"`
	Currency              string     `json:"currency"`
	UsesWithheld          bool       `json:"uses_withheld"`
	LedgerTxID            *uuid.UUID `json:"ledger_tx_id,omitempty"`
	RefundID              *uuid.UUID `json:"refund_id,omitempty"`
	ReversesAdjustmentID  *uuid.UUID `json:"reverses_adjustment_id,omitempty"`
	ApprovalRequestID     *uuid.UUID `json:"approval_request_id,omitempty"`
	ProviderAdjustmentRef string     `json:"provider_adjustment_ref,omitempty"`
	FailureCode           string     `json:"failure_code,omitempty"`
	FailureReason         string     `json:"failure_reason,omitempty"`
	ActorID               string     `json:"actor_id,omitempty"`
	CreatedAt             time.Time  `json:"created_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
}

type NoteView struct {
	ID         uuid.UUID `json:"id"`
	DisputeID  uuid.UUID `json:"dispute_id"`
	AuthorID   string    `json:"author_id"`
	AuthorRole string    `json:"author_role,omitempty"`
	Visibility string    `json:"visibility"`
	Body       string    `json:"body"`
	CreatedAt  time.Time `json:"created_at"`
}

type ReconciliationRecordView struct {
	ID                 uuid.UUID       `json:"id"`
	DisputeID          *uuid.UUID      `json:"dispute_id,omitempty"`
	MerchantID         *uuid.UUID      `json:"merchant_id,omitempty"`
	ProviderCode       string          `json:"provider_code"`
	ProviderDisputeRef string          `json:"provider_dispute_ref,omitempty"`
	MismatchType       string          `json:"mismatch_type"`
	Severity           string          `json:"severity"`
	ExpectedState      json.RawMessage `json:"expected_state"`
	ActualState        json.RawMessage `json:"actual_state"`
	Status             string          `json:"status"`
	ResolutionNotes    string          `json:"resolution_notes,omitempty"`
	ResolvedBy         string          `json:"resolved_by,omitempty"`
	ResolvedAt         *time.Time      `json:"resolved_at,omitempty"`
	CreatedAt          time.Time       `json:"created_at"`
}

// ReconciliationReport summarizes an execution of provider-vs-internal dispute reconciliation.
type ReconciliationReport struct {
	ProviderCode       string                     `json:"provider_code"`
	CheckedAt          time.Time                  `json:"checked_at"`
	ProviderItemsSeen  int                        `json:"provider_items_seen"`
	ExceptionsCreated  int                        `json:"exceptions_created"`
	SubmissionLookups  int                        `json:"submission_lookups"`
	Records            []ReconciliationRecordView `json:"records,omitempty"`
}

// OperationalSummary reports aggregated metrics and overdue/unreconciled dispute counts.
type OperationalSummary struct {
	OpenCount            int64            `json:"open_count"`
	UnderReviewCount     int64            `json:"under_review_count"`
	EvidenceRequired     int64            `json:"evidence_required_count"`
	SubmittedCount       int64            `json:"submitted_count"`
	WonCount             int64            `json:"won_count"`
	LostCount            int64            `json:"lost_count"`
	RequiresReconCount   int64            `json:"requires_reconciliation_count"`
	OverdueDeadlines     int64            `json:"overdue_deadlines_count"`
	UpcomingDeadlines24h int64            `json:"upcoming_deadlines_24h_count"`
	StuckSubmissions     int64            `json:"stuck_submissions_count"`
	ByCategory           map[string]int64 `json:"by_category"`
	ByReason             map[string]int64 `json:"by_reason"`
	ByCurrencyMinor      map[string]int64 `json:"disputed_amount_by_currency"`
}

// WorkerTickSummary reports deadline + submission worker progress per cycle.
type WorkerTickSummary struct {
	WarningsSent         int `json:"warnings_sent"`
	DeadlinesEscalated   int `json:"deadlines_escalated"`
	DeadlinesExpired     int `json:"deadlines_expired"`
	SubmissionsProcessed int `json:"submissions_processed"`
	SubmissionsRecovered int `json:"submissions_recovered"`
}

// TransactionResolution contains verified transaction metadata resolved internally from Postgres.
type TransactionResolution struct {
	TargetEntity        string
	MerchantID          uuid.UUID
	CustomerID          *uuid.UUID
	MerchantWalletID    uuid.UUID
	Currency            string
	TotalAmount         int64
	MaxDisputableAmount int64
	ProviderCode        string
	ProviderPaymentRef  string
	PaymentID           *uuid.UUID
	RefundID            *uuid.UUID
	PaymentLinkID       *uuid.UUID
	CheckoutSessionID   *uuid.UUID
	SubscriptionID      *uuid.UUID
	InvoiceID           *uuid.UUID
	BillingCycleID      *uuid.UUID
	EscrowID            *uuid.UUID
	EscrowReleaseID     *uuid.UUID
	EscrowRefundID      *uuid.UUID
	SplitAllocationID   *uuid.UUID
	PayoutID            *uuid.UUID
	ExistingRefundTotal int64
	EscrowStatus        string
	References          []ResolvedEntitySnapshot
}

type ResolvedEntitySnapshot struct {
	EntityType string
	EntityID   uuid.UUID
	Snapshot   json.RawMessage
}

var _ = errors.New
