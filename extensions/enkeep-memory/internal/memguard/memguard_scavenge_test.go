package memguard

import (
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPostBuildScavengeCoalescingCooldownAndStop(t *testing.T) {
	StopPostBuildScavenge()

	origNow := nowFn
	origDelay := postBuildDelay
	origCooldown := postBuildCooldown
	origFree := postBuildFreeFn
	defer func() {
		StopPostBuildScavenge()
		mu.Lock()
		nowFn = origNow
		mu.Unlock()
		postBuildMu.Lock()
		postBuildDelay = origDelay
		postBuildCooldown = origCooldown
		postBuildFreeFn = origFree
		postBuildLastRun = time.Time{}
		postBuildMu.Unlock()
	}()

	var clockMu sync.Mutex
	curTime := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	mu.Lock()
	nowFn = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curTime
	}
	mu.Unlock()

	var runs atomic.Int32
	doneCh := make(chan string, 4)
	postBuildMu.Lock()
	postBuildDelay = 120 * time.Millisecond
	postBuildCooldown = 10 * time.Second
	postBuildLastRun = time.Time{}
	postBuildFreeFn = func(phase string) {
		runs.Add(1)
		doneCh <- phase
	}
	postBuildMu.Unlock()

	// 1. Multiple rapid calls trailing-edge debounce into a single non-blocking async pass.
	start := time.Now()
	if !SchedulePostBuildScavenge("pool_build_first") {
		t.Fatal("first SchedulePostBuildScavenge should schedule")
	}
	if elapsed := time.Since(start); elapsed >= 30*time.Millisecond {
		t.Fatalf("SchedulePostBuildScavenge must be non-blocking, took %s", elapsed)
	}
	time.Sleep(40 * time.Millisecond)
	if SchedulePostBuildScavenge("pool_build_second") {
		t.Fatal("second rapid call must debounce into pending timer and return false")
	}
	// Because the timer was pushed out to ~160ms from start, it must not fire during the next 40ms.
	select {
	case phase := <-doneCh:
		t.Fatalf("trailing-edge debounce fired early with phase=%q", phase)
	case <-time.After(40 * time.Millisecond):
	}

	select {
	case phase := <-doneCh:
		if phase != "pool_build_second" {
			t.Fatalf("got phase=%q, want pool_build_second", phase)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async post-build scavenge")
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("debounced runs = %d, want 1", got)
	}

	// 2. Call within cooldown is throttled.
	clockMu.Lock()
	curTime = curTime.Add(5 * time.Second)
	clockMu.Unlock()
	if SchedulePostBuildScavenge("pool_build") {
		t.Fatal("call within cooldown must return false")
	}

	// 3. Call after cooldown elapses schedules again, and StopPostBuildScavenge cancels it cleanly.
	clockMu.Lock()
	curTime = curTime.Add(6 * time.Second)
	clockMu.Unlock()
	postBuildMu.Lock()
	postBuildDelay = 200 * time.Millisecond
	postBuildMu.Unlock()

	if !SchedulePostBuildScavenge("pool_build_cancel") {
		t.Fatal("call after cooldown should schedule")
	}
	StopPostBuildScavenge()
	select {
	case phase := <-doneCh:
		t.Fatalf("cancelled scavenge should not have fired (phase=%q)", phase)
	case <-time.After(60 * time.Millisecond):
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("expected 1 total run after cancel, got %d", got)
	}
}

func TestPostBuildScavengeConcurrentSafety(t *testing.T) {
	StopPostBuildScavenge()

	origDelay := postBuildDelay
	origCooldown := postBuildCooldown
	origFree := postBuildFreeFn
	defer func() {
		StopPostBuildScavenge()
		postBuildMu.Lock()
		postBuildDelay = origDelay
		postBuildCooldown = origCooldown
		postBuildFreeFn = origFree
		postBuildLastRun = time.Time{}
		postBuildMu.Unlock()
	}()

	var runs atomic.Int32
	postBuildMu.Lock()
	postBuildDelay = time.Millisecond
	postBuildCooldown = 0
	postBuildLastRun = time.Time{}
	postBuildFreeFn = func(string) {
		runs.Add(1)
	}
	postBuildMu.Unlock()

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				SchedulePostBuildScavenge("concurrent")
				if (id+j)%7 == 0 {
					StopPostBuildScavenge()
				}
			}
		}(i)
	}
	wg.Wait()
	StopPostBuildScavenge()
}

func TestPostBuildScavengeZeroDelayYieldingConcurrency(t *testing.T) {
	ResetPostBuildScavengeForTest()

	origDelay := postBuildDelay
	origCooldown := postBuildCooldown
	origFree := postBuildFreeFn
	defer func() {
		ResetPostBuildScavengeForTest()
		postBuildMu.Lock()
		postBuildDelay = origDelay
		postBuildCooldown = origCooldown
		postBuildFreeFn = origFree
		postBuildMu.Unlock()
	}()

	var runs atomic.Int32
	postBuildMu.Lock()
	postBuildDelay = 0
	postBuildCooldown = 0
	postBuildFreeFn = func(string) {
		runtime.Gosched()
		time.Sleep(100 * time.Microsecond)
		runs.Add(1)
	}
	postBuildMu.Unlock()

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 40; j++ {
				SchedulePostBuildScavenge("zero_delay_stress")
				if (id+j)%3 == 0 {
					runtime.Gosched()
					StopPostBuildScavenge()
				}
			}
		}(i)
	}
	wg.Wait()
	StopPostBuildScavenge()

	postBuildMu.Lock()
	active := postBuildActive
	idle := postBuildIdle
	pending := postBuildPending
	postBuildMu.Unlock()
	if active != 0 || idle != nil || pending {
		t.Fatalf("scavenger did not quiesce cleanly: active=%d idleNil=%v pending=%v", active, idle == nil, pending)
	}
	if runs.Load() == 0 {
		t.Fatal("expected at least one scavenge callback execution under zero-delay stress")
	}
}
