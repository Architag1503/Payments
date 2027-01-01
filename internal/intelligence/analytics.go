package intelligence

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/fiston-user/payments/internal/fx"
	"github.com/fiston-user/payments/internal/platform/apperr"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// AnalyticsQuery configures all financial intelligence read queries.
type AnalyticsQuery struct {
	TenantIDRaw       string
	ActorRole         string // optional filter: merchant, customer, wallet_owner
	Currency          string // optional ISO 4217 filter
	ReportingCurrency string // optional converted reporting currency
	Preset            PeriodPreset
	Timezone          string
	From              *time.Time
	To                *time.Time
	Granularity       string // daily, weekly, monthly, quarterly, yearly
	Status            string
	CategoryID        string
	Limit             int32
	Offset            int32
}

// CurrencyMetrics holds exact integer minor-unit financial aggregates for a single currency and actor role.
type CurrencyMetrics struct {
	Currency               string `json:"currency"`
	ActorRole              string `json:"actor_role"`
	IncomingFundsMinor     int64  `json:"incoming_funds_minor"`
	OutgoingFundsMinor     int64  `json:"outgoing_funds_minor"`
	CompletedPaymentsMinor int64  `json:"completed_payments_minor"`
	RefundsMinor           int64  `json:"refunds_minor"`
	FeesMinor              int64  `json:"fees_minor"`
	NetCashFlowMinor       int64  `json:"net_cash_flow_minor"`
	WalletTransfersInMinor int64  `json:"wallet_transfers_in_minor"`
	WalletTransfersOutMinor int64 `json:"wallet_transfers_out_minor"`
	EscrowHeldMinor        int64  `json:"escrow_held_minor"`
	EscrowReleasedMinor    int64  `json:"escrow_released_minor"`
	PayoutsMinor           int64  `json:"payouts_minor"`
	DisputeDebitsMinor     int64  `json:"dispute_debits_minor"`
	DisputeRecoveriesMinor int64  `json:"dispute_recoveries_minor"`
	AverageTxMinor         int64  `json:"average_transaction_minor"`
	LargestTxMinor         int64  `json:"largest_transaction_minor"`
	SmallestTxMinor        int64  `json:"smallest_transaction_minor"`
	TotalTxCount           int64  `json:"transaction_count"`
	CompletedCount         int64  `json:"completed_count"`
	FailedCount            int64  `json:"failed_count"`
	PendingCount           int64  `json:"pending_count"`
	RefundCount            int64  `json:"refund_count"`
	DisputeCount           int64  `json:"dispute_count"`
	SuccessRateBps         int64  `json:"success_rate_bps"`
	RefundRateBps          int64  `json:"refund_rate_bps"`
	DisputeRateBps         int64  `json:"dispute_rate_bps"`
}

// ConvertedReportingSummary converts per-currency metrics into a single reporting currency
// using explicit stored point-in-time FX rates without silently hiding missing rates.
type ConvertedReportingSummary struct {
	ReportingCurrency string               `json:"reporting_currency"`
	ValuationPolicy   string               `json:"valuation_policy"`
	RatesApplied      []AppliedFXRate      `json:"rates_applied"`
	MissingCurrencies []string             `json:"missing_currencies,omitempty"`
	Complete          bool                 `json:"complete"`
	IncomingMinor     int64                `json:"incoming_funds_minor"`
	OutgoingMinor     int64                `json:"outgoing_funds_minor"`
	NetCashFlowMinor  int64                `json:"net_cash_flow_minor"`
	RefundsMinor      int64                `json:"refunds_minor"`
	FeesMinor         int64                `json:"fees_minor"`
}

type AppliedFXRate struct {
	BaseCurrency  string    `json:"base_currency"`
	QuoteCurrency string    `json:"quote_currency"`
	RateDecimal   string    `json:"rate"`
	RateSource    string    `json:"rate_source"`
	CapturedAt    time.Time `json:"captured_at"`
}

type OverviewResponse struct {
	TenantID         uuid.UUID                  `json:"tenant_id"`
	Window           ReportingWindow            `json:"window"`
	MetricDefinition string                     `json:"metric_definition"`
	ByCurrency       []CurrencyMetrics          `json:"by_currency"`
	ConvertedSummary *ConvertedReportingSummary `json:"converted_summary,omitempty"`
}

type CashFlowResponse struct {
	TenantID         uuid.UUID         `json:"tenant_id"`
	Window           ReportingWindow   `json:"window"`
	Formula          string            `json:"formula"`
	ByCurrency       []CurrencyMetrics `json:"by_currency"`
	TimeSeries       []TimeSeriesPoint `json:"time_series"`
}

type TimeSeriesPoint struct {
	Currency               string    `json:"currency"`
	ActorRole              string    `json:"actor_role"`
	BucketStart            time.Time `json:"bucket_start"`
	IncomingFundsMinor     int64     `json:"incoming_funds_minor"`
	OutgoingFundsMinor     int64     `json:"outgoing_funds_minor"`
	NetCashFlowMinor       int64     `json:"net_cash_flow_minor"`
	CompletedPaymentsMinor int64     `json:"completed_payments_minor"`
	RefundsMinor           int64     `json:"refunds_minor"`
	FeesMinor              int64     `json:"fees_minor"`
	CompletedCount         int64     `json:"completed_count"`
	FailedCount            int64     `json:"failed_count"`
	PendingCount           int64     `json:"pending_count"`
	RefundCount            int64     `json:"refund_count"`
}

type CategoryBreakdownItem struct {
	Currency      string  `json:"currency"`
	ActorRole     string  `json:"actor_role"`
	CategoryID    string  `json:"category_id"`
	CategorySlug  string  `json:"category_slug"`
	CategoryName  string  `json:"category_name"`
	CategoryType  string  `json:"category_type"`
	SpendingMinor int64   `json:"spending_minor"`
	InflowMinor   int64   `json:"inflow_minor"`
	RefundMinor   int64   `json:"refund_minor"`
	NetSpendMinor int64   `json:"net_spending_minor"`
	TxCount       int64   `json:"tx_count"`
	SharePct      float64 `json:"share_pct"`
}

type ComparisonResponse struct {
	TenantID       uuid.UUID            `json:"tenant_id"`
	CurrentWindow  ReportingWindow      `json:"current_window"`
	PreviousWindow ReportingWindow      `json:"previous_window"`
	Currencies     []CurrencyComparison `json:"currencies"`
}

type CurrencyComparison struct {
	Currency          string           `json:"currency"`
	ActorRole         string           `json:"actor_role"`
	IncomingFunds     ComparisonMetric `json:"incoming_funds"`
	OutgoingFunds     ComparisonMetric `json:"outgoing_funds"`
	NetCashFlow       ComparisonMetric `json:"net_cash_flow"`
	CompletedPayments ComparisonMetric `json:"completed_payments"`
	Refunds           ComparisonMetric `json:"refunds"`
	Fees              ComparisonMetric `json:"fees"`
	OutgoingVsAvg     ComparisonMetric `json:"outgoing_vs_historical_average"`
}

type AnalyticsPreferenceRequest struct {
	TenantID                  string   `json:"tenant_id,omitempty"`
	ReportingTimezone         string   `json:"reporting_timezone"`
	DefaultReportingCurrency  string   `json:"default_reporting_currency,omitempty"`
	FiscalYearStartMonth      int32    `json:"fiscal_year_start_month,omitempty"`
	RefundBudgetOffsetEnabled *bool    `json:"refund_budget_offset_enabled,omitempty"`
	AICategorizationEnabled   *bool    `json:"ai_categorization_enabled,omitempty"`
	BudgetAlertChannels       []string `json:"budget_alert_channels,omitempty"`
}

// GetPreferences returns tenant reporting preferences or safe UTC defaults.
func (s *Service) GetPreferences(ctx context.Context, actor Actor, tenantIDRaw string) (walletdb.TenantAnalyticsPreference, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, tenantIDRaw, PermAnalyticsRead)
	if err != nil {
		return walletdb.TenantAnalyticsPreference{}, err
	}
	pref, err := walletdb.New(s.store.Reports()).GetTenantAnalyticsPreference(ctx, tenantID)
	if errors.Is(err, pgx.ErrNoRows) {
		return walletdb.TenantAnalyticsPreference{
			TenantID:                  tenantID,
			ReportingTimezone:         "UTC",
			FiscalYearStartMonth:      1,
			RefundBudgetOffsetEnabled: true,
			AiCategorizationEnabled:   false,
			BudgetAlertChannels:       []string{"email", "in_app"},
		}, nil
	}
	return pref, err
}

// UpdatePreferences persists tenant reporting timezone, fiscal year start month, and preferences.
func (s *Service) UpdatePreferences(ctx context.Context, actor Actor, req AnalyticsPreferenceRequest) (walletdb.TenantAnalyticsPreference, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, req.TenantID, PermAnalyticsRead)
	if err != nil {
		return walletdb.TenantAnalyticsPreference{}, err
	}
	_, tzName, tzErr := ValidateTimezone(req.ReportingTimezone)
	if tzErr != nil {
		return walletdb.TenantAnalyticsPreference{}, tzErr
	}
	var defCurPtr *string
	if strings.TrimSpace(req.DefaultReportingCurrency) != "" {
		c, cErr := normalizeCurrency(req.DefaultReportingCurrency)
		if cErr != nil {
			return walletdb.TenantAnalyticsPreference{}, cErr
		}
		defCurPtr = &c
	}
	fyMonth := req.FiscalYearStartMonth
	if fyMonth == 0 {
		fyMonth = 1
	}
	if fyMonth < 1 || fyMonth > 12 {
		var v apperr.ValidationError
		v.Add("fiscal_year_start_month", "must be between 1 and 12")
		return walletdb.TenantAnalyticsPreference{}, v.Err()
	}
	refOffset := true
	if req.RefundBudgetOffsetEnabled != nil {
		refOffset = *req.RefundBudgetOffsetEnabled
	}
	aiEnabled := false
	if req.AICategorizationEnabled != nil {
		aiEnabled = *req.AICategorizationEnabled
	}
	channels := req.BudgetAlertChannels
	if len(channels) == 0 {
		channels = []string{"email", "in_app"}
	}
	return walletdb.New(s.store.Pool()).UpsertTenantAnalyticsPreference(ctx, walletdb.UpsertTenantAnalyticsPreferenceParams{
		TenantID:                  tenantID,
		ReportingTimezone:         tzName,
		DefaultReportingCurrency:  pgText(defCurPtr),
		FiscalYearStartMonth:      fyMonth,
		RefundBudgetOffsetEnabled: refOffset,
		AiCategorizationEnabled:   aiEnabled,
		BudgetAlertChannels:       channels,
	})
}

func (s *Service) resolveQueryContext(ctx context.Context, actor Actor, q AnalyticsQuery, perm string) (uuid.UUID, ReportingWindow, walletdb.TenantAnalyticsPreference, string, error) {
	tenantID, err := s.ResolveTenantAndAuthorize(ctx, actor, q.TenantIDRaw, perm)
	if err != nil {
		return uuid.Nil, ReportingWindow{}, walletdb.TenantAnalyticsPreference{}, "", err
	}
	if !isValidActorRole(q.ActorRole) {
		var v apperr.ValidationError
		v.Add("actor_role", "must be merchant, customer, wallet_owner, or platform")
		return uuid.Nil, ReportingWindow{}, walletdb.TenantAnalyticsPreference{}, "", v.Err()
	}
	cur, err := normalizeCurrency(q.Currency)
	if err != nil {
		return uuid.Nil, ReportingWindow{}, walletdb.TenantAnalyticsPreference{}, "", err
	}
	pref, err := walletdb.New(s.store.Reports()).GetTenantAnalyticsPreference(ctx, tenantID)
	if errors.Is(err, pgx.ErrNoRows) {
		pref = walletdb.TenantAnalyticsPreference{
			TenantID: tenantID, ReportingTimezone: "UTC", FiscalYearStartMonth: 1,
		}
	} else if err != nil {
		return uuid.Nil, ReportingWindow{}, walletdb.TenantAnalyticsPreference{}, "", err
	}
	tz := strings.TrimSpace(q.Timezone)
	if tz == "" {
		tz = pref.ReportingTimezone
	}
	win, err := ResolveReportingWindow(time.Now().UTC(), q.Preset, tz, int(pref.FiscalYearStartMonth), q.From, q.To)
	if err != nil {
		return uuid.Nil, ReportingWindow{}, walletdb.TenantAnalyticsPreference{}, "", err
	}
	return tenantID, win, pref, cur, nil
}

// GetOverview returns multi-currency separated financial metrics on the reports pool.
func (s *Service) GetOverview(ctx context.Context, actor Actor, q AnalyticsQuery) (OverviewResponse, error) {
	started := time.Now()
	defer func() { metricQueryDuration.WithLabelValues("overview").Observe(time.Since(started).Seconds()) }()

	tenantID, win, _, cur, err := s.resolveQueryContext(ctx, actor, q, PermAnalyticsRead)
	if err != nil {
		return OverviewResponse{}, err
	}
	rows, err := walletdb.New(s.store.Reports()).QueryAnalyticsFactsSummaryByCurrency(ctx, walletdb.QueryAnalyticsFactsSummaryByCurrencyParams{
		TenantID:  tenantID,
		ActorRole: q.ActorRole,
		Currency:  cur,
		FromAt:    win.StartUTC,
		ToAt:      win.EndUTC,
	})
	if err != nil {
		return OverviewResponse{}, err
	}
	byCur := toCurrencyMetricsSlice(rows)

	var convSummary *ConvertedReportingSummary
	if strings.TrimSpace(q.ReportingCurrency) != "" {
		repCur, cErr := normalizeCurrency(q.ReportingCurrency)
		if cErr != nil {
			return OverviewResponse{}, cErr
		}
		cs := s.buildConvertedSummary(ctx, repCur, byCur, win.EndUTC)
		convSummary = &cs
	}

	return OverviewResponse{
		TenantID:         tenantID,
		Window:           win,
		MetricDefinition: "All currencies isolated strictly in minor integer units; net_cash_flow = eligible_incoming - eligible_outgoing; pending payments and self-wallet transfers excluded from spending.",
		ByCurrency:       byCur,
		ConvertedSummary: convSummary,
	}, nil
}

// GetCashFlow returns itemized inflows, outflows, net cash flow, and trend buckets.
func (s *Service) GetCashFlow(ctx context.Context, actor Actor, q AnalyticsQuery) (CashFlowResponse, error) {
	started := time.Now()
	defer func() { metricQueryDuration.WithLabelValues("cash_flow").Observe(time.Since(started).Seconds()) }()

	tenantID, win, _, cur, err := s.resolveQueryContext(ctx, actor, q, PermAnalyticsRead)
	if err != nil {
		return CashFlowResponse{}, err
	}
	rq := walletdb.New(s.store.Reports())
	rows, err := rq.QueryAnalyticsFactsSummaryByCurrency(ctx, walletdb.QueryAnalyticsFactsSummaryByCurrencyParams{
		TenantID:  tenantID,
		ActorRole: q.ActorRole,
		Currency:  cur,
		FromAt:    win.StartUTC,
		ToAt:      win.EndUTC,
	})
	if err != nil {
		return CashFlowResponse{}, err
	}
	ts, err := s.queryTimeSeriesInternal(ctx, tenantID, win, q.ActorRole, cur, q.Granularity, q.Limit, q.Offset)
	if err != nil {
		return CashFlowResponse{}, err
	}
	return CashFlowResponse{
		TenantID:   tenantID,
		Window:     win,
		Formula:    "net_cash_flow_minor = eligible incoming cash movements - eligible outgoing cash movements (excluding self-wallet transfers and pending/failed operations)",
		ByCurrency: toCurrencyMetricsSlice(rows),
		TimeSeries: ts,
	}, nil
}

// GetTransactions returns paginated normalized transaction facts and window summary metrics.
func (s *Service) GetTransactions(ctx context.Context, actor Actor, q AnalyticsQuery) (map[string]any, error) {
	started := time.Now()
	defer func() { metricQueryDuration.WithLabelValues("transactions").Observe(time.Since(started).Seconds()) }()

	tenantID, win, _, cur, err := s.resolveQueryContext(ctx, actor, q, PermAnalyticsRead)
	if err != nil {
		return nil, err
	}
	limit := q.Limit
	if limit <= 0 || limit > MaxPageLimit {
		limit = DefaultPageLimit
	}
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}
	var catPtr *uuid.UUID
	if strings.TrimSpace(q.CategoryID) != "" {
		cid, pErr := uuid.Parse(strings.TrimSpace(q.CategoryID))
		if pErr != nil {
			var v apperr.ValidationError
			v.Add("category_id", "must be a valid UUID")
			return nil, v.Err()
		}
		catPtr = &cid
	}
	rq := walletdb.New(s.store.Reports())
	summary, err := rq.QueryAnalyticsFactsSummaryByCurrency(ctx, walletdb.QueryAnalyticsFactsSummaryByCurrencyParams{
		TenantID: tenantID, ActorRole: q.ActorRole, Currency: cur, FromAt: win.StartUTC, ToAt: win.EndUTC,
	})
	if err != nil {
		return nil, err
	}
	items, err := rq.ListAnalyticsFactsPaginated(ctx, walletdb.ListAnalyticsFactsPaginatedParams{
		TenantID:   tenantID,
		ActorRole:  q.ActorRole,
		Currency:   cur,
		Status:     strings.ToLower(strings.TrimSpace(q.Status)),
		CategoryID: catPtr,
		FromAt:     win.StartUTC,
		ToAt:       win.EndUTC,
		PageSize:   limit,
		PageOffset: offset,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"tenant_id": tenantID,
		"window":    win,
		"summary":   toCurrencyMetricsSlice(summary),
		"items":     items,
		"limit":     limit,
		"offset":    offset,
	}, nil
}

// GetCategoriesBreakdown computes category-level spending, inflows, and net share percentages.
func (s *Service) GetCategoriesBreakdown(ctx context.Context, actor Actor, q AnalyticsQuery) (map[string]any, error) {
	started := time.Now()
	defer func() { metricQueryDuration.WithLabelValues("categories").Observe(time.Since(started).Seconds()) }()

	tenantID, win, _, cur, err := s.resolveQueryContext(ctx, actor, q, PermAnalyticsRead)
	if err != nil {
		return nil, err
	}
	rows, err := walletdb.New(s.store.Reports()).QueryAnalyticsFactsCategoryBreakdown(ctx, walletdb.QueryAnalyticsFactsCategoryBreakdownParams{
		TenantID: tenantID, ActorRole: q.ActorRole, Currency: cur, FromAt: win.StartUTC, ToAt: win.EndUTC,
	})
	if err != nil {
		return nil, err
	}

	totalsByCur := make(map[string]int64)
	for _, r := range rows {
		totalsByCur[r.Currency] += r.SpendingMinor
	}
	items := make([]CategoryBreakdownItem, len(rows))
	for i, r := range rows {
		var share float64
		if tot := totalsByCur[r.Currency]; tot > 0 && r.SpendingMinor > 0 {
			share = math.Round((float64(r.SpendingMinor)/float64(tot))*10000) / 100
		}
		items[i] = CategoryBreakdownItem{
			Currency:      r.Currency,
			ActorRole:     r.ActorRole,
			CategoryID:    r.CategoryID.String(),
			CategorySlug:  r.CategorySlug,
			CategoryName:  r.CategoryName,
			CategoryType:  r.CategoryType,
			SpendingMinor: r.SpendingMinor,
			InflowMinor:   r.InflowMinor,
			RefundMinor:   r.RefundMinor,
			NetSpendMinor: r.SpendingMinor - r.RefundMinor,
			TxCount:       r.TxCount,
			SharePct:      share,
		}
	}
	return map[string]any{
		"tenant_id":  tenantID,
		"window":     win,
		"categories": items,
	}, nil
}

// GetTrends returns timezone-aligned daily, weekly, monthly, quarterly, or yearly time series.
func (s *Service) GetTrends(ctx context.Context, actor Actor, q AnalyticsQuery) (map[string]any, error) {
	started := time.Now()
	defer func() { metricQueryDuration.WithLabelValues("trends").Observe(time.Since(started).Seconds()) }()

	tenantID, win, _, cur, err := s.resolveQueryContext(ctx, actor, q, PermAnalyticsRead)
	if err != nil {
		return nil, err
	}
	series, err := s.queryTimeSeriesInternal(ctx, tenantID, win, q.ActorRole, cur, q.Granularity, q.Limit, q.Offset)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"tenant_id":   tenantID,
		"window":      win,
		"granularity": normalizeGranularity(q.Granularity),
		"series":      series,
	}, nil
}

// GetComparison compares the current reporting period vs the immediately preceding period
// and vs historical baseline average, guarding all zero denominators safely without NaN/Inf.
func (s *Service) GetComparison(ctx context.Context, actor Actor, q AnalyticsQuery) (ComparisonResponse, error) {
	started := time.Now()
	defer func() { metricQueryDuration.WithLabelValues("comparison").Observe(time.Since(started).Seconds()) }()

	tenantID, win, pref, cur, err := s.resolveQueryContext(ctx, actor, q, PermAnalyticsRead)
	if err != nil {
		return ComparisonResponse{}, err
	}
	prevWin, err := PreviousWindow(win, int(pref.FiscalYearStartMonth))
	if err != nil {
		return ComparisonResponse{}, err
	}
	rq := walletdb.New(s.store.Reports())
	curRows, err := rq.QueryAnalyticsFactsSummaryByCurrency(ctx, walletdb.QueryAnalyticsFactsSummaryByCurrencyParams{
		TenantID: tenantID, ActorRole: q.ActorRole, Currency: cur, FromAt: win.StartUTC, ToAt: win.EndUTC,
	})
	if err != nil {
		return ComparisonResponse{}, err
	}
	prevRows, err := rq.QueryAnalyticsFactsSummaryByCurrency(ctx, walletdb.QueryAnalyticsFactsSummaryByCurrencyParams{
		TenantID: tenantID, ActorRole: q.ActorRole, Currency: cur, FromAt: prevWin.StartUTC, ToAt: prevWin.EndUTC,
	})
	if err != nil {
		return ComparisonResponse{}, err
	}

	// Also compute trailing 3-period average per currency/role cleanly via SQL.
	histDur := win.EndUTC.Sub(win.StartUTC) * 3
	histFrom := win.StartUTC.Add(-histDur)
	histRows, err := rq.QueryAnalyticsFactsSummaryByCurrency(ctx, walletdb.QueryAnalyticsFactsSummaryByCurrencyParams{
		TenantID: tenantID, ActorRole: q.ActorRole, Currency: cur, FromAt: histFrom, ToAt: win.StartUTC,
	})
	if err != nil {
		return ComparisonResponse{}, err
	}

	keyFn := func(c, r string) string { return c + "|" + r }
	curMap := make(map[string]CurrencyMetrics)
	for _, m := range toCurrencyMetricsSlice(curRows) {
		curMap[keyFn(m.Currency, m.ActorRole)] = m
	}
	prevMap := make(map[string]CurrencyMetrics)
	for _, m := range toCurrencyMetricsSlice(prevRows) {
		prevMap[keyFn(m.Currency, m.ActorRole)] = m
	}
	histMap := make(map[string]CurrencyMetrics)
	for _, m := range toCurrencyMetricsSlice(histRows) {
		histMap[keyFn(m.Currency, m.ActorRole)] = m
	}

	seen := make(map[string]struct{})
	for k := range curMap {
		seen[k] = struct{}{}
	}
	for k := range prevMap {
		seen[k] = struct{}{}
	}
	var out []CurrencyComparison
	for k := range seen {
		cm, hasCur := curMap[k]
		pm, hasPrev := prevMap[k]
		hm, hasHist := histMap[k]
		cCode, role := cm.Currency, cm.ActorRole
		if !hasCur {
			cCode, role = pm.Currency, pm.ActorRole
		}
		hasPrevData := hasPrev && pm.TotalTxCount > 0
		var histAvgOut int64
		if hasHist {
			histAvgOut = hm.OutgoingFundsMinor / 3
		}
		out = append(out, CurrencyComparison{
			Currency:          cCode,
			ActorRole:         role,
			IncomingFunds:     ComputeComparison(cm.IncomingFundsMinor, pm.IncomingFundsMinor, hasPrevData),
			OutgoingFunds:     ComputeComparison(cm.OutgoingFundsMinor, pm.OutgoingFundsMinor, hasPrevData),
			NetCashFlow:       ComputeComparison(cm.NetCashFlowMinor, pm.NetCashFlowMinor, hasPrevData),
			CompletedPayments: ComputeComparison(cm.CompletedPaymentsMinor, pm.CompletedPaymentsMinor, hasPrevData),
			Refunds:           ComputeComparison(cm.RefundsMinor, pm.RefundsMinor, hasPrevData),
			Fees:              ComputeComparison(cm.FeesMinor, pm.FeesMinor, hasPrevData),
			OutgoingVsAvg:     ComputeComparison(cm.OutgoingFundsMinor, histAvgOut, hasHist && hm.TotalTxCount > 0),
		})
	}
	return ComparisonResponse{
		TenantID:       tenantID,
		CurrentWindow:  win,
		PreviousWindow: prevWin,
		Currencies:     out,
	}, nil
}

// ExportAnalytics streams formula-injection-safe CSV or structured JSON from the reports pool.
func (s *Service) ExportAnalytics(ctx context.Context, actor Actor, q AnalyticsQuery, format string) ([]byte, string, error) {
	started := time.Now()
	defer func() { metricQueryDuration.WithLabelValues("export").Observe(time.Since(started).Seconds()) }()

	tenantID, win, _, cur, err := s.resolveQueryContext(ctx, actor, q, PermAnalyticsExport)
	if err != nil {
		return nil, "", err
	}
	items, err := walletdb.New(s.store.Reports()).ListAnalyticsFactsPaginated(ctx, walletdb.ListAnalyticsFactsPaginatedParams{
		TenantID: tenantID, ActorRole: q.ActorRole, Currency: cur, Status: "",
		FromAt: win.StartUTC, ToAt: win.EndUTC, PageSize: 5000, PageOffset: 0,
	})
	if err != nil {
		return nil, "", err
	}

	if strings.EqualFold(format, "json") {
		ov, err := s.GetOverview(ctx, actor, q)
		if err != nil {
			return nil, "", err
		}
		buf := &bytes.Buffer{}
		enc := csvSafeJSON(map[string]any{"overview": ov, "facts": items})
		buf.Write(enc)
		return buf.Bytes(), "application/json", nil
	}

	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	_ = cw.Write([]string{
		"occurred_at_utc", "fact_key", "actor_role", "source_type", "source_id",
		"status", "direction", "metric_bucket", "amount_minor", "fee_minor",
		"currency", "is_self_transfer", "description",
	})
	for _, it := range items {
		_ = cw.Write([]string{
			it.OccurredAt.UTC().Format(time.RFC3339),
			safeCSVCell(it.FactKey),
			safeCSVCell(it.ActorRole),
			safeCSVCell(it.SourceType),
			it.SourceID.String(),
			safeCSVCell(it.Status),
			safeCSVCell(it.Direction),
			safeCSVCell(it.MetricBucket),
			strconv.FormatInt(it.AmountMinor, 10),
			strconv.FormatInt(it.FeeMinor, 10),
			safeCSVCell(it.Currency),
			strconv.FormatBool(it.IsSelfTransfer),
			safeCSVCell(it.Description),
		})
	}
	cw.Flush()
	return buf.Bytes(), "text/csv; charset=utf-8", cw.Error()
}

// GetSpending returns completed spending totals (excluding pending/failed and self-transfers) and categories.
func (s *Service) GetSpending(ctx context.Context, actor Actor, q AnalyticsQuery) (map[string]any, error) {
	started := time.Now()
	defer func() { metricQueryDuration.WithLabelValues("spending").Observe(time.Since(started).Seconds()) }()

	tenantID, win, _, cur, err := s.resolveQueryContext(ctx, actor, q, PermAnalyticsRead)
	if err != nil {
		return nil, err
	}
	rq := walletdb.New(s.store.Reports())
	rows, err := rq.QueryAnalyticsFactsSummaryByCurrency(ctx, walletdb.QueryAnalyticsFactsSummaryByCurrencyParams{
		TenantID: tenantID, ActorRole: q.ActorRole, Currency: cur, FromAt: win.StartUTC, ToAt: win.EndUTC,
	})
	if err != nil {
		return nil, err
	}
	cats, err := s.GetCategoriesBreakdown(ctx, actor, q)
	if err != nil {
		return nil, err
	}
	metrics := toCurrencyMetricsSlice(rows)
	return map[string]any{
		"tenant_id":          tenantID,
		"window":             win,
		"policy":             "Completed outflows excluding self-wallet transfers and pending/failed payments.",
		"by_currency":        metrics,
		"category_breakdown": cats["categories"],
	}, nil
}

// GetIncome returns completed inflows per currency and role, never counting refunds as earned revenue.
func (s *Service) GetIncome(ctx context.Context, actor Actor, q AnalyticsQuery) (map[string]any, error) {
	started := time.Now()
	defer func() { metricQueryDuration.WithLabelValues("income").Observe(time.Since(started).Seconds()) }()

	tenantID, win, _, cur, err := s.resolveQueryContext(ctx, actor, q, PermAnalyticsRead)
	if err != nil {
		return nil, err
	}
	rows, err := walletdb.New(s.store.Reports()).QueryAnalyticsFactsSummaryByCurrency(ctx, walletdb.QueryAnalyticsFactsSummaryByCurrencyParams{
		TenantID: tenantID, ActorRole: q.ActorRole, Currency: cur, FromAt: win.StartUTC, ToAt: win.EndUTC,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"tenant_id":   tenantID,
		"window":      win,
		"policy":      "Completed inflows (deposits, completed payments, non-self wallet transfers received, dispute recoveries). Refunds are excluded from earned revenue.",
		"by_currency": toCurrencyMetricsSlice(rows),
	}, nil
}

// GetFees returns itemized fees across FX conversions, payouts, and dispute charges.
func (s *Service) GetFees(ctx context.Context, actor Actor, q AnalyticsQuery) (map[string]any, error) {
	started := time.Now()
	defer func() { metricQueryDuration.WithLabelValues("fees").Observe(time.Since(started).Seconds()) }()

	tenantID, win, _, cur, err := s.resolveQueryContext(ctx, actor, q, PermAnalyticsRead)
	if err != nil {
		return nil, err
	}
	rows, err := walletdb.New(s.store.Reports()).QueryAnalyticsFactsSummaryByCurrency(ctx, walletdb.QueryAnalyticsFactsSummaryByCurrencyParams{
		TenantID: tenantID, ActorRole: q.ActorRole, Currency: cur, FromAt: win.StartUTC, ToAt: win.EndUTC,
	})
	if err != nil {
		return nil, err
	}
	type feeRow struct {
		Currency   string `json:"currency"`
		ActorRole  string `json:"actor_role"`
		FeesMinor  int64  `json:"fees_minor"`
		FeeRateBps int64  `json:"fee_rate_bps"`
	}
	out := make([]feeRow, len(rows))
	for i, r := range rows {
		totalVol := r.IncomingFundsMinor + r.OutgoingFundsMinor
		out[i] = feeRow{
			Currency:   r.Currency,
			ActorRole:  r.ActorRole,
			FeesMinor:  r.FeesMinor + 0,
			FeeRateBps: ResolveRateBps(r.FeesMinor, totalVol),
		}
	}
	return map[string]any{
		"tenant_id":   tenantID,
		"window":      win,
		"by_currency": out,
	}, nil
}

// GetRefunds returns completed refund totals, refund counts, and refund rate metrics.
func (s *Service) GetRefunds(ctx context.Context, actor Actor, q AnalyticsQuery) (map[string]any, error) {
	started := time.Now()
	defer func() { metricQueryDuration.WithLabelValues("refunds").Observe(time.Since(started).Seconds()) }()

	tenantID, win, _, cur, err := s.resolveQueryContext(ctx, actor, q, PermAnalyticsRead)
	if err != nil {
		return nil, err
	}
	rq := walletdb.New(s.store.Reports())
	rows, err := rq.QueryAnalyticsFactsSummaryByCurrency(ctx, walletdb.QueryAnalyticsFactsSummaryByCurrencyParams{
		TenantID: tenantID, ActorRole: q.ActorRole, Currency: cur, FromAt: win.StartUTC, ToAt: win.EndUTC,
	})
	if err != nil {
		return nil, err
	}
	type refundSummary struct {
		Currency      string `json:"currency"`
		ActorRole     string `json:"actor_role"`
		RefundsMinor  int64  `json:"refunds_minor"`
		RefundCount   int64  `json:"refund_count"`
		RefundRateBps int64  `json:"refund_rate_bps"`
	}
	out := make([]refundSummary, len(rows))
	for i, r := range rows {
		out[i] = refundSummary{
			Currency:      r.Currency,
			ActorRole:     r.ActorRole,
			RefundsMinor:  r.RefundsMinor,
			RefundCount:   r.RefundCount,
			RefundRateBps: ResolveRateBps(r.RefundsMinor, r.CompletedPaymentsMinor),
		}
	}
	return map[string]any{
		"tenant_id":   tenantID,
		"window":      win,
		"by_currency": out,
	}, nil
}

func (s *Service) queryTimeSeriesInternal(
	ctx context.Context,
	tenantID uuid.UUID,
	win ReportingWindow,
	actorRole, currency, rawGranularity string,
	limit, offset int32,
) ([]TimeSeriesPoint, error) {
	truncUnit := normalizeGranularity(rawGranularity)
	sqlUnit := map[string]string{
		"daily":     "day",
		"weekly":    "week",
		"monthly":   "month",
		"quarterly": "quarter",
		"yearly":    "year",
	}[truncUnit]
	if limit <= 0 || limit > MaxPageLimit {
		limit = DefaultPageLimit
	}
	if offset < 0 {
		offset = 0
	}
	rows, err := walletdb.New(s.store.Reports()).QueryAnalyticsFactsTimeSeries(ctx, walletdb.QueryAnalyticsFactsTimeSeriesParams{
		TruncUnit:  sqlUnit,
		Tz:         win.Timezone,
		TenantID:   tenantID,
		ActorRole:  actorRole,
		Currency:   currency,
		FromAt:     win.StartUTC,
		ToAt:       win.EndUTC,
		PageSize:   limit,
		PageOffset: offset,
	})
	if err != nil {
		return nil, err
	}
	out := make([]TimeSeriesPoint, len(rows))
	for i, r := range rows {
		out[i] = TimeSeriesPoint{
			Currency:               r.Currency,
			ActorRole:              r.ActorRole,
			BucketStart:            r.BucketStart,
			IncomingFundsMinor:     r.IncomingFundsMinor,
			OutgoingFundsMinor:     r.OutgoingFundsMinor,
			NetCashFlowMinor:       r.IncomingFundsMinor - r.OutgoingFundsMinor,
			CompletedPaymentsMinor: r.CompletedPaymentsMinor,
			RefundsMinor:           r.RefundsMinor,
			FeesMinor:              r.FeesMinor,
			CompletedCount:         r.CompletedCount,
			FailedCount:            r.FailedCount,
			PendingCount:           r.PendingCount,
			RefundCount:            r.RefundCount,
		}
	}
	return out, nil
}

func (s *Service) buildConvertedSummary(ctx context.Context, reportingCur string, byCur []CurrencyMetrics, asOf time.Time) ConvertedReportingSummary {
	res := ConvertedReportingSummary{
		ReportingCurrency: reportingCur,
		ValuationPolicy:   "historical_fx_snapshot_at_period_end_with_fx_provider_fallback",
		Complete:          true,
	}
	rateCache := make(map[string]AppliedFXRate)
	rq := walletdb.New(s.store.Reports())

	for _, m := range byCur {
		if m.Currency == reportingCur {
			res.IncomingMinor += m.IncomingFundsMinor
			res.OutgoingMinor += m.OutgoingFundsMinor
			res.RefundsMinor += m.RefundsMinor
			res.FeesMinor += m.FeesMinor
			continue
		}
		var rateScaled int64
		var rateSource string
		var capturedAt time.Time
		if cached, ok := rateCache[m.Currency]; ok {
			r, _ := fx.ParseRate(cached.RateDecimal)
			rateScaled = int64(r)
		} else {
			snap, err := rq.LookupAnalyticsFXRateAt(ctx, walletdb.LookupAnalyticsFXRateAtParams{
				BaseCurrency:  m.Currency,
				QuoteCurrency: reportingCur,
				AsOf:          asOf,
			})
			if err == nil {
				rateScaled = snap.RateScaled
				rateSource = snap.RateSource
				capturedAt = snap.CapturedAt
			} else if s.rates != nil {
				if r, rErr := s.rates.Rate(ctx, m.Currency, reportingCur); rErr == nil {
					rateScaled = int64(r)
					rateSource = "fx_provider_point_in_time"
					capturedAt = asOf
					_ = walletdb.New(s.store.Pool()).UpsertAnalyticsFXRate(ctx, walletdb.UpsertAnalyticsFXRateParams{
						BaseCurrency: m.Currency, QuoteCurrency: reportingCur,
						RateScaled: rateScaled, RateSource: rateSource, CapturedAt: capturedAt,
					})
				}
			}
			if rateScaled > 0 {
				ar := AppliedFXRate{
					BaseCurrency:  m.Currency,
					QuoteCurrency: reportingCur,
					RateDecimal:   fx.Rate(rateScaled).String(),
					RateSource:    rateSource,
					CapturedAt:    capturedAt,
				}
				rateCache[m.Currency] = ar
				res.RatesApplied = append(res.RatesApplied, ar)
			}
		}

		if rateScaled <= 0 {
			res.Complete = false
			res.MissingCurrencies = append(res.MissingCurrencies, m.Currency)
			continue
		}
		inC, _ := ConvertMinorWithRate(m.IncomingFundsMinor, m.Currency, reportingCur, rateScaled)
		outC, _ := ConvertMinorWithRate(m.OutgoingFundsMinor, m.Currency, reportingCur, rateScaled)
		refC, _ := ConvertMinorWithRate(m.RefundsMinor, m.Currency, reportingCur, rateScaled)
		feeC, _ := ConvertMinorWithRate(m.FeesMinor, m.Currency, reportingCur, rateScaled)
		res.IncomingMinor += inC
		res.OutgoingMinor += outC
		res.RefundsMinor += refC
		res.FeesMinor += feeC
	}
	res.NetCashFlowMinor = res.IncomingMinor - res.OutgoingMinor
	return res
}

func toCurrencyMetricsSlice(rows []walletdb.QueryAnalyticsFactsSummaryByCurrencyRow) []CurrencyMetrics {
	out := make([]CurrencyMetrics, len(rows))
	for i, r := range rows {
		totalTx := r.CompletedCount + r.FailedCount + r.PendingCount
		var avg int64
		if r.CompletedCount > 0 {
			avg = (r.IncomingFundsMinor + r.OutgoingFundsMinor) / r.CompletedCount
		}
		out[i] = CurrencyMetrics{
			Currency:                r.Currency,
			ActorRole:               r.ActorRole,
			IncomingFundsMinor:      r.IncomingFundsMinor,
			OutgoingFundsMinor:      r.OutgoingFundsMinor,
			CompletedPaymentsMinor:  r.CompletedPaymentsMinor,
			RefundsMinor:            r.RefundsMinor,
			FeesMinor:               r.FeesMinor,
			NetCashFlowMinor:        r.IncomingFundsMinor - r.OutgoingFundsMinor,
			WalletTransfersInMinor:  r.WalletTransfersInMinor,
			WalletTransfersOutMinor: r.WalletTransfersOutMinor,
			EscrowHeldMinor:         r.EscrowHeldMinor,
			EscrowReleasedMinor:     r.EscrowReleasedMinor,
			PayoutsMinor:            r.PayoutsMinor,
			DisputeDebitsMinor:      r.DisputeDebitsMinor,
			DisputeRecoveriesMinor:  r.DisputeRecoveriesMinor,
			AverageTxMinor:          avg,
			LargestTxMinor:          r.MaxTxMinor,
			SmallestTxMinor:         r.MinTxMinor,
			TotalTxCount:            totalTx,
			CompletedCount:          r.CompletedCount,
			FailedCount:             r.FailedCount,
			PendingCount:            r.PendingCount,
			RefundCount:             r.RefundCount,
			DisputeCount:            r.DisputeCount,
			SuccessRateBps:          ResolveRateBps(r.CompletedCount, totalTx),
			RefundRateBps:           ResolveRateBps(r.RefundsMinor, r.CompletedPaymentsMinor),
			DisputeRateBps:          ResolveRateBps(r.DisputeCount, totalTx),
		}
	}
	return out
}

func normalizeGranularity(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "daily", "day":
		return "daily"
	case "weekly", "week":
		return "weekly"
	case "monthly", "month":
		return "monthly"
	case "quarterly", "quarter":
		return "quarterly"
	case "yearly", "year":
		return "yearly"
	default:
		return "daily"
	}
}

func safeCSVCell(s string) string {
	if s != "" && (s[0] == '=' || s[0] == '+' || s[0] == '-' || s[0] == '@') {
		return "'" + s
	}
	return s
}

func csvSafeJSON(v any) []byte {
	b, _ := json.MarshalIndent(v, "", "  ")
	return b
}
