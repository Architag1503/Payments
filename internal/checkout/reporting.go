package checkout

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/fx"
	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/wallet"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/fiston-user/payments/internal/wallet/walletevents"
	"github.com/google/uuid"
)

// PaymentsFilter filters merchant payments and exports.
type PaymentsFilter struct {
	Status        string
	Currency      string
	PaymentMethod string
	PaymentLinkID *uuid.UUID
	From          *time.Time
	To            *time.Time
	Cursor        string
	Limit         int
}

// PaymentsPage contains filtered, paginated merchant payment records.
type PaymentsPage struct {
	Payments   []Payment `json:"payments"`
	NextCursor string    `json:"next_cursor,omitempty"`
}

// ListMerchantPayments runs filtered paginated queries on the isolated reports pool.
func (s *Service) ListMerchantPayments(ctx context.Context, merchantID uuid.UUID, f PaymentsFilter) (PaymentsPage, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	hasCursor, curTime, curID, err := decodeTimeUUIDCursor(f.Cursor)
	if err != nil {
		var v apperr.ValidationError
		v.Add("cursor", "invalid cursor")
		return PaymentsPage{}, v.Err()
	}
	var linkID uuid.UUID
	var hasLink bool
	if f.PaymentLinkID != nil && *f.PaymentLinkID != uuid.Nil {
		linkID = *f.PaymentLinkID
		hasLink = true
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

	rows, err := s.reportsQ().ListMerchantPayments(ctx, walletdb.ListMerchantPaymentsParams{
		MerchantID:      merchantID,
		Status:          strings.ToUpper(strings.TrimSpace(f.Status)),
		Currency:        strings.ToUpper(strings.TrimSpace(f.Currency)),
		PaymentMethod:   strings.ToLower(strings.TrimSpace(f.PaymentMethod)),
		HasLinkFilter:   hasLink,
		PaymentLinkID:   linkID,
		HasFrom:         hasFrom,
		FromTime:        fromT,
		HasTo:           hasTo,
		ToTime:          toT,
		HasCursor:       hasCursor,
		CursorCreatedAt: curTime,
		CursorID:        curID,
		PageSize:        int32(limit + 1),
	})
	if err != nil {
		return PaymentsPage{}, fmt.Errorf("list merchant payments: %w", err)
	}
	var next string
	if len(rows) > limit {
		last := rows[limit-1]
		next = encodeTimeUUIDCursor(last.CreatedAt, last.ID)
		rows = rows[:limit]
	}
	out := make([]Payment, len(rows))
	for i, r := range rows {
		out[i] = toPayment(r)
	}
	return PaymentsPage{Payments: out, NextCursor: next}, nil
}

// CurrencySummary aggregates minor-unit totals in a single currency (never mixing currencies).
type CurrencySummary struct {
	Currency              string `json:"currency"`
	SucceededVolume       int64  `json:"succeeded_volume"`
	FormattedSucceededVol string `json:"formatted_succeeded_volume"`
	SucceededCount        int64  `json:"succeeded_count"`
	FailedCount           int64  `json:"failed_count"`
	OpenCount             int64  `json:"open_count"`
}

// MethodBreakdown breaks down merchant volume by payment method and currency.
type MethodBreakdown struct {
	PaymentMethod         string `json:"payment_method"`
	Currency              string `json:"currency"`
	SucceededVolume       int64  `json:"succeeded_volume"`
	FormattedSucceededVol string `json:"formatted_succeeded_volume"`
	SucceededCount        int64  `json:"succeeded_count"`
	FailedCount           int64  `json:"failed_count"`
}

// DailyVolume tracks settled volume per UTC day per currency.
type DailyVolume struct {
	Day            time.Time `json:"day"`
	Currency       string    `json:"currency"`
	TotalVolume    int64     `json:"total_volume"`
	FormattedTotal string    `json:"formatted_total"`
	PaymentCount   int64     `json:"payment_count"`
}

// AnalyticsReport is the complete SQL-aggregated merchant financial summary.
type AnalyticsReport struct {
	MerchantID  uuid.UUID                            `json:"merchant_id"`
	From        *time.Time                           `json:"from,omitempty"`
	To          *time.Time                           `json:"to,omitempty"`
	Counts      walletdb.GetMerchantPaymentCountsRow `json:"payment_counts"`
	Links       walletdb.GetMerchantLinkCountsRow    `json:"link_counts"`
	Currencies  []CurrencySummary                    `json:"currencies"`
	ByMethod    []MethodBreakdown                    `json:"by_method"`
	DailySeries []DailyVolume                        `json:"daily_series"`
}

// GetMerchantAnalytics runs PostgreSQL aggregations across payments and payment_links
// using the isolated reports connection pool.
func (s *Service) GetMerchantAnalytics(ctx context.Context, merchantID uuid.UUID, from, to *time.Time) (AnalyticsReport, error) {
	var hasFrom, hasTo bool
	var fromT, toT time.Time
	if from != nil {
		hasFrom = true
		fromT = from.UTC()
	}
	if to != nil {
		hasTo = true
		toT = to.UTC()
	}
	rq := s.reportsQ()

	counts, err := rq.GetMerchantPaymentCounts(ctx, walletdb.GetMerchantPaymentCountsParams{
		MerchantID: merchantID, HasFrom: hasFrom, FromTime: fromT, HasTo: hasTo, ToTime: toT,
	})
	if err != nil {
		return AnalyticsReport{}, fmt.Errorf("payment counts: %w", err)
	}
	links, err := rq.GetMerchantLinkCounts(ctx, merchantID)
	if err != nil {
		return AnalyticsReport{}, fmt.Errorf("link counts: %w", err)
	}
	currRows, err := rq.GetMerchantCurrencySummary(ctx, walletdb.GetMerchantCurrencySummaryParams{
		MerchantID: merchantID, HasFrom: hasFrom, FromTime: fromT, HasTo: hasTo, ToTime: toT,
	})
	if err != nil {
		return AnalyticsReport{}, fmt.Errorf("currency summary: %w", err)
	}
	methodRows, err := rq.GetMerchantMethodBreakdown(ctx, walletdb.GetMerchantMethodBreakdownParams{
		MerchantID: merchantID, HasFrom: hasFrom, FromTime: fromT, HasTo: hasTo, ToTime: toT,
	})
	if err != nil {
		return AnalyticsReport{}, fmt.Errorf("method breakdown: %w", err)
	}
	dailyRows, err := rq.GetMerchantDailyVolume(ctx, walletdb.GetMerchantDailyVolumeParams{
		MerchantID: merchantID, HasFrom: hasFrom, FromTime: fromT, HasTo: hasTo, ToTime: toT,
	})
	if err != nil {
		return AnalyticsReport{}, fmt.Errorf("daily volume: %w", err)
	}

	currencies := make([]CurrencySummary, len(currRows))
	for i, c := range currRows {
		currencies[i] = CurrencySummary{
			Currency:              c.Currency,
			SucceededVolume:       c.SucceededVolume,
			FormattedSucceededVol: formatMinor(c.SucceededVolume, c.Currency),
			SucceededCount:        c.SucceededCount,
			FailedCount:           c.FailedCount,
			OpenCount:             c.OpenCount,
		}
	}
	methods := make([]MethodBreakdown, len(methodRows))
	for i, m := range methodRows {
		methods[i] = MethodBreakdown{
			PaymentMethod:         m.PaymentMethod,
			Currency:              m.Currency,
			SucceededVolume:       m.SucceededVolume,
			FormattedSucceededVol: formatMinor(m.SucceededVolume, m.Currency),
			SucceededCount:        m.SucceededCount,
			FailedCount:           m.FailedCount,
		}
	}
	daily := make([]DailyVolume, len(dailyRows))
	for i, d := range dailyRows {
		daily[i] = DailyVolume{
			Day:            d.Day,
			Currency:       d.Currency,
			TotalVolume:    d.TotalVolume,
			FormattedTotal: formatMinor(d.TotalVolume, d.Currency),
			PaymentCount:   d.PaymentCount,
		}
	}

	return AnalyticsReport{
		MerchantID:  merchantID,
		From:        from,
		To:          to,
		Counts:      counts,
		Links:       links,
		Currencies:  currencies,
		ByMethod:    methods,
		DailySeries: daily,
	}, nil
}

// ExportPaymentsCSV streams merchant payment records safely as CSV with spreadsheet formula defense.
func (s *Service) ExportPaymentsCSV(ctx context.Context, w io.Writer, merchantID uuid.UUID, f PaymentsFilter) error {
	f.Limit = 100
	cw := csv.NewWriter(w)
	if err := cw.Write([]string{
		"payment_id", "payment_link_id", "status", "amount", "currency",
		"payment_method", "provider", "provider_reference",
		"internal_transaction_id", "created_at", "settled_at",
	}); err != nil {
		return err
	}
	for {
		page, err := s.ListMerchantPayments(ctx, merchantID, f)
		if err != nil {
			return err
		}
		for _, p := range page.Payments {
			amt, err := fx.Format(p.Amount, p.Currency)
			if err != nil {
				amt = fmt.Sprintf("%d", p.Amount)
			}
			txStr := ""
			if p.InternalTransactionID != nil {
				txStr = p.InternalTransactionID.String()
			}
			settledStr := ""
			if p.SettledAt != nil {
				settledStr = p.SettledAt.UTC().Format(time.RFC3339)
			}
			linkStr := ""
			if p.PaymentLinkID != uuid.Nil {
				linkStr = p.PaymentLinkID.String()
			}
			if err := cw.Write([]string{
				p.ID.String(),
				linkStr,
				p.Status,
				amt,
				p.Currency,
				p.PaymentMethod,
				p.Provider,
				csvCell(p.ProviderReference),
				txStr,
				p.CreatedAt.UTC().Format(time.RFC3339),
				settledStr,
			}); err != nil {
				return err
			}
		}
		if page.NextCursor == "" {
			break
		}
		f.Cursor = page.NextCursor
	}
	cw.Flush()
	return cw.Error()
}

func csvCell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

// ExpirationJob expires overdue active payment links, overdue open checkout
// sessions, and reconciles/expires stale open payments beyond staleTimeout.
func (s *Service) ExpirationJob(logger *slog.Logger) func(context.Context) (any, error) {
	return func(ctx context.Context) (any, error) {
		summary := map[string]int{
			"expired_links":    0,
			"expired_sessions": 0,
			"expired_payments": 0,
			"settled_stale":    0,
		}
		err := s.store.InTx(ctx, func(q *walletdb.Queries) error {
			links, err := q.ExpireDuePaymentLinks(ctx)
			if err != nil {
				return err
			}
			summary["expired_links"] = len(links)
			for _, l := range links {
				_ = wallet.EnqueueOutbox(ctx, q, walletevents.PaymentLinkExpired, l.ID, walletevents.PaymentLinkEvent{
					PaymentLinkID: l.ID,
					PublicID:      l.PublicID,
					MerchantID:    l.MerchantID,
					Status:        string(LinkExpired),
				})
			}
			sessions, err := q.ExpireDueCheckoutSessions(ctx)
			if err != nil {
				return err
			}
			summary["expired_sessions"] = len(sessions)
			return nil
		})
		if err != nil {
			return summary, err
		}

		// Reconcile any PROCESSING payments with ambiguous/unknown upstream attempts first.
		if recCount, recErr := s.ReconcileAmbiguousPayments(ctx); recErr == nil && recCount > 0 {
			summary["ambiguous_resolved"] = recCount
		}

		// Inspect stale open external payments (outside DB locks while checking provider).
		staleRows, err := s.q().ListStaleOpenPayments(ctx, walletdb.ListStaleOpenPaymentsParams{
			OlderThan: time.Now().UTC().Add(-s.staleTimeout),
			BatchSize: 50,
		})
		if err != nil {
			return summary, err
		}
		for _, p := range staleRows {
			if p.Provider != "wallet" && p.ProviderReference != "" {
				if prov, ok := s.providers.Get(p.Provider); ok {
					st, fetchErr := prov.FetchPayment(ctx, p.ProviderReference)
					if fetchErr == nil && st.Status == provider.StatusSucceeded {
						if _, verErr := s.VerifyPayment(ctx, p.ID, "", "system_job", "stale_reconcile"); verErr == nil {
							summary["settled_stale"]++
							continue
						}
					}
				}
			}
			if expErr := s.expirePayment(ctx, p.ID); expErr == nil {
				summary["expired_payments"]++
			}
		}
		logger.DebugContext(ctx, "checkout expiration sweep finished", "summary", summary)
		return summary, nil
	}
}

// ReconcileAmbiguousPayments probes PROCESSING payments with unknown provider outcomes
// using the original payment's VerifyPayment/FetchPayment flow — never creating duplicate charges.
func (s *Service) ReconcileAmbiguousPayments(ctx context.Context) (int, error) {
	rows, err := s.q().ListAmbiguousProcessingPayments(ctx, 50)
	if err != nil {
		return 0, err
	}
	resolved := 0
	for _, p := range rows {
		res, verErr := s.VerifyPayment(ctx, p.ID, "", "system_job", "ambiguous_reconcile")
		if verErr == nil && (res.Status == string(StateSucceeded) || res.Status == string(StateFailed) || res.Status == string(StatePending)) {
			resolved++
		}
	}
	return resolved, nil
}

func (s *Service) expirePayment(ctx context.Context, paymentID uuid.UUID) error {
	return s.store.InTx(ctx, func(q *walletdb.Queries) error {
		locked, err := q.LockPaymentByID(ctx, paymentID)
		if err != nil || PaymentState(locked.Status).Final() {
			return err
		}
		expired, err := q.MarkPaymentExpired(ctx, walletdb.MarkPaymentExpiredParams{
			ID:            locked.ID,
			FailureReason: "payment exceeded maximum open checkout window",
		})
		if err != nil {
			return err
		}
		_ = s.appendStateEvent(ctx, q, expired.ID, locked.Status, string(StateExpired), "system_job", "expiration_worker", "expired due to timeout")
		return s.enqueuePaymentEvent(ctx, q, walletevents.PaymentExpired, expired)
	})
}
