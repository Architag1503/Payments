package subscription

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// PlanSnapshot captures immutable plan pricing and tax terms baked into an invoice.
type PlanSnapshot struct {
	PlanID          uuid.UUID `json:"plan_id"`
	PlanName        string    `json:"plan_name"`
	PriceVersionID  uuid.UUID `json:"price_version_id"`
	PriceVersion    int32     `json:"price_version"`
	BillingInterval string    `json:"billing_interval"`
	IntervalCount   int32     `json:"interval_count"`
	AmountMinor     int64     `json:"amount_minor"`
	Currency        string    `json:"currency"`
	TaxMode         string    `json:"tax_mode"`
	TaxConfigRef    string    `json:"tax_config_ref,omitempty"`
	TaxRateBps      int32     `json:"tax_rate_bps,omitempty"`
}

// CreateOrReuseInvoiceTx creates a canonical immutable invoice for cycle if none exists,
// or reuses the existing invoice on crash recovery (Scenario B guarantee).
func (s *Service) CreateOrReuseInvoiceTx(
	ctx context.Context,
	q *walletdb.Queries,
	sub walletdb.Subscription,
	plan walletdb.SubscriptionPlan,
	cycle walletdb.BillingCycle,
	amountMinor int64,
	lineType string,
	description string,
) (walletdb.Invoice, error) {
	if cycle.InvoiceID != nil && *cycle.InvoiceID != uuid.Nil {
		inv, err := q.GetInvoiceByID(ctx, *cycle.InvoiceID)
		if err == nil {
			metricBillingDuplicatePrevented.WithLabelValues("invoice_reuse").Inc()
			return inv, nil
		}
	}
	if inv, err := q.GetInvoiceByBillingCycle(ctx, cycle.ID); err == nil {
		metricBillingDuplicatePrevented.WithLabelValues("invoice_cycle_unique").Inc()
		return inv, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return walletdb.Invoice{}, err
	}

	seq, err := q.NextInvoiceSequence(ctx, sub.MerchantID)
	if err != nil {
		return walletdb.Invoice{}, fmt.Errorf("allocate invoice sequence: %w", err)
	}
	invNum := fmt.Sprintf("INV-%s-%06d", strings.ToUpper(sub.MerchantID.String()[:8]), seq)

	settings := parsePlanSettings(plan.BillingSettings)
	var priceVer int32 = 1
	if pv, pErr := q.GetSubscriptionPriceByID(ctx, sub.PriceVersionID); pErr == nil {
		priceVer = pv.Version
	}
	snapBytes, _ := json.Marshal(PlanSnapshot{
		PlanID:          plan.ID,
		PlanName:        plan.Name,
		PriceVersionID:  sub.PriceVersionID,
		PriceVersion:    priceVer,
		BillingInterval: sub.BillingInterval,
		IntervalCount:   sub.IntervalCount,
		AmountMinor:     amountMinor,
		Currency:        sub.Currency,
		TaxMode:         plan.TaxMode,
		TaxConfigRef:    plan.TaxConfigRef,
		TaxRateBps:      settings.TaxRateBps,
	})

	taxRes, err := s.tax.CalculateTax(ctx, TaxInput{
		MerchantID:    sub.MerchantID.String(),
		CustomerID:    sub.CustomerID.String(),
		Currency:      sub.Currency,
		SubtotalMinor: amountMinor,
		TaxMode:       plan.TaxMode,
		TaxConfigRef:  plan.TaxConfigRef,
		TaxRateBps:    settings.TaxRateBps,
	})
	if err != nil {
		return walletdb.Invoice{}, err
	}

	total := amountMinor + taxRes.TaxMinor
	now := s.nowUTC()
	invRow, err := q.CreateInvoice(ctx, walletdb.CreateInvoiceParams{
		MerchantID:      sub.MerchantID,
		CustomerID:      sub.CustomerID,
		SubscriptionID:  sub.ID,
		BillingCycleID:  cycle.ID,
		InvoiceNumber:   invNum,
		Currency:        sub.Currency,
		SubtotalMinor:   amountMinor,
		DiscountMinor:   0,
		TaxMinor:        taxRes.TaxMinor,
		TotalMinor:      total,
		AmountPaidMinor: 0,
		AmountDueMinor:  total,
		Status:          string(InvoiceOpen),
		PlanSnapshot:    snapBytes,
		IssueDate:       now,
		DueDate:         now,
		PeriodStart:     cycle.PeriodStart,
		PeriodEnd:       cycle.PeriodEnd,
	})
	if err != nil {
		return walletdb.Invoice{}, fmt.Errorf("create invoice: %w", err)
	}

	if _, err := q.InsertInvoiceLineItem(ctx, walletdb.InsertInvoiceLineItemParams{
		InvoiceID:       invRow.ID,
		LineType:        lineType,
		Description:     description,
		Quantity:        1,
		UnitAmountMinor: amountMinor,
		SubtotalMinor:   amountMinor,
		DiscountMinor:   0,
		TaxMinor:        0,
		TotalMinor:      amountMinor,
		Currency:        sub.Currency,
		PeriodStart:     cycle.PeriodStart,
		PeriodEnd:       cycle.PeriodEnd,
		Metadata:        []byte(`{}`),
	}); err != nil {
		return walletdb.Invoice{}, fmt.Errorf("insert subscription line item: %w", err)
	}

	if taxRes.TaxMinor > 0 {
		if _, err := q.InsertInvoiceLineItem(ctx, walletdb.InsertInvoiceLineItemParams{
			InvoiceID:       invRow.ID,
			LineType:        "tax",
			Description:     fmt.Sprintf("Configured tax (%s)", taxRes.RuleName),
			Quantity:        1,
			UnitAmountMinor: taxRes.TaxMinor,
			SubtotalMinor:   taxRes.TaxMinor,
			DiscountMinor:   0,
			TaxMinor:        0,
			TotalMinor:      taxRes.TaxMinor,
			Currency:        sub.Currency,
			PeriodStart:     cycle.PeriodStart,
			PeriodEnd:       cycle.PeriodEnd,
			Metadata:        []byte(`{}`),
		}); err != nil {
			return walletdb.Invoice{}, fmt.Errorf("insert tax line item: %w", err)
		}
	}

	if err := enqueueOutboxTx(ctx, q, walletevents.InvoiceFinalized, invRow.ID, walletevents.InvoiceEvent{
		InvoiceID:      invRow.ID,
		InvoiceNumber:  invRow.InvoiceNumber,
		SubscriptionID: invRow.SubscriptionID,
		BillingCycleID: invRow.BillingCycleID,
		MerchantID:     invRow.MerchantID,
		CustomerID:     invRow.CustomerID,
		Status:         invRow.Status,
		TotalMinor:     invRow.TotalMinor,
		AmountDueMinor: invRow.AmountDueMinor,
		Currency:       invRow.Currency,
	}); err != nil {
		return walletdb.Invoice{}, err
	}

	metricInvoicesTotal.WithLabelValues(invRow.Status, invRow.Currency).Inc()
	return invRow, nil
}

// GetInvoice retrieves an invoice scoped strictly to merchant owner, customer owner, or ops.
func (s *Service) GetInvoice(ctx context.Context, callerID uuid.UUID, isOps bool, invoiceID uuid.UUID) (Invoice, []InvoiceLineItem, error) {
	row, err := s.q().GetInvoiceByID(ctx, invoiceID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Invoice{}, nil, ErrInvoiceNotFound
	}
	if err != nil {
		return Invoice{}, nil, err
	}
	if !isOps && row.MerchantID != callerID && row.CustomerID != callerID {
		return Invoice{}, nil, ErrInvoiceNotFound
	}
	items, err := s.q().ListInvoiceLineItems(ctx, row.ID)
	if err != nil {
		return Invoice{}, nil, err
	}
	outItems := make([]InvoiceLineItem, len(items))
	for i, it := range items {
		outItems[i] = toInvoiceLineItem(it)
	}
	return toInvoice(row), outItems, nil
}

// ListInvoiceLineItems returns immutable line items for an authorized invoice.
func (s *Service) ListInvoiceLineItems(ctx context.Context, callerID uuid.UUID, isOps bool, invoiceID uuid.UUID) ([]InvoiceLineItem, error) {
	_, items, err := s.GetInvoice(ctx, callerID, isOps, invoiceID)
	return items, err
}

// InvoicesFilter filters merchant or customer invoices cleanly.
type InvoicesFilter struct {
	SubscriptionID *uuid.UUID
	CustomerID     *uuid.UUID
	Status         string
	From           *time.Time
	To             *time.Time
	Cursor         string
	Limit          int
	AsCustomer     bool
}

// ListInvoices returns cursor-paginated invoices strictly isolated to tenant callerID unless ops.
func (s *Service) ListInvoices(ctx context.Context, callerID uuid.UUID, isOps bool, f InvoicesFilter) ([]Invoice, string, error) {
	limit := f.Limit
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	hasCur, cTime, cID, err := decodeCursor(f.Cursor)
	if err != nil {
		var v apperr.ValidationError
		v.Add("cursor", "invalid cursor")
		return nil, "", v.Err()
	}

	var merchID, custID, subID uuid.UUID
	var hasMerch, hasCust, hasSub bool
	if !isOps {
		if f.AsCustomer {
			hasCust = true
			custID = callerID
		} else {
			hasMerch = true
			merchID = callerID
			if f.CustomerID != nil && *f.CustomerID != uuid.Nil {
				hasCust = true
				custID = *f.CustomerID
			}
		}
	} else {
		if f.CustomerID != nil && *f.CustomerID != uuid.Nil {
			hasCust = true
			custID = *f.CustomerID
		}
	}
	if f.SubscriptionID != nil && *f.SubscriptionID != uuid.Nil {
		hasSub = true
		subID = *f.SubscriptionID
	}

	var fromT, toT time.Time
	var hasFrom, hasTo bool
	if f.From != nil {
		hasFrom = true
		fromT = f.From.UTC()
	}
	if f.To != nil {
		hasTo = true
		toT = f.To.UTC()
	}

	rows, err := s.reportsQ().ListInvoices(ctx, walletdb.ListInvoicesParams{
		HasMerchant:     hasMerch,
		MerchantID:      merchID,
		HasCustomer:     hasCust,
		CustomerID:      custID,
		HasSubscription: hasSub,
		SubscriptionID:  subID,
		Status:          strings.ToUpper(strings.TrimSpace(f.Status)),
		HasFrom:         hasFrom,
		FromTime:        fromT,
		HasTo:           hasTo,
		ToTime:          toT,
		HasCursor:       hasCur,
		CursorCreatedAt: cTime,
		CursorID:        cID,
		PageSize:        int32(limit + 1),
	})
	if err != nil {
		return nil, "", err
	}
	var next string
	if len(rows) > limit {
		last := rows[limit-1]
		next = encodeCursor(last.CreatedAt, last.ID)
		rows = rows[:limit]
	}
	out := make([]Invoice, len(rows))
	for i, r := range rows {
		out[i] = toInvoice(r)
	}
	return out, next, nil
}

// VoidInvoice marks an unpaid DRAFT/OPEN/UNCOLLECTIBLE invoice VOID and cancels any pending job.
// PAID invoices can never be voided.
func (s *Service) VoidInvoice(ctx context.Context, merchantID uuid.UUID, isAdmin bool, invoiceID uuid.UUID, reason string) (Invoice, error) {
	now := s.nowUTC()
	if strings.TrimSpace(reason) == "" {
		reason = "voided by merchant/operator"
	}
	var updated walletdb.Invoice
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		cur, err := q.LockInvoiceByID(ctx, invoiceID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrInvoiceNotFound
		}
		if err != nil {
			return err
		}
		if !isAdmin && cur.MerchantID != merchantID {
			return ErrInvoiceNotFound
		}
		if cur.Status == string(InvoicePaid) {
			return ErrInvoiceCannotVoid
		}
		if cur.Status == string(InvoiceVoid) {
			updated = cur
			return nil
		}

		updated, err = q.MarkInvoiceVoid(ctx, walletdb.MarkInvoiceVoidParams{
			VoidedAt:   pgTime(now),
			VoidReason: strings.TrimSpace(reason),
			ID:         cur.ID,
		})
		if err != nil {
			return err
		}

		// Ensure no open billing cycle/job fires on a voided invoice.
		cycle, cErr := q.LockBillingCycleByID(ctx, cur.BillingCycleID)
		if cErr == nil && cycle.Status != string(CycleSucceeded) {
			_, _ = q.UpdateBillingCycleReferences(ctx, walletdb.UpdateBillingCycleReferencesParams{
				Status:           string(CycleCancelled),
				AttemptCount:     cycle.AttemptCount,
				LastErrorClass:   "invoice_voided",
				LastErrorMessage: strings.TrimSpace(reason),
				CompletedAt:      pgTime(now),
				ID:               cycle.ID,
			})
			if job, jErr := q.LockBillingJobByCycleID(ctx, cycle.ID); jErr == nil {
				_, _ = q.ForceBillingJobStatus(ctx, walletdb.ForceBillingJobStatusParams{
					Status:      "CANCELLED",
					AvailableAt: job.AvailableAt,
					BumpFence:   1,
					SetError:    true,
					LastError:   "invoice voided",
					ID:          job.ID,
				})
			}
		}

		metricInvoicesTotal.WithLabelValues(updated.Status, updated.Currency).Inc()
		return enqueueOutboxTx(ctx, q, walletevents.InvoiceVoided, updated.ID, walletevents.InvoiceEvent{
			InvoiceID:      updated.ID,
			InvoiceNumber:  updated.InvoiceNumber,
			SubscriptionID: updated.SubscriptionID,
			BillingCycleID: updated.BillingCycleID,
			MerchantID:     updated.MerchantID,
			CustomerID:     updated.CustomerID,
			Status:         updated.Status,
			TotalMinor:     updated.TotalMinor,
			AmountDueMinor: updated.AmountDueMinor,
			Currency:       updated.Currency,
		})
	})
	if err != nil {
		return Invoice{}, err
	}
	return toInvoice(updated), nil
}
