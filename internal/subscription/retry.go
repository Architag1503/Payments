package subscription

import (
	"slices"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/provider"
)

// RetryDecision encodes whether a failed billing attempt is eligible for dunning retries,
// must wait for upstream reconciliation, or failed permanently due to invalid/revoked auth.
type RetryDecision struct {
	FailureClassification string
	Retryable             bool
	RequiresReconcile     bool
	ShouldPause           bool
	NextRetryAt           *time.Time
	NotifyEvent           string
	Reason                string
}

// DefaultRetryPolicy returns standard fallback dunning intervals (1d, 3d, 5d; max 3 retries).
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{
		Name:                "default-dunning-schedule",
		Scope:               "platform_default",
		RetryOffsetsSeconds: []int32{86400, 259200, 432000},
		MaxRetries:          3,
		GracePeriodSeconds:  777600,
		FinalAction:         "mark_unpaid",
		Version:             1,
	}
}

var nonRetryableCustomerAuthCodes = []string{
	"revoked_mandate",
	"expired_payment_method",
	"missing_authorization",
	"authorization_revoked",
	"authorization_expired",
	"recurring_authorization_required",
	"invalid_mandate",
}

// EvaluateRetryDecision classifies a failed or timed-out recurring payment attempt against policy.
// attemptNumber is 1-based (initial billing attempt = 1; Retry 1 = attempt 2, etc.).
func EvaluateRetryDecision(
	now time.Time,
	policy RetryPolicy,
	attemptNumber int,
	failureClass provider.FailureClass,
	outcome provider.AttemptOutcome,
	failureCode string,
	failureReason string,
) RetryDecision {
	code := strings.ToLower(strings.TrimSpace(failureCode))

	// Ambiguous outcomes MUST be reconciled before another charge is ever attempted.
	if outcome == provider.OutcomeUnknownTimeout || code == "ambiguous_outcome" {
		checkAt := now.UTC().Add(30 * time.Second)
		return RetryDecision{
			FailureClassification: "unknown_payment_outcome",
			Retryable:             false,
			RequiresReconcile:     true,
			NextRetryAt:           &checkAt,
			Reason:                "upstream provider outcome unknown; verify status or await webhook before retry",
		}
	}

	// Permanent mandate/card expiry or invalid request never burn automated retry attempts.
	if slices.Contains(nonRetryableCustomerAuthCodes, code) || failureClass == provider.FailureInvalidRequest {
		cls := code
		if cls == "" {
			cls = string(failureClass)
		}
		if cls == "" {
			cls = "invalid_mandate"
		}
		return RetryDecision{
			FailureClassification: cls,
			Retryable:             false,
			RequiresReconcile:     false,
			Reason:                failureReason,
		}
	}

	cls := normalizeBillingFailureClass(code, failureClass)
	retriesUsed := attemptNumber - 1
	if retriesUsed < int(policy.MaxRetries) && retriesUsed >= 0 {
		var offsetSec int32
		if len(policy.RetryOffsetsSeconds) > 0 {
			idx := retriesUsed
			if idx >= len(policy.RetryOffsetsSeconds) {
				idx = len(policy.RetryOffsetsSeconds) - 1
			}
			offsetSec = policy.RetryOffsetsSeconds[idx]
		}
		if offsetSec <= 0 {
			offsetSec = 86400
		}
		next := now.UTC().Add(time.Duration(offsetSec) * time.Second)
		return RetryDecision{
			FailureClassification: cls,
			Retryable:             true,
			NextRetryAt:           &next,
			Reason:                failureReason,
		}
	}

	return RetryDecision{
		FailureClassification: cls,
		Retryable:             false,
		Reason:                "retry policy exhausted: " + failureReason,
	}
}

func normalizeBillingFailureClass(code string, class provider.FailureClass) string {
	switch {
	case strings.Contains(code, "insufficient_funds"):
		return "insufficient_funds"
	case strings.Contains(code, "expired"):
		return "expired_payment_method"
	case strings.Contains(code, "revoked") || strings.Contains(code, "mandate"):
		return "revoked_mandate"
	case class != "":
		return string(class)
	case code != "":
		return code
	default:
		return "payment_failed"
	}
}
