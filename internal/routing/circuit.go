package routing

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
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
	metricCircuitRedisErrors = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "paynest_routing_circuit_redis_errors_total",
		Help: "Redis coordination errors encountered by the distributed circuit breaker, by operation.",
	}, []string{"operation"})
)

const luaCircuitHelpers = `
local function ensure_hash(k)
  if redis.call('EXISTS', k) == 0 then
    return false
  end
  local t = redis.call('TYPE', k)
  if t and t.ok ~= 'hash' then
    redis.call('DEL', k)
    return false
  end
  return true
end

local function load_hash(k)
  local raw = redis.call('HGETALL', k)
  local h = {}
  for i = 1, #raw, 2 do
    h[raw[i]] = raw[i + 1]
  end
  return h
end

local function fmt_int(v)
  return string.format('%.0f', math.floor(tonumber(v) or 0))
end

local function prune_ft(ft_str, cutoff)
  if not ft_str or ft_str == '' then
    return '', 0, false
  end
  local kept = {}
  local orig = 0
  for token in string.gmatch(ft_str, '([^,]+)') do
    orig = orig + 1
    local v = tonumber(token)
    if v and v >= cutoff then
      kept[#kept + 1] = fmt_int(v)
    end
  end
  return table.concat(kept, ','), #kept, (#kept ~= orig)
end
`

// cbHydrateScript initializes Redis hash state strictly if absent so concurrent
// cold starts never overwrite newer state or reset an active probe counter.
// KEYS[1] = state hash key, KEYS[2] = probe lease key
// ARGV: state, epoch, ft, cf, hp, hs, oa, ou, lf, ls, lr, keyTTLSec, probeTTLSec
var cbHydrateScript = goredis.NewScript(luaCircuitHelpers + `
if ensure_hash(KEYS[1]) then
  return 'EXISTS'
end
redis.call('HSET', KEYS[1],
  'state', ARGV[1],
  'epoch', ARGV[2],
  'ft', ARGV[3],
  'cf', ARGV[4],
  'hp', ARGV[5],
  'hs', ARGV[6],
  'oa', ARGV[7],
  'ou', ARGV[8],
  'lf', ARGV[9],
  'ls', ARGV[10],
  'lr', ARGV[11]
)
redis.call('EXPIRE', KEYS[1], tonumber(ARGV[12]))
if ARGV[1] == 'HALF_OPEN' and tonumber(ARGV[5]) and tonumber(ARGV[5]) > 0 then
  if redis.call('EXISTS', KEYS[2]) == 0 then
    redis.call('SET', KEYS[2], ARGV[2] .. ':' .. ARGV[5], 'EX', tonumber(ARGV[13]))
  end
else
  redis.call('DEL', KEYS[2])
end
return 'HYDRATED'
`)

// cbAllowScript atomically prunes old failure timestamps, performs a single-winner
// OPEN -> HALF_OPEN recovery transition with a monotonic epoch bump, and admits at
// most HalfOpenMaxProbes probes across all instances using an atomic expiring key.
// KEYS[1] = state hash key, KEYS[2] = probe lease key
// ARGV: nowUs, windowUs, maxProbes, keyTTLSec, probeTTLSec, mode(1=allow, 0=snapshot)
var cbAllowScript = goredis.NewScript(luaCircuitHelpers + `
if not ensure_hash(KEYS[1]) then
  return {'MISSING'}
end
local h = load_hash(KEYS[1])
local state = h['state'] or 'CLOSED'
local epoch = tonumber(h['epoch']) or 1
local cf = tonumber(h['cf']) or 0
local hp = tonumber(h['hp']) or 0
local hs = tonumber(h['hs']) or 0
local oa = tonumber(h['oa']) or 0
local ou = tonumber(h['ou']) or 0
local lf = tonumber(h['lf']) or 0
local ls = tonumber(h['ls']) or 0
local lr = h['lr'] or ''

local nowUs = tonumber(ARGV[1])
local cutoff = nowUs - tonumber(ARGV[2])
local ft, _, ftChanged = prune_ft(h['ft'] or '', cutoff)
if ftChanged then
  redis.call('HSET', KEYS[1], 'ft', ft)
end

local transitioned = 0
local prevState = state
local reason = ''
if state == 'OPEN' and ou > 0 and nowUs >= ou then
  state = 'HALF_OPEN'
  epoch = epoch + 1
  hp = 0
  hs = 0
  transitioned = 1
  reason = 'open duration elapsed; entering half-open recovery'
  redis.call('HSET', KEYS[1], 'state', state, 'epoch', tostring(epoch), 'hp', '0', 'hs', '0')
  redis.call('DEL', KEYS[2])
end

local allowed = 0
local maxProbes = tonumber(ARGV[3]) or 1
local probeTTL = tonumber(ARGV[5]) or 5
local mode = tonumber(ARGV[6]) or 0

if state == 'CLOSED' then
  allowed = 1
elseif state == 'OPEN' then
  allowed = 0
elseif state == 'HALF_OPEN' then
  local activeProbes = 0
  local pval = redis.call('GET', KEYS[2])
  if pval then
    local pe, pc = string.match(pval, '^(%d+):(%d+)$')
    if tonumber(pe) == epoch then
      activeProbes = tonumber(pc) or 0
    end
  end
  if hp ~= activeProbes then
    hp = activeProbes
    redis.call('HSET', KEYS[1], 'hp', tostring(hp))
  end
  if mode == 1 and hp < maxProbes then
    hp = hp + 1
    allowed = 1
    redis.call('HSET', KEYS[1], 'hp', tostring(hp))
    local pkeyVal = tostring(epoch) .. ':' .. tostring(hp)
    local pttl = redis.call('TTL', KEYS[2])
    if pval and pttl > 0 then
      local pe = string.match(pval, '^(%d+):')
      if tonumber(pe) == epoch then
        redis.call('SET', KEYS[2], pkeyVal, 'EX', pttl)
      else
        redis.call('SET', KEYS[2], pkeyVal, 'EX', probeTTL)
      end
    else
      redis.call('SET', KEYS[2], pkeyVal, 'EX', probeTTL)
    end
  end
end

redis.call('EXPIRE', KEYS[1], tonumber(ARGV[4]))
return {'OK', fmt_int(allowed), state, fmt_int(epoch), ft, fmt_int(cf), fmt_int(hp), fmt_int(hs), fmt_int(oa), fmt_int(ou), fmt_int(lf), fmt_int(ls), lr, fmt_int(transitioned), prevState, reason}
`)

// cbSuccessScript atomically records a successful probe and closes HALF_OPEN cleanly
// once RecoverySuccessThreshold is met, incrementing epoch and clearing probe leases.
// KEYS[1] = state hash key, KEYS[2] = probe lease key
// ARGV: nowUs, windowUs, recoveryThreshold, keyTTLSec
var cbSuccessScript = goredis.NewScript(luaCircuitHelpers + `
if not ensure_hash(KEYS[1]) then
  return {'MISSING'}
end
local h = load_hash(KEYS[1])
local state = h['state'] or 'CLOSED'
local epoch = tonumber(h['epoch']) or 1
local ft = h['ft'] or ''
local cf = 0
local hp = tonumber(h['hp']) or 0
local hs = tonumber(h['hs']) or 0
local oa = tonumber(h['oa']) or 0
local ou = tonumber(h['ou']) or 0
local lf = tonumber(h['lf']) or 0
local ls = tonumber(ARGV[1])
local lr = h['lr'] or ''

local recoveryThreshold = tonumber(ARGV[3]) or 1
local transitioned = 0
local prevState = state
local reason = ''

if state == 'HALF_OPEN' then
  hs = hs + 1
  if hs >= recoveryThreshold then
    state = 'CLOSED'
    epoch = epoch + 1
    ft = ''
    hp = 0
    hs = 0
    oa = 0
    ou = 0
    lr = ''
    transitioned = 1
    reason = 'half-open recovery probes succeeded'
    redis.call('DEL', KEYS[2])
  end
elseif state == 'CLOSED' then
  ft = select(1, prune_ft(ft, ls - tonumber(ARGV[2])))
end

redis.call('HSET', KEYS[1],
  'state', state,
  'epoch', fmt_int(epoch),
  'ft', ft,
  'cf', '0',
  'hp', fmt_int(hp),
  'hs', fmt_int(hs),
  'oa', fmt_int(oa),
  'ou', fmt_int(ou),
  'lf', fmt_int(lf),
  'ls', fmt_int(ls),
  'lr', lr
)
redis.call('EXPIRE', KEYS[1], tonumber(ARGV[4]))
return {'OK', '1', state, fmt_int(epoch), ft, '0', fmt_int(hp), fmt_int(hs), fmt_int(oa), fmt_int(ou), fmt_int(lf), fmt_int(ls), lr, fmt_int(transitioned), prevState, reason}
`)

// cbFailureScript atomically records an infrastructure failure, trips CLOSED -> OPEN
// or reopens HALF_OPEN -> OPEN immediately with a bumped epoch and cleared probe lease.
// KEYS[1] = state hash key, KEYS[2] = probe lease key
// ARGV: nowUs, windowUs, failureThreshold, openDurationUs, lastReason, keyTTLSec
var cbFailureScript = goredis.NewScript(luaCircuitHelpers + `
if not ensure_hash(KEYS[1]) then
  return {'MISSING'}
end
local h = load_hash(KEYS[1])
local state = h['state'] or 'CLOSED'
local epoch = tonumber(h['epoch']) or 1
local cf = (tonumber(h['cf']) or 0) + 1
local hp = tonumber(h['hp']) or 0
local hs = tonumber(h['hs']) or 0
local oa = tonumber(h['oa']) or 0
local ou = tonumber(h['ou']) or 0
local lf = tonumber(ARGV[1])
local ls = tonumber(h['ls']) or 0
local lr = ARGV[5]

local ft, ftCount = prune_ft(h['ft'] or '', lf - tonumber(ARGV[2]))
if ft == '' then
  ft = fmt_int(lf)
else
  ft = ft .. ',' .. fmt_int(lf)
end
ftCount = ftCount + 1

local failureThreshold = tonumber(ARGV[3]) or 1
local openDurationUs = tonumber(ARGV[4])
local transitioned = 0
local prevState = state
local reason = ''

if state == 'HALF_OPEN' then
  state = 'OPEN'
  epoch = epoch + 1
  oa = lf
  ou = lf + openDurationUs
  hp = 0
  hs = 0
  transitioned = 1
  reason = 'half-open probe failed: ' .. lr
  redis.call('DEL', KEYS[2])
elseif state == 'CLOSED' and ftCount >= failureThreshold then
  state = 'OPEN'
  epoch = epoch + 1
  oa = lf
  ou = lf + openDurationUs
  hp = 0
  hs = 0
  transitioned = 1
  reason = string.format('failure threshold %d exceeded (%s)', failureThreshold, lr)
  redis.call('DEL', KEYS[2])
end

redis.call('HSET', KEYS[1],
  'state', state,
  'epoch', fmt_int(epoch),
  'ft', ft,
  'cf', fmt_int(cf),
  'hp', fmt_int(hp),
  'hs', fmt_int(hs),
  'oa', fmt_int(oa),
  'ou', fmt_int(ou),
  'lf', fmt_int(lf),
  'ls', fmt_int(ls),
  'lr', lr
)
redis.call('EXPIRE', KEYS[1], tonumber(ARGV[6]))
return {'OK', '0', state, fmt_int(epoch), ft, fmt_int(cf), fmt_int(hp), fmt_int(hs), fmt_int(oa), fmt_int(ou), fmt_int(lf), fmt_int(ls), lr, fmt_int(transitioned), prevState, reason}
`)

// cbResetScript atomically resets the circuit back to CLOSED, incrementing epoch
// and deleting any active half-open probe lease.
// KEYS[1] = state hash key, KEYS[2] = probe lease key
// ARGV: keyTTLSec
var cbResetScript = goredis.NewScript(luaCircuitHelpers + `
local prevState = 'CLOSED'
local epoch = 1
local lf = 0
local ls = 0
if ensure_hash(KEYS[1]) then
  local h = load_hash(KEYS[1])
  prevState = h['state'] or 'CLOSED'
  epoch = (tonumber(h['epoch']) or 1) + 1
  lf = tonumber(h['lf']) or 0
  ls = tonumber(h['ls']) or 0
end
redis.call('HSET', KEYS[1],
  'state', 'CLOSED',
  'epoch', fmt_int(epoch),
  'ft', '',
  'cf', '0',
  'hp', '0',
  'hs', '0',
  'oa', '0',
  'ou', '0',
  'lf', fmt_int(lf),
  'ls', fmt_int(ls),
  'lr', ''
)
redis.call('DEL', KEYS[2])
redis.call('EXPIRE', KEYS[1], tonumber(ARGV[1]))
return {'OK', '1', 'CLOSED', fmt_int(epoch), '', '0', '0', '0', '0', '0', fmt_int(lf), fmt_int(ls), '', '1', prevState, 'manual reset'}
`)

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
	epoch              int64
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
// transitions across instances using atomic Redis Lua state/epoch/probe scripts when
// Redis is configured, backed by durable PostgreSQL persistence in provider_circuit_states
// and circuit_breaker_events.
//
// Fail-safe policy when Redis is configured (`redis != nil`) but temporarily unreachable:
//   - Known OPEN or HALF_OPEN states (cached locally or loaded from PostgreSQL) fail CLOSED
//     (`AllowRequest` returns false): replicas never independently promote OPEN -> HALF_OPEN
//     and never fall back to local per-instance probe counters when coordination is impaired.
//   - Confirmed CLOSED states continue permitting traffic and persist any newly observed
//     failures locally and in PostgreSQL (tripping to OPEN -> failing closed until recovery).
type CircuitManager struct {
	mu       sync.Mutex
	pool     *pgxpool.Pool
	redis    *goredis.Client
	now      func() time.Time
	probeTTL time.Duration
	configs  map[string]CircuitConfig
	states   map[string]*cbInternal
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

// SetProbeLeaseTTL overrides the Redis lease TTL for HALF_OPEN probe keys in tests.
func (m *CircuitManager) SetProbeLeaseTTL(d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.probeTTL = d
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

func (m *CircuitManager) keyTTLs(cfg CircuitConfig) (keyTTLSec, probeTTLSec int64) {
	keyTTLSec = int64(math.Ceil((cfg.OpenDuration * 4).Seconds()))
	if keyTTLSec < 86400 {
		keyTTLSec = 86400
	}
	if m.probeTTL > 0 {
		probeTTLSec = int64(math.Ceil(m.probeTTL.Seconds()))
		if probeTTLSec < 1 {
			probeTTLSec = 1
		}
		return keyTTLSec, probeTTLSec
	}
	probeTTLSec = int64(math.Ceil(cfg.OpenDuration.Seconds()))
	if probeTTLSec < 5 {
		probeTTLSec = 5
	}
	return keyTTLSec, probeTTLSec
}

func cbStateKey(code string) string { return "paynest:routing:cb:" + code }
func cbProbeKey(code string) string { return "paynest:routing:cb:probes:" + code }

func (m *CircuitManager) getOrInitLocal(ctx context.Context, code string) *cbInternal {
	if st, ok := m.states[code]; ok {
		if st.epoch <= 0 {
			st.epoch = 1
		}
		return st
	}
	st := m.initFromDBOrDefault(ctx, code)
	m.states[code] = st
	return st
}

func (m *CircuitManager) initFromDBOrDefault(ctx context.Context, code string) *cbInternal {
	if m.pool != nil {
		if row, err := walletdb.New(m.pool).GetCircuitState(ctx, code); err == nil {
			return fromDBCircuit(row)
		}
	}
	return &cbInternal{state: CircuitClosed, epoch: 1}
}

// Snapshot evaluates elapsed cooldown (OPEN -> HALF_OPEN if OpenUntil expired) and
// returns current CircuitSnapshot for routing decisions.
func (m *CircuitManager) Snapshot(ctx context.Context, providerCode string) CircuitSnapshot {
	code := strings.ToLower(strings.TrimSpace(providerCode))
	m.mu.Lock()
	now := m.now()
	cfg := m.configFor(code)
	rdb := m.redis
	keyTTL, probeTTL := m.keyTTLs(cfg)
	m.mu.Unlock()

	if rdb != nil {
		st, transitioned, prev, reason, err := m.runAllowRedis(ctx, rdb, code, now, cfg, keyTTL, probeTTL)
		if err == nil {
			m.mu.Lock()
			m.states[code] = st
			if transitioned {
				m.persistPGTransitionLocked(ctx, code, st, prev, st.state, reason, "system")
			} else {
				metricCircuitState.WithLabelValues(code).Set(circuitGaugeVal(st.state))
			}
			m.mu.Unlock()
			return toCircuitSnapshot(code, cfg, st)
		}
		metricCircuitRedisErrors.WithLabelValues("snapshot").Inc()
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.getOrInitLocal(ctx, code)
	st.failureTimestamps = pruneWindow(st.failureTimestamps, now.Add(-cfg.FailureWindow))

	// Only single-node mode (m.redis == nil) promotes OPEN -> HALF_OPEN locally.
	if m.redis == nil && st.state == CircuitOpen && st.openUntil != nil && !now.Before(*st.openUntil) {
		prev := st.state
		st.state = CircuitHalfOpen
		st.epoch++
		st.halfOpenProbes = 0
		st.halfOpenSuccesses = 0
		m.persistPGTransitionLocked(ctx, code, st, prev, CircuitHalfOpen, "open duration elapsed; entering half-open recovery", "system")
	}

	return toCircuitSnapshot(code, cfg, st)
}

// AllowRequest checks whether a call to providerCode may proceed, atomically claiming
// one probe slot when in HALF_OPEN across local and Redis-coordinated instances.
func (m *CircuitManager) AllowRequest(ctx context.Context, providerCode string) (bool, CircuitState) {
	code := strings.ToLower(strings.TrimSpace(providerCode))
	m.mu.Lock()
	now := m.now()
	cfg := m.configFor(code)
	rdb := m.redis
	keyTTL, probeTTL := m.keyTTLs(cfg)
	m.mu.Unlock()

	if rdb != nil {
		st, transitioned, prev, reason, allowed, err := m.runAllowRequestRedis(ctx, rdb, code, now, cfg, keyTTL, probeTTL)
		if err == nil {
			m.mu.Lock()
			m.states[code] = st
			if transitioned {
				m.persistPGTransitionLocked(ctx, code, st, prev, st.state, reason, "system")
			} else if allowed && st.state == CircuitHalfOpen {
				m.persistPGStateOnlyLocked(ctx, code, st)
			}
			m.mu.Unlock()
			return allowed, st.state
		}
		metricCircuitRedisErrors.WithLabelValues("allow").Inc()

		// Distributed coordination in Redis is impaired: strictly fail-closed for OPEN
		// and HALF_OPEN states (never admit local uncoordinated half-open probes).
		m.mu.Lock()
		defer m.mu.Unlock()
		fallbackSt := m.latestKnownStateLocked(ctx, code)
		switch fallbackSt.state {
		case CircuitOpen:
			return false, CircuitOpen
		case CircuitHalfOpen:
			return false, CircuitHalfOpen
		default:
			return true, CircuitClosed
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.getOrInitLocal(ctx, code)
	if st.state == CircuitOpen && st.openUntil != nil && !now.Before(*st.openUntil) {
		prev := st.state
		st.state = CircuitHalfOpen
		st.epoch++
		st.halfOpenProbes = 0
		st.halfOpenSuccesses = 0
		m.persistPGTransitionLocked(ctx, code, st, prev, CircuitHalfOpen, "open duration elapsed; entering half-open recovery", "system")
	}

	switch st.state {
	case CircuitOpen:
		return false, CircuitOpen
	case CircuitHalfOpen:
		if st.halfOpenProbes >= cfg.HalfOpenMaxProbes {
			return false, CircuitHalfOpen
		}
		st.halfOpenProbes++
		m.persistPGStateOnlyLocked(ctx, code, st)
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
	now := m.now()
	cfg := m.configFor(code)
	rdb := m.redis
	keyTTL, probeTTL := m.keyTTLs(cfg)
	m.mu.Unlock()

	if rdb != nil {
		st, transitioned, prev, reason, err := m.runSuccessRedis(ctx, rdb, code, now, cfg, keyTTL, probeTTL)
		if err == nil {
			m.mu.Lock()
			m.states[code] = st
			if transitioned {
				m.persistPGTransitionLocked(ctx, code, st, prev, st.state, reason, "system")
			} else {
				m.persistPGStateOnlyLocked(ctx, code, st)
			}
			m.mu.Unlock()
			return toCircuitSnapshot(code, cfg, st)
		}
		metricCircuitRedisErrors.WithLabelValues("record_success").Inc()
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.latestKnownStateLocked(ctx, code)
	st.lastSuccessAt = &now
	st.consecutiveFailure = 0

	switch st.state {
	case CircuitHalfOpen:
		// Without distributed Redis coordination, avoid unsafely promoting HALF_OPEN -> CLOSED
		// across potentially split-brain replicas; persist observation locally/DB only when redis==nil.
		if m.redis == nil {
			st.halfOpenSuccesses++
			if st.halfOpenSuccesses >= cfg.RecoverySuccessThreshold {
				prev := st.state
				st.state = CircuitClosed
				st.epoch++
				st.failureTimestamps = nil
				st.halfOpenProbes = 0
				st.halfOpenSuccesses = 0
				st.openedAt = nil
				st.openUntil = nil
				st.lastReason = ""
				m.persistPGTransitionLocked(ctx, code, st, prev, CircuitClosed, "half-open recovery probes succeeded", "system")
			} else {
				m.persistPGStateOnlyLocked(ctx, code, st)
			}
		}
	case CircuitClosed:
		st.failureTimestamps = pruneWindow(st.failureTimestamps, now.Add(-cfg.FailureWindow))
		m.persistPGStateOnlyLocked(ctx, code, st)
	}
	return toCircuitSnapshot(code, cfg, st)
}

// RecordFailure evaluates a provider failure using FailureClass policy.
// Customer declines and invalid request errors are NOT counted toward opening the circuit.
func (m *CircuitManager) RecordFailure(ctx context.Context, providerCode string, class provider.FailureClass, reason string) CircuitSnapshot {
	code := strings.ToLower(strings.TrimSpace(providerCode))
	if !class.IsCircuitTripping() {
		return m.Snapshot(ctx, code)
	}

	m.mu.Lock()
	now := m.now()
	cfg := m.configFor(code)
	rdb := m.redis
	keyTTL, probeTTL := m.keyTTLs(cfg)
	m.mu.Unlock()

	formattedReason := fmt.Sprintf("%s: %s", class, strings.TrimSpace(reason))
	if rdb != nil {
		st, transitioned, prev, tReason, err := m.runFailureRedis(ctx, rdb, code, now, cfg, formattedReason, keyTTL, probeTTL)
		if err == nil {
			m.mu.Lock()
			m.states[code] = st
			if transitioned {
				m.persistPGTransitionLocked(ctx, code, st, prev, st.state, tReason, "system")
			} else {
				m.persistPGStateOnlyLocked(ctx, code, st)
			}
			m.mu.Unlock()
			return toCircuitSnapshot(code, cfg, st)
		}
		metricCircuitRedisErrors.WithLabelValues("record_failure").Inc()
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.latestKnownStateLocked(ctx, code)
	st.lastFailureAt = &now
	st.consecutiveFailure++
	st.lastReason = formattedReason
	st.failureTimestamps = append(pruneWindow(st.failureTimestamps, now.Add(-cfg.FailureWindow)), now)

	switch st.state {
	case CircuitHalfOpen:
		prev := st.state
		until := now.Add(cfg.OpenDuration)
		st.state = CircuitOpen
		st.epoch++
		st.openedAt = &now
		st.openUntil = &until
		st.halfOpenProbes = 0
		st.halfOpenSuccesses = 0
		m.persistPGTransitionLocked(ctx, code, st, prev, CircuitOpen, "half-open probe failed: "+st.lastReason, "system")
	case CircuitClosed:
		if len(st.failureTimestamps) >= cfg.FailureThreshold {
			prev := st.state
			until := now.Add(cfg.OpenDuration)
			st.state = CircuitOpen
			st.epoch++
			st.openedAt = &now
			st.openUntil = &until
			st.halfOpenProbes = 0
			st.halfOpenSuccesses = 0
			m.persistPGTransitionLocked(ctx, code, st, prev, CircuitOpen, fmt.Sprintf("failure threshold %d exceeded within %s (%s)", cfg.FailureThreshold, cfg.FailureWindow, st.lastReason), "system")
		} else {
			m.persistPGStateOnlyLocked(ctx, code, st)
		}
	case CircuitOpen:
		m.persistPGStateOnlyLocked(ctx, code, st)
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
	cfg := m.configFor(code)
	rdb := m.redis
	keyTTL, _ := m.keyTTLs(cfg)
	m.mu.Unlock()

	if rdb != nil {
		st, prev, err := m.runResetRedis(ctx, rdb, code, keyTTL)
		if err == nil {
			m.mu.Lock()
			m.states[code] = st
			m.persistPGTransitionLocked(ctx, code, st, prev, CircuitClosed, reason, actor)
			m.mu.Unlock()
			return toCircuitSnapshot(code, cfg, st), nil
		}
		metricCircuitRedisErrors.WithLabelValues("reset").Inc()
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.latestKnownStateLocked(ctx, code)
	prev := st.state
	st.state = CircuitClosed
	st.epoch++
	st.failureTimestamps = nil
	st.consecutiveFailure = 0
	st.halfOpenProbes = 0
	st.halfOpenSuccesses = 0
	st.openedAt = nil
	st.openUntil = nil
	st.lastReason = ""
	m.persistPGTransitionLocked(ctx, code, st, prev, CircuitClosed, reason, actor)
	return toCircuitSnapshot(code, cfg, st), nil
}

func (m *CircuitManager) latestKnownStateLocked(ctx context.Context, code string) *cbInternal {
	local, hasLocal := m.states[code]
	if m.pool != nil {
		if row, err := walletdb.New(m.pool).GetCircuitState(ctx, code); err == nil {
			dbState := fromDBCircuit(row)
			// Prefer the stricter non-CLOSED persisted state if local cache was CLOSED or empty.
			if !hasLocal || local.state == CircuitClosed && dbState.state != CircuitClosed {
				m.states[code] = dbState
				return dbState
			}
		}
	}
	if hasLocal {
		return local
	}
	st := &cbInternal{state: CircuitClosed, epoch: 1}
	m.states[code] = st
	return st
}

func (m *CircuitManager) runAllowRedis(ctx context.Context, rdb *goredis.Client, code string, now time.Time, cfg CircuitConfig, keyTTL, probeTTL int64) (*cbInternal, bool, CircuitState, string, error) {
	st, trans, prev, reason, _, err := m.runAllowModeRedis(ctx, rdb, code, now, cfg, keyTTL, probeTTL, 0)
	return st, trans, prev, reason, err
}

func (m *CircuitManager) runAllowRequestRedis(ctx context.Context, rdb *goredis.Client, code string, now time.Time, cfg CircuitConfig, keyTTL, probeTTL int64) (*cbInternal, bool, CircuitState, string, bool, error) {
	return m.runAllowModeRedis(ctx, rdb, code, now, cfg, keyTTL, probeTTL, 1)
}

func (m *CircuitManager) runAllowModeRedis(ctx context.Context, rdb *goredis.Client, code string, now time.Time, cfg CircuitConfig, keyTTL, probeTTL int64, mode int) (*cbInternal, bool, CircuitState, string, bool, error) {
	keys := []string{cbStateKey(code), cbProbeKey(code)}
	nowUs := now.UTC().UnixMicro()
	winUs := cfg.FailureWindow.Microseconds()
	for range 2 {
		res, err := cbAllowScript.Run(ctx, rdb, keys, nowUs, winUs, cfg.HalfOpenMaxProbes, keyTTL, probeTTL, mode).StringSlice()
		if err != nil {
			return nil, false, "", "", false, err
		}
		if len(res) == 1 && res[0] == "MISSING" {
			if err := m.hydrateRedisNX(ctx, rdb, code, keyTTL, probeTTL); err != nil {
				return nil, false, "", "", false, err
			}
			continue
		}
		st, allowed, transitioned, prev, reason, err := parseRedisResult(res)
		return st, transitioned, prev, reason, allowed, err
	}
	return nil, false, "", "", false, fmt.Errorf("redis circuit hydrate loop exceeded retries")
}

func (m *CircuitManager) runSuccessRedis(ctx context.Context, rdb *goredis.Client, code string, now time.Time, cfg CircuitConfig, keyTTL, probeTTL int64) (*cbInternal, bool, CircuitState, string, error) {
	keys := []string{cbStateKey(code), cbProbeKey(code)}
	nowUs := now.UTC().UnixMicro()
	winUs := cfg.FailureWindow.Microseconds()
	for range 2 {
		res, err := cbSuccessScript.Run(ctx, rdb, keys, nowUs, winUs, cfg.RecoverySuccessThreshold, keyTTL).StringSlice()
		if err != nil {
			return nil, false, "", "", err
		}
		if len(res) == 1 && res[0] == "MISSING" {
			if err := m.hydrateRedisNX(ctx, rdb, code, keyTTL, probeTTL); err != nil {
				return nil, false, "", "", err
			}
			continue
		}
		st, _, transitioned, prev, reason, err := parseRedisResult(res)
		return st, transitioned, prev, reason, err
	}
	return nil, false, "", "", fmt.Errorf("redis circuit hydrate loop exceeded retries")
}

func (m *CircuitManager) runFailureRedis(ctx context.Context, rdb *goredis.Client, code string, now time.Time, cfg CircuitConfig, lastReason string, keyTTL, probeTTL int64) (*cbInternal, bool, CircuitState, string, error) {
	keys := []string{cbStateKey(code), cbProbeKey(code)}
	nowUs := now.UTC().UnixMicro()
	winUs := cfg.FailureWindow.Microseconds()
	openUs := cfg.OpenDuration.Microseconds()
	for range 2 {
		res, err := cbFailureScript.Run(ctx, rdb, keys, nowUs, winUs, cfg.FailureThreshold, openUs, lastReason, keyTTL).StringSlice()
		if err != nil {
			return nil, false, "", "", err
		}
		if len(res) == 1 && res[0] == "MISSING" {
			if err := m.hydrateRedisNX(ctx, rdb, code, keyTTL, probeTTL); err != nil {
				return nil, false, "", "", err
			}
			continue
		}
		st, _, transitioned, prev, reason, err := parseRedisResult(res)
		return st, transitioned, prev, reason, err
	}
	return nil, false, "", "", fmt.Errorf("redis circuit hydrate loop exceeded retries")
}

func (m *CircuitManager) runResetRedis(ctx context.Context, rdb *goredis.Client, code string, keyTTL int64) (*cbInternal, CircuitState, error) {
	keys := []string{cbStateKey(code), cbProbeKey(code)}
	res, err := cbResetScript.Run(ctx, rdb, keys, keyTTL).StringSlice()
	if err != nil {
		return nil, "", err
	}
	st, _, _, prev, _, err := parseRedisResult(res)
	return st, prev, err
}

func (m *CircuitManager) hydrateRedisNX(ctx context.Context, rdb *goredis.Client, code string, keyTTL, probeTTL int64) error {
	// Hydrate only from durable PostgreSQL (never resurrect stale in-memory state when Redis flushed/expired).
	st := m.initFromDBOrDefault(ctx, code)
	if st.epoch <= 0 {
		st.epoch = 1
	}
	ftStr := encodeFailureTimestamps(st.failureTimestamps)
	oa, ou, lf, ls := timePtrToUs(st.openedAt), timePtrToUs(st.openUntil), timePtrToUs(st.lastFailureAt), timePtrToUs(st.lastSuccessAt)
	keys := []string{cbStateKey(code), cbProbeKey(code)}
	return cbHydrateScript.Run(
		ctx, rdb, keys,
		string(st.state), st.epoch, ftStr, st.consecutiveFailure, st.halfOpenProbes, st.halfOpenSuccesses,
		oa, ou, lf, ls, st.lastReason, keyTTL, probeTTL,
	).Err()
}

func parseRedisResult(res []string) (*cbInternal, bool, bool, CircuitState, string, error) {
	if len(res) < 16 || res[0] != "OK" {
		return nil, false, false, "", "", fmt.Errorf("unexpected redis circuit lua response: %v", res)
	}
	allowed := res[1] == "1"
	state := CircuitState(res[2])
	if state == "" {
		state = CircuitClosed
	}
	epoch, _ := strconv.ParseInt(res[3], 10, 64)
	if epoch <= 0 {
		epoch = 1
	}
	ft := decodeFailureTimestamps(res[4])
	cf, _ := strconv.Atoi(res[5])
	hp, _ := strconv.Atoi(res[6])
	hs, _ := strconv.Atoi(res[7])
	oa := usToTimePtr(res[8])
	ou := usToTimePtr(res[9])
	lf := usToTimePtr(res[10])
	ls := usToTimePtr(res[11])
	lr := res[12]
	transitioned := res[13] == "1"
	prevState := CircuitState(res[14])
	reason := res[15]
	return &cbInternal{
		state:              state,
		epoch:              epoch,
		failureTimestamps:  ft,
		consecutiveFailure: cf,
		halfOpenProbes:     hp,
		halfOpenSuccesses:  hs,
		openedAt:           oa,
		openUntil:          ou,
		lastFailureAt:      lf,
		lastSuccessAt:      ls,
		lastReason:         lr,
	}, allowed, transitioned, prevState, reason, nil
}

func encodeFailureTimestamps(ts []time.Time) string {
	if len(ts) == 0 {
		return ""
	}
	parts := make([]string, len(ts))
	for i, t := range ts {
		parts[i] = strconv.FormatInt(t.UTC().UnixMicro(), 10)
	}
	return strings.Join(parts, ",")
}

func decodeFailureTimestamps(raw string) []time.Time {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]time.Time, 0, len(parts))
	for _, p := range parts {
		v, err := strconv.ParseInt(strings.TrimSpace(p), 10, 64)
		if err == nil && v > 0 {
			out = append(out, time.UnixMicro(v).UTC())
		}
	}
	return out
}

func timePtrToUs(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.UTC().UnixMicro()
}

func usToTimePtr(raw string) *time.Time {
	v, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || v <= 0 {
		return nil
	}
	t := time.UnixMicro(v).UTC()
	return &t
}

func (m *CircuitManager) persistPGTransitionLocked(ctx context.Context, code string, st *cbInternal, from, to CircuitState, reason, actor string) {
	metricCircuitTransitions.WithLabelValues(code, string(from), string(to)).Inc()
	metricCircuitState.WithLabelValues(code).Set(circuitGaugeVal(to))
	m.persistPGStateOnlyLocked(ctx, code, st)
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

func (m *CircuitManager) persistPGStateOnlyLocked(ctx context.Context, code string, st *cbInternal) {
	metricCircuitState.WithLabelValues(code).Set(circuitGaugeVal(st.state))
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
		epoch:              1,
		consecutiveFailure: int(row.ConsecutiveFailures),
		halfOpenProbes:     int(row.HalfOpenProbes),
		halfOpenSuccesses:  int(row.HalfOpenSuccesses),
		lastReason:         row.LastFailureReason,
	}
	if st.state == "" {
		st.state = CircuitClosed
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
		Epoch:               st.epoch,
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
