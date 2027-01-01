package intelligence

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type BackfillRequest struct {
	TenantID     string `json:"tenant_id,omitempty"`
	SourceStream string `json:"source_stream,omitempty"` // all, payments, payment_refunds, transfers_entries, escrow, payouts, dispute_adjustments
	BatchSize    int32  `json:"batch_size,omitempty"`
	DryRun       bool   `json:"dry_run,omitempty"`
}

type streamCursor struct {
	At time.Time `json:"at"`
	ID uuid.UUID `json:"id"`
}

// StartBackfill creates and executes a resumable, bounded-batch, idempotent historical
// backfill job without holding long transactions or locking active payments/transfers.
func (s *Service) StartBackfill(ctx context.Context, actor Actor, req BackfillRequest) (walletdb.AnalyticsBackfillJob, error) {
	var tenantPtr *uuid.UUID
	if strings.TrimSpace(req.TenantID) != "" {
		tid, err := s.ResolveTenantAndAuthorize(ctx, actor, req.TenantID, PermAnalyticsBackfill)
		if err != nil {
			return walletdb.AnalyticsBackfillJob{}, err
		}
		tenantPtr = &tid
	} else if !actor.IsPlatformAdmin {
		return walletdb.AnalyticsBackfillJob{}, ErrPermissionDenied
	}

	stream := strings.ToLower(strings.TrimSpace(req.SourceStream))
	if stream == "" {
		stream = "all"
	}
	switch stream {
	case "all", "payments", "payment_refunds", "transfers_entries", "escrow", "payouts", "dispute_adjustments":
	default:
		var v apperr.ValidationError
		v.Add("source_stream", "must be all, payments, payment_refunds, transfers_entries, escrow, payouts, or dispute_adjustments")
		return walletdb.AnalyticsBackfillJob{}, v.Err()
	}
	batch := req.BatchSize
	if batch <= 0 {
		batch = 200
	}
	if batch > 2000 {
		batch = 2000
	}

	job, err := walletdb.New(s.store.Pool()).CreateBackfillJob(ctx, walletdb.CreateBackfillJobParams{
		RequestedBy:  actor.UserID.String(),
		TenantID:     tenantPtr,
		SourceStream: stream,
		BatchSize:    batch,
		DryRun:       req.DryRun,
	})
	if err != nil {
		return walletdb.AnalyticsBackfillJob{}, err
	}
	return s.RunBackfillJob(ctx, job.ID)
}

// ResumeBackfill resumes a PENDING/FAILED/RUNNING backfill job from its saved keyset cursor_state.
func (s *Service) ResumeBackfill(ctx context.Context, actor Actor, jobID uuid.UUID) (walletdb.AnalyticsBackfillJob, error) {
	if !actor.IsPlatformAdmin {
		return walletdb.AnalyticsBackfillJob{}, ErrPermissionDenied
	}
	return s.RunBackfillJob(ctx, jobID)
}

// GetBackfillJob retrieves a backfill job record.
func (s *Service) GetBackfillJob(ctx context.Context, actor Actor, jobID uuid.UUID) (walletdb.AnalyticsBackfillJob, error) {
	if !actor.IsPlatformAdmin && !actor.IsOpsReviewer {
		return walletdb.AnalyticsBackfillJob{}, ErrPermissionDenied
	}
	row, err := walletdb.New(s.store.Reports()).GetBackfillJob(ctx, jobID)
	if errors.Is(err, pgx.ErrNoRows) {
		return walletdb.AnalyticsBackfillJob{}, ErrBackfillNotFound
	}
	return row, err
}

// ListBackfillJobs lists recent historical backfill runs.
func (s *Service) ListBackfillJobs(ctx context.Context, actor Actor, limit int32) ([]walletdb.AnalyticsBackfillJob, error) {
	if !actor.IsPlatformAdmin && !actor.IsOpsReviewer {
		return nil, ErrPermissionDenied
	}
	if limit <= 0 || limit > MaxPageLimit {
		limit = DefaultPageLimit
	}
	return walletdb.New(s.store.Reports()).ListBackfillJobs(ctx, limit)
}

// RunBackfillJob processes historical records in bounded batches, checkpointing after each batch.
func (s *Service) RunBackfillJob(ctx context.Context, jobID uuid.UUID) (walletdb.AnalyticsBackfillJob, error) {
	q := walletdb.New(s.store.Pool())
	job, err := q.GetBackfillJob(ctx, jobID)
	if errors.Is(err, pgx.ErrNoRows) {
		return walletdb.AnalyticsBackfillJob{}, ErrBackfillNotFound
	}
	if err != nil {
		return walletdb.AnalyticsBackfillJob{}, err
	}
	if job.Status == "COMPLETED" {
		return job, nil
	}

	cursors := make(map[string]streamCursor)
	if len(job.CursorState) > 0 {
		_ = json.Unmarshal(job.CursorState, &cursors)
	}
	started := time.Now().UTC()
	job, err = q.UpdateBackfillJobProgress(ctx, walletdb.UpdateBackfillJobProgressParams{
		Status:                 "RUNNING",
		CursorState:            job.CursorState,
		ScannedCount:           job.ScannedCount,
		InsertedFactsCount:     job.InsertedFactsCount,
		SkippedDuplicatesCount: job.SkippedDuplicatesCount,
		ErrorMessage:           "",
		StartedAt:              pgTSVal(started),
		ID:                     job.ID,
	})
	if err != nil {
		return walletdb.AnalyticsBackfillJob{}, err
	}

	streams := []string{job.SourceStream}
	if job.SourceStream == "all" {
		streams = []string{"payments", "payment_refunds", "transfers_entries", "escrow", "payouts", "dispute_adjustments"}
	}

	for _, st := range streams {
		for {
			cur := cursors[st]
			specs, nextCur, scanned, err := s.fetchHistoricalBatch(ctx, st, job.TenantID, cur, job.BatchSize)
			if err != nil {
				_, _ = q.UpdateBackfillJobProgress(ctx, walletdb.UpdateBackfillJobProgressParams{
					Status:                 "FAILED",
					CursorState:            mustCursorJSON(cursors),
					ScannedCount:           job.ScannedCount,
					InsertedFactsCount:     job.InsertedFactsCount,
					SkippedDuplicatesCount: job.SkippedDuplicatesCount,
					ErrorMessage:           truncateStr(err.Error(), 500),
					ID:                     job.ID,
				})
				return job, err
			}
			if scanned == 0 {
				break
			}
			var ins, skp int64
			if err := s.store.RunTx(ctx, func(tx pgx.Tx, txQ *walletdb.Queries) error {
				var pErr error
				ins, skp, pErr = s.projectFactsFromSpecs(ctx, tx, txQ, specs, job.DryRun)
				return pErr
			}); err != nil {
				_, _ = q.UpdateBackfillJobProgress(ctx, walletdb.UpdateBackfillJobProgressParams{
					Status:                 "FAILED",
					CursorState:            mustCursorJSON(cursors),
					ScannedCount:           job.ScannedCount,
					InsertedFactsCount:     job.InsertedFactsCount,
					SkippedDuplicatesCount: job.SkippedDuplicatesCount,
					ErrorMessage:           truncateStr(err.Error(), 500),
					ID:                     job.ID,
				})
				return job, err
			}

			job.ScannedCount += scanned
			job.InsertedFactsCount += ins
			job.SkippedDuplicatesCount += skp
			cursors[st] = nextCur
			metricBackfillFacts.WithLabelValues("inserted").Add(float64(ins))
			metricBackfillFacts.WithLabelValues("skipped_duplicate").Add(float64(skp))

			job, err = q.UpdateBackfillJobProgress(ctx, walletdb.UpdateBackfillJobProgressParams{
				Status:                 "RUNNING",
				CursorState:            mustCursorJSON(cursors),
				ScannedCount:           job.ScannedCount,
				InsertedFactsCount:     job.InsertedFactsCount,
				SkippedDuplicatesCount: job.SkippedDuplicatesCount,
				ErrorMessage:           "",
				StartedAt:              pgTSVal(started),
				ID:                     job.ID,
			})
			if err != nil {
				return job, err
			}
			if scanned < int64(job.BatchSize) {
				break
			}
		}
	}

	completed := time.Now().UTC()
	return q.UpdateBackfillJobProgress(ctx, walletdb.UpdateBackfillJobProgressParams{
		Status:                 "COMPLETED",
		CursorState:            mustCursorJSON(cursors),
		ScannedCount:           job.ScannedCount,
		InsertedFactsCount:     job.InsertedFactsCount,
		SkippedDuplicatesCount: job.SkippedDuplicatesCount,
		ErrorMessage:           "",
		StartedAt:              pgTSVal(started),
		CompletedAt:            pgTSVal(completed),
		ID:                     job.ID,
	})
}

func (s *Service) fetchHistoricalBatch(ctx context.Context, stream string, tenantID *uuid.UUID, cur streamCursor, limit int32) ([]factSpec, streamCursor, int64, error) {
	rp := s.store.Reports()
	var specs []factSpec
	var scanned int64
	next := cur

	switch stream {
	case "payments":
		rows, err := rp.Query(ctx, `
			SELECT id, merchant_id, customer_id, internal_transaction_id, amount, currency,
			       payment_method, provider, status, coalesce(settled_at, created_at) AS occ_at, created_at
			FROM payments
			WHERE ($1::uuid IS NULL OR merchant_id = $1 OR customer_id = $1)
			  AND (created_at, id) > ($2::timestamptz, $3::uuid)
			ORDER BY created_at ASC, id ASC
			LIMIT $4`, tenantID, cur.At, cur.ID, limit)
		if err != nil {
			return nil, next, 0, err
		}
		defer rows.Close()
		for rows.Next() {
			var id, merchID uuid.UUID
			var custID, txID *uuid.UUID
			var amt int64
			var currency, method, prov, st string
			var occAt, createdAt time.Time
			if err := rows.Scan(&id, &merchID, &custID, &txID, &amt, &currency, &method, &prov, &st, &occAt, &createdAt); err != nil {
				return nil, next, 0, err
			}
			scanned++
			next = streamCursor{At: createdAt, ID: id}
			normStatus := mapPaymentStatus(st)
			specs = append(specs, factSpec{
				FactKey:             "payment:" + id.String() + ":merchant",
				TenantID:            merchID,
				ActorRole:           "merchant",
				CounterpartyID:      custID,
				SourceType:          "payment",
				SourceID:            id,
				LedgerTransactionID: txID,
				Status:              normStatus,
				Direction:           "inflow",
				MetricBucket:        "completed_payment",
				AmountMinor:         amt,
				Currency:            currency,
				PaymentMethod:       method,
				Provider:            prov,
				Description:         "Checkout payment",
				ExcludeFromBudget:   true,
				OccurredAt:          occAt,
			})
			if normStatus == "completed" && custID != nil && *custID != uuid.Nil && *custID != merchID {
				cp := merchID
				specs = append(specs, factSpec{
					FactKey:             "payment:" + id.String() + ":customer",
					TenantID:            *custID,
					ActorRole:           "customer",
					CounterpartyID:      &cp,
					SourceType:          "payment",
					SourceID:            id,
					LedgerTransactionID: txID,
					Status:              "completed",
					Direction:           "outflow",
					MetricBucket:        "completed_payment",
					AmountMinor:         amt,
					Currency:            currency,
					PaymentMethod:       method,
					Provider:            prov,
					Description:         "Merchant checkout purchase",
					ExcludeFromBudget:   false,
					OccurredAt:          occAt,
				})
			}
		}
		return specs, next, scanned, rows.Err()

	case "payment_refunds":
		rows, err := rp.Query(ctx, `
			SELECT pr.id, pr.payment_id, pr.merchant_id, p.customer_id, pr.settle_tx_id, pr.amount, pr.currency,
			       pr.provider_code, pr.reason, pr.status, coalesce(pr.completed_at, pr.created_at), pr.created_at
			FROM payment_refunds pr
			JOIN payments p ON p.id = pr.payment_id
			WHERE ($1::uuid IS NULL OR pr.merchant_id = $1 OR p.customer_id = $1)
			  AND (pr.created_at, pr.id) > ($2::timestamptz, $3::uuid)
			ORDER BY pr.created_at ASC, pr.id ASC
			LIMIT $4`, tenantID, cur.At, cur.ID, limit)
		if err != nil {
			return nil, next, 0, err
		}
		defer rows.Close()
		for rows.Next() {
			var id, payID, merchID uuid.UUID
			var custID, txID *uuid.UUID
			var amt int64
			var currency, prov, reason, st string
			var occAt, createdAt time.Time
			if err := rows.Scan(&id, &payID, &merchID, &custID, &txID, &amt, &currency, &prov, &reason, &st, &occAt, &createdAt); err != nil {
				return nil, next, 0, err
			}
			scanned++
			next = streamCursor{At: createdAt, ID: id}
			if st != "SUCCEEDED" {
				continue
			}
			specs = append(specs, factSpec{
				FactKey:             "refund:" + id.String() + ":merchant",
				TenantID:            merchID,
				ActorRole:           "merchant",
				CounterpartyID:      custID,
				SourceType:          "payment_refund",
				SourceID:            id,
				LedgerTransactionID: txID,
				Status:              "completed",
				Direction:           "outflow",
				MetricBucket:        "refund",
				AmountMinor:         amt,
				Currency:            currency,
				Provider:            prov,
				Description:         reason,
				ExcludeFromBudget:   true,
				OccurredAt:          occAt,
			})
			if custID != nil && *custID != uuid.Nil && *custID != merchID {
				cp := merchID
				specs = append(specs, factSpec{
					FactKey:             "refund:" + id.String() + ":customer",
					TenantID:            *custID,
					ActorRole:           "customer",
					CounterpartyID:      &cp,
					SourceType:          "payment_refund",
					SourceID:            id,
					LedgerTransactionID: txID,
					Status:              "completed",
					Direction:           "inflow",
					MetricBucket:        "refund",
					AmountMinor:         amt,
					Currency:            currency,
					Provider:            prov,
					Description:         reason,
					ExcludeFromBudget:   false,
					OccurredAt:          occAt,
				})
			}
		}
		return specs, next, scanned, rows.Err()

	case "transfers_entries":
		// Backfill direct deposits and direct wallet transfers cleanly from authoritative transactions & entries.
		rows, err := rp.Query(ctx, `
			SELECT t.id, t.description, t.created_at,
			       d_acc.id, d_acc.kind::text, d_acc.owner_id,
			       c_acc.id, c_acc.kind::text, c_acc.owner_id,
			       d.amount, d.currency
			FROM transactions t
			JOIN entries d ON d.transaction_id = t.id AND d.direction = 'debit'
			JOIN accounts d_acc ON d_acc.id = d.account_id
			JOIN entries c ON c.transaction_id = t.id AND c.direction = 'credit' AND c.currency = d.currency
			JOIN accounts c_acc ON c_acc.id = c.account_id
			WHERE t.description IN ('deposit', 'transfer')
			  AND (t.created_at, t.id) > ($1::timestamptz, $2::uuid)
			  AND ($3::uuid IS NULL OR d_acc.owner_id = $3 OR c_acc.owner_id = $3)
			ORDER BY t.created_at ASC, t.id ASC
			LIMIT $4`, cur.At, cur.ID, tenantID, limit)
		if err != nil {
			return nil, next, 0, err
		}
		defer rows.Close()
		for rows.Next() {
			var txID, dAccID, cAccID uuid.UUID
			var desc, dKind, cKind, currency string
			var createdAt time.Time
			var dOwner, cOwner *uuid.UUID
			var amt int64
			if err := rows.Scan(&txID, &desc, &createdAt, &dAccID, &dKind, &dOwner, &cAccID, &cKind, &cOwner, &amt, &currency); err != nil {
				return nil, next, 0, err
			}
			scanned++
			next = streamCursor{At: createdAt, ID: txID}
			if desc == "deposit" && cKind == "wallet" && cOwner != nil {
				acc := cAccID
				tCopy := txID
				specs = append(specs, factSpec{
					FactKey:             "deposit:" + txID.String() + ":wallet_owner",
					TenantID:            *cOwner,
					ActorRole:           "wallet_owner",
					AccountID:           &acc,
					SourceType:          "deposit",
					SourceID:            txID,
					LedgerTransactionID: &tCopy,
					Status:              "completed",
					Direction:           "inflow",
					MetricBucket:        "incoming_funds",
					AmountMinor:         amt,
					Currency:            currency,
					Description:         "Wallet deposit",
					ExcludeFromBudget:   true,
					OccurredAt:          createdAt,
				})
			} else if desc == "transfer" && dKind == "wallet" && cKind == "wallet" {
				isSelf := dOwner != nil && cOwner != nil && *dOwner == *cOwner
				tCopy := txID
				if dOwner != nil {
					acc := dAccID
					specs = append(specs, factSpec{
						FactKey:             "wtransfer:" + txID.String() + ":sender",
						TenantID:            *dOwner,
						ActorRole:           "wallet_owner",
						AccountID:           &acc,
						CounterpartyID:      cOwner,
						SourceType:          "transfer",
						SourceID:            txID,
						LedgerTransactionID: &tCopy,
						Status:              "completed",
						Direction:           "outflow",
						MetricBucket:        "wallet_transfer_out",
						AmountMinor:         amt,
						Currency:            currency,
						Description:         "Wallet transfer sent",
						IsSelfTransfer:      isSelf,
						ExcludeFromBudget:   isSelf,
						OccurredAt:          createdAt,
					})
				}
				if cOwner != nil {
					acc := cAccID
					specs = append(specs, factSpec{
						FactKey:             "wtransfer:" + txID.String() + ":receiver",
						TenantID:            *cOwner,
						ActorRole:           "wallet_owner",
						AccountID:           &acc,
						CounterpartyID:      dOwner,
						SourceType:          "transfer",
						SourceID:            txID,
						LedgerTransactionID: &tCopy,
						Status:              "completed",
						Direction:           "inflow",
						MetricBucket:        "wallet_transfer_in",
						AmountMinor:         amt,
						Currency:            currency,
						Description:         "Wallet transfer received",
						IsSelfTransfer:      isSelf,
						ExcludeFromBudget:   true,
						OccurredAt:          createdAt,
					})
				}
			}
		}
		return specs, next, scanned, rows.Err()

	case "escrow":
		rows, err := rp.Query(ctx, `
			SELECT id, escrow_id, merchant_id, gross_amount, currency, ledger_tx_id, created_at
			FROM escrow_releases
			WHERE ($1::uuid IS NULL OR merchant_id = $1)
			  AND (created_at, id) > ($2::timestamptz, $3::uuid)
			ORDER BY created_at ASC, id ASC
			LIMIT $4`, tenantID, cur.At, cur.ID, limit)
		if err != nil {
			return nil, next, 0, err
		}
		defer rows.Close()
		for rows.Next() {
			var id, escID, merchID uuid.UUID
			var txID *uuid.UUID
			var amt int64
			var currency string
			var createdAt time.Time
			if err := rows.Scan(&id, &escID, &merchID, &amt, &currency, &txID, &createdAt); err != nil {
				return nil, next, 0, err
			}
			scanned++
			next = streamCursor{At: createdAt, ID: id}
			specs = append(specs, factSpec{
				FactKey:             "escrow_release:" + id.String() + ":merchant",
				TenantID:            merchID,
				ActorRole:           "merchant",
				SourceType:          "escrow_release",
				SourceID:            id,
				LedgerTransactionID: txID,
				Status:              "released",
				Direction:           "release",
				MetricBucket:        "escrow_release",
				AmountMinor:         amt,
				Currency:            currency,
				Description:         "Escrow funds released",
				ExcludeFromBudget:   true,
				OccurredAt:          createdAt,
			})
		}
		return specs, next, scanned, rows.Err()

	case "payouts":
		rows, err := rp.Query(ctx, `
			SELECT id, merchant_id, beneficiary_id, amount, currency, provider_code, status,
			       coalesce(settled_at, created_at), created_at
			FROM payout_instructions
			WHERE ($1::uuid IS NULL OR merchant_id = $1)
			  AND (created_at, id) > ($2::timestamptz, $3::uuid)
			ORDER BY created_at ASC, id ASC
			LIMIT $4`, tenantID, cur.At, cur.ID, limit)
		if err != nil {
			return nil, next, 0, err
		}
		defer rows.Close()
		for rows.Next() {
			var id, merchID, benID uuid.UUID
			var amt int64
			var currency, prov, st string
			var occAt, createdAt time.Time
			if err := rows.Scan(&id, &merchID, &benID, &amt, &currency, &prov, &st, &occAt, &createdAt); err != nil {
				return nil, next, 0, err
			}
			scanned++
			next = streamCursor{At: createdAt, ID: id}
			normSt := "pending"
			switch st {
			case "SUCCEEDED":
				normSt = "completed"
			case "FAILED":
				normSt = "failed"
			case "REVERSED":
				normSt = "reversed"
			}
			specs = append(specs, factSpec{
				FactKey:           "payout:" + id.String() + ":merchant",
				TenantID:          merchID,
				ActorRole:         "merchant",
				CounterpartyID:    &benID,
				SourceType:        "payout",
				SourceID:          id,
				Status:            normSt,
				Direction:         "outflow",
				MetricBucket:      "payout",
				AmountMinor:       amt,
				Currency:          currency,
				Provider:          prov,
				Description:       "Beneficiary payout",
				ExcludeFromBudget: true,
				OccurredAt:        occAt,
			})
		}
		return specs, next, scanned, rows.Err()

	case "dispute_adjustments":
		rows, err := rp.Query(ctx, `
			SELECT id, dispute_id, merchant_id, adjustment_type, amount, currency, ledger_tx_id, status, created_at
			FROM dispute_financial_adjustments
			WHERE ($1::uuid IS NULL OR merchant_id = $1)
			  AND (created_at, id) > ($2::timestamptz, $3::uuid)
			ORDER BY created_at ASC, id ASC
			LIMIT $4`, tenantID, cur.At, cur.ID, limit)
		if err != nil {
			return nil, next, 0, err
		}
		defer rows.Close()
		for rows.Next() {
			var id, dispID, merchID uuid.UUID
			var txID *uuid.UUID
			var adjType, currency, st string
			var amt int64
			var createdAt time.Time
			if err := rows.Scan(&id, &dispID, &merchID, &adjType, &amt, &currency, &txID, &st, &createdAt); err != nil {
				return nil, next, 0, err
			}
			scanned++
			next = streamCursor{At: createdAt, ID: id}
			if st != "COMPLETED" {
				continue
			}
			dir, bucket := "outflow", "dispute_debit"
			if adjType == "FEE_CHARGED" {
				dir, bucket = "fee", "fee"
			} else if adjType == "RETURNED" || adjType == "REVERSED" {
				dir, bucket = "inflow", "dispute_recovery"
			}
			specs = append(specs, factSpec{
				FactKey:             "dispute_adj_row:" + id.String(),
				TenantID:            merchID,
				ActorRole:           "merchant",
				SourceType:          "dispute_adjustment",
				SourceID:            dispID,
				LedgerTransactionID: txID,
				Status:              "completed",
				Direction:           dir,
				MetricBucket:        bucket,
				AmountMinor:         amt,
				Currency:            currency,
				Description:         "Dispute financial adjustment (" + adjType + ")",
				ExcludeFromBudget:   true,
				OccurredAt:          createdAt,
			})
		}
		return specs, next, scanned, rows.Err()
	}
	return nil, next, 0, nil
}

func mapPaymentStatus(st string) string {
	switch st {
	case "SUCCEEDED":
		return "completed"
	case "FAILED", "EXPIRED", "CANCELLED":
		return "failed"
	default:
		return "pending"
	}
}

func mustCursorJSON(m map[string]streamCursor) json.RawMessage {
	b, _ := json.Marshal(m)
	return b
}
