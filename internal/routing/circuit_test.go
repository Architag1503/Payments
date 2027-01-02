package routing_test

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fiston-user/payments/internal/platform/postgres"
	"github.com/fiston-user/payments/internal/platform/redis"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/routing"
	goredis "github.com/redis/go-redis/v9"
)

func TestCircuitBreakerTransitionsAndDeclineIsolation(t *testing.T) {
	cb := routing.NewCircuitManager(nil, nil)
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	cb.SetClock(func() time.Time { return now })
	cb.Configure("psp_a", routing.CircuitConfig{
		FailureThreshold:         3,
		FailureWindow:            60 * time.Second,
		OpenDuration:             30 * time.Second,
		HalfOpenMaxProbes:        2,
		RecoverySuccessThreshold: 2,
	})

	// 1. Customer declines MUST NOT trip the circuit breaker.
	for range 10 {
		cb.RecordFailure(t.Context(), "psp_a", provider.FailureCustomerDecline, "insufficient funds")
	}
	if ok, st := cb.AllowRequest(t.Context(), "psp_a"); !ok || st != routing.CircuitClosed {
		t.Fatalf("customer declines tripped circuit: ok=%v state=%s", ok, st)
	}

	// 2. Infrastructure failures trip CLOSED -> OPEN.
	cb.RecordFailure(t.Context(), "psp_a", provider.FailureUnavailable, "503")
	cb.RecordFailure(t.Context(), "psp_a", provider.FailureTimeout, "timeout")
	snap := cb.RecordFailure(t.Context(), "psp_a", provider.FailureConnection, "conn reset")
	if snap.State != routing.CircuitOpen {
		t.Fatalf("expected OPEN after 3 infra failures, got %s", snap.State)
	}
	if ok, st := cb.AllowRequest(t.Context(), "psp_a"); ok || st != routing.CircuitOpen {
		t.Fatalf("OPEN circuit should block requests, got ok=%v state=%s", ok, st)
	}

	// 3. Advance past OpenDuration -> enters HALF_OPEN and limits concurrent probe permits.
	now = now.Add(31 * time.Second)
	var admitted atomic.Int32
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if ok, _ := cb.AllowRequest(t.Context(), "psp_a"); ok {
				admitted.Add(1)
			}
		})
	}
	wg.Wait()
	if admitted.Load() != 2 {
		t.Fatalf("expected strictly 2 half-open probe permits under concurrency, got %d", admitted.Load())
	}

	// 4. Probe failure sends HALF_OPEN back to OPEN.
	snap = cb.RecordFailure(t.Context(), "psp_a", provider.FailureUnavailable, "still down")
	if snap.State != routing.CircuitOpen {
		t.Fatalf("expected HALF_OPEN -> OPEN on probe failure, got %s", snap.State)
	}

	// 5. Next cooldown -> 2 recovery successes transition HALF_OPEN -> CLOSED.
	now = now.Add(31 * time.Second)
	ok1, st1 := cb.AllowRequest(t.Context(), "psp_a")
	ok2, st2 := cb.AllowRequest(t.Context(), "psp_a")
	if !ok1 || !ok2 || st1 != routing.CircuitHalfOpen || st2 != routing.CircuitHalfOpen {
		t.Fatalf("expected 2 probes in HALF_OPEN, got (%v,%s) (%v,%s)", ok1, st1, ok2, st2)
	}
	cb.RecordSuccess(t.Context(), "psp_a")
	snap = cb.RecordSuccess(t.Context(), "psp_a")
	if snap.State != routing.CircuitClosed {
		t.Fatalf("expected HALF_OPEN -> CLOSED after 2 recovery successes, got %s", snap.State)
	}

	// 6. Manual admin reset restores OPEN -> CLOSED immediately.
	cb.RecordFailure(t.Context(), "psp_a", provider.FailureTimeout, "t1")
	cb.RecordFailure(t.Context(), "psp_a", provider.FailureTimeout, "t2")
	cb.RecordFailure(t.Context(), "psp_a", provider.FailureTimeout, "t3")
	resetSnap, err := cb.Reset(t.Context(), "psp_a", "admin-user", "verified upstream fixed")
	if err != nil || resetSnap.State != routing.CircuitClosed {
		t.Fatalf("manual reset failed: snap=%+v err=%v", resetSnap, err)
	}
}

func TestCircuitBreakerDistributedRedisCoordination(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test requires Docker Redis")
	}
	rdb1, err := redis.NewClient(testRedisURL)
	if err != nil {
		t.Fatal(err)
	}
	defer rdb1.Close()
	rdb2, err := redis.NewClient(testRedisURL)
	if err != nil {
		t.Fatal(err)
	}
	defer rdb2.Close()

	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	cfg := routing.CircuitConfig{
		FailureThreshold:         2,
		FailureWindow:            60 * time.Second,
		OpenDuration:             30 * time.Second,
		HalfOpenMaxProbes:        2,
		RecoverySuccessThreshold: 2,
	}
	inst1 := routing.NewCircuitManager(nil, rdb1)
	inst1.SetClock(clock)
	inst1.Configure("dist_psp", cfg)

	inst2 := routing.NewCircuitManager(nil, rdb2)
	inst2.SetClock(clock)
	inst2.Configure("dist_psp", cfg)

	// Instance 1 opens circuit -> Instance 2 observes OPEN via Redis immediately.
	inst1.RecordFailure(t.Context(), "dist_psp", provider.FailureUnavailable, "503 #1")
	inst1.RecordFailure(t.Context(), "dist_psp", provider.FailureTimeout, "timeout #2")

	if ok, st := inst2.AllowRequest(t.Context(), "dist_psp"); ok || st != routing.CircuitOpen {
		t.Fatalf("instance 2 failed to observe distributed OPEN state: ok=%v st=%s", ok, st)
	}

	// Cooldown expires -> combined half-open probe budget across BOTH replicas is strictly 2.
	mu.Lock()
	now = now.Add(35 * time.Second)
	mu.Unlock()

	var admitted atomic.Int32
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Go(func() {
			mgr := inst1
			if i%2 == 1 {
				mgr = inst2
			}
			if ok, _ := mgr.AllowRequest(t.Context(), "dist_psp"); ok {
				admitted.Add(1)
			}
		})
	}
	wg.Wait()
	if admitted.Load() != 2 {
		t.Fatalf("distributed half-open probes admitted = %d, want strictly 2", admitted.Load())
	}

	// Both replicas report probe successes -> circuit recovers to CLOSED across instances.
	inst1.RecordSuccess(t.Context(), "dist_psp")
	snap := inst2.RecordSuccess(t.Context(), "dist_psp")
	if snap.State != routing.CircuitClosed {
		t.Fatalf("expected distributed recovery to CLOSED, got %s", snap.State)
	}
	if ok, st := inst1.AllowRequest(t.Context(), "dist_psp"); !ok || st != routing.CircuitClosed {
		t.Fatalf("instance 1 did not observe CLOSED state: ok=%v st=%s", ok, st)
	}
}

func TestCircuitBreakerThreeInstancesGenerationsAndStaleReplicas(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test requires Docker Redis")
	}
	rdb1, err := redis.NewClient(testRedisURL)
	if err != nil {
		t.Fatal(err)
	}
	defer rdb1.Close()
	rdb2, err := redis.NewClient(testRedisURL)
	if err != nil {
		t.Fatal(err)
	}
	defer rdb2.Close()
	rdb3, err := redis.NewClient(testRedisURL)
	if err != nil {
		t.Fatal(err)
	}
	defer rdb3.Close()

	var mu sync.Mutex
	now := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	cfg := routing.CircuitConfig{
		FailureThreshold:         2,
		FailureWindow:            60 * time.Second,
		OpenDuration:             30 * time.Second,
		HalfOpenMaxProbes:        2,
		RecoverySuccessThreshold: 2,
	}

	code := "tri_gen_psp"
	inst1 := routing.NewCircuitManager(nil, rdb1)
	inst2 := routing.NewCircuitManager(nil, rdb2)
	inst3 := routing.NewCircuitManager(nil, rdb3)
	for _, m := range []*routing.CircuitManager{inst1, inst2, inst3} {
		m.SetClock(clock)
		m.Configure(code, cfg)
	}

	// Seed stale OPEN cache on inst3, then inst1 trips and lets cooldown expire into Gen 1 HALF_OPEN.
	inst1.RecordFailure(t.Context(), code, provider.FailureUnavailable, "down #1")
	inst1.RecordFailure(t.Context(), code, provider.FailureTimeout, "down #2")
	_ = inst3.Snapshot(t.Context(), code) // inst3 caches OPEN locally

	mu.Lock()
	now = now.Add(35 * time.Second)
	mu.Unlock()

	// All 3 replicas simultaneously race to transition OPEN -> HALF_OPEN and claim probes.
	var gen1Admitted atomic.Int32
	var wg sync.WaitGroup
	mgrs := []*routing.CircuitManager{inst1, inst2, inst3}
	for i := range 30 {
		wg.Go(func() {
			if ok, _ := mgrs[i%3].AllowRequest(t.Context(), code); ok {
				gen1Admitted.Add(1)
			}
		})
	}
	wg.Wait()
	if gen1Admitted.Load() != 2 {
		t.Fatalf("gen1 3-instance probes admitted = %d, want strictly 2", gen1Admitted.Load())
	}

	// Probe fails -> reopens to OPEN (next epoch); stale delayed success cannot close OPEN.
	snap := inst2.RecordFailure(t.Context(), code, provider.FailureTimeout, "probe still failing")
	if snap.State != routing.CircuitOpen {
		t.Fatalf("expected HALF_OPEN -> OPEN on probe failure, got %s", snap.State)
	}
	epochAfterReopen := snap.Epoch
	lateSnap := inst3.RecordSuccess(t.Context(), code)
	if lateSnap.State != routing.CircuitOpen || lateSnap.Epoch != epochAfterReopen {
		t.Fatalf("stale RecordSuccess corrupted OPEN generation: %+v", lateSnap)
	}

	// Advance past second OpenDuration -> Gen 2 HALF_OPEN across 3 instances, again strictly 2 probes.
	mu.Lock()
	now = now.Add(35 * time.Second)
	mu.Unlock()

	var gen2Admitted atomic.Int32
	for i := range 30 {
		wg.Go(func() {
			if ok, _ := mgrs[i%3].AllowRequest(t.Context(), code); ok {
				gen2Admitted.Add(1)
			}
		})
	}
	wg.Wait()
	if gen2Admitted.Load() != 2 {
		t.Fatalf("gen2 3-instance probes admitted = %d, want strictly 2", gen2Admitted.Load())
	}

	// Stale inst3 still sees live HALF_OPEN epoch and cannot reset probe count for active cycle.
	if ok, st := inst3.AllowRequest(t.Context(), code); ok || st != routing.CircuitHalfOpen {
		t.Fatalf("stale inst3 bypassed half-open cap: ok=%v st=%s", ok, st)
	}

	// Probes succeed across replicas -> CLOSED.
	inst1.RecordSuccess(t.Context(), code)
	closedSnap := inst2.RecordSuccess(t.Context(), code)
	if closedSnap.State != routing.CircuitClosed || closedSnap.Epoch <= epochAfterReopen {
		t.Fatalf("expected transition to CLOSED with higher epoch, got %+v", closedSnap)
	}
	if inst3.Snapshot(t.Context(), code).State != routing.CircuitClosed {
		t.Fatalf("stale inst3 did not observe CLOSED state")
	}
}

func TestCircuitBreakerRedisExpiryInterruptionAndDurableRestart(t *testing.T) {
	if testing.Short() {
		t.Skip("integration test requires Docker Redis & Postgres")
	}
	rdb, err := redis.NewClient(testRedisURL)
	if err != nil {
		t.Fatal(err)
	}
	defer rdb.Close()

	pgPool, err := postgres.NewPool(t.Context(), testPostgresURL, 5)
	if err != nil {
		t.Fatal(err)
	}
	defer pgPool.Close()

	rawOpt, err := goredis.ParseURL(testRedisURL)
	if err != nil {
		t.Fatal(err)
	}
	rawRDB := goredis.NewClient(rawOpt)
	defer rawRDB.Close()

	var mu sync.Mutex
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	cfg := routing.CircuitConfig{
		FailureThreshold:         2,
		FailureWindow:            60 * time.Second,
		OpenDuration:             20 * time.Second,
		HalfOpenMaxProbes:        2,
		RecoverySuccessThreshold: 2,
	}

	code := "dur_psp"
	inst1 := routing.NewCircuitManager(pgPool, rdb)
	inst1.SetClock(clock)
	inst1.Configure(code, cfg)
	inst1.RecordFailure(t.Context(), code, provider.FailureUnavailable, "trip 1")
	snap := inst1.RecordFailure(t.Context(), code, provider.FailureUnavailable, "trip 2")
	if snap.State != routing.CircuitOpen {
		t.Fatalf("expected OPEN, got %s", snap.State)
	}

	// Simulate Redis restart (FlushDB) + new app process booting -> recovers OPEN durably from PostgreSQL.
	if err := rawRDB.FlushDB(t.Context()).Err(); err != nil {
		t.Fatal(err)
	}
	restarted := routing.NewCircuitManager(pgPool, rdb)
	restarted.SetClock(clock)
	restarted.Configure(code, cfg)
	if ok, st := restarted.AllowRequest(t.Context(), code); ok || st != routing.CircuitOpen {
		t.Fatalf("restarted instance after Redis flush failed to enforce OPEN from DB: ok=%v st=%s", ok, st)
	}
	reloadedSnap := restarted.Snapshot(t.Context(), code)
	if reloadedSnap.OpenedAt == nil || reloadedSnap.OpenUntil == nil {
		t.Fatalf("rehydrated snapshot lost timestamps: %+v", reloadedSnap)
	}

	// Advance past cooldown -> enter HALF_OPEN and claim full 2-probe budget.
	mu.Lock()
	now = now.Add(25 * time.Second)
	mu.Unlock()
	ok1, st1 := restarted.AllowRequest(t.Context(), code)
	ok2, st2 := restarted.AllowRequest(t.Context(), code)
	ok3, _ := restarted.AllowRequest(t.Context(), code)
	if !ok1 || !ok2 || ok3 || st1 != routing.CircuitHalfOpen || st2 != routing.CircuitHalfOpen {
		t.Fatalf("unexpected half-open probe sequence: %v(%s) %v(%s) third=%v", ok1, st1, ok2, st2, ok3)
	}

	// Simulate Redis probe lease expiration (e.g., crashed prober) -> TTL expiry frees probe slots cleanly.
	if err := rawRDB.PExpire(t.Context(), "paynest:routing:cb:probes:"+code, 20*time.Millisecond).Err(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	okAfterExpiry, stAfterExpiry := restarted.AllowRequest(t.Context(), code)
	if !okAfterExpiry || stAfterExpiry != routing.CircuitHalfOpen {
		t.Fatalf("expected expired HALF_OPEN probe lease to allow recovery probe, got ok=%v st=%s", okAfterExpiry, stAfterExpiry)
	}

	// Simulate Redis connection interruption while HALF_OPEN -> fail-safe policy MUST fail closed (deny probes).
	brokenRDB := goredis.NewClient(&goredis.Options{Addr: "127.0.0.1:1"})
	defer brokenRDB.Close()
	impaired := routing.NewCircuitManager(pgPool, brokenRDB)
	impaired.SetClock(clock)
	impaired.Configure(code, cfg)
	if ok, st := impaired.AllowRequest(t.Context(), code); ok || st != routing.CircuitHalfOpen {
		t.Fatalf("expected fail-closed denial on Redis interruption during HALF_OPEN, got ok=%v st=%s", ok, st)
	}

	// Reset restores clean CLOSED state across Redis and PostgreSQL.
	resetSnap, err := inst1.Reset(t.Context(), code, "ops-admin", "verified recovery")
	if err != nil || resetSnap.State != routing.CircuitClosed {
		t.Fatalf("reset failed: snap=%+v err=%v", resetSnap, err)
	}
	var events int
	if err := pgPool.QueryRow(t.Context(), `SELECT count(*) FROM circuit_breaker_events WHERE provider_code = $1`, code).Scan(&events); err != nil || events < 3 {
		t.Fatalf("expected >= 3 audited circuit_breaker_events rows, got %d err=%v", events, err)
	}
}
