package routing

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/wallet/walletdb"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	goredis "github.com/redis/go-redis/v9"
)

var (
	metricCircuitTransitions = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_provider_circuit_transitions_total",
		Help: "Total provider circuit-breaker state transitions.",
	}, []string{"provider", "from", "to"})
	metricCircuitState = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "paynest_provider_circuit_state",
		Help: "Current provider circuit-breaker state (0=CLOSED, 1=HALF_OPEN, 2=OPEN).",
	}, []string{"provider"})
)

// CircuitConfig defines fault-isolation thresholds and recovery behavior for a provider.
type CircuitConfig struct {
	FailureThreshold         int           `json:"failure_threshold"`
	FailureWindow            time.Duration `json:"failure_window"`
	OpenDuration             time.Duration `json:"open_duration"`
	HalfOpenMaxProbes        int           `json:"half_open_max_probes"`
	RecoverySuccessThreshold int           `json:"recovery_success_threshold"`
}

// DefaultCircuitConfig provides balanced defaults that prevent immediate flapping
// and unbounded half-open probe floods.
func DefaultCircuitConfig() CircuitConfig {
	return CircuitConfig{
		FailureThreshold:         5,
		FailureWindow:            60 * time.Second,
		OpenDuration:             30 * time.Second,
		HalfOpenMaxProbes:        2,
		RecoverySuccessThreshold: 2,
	}
}

// Normalize validates and bounds CircuitConfig values safely.
func (c CircuitConfig) Normalize() CircuitConfig {
	d := DefaultCircuitConfig()
	if c.FailureThreshold < 1 {
		c.FailureThreshold = d.FailureThreshold
	}
	if c.FailureWindow <= 0 {
		c.FailureWindow = d.FailureWindow
	}
	if c.OpenDuration <= 0 {
		c.OpenDuration = d.OpenDuration
	}
	if c.HalfOpenMaxProbes < 1 {
		c.HalfOpenMaxProbes = d.HalfOpenMaxProbes
	}
	if c.HalfOpenMaxProbes > 20 {
		c.HalfOpenMaxProbes = 20
	}
	if c.RecoverySuccessThreshold < 1 {
		c.RecoverySuccessThreshold = d.RecoverySuccessThreshold
	}
	if c.RecoverySuccessThreshold > c.HalfOpenMaxProbes {
		c.HalfOpenMaxProbes = c.RecoverySuccessThreshold
	}
	return c
}

type cbInternal struct {
	state              CircuitState
	failureTimestamps  []time.Time
	consecutiveFailure int
	halfOpenProbes     int // active probes admitted in current half-open cycle
	halfOpenSuccesses  int
	openedAt           *time.Time
	openUntil          *time.Time
	lastFailureAt      *time.Time
	lastSuccessAt      *time.Time
	lastReason         string
}

// CircuitManager coordinates per-provider CLOSED -> OPEN -> HALF_OPEN -> CLOSED state
// transitions across instances using Redis shared state when available alongside durable
// PostgreSQL persistence in provider_circuit_states & circuit_breaker_events.
type CircuitManager struct {
	mu      sync.Mutex
	pool    *pgxpool.Pool
	redis   *goredis.Client
	now     func() time.Time
	configs map[string]CircuitConfig
	states  map[string]*cbInternal
}

// NewCircuitManager constructs a CircuitManager backed optionally by PostgreSQL and Redis.
func NewCircuitManager(pool *pgxpool.Pool, rdb *goredis.Client) *CircuitManager {
	return &CircuitManager{
		pool:    pool,
		redis:   rdb,
		now:     func() time.Time { return time.Now().UTC() },
		configs: make(map[string]CircuitConfig),
		states:  make(map[string]*cbInternal),
	}
}

// SetClock overrides time source cleanly in deterministic unit/scenario tests.
func (m *CircuitManager) SetClock(fn func() time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if fn != nil {
		m.now = fn
	}
}

// Configure sets a provider-specific CircuitConfig override.
func (m *CircuitManager) Configure(providerCode string, cfg CircuitConfig) {
	code := strings.ToLower(strings.TrimSpace(providerCode))
	m.mu.Lock()
	defer m.mu.Unlock()
	m.configs[code] = cfg.Normalize()
}

func (m *CircuitManager) configFor(code string) CircuitConfig {
	if cfg, ok := m.configs[code]; ok {
		return cfg
	}
	return DefaultCircuitConfig()
}

func (m *CircuitManager) getOrInit(ctx context.Context, code string) *cbInternal {
	if st, ok := m.states[code]; ok {
		return st
	}
	st := &cbInternal{state: CircuitClosed}
	if m.redis != nil {
		if loaded, ok := m.loadRedis(ctx, code); ok {
			st = loaded
			m.states[code] = st
			return st
		}
	}
	if m.pool != nil {
		if row, err := walletdb.New(m.pool).GetCircuitState(ctx, code); err == nil {
			st = fromDBCircuit(row)
		}
	}
	m.states[code] = st
	return st
}

// Snapshot evaluates elapsed cooldown (OPEN -> HALF_OPEN if OpenUntil expired) and
// returns current CircuitSnapshot for routing decisions.
func (m *CircuitManager) Snapshot(ctx context.Context, providerCode string) CircuitSnapshot {
	code := strings.ToLower(strings.TrimSpace(providerCode))
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	cfg := m.configFor(code)
	// Refresh from Redis when active so cross-instance state stays consistent.
	if m.redis != nil {
		if loaded, ok := m.loadRedis(ctx, code); ok {
			m.states[code] = loaded
		}
	}
	st := m.getOrInit(ctx, code)
	st.failureTimestamps = pruneWindow(st.failureTimestamps, now.Add(-cfg.FailureWindow))

	if st.state == CircuitOpen && st.openUntil != nil && !now.Before(*st.openUntil) {
		prev := st.state
		st.state = CircuitHalfOpen
		st.halfOpenProbes = 0
		st.halfOpenSuccesses = 0
		m.clearRedisProbes(ctx, code)
		m.persistTransitionLocked(ctx, code, st, prev, CircuitHalfOpen, "open duration elapsed; entering half-open recovery", "system")
	}

	return toCircuitSnapshot(code, cfg, st)
}

// AllowRequest checks whether a call to providerCode may proceed, atomically claiming
// one probe slot when in HALF_OPEN across local and Redis-coordinated instances.
func (m *CircuitManager) AllowRequest(ctx context.Context, providerCode string) (bool, CircuitState) {
	code := strings.ToLower(strings.TrimSpace(providerCode))
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	cfg := m.configFor(code)
	if m.redis != nil {
		if loaded, ok := m.loadRedis(ctx, code); ok {
			m.states[code] = loaded
		}
	}
	st := m.getOrInit(ctx, code)
	if st.state == CircuitOpen && st.openUntil != nil && !now.Before(*st.openUntil) {
		prev := st.state
		st.state = CircuitHalfOpen
		st.halfOpenProbes = 0
		st.halfOpenSuccesses = 0
		m.clearRedisProbes(ctx, code)
		m.persistTransitionLocked(ctx, code, st, prev, CircuitHalfOpen, "open duration elapsed; entering half-open recovery", "system")
	}

	switch st.state {
	case CircuitOpen:
		return false, CircuitOpen
	case CircuitHalfOpen:
		if m.redis != nil {
			allowed, ok := m.claimRedisProbe(ctx, code, cfg.HalfOpenMaxProbes, cfg.OpenDuration)
			if ok {
				if allowed {
					st.halfOpenProbes++
					m.saveRedis(ctx, code, st)
					return true, CircuitHalfOpen
				}
				return false, CircuitHalfOpen
			}
		}
		if st.halfOpenProbes >= cfg.HalfOpenMaxProbes {
			return false, CircuitHalfOpen
		}
		st.halfOpenProbes++
		m.persistStateOnlyLocked(ctx, code, st)
		return true, CircuitHalfOpen
	default:
		return true, CircuitClosed
	}
}

// RecordSuccess updates provider health metrics on a successful or accepted-pending
// infrastructure response, closing HALF_OPEN circuits once RecoverySuccessThreshold is met.
func (m *CircuitManager) RecordSuccess(ctx context.Context, providerCode string) CircuitSnapshot {
	code := strings.ToLower(strings.TrimSpace(providerCode))
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	cfg := m.configFor(code)
	if m.redis != nil {
		if loaded, ok := m.loadRedis(ctx, code); ok {
			m.states[code] = loaded
		}
	}
	st := m.getOrInit(ctx, code)
	st.lastSuccessAt = &now
	st.consecutiveFailure = 0

	switch st.state {
	case CircuitHalfOpen:
		st.halfOpenSuccesses++
		if st.halfOpenSuccesses >= cfg.RecoverySuccessThreshold {
			prev := st.state
			st.state = CircuitClosed
			st.failureTimestamps = nil
			st.halfOpenProbes = 0
			st.halfOpenSuccesses = 0
			st.openedAt = nil
			st.openUntil = nil
			st.lastReason = ""
			m.clearRedisProbes(ctx, code)
			m.persistTransitionLocked(ctx, code, st, prev, CircuitClosed, "half-open recovery probes succeeded", "system")
		} else {
			m.persistStateOnlyLocked(ctx, code, st)
		}
	case CircuitClosed:
		st.failureTimestamps = pruneWindow(st.failureTimestamps, now.Add(-cfg.FailureWindow))
		m.persistStateOnlyLocked(ctx, code, st)
	}
	return toCircuitSnapshot(code, cfg, st)
}

// RecordFailure evaluates a provider failure using FailureClass policy.
// Customer declines and invalid request errors are NOT counted toward opening the circuit.
func (m *CircuitManager) RecordFailure(ctx context.Context, providerCode string, class provider.FailureClass, reason string) CircuitSnapshot {
	code := strings.ToLower(strings.TrimSpace(providerCode))
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	cfg := m.configFor(code)
	if m.redis != nil {
		if loaded, ok := m.loadRedis(ctx, code); ok {
			m.states[code] = loaded
		}
	}
	st := m.getOrInit(ctx, code)

	if !class.IsCircuitTripping() {
		return toCircuitSnapshot(code, cfg, st)
	}

	st.lastFailureAt = &now
	st.consecutiveFailure++
	st.lastReason = fmt.Sprintf("%s: %s", class, strings.TrimSpace(reason))
	st.failureTimestamps = append(pruneWindow(st.failureTimestamps, now.Add(-cfg.FailureWindow)), now)

	switch st.state {
	case CircuitHalfOpen:
		// Half-open probe failed: reopen immediately cleanly.
		prev := st.state
		until := now.Add(cfg.OpenDuration)
		st.state = CircuitOpen
		st.openedAt = &now
		st.openUntil = &until
		st.halfOpenProbes = 0
		st.halfOpenSuccesses = 0
		m.clearRedisProbes(ctx, code)
		m.persistTransitionLocked(ctx, code, st, prev, CircuitOpen, "half-open probe failed: "+st.lastReason, "system")
	case CircuitClosed:
		if len(st.failureTimestamps) >= cfg.FailureThreshold {
			prev := st.state
			until := now.Add(cfg.OpenDuration)
			st.state = CircuitOpen
			st.openedAt = &now
			st.openUntil = &until
			st.halfOpenProbes = 0
			st.halfOpenSuccesses = 0
			m.persistTransitionLocked(ctx, code, st, prev, CircuitOpen, fmt.Sprintf("failure threshold %d exceeded within %s (%s)", cfg.FailureThreshold, cfg.FailureWindow, st.lastReason), "system")
		} else {
			m.persistStateOnlyLocked(ctx, code, st)
		}
	case CircuitOpen:
		m.persistStateOnlyLocked(ctx, code, st)
	}
	return toCircuitSnapshot(code, cfg, st)
}

// Reset performs an administrative manual reset of providerCode back to CLOSED,
// recording an immutable audit event.
func (m *CircuitManager) Reset(ctx context.Context, providerCode, actor, reason string) (CircuitSnapshot, error) {
	code := strings.ToLower(strings.TrimSpace(providerCode))
	if code == "" {
		return CircuitSnapshot{}, fmt.Errorf("provider code is required")
	}
	if strings.TrimSpace(actor) == "" {
		actor = "admin"
	}
	if strings.TrimSpace(reason) == "" {
		reason = "manual administrative circuit-breaker reset"
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	cfg := m.configFor(code)
	st := m.getOrInit(ctx, code)
	prev := st.state
	st.state = CircuitClosed
	st.failureTimestamps = nil
	st.consecutiveFailure = 0
	st.halfOpenProbes = 0
	st.halfOpenSuccesses = 0
	st.openedAt = nil
	st.openUntil = nil
	st.lastReason = ""
	m.clearRedisProbes(ctx, code)
	m.persistTransitionLocked(ctx, code, st, prev, CircuitClosed, reason, actor)
	return toCircuitSnapshot(code, cfg, st), nil
}

func (m *CircuitManager) persistTransitionLocked(ctx context.Context, code string, st *cbInternal, from, to CircuitState, reason, actor string) {
	metricCircuitTransitions.WithLabelValues(code, string(from), string(to)).Inc()
	metricCircuitState.WithLabelValues(code).Set(circuitGaugeVal(to))
	m.persistStateOnlyLocked(ctx, code, st)
	if m.pool == nil {
		return
	}
	_, _ = walletdb.New(m.pool).InsertCircuitBreakerEvent(ctx, walletdb.InsertCircuitBreakerEventParams{
		ProviderCode:  code,
		PreviousState: string(from),
		NewState:      string(to),
		Reason:        reason,
		FailureCount:  int32(len(st.failureTimestamps)),
		Actor:         actor,
	})
}

func (m *CircuitManager) persistStateOnlyLocked(ctx context.Context, code string, st *cbInternal) {
	metricCircuitState.WithLabelValues(code).Set(circuitGaugeVal(st.state))
	if m.redis != nil {
		m.saveRedis(ctx, code, st)
	}
	if m.pool == nil {
		return
	}
	_, _ = walletdb.New(m.pool).UpsertCircuitState(ctx, walletdb.UpsertCircuitStateParams{
		ProviderCode:        code,
		State:               string(st.state),
		FailureCount:        int32(len(st.failureTimestamps)),
		ConsecutiveFailures: int32(st.consecutiveFailure),
		HalfOpenProbes:      int32(st.halfOpenProbes),
		HalfOpenSuccesses:   int32(st.halfOpenSuccesses),
		OpenedAt:            toPgTime(st.openedAt),
		OpenUntil:           toPgTime(st.openUntil),
		LastFailureAt:       toPgTime(st.lastFailureAt),
		LastSuccessAt:       toPgTime(st.lastSuccessAt),
		LastFailureReason:   st.lastReason,
	})
}

type redisCBPayload struct {
	State              CircuitState `json:"s"`
	FailureTimestamps  []int64      `json:"ft,omitempty"`
	ConsecutiveFailure int          `json:"cf"`
	HalfOpenProbes     int          `json:"hp"`
	HalfOpenSuccesses  int          `json:"hs"`
	OpenedAtUnixNano   int64        `json:"oa,omitempty"`
	OpenUntilUnixNano  int64        `json:"ou,omitempty"`
	LastFailureNano    int64        `json:"lf,omitempty"`
	LastSuccessNano    int64        `json:"ls,omitempty"`
	LastReason         string       `json:"lr,omitempty"`
}

func (m *CircuitManager) saveRedis(ctx context.Context, code string, st *cbInternal) {
	p := redisCBPayload{
		State:              st.state,
		ConsecutiveFailure: st.consecutiveFailure,
		HalfOpenProbes:     st.halfOpenProbes,
		HalfOpenSuccesses:  st.halfOpenSuccesses,
		LastReason:         st.lastReason,
	}
	for _, ts := range st.failureTimestamps {
		p.FailureTimestamps = append(p.FailureTimestamps, ts.UnixNano())
	}
	if st.openedAt != nil {
		p.OpenedAtUnixNano = st.openedAt.UnixNano()
	}
	if st.openUntil != nil {
		p.OpenUntilUnixNano = st.openUntil.UnixNano()
	}
	if st.lastFailureAt != nil {
		p.LastFailureNano = st.lastFailureAt.UnixNano()
	}
	if st.lastSuccessAt != nil {
		p.LastSuccessNano = st.lastSuccessAt.UnixNano()
	}
	b, err := json.Marshal(p)
	if err != nil {
		return
	}
	_ = m.redis.Set(ctx, "paynest:routing:cb:"+code, b, 24*time.Hour).Err()
}

func (m *CircuitManager) loadRedis(ctx context.Context, code string) (*cbInternal, bool) {
	raw, err := m.redis.Get(ctx, "paynest:routing:cb:"+code).Bytes()
	if err != nil {
		return nil, false
	}
	var p redisCBPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, false
	}
	st := &cbInternal{
		state:              p.State,
		consecutiveFailure: p.ConsecutiveFailure,
		halfOpenProbes:     p.HalfOpenProbes,
		halfOpenSuccesses:  p.HalfOpenSuccesses,
		lastReason:         p.LastReason,
	}
	if st.state == "" {
		st.state = CircuitClosed
	}
	for _, ns := range p.FailureTimestamps {
		st.failureTimestamps = append(st.failureTimestamps, time.Unix(0, ns).UTC())
	}
	if p.OpenedAtUnixNano > 0 {
		t := time.Unix(0, p.OpenedAtUnixNano).UTC()
		st.openedAt = &t
	}
	if p.OpenUntilUnixNano > 0 {
		t := time.Unix(0, p.OpenUntilUnixNano).UTC()
		st.openUntil = &t
	}
	if p.LastFailureNano > 0 {
		t := time.Unix(0, p.LastFailureNano).UTC()
		st.lastFailureAt = &t
	}
	if p.LastSuccessNano > 0 {
		t := time.Unix(0, p.LastSuccessNano).UTC()
		st.lastSuccessAt = &t
	}
	return st, true
}

func (m *CircuitManager) claimRedisProbe(ctx context.Context, code string, maxProbes int, ttl time.Duration) (allowed bool, ok bool) {
	key := "paynest:routing:cb:probes:" + code
	n, err := m.redis.Incr(ctx, key).Result()
	if err != nil {
		return false, false
	}
	if n == 1 {
		if ttl < 5*time.Second {
			ttl = 5 * time.Second
		}
		_ = m.redis.Expire(ctx, key, ttl).Err()
	}
	if int(n) > maxProbes {
		_ = m.redis.Decr(ctx, key).Err()
		return false, true
	}
	return true, true
}

func (m *CircuitManager) clearRedisProbes(ctx context.Context, code string) {
	if m.redis != nil {
		_ = m.redis.Del(ctx, "paynest:routing:cb:probes:"+code).Err()
	}
}

func pruneWindow(ts []time.Time, cutoff time.Time) []time.Time {
	if len(ts) == 0 {
		return nil
	}
	idx := 0
	for idx < len(ts) && ts[idx].Before(cutoff) {
		idx++
	}
	if idx == len(ts) {
		return nil
	}
	return slices.Clone(ts[idx:])
}

func fromDBCircuit(row walletdb.ProviderCircuitState) *cbInternal {
	st := &cbInternal{
		state:              CircuitState(row.State),
		consecutiveFailure: int(row.ConsecutiveFailures),
		halfOpenProbes:     int(row.HalfOpenProbes),
		halfOpenSuccesses:  int(row.HalfOpenSuccesses),
		lastReason:         row.LastFailureReason,
	}
	if row.OpenedAt.Valid {
		t := row.OpenedAt.Time
		st.openedAt = &t
	}
	if row.OpenUntil.Valid {
		t := row.OpenUntil.Time
		st.openUntil = &t
	}
	if row.LastFailureAt.Valid {
		t := row.LastFailureAt.Time
		st.lastFailureAt = &t
	}
	if row.LastSuccessAt.Valid {
		t := row.LastSuccessAt.Time
		st.lastSuccessAt = &t
	}
	return st
}

func toCircuitSnapshot(code string, cfg CircuitConfig, st *cbInternal) CircuitSnapshot {
	return CircuitSnapshot{
		ProviderCode:        code,
		State:               st.state,
		FailureCount:        len(st.failureTimestamps),
		ConsecutiveFailures: st.consecutiveFailure,
		HalfOpenProbes:      st.halfOpenProbes,
		HalfOpenSuccesses:   st.halfOpenSuccesses,
		HalfOpenMaxProbes:   cfg.HalfOpenMaxProbes,
		OpenedAt:            st.openedAt,
		OpenUntil:           st.openUntil,
		LastFailureAt:       st.lastFailureAt,
		LastSuccessAt:       st.lastSuccessAt,
		LastFailureReason:   st.lastReason,
	}
}

func toPgTime(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: *t, Valid: true}
}

func circuitGaugeVal(st CircuitState) float64 {
	switch st {
	case CircuitHalfOpen:
		return 1
	case CircuitOpen:
		return 2
	default:
		return 0
	}
}
