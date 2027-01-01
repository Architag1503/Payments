package routing_test

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fiston-user/payments/internal/platform/redis"
	"github.com/fiston-user/payments/internal/provider"
	"github.com/fiston-user/payments/internal/routing"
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
