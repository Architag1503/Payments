package intelligence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/fiston-user/payments/internal/approval"
	"github.com/fiston-user/payments/internal/transfer/transferevents"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// factSpec describes one normalized perspective of a financial occurrence.
type factSpec struct {
	FactKey             string
	TenantID            uuid.UUID
	ActorRole           string
	AccountID           *uuid.UUID
	CounterpartyID      *uuid.UUID
	SourceType          string
	SourceID            uuid.UUID
	LedgerTransactionID *uuid.UUID
	Status              string // initiated, pending, authorized, completed, failed, reversed, refunded, disputed, held, released
	Direction           string // inflow, outflow, hold, release, fee, neutral
	MetricBucket        string
	AmountMinor         int64
	FeeMinor            int64
	Currency            string
	PaymentMethod       string
	Provider            string
	MCC                 string
	Description         string
	IsSelfTransfer      bool
	ExcludeFromBudget   bool
	OccurredAt          time.Time
	FXQuoteID           *uuid.UUID
	FXRateScaled        *int64
	FXRateCurrency      string
	FXRateSource        string
	FXRateAt            *time.Time
	SourceEventID       *uuid.UUID
	Metadata            json.RawMessage
}

// projectFactsFromSpecs atomically persists normalized facts, categorizes them without
// overwriting user overrides, updates daily/monthly/category rollup tables, and evaluates
// active budgets in the same database transaction.
func (s *Service) projectFactsFromSpecs(ctx context.Context, tx pgx.Tx, q *walletdb.Queries, specs []factSpec, dryRun bool) (inserted int64, skipped int64, err error) {
	if dryRun {
		for _, sp := range specs {
			if sp.TenantID == uuid.Nil || sp.AmountMinor <= 0 {
				continue
			}
			if _, gErr := q.GetAnalyticsFactByKey(ctx, sp.FactKey); errors.Is(gErr, pgx.ErrNoRows) {
				inserted++
			} else if gErr == nil {
				skipped++
			} else {
				return inserted, skipped, gErr
			}
		}
		return inserted, skipped, nil
	}

	budgetTriggers := make(map[string]struct {
		tenantID uuid.UUID
		currency string
		at       time.Time
	})

	for _, sp := range specs {
		if sp.TenantID == uuid.Nil || sp.AmountMinor <= 0 {
			continue
		}
		meta := sp.Metadata
		if len(meta) == 0 {
			meta = json.RawMessage(`{}`)
		}
		// Check existing fact first so state transitions (pending -> completed/failed) update counts accurately.
		var curID uuid.UUID
		var curStatus, curBucket, curDir string
		var curAmt, curFee int64
		var curDate time.Time
		var curCat uuid.NullUUID
		err := tx.QueryRow(ctx, `
			SELECT id, status, metric_bucket, direction, amount_minor, fee_minor, occurred_date_utc, category_id
			FROM analytics_transaction_facts
			WHERE fact_key = $1
			FOR UPDATE`, sp.FactKey).Scan(
			&curID, &curStatus, &curBucket, &curDir, &curAmt, &curFee, &curDate, &curCat,
		)
		if err == nil {
			skipped++
			if shouldTransitionFact(curStatus, sp.Status) {
				if err := s.applyFactStateTransitionTx(ctx, tx, q, curID, curStatus, curDate, curCat, sp); err != nil {
					return inserted, skipped, err
				}
				if sp.Status == "completed" {
					key := sp.TenantID.String() + ":" + sp.Currency
					budgetTriggers[key] = struct {
						tenantID uuid.UUID
						currency string
						at       time.Time
					}{tenantID: sp.TenantID, currency: sp.Currency, at: sp.OccurredAt}
				}
			}
			continue
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return inserted, skipped, err
		}

		// New fact: classify deterministically first.
		var merchID uuid.UUID
		if sp.CounterpartyID != nil {
			merchID = *sp.CounterpartyID
		} else if sp.ActorRole == "merchant" {
			merchID = sp.TenantID
		}
		catID, _, cErr := s.EvaluateAndPersistCategory(ctx, q, SanitizedClassifyInput{
			TenantID:      sp.TenantID,
			MerchantID:    merchID,
			SourceType:    sp.SourceType,
			PaymentMethod: sp.PaymentMethod,
			MCC:           sp.MCC,
			Description:   sp.Description,
			AmountMinor:   sp.AmountMinor,
			Currency:      sp.Currency,
		}, sp.SourceType, sp.SourceID, meta)
		if cErr != nil {
			return inserted, skipped, cErr
		}

		rows, err := q.InsertAnalyticsFactIfAbsent(ctx, walletdb.InsertAnalyticsFactIfAbsentParams{
			FactKey:             sp.FactKey,
			TenantID:            sp.TenantID,
			ActorRole:           sp.ActorRole,
			AccountID:           sp.AccountID,
			CounterpartyID:      sp.CounterpartyID,
			SourceType:          sp.SourceType,
			SourceID:            sp.SourceID,
			LedgerTransactionID: sp.LedgerTransactionID,
			Status:              sp.Status,
			Direction:           sp.Direction,
			MetricBucket:        sp.MetricBucket,
			AmountMinor:         sp.AmountMinor,
			FeeMinor:            sp.FeeMinor,
			Currency:            sp.Currency,
			PaymentMethod:       sp.PaymentMethod,
			Provider:            sp.Provider,
			Mcc:                 sp.MCC,
			Description:         sanitizeDescription(sp.Description),
			CategoryID:          &catID,
			IsSelfTransfer:      sp.IsSelfTransfer,
			ExcludeFromBudget:   sp.ExcludeFromBudget,
			OccurredAt:          sp.OccurredAt.UTC(),
			FXQuoteID:           sp.FXQuoteID,
			FXRateScaled:        pgInt8(sp.FXRateScaled),
			FXRateCurrency:      sp.FXRateCurrency,
			FXRateSource:        sp.FXRateSource,
			FXRateAt:            pgTS(sp.FXRateAt),
			SourceEventID:       sp.SourceEventID,
			Metadata:            meta,
		})
		if err != nil {
			return inserted, skipped, err
		}
		if len(rows) == 0 {
			skipped++
			continue
		}
		inserted++
		metricFactsInserted.WithLabelValues(sp.SourceType, sp.Status).Inc()

		if sp.FXRateScaled != nil && sp.FXRateCurrency != "" && sp.FXRateCurrency != sp.Currency {
			at := sp.OccurredAt.UTC()
			if sp.FXRateAt != nil {
				at = sp.FXRateAt.UTC()
			}
			_ = q.UpsertAnalyticsFXRate(ctx, walletdb.UpsertAnalyticsFXRateParams{
				BaseCurrency:  sp.Currency,
				QuoteCurrency: sp.FXRateCurrency,
				RateScaled:    *sp.FXRateScaled,
				RateSource:    sp.FXRateSource,
				CapturedAt:    at,
			})
		}

		if err := applyMetricDeltaForFact(ctx, q, sp, &catID, 1); err != nil {
			return inserted, skipped, err
		}
		if sp.Status == "completed" {
			key := sp.TenantID.String() + ":" + sp.Currency
			budgetTriggers[key] = struct {
				tenantID uuid.UUID
				currency string
				at       time.Time
			}{tenantID: sp.TenantID, currency: sp.Currency, at: sp.OccurredAt}
		}
	}

	// Re-evaluate matching active budgets synchronously inside tx so outbox alerts commit with facts.
	for _, bt := range budgetTriggers {
		if err := s.evaluateTenantBudgetsTx(ctx, tx, q, bt.tenantID, bt.currency, bt.at); err != nil {
			return inserted, skipped, err
		}
	}
	return inserted, skipped, nil
}

func shouldTransitionFact(curStatus, nextStatus string) bool {
	if curStatus == nextStatus {
		return false
	}
	switch curStatus {
	case "initiated", "pending", "authorized":
		return nextStatus == "completed" || nextStatus == "failed" || nextStatus == "reversed" || nextStatus == "released"
	case "held":
		return nextStatus == "released" || nextStatus == "refunded" || nextStatus == "disputed"
	case "completed":
		return false // terminal for counting; refunds/disputes create dedicated facts instead of mutating original
	default:
		return false
	}
}

func (s *Service) applyFactStateTransitionTx(
	ctx context.Context,
	tx pgx.Tx,
	q *walletdb.Queries,
	factID uuid.UUID,
	oldStatus string,
	oldDate time.Time,
	cat uuid.NullUUID,
	next factSpec,
) error {
	// Revert pending counter from old date bucket.
	oldSpec := next
	oldSpec.Status = oldStatus
	oldSpec.OccurredAt = oldDate
	var catPtr *uuid.UUID
	if cat.Valid {
		c := cat.UUID
		catPtr = &c
	}
	if err := applyMetricDeltaForFact(ctx, q, oldSpec, catPtr, -1); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE analytics_transaction_facts
		SET status = $2,
		    ledger_transaction_id = COALESCE($3, ledger_transaction_id),
		    occurred_at = $4,
		    updated_at = now()
		WHERE id = $1`,
		factID, next.Status, next.LedgerTransactionID, next.OccurredAt.UTC(),
	); err != nil {
		return err
	}
	return applyMetricDeltaForFact(ctx, q, next, catPtr, 1)
}

func applyMetricDeltaForFact(ctx context.Context, q *walletdb.Queries, sp factSpec, catID *uuid.UUID, sign int64) error {
	utcDate := sp.OccurredAt.UTC()
	day := time.Date(utcDate.Year(), utcDate.Month(), utcDate.Day(), 0, 0, 0, 0, time.UTC)
	month := time.Date(utcDate.Year(), utcDate.Month(), 1, 0, 0, 0, 0, time.UTC)

	var inMinor, outMinor, payMinor, refMinor, feeMinor int64
	var trInMinor, trOutMinor, escHold, escRel, payoutMinor, dispDeb, dispRec int64
	var compCnt, failCnt, pendCnt, refCnt, dispCnt int64
	var sample int64

	switch sp.Status {
	case "initiated", "pending", "authorized":
		pendCnt = sign
	case "failed", "reversed":
		failCnt = sign
	case "held":
		if sp.MetricBucket == "escrow_hold" {
			escHold = sign * sp.AmountMinor
		}
	case "released":
		if sp.MetricBucket == "escrow_release" {
			escRel = sign * sp.AmountMinor
		}
	case "disputed":
		dispCnt = sign
	case "completed":
		compCnt = sign
		if sign > 0 {
			sample = sp.AmountMinor
		}
		if sp.FeeMinor > 0 {
			feeMinor += sign * sp.FeeMinor
		}
		switch sp.MetricBucket {
		case "incoming_funds":
			inMinor = sign * sp.AmountMinor
		case "outgoing_funds":
			if !sp.IsSelfTransfer {
				outMinor = sign * sp.AmountMinor
			}
		case "completed_payment":
			payMinor = sign * sp.AmountMinor
			if sp.Direction == "inflow" {
				inMinor = sign * sp.AmountMinor
			} else if !sp.IsSelfTransfer {
				outMinor = sign * sp.AmountMinor
			}
		case "refund":
			refMinor = sign * sp.AmountMinor
			refCnt = sign
			if sp.Direction == "inflow" {
				inMinor = sign * sp.AmountMinor
			} else {
				outMinor = sign * sp.AmountMinor
			}
		case "fee":
			feeMinor += sign * sp.AmountMinor
			outMinor = sign * sp.AmountMinor
		case "wallet_transfer_in":
			trInMinor = sign * sp.AmountMinor
			if !sp.IsSelfTransfer {
				inMinor = sign * sp.AmountMinor
			}
		case "wallet_transfer_out":
			trOutMinor = sign * sp.AmountMinor
			if !sp.IsSelfTransfer {
				outMinor = sign * sp.AmountMinor
			}
		case "payout":
			payoutMinor = sign * sp.AmountMinor
			outMinor = sign * sp.AmountMinor
		case "dispute_debit":
			dispDeb = sign * sp.AmountMinor
			outMinor = sign * sp.AmountMinor
			dispCnt = sign
		case "dispute_recovery":
			dispRec = sign * sp.AmountMinor
			inMinor = sign * sp.AmountMinor
			dispCnt = sign
		}
	}

	if err := q.UpsertDailyMetricDelta(ctx, walletdb.UpsertDailyMetricDeltaParams{
		MetricDate:              pgDate(day),
		TenantID:                sp.TenantID,
		ActorRole:               sp.ActorRole,
		Currency:                sp.Currency,
		IncomingFundsMinor:      inMinor,
		OutgoingFundsMinor:      outMinor,
		CompletedPaymentsMinor:  payMinor,
		RefundsMinor:            refMinor,
		FeesMinor:               feeMinor,
		WalletTransfersInMinor:  trInMinor,
		WalletTransfersOutMinor: trOutMinor,
		EscrowHeldMinor:         escHold,
		EscrowReleasedMinor:     escRel,
		PayoutsMinor:            payoutMinor,
		DisputeDebitsMinor:      dispDeb,
		DisputeRecoveriesMinor:  dispRec,
		CompletedCount:          compCnt,
		FailedCount:             failCnt,
		PendingCount:            pendCnt,
		RefundCount:             refCnt,
		DisputeCount:            dispCnt,
		SampleAmountMinor:       sample,
	}); err != nil {
		return err
	}

	if err := q.UpsertMonthlyMetricDelta(ctx, walletdb.UpsertMonthlyMetricDeltaParams{
		MetricMonth:             pgDate(month),
		TenantID:                sp.TenantID,
		ActorRole:               sp.ActorRole,
		Currency:                sp.Currency,
		IncomingFundsMinor:      inMinor,
		OutgoingFundsMinor:      outMinor,
		CompletedPaymentsMinor:  payMinor,
		RefundsMinor:            refMinor,
		FeesMinor:               feeMinor,
		WalletTransfersInMinor:  trInMinor,
		WalletTransfersOutMinor: trOutMinor,
		EscrowHeldMinor:         escHold,
		EscrowReleasedMinor:     escRel,
		PayoutsMinor:            payoutMinor,
		DisputeDebitsMinor:      dispDeb,
		DisputeRecoveriesMinor:  dispRec,
		CompletedCount:          compCnt,
		FailedCount:             failCnt,
		PendingCount:            pendCnt,
		RefundCount:             refCnt,
		DisputeCount:            dispCnt,
		SampleAmountMinor:       sample,
	}); err != nil {
		return err
	}

	if catID != nil && sp.Status == "completed" && !sp.IsSelfTransfer && (sp.Direction == "outflow" || sp.MetricBucket == "refund") {
		var gross, refOff int64
		if sp.MetricBucket == "refund" {
			refOff = sign * sp.AmountMinor
		} else {
			gross = sign * sp.AmountMinor
		}
		if err := q.UpsertCategorySpendingDelta(ctx, walletdb.UpsertCategorySpendingDeltaParams{
			MetricDate:         pgDate(day),
			TenantID:           sp.TenantID,
			ActorRole:          sp.ActorRole,
			CategoryID:         *catID,
			Currency:           sp.Currency,
			GrossSpendingMinor: gross,
			RefundOffsetMinor:  refOff,
			TxCount:            sign,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) buildFactSpecsFromWalletEvent(ctx context.Context, tx pgx.Tx, eventID uuid.UUID, typ string, occurredAt time.Time, data json.RawMessage) ([]factSpec, error) {
	switch typ {
	case walletevents.DepositCompleted:
		var d walletevents.Deposit
		if err := json.Unmarshal(data, &d); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrMalformedEvent, err)
		}
		accID := d.Wallet.ID
		txID := d.TransactionID
		return []factSpec{{
			FactKey:             "deposit:" + d.TransactionID.String() + ":wallet_owner",
			TenantID:            d.Wallet.OwnerID,
			ActorRole:           "wallet_owner",
			AccountID:           &accID,
			SourceType:          "deposit",
			SourceID:            d.TransactionID,
			LedgerTransactionID: &txID,
			Status:              "completed",
			Direction:           "inflow",
			MetricBucket:        "incoming_funds",
			AmountMinor:         d.Amount,
			Currency:            d.Wallet.Currency,
			Description:         "Wallet deposit",
			ExcludeFromBudget:   true,
			OccurredAt:          occurredAt,
			SourceEventID:       &eventID,
		}}, nil

	case walletevents.TransferCompleted:
		var t walletevents.Transfer
		if err := json.Unmarshal(data, &t); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrMalformedEvent, err)
		}
		isSelf := t.From.OwnerID != uuid.Nil && t.From.OwnerID == t.To.OwnerID
		txID := t.TransactionID
		fromID, toID := t.From.ID, t.To.ID
		var specs []factSpec
		if t.From.OwnerID != uuid.Nil {
			cp := t.To.OwnerID
			specs = append(specs, factSpec{
				FactKey:             "wtransfer:" + t.TransactionID.String() + ":sender",
				TenantID:            t.From.OwnerID,
				ActorRole:           "wallet_owner",
				AccountID:           &fromID,
				CounterpartyID:      &cp,
				SourceType:          "transfer",
				SourceID:            t.TransactionID,
				LedgerTransactionID: &txID,
				Status:              "completed",
				Direction:           "outflow",
				MetricBucket:        "wallet_transfer_out",
				AmountMinor:         t.Amount,
				Currency:            t.From.Currency,
				Description:         "Wallet transfer sent",
				IsSelfTransfer:      isSelf,
				ExcludeFromBudget:   isSelf,
				OccurredAt:          occurredAt,
				SourceEventID:       &eventID,
			})
		}
		if t.To.OwnerID != uuid.Nil {
			cp := t.From.OwnerID
			specs = append(specs, factSpec{
				FactKey:             "wtransfer:" + t.TransactionID.String() + ":receiver",
				TenantID:            t.To.OwnerID,
				ActorRole:           "wallet_owner",
				AccountID:           &toID,
				CounterpartyID:      &cp,
				SourceType:          "transfer",
				SourceID:            t.TransactionID,
				LedgerTransactionID: &txID,
				Status:              "completed",
				Direction:           "inflow",
				MetricBucket:        "wallet_transfer_in",
				AmountMinor:         t.Amount,
				Currency:            t.To.Currency,
				Description:         "Wallet transfer received",
				IsSelfTransfer:      isSelf,
				ExcludeFromBudget:   true,
				OccurredAt:          occurredAt,
				SourceEventID:       &eventID,
			})
		}
		return specs, nil

	case walletevents.ConversionCompleted:
		var c walletevents.Conversion
		if err := json.Unmarshal(data, &c); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrMalformedEvent, err)
		}
		rate := int64(c.Rate)
		txID, qID, fromID := c.TransactionID, c.QuoteID, c.From.ID
		return []factSpec{{
			FactKey:             "fx:" + c.TransactionID.String() + ":owner",
			TenantID:            c.From.OwnerID,
			ActorRole:           "wallet_owner",
			AccountID:           &fromID,
			SourceType:          "fx_conversion",
			SourceID:            c.TransactionID,
			LedgerTransactionID: &txID,
			Status:              "completed",
			Direction:           "neutral",
			MetricBucket:        "fx_conversion",
			AmountMinor:         c.Sold,
			FeeMinor:            c.Fee,
			Currency:            c.From.Currency,
			Description:         "FX conversion to " + c.To.Currency,
			ExcludeFromBudget:   true,
			OccurredAt:          occurredAt,
			FXQuoteID:           &qID,
			FXRateScaled:        &rate,
			FXRateCurrency:      c.To.Currency,
			FXRateSource:        "fx_quote",
			FXRateAt:            &occurredAt,
			SourceEventID:       &eventID,
		}}, nil

	case walletevents.PaymentCreated, walletevents.PaymentSucceeded, walletevents.PaymentRecovered,
		walletevents.PaymentFailed, walletevents.PaymentExpired, walletevents.PaymentCancelled:
		var p walletevents.PaymentEvent
		if err := json.Unmarshal(data, &p); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrMalformedEvent, err)
		}
		status := "pending"
		switch typ {
		case walletevents.PaymentSucceeded, walletevents.PaymentRecovered:
			status = "completed"
		case walletevents.PaymentFailed, walletevents.PaymentExpired, walletevents.PaymentCancelled:
			status = "failed"
		}
		merchSpec := factSpec{
			FactKey:             "payment:" + p.PaymentID.String() + ":merchant",
			TenantID:            p.MerchantID,
			ActorRole:           "merchant",
			CounterpartyID:      p.CustomerID,
			SourceType:          "payment",
			SourceID:            p.PaymentID,
			LedgerTransactionID: p.InternalTransactionID,
			Status:              status,
			Direction:           "inflow",
			MetricBucket:        "completed_payment",
			AmountMinor:         p.Amount,
			Currency:            p.Currency,
			PaymentMethod:       p.PaymentMethod,
			Provider:            p.Provider,
			Description:         "Checkout payment",
			ExcludeFromBudget:   true,
			OccurredAt:          occurredAt,
			SourceEventID:       &eventID,
		}
		specs := []factSpec{merchSpec}
		if status == "completed" && p.CustomerID != nil && *p.CustomerID != uuid.Nil && *p.CustomerID != p.MerchantID {
			cp := p.MerchantID
			specs = append(specs, factSpec{
				FactKey:             "payment:" + p.PaymentID.String() + ":customer",
				TenantID:            *p.CustomerID,
				ActorRole:           "customer",
				CounterpartyID:      &cp,
				SourceType:          "payment",
				SourceID:            p.PaymentID,
				LedgerTransactionID: p.InternalTransactionID,
				Status:              "completed",
				Direction:           "outflow",
				MetricBucket:        "completed_payment",
				AmountMinor:         p.Amount,
				Currency:            p.Currency,
				PaymentMethod:       p.PaymentMethod,
				Provider:            p.Provider,
				Description:         "Merchant checkout purchase",
				ExcludeFromBudget:   false,
				OccurredAt:          occurredAt,
				SourceEventID:       &eventID,
			})
		}
		return specs, nil

	case walletevents.PaymentRefunded:
		var rf walletevents.PaymentRefundEvent
		if err := json.Unmarshal(data, &rf); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrMalformedEvent, err)
		}
		specs := []factSpec{{
			FactKey:           "refund:" + rf.RefundID.String() + ":merchant",
			TenantID:          rf.MerchantID,
			ActorRole:         "merchant",
			CounterpartyID:    rf.CustomerID,
			SourceType:        "payment_refund",
			SourceID:          rf.RefundID,
			Status:            "completed",
			Direction:         "outflow",
			MetricBucket:      "refund",
			AmountMinor:       rf.Amount,
			Currency:          rf.Currency,
			Provider:          rf.ProviderCode,
			Description:       rf.Reason,
			ExcludeFromBudget: true,
			OccurredAt:        occurredAt,
			SourceEventID:     &eventID,
		}}
		if rf.CustomerID != nil && *rf.CustomerID != uuid.Nil && *rf.CustomerID != rf.MerchantID {
			cp := rf.MerchantID
			specs = append(specs, factSpec{
				FactKey:           "refund:" + rf.RefundID.String() + ":customer",
				TenantID:          *rf.CustomerID,
				ActorRole:         "customer",
				CounterpartyID:    &cp,
				SourceType:        "payment_refund",
				SourceID:          rf.RefundID,
				Status:            "completed",
				Direction:         "inflow",
				MetricBucket:      "refund",
				AmountMinor:       rf.Amount,
				Currency:          rf.Currency,
				Provider:          rf.ProviderCode,
				Description:       rf.Reason,
				ExcludeFromBudget: false, // offsets customer category/overall budget spend
				OccurredAt:        occurredAt,
				SourceEventID:     &eventID,
			})
		}
		return specs, nil

	case walletevents.EscrowHeld, walletevents.EscrowReleased, walletevents.EscrowPartiallyReleased,
		walletevents.EscrowRefunded, walletevents.EscrowPartiallyRefunded:
		var e walletevents.EscrowEvent
		if err := json.Unmarshal(data, &e); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrMalformedEvent, err)
		}
		if e.Amount <= 0 {
			return nil, nil
		}
		switch typ {
		case walletevents.EscrowHeld:
			return []factSpec{{
				FactKey:           "escrow_hold:" + e.EscrowID.String() + ":merchant",
				TenantID:          e.MerchantID,
				ActorRole:         "merchant",
				CounterpartyID:    e.CustomerID,
				SourceType:        "escrow_hold",
				SourceID:          e.EscrowID,
				Status:            "held",
				Direction:         "hold",
				MetricBucket:      "escrow_hold",
				AmountMinor:       e.Amount,
				Currency:          e.Currency,
				Description:       "Escrow funds held",
				ExcludeFromBudget: true,
				OccurredAt:        occurredAt,
				SourceEventID:     &eventID,
			}}, nil
		case walletevents.EscrowReleased, walletevents.EscrowPartiallyReleased:
			sid := e.EscrowID
			if e.ReleaseID != nil {
				sid = *e.ReleaseID
			}
			return []factSpec{{
				FactKey:           "escrow_release:" + sid.String() + ":merchant",
				TenantID:          e.MerchantID,
				ActorRole:         "merchant",
				CounterpartyID:    e.CustomerID,
				SourceType:        "escrow_release",
				SourceID:          sid,
				Status:            "released",
				Direction:         "release",
				MetricBucket:      "escrow_release",
				AmountMinor:       e.Amount,
				Currency:          e.Currency,
				Description:       "Escrow funds released",
				ExcludeFromBudget: true,
				OccurredAt:        occurredAt,
				SourceEventID:     &eventID,
			}}, nil
		default:
			sid := e.EscrowID
			if e.RefundID != nil {
				sid = *e.RefundID
			}
			return []factSpec{{
				FactKey:           "escrow_refund:" + sid.String() + ":merchant",
				TenantID:          e.MerchantID,
				ActorRole:         "merchant",
				CounterpartyID:    e.CustomerID,
				SourceType:        "escrow_refund",
				SourceID:          sid,
				Status:            "completed",
				Direction:         "outflow",
				MetricBucket:      "refund",
				AmountMinor:       e.Amount,
				Currency:          e.Currency,
				Description:       "Escrow refund",
				ExcludeFromBudget: true,
				OccurredAt:        occurredAt,
				SourceEventID:     &eventID,
			}}, nil
		}

	case walletevents.PayoutQueued, walletevents.PayoutSucceeded, walletevents.PayoutFailed, walletevents.PayoutReversed:
		var po walletevents.PayoutEvent
		if err := json.Unmarshal(data, &po); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrMalformedEvent, err)
		}
		status := "pending"
		if typ == walletevents.PayoutSucceeded {
			status = "completed"
		} else if typ == walletevents.PayoutFailed {
			status = "failed"
		} else if typ == walletevents.PayoutReversed {
			status = "reversed"
		}
		ben := po.BeneficiaryID
		return []factSpec{{
			FactKey:           "payout:" + po.PayoutID.String() + ":merchant",
			TenantID:          po.MerchantID,
			ActorRole:         "merchant",
			CounterpartyID:    &ben,
			SourceType:        "payout",
			SourceID:          po.PayoutID,
			Status:            status,
			Direction:         "outflow",
			MetricBucket:      "payout",
			AmountMinor:       po.Amount,
			Currency:          po.Currency,
			Provider:          po.ProviderCode,
			Description:       "Beneficiary payout",
			ExcludeFromBudget: true,
			OccurredAt:        occurredAt,
			SourceEventID:     &eventID,
		}}, nil

	case walletevents.DisputeCreated, walletevents.DisputeAdjustmentCompleted:
		var dp walletevents.DisputeEvent
		if err := json.Unmarshal(data, &dp); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrMalformedEvent, err)
		}
		if dp.Amount <= 0 || dp.Currency == "" {
			return nil, nil
		}
		if typ == walletevents.DisputeCreated {
			return []factSpec{{
				FactKey:           "dispute_open:" + dp.DisputeID.String() + ":merchant",
				TenantID:          dp.MerchantID,
				ActorRole:         "merchant",
				CounterpartyID:    dp.CustomerID,
				SourceType:        "dispute",
				SourceID:          dp.DisputeID,
				Status:            "disputed",
				Direction:         "neutral",
				MetricBucket:      "dispute_debit",
				AmountMinor:       dp.Amount,
				Currency:          dp.Currency,
				Provider:          dp.ProviderCode,
				Description:       "Dispute opened: " + dp.NormalizedReason,
				ExcludeFromBudget: true,
				OccurredAt:        occurredAt,
				SourceEventID:     &eventID,
			}}, nil
		}
		if dp.FinancialStatus != "COMPLETED" {
			return nil, nil
		}
		switch dp.AdjustmentType {
		case "FEE_CHARGED":
			return []factSpec{{
				FactKey:           "dispute_adj:" + eventID.String(),
				TenantID:          dp.MerchantID,
				ActorRole:         "merchant",
				SourceType:        "dispute_adjustment",
				SourceID:          dp.DisputeID,
				Status:            "completed",
				Direction:         "fee",
				MetricBucket:      "fee",
				AmountMinor:       dp.Amount,
				FeeMinor:          dp.Amount,
				Currency:          dp.Currency,
				Provider:          dp.ProviderCode,
				Description:       "Dispute fee charged",
				ExcludeFromBudget: true,
				OccurredAt:        occurredAt,
				SourceEventID:     &eventID,
			}}, nil
		case "RETURNED", "REVERSED":
			return []factSpec{{
				FactKey:           "dispute_adj:" + eventID.String(),
				TenantID:          dp.MerchantID,
				ActorRole:         "merchant",
				SourceType:        "dispute_adjustment",
				SourceID:          dp.DisputeID,
				Status:            "completed",
				Direction:         "inflow",
				MetricBucket:      "dispute_recovery",
				AmountMinor:       dp.Amount,
				Currency:          dp.Currency,
				Provider:          dp.ProviderCode,
				Description:       "Dispute funds returned",
				ExcludeFromBudget: true,
				OccurredAt:        occurredAt,
				SourceEventID:     &eventID,
			}}, nil
		default:
			return []factSpec{{
				FactKey:           "dispute_adj:" + eventID.String(),
				TenantID:          dp.MerchantID,
				ActorRole:         "merchant",
				SourceType:        "dispute_adjustment",
				SourceID:          dp.DisputeID,
				Status:            "completed",
				Direction:         "outflow",
				MetricBucket:      "dispute_debit",
				AmountMinor:       dp.Amount,
				Currency:          dp.Currency,
				Provider:          dp.ProviderCode,
				Description:       "Dispute chargeback debit",
				ExcludeFromBudget: true,
				OccurredAt:        occurredAt,
				SourceEventID:     &eventID,
			}}, nil
		}
	}
	return nil, nil
}

func (s *Service) buildFactSpecsFromTransferEvent(ctx context.Context, tx pgx.Tx, eventID uuid.UUID, typ string, occurredAt time.Time, data json.RawMessage) ([]factSpec, error) {
	var tr transferevents.Transfer
	if err := json.Unmarshal(data, &tr); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrMalformedEvent, err)
	}
	status := "pending"
	switch typ {
	case transferevents.Completed:
		status = "completed"
	case transferevents.Failed:
		status = "failed"
	case transferevents.ReviewRequired:
		status = "pending"
	}

	// Look up destination wallet owner cleanly from accounts table in wallet DB to detect self-transfers.
	var toOwner uuid.UUID
	var fromOwner = tr.UserID
	if tr.ToWalletID != uuid.Nil {
		var oid uuid.NullUUID
		if err := tx.QueryRow(ctx, `SELECT owner_id FROM accounts WHERE id = $1`, tr.ToWalletID).Scan(&oid); err == nil && oid.Valid {
			toOwner = oid.UUID
		}
	}
	isSelf := fromOwner != uuid.Nil && fromOwner == toOwner
	fromID, toID := tr.FromWalletID, tr.ToWalletID

	var specs []factSpec
	if fromOwner != uuid.Nil {
		var cp *uuid.UUID
		if toOwner != uuid.Nil {
			cp = &toOwner
		}
		specs = append(specs, factSpec{
			FactKey:           "saga_transfer:" + tr.ID.String() + ":sender",
			TenantID:          fromOwner,
			ActorRole:         "wallet_owner",
			AccountID:         &fromID,
			CounterpartyID:    cp,
			SourceType:        "transfer",
			SourceID:          tr.ID,
			Status:            status,
			Direction:         "outflow",
			MetricBucket:      "wallet_transfer_out",
			AmountMinor:       tr.Amount,
			Currency:          tr.Currency,
			Description:       "Wallet saga transfer sent",
			IsSelfTransfer:    isSelf,
			ExcludeFromBudget: isSelf,
			OccurredAt:        occurredAt,
			SourceEventID:     &eventID,
		})
	}
	if status == "completed" && toOwner != uuid.Nil {
		cp := fromOwner
		specs = append(specs, factSpec{
			FactKey:           "saga_transfer:" + tr.ID.String() + ":receiver",
			TenantID:          toOwner,
			ActorRole:         "wallet_owner",
			AccountID:         &toID,
			CounterpartyID:    &cp,
			SourceType:        "transfer",
			SourceID:          tr.ID,
			Status:            "completed",
			Direction:         "inflow",
			MetricBucket:      "wallet_transfer_in",
			AmountMinor:       tr.Amount,
			Currency:          tr.Currency,
			Description:       "Wallet saga transfer received",
			IsSelfTransfer:    isSelf,
			ExcludeFromBudget: true,
			OccurredAt:        occurredAt,
			SourceEventID:     &eventID,
		})
	}
	return specs, nil
}

func sanitizeDescription(s string) string {
	s = approval.RedactRawPAN(s)
	if len(s) > 240 {
		return s[:240]
	}
	return s
}
