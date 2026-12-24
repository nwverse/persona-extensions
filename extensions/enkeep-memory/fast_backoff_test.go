package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
)

func TestFastFailureBackoffSchedule(t *testing.T) {
	base := 10 * time.Minute
	cases := []struct {
		failures int
		want     time.Duration
	}{
		{0, 0},
		{1, 20 * time.Minute},
		{2, 40 * time.Minute},
		{3, time.Hour},
		{8, time.Hour},
	}
	for _, tc := range cases {
		if got := fastFailureBackoff(base, tc.failures); got != tc.want {
			t.Fatalf("failures=%d: backoff=%s, want %s", tc.failures, got, tc.want)
		}
	}
	if got := fastFailureBackoff(0, 3); got != 0 {
		t.Fatalf("zero cadence backoff = %s, want 0", got)
	}
}

func TestFastFailureBackoffDueAndReset(t *testing.T) {
	now := time.Date(2026, 12, 20, 4, 0, 0, 0, time.UTC)
	cfg := curate.Defaults()
	cfg.FastMinutes = 10
	a := &app{c: &curate.Curator{Cfg: cfg, Now: func() time.Time { return now }}}

	a.lastFast = now
	if !a.fastDueLocked(now.Add(10*time.Minute), 10*time.Minute) {
		t.Fatal("regular cadence was not due before any failure")
	}

	a.recordFastResult(errors.New("synthetic timeout"), false)
	a.mu.Lock()
	failures, until := a.fastFailures, a.fastBackoffUntil
	a.mu.Unlock()
	if failures != 1 || !until.Equal(now.Add(20*time.Minute)) {
		t.Fatalf("after failure: failures=%d until=%s", failures, until)
	}
	if a.fastDueLocked(now.Add(10*time.Minute), 10*time.Minute) {
		t.Fatal("fast path became due during the failure backoff")
	}
	if !a.fastDueLocked(now.Add(20*time.Minute), 10*time.Minute) {
		t.Fatal("fast path did not become due when backoff expired")
	}

	// Context cancellation from drain or a hot pause leaves the failure streak untouched.
	a.recordFastResult(context.Canceled, true)
	a.mu.Lock()
	failures = a.fastFailures
	a.mu.Unlock()
	if failures != 1 {
		t.Fatalf("cancelled run changed failures to %d, want 1", failures)
	}

	a.recordFastResult(nil, false)
	a.mu.Lock()
	failures, until = a.fastFailures, a.fastBackoffUntil
	a.mu.Unlock()
	if failures != 0 || !until.IsZero() {
		t.Fatalf("success did not clear backoff: failures=%d until=%s", failures, until)
	}
}
