package main

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/pressure"
)

type switchPressure struct{ high atomic.Bool }

func (s *switchPressure) Read(context.Context) pressure.Reading {
	if s.high.Load() {
		return pressure.Reading{Tier: pressure.L2, Reasons: []string{"mem_soft_limit"}}
	}
	return pressure.Reading{}
}

// A pass suspended on host pressure is not a failed try: the tick holds it for its cool-off and while the host stays at
// L2, then runs it again.
func TestTickRunsASuspendedDailyAgainOnceThePressureFalls(t *testing.T) {
	a, _ := toolApp(t)
	a.c.Live = &curate.Live{}
	var mu sync.Mutex
	now := time.Date(2026, 12, 7, 13, 30, 0, 0, time.UTC)
	a.c.Now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}
	a.c.Cfg.DailyAt, a.c.Cfg.WeeklyAt, a.c.Cfg.FastMinutes, a.c.Cfg.BackfillDays, a.c.Cfg.RerunRange = "03:30", "", 0, 0, ""
	a.hubLoc = time.UTC
	src := &switchPressure{}
	src.high.Store(true)
	a.c.Pressure = src
	a.c.TuneGovernor = func(g *pressure.Governor) {
		var clock sync.Mutex
		at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		g.Now = func() time.Time {
			clock.Lock()
			defer clock.Unlock()
			return at
		}
		g.Sleep = func(ctx context.Context, d time.Duration) error {
			clock.Lock()
			at = at.Add(d)
			clock.Unlock()
			return ctx.Err()
		}
	}
	const day = "2026-12-06"

	a.tick(t.Context())
	waitUntilIdle(t, a, 10*time.Second)
	a.mu.Lock()
	held, lastErr := a.suspended[day], a.lastErr
	a.mu.Unlock()
	if !held.owed || held.wait != suspendCoolOff || lastErr != "" || a.attempted(day) {
		t.Fatalf("after the suspension: held=%+v lastErr=%q attempted=%v", held, lastErr, a.attempted(day))
	}
	if _, failures, ok := a.dailyBackoffUntil(day); ok {
		t.Fatalf("the suspension counted as %d failure(s)", failures)
	}
	if a.c.DailyInFlight() || a.ran("daily", day) {
		t.Fatal("the suspended day is in flight or counted as run")
	}

	var starts []string
	a.startPassForTest = func(_ context.Context, kind, period string) bool {
		starts = append(starts, kind+" "+period)
		return true
	}
	src.high.Store(false)
	a.tick(t.Context()) // within the cool-off
	src.high.Store(true)
	advance(suspendCoolOff)
	a.tick(t.Context()) // the cool-off is over, the pressure is not
	if len(starts) != 0 {
		t.Fatalf("started while held: %v", starts)
	}
	src.high.Store(false)
	a.startPassForTest = nil
	a.tick(t.Context())
	waitUntilIdle(t, a, 10*time.Second)
	a.mu.Lock()
	_, still := a.suspended[day]
	lastErr = a.lastErr
	a.mu.Unlock()
	if still || lastErr != "" || !a.ran("daily", day) {
		t.Fatalf("after the pressure fell: held=%v lastErr=%q ran=%v", still, lastErr, a.ran("daily", day))
	}
}

// Past midnight a suspended scheduled day is no longer yesterday: the tick still runs it. A suspended rerun is left to
// its own queue.
func TestTickRunsAnOwedDayAfterMidnight(t *testing.T) {
	a, _ := toolApp(t)
	now := time.Date(2026, 12, 8, 0, 10, 0, 0, time.UTC)
	a.c.Now = func() time.Time { return now }
	a.c.Cfg.DailyAt, a.c.Cfg.WeeklyAt, a.c.Cfg.FastMinutes, a.c.Cfg.BackfillDays, a.c.Cfg.RerunRange = "03:30", "", 0, 0, ""
	a.hubLoc = time.UTC
	a.c.Pressure = &switchPressure{}
	var starts []string
	a.startPassForTest = func(_ context.Context, kind, period string) bool {
		starts = append(starts, kind+" "+period)
		return true
	}
	a.mu.Lock()
	a.suspendLocked("daily", "2026-12-05", now.Add(-time.Hour), false)
	a.suspendLocked("daily", "2026-12-06", now.Add(-time.Hour), true)
	a.suspendLocked("daily", "2026-12-06", now.Add(-time.Hour), false) // suspended again on a later run: still owed
	a.mu.Unlock()
	a.tick(t.Context())
	if len(starts) != 1 || starts[0] != "daily 2026-12-06" {
		t.Fatalf("starts = %v", starts)
	}
}

func TestSuspensionCoolOffDoublesUpToItsBound(t *testing.T) {
	a := newApp()
	now := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tried = []string{"2026-12-06", "backfill@2026-12-01"}
	for _, want := range []time.Duration{1, 2, 4, 8, 15, 15} {
		a.suspendLocked("daily", "2026-12-06", now, false)
		if got := a.suspended["2026-12-06"]; got.wait != want*time.Minute || !got.next.Equal(now.Add(got.wait)) {
			t.Fatalf("cool-off = %+v, want %d min", got, want)
		}
	}
	if len(a.tried) != 1 || a.tried[0] != "backfill@2026-12-01" {
		t.Fatalf("tried = %v", a.tried)
	}
}
