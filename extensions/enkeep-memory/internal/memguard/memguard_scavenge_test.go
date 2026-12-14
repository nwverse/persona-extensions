package memguard

import (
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
	postBuildDelay = 20 * time.Millisecond
	postBuildCooldown = 10 * time.Second
	postBuildLastRun = time.Time{}
	postBuildFreeFn = func(phase string) {
		runs.Add(1)
		doneCh <- phase
	}
	postBuildMu.Unlock()

	// 1. Multiple rapid calls coalesce into a single non-blocking async pass.
	start := time.Now()
	if !SchedulePostBuildScavenge("pool_build") {
		t.Fatal("first SchedulePostBuildScavenge should schedule")
	}
	if SchedulePostBuildScavenge("pool_build") {
		t.Fatal("second rapid call must coalesce and return false")
	}
	if elapsed := time.Since(start); elapsed >= 15*time.Millisecond {
		t.Fatalf("SchedulePostBuildScavenge must be non-blocking, took %s", elapsed)
	}

	select {
	case phase := <-doneCh:
		if phase != "pool_build" {
			t.Fatalf("got phase=%q, want pool_build", phase)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for async post-build scavenge")
	}
	if got := runs.Load(); got != 1 {
		t.Fatalf("coalesced runs = %d, want 1", got)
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
