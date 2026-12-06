package history

import (
	"context"
	"sync"
	"time"
)

// Default H3 lane rate limits (locked master plan §3.4 / task contract):
// at most 2 concurrent model requests and at most 8 model requests per minute.
// These are the lane's own sub-limits and stay at or below the process-wide
// model guardrails (curate.HistoryConcurrencyCap=4, HistoryRPMCap=20).
const (
	DefaultExecConcurrency = 2
	DefaultExecRPM         = 8
	rpmWindow              = time.Minute
)

// ClockFunc is an injectable clock for deterministic limiter tests.
type ClockFunc func() time.Time

// SleepFunc waits d or returns ctx.Err when the context is cancelled. Tests
// inject a fake sleep that advances a manual clock.
type SleepFunc func(ctx context.Context, d time.Duration) error

func realSleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// slidingRPM is a deterministic sliding-window requests-per-minute limiter.
// It is safe for concurrent use.
type slidingRPM struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	now    ClockFunc
	calls  []time.Time
}

func newSlidingRPM(limit int, now ClockFunc) *slidingRPM {
	if limit <= 0 {
		limit = DefaultExecRPM
	}
	if now == nil {
		now = time.Now
	}
	return &slidingRPM{limit: limit, window: rpmWindow, now: now}
}

// wait blocks (via sleep) until a token is available, then records the call.
// The sleep function is injected so tests never wait real minutes.
func (r *slidingRPM) wait(ctx context.Context, sleep SleepFunc) error {
	if sleep == nil {
		sleep = realSleep
	}
	for {
		r.mu.Lock()
		now := r.now()
		cutoff := now.Add(-r.window)
		kept := r.calls[:0]
		for _, t := range r.calls {
			if t.After(cutoff) {
				kept = append(kept, t)
			}
		}
		r.calls = kept
		var wait time.Duration
		if len(r.calls) >= r.limit {
			// The oldest recorded call ages out at oldest + window.
			wait = r.calls[0].Add(r.window).Sub(now)
			if wait < 0 {
				wait = 0
			}
		}
		r.mu.Unlock()

		if wait <= 0 {
			r.mu.Lock()
			r.calls = append(r.calls, r.now())
			r.mu.Unlock()
			return nil
		}
		if err := sleep(ctx, wait); err != nil {
			return err
		}
	}
}

// ModelGate enforces BOTH lane limits around every model request:
//   - a buffered semaphore caps in-flight calls at MaxConcurrency (default 2);
//   - a sliding one-minute window caps calls at MaxRPM (default 8).
//
// Acquire returns a release function the caller defers. The gate performs no
// I/O itself; the clock and sleep are injectable for deterministic tests.
type ModelGate struct {
	sem   chan struct{}
	rpm   *slidingRPM
	now   ClockFunc
	sleep SleepFunc
}

// NewModelGate builds a gate. Non-positive limits fall back to the locked
// defaults.
func NewModelGate(maxConcurrency, maxRPM int, now ClockFunc, sleep SleepFunc) *ModelGate {
	if maxConcurrency <= 0 {
		maxConcurrency = DefaultExecConcurrency
	}
	if now == nil {
		now = time.Now
	}
	return &ModelGate{
		sem:   make(chan struct{}, maxConcurrency),
		rpm:   newSlidingRPM(maxRPM, now),
		now:   now,
		sleep: sleep,
	}
}

// Concurrency returns the configured in-flight cap.
func (g *ModelGate) Concurrency() int { return cap(g.sem) }

// Acquire waits for an RPM token and then for a concurrency slot. On success
// the returned release must be called when the model call finishes.
func (g *ModelGate) Acquire(ctx context.Context) (func(), error) {
	if err := g.rpm.wait(ctx, g.sleep); err != nil {
		return nil, err
	}
	select {
	case g.sem <- struct{}{}:
		return func() { <-g.sem }, nil
	case <-ctx.Done():
		// RPM token was consumed; the sliding window records it only inside
		// wait() on success, so a cancellation before the semaphore does not
		// leave a recorded call.
		return nil, ctx.Err()
	}
}

// activeCalls is a test/observability helper reporting the current semaphore
// occupancy (best-effort, non-blocking).
func (g *ModelGate) activeCalls() int { return len(g.sem) }
