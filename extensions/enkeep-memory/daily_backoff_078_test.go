package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/history"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/kbsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona/sdk/go/wire"
)

type toggleFailSource struct {
	kbsrc.Source
	mu       sync.Mutex
	failNext bool
	failErr  error
	recentN  atomic.Int32
}

func (s *toggleFailSource) Recent(ctx context.Context, since, until time.Time) ([]wire.KBEntry, error) {
	s.recentN.Add(1)
	s.mu.Lock()
	fail := s.failNext
	err := s.failErr
	s.mu.Unlock()
	if fail {
		return nil, err
	}
	return s.Source.Recent(ctx, since, until)
}

func TestDailyBackoffCurve078(t *testing.T) {
	want := []struct {
		failures int
		d        time.Duration
	}{
		{0, 0},
		{1, 5 * time.Minute},
		{2, 15 * time.Minute},
		{3, 30 * time.Minute},
		{4, 60 * time.Minute},
		{5, 120 * time.Minute},
		{6, 120 * time.Minute},
		{20, 120 * time.Minute},
	}
	for _, tc := range want {
		if got := dailyBackoffDuration(tc.failures); got != tc.d {
			t.Errorf("dailyBackoffDuration(%d) = %s, want %s", tc.failures, got, tc.d)
		}
	}
}

// TestDailyFailureBackoffAndNonStarvation078 verifies:
//   - consecutive failures of the same daily day back off (5m -> 15m -> ...) instead of restarting every minute;
//   - while daily is in backoff, a.running stays idle, history_lane runs freely in-window, and memory.entries answers;
//   - enkeep_rerun_status surfaces the active daily failure backoff and read-refused skip counts;
//   - once the underlying fault clears and daily succeeds, backoff resets to zero.
func TestDailyFailureBackoffAndNonStarvation078(t *testing.T) {
	a, st := toolApp(t)
	a.c.Live = &curate.Live{}

	var clockMu sync.Mutex
	// 2026-12-07 13:30 UTC (inside afternoon history window 13:00-17:00, after daily_at 03:30).
	now := time.Date(2026, 12, 7, 13, 30, 0, 0, time.UTC)
	getNow := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	src := &toggleFailSource{
		Source:   a.c.Src,
		failNext: true,
		failErr:  errors.New("synthetic hub transport timeout"),
	}
	a.c.Src = src
	a.c.Now = getNow
	a.c.Cfg.DailyAt = "03:30"
	a.c.Cfg.WeeklyAt = ""
	a.c.Cfg.FastMinutes = 0
	a.c.Cfg.BackfillDays = 0
	a.c.Cfg.RerunRange = ""
	a.hubLoc = time.UTC

	// Seed one published entry so memory.entries can be verified during backoff.
	st.Lock()
	st.S.Entries["e-backoff-1"] = &entry.Entry{
		ID: "e-backoff-1", Facet: entry.Interaction, Grain: entry.Class,
		Text: "keep responses concise and verifiable", Status: entry.Stable, Count: 3, Origin: entry.Behavior,
		First: "2026-12-01", Last: "2026-12-05", ActiveDays: []string{"2026-12-01", "2026-12-03", "2026-12-05"},
		Leverage: &entry.Leverage{Reach: entry.ReachCrossProject, Horizon: entry.HorizonLasting},
	}
	a.c.Publish()
	st.Unlock()

	const day = "2026-12-06"

	// Failure #1 at t=0 -> backoff 5m.
	a.tick(t.Context())
	waitUntilIdle(t, a, 10*time.Second)
	if got := src.recentN.Load(); got != 1 {
		t.Fatalf("after 1st failure: Recent calls = %d, want 1", got)
	}
	next1, fails1, ok := a.dailyBackoffUntil(day)
	if !ok || fails1 != 1 || !next1.Equal(getNow().Add(5*time.Minute)) {
		t.Fatalf("after 1st failure: backoff=(%v, %d, %v), want next=%v fails=1", next1, fails1, ok, getNow().Add(5*time.Minute))
	}

	// Ticks at +1m and +4m MUST NOT restart daily.
	for _, step := range []time.Duration{time.Minute, 3 * time.Minute} {
		advance(step)
		a.tick(t.Context())
		if r := a.runningNow(); r != "" {
			t.Fatalf("daily restarted prematurely during 5m backoff: running=%q", r)
		}
		if got := src.recentN.Load(); got != 1 {
			t.Fatalf("Recent calls grew during backoff: %d, want 1", got)
		}
	}

	// While in backoff, memory.entries remains available and responsive.
	rawArgs, _ := json.Marshal(map[string]any{"contribution": "memory", "limit": 20})
	out, err := a.memory(t.Context(), "entries", rawArgs)
	if err != nil {
		t.Fatalf("memory.entries failed during daily backoff: %v", err)
	}
	res := out.(memsrc.Result)
	if len(res.Entries) == 0 || res.Entries[0].ID != "e-backoff-1" {
		t.Fatalf("unexpected memory.entries during backoff: %+v", res.Entries)
	}

	// While in backoff, history_lane is NOT starved: maybeRunHistory launches a round cleanly.
	hl := curate.DefaultHistoryLane()
	hl.Enabled = true
	hl.Mode = curate.HistoryModeShadow
	hl.Windows = []string{"13:00-17:00"}
	a.mu.Lock()
	a.c.Cfg.HistoryLane = hl
	a.mu.Unlock()
	histDone := make(chan struct{})
	var histOnce sync.Once
	a.histSeams = &historyRunSeams{
		Caller:       &wiringFakeCaller{},
		Now:          getNow,
		Sleep:        func(context.Context, time.Duration) error { return nil },
		MemorySample: func() int64 { return 64 },
		AfterRound: func(_ *history.ExecReport, rerr error) {
			if rerr != nil {
				t.Errorf("history round during daily backoff errored: %v", rerr)
			}
			histOnce.Do(func() { close(histDone) })
		},
	}
	a.histMu.Lock()
	a.histLastDiscover = time.Now()
	a.histMu.Unlock()
	a.maybeRunHistory(t.Context())
	select {
	case <-histDone:
	case <-time.After(10 * time.Second):
		t.Fatal("history_lane was starved while daily was in backoff")
	}

	// enkeep_rerun_status surfaces both daily failure backoff and read-refused skip counts.
	a.c.Live.SetReadRefused("fast", "2026-12-07", 2)
	statusText, err := call(t, a, "enkeep_rerun_status", map[string]any{})
	if err != nil {
		t.Fatalf("enkeep_rerun_status: %v", err)
	}
	for _, want := range []string{"Daily failure backoff: 2026-12-06 (failures=1", "Read-refused skips: fast 2026-12-07=2."} {
		if !strings.Contains(statusText, want) {
			t.Errorf("enkeep_rerun_status missing %q:\n%s", want, statusText)
		}
	}

	// Disable history lane for the remaining backoff progression assertions.
	hl.Enabled = false
	a.mu.Lock()
	a.c.Cfg.HistoryLane = hl
	a.mu.Unlock()

	// At +5m (total elapsed 5m): daily retries and fails (#2) -> backoff widens to 15m.
	advance(time.Minute)
	a.tick(t.Context())
	waitUntilIdle(t, a, 10*time.Second)
	if got := src.recentN.Load(); got != 2 {
		t.Fatalf("after 2nd failure: Recent calls = %d, want 2", got)
	}
	next2, fails2, ok := a.dailyBackoffUntil(day)
	if !ok || fails2 != 2 || !next2.Equal(getNow().Add(15*time.Minute)) {
		t.Fatalf("after 2nd failure: backoff=(%v, %d, %v), want next=%v fails=2", next2, fails2, ok, getNow().Add(15*time.Minute))
	}

	// At +14m after 2nd failure: still skipped.
	advance(14 * time.Minute)
	a.tick(t.Context())
	if got := src.recentN.Load(); got != 2 {
		t.Fatalf("daily restarted before 15m backoff elapsed: Recent calls=%d", got)
	}

	// Clear the fault; at +15m after 2nd failure: daily runs, succeeds, and clears backoff to zero.
	// Note: a completed RunDaily invokes post-daily lookbacks (signals/cards/speakers) that make
	// additional Recent calls, so Recent calls grows to >= 3.
	src.mu.Lock()
	src.failNext = false
	src.mu.Unlock()
	advance(time.Minute)
	a.tick(t.Context())
	waitUntilIdle(t, a, 10*time.Second)
	if got := src.recentN.Load(); got < 3 {
		t.Fatalf("after recovery run: Recent calls = %d, want >= 3", got)
	}
	if _, failsAfter, stillBackedOff := a.dailyBackoffUntil(day); stillBackedOff || failsAfter != 0 {
		t.Fatalf("successful daily must clear backoff: still=%v fails=%d", stillBackedOff, failsAfter)
	}
	if !a.ran("daily", day) {
		t.Fatalf("expected daily %s to be marked ran after recovery", day)
	}

	// Next calendar day starts fresh at failure #1 (5m), not carrying over prior failures.
	src.mu.Lock()
	src.failNext = true
	src.mu.Unlock()
	advance(24 * time.Hour)
	a.tick(t.Context())
	waitUntilIdle(t, a, 10*time.Second)
	nextDay := "2026-12-07"
	nextTryNewDay, failsNewDay, okNewDay := a.dailyBackoffUntil(nextDay)
	if !okNewDay || failsNewDay != 1 || !nextTryNewDay.Equal(getNow().Add(5*time.Minute)) {
		t.Fatalf("new day backoff = (%v, %d, %v), want fails=1 wait=5m", nextTryNewDay, failsNewDay, okNewDay)
	}
}
