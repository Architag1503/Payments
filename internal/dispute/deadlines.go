package dispute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// CreateOrUpdateDeadlineTx persists a durable dispute deadline, superseding any older
// active deadline of the same deadline_type when provider updates response dates.
func (s *Service) CreateOrUpdateDeadlineTx(
	ctx context.Context,
	tx pgx.Tx,
	q *walletdb.Queries,
	d walletdb.Dispute,
	deadlineType string,
	source string,
	dueAt time.Time,
	sourceTZ string,
	warningLeadMinutes int32,
	meta map[string]any,
) (walletdb.DisputeDeadline, error) {
	if sourceTZ == "" {
		sourceTZ = "UTC"
	}
	if warningLeadMinutes <= 0 {
		warningLeadMinutes = s.defaultWarningLeadMinutes
	}
	if len(meta) == 0 {
		meta = map[string]any{}
	}
	metaBytes, _ := json.Marshal(meta)

	dl, err := q.CreateDisputeDeadline(ctx, walletdb.CreateDisputeDeadlineParams{
		DisputeID:          d.ID,
		MerchantID:         d.MerchantID,
		DeadlineType:       deadlineType,
		Source:             source,
		DueAt:              dueAt.UTC(),
		SourceTimezone:     sourceTZ,
		WarningLeadMinutes: warningLeadMinutes,
		Status:             "ACTIVE",
		Metadata:           metaBytes,
	})
	if err != nil {
		return walletdb.DisputeDeadline{}, fmt.Errorf("create dispute deadline: %w", err)
	}

	if err := q.SupersedeActiveDeadlines(ctx, walletdb.SupersedeActiveDeadlinesParams{
		SupersededBy: &dl.ID,
		DisputeID:    d.ID,
		DeadlineType: deadlineType,
	}); err != nil {
		return walletdb.DisputeDeadline{}, err
	}

	// Keep dispute's primary deadline synchronized when updating external evidence deadlines
	// or when no primary deadline is set yet.
	if deadlineType == "merchant_evidence" || deadlineType == "provider_response" || deadlineType == "additional_info" || !d.PrimaryDeadlineAt.Valid {
		_, err = tx.Exec(ctx, `
			UPDATE disputes
			SET primary_deadline_at = $2,
			    primary_deadline_source = $3,
			    updated_at = now()
			WHERE id = $1
		`, d.ID, dueAt.UTC(), source)
		if err != nil {
			return walletdb.DisputeDeadline{}, err
		}
	}
	return dl, nil
}

// ListApproachingDeadlines returns non-terminal deadlines due within horizon (or already overdue).
func (s *Service) ListApproachingDeadlines(ctx context.Context, actor Actor, merchantID *uuid.UUID, withinHours int, limit int32) ([]DeadlineView, error) {
	if withinHours <= 0 {
		withinHours = 48
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	var targetMerchant uuid.UUID
	if merchantID != nil && *merchantID != uuid.Nil {
		targetMerchant = *merchantID
	} else if !actor.IsOpsReviewer && !actor.IsPlatformAdmin {
		targetMerchant = actor.UserID
	}
	var items []DeadlineView
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		if targetMerchant != uuid.Nil {
			if _, err := authorizeMerchantScopeTx(ctx, q, actor, targetMerchant, nil, scopeRead); err != nil {
				return err
			}
		} else if !actor.IsOpsReviewer && !actor.IsPlatformAdmin {
			return ErrPermissionDenied
		}
		rows, err := q.ListApproachingDisputeDeadlines(ctx, walletdb.ListApproachingDisputeDeadlinesParams{
			MerchantID: targetMerchant,
			Horizon:    s.nowUTC().Add(time.Duration(withinHours) * time.Hour),
			LimitRows:  limit,
		})
		if err != nil {
			return err
		}
		items = make([]DeadlineView, 0, len(rows))
		for _, r := range rows {
			items = append(items, mapDeadlineView(r))
		}
		return nil
	})
	return items, err
}

// ProcessDueDeadlines claims overdue & warning-eligible durable deadlines with row locking,
// fires outbox notifications, escalates overdue reviews, and transitions missed external evidence
// deadlines to EXPIRED safely after worker downtime.
func (s *Service) ProcessDueDeadlines(ctx context.Context, batchSize int) (WorkerTickSummary, error) {
	if batchSize <= 0 {
		batchSize = 50
	}
	var sum WorkerTickSummary
	now := s.nowUTC()

	// 1. Process warning windows (`due_at - warning_lead_minutes <= now`).
	err := s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		rows, err := tx.Query(ctx, `
			SELECT dd.id
			FROM dispute_deadlines dd
			JOIN disputes d ON d.id = dd.dispute_id
			WHERE dd.status = 'ACTIVE'
			  AND dd.warning_sent_at IS NULL
			  AND dd.due_at > $1
			  AND (dd.due_at - make_interval(mins => dd.warning_lead_minutes)) <= $1
			  AND d.status NOT IN ('CLOSED', 'WON', 'LOST', 'PARTIALLY_WON', 'WITHDRAWN', 'EXPIRED')
			ORDER BY dd.due_at ASC
			FOR UPDATE OF dd SKIP LOCKED
			LIMIT $2
		`, now, batchSize)
		if err != nil {
			return err
		}
		var ids []uuid.UUID
		for rows.Next() {
			var id uuid.UUID
			if scanErr := rows.Scan(&id); scanErr == nil {
				ids = append(ids, id)
			}
		}
		rows.Close()

		for _, id := range ids {
			dl, err := q.LockDisputeDeadlineByID(ctx, id)
			if err != nil {
				continue
			}
			d, err := q.GetDisputeByID(ctx, dl.DisputeID)
			if err != nil {
				continue
			}
			if _, err := tx.Exec(ctx, `
				UPDATE dispute_deadlines
				SET status = 'WARNING_SENT', warning_sent_at = $2, updated_at = now()
				WHERE id = $1
			`, id, now); err != nil {
				return err
			}
			_, _ = appendHistoryTx(ctx, q, d.ID, d.MerchantID, "dispute.deadline.warning", d.Status, d.Status, "system", "deadline_worker", "", "approaching evidence or review deadline", map[string]any{"deadline_id": dl.ID, "due_at": dl.DueAt}, "")
			if err := enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeDeadlineApproaching, d, nil, dl.DeadlineType, "", ""); err != nil {
				return err
			}
			metricDeadlinesTotal.WithLabelValues("warning_sent", dl.DeadlineType).Inc()
			sum.WarningsSent++
		}
		return nil
	})
	if err != nil {
		return sum, fmt.Errorf("process deadline warnings: %w", err)
	}

	// 2. Process expired & escalation-overdue deadlines (`due_at <= now`).
	err = s.store.RunTx(ctx, func(tx pgx.Tx, q *walletdb.Queries) error {
		rows, err := tx.Query(ctx, `
			SELECT dd.id
			FROM dispute_deadlines dd
			JOIN disputes d ON d.id = dd.dispute_id
			WHERE dd.status IN ('ACTIVE', 'WARNING_SENT')
			  AND dd.due_at <= $1
			  AND d.status NOT IN ('CLOSED', 'WON', 'LOST', 'PARTIALLY_WON', 'WITHDRAWN')
			ORDER BY dd.due_at ASC
			FOR UPDATE OF dd SKIP LOCKED
			LIMIT $2
		`, now, batchSize)
		if err != nil {
			return err
		}
		var ids []uuid.UUID
		for rows.Next() {
			var id uuid.UUID
			if scanErr := rows.Scan(&id); scanErr == nil {
				ids = append(ids, id)
			}
		}
		rows.Close()

		for _, id := range ids {
			dl, err := q.LockDisputeDeadlineByID(ctx, id)
			if err != nil {
				continue
			}
			d, err := q.LockDisputeByID(ctx, dl.DisputeID)
			if err != nil {
				continue
			}
			if dl.DeadlineType == "internal_review" || dl.DeadlineType == "internal_escalation" {
				if _, err := tx.Exec(ctx, `
					UPDATE dispute_deadlines
					SET status = 'ESCALATED', escalated_at = $2, updated_at = now()
					WHERE id = $1
				`, dl.ID, now); err != nil {
					return err
				}
				_, _ = appendHistoryTx(ctx, q, d.ID, d.MerchantID, "dispute.deadline.escalated", d.Status, d.Status, "system", "deadline_worker", "", "internal review deadline overdue; escalated", map[string]any{"deadline_id": dl.ID}, "")
				if err := enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeDeadlineEscalated, d, nil, "internal deadline overdue", "", ""); err != nil {
					return err
				}
				metricDeadlinesTotal.WithLabelValues("escalated", dl.DeadlineType).Inc()
				sum.DeadlinesEscalated++
				continue
			}

			// External response or evidence submission deadline expired.
			if _, err := tx.Exec(ctx, `
				UPDATE dispute_deadlines
				SET status = 'EXPIRED', expired_at = $2, updated_at = now()
				WHERE id = $1
			`, dl.ID, now); err != nil {
				return err
			}
			metricDeadlinesTotal.WithLabelValues("expired", dl.DeadlineType).Inc()
			sum.DeadlinesExpired++

			curStatus := Status(d.Status)
			if curStatus != StatusSubmitted && curStatus != StatusProviderReview && curStatus != StatusExpired && !IsOutcomeTerminal(curStatus) {
				if _, err := s.transitionDisputeLockedTx(ctx, q, d, StatusExpired, SourceInternalReview, "system", "deadline_worker", "", "evidence response deadline expired"); err != nil {
					return err
				}
				if err := enqueueDisputeOutboxTx(ctx, q, walletevents.DisputeDeadlineExpired, d, nil, "evidence deadline expired", "", ""); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return sum, fmt.Errorf("process deadline expiries: %w", err)
	}
	return sum, nil
}

func pgTimestampOrNull(t *time.Time) pgtype.Timestamptz {
	if t == nil || t.IsZero() {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: t.UTC(), Valid: true}
}

var _ = errors.New
