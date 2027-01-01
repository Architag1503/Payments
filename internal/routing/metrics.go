package routing

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	metricRoutingDecisions = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_routing_decisions_total",
		Help: "Smart routing decisions made by strategy, selected provider, currency, and payment method.",
	}, []string{"strategy", "provider", "currency", "method"})

	metricRoutingDecisionLatency = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "paynest_routing_decision_duration_seconds",
		Help:    "Latency of synchronous smart routing evaluation.",
		Buckets: []float64{0.0001, 0.0005, 0.001, 0.005, 0.01, 0.05, 0.1},
	}, []string{"strategy"})

	metricNoEligible = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_routing_no_eligible_total",
		Help: "Payments rejected because no eligible provider could satisfy routing constraints.",
	}, []string{"currency", "method"})

	metricProviderAttempts = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_routing_provider_attempts_total",
		Help: "Provider invocation attempts by provider, method, status, and failure class.",
	}, []string{"provider", "method", "status", "failure_class"})

	metricProviderLatencyMs = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "paynest_routing_provider_latency_ms",
		Help:    "Observed upstream provider invocation latency in milliseconds.",
		Buckets: []float64{5, 15, 30, 60, 120, 250, 500, 1000, 2500, 5000},
	}, []string{"provider", "method"})

	metricFailovers = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_routing_failovers_total",
		Help: "Safe payment failovers executed across providers.",
	}, []string{"from_provider", "to_provider", "failure_class"})

	metricProviderRetries = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_routing_provider_retries_total",
		Help: "Intra-provider transient attempt retries executed safely.",
	}, []string{"provider", "method"})

	metricUnknownOutcomes = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_routing_unknown_outcomes_total",
		Help: "Ambiguous provider timeouts held in PROCESSING for verification.",
	}, []string{"provider"})
)

type attemptObservation struct {
	timestamp    time.Time
	environment  string
	method       string
	currency     string
	status       string
	failureClass provider.FailureClass
	latencyMs    int
}

// MetricsTracker maintains fast rolling performance observations in memory,
// tracks per-minute provider throughput (RPM), emits Prometheus telemetry, and
// materializes time-windowed snapshots into PostgreSQL.
type MetricsTracker struct {
	mu           sync.RWMutex
	pool         *pgxpool.Pool
	now          func() time.Time
	observations map[string][]attemptObservation // providerCode -> chronological ring
	rpmBuckets   map[string]rpmCounter
	dbFallback   map[string]ProviderMetricsSnapshot // cached DB snapshots when in-memory ring is cold
}

type rpmCounter struct {
	minute int64
	count  int
}

// NewMetricsTracker constructs a MetricsTracker optionally backed by pool.
func NewMetricsTracker(pool *pgxpool.Pool) *MetricsTracker {
	return &MetricsTracker{
		pool:         pool,
		now:          func() time.Time { return time.Now().UTC() },
		observations: make(map[string][]attemptObservation),
		rpmBuckets:   make(map[string]rpmCounter),
		dbFallback:   make(map[string]ProviderMetricsSnapshot),
	}
}

// SetClock overrides clock cleanly in deterministic tests.
func (m *MetricsTracker) SetClock(fn func() time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if fn != nil {
		m.now = fn
	}
}

// ReserveRPM increments per-minute request counter for providerCode when under limit.
func (m *MetricsTracker) ReserveRPM(providerCode string, limit int) bool {
	if limit <= 0 {
		return true
	}
	code := strings.ToLower(strings.TrimSpace(providerCode))
	m.mu.Lock()
	defer m.mu.Unlock()
	curMin := m.now().Unix() / 60
	b := m.rpmBuckets[code]
	if b.minute != curMin {
		b = rpmCounter{minute: curMin}
	}
	if b.count >= limit {
		return false
	}
	b.count++
	m.rpmBuckets[code] = b
	return true
}

// ObserveDecision emits bounded-label decision metrics.
func (m *MetricsTracker) ObserveDecision(strategy, selectedProvider, currency, method string, elapsed time.Duration, err error) {
	metricRoutingDecisionLatency.WithLabelValues(strategy).Observe(elapsed.Seconds())
	if err != nil {
		metricNoEligible.WithLabelValues(currency, method).Inc()
		return
	}
	metricRoutingDecisions.WithLabelValues(strategy, selectedProvider, currency, method).Inc()
}

// ObserveFailover increments failover counter metrics.
func (m *MetricsTracker) ObserveFailover(fromProvider, toProvider string, class provider.FailureClass) {
	metricFailovers.WithLabelValues(fromProvider, toProvider, string(class)).Inc()
}

// ObserveRetry increments intra-provider retry counter metrics.
func (m *MetricsTracker) ObserveRetry(providerCode, method string) {
	metricProviderRetries.WithLabelValues(strings.ToLower(strings.TrimSpace(providerCode)), strings.ToLower(strings.TrimSpace(method))).Inc()
}

// ObserveAttempt records a real provider attempt outcome (never synthetic traffic)
// and updates latency, RPM, decline vs infrastructure failure stats, and Prometheus metrics.
func (m *MetricsTracker) ObserveAttempt(
	providerCode, env, method, currency, status string,
	class provider.FailureClass,
	latencyMs int,
) {
	code := strings.ToLower(strings.TrimSpace(providerCode))
	if env == "" {
		env = provider.EnvironmentSandbox
	}
	metricProviderAttempts.WithLabelValues(code, method, status, string(class)).Inc()
	metricProviderLatencyMs.WithLabelValues(code, method).Observe(float64(latencyMs))
	if status == "unknown" {
		metricUnknownOutcomes.WithLabelValues(code).Inc()
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	curMin := now.Unix() / 60
	b := m.rpmBuckets[code]
	if b.minute != curMin {
		b = rpmCounter{minute: curMin}
	}
	b.count++
	m.rpmBuckets[code] = b

	obs := append(m.observations[code], attemptObservation{
		timestamp:    now,
		environment:  env,
		method:       strings.ToLower(method),
		currency:     strings.ToUpper(currency),
		status:       status,
		failureClass: class,
		latencyMs:    latencyMs,
	})
	// Keep at most 15m rolling in-memory history (max 5000 points per provider).
	cutoff := now.Add(-15 * time.Minute)
	idx := 0
	for idx < len(obs) && obs[idx].timestamp.Before(cutoff) {
		idx++
	}
	obs = obs[idx:]
	if len(obs) > 5000 {
		obs = obs[len(obs)-5000:]
	}
	m.observations[code] = obs
}

// SnapshotFor returns an O(1)/bounded in-memory ProviderMetricsSnapshot for routing evaluation.
func (m *MetricsTracker) SnapshotFor(providerCode, env, windowLabel string) ProviderMetricsSnapshot {
	return m.SnapshotForScoped(providerCode, env, "", "", windowLabel, 0)
}

// SnapshotForScoped prefers (method, currency) observations when at least minScopedSamples
// exist in windowLabel, smoothly falling back to provider-wide live observations or
// cached persisted snapshots when cold after a service restart.
func (m *MetricsTracker) SnapshotForScoped(providerCode, env, method, currency, windowLabel string, minScopedSamples int) ProviderMetricsSnapshot {
	code := strings.ToLower(strings.TrimSpace(providerCode))
	normMethod := strings.ToLower(strings.TrimSpace(method))
	normCur := strings.ToUpper(strings.TrimSpace(currency))
	if windowLabel == "" {
		windowLabel = "15m"
	}
	if minScopedSamples <= 0 {
		minScopedSamples = 5
	}
	dur := windowDuration(windowLabel)

	m.mu.RLock()
	now := m.now()
	obs := m.observations[code]
	curMin := now.Unix() / 60
	rpm := 0
	if b, ok := m.rpmBuckets[code]; ok && b.minute == curMin {
		rpm = b.count
	}
	cutoff := now.Add(-dur)

	var scopedCount, broadCount int
	for i := range obs {
		o := &obs[i]
		if o.timestamp.Before(cutoff) || (env != "" && o.environment != env) {
			continue
		}
		broadCount++
		if (normMethod == "" || o.method == normMethod) && (normCur == "" || o.currency == normCur) {
			scopedCount++
		}
	}

	useScoped := (normMethod != "" || normCur != "") && scopedCount >= minScopedSamples
	outMethod, outCur := "", ""
	chosenCount := broadCount
	if useScoped {
		outMethod = normMethod
		outCur = normCur
		chosenCount = scopedCount
	}

	if chosenCount == 0 {
		if normMethod != "" && normCur != "" {
			if fb, ok := m.dbFallback[fallbackKey(code, env, normMethod, normCur, windowLabel)]; ok && fb.TotalAttempts >= minScopedSamples {
				fb.CurrentRPM = rpm
				m.mu.RUnlock()
				return fb
			}
		}
		if fb, ok := m.dbFallback[fallbackKey(code, env, "", "", windowLabel)]; ok {
			fb.CurrentRPM = rpm
			m.mu.RUnlock()
			return fb
		}
		m.mu.RUnlock()
		return ProviderMetricsSnapshot{
			ProviderCode:  code,
			Environment:   env,
			PaymentMethod: outMethod,
			Currency:      outCur,
			WindowLabel:   windowLabel,
			CurrentRPM:    rpm,
		}
	}

	latencies := make([]int, 0, chosenCount)
	out := ProviderMetricsSnapshot{
		ProviderCode:  code,
		Environment:   env,
		PaymentMethod: outMethod,
		Currency:      outCur,
		WindowLabel:   windowLabel,
		CurrentRPM:    rpm,
	}
	for i := range obs {
		o := &obs[i]
		if o.timestamp.Before(cutoff) || (env != "" && o.environment != env) {
			continue
		}
		if useScoped && !((normMethod == "" || o.method == normMethod) && (normCur == "" || o.currency == normCur)) {
			continue
		}
		out.TotalAttempts++
		latencies = append(latencies, o.latencyMs)
		switch {
		case o.status == "succeeded":
			out.SucceededAttempts++
			ts := o.timestamp
			if out.LastSuccessAt == nil || ts.After(*out.LastSuccessAt) {
				out.LastSuccessAt = &ts
			}
		case o.status == "unknown":
			out.UnknownOutcomes++
			out.TimeoutAttempts++
			out.FailedAttempts++
			ts := o.timestamp
			if out.LastFailureAt == nil || ts.After(*out.LastFailureAt) {
				out.LastFailureAt = &ts
			}
		case o.failureClass == provider.FailureCustomerDecline || o.failureClass == provider.FailureInvalidRequest:
			out.DeclinedAttempts++
		case o.status == "timeout" || o.failureClass == provider.FailureTimeout:
			out.TimeoutAttempts++
			out.FailedAttempts++
			ts := o.timestamp
			if out.LastFailureAt == nil || ts.After(*out.LastFailureAt) {
				out.LastFailureAt = &ts
			}
		case o.status == "failed":
			out.FailedAttempts++
			if o.failureClass == provider.FailureRateLimited {
				out.RateLimitedAttempts++
			}
			ts := o.timestamp
			if out.LastFailureAt == nil || ts.After(*out.LastFailureAt) {
				out.LastFailureAt = &ts
			}
		}
	}
	m.mu.RUnlock()
	if len(latencies) > 0 {
		sort.Ints(latencies)
		out.P50LatencyMs = float64(percentileSorted(latencies, 0.50))
		out.P95LatencyMs = float64(percentileSorted(latencies, 0.95))
		out.P99LatencyMs = float64(percentileSorted(latencies, 0.99))
	}
	return out
}

// LoadSnapshotsFromDB hydrates cached snapshot fallbacks from PostgreSQL on startup.
func (m *MetricsTracker) LoadSnapshotsFromDB(ctx context.Context) error {
	if m.pool == nil {
		return nil
	}
	rows, err := walletdb.New(m.pool).ListProviderHealthSnapshots(ctx, walletdb.ListProviderHealthSnapshotsParams{})
	if err != nil {
		return err
	}
	cache := make(map[string]ProviderMetricsSnapshot)
	for _, r := range rows {
		snap := ProviderMetricsSnapshot{
			ProviderCode:        r.ProviderCode,
			Environment:         r.Environment,
			PaymentMethod:       r.PaymentMethod,
			Currency:            r.Currency,
			WindowLabel:         r.WindowLabel,
			TotalAttempts:       int(r.TotalAttempts),
			SucceededAttempts:   int(r.SucceededAttempts),
			FailedAttempts:      int(r.FailedAttempts),
			DeclinedAttempts:    int(r.DeclinedAttempts),
			TimeoutAttempts:     int(r.TimeoutAttempts),
			UnknownOutcomes:     int(r.UnknownOutcomes),
			RateLimitedAttempts: int(r.RateLimitedAttempts),
			P50LatencyMs:        float64(r.P50LatencyMs),
			P95LatencyMs:        float64(r.P95LatencyMs),
			P99LatencyMs:        float64(r.P99LatencyMs),
		}
		if r.LastSuccessAt.Valid {
			t := r.LastSuccessAt.Time
			snap.LastSuccessAt = &t
		}
		if r.LastFailureAt.Valid {
			t := r.LastFailureAt.Time
			snap.LastFailureAt = &t
		}
		cache[fallbackKey(r.ProviderCode, r.Environment, r.PaymentMethod, r.Currency, r.WindowLabel)] = snap
		// Accumulate provider-level broad fallback too.
		bKey := fallbackKey(r.ProviderCode, r.Environment, "", "", r.WindowLabel)
		agg := cache[bKey]
		agg.ProviderCode = r.ProviderCode
		agg.Environment = r.Environment
		agg.WindowLabel = r.WindowLabel
		agg.TotalAttempts += snap.TotalAttempts
		agg.SucceededAttempts += snap.SucceededAttempts
		agg.FailedAttempts += snap.FailedAttempts
		agg.DeclinedAttempts += snap.DeclinedAttempts
		agg.TimeoutAttempts += snap.TimeoutAttempts
		agg.UnknownOutcomes += snap.UnknownOutcomes
		agg.RateLimitedAttempts += snap.RateLimitedAttempts
		if snap.P50LatencyMs > agg.P50LatencyMs {
			agg.P50LatencyMs = snap.P50LatencyMs
		}
		if snap.P95LatencyMs > agg.P95LatencyMs {
			agg.P95LatencyMs = snap.P95LatencyMs
		}
		if snap.P99LatencyMs > agg.P99LatencyMs {
			agg.P99LatencyMs = snap.P99LatencyMs
		}
		cache[bKey] = agg
	}
	m.mu.Lock()
	m.dbFallback = cache
	m.mu.Unlock()
	return nil
}

func fallbackKey(code, env, method, currency, window string) string {
	return strings.ToLower(code) + "|" + strings.ToLower(env) + "|" + strings.ToLower(method) + "|" + strings.ToUpper(currency) + "|" + window
}

// RefreshDBSnapshots materializes 5m, 15m, 1h, 24h, and 7d aggregate windows from
// provider_attempts into provider_health_snapshots cleanly for dashboard/API reporting.
func (m *MetricsTracker) RefreshDBSnapshots(ctx context.Context) (int, error) {
	if m.pool == nil {
		return 0, nil
	}
	q := walletdb.New(m.pool)
	windows := []struct {
		label string
		dur   time.Duration
	}{
		{"5m", 5 * time.Minute},
		{"15m", 15 * time.Minute},
		{"1h", time.Hour},
		{"24h", 24 * time.Hour},
		{"7d", 7 * 24 * time.Hour},
	}
	now := m.now()
	upserted := 0
	for _, w := range windows {
		rows, err := q.AggregateProviderAttemptWindow(ctx, now.Add(-w.dur))
		if err != nil {
			return upserted, err
		}
		for _, r := range rows {
			if _, err := q.UpsertProviderHealthSnapshot(ctx, walletdb.UpsertProviderHealthSnapshotParams{
				ProviderCode:        r.ProviderCode,
				Environment:         r.Environment,
				PaymentMethod:       r.PaymentMethod,
				Currency:            r.Currency,
				WindowLabel:         w.label,
				TotalAttempts:       r.TotalAttempts,
				SucceededAttempts:   r.SucceededAttempts,
				FailedAttempts:      r.FailedAttempts,
				DeclinedAttempts:    r.DeclinedAttempts,
				TimeoutAttempts:     r.TimeoutAttempts,
				UnknownOutcomes:     r.UnknownOutcomes,
				RateLimitedAttempts: r.RateLimitedAttempts,
				P50LatencyMs:        r.P50LatencyMs,
				P95LatencyMs:        r.P95LatencyMs,
				P99LatencyMs:        r.P99LatencyMs,
				LastSuccessAt:       toTimestamptz(r.LastSuccessAt),
				LastFailureAt:       toTimestamptz(r.LastFailureAt),
			}); err != nil {
				return upserted, err
			}
			upserted++
		}
	}
	_ = m.LoadSnapshotsFromDB(ctx)
	return upserted, nil
}

func toTimestamptz(v any) pgtype.Timestamptz {
	if v == nil {
		return pgtype.Timestamptz{}
	}
	if t, ok := v.(time.Time); ok && !t.IsZero() {
		return pgtype.Timestamptz{Time: t, Valid: true}
	}
	return pgtype.Timestamptz{}
}

func windowDuration(label string) time.Duration {
	switch label {
	case "5m":
		return 5 * time.Minute
	case "15m":
		return 15 * time.Minute
	case "1h":
		return time.Hour
	case "24h":
		return 24 * time.Hour
	case "7d":
		return 7 * 24 * time.Hour
	default:
		return 15 * time.Minute
	}
}

func percentileSorted(sorted []int, q float64) int {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(q*float64(len(sorted)-1) + 0.5)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}
