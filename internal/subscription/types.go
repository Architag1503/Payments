// Package subscription implements Milestone 5 Subscription Plans, Recurring
// Billing Calendar Math, Payment Authorizations, Durable Billing Scheduling,
// Immutable Invoices, Retries & Dunning, Proration, and Reporting within Paynest.
package subscription

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/google/uuid"
)

// Subscription lifecycle states.
type SubscriptionStatus string

const (
	StatusIncomplete SubscriptionStatus = "INCOMPLETE"
	StatusTrialing   SubscriptionStatus = "TRIALING"
	StatusActive     SubscriptionStatus = "ACTIVE"
	StatusPastDue    SubscriptionStatus = "PAST_DUE"
	StatusPaused     SubscriptionStatus = "PAUSED"
	StatusCancelled  SubscriptionStatus = "CANCELLED"
	StatusExpired    SubscriptionStatus = "EXPIRED"
	StatusUnpaid     SubscriptionStatus = "UNPAID"
)

var allowedTransitions = map[SubscriptionStatus][]SubscriptionStatus{
	StatusIncomplete: {StatusActive, StatusCancelled, StatusExpired, StatusPastDue},
	StatusTrialing:   {StatusActive, StatusPastDue, StatusPaused, StatusCancelled, StatusExpired},
	StatusActive:     {StatusActive, StatusPastDue, StatusPaused, StatusCancelled, StatusExpired},
	StatusPastDue:    {StatusActive, StatusPaused, StatusCancelled, StatusExpired, StatusUnpaid},
	StatusPaused:     {StatusActive, StatusCancelled, StatusExpired},
	StatusUnpaid:     {StatusActive, StatusCancelled, StatusExpired},
}

// CanBecome reports whether a subscription in s may transition to next.
func (s SubscriptionStatus) CanBecome(next SubscriptionStatus) bool {
	return slices.Contains(allowedTransitions[s], next)
}

// Final reports whether s is a terminal state requiring a fresh subscription.
func (s SubscriptionStatus) Final() bool {
	return s == StatusCancelled || s == StatusExpired
}

// BillingInterval represents supported recurring billing frequencies.
type BillingInterval string

const (
	IntervalDaily        BillingInterval = "daily"
	IntervalWeekly       BillingInterval = "weekly"
	IntervalMonthly      BillingInterval = "monthly"
	IntervalQuarterly    BillingInterval = "quarterly"
	IntervalSemiAnnually BillingInterval = "semi_annually"
	IntervalAnnually     BillingInterval = "annually"
)

// Valid reports whether bi is a supported billing interval.
func (bi BillingInterval) Valid() bool {
	switch bi {
	case IntervalDaily, IntervalWeekly, IntervalMonthly,
		IntervalQuarterly, IntervalSemiAnnually, IntervalAnnually:
		return true
	default:
		return false
	}
}

// CatchupPolicy governs how missed billing cycles are handled after extended downtime.
type CatchupPolicy string

const (
	CatchupSkipMissed   CatchupPolicy = "skip_missed"
	CatchupSingleCharge CatchupPolicy = "charge_single_catchup"
	CatchupChargeAll    CatchupPolicy = "charge_all_missed"
)

func (cp CatchupPolicy) Valid() bool {
	return cp == CatchupSkipMissed || cp == CatchupSingleCharge || cp == CatchupChargeAll
}

// ProrationPolicy governs financial adjustment calculation for mid-cycle plan changes.
type ProrationPolicy string

const (
	ProrationNone      ProrationPolicy = "none"
	ProrationNextCycle ProrationPolicy = "next_cycle"
	ProrationImmediate ProrationPolicy = "immediate"
)

func (pp ProrationPolicy) Valid() bool {
	return pp == ProrationNone || pp == ProrationNextCycle || pp == ProrationImmediate
}

// PlanStatus represents subscription plan availability.
type PlanStatus string

const (
	PlanActive   PlanStatus = "active"
	PlanInactive PlanStatus = "inactive"
	PlanArchived PlanStatus = "archived"
)

// BillingCycleStatus tracks canonical cycle execution states.
type BillingCycleStatus string

const (
	CyclePending          BillingCycleStatus = "PENDING"
	CycleInvoiced         BillingCycleStatus = "INVOICED"
	CycleProcessing       BillingCycleStatus = "PROCESSING"
	CycleRetryScheduled   BillingCycleStatus = "RETRY_SCHEDULED"
	CycleAmbiguousPending BillingCycleStatus = "AMBIGUOUS_PENDING"
	CycleSucceeded        BillingCycleStatus = "SUCCEEDED"
	CycleFailed           BillingCycleStatus = "FAILED"
	CycleCancelled        BillingCycleStatus = "CANCELLED"
	CycleSkipped          BillingCycleStatus = "SKIPPED"
)

// BillingType classifies the origin of a canonical billing cycle.
type BillingType string

const (
	BillingInitial             BillingType = "initial"
	BillingTrialConversion     BillingType = "trial_conversion"
	BillingRecurring           BillingType = "recurring"
	BillingProrationAdjustment BillingType = "proration_adjustment"
	BillingCatchupRecovery     BillingType = "catchup_recovery"
)

// InvoiceStatus represents legal invoice states.
type InvoiceStatus string

const (
	InvoiceDraft         InvoiceStatus = "DRAFT"
	InvoiceOpen          InvoiceStatus = "OPEN"
	InvoicePaid          InvoiceStatus = "PAID"
	InvoiceVoid          InvoiceStatus = "VOID"
	InvoiceUncollectible InvoiceStatus = "UNCOLLECTIBLE"
)

// Domain errors mapped cleanly to Paynest HTTP status conventions.
var (
	ErrPlanNotFound          = fmt.Errorf("subscription plan %w", apperr.ErrNotFound)
	ErrSubscriptionNotFound  = fmt.Errorf("subscription %w", apperr.ErrNotFound)
	ErrAuthorizationNotFound = fmt.Errorf("payment authorization %w", apperr.ErrNotFound)
	ErrInvoiceNotFound       = fmt.Errorf("invoice %w", apperr.ErrNotFound)
	ErrCycleNotFound         = fmt.Errorf("billing cycle %w", apperr.ErrNotFound)
	ErrJobNotFound           = fmt.Errorf("billing job %w", apperr.ErrNotFound)
	ErrPlanInactive          = apperr.NewRule("plan_inactive", "subscription plan is not active")
	ErrDailyNotJustified     = apperr.NewRule("daily_interval_not_justified", "daily billing interval requires billing_settings.daily_justified reason")
	ErrRecurringAuthRequired = apperr.NewRule("recurring_authorization_required", "a verified recurring payment mandate or authorized auto-debit token is required")
	ErrAuthorizationRevoked  = apperr.NewRule("payment_authorization_revoked", "recurring payment authorization has been revoked")
	ErrAuthorizationExpired  = apperr.NewRule("payment_authorization_expired", "recurring payment authorization has expired")
	ErrAuthorizationMismatch = apperr.NewRule("authorization_mismatch", "payment authorization currency, owner, or provider does not match")
	ErrInvalidTransition     = fmt.Errorf("%w: invalid subscription state transition", apperr.ErrConflict)
	ErrDuplicateActiveSub    = fmt.Errorf("%w: customer already has a non-terminal subscription for this plan", apperr.ErrConflict)
	ErrImmutableInvoice      = fmt.Errorf("%w: paid or voided invoices cannot be modified", apperr.ErrConflict)
	ErrInvoiceCannotVoid     = apperr.NewRule("invoice_cannot_void", "paid invoices cannot be voided")
	ErrCycleSettledOrActive  = fmt.Errorf("%w: billing cycle is already settled or awaiting reconciliation", apperr.ErrConflict)
	ErrAmbiguousInProgress   = apperr.NewRule("ambiguous_outcome_in_progress", "previous payment attempt returned an unknown outcome; reconcile before retrying")
	ErrTaxConfigRequired     = apperr.NewRule("tax_configuration_required", "tax configuration must be explicitly provided for non-zero tax mode")
	ErrForbiddenTenant       = fmt.Errorf("%w: tenant access denied", apperr.ErrForbidden)
)

// IsTransientErr reports transient lock/DB contention checks for safe error propagation.
func IsConflictOrNotFound(err error) bool {
	return errors.Is(err, ErrPlanNotFound) || errors.Is(err, ErrSubscriptionNotFound)
}

// PlanBillingSettings stores explicit policy configuration attached to a plan.
type PlanBillingSettings struct {
	DailyJustified   string `json:"daily_justified,omitempty"`
	ProrationPolicy  string `json:"proration_policy,omitempty"`
	CatchupPolicy    string `json:"catchup_policy,omitempty"`
	AllowMidCycle    bool   `json:"allow_mid_cycle,omitempty"`
	TaxRateBps       int32  `json:"tax_rate_bps,omitempty"` // explicit merchant-configured tax basis points when verified
	TaxRuleName      string `json:"tax_rule_name,omitempty"`
	GracePeriodDays  int    `json:"grace_period_days,omitempty"`
	AutoCollectTrial bool   `json:"auto_collect_after_trial,omitempty"`
}

// Plan represents a merchant-managed recurring subscription plan.
type Plan struct {
	ID                   uuid.UUID           `json:"id"`
	MerchantID           uuid.UUID           `json:"merchant_id"`
	MerchantWalletID     uuid.UUID           `json:"merchant_wallet_id"`
	Name                 string              `json:"name"`
	Description          string              `json:"description,omitempty"`
	Status               string              `json:"status"`
	BillingInterval      string              `json:"billing_interval"`
	IntervalCount        int32               `json:"interval_count"`
	Currency             string              `json:"currency"`
	AmountMinor          int64               `json:"amount_minor"`
	FormattedAmount      string              `json:"formatted_amount"`
	TrialDays            int32               `json:"trial_days"`
	TaxMode              string              `json:"tax_mode"`
	TaxConfigRef         string              `json:"tax_config_ref,omitempty"`
	BillingSettings      PlanBillingSettings `json:"billing_settings"`
	ActivePriceVersionID *uuid.UUID          `json:"active_price_version_id,omitempty"`
	Version              int32               `json:"version"`
	CreatedAt            time.Time           `json:"created_at"`
	UpdatedAt            time.Time           `json:"updated_at"`
}

// PriceVersion is an immutable snapshot of plan pricing.
type PriceVersion struct {
	ID              uuid.UUID  `json:"id"`
	PlanID          uuid.UUID  `json:"plan_id"`
	Version         int32      `json:"version"`
	AmountMinor     int64      `json:"amount_minor"`
	FormattedAmount string     `json:"formatted_amount"`
	Currency        string     `json:"currency"`
	BillingInterval string     `json:"billing_interval"`
	IntervalCount   int32      `json:"interval_count"`
	TrialDays       int32      `json:"trial_days"`
	EffectiveFrom   time.Time  `json:"effective_from"`
	EffectiveUntil  *time.Time `json:"effective_until,omitempty"`
	Status          string     `json:"status"`
	CreatedAt       time.Time  `json:"created_at"`
}

// PaymentAuthorization is a safe reference to an authorized recurring method/mandate.
type PaymentAuthorization struct {
	ID                  uuid.UUID       `json:"id"`
	MerchantID          uuid.UUID       `json:"merchant_id"`
	CustomerID          uuid.UUID       `json:"customer_id"`
	CustomerEmail       string          `json:"customer_email,omitempty"`
	PaymentMethod       string          `json:"payment_method"`
	ProviderCode        string          `json:"provider_code,omitempty"`
	ProviderTokenRef    string          `json:"provider_token_ref,omitempty"`
	WalletID            *uuid.UUID      `json:"wallet_id,omitempty"`
	Currency            string          `json:"currency"`
	RecurringAuthorized bool            `json:"recurring_authorized"`
	ConsentScope        string          `json:"consent_scope"`
	ConsentGivenAt      *time.Time      `json:"consent_given_at,omitempty"`
	Status              string          `json:"status"`
	ExpiresAt           *time.Time      `json:"expires_at,omitempty"`
	RevokedAt           *time.Time      `json:"revoked_at,omitempty"`
	Metadata            json.RawMessage `json:"metadata,omitempty"`
	CreatedAt           time.Time       `json:"created_at"`
	UpdatedAt           time.Time       `json:"updated_at"`
}

// Subscription represents a customer's active, trialing, past-due, paused, or historical recurring agreement.
type Subscription struct {
	ID                       uuid.UUID  `json:"id"`
	MerchantID               uuid.UUID  `json:"merchant_id"`
	MerchantWalletID         uuid.UUID  `json:"merchant_wallet_id"`
	CustomerID               uuid.UUID  `json:"customer_id"`
	CustomerEmail            string     `json:"customer_email,omitempty"`
	CustomerName             string     `json:"customer_name,omitempty"`
	PlanID                   uuid.UUID  `json:"plan_id"`
	PriceVersionID           uuid.UUID  `json:"price_version_id"`
	Status                   string     `json:"status"`
	Currency                 string     `json:"currency"`
	AmountMinor              int64      `json:"amount_minor"`
	FormattedAmount          string     `json:"formatted_amount"`
	BillingInterval          string     `json:"billing_interval"`
	IntervalCount            int32      `json:"interval_count"`
	BillingAnchorDay         int32      `json:"billing_anchor_day"`
	BillingAnchor            time.Time  `json:"billing_anchor"`
	CurrentPeriodStart       time.Time  `json:"current_period_start"`
	CurrentPeriodEnd         time.Time  `json:"current_period_end"`
	NextBillingAt            *time.Time `json:"next_billing_at,omitempty"`
	TrialStart               *time.Time `json:"trial_start,omitempty"`
	TrialEnd                 *time.Time `json:"trial_end,omitempty"`
	CancelAtPeriodEnd        bool       `json:"cancel_at_period_end"`
	CancelledAt              *time.Time `json:"cancelled_at,omitempty"`
	CancellationReason       string     `json:"cancellation_reason,omitempty"`
	PausedAt                 *time.Time `json:"paused_at,omitempty"`
	PauseReason              string     `json:"pause_reason,omitempty"`
	DefaultAuthorizationID   uuid.UUID  `json:"default_authorization_id"`
	RetryPolicyID            *uuid.UUID `json:"retry_policy_id,omitempty"`
	CatchupPolicy            string     `json:"catchup_policy"`
	ProrationPolicy          string     `json:"proration_policy"`
	PendingPlanID            *uuid.UUID `json:"pending_plan_id,omitempty"`
	PendingPriceVersionID    *uuid.UUID `json:"pending_price_version_id,omitempty"`
	PendingChangeEffectiveAt *time.Time `json:"pending_change_effective_at,omitempty"`
	Version                  int32      `json:"version"`
	CreatedAt                time.Time  `json:"created_at"`
	UpdatedAt                time.Time  `json:"updated_at"`
}

// SubscriptionEvent is an immutable lifecycle history record.
type SubscriptionEvent struct {
	ID             int64           `json:"id"`
	SubscriptionID uuid.UUID       `json:"subscription_id"`
	MerchantID     uuid.UUID       `json:"merchant_id"`
	EventType      string          `json:"event_type"`
	FromStatus     string          `json:"from_status"`
	ToStatus       string          `json:"to_status"`
	ActorType      string          `json:"actor_type"`
	ActorID        string          `json:"actor_id,omitempty"`
	Reason         string          `json:"reason,omitempty"`
	Metadata       json.RawMessage `json:"metadata,omitempty"`
	CorrelationID  string          `json:"correlation_id,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
}

// BillingCycle represents one canonical recurring billing period or adjustment charge.
type BillingCycle struct {
	ID               uuid.UUID  `json:"id"`
	SubscriptionID   uuid.UUID  `json:"subscription_id"`
	MerchantID       uuid.UUID  `json:"merchant_id"`
	CustomerID       uuid.UUID  `json:"customer_id"`
	CycleKey         string     `json:"cycle_key"`
	PeriodStart      time.Time  `json:"period_start"`
	PeriodEnd        time.Time  `json:"period_end"`
	BillingType      string     `json:"billing_type"`
	ScheduledAt      time.Time  `json:"scheduled_at"`
	Status           string     `json:"status"`
	InvoiceID        *uuid.UUID `json:"invoice_id,omitempty"`
	PaymentID        *uuid.UUID `json:"payment_id,omitempty"`
	AttemptCount     int32      `json:"attempt_count"`
	MaxAttempts      int32      `json:"max_attempts"`
	NextRetryAt      *time.Time `json:"next_retry_at,omitempty"`
	LastErrorClass   string     `json:"last_error_class,omitempty"`
	LastErrorMessage string     `json:"last_error_message,omitempty"`
	IdempotencyKey   string     `json:"idempotency_key"`
	CompletedAt      *time.Time `json:"completed_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// BillingJob tracks durable leased worker state for a BillingCycle.
type BillingJob struct {
	ID                      uuid.UUID  `json:"id"`
	BillingCycleID          uuid.UUID  `json:"billing_cycle_id"`
	SubscriptionID          uuid.UUID  `json:"subscription_id"`
	MerchantID              uuid.UUID  `json:"merchant_id"`
	Status                  string     `json:"status"`
	AvailableAt             time.Time  `json:"available_at"`
	LeaseOwner              string     `json:"lease_owner,omitempty"`
	LeaseExpiresAt          *time.Time `json:"lease_expires_at,omitempty"`
	FencingToken            int64      `json:"fencing_token"`
	Attempts                int32      `json:"attempts"`
	LastErrorClassification string     `json:"last_error_classification,omitempty"`
	LastError               string     `json:"last_error,omitempty"`
	CreatedAt               time.Time  `json:"created_at"`
	UpdatedAt               time.Time  `json:"updated_at"`
}

// BillingAttempt records a single collection attempt on a BillingCycle.
type BillingAttempt struct {
	ID                    uuid.UUID  `json:"id"`
	BillingCycleID        uuid.UUID  `json:"billing_cycle_id"`
	InvoiceID             uuid.UUID  `json:"invoice_id"`
	PaymentID             *uuid.UUID `json:"payment_id,omitempty"`
	AttemptNumber         int32      `json:"attempt_number"`
	AuthorizationID       uuid.UUID  `json:"authorization_id"`
	ProviderCode          string     `json:"provider_code,omitempty"`
	ProviderReference     string     `json:"provider_reference,omitempty"`
	Outcome               string     `json:"outcome"`
	FailureClassification string     `json:"failure_classification,omitempty"`
	FailureCode           string     `json:"failure_code,omitempty"`
	FailureReason         string     `json:"failure_reason,omitempty"`
	IdempotencyKey        string     `json:"idempotency_key,omitempty"`
	NextRetryAt           *time.Time `json:"next_retry_at,omitempty"`
	CreatedAt             time.Time  `json:"created_at"`
}

// Invoice represents an immutable financial billing statement.
type Invoice struct {
	ID              uuid.UUID       `json:"id"`
	MerchantID      uuid.UUID       `json:"merchant_id"`
	CustomerID      uuid.UUID       `json:"customer_id"`
	SubscriptionID  uuid.UUID       `json:"subscription_id"`
	BillingCycleID  uuid.UUID       `json:"billing_cycle_id"`
	InvoiceNumber   string          `json:"invoice_number"`
	Currency        string          `json:"currency"`
	SubtotalMinor   int64           `json:"subtotal_minor"`
	DiscountMinor   int64           `json:"discount_minor"`
	TaxMinor        int64           `json:"tax_minor"`
	TotalMinor      int64           `json:"total_minor"`
	AmountPaidMinor int64           `json:"amount_paid_minor"`
	AmountDueMinor  int64           `json:"amount_due_minor"`
	FormattedTotal  string          `json:"formatted_total"`
	Status          string          `json:"status"`
	PlanSnapshot    json.RawMessage `json:"plan_snapshot"`
	IssueDate       time.Time       `json:"issue_date"`
	DueDate         time.Time       `json:"due_date"`
	PeriodStart     time.Time       `json:"period_start"`
	PeriodEnd       time.Time       `json:"period_end"`
	PaidAt          *time.Time      `json:"paid_at,omitempty"`
	VoidedAt        *time.Time      `json:"voided_at,omitempty"`
	VoidReason      string          `json:"void_reason,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

// InvoiceLineItem is one append-only line item inside an Invoice.
type InvoiceLineItem struct {
	ID              uuid.UUID       `json:"id"`
	InvoiceID       uuid.UUID       `json:"invoice_id"`
	LineType        string          `json:"line_type"`
	Description     string          `json:"description"`
	Quantity        int32           `json:"quantity"`
	UnitAmountMinor int64           `json:"unit_amount_minor"`
	SubtotalMinor   int64           `json:"subtotal_minor"`
	DiscountMinor   int64           `json:"discount_minor"`
	TaxMinor        int64           `json:"tax_minor"`
	TotalMinor      int64           `json:"total_minor"`
	Currency        string          `json:"currency"`
	PeriodStart     time.Time       `json:"period_start"`
	PeriodEnd       time.Time       `json:"period_end"`
	Metadata        json.RawMessage `json:"metadata,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
}

// RetryPolicy defines configurable retry offsets and retry exhaustion behavior.
type RetryPolicy struct {
	ID                  uuid.UUID  `json:"id"`
	Name                string     `json:"name"`
	Scope               string     `json:"scope"`
	MerchantID          *uuid.UUID `json:"merchant_id,omitempty"`
	RetryOffsetsSeconds []int32    `json:"retry_offsets_seconds"`
	MaxRetries          int32      `json:"max_retries"`
	GracePeriodSeconds  int32      `json:"grace_period_seconds"`
	FinalAction         string     `json:"final_action"`
	Version             int32      `json:"version"`
}
