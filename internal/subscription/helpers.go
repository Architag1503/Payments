package subscription

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/fx"
	"github.com/fiston-user/payments/internal/wallet"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

var (
	reRawPAN       = regexp.MustCompile(`\b\d{13,19}\b`)
	reSensitiveKey = regexp.MustCompile(`(?i)\b(cvv|cvc|card_number|pan|pin|secret_key|private_key)\b`)
)

// rejectRawCredentials blocks accidental persistence of card PANs, CVVs, or raw secrets.
func rejectRawCredentials(val string) error {
	if val == "" {
		return nil
	}
	if reRawPAN.MatchString(val) || reSensitiveKey.MatchString(val) {
		return errors.New("raw card numbers, CVVs, or secret credentials must never be stored")
	}
	return nil
}

func toTimePtr(ts pgtype.Timestamptz) *time.Time {
	if !ts.Valid {
		return nil
	}
	t := ts.Time.UTC()
	return &t
}

func pgTimePtr(t *time.Time) pgtype.Timestamptz {
	if t == nil || t.IsZero() {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: t.UTC(), Valid: true}
}

func pgTime(t time.Time) pgtype.Timestamptz {
	if t.IsZero() {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: t.UTC(), Valid: true}
}

func formatMoney(amount int64, cur string) string {
	s, err := fx.Format(amount, cur)
	if err != nil {
		return fmt.Sprintf("%d %s", amount, cur)
	}
	return s + " " + cur
}

func toPlan(row walletdb.SubscriptionPlan) Plan {
	return Plan{
		ID:                   row.ID,
		MerchantID:           row.MerchantID,
		MerchantWalletID:     row.MerchantWalletID,
		Name:                 row.Name,
		Description:          row.Description,
		Status:               row.Status,
		BillingInterval:      row.BillingInterval,
		IntervalCount:        row.IntervalCount,
		Currency:             row.Currency,
		AmountMinor:          row.AmountMinor,
		FormattedAmount:      formatMoney(row.AmountMinor, row.Currency),
		TrialDays:            row.TrialDays,
		TaxMode:              row.TaxMode,
		TaxConfigRef:         row.TaxConfigRef,
		BillingSettings:      parsePlanSettings(row.BillingSettings),
		ActivePriceVersionID: row.ActivePriceVersionID,
		Version:              row.Version,
		CreatedAt:            row.CreatedAt.UTC(),
		UpdatedAt:            row.UpdatedAt.UTC(),
	}
}

func toPriceVersion(row walletdb.SubscriptionPrice) PriceVersion {
	return PriceVersion{
		ID:              row.ID,
		PlanID:          row.PlanID,
		Version:         row.Version,
		AmountMinor:     row.AmountMinor,
		FormattedAmount: formatMoney(row.AmountMinor, row.Currency),
		Currency:        row.Currency,
		BillingInterval: row.BillingInterval,
		IntervalCount:   row.IntervalCount,
		TrialDays:       row.TrialDays,
		EffectiveFrom:   row.EffectiveFrom.UTC(),
		EffectiveUntil:  toTimePtr(row.EffectiveUntil),
		Status:          row.Status,
		CreatedAt:       row.CreatedAt.UTC(),
	}
}

func toAuthorization(row walletdb.PaymentAuthorization) PaymentAuthorization {
	meta := json.RawMessage(row.Metadata)
	if len(meta) == 0 {
		meta = json.RawMessage(`{}`)
	}
	return PaymentAuthorization{
		ID:                  row.ID,
		MerchantID:          row.MerchantID,
		CustomerID:          row.CustomerID,
		CustomerEmail:       row.CustomerEmail,
		PaymentMethod:       row.PaymentMethod,
		ProviderCode:        row.ProviderCode,
		ProviderTokenRef:    row.ProviderTokenRef,
		WalletID:            row.WalletID,
		Currency:            row.Currency,
		RecurringAuthorized: row.RecurringAuthorized,
		ConsentScope:        row.ConsentScope,
		ConsentGivenAt:      toTimePtr(row.ConsentGivenAt),
		Status:              row.Status,
		ExpiresAt:           toTimePtr(row.ExpiresAt),
		RevokedAt:           toTimePtr(row.RevokedAt),
		Metadata:            meta,
		CreatedAt:           row.CreatedAt.UTC(),
		UpdatedAt:           row.UpdatedAt.UTC(),
	}
}

func toSubscription(row walletdb.Subscription) Subscription {
	return Subscription{
		ID:                       row.ID,
		MerchantID:               row.MerchantID,
		MerchantWalletID:         row.MerchantWalletID,
		CustomerID:               row.CustomerID,
		CustomerEmail:            row.CustomerEmail,
		CustomerName:             row.CustomerName,
		PlanID:                   row.PlanID,
		PriceVersionID:           row.PriceVersionID,
		Status:                   row.Status,
		Currency:                 row.Currency,
		AmountMinor:              row.AmountMinor,
		FormattedAmount:          formatMoney(row.AmountMinor, row.Currency),
		BillingInterval:          row.BillingInterval,
		IntervalCount:            row.IntervalCount,
		BillingAnchorDay:         row.BillingAnchorDay,
		BillingAnchor:            row.BillingAnchor.UTC(),
		CurrentPeriodStart:       row.CurrentPeriodStart.UTC(),
		CurrentPeriodEnd:         row.CurrentPeriodEnd.UTC(),
		NextBillingAt:            toTimePtr(row.NextBillingAt),
		TrialStart:               toTimePtr(row.TrialStart),
		TrialEnd:                 toTimePtr(row.TrialEnd),
		CancelAtPeriodEnd:        row.CancelAtPeriodEnd,
		CancelledAt:              toTimePtr(row.CancelledAt),
		CancellationReason:       row.CancellationReason,
		PausedAt:                 toTimePtr(row.PausedAt),
		PauseReason:              row.PauseReason,
		DefaultAuthorizationID:   row.DefaultAuthorizationID,
		RetryPolicyID:            row.RetryPolicyID,
		CatchupPolicy:            row.CatchupPolicy,
		ProrationPolicy:          row.ProrationPolicy,
		PendingPlanID:            row.PendingPlanID,
		PendingPriceVersionID:    row.PendingPriceVersionID,
		PendingChangeEffectiveAt: toTimePtr(row.PendingChangeEffectiveAt),
		Version:                  row.Version,
		CreatedAt:                row.CreatedAt.UTC(),
		UpdatedAt:                row.UpdatedAt.UTC(),
	}
}

func toSubscriptionEvent(row walletdb.SubscriptionEvent) SubscriptionEvent {
	meta := json.RawMessage(row.Metadata)
	if len(meta) == 0 {
		meta = json.RawMessage(`{}`)
	}
	return SubscriptionEvent{
		ID:             row.ID,
		SubscriptionID: row.SubscriptionID,
		MerchantID:     row.MerchantID,
		EventType:      row.EventType,
		FromStatus:     row.FromStatus,
		ToStatus:       row.ToStatus,
		ActorType:      row.ActorType,
		ActorID:        row.ActorID,
		Reason:         row.Reason,
		Metadata:       meta,
		CorrelationID:  row.CorrelationID,
		CreatedAt:      row.CreatedAt.UTC(),
	}
}

func toBillingCycle(row walletdb.BillingCycle) BillingCycle {
	return BillingCycle{
		ID:               row.ID,
		SubscriptionID:   row.SubscriptionID,
		MerchantID:       row.MerchantID,
		CustomerID:       row.CustomerID,
		CycleKey:         row.CycleKey,
		PeriodStart:      row.PeriodStart.UTC(),
		PeriodEnd:        row.PeriodEnd.UTC(),
		BillingType:      row.BillingType,
		ScheduledAt:      row.ScheduledAt.UTC(),
		Status:           row.Status,
		InvoiceID:        row.InvoiceID,
		PaymentID:        row.PaymentID,
		AttemptCount:     row.AttemptCount,
		MaxAttempts:      row.MaxAttempts,
		NextRetryAt:      toTimePtr(row.NextRetryAt),
		LastErrorClass:   row.LastErrorClass,
		LastErrorMessage: row.LastErrorMessage,
		IdempotencyKey:   row.IdempotencyKey,
		CompletedAt:      toTimePtr(row.CompletedAt),
		CreatedAt:        row.CreatedAt.UTC(),
		UpdatedAt:        row.UpdatedAt.UTC(),
	}
}

func toBillingJob(row walletdb.BillingJob) BillingJob {
	return BillingJob{
		ID:                      row.ID,
		BillingCycleID:          row.BillingCycleID,
		SubscriptionID:          row.SubscriptionID,
		MerchantID:              row.MerchantID,
		Status:                  row.Status,
		AvailableAt:             row.AvailableAt.UTC(),
		LeaseOwner:              row.LeaseOwner,
		LeaseExpiresAt:          toTimePtr(row.LeaseExpiresAt),
		FencingToken:            row.FencingToken,
		Attempts:                row.Attempts,
		LastErrorClassification: row.LastErrorClassification,
		LastError:               row.LastError,
		CreatedAt:               row.CreatedAt.UTC(),
		UpdatedAt:               row.UpdatedAt.UTC(),
	}
}

func toBillingAttempt(row walletdb.BillingAttempt) BillingAttempt {
	return BillingAttempt{
		ID:                    row.ID,
		BillingCycleID:        row.BillingCycleID,
		InvoiceID:             row.InvoiceID,
		PaymentID:             row.PaymentID,
		AttemptNumber:         row.AttemptNumber,
		AuthorizationID:       row.AuthorizationID,
		ProviderCode:          row.ProviderCode,
		ProviderReference:     row.ProviderReference,
		Outcome:               row.Outcome,
		FailureClassification: row.FailureClassification,
		FailureCode:           row.FailureCode,
		FailureReason:         row.FailureReason,
		IdempotencyKey:        row.IdempotencyKey,
		NextRetryAt:           toTimePtr(row.NextRetryAt),
		CreatedAt:             row.CreatedAt.UTC(),
	}
}

func toInvoice(row walletdb.Invoice) Invoice {
	snap := json.RawMessage(row.PlanSnapshot)
	if len(snap) == 0 {
		snap = json.RawMessage(`{}`)
	}
	return Invoice{
		ID:              row.ID,
		MerchantID:      row.MerchantID,
		CustomerID:      row.CustomerID,
		SubscriptionID:  row.SubscriptionID,
		BillingCycleID:  row.BillingCycleID,
		InvoiceNumber:   row.InvoiceNumber,
		Currency:        row.Currency,
		SubtotalMinor:   row.SubtotalMinor,
		DiscountMinor:   row.DiscountMinor,
		TaxMinor:        row.TaxMinor,
		TotalMinor:      row.TotalMinor,
		AmountPaidMinor: row.AmountPaidMinor,
		AmountDueMinor:  row.AmountDueMinor,
		FormattedTotal:  formatMoney(row.TotalMinor, row.Currency),
		Status:          row.Status,
		PlanSnapshot:    snap,
		IssueDate:       row.IssueDate.UTC(),
		DueDate:         row.DueDate.UTC(),
		PeriodStart:     row.PeriodStart.UTC(),
		PeriodEnd:       row.PeriodEnd.UTC(),
		PaidAt:          toTimePtr(row.PaidAt),
		VoidedAt:        toTimePtr(row.VoidedAt),
		VoidReason:      row.VoidReason,
		CreatedAt:       row.CreatedAt.UTC(),
		UpdatedAt:       row.UpdatedAt.UTC(),
	}
}

func toInvoiceLineItem(row walletdb.InvoiceLineItem) InvoiceLineItem {
	meta := json.RawMessage(row.Metadata)
	if len(meta) == 0 {
		meta = json.RawMessage(`{}`)
	}
	return InvoiceLineItem{
		ID:              row.ID,
		InvoiceID:       row.InvoiceID,
		LineType:        row.LineType,
		Description:     row.Description,
		Quantity:        row.Quantity,
		UnitAmountMinor: row.UnitAmountMinor,
		SubtotalMinor:   row.SubtotalMinor,
		DiscountMinor:   row.DiscountMinor,
		TaxMinor:        row.TaxMinor,
		TotalMinor:      row.TotalMinor,
		Currency:        row.Currency,
		PeriodStart:     row.PeriodStart.UTC(),
		PeriodEnd:       row.PeriodEnd.UTC(),
		Metadata:        meta,
		CreatedAt:       row.CreatedAt.UTC(),
	}
}

func toRetryPolicy(row walletdb.RetryPolicy) RetryPolicy {
	return RetryPolicy{
		ID:                  row.ID,
		Name:                row.Name,
		Scope:               row.Scope,
		MerchantID:          row.MerchantID,
		RetryOffsetsSeconds: append([]int32(nil), row.RetryOffsetsSeconds...),
		MaxRetries:          row.MaxRetries,
		GracePeriodSeconds:  row.GracePeriodSeconds,
		FinalAction:         row.FinalAction,
		Version:             row.Version,
	}
}

func recordSubEventTx(
	ctx context.Context,
	q *walletdb.Queries,
	sub walletdb.Subscription,
	eventType, fromStatus, toStatus, actorType, actorID, reason string,
	metadata any,
	corrID string,
) error {
	metaBytes := []byte(`{}`)
	if metadata != nil {
		if b, err := json.Marshal(metadata); err == nil {
			metaBytes = b
		}
	}
	if _, err := q.InsertSubscriptionEvent(ctx, walletdb.InsertSubscriptionEventParams{
		SubscriptionID: sub.ID,
		MerchantID:     sub.MerchantID,
		EventType:      eventType,
		FromStatus:     fromStatus,
		ToStatus:       toStatus,
		ActorType:      actorType,
		ActorID:        actorID,
		Reason:         reason,
		Metadata:       metaBytes,
		CorrelationID:  corrID,
	}); err != nil {
		return err
	}
	return nil
}

func enqueueOutboxTx(ctx context.Context, q *walletdb.Queries, evtType string, aggregate uuid.UUID, payload any) error {
	return wallet.EnqueueOutbox(ctx, q, evtType, aggregate, payload)
}

func encodeCursor(t time.Time, id uuid.UUID) string {
	raw := fmt.Sprintf("%d|%s", t.UTC().UnixNano(), id.String())
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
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
