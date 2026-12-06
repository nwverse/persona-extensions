package history

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Deterministic tests for the H3 dual rate gate: concurrency ≤ cap and the
// sliding 8/min RPM limit with an injected clock and fake sleep.

type manualClock struct {
	mu sync.Mutex
	t  time.Time
}

func newManualClock() *manualClock {
	return &manualClock{t: time.Date(2026, 12, 5, 1, 0, 0, 0, time.UTC)}
}

func (c *manualClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *manualClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func fakeSleep(c *manualClock) SleepFunc {
	return func(_ context.Context, d time.Duration) error {
		c.advance(d)
		return nil
	}
}

func TestModelGateConcurrencyCap(t *testing.T) {
	gate := NewModelGate(2, 100, time.Now, nil)
	r1, err := gate.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	r2, err := gate.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if gate.activeCalls() != 2 {
		t.Fatalf("active = %d, want 2", gate.activeCalls())
	}
	var thirdGot atomic.Bool
	done := make(chan struct{})
	go func() {
		rel, err := gate.Acquire(context.Background())
		if err != nil {
			t.Errorf("third acquire: %v", err)
			return
		}
		thirdGot.Store(true)
		rel()
		close(done)
	}()
	// Give the goroutine time to block on the semaphore.
	time.Sleep(50 * time.Millisecond)
	if thirdGot.Load() {
		t.Fatal("third acquire must block while both slots are held")
	}
	r1()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("third acquire did not proceed after a release")
	}
	r2()
}

func TestSlidingRPMWindow(t *testing.T) {
	clk := newManualClock()
	// Test the RPM window directly: the combined ModelGate also has a
	// concurrency semaphore, so holding eight Acquire slots and requesting a
	// ninth would correctly block on the semaphore and is not an RPM test.
	rpm := newSlidingRPM(8, clk.now)
	ctx := context.Background()
	for i := 0; i < 8; i++ {
		if err := rpm.wait(ctx, fakeSleep(clk)); err != nil {
			t.Fatalf("rpm token %d: %v", i, err)
		}
	}
	before := clk.now()
	// The ninth token must wait until the oldest call ages out of the
	// one-minute window: the fake sleep advances the manual clock by 60s.
	if err := rpm.wait(ctx, fakeSleep(clk)); err != nil {
		t.Fatalf("ninth rpm token: %v", err)
	}
	after := clk.now()
	if d := after.Sub(before); d < 59*time.Second {
		t.Fatalf("ninth call waited %v, want ~60s sliding window", d)
	}
}

func TestModelGateRPMSubLimitWired(t *testing.T) {
	// The gate constructs its RPM limiter with the configured limit.
	gate := NewModelGate(2, 3, nil, nil)
	if gate.rpm.limit != 3 {
		t.Fatalf("gate rpm limit = %d, want 3", gate.rpm.limit)
	}
	if gate.Concurrency() != 2 {
		t.Fatalf("gate concurrency = %d, want 2", gate.Concurrency())
	}
}

func TestModelGateRPMDefaultLimits(t *testing.T) {
	gate := NewModelGate(0, 0, nil, nil)
	if gate.Concurrency() != DefaultExecConcurrency {
		t.Fatalf("default concurrency = %d", gate.Concurrency())
	}
	if gate.rpm.limit != DefaultExecRPM {
		t.Fatalf("default rpm = %d", gate.rpm.limit)
	}
}

func TestModelGateAcquireContextCancel(t *testing.T) {
	gate := NewModelGate(1, 100, time.Now, nil)
	rel, err := gate.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = gate.Acquire(ctx)
	if err == nil {
		t.Fatal("expected context cancellation error")
	}
	rel()
}
