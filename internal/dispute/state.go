package dispute

import (
	"errors"
	"fmt"
)

// Status represents the server-enforced lifecycle state of a dispute or chargeback.
type Status string

const (
	StatusOpen                    Status = "OPEN"
	StatusUnderReview             Status = "UNDER_REVIEW"
	StatusNeedsInformation        Status = "NEEDS_INFORMATION"
	StatusEvidenceRequired        Status = "EVIDENCE_REQUIRED"
	StatusEvidenceInProgress      Status = "EVIDENCE_IN_PROGRESS"
	StatusReadyForSubmission      Status = "READY_FOR_SUBMISSION"
	StatusSubmissionPending       Status = "SUBMISSION_PENDING"
	StatusSubmitted               Status = "SUBMITTED"
	StatusProviderReview          Status = "PROVIDER_REVIEW"
	StatusCustomerResponsePending Status = "CUSTOMER_RESPONSE_PENDING"
	StatusMerchantResponsePending Status = "MERCHANT_RESPONSE_PENDING"
	StatusWon                     Status = "WON"
	StatusLost                    Status = "LOST"
	StatusPartiallyWon            Status = "PARTIALLY_WON"
	StatusWithdrawn               Status = "WITHDRAWN"
	StatusClosed                  Status = "CLOSED"
	StatusExpired                 Status = "EXPIRED"
	StatusRequiresReconciliation  Status = "REQUIRES_RECONCILIATION"
)

// Category distinguishes internal disputes, provider-managed disputes, and card-network chargebacks.
type Category string

const (
	CategoryInternalDispute Category = "internal_dispute"
	CategoryProviderDispute Category = "provider_dispute"
	CategoryCardChargeback  Category = "card_chargeback"
)

// Outcome classifies the substantive resolution separately from financial settlement.
type Outcome string

const (
	OutcomeNone                    Outcome = ""
	OutcomeWon                     Outcome = "WON"
	OutcomeLost                    Outcome = "LOST"
	OutcomePartiallyWon            Outcome = "PARTIALLY_WON"
	OutcomeWithdrawn               Outcome = "WITHDRAWN"
	OutcomeRefunded                Outcome = "REFUNDED"
	OutcomeResolvedInternally      Outcome = "RESOLVED_INTERNALLY"
	OutcomeClosedWithoutAdjustment Outcome = "CLOSED_WITHOUT_FINANCIAL_ADJUSTMENT"
)

// OutcomeSource identifies whether an outcome came from internal ops, provider API, signed webhook, or reconciliation.
type OutcomeSource string

const (
	SourceInternalReview  OutcomeSource = "internal_review"
	SourceProviderAPI     OutcomeSource = "provider_api"
	SourceProviderWebhook OutcomeSource = "provider_webhook"
	SourceReconciliation  OutcomeSource = "reconciliation"
)

// FinancialStatus tracks settlement & ledger accounting impact separately from workflow status.
type FinancialStatus string

const (
	FinNone         FinancialStatus = "NONE"
	FinWithheld     FinancialStatus = "WITHHELD"
	FinFeeCharged   FinancialStatus = "FEE_CHARGED"
	FinLossSettled  FinancialStatus = "LOSS_SETTLED"
	FinReturnPend   FinancialStatus = "RETURN_PENDING"
	FinReturned     FinancialStatus = "RETURNED"
	FinRefunded     FinancialStatus = "REFUNDED"
	FinReversed     FinancialStatus = "REVERSED"
	FinRequiresRec  FinancialStatus = "REQUIRES_RECONCILIATION"
)

var ErrInvalidTransition = errors.New("invalid dispute status transition")

var allowedTransitions = map[Status][]Status{
	StatusOpen: {
		StatusUnderReview, StatusNeedsInformation, StatusEvidenceRequired, StatusEvidenceInProgress,
		StatusCustomerResponsePending, StatusMerchantResponsePending,
		StatusWithdrawn, StatusClosed, StatusExpired, StatusRequiresReconciliation,
		StatusWon, StatusLost, StatusPartiallyWon,
	},
	StatusUnderReview: {
		StatusNeedsInformation, StatusEvidenceRequired, StatusEvidenceInProgress,
		StatusReadyForSubmission, StatusCustomerResponsePending, StatusMerchantResponsePending,
		StatusWithdrawn, StatusClosed, StatusExpired, StatusRequiresReconciliation,
		StatusWon, StatusLost, StatusPartiallyWon,
	},
	StatusNeedsInformation: {
		StatusUnderReview, StatusEvidenceRequired, StatusEvidenceInProgress,
		StatusCustomerResponsePending, StatusMerchantResponsePending,
		StatusWithdrawn, StatusClosed, StatusExpired, StatusRequiresReconciliation,
		StatusWon, StatusLost, StatusPartiallyWon,
	},
	StatusEvidenceRequired: {
		StatusUnderReview, StatusNeedsInformation, StatusEvidenceInProgress,
		StatusReadyForSubmission, StatusSubmissionPending, StatusMerchantResponsePending,
		StatusWithdrawn, StatusExpired, StatusClosed, StatusRequiresReconciliation,
		StatusWon, StatusLost, StatusPartiallyWon,
	},
	StatusEvidenceInProgress: {
		StatusUnderReview, StatusNeedsInformation, StatusReadyForSubmission,
		StatusSubmissionPending, StatusWithdrawn, StatusExpired, StatusClosed, StatusRequiresReconciliation,
		StatusWon, StatusLost, StatusPartiallyWon,
	},
	StatusReadyForSubmission: {
		StatusEvidenceInProgress, StatusSubmissionPending, StatusSubmitted,
		StatusWithdrawn, StatusExpired, StatusRequiresReconciliation,
		StatusWon, StatusLost, StatusPartiallyWon,
	},
	StatusSubmissionPending: {
		StatusSubmitted, StatusReadyForSubmission, StatusEvidenceInProgress,
		StatusProviderReview, StatusRequiresReconciliation, StatusExpired,
		StatusWon, StatusLost, StatusPartiallyWon,
	},
	StatusSubmitted: {
		StatusProviderReview, StatusNeedsInformation, StatusEvidenceRequired,
		StatusWon, StatusLost, StatusPartiallyWon, StatusWithdrawn, StatusClosed, StatusRequiresReconciliation,
	},
	StatusProviderReview: {
		StatusNeedsInformation, StatusEvidenceRequired, StatusMerchantResponsePending,
		StatusWon, StatusLost, StatusPartiallyWon, StatusWithdrawn, StatusClosed, StatusRequiresReconciliation,
	},
	StatusCustomerResponsePending: {
		StatusUnderReview, StatusNeedsInformation, StatusEvidenceInProgress,
		StatusWithdrawn, StatusClosed, StatusExpired, StatusRequiresReconciliation,
	},
	StatusMerchantResponsePending: {
		StatusUnderReview, StatusNeedsInformation, StatusEvidenceInProgress, StatusReadyForSubmission,
		StatusSubmissionPending, StatusWithdrawn, StatusClosed, StatusExpired, StatusRequiresReconciliation,
	},
	StatusWon: {
		StatusClosed, StatusRequiresReconciliation, StatusPartiallyWon, StatusLost,
	},
	StatusLost: {
		StatusClosed, StatusRequiresReconciliation, StatusWon, StatusPartiallyWon,
	},
	StatusPartiallyWon: {
		StatusClosed, StatusRequiresReconciliation, StatusWon, StatusLost,
	},
	StatusWithdrawn: {
		StatusClosed, StatusRequiresReconciliation,
	},
	StatusExpired: {
		StatusClosed, StatusRequiresReconciliation, StatusReadyForSubmission, StatusSubmissionPending,
	},
	StatusRequiresReconciliation: {
		StatusOpen, StatusUnderReview, StatusEvidenceRequired, StatusSubmitted,
		StatusProviderReview, StatusWon, StatusLost, StatusPartiallyWon, StatusWithdrawn, StatusClosed,
	},
	StatusClosed: {
		StatusUnderReview, // Only permitted for eligible internal dispute reopening via ReopenInternalDispute.
		StatusRequiresReconciliation,
	},
}

// ValidCategory reports whether cat is a supported dispute category.
func ValidCategory(cat Category) bool {
	return cat == CategoryInternalDispute || cat == CategoryProviderDispute || cat == CategoryCardChargeback
}

// IsExternal returns true when the dispute is managed by an upstream provider or card network.
func IsExternal(cat Category) bool {
	return cat == CategoryProviderDispute || cat == CategoryCardChargeback
}

// IsOutcomeTerminal reports whether st represents an outcome state.
func IsOutcomeTerminal(st Status) bool {
	switch st {
	case StatusWon, StatusLost, StatusPartiallyWon, StatusWithdrawn, StatusClosed:
		return true
	default:
		return false
	}
}

// ValidateTransition enforces server-side state machine transitions and outcome provenance.
func ValidateTransition(from, to Status, cat Category, source OutcomeSource, allowsLate bool) error {
	if from == to {
		return nil
	}
	allowed, ok := allowedTransitions[from]
	if !ok {
		return fmt.Errorf("%w: unknown source status %q", ErrInvalidTransition, from)
	}
	matched := false
	for _, s := range allowed {
		if s == to {
			matched = true
			break
		}
	}
	if !matched {
		return fmt.Errorf("%w: cannot transition from %s to %s", ErrInvalidTransition, from, to)
	}

	// Only verified external sources (or reconciliation/provider webhooks) can declare WON/LOST/PARTIALLY_WON
	// for external provider disputes & chargebacks.
	if (to == StatusWon || to == StatusLost || to == StatusPartiallyWon) && IsExternal(cat) {
		if source != SourceProviderAPI && source != SourceProviderWebhook && source != SourceReconciliation {
			return fmt.Errorf("%w: %s cannot transition external dispute %s to %s without verified provider confirmation",
				ErrProviderOutcomeRequired, source, cat, to)
		}
	}

	// Reopening CLOSED disputes is restricted to internal disputes or reconciliation recovery.
	if from == StatusClosed && to == StatusUnderReview && IsExternal(cat) && source != SourceReconciliation {
		return fmt.Errorf("%w: external %s cannot be reopened via internal review workflow", ErrInvalidTransition, cat)
	}

	// EXPIRED -> submission is allowed ONLY when the provider explicitly permits late evidence submission.
	if from == StatusExpired && (to == StatusReadyForSubmission || to == StatusSubmissionPending) && !allowsLate {
		return fmt.Errorf("%w: cannot submit evidence after deadline expiry when provider disallows late submission", ErrDeadlineExpired)
	}

	return nil
}
