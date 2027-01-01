package dispute

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/jackc/pgx/v5"
)

// Canonical normalized internal dispute reason categories.
const (
	ReasonUnauthorized             = "unauthorized_transaction"
	ReasonFraudulent               = "fraudulent_transaction"
	ReasonDuplicate                = "duplicate_transaction"
	ReasonNotRecognized            = "transaction_not_recognized"
	ReasonProductNotReceived       = "product_not_received"
	ReasonProductNotAsDescribed    = "product_not_as_described"
	ReasonIncorrectAmount          = "incorrect_amount"
	ReasonCreditNotProcessed       = "credit_not_processed"
	ReasonCancelledRecurring       = "cancelled_recurring"
	ReasonSubscriptionBilling      = "subscription_billing_dispute"
	ReasonProcessingError          = "processing_error"
	ReasonOther                    = "other"
)

var validReasons = map[string]struct{}{
	ReasonUnauthorized:          {},
	ReasonFraudulent:            {},
	ReasonDuplicate:             {},
	ReasonNotRecognized:         {},
	ReasonProductNotReceived:    {},
	ReasonProductNotAsDescribed: {},
	ReasonIncorrectAmount:       {},
	ReasonCreditNotProcessed:    {},
	ReasonCancelledRecurring:    {},
	ReasonSubscriptionBilling:   {},
	ReasonProcessingError:       {},
	ReasonOther:                 {},
}

// ValidReason reports whether r is one of the 12 canonical normalized dispute reasons.
func ValidReason(r string) bool {
	_, ok := validReasons[strings.ToLower(strings.TrimSpace(r))]
	return ok
}

// ReasonClassification contains normalized reason category, preserved provider metadata,
// and server-assigned priority & severity.
type ReasonClassification struct {
	NormalizedReason   string
	ProviderReasonCode string
	Description        string
	Priority           string
	Severity           string
	SimulatedMapping   bool
}

// DefaultHighValueMinor is a configurable baseline threshold above which dispute priority escalates.
// Used only when classifying new disputes safely via service configuration (never hardcoding card-network rules).
const DefaultHighValueMinor int64 = 100_000_00

// ClassifyReason resolves and validates a dispute's normalized reason, provider code mapping,
// priority, and severity without letting untrusted clients spoof external provider reason codes.
func ClassifyReason(
	ctx context.Context,
	q *walletdb.Queries,
	cat Category,
	providerCode string,
	providerReasonCode string,
	requestedReason string,
	amountMinor int64,
	highValueThreshold int64,
) (ReasonClassification, error) {
	reqNorm := strings.ToLower(strings.TrimSpace(requestedReason))
	provCode := strings.ToLower(strings.TrimSpace(providerCode))
	provReason := strings.TrimSpace(providerReasonCode)

	if cat == CategoryInternalDispute {
		// Prevent clients from arbitrarily attaching an external PSP reason code to an internal dispute.
		if provReason != "" && provReason != "general_dispute" {
			return ReasonClassification{}, fmt.Errorf("%w: internal disputes must use normalized categories, not external provider_reason_code %q", ErrReasonInvalid, provReason)
		}
		if reqNorm == "" {
			reqNorm = ReasonOther
		}
		if !ValidReason(reqNorm) {
			return ReasonClassification{}, fmt.Errorf("%w: unsupported normalized_reason %q", ErrReasonInvalid, requestedReason)
		}
		prio, sev := basePriorityForReason(reqNorm)
		prio = escalatePriorityByAmount(prio, amountMinor, highValueThreshold)
		return ReasonClassification{
			NormalizedReason:   reqNorm,
			ProviderReasonCode: provReason,
			Priority:           prio,
			Severity:           sev,
		}, nil
	}

	// External provider dispute / chargeback: look up authoritative provider_code + provider_reason_code mapping first.
	if q != nil && provReason != "" {
		row, err := q.GetDisputeReasonMapping(ctx, walletdb.GetDisputeReasonMappingParams{
			ProviderCode:       provCode,
			ProviderReasonCode: provReason,
		})
		if err == nil {
			// Reject client-supplied normalized_reason if it conflicts with the mapped provider reason code.
			if reqNorm != "" && reqNorm != row.NormalizedCategory {
				return ReasonClassification{}, fmt.Errorf("%w: normalized_reason %q conflicts with mapped provider reason %q (%s)",
					ErrReasonInvalid, reqNorm, provReason, row.NormalizedCategory)
			}
			prio := escalatePriorityByAmount(row.DefaultPriority, amountMinor, highValueThreshold)
			return ReasonClassification{
				NormalizedReason:   row.NormalizedCategory,
				ProviderReasonCode: provReason,
				Description:        row.Description,
				Priority:           prio,
				Severity:           row.DefaultSeverity,
			}, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return ReasonClassification{}, err
		}
	}

	// Unmapped provider code falls back cleanly to requested reason (if valid) or "other", preserving raw provider_reason_code.
	norm := reqNorm
	if norm == "" {
		norm = ReasonOther
	}
	if !ValidReason(norm) {
		return ReasonClassification{}, fmt.Errorf("%w: unsupported normalized_reason %q", ErrReasonInvalid, requestedReason)
	}
	prio, sev := basePriorityForReason(norm)
	prio = escalatePriorityByAmount(prio, amountMinor, highValueThreshold)
	return ReasonClassification{
		NormalizedReason:   norm,
		ProviderReasonCode: provReason,
		Priority:           prio,
		Severity:           sev,
	}, nil
}

func basePriorityForReason(reason string) (priority, severity string) {
	switch reason {
	case ReasonFraudulent:
		return "critical", "critical"
	case ReasonUnauthorized, ReasonProcessingError:
		return "high", "high"
	case ReasonCreditNotProcessed:
		return "high", "medium"
	case ReasonOther:
		return "low", "low"
	default:
		return "normal", "medium"
	}
}

func escalatePriorityByAmount(prio string, amountMinor, threshold int64) string {
	if threshold <= 0 {
		threshold = DefaultHighValueMinor
	}
	if amountMinor >= threshold {
		switch prio {
		case "low":
			return "normal"
		case "normal":
			return "high"
		case "high":
			return "critical"
		}
	}
	return prio
}
