package main

import (
	"context"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func TestStartupRunFastAsync_DoesNotBlockDaily(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 20, 4, 0, 0, 0, time.UTC)
	cfg := curate.Defaults()
	cfg.BackfillDays = 0
	cfg.FastMinutes = 10
	cfg.DailyAt = "03:30"
	cfg.WeeklyAt = ""

	a := newApp()
	a.c = &curate.Curator{St: st, Cfg: cfg, Loc: time.UTC, Now: func() time.Time { return now }, Live: &curate.Live{}}
	a.fastStartupDelay = 150 * time.Millisecond
	a.fastRunTimeout = 5 * time.Second

	dailyStarted := make(chan time.Time, 1)
	a.startPassForTest = func(_ context.Context, kind, _ string) bool {
		if kind == "daily" {
			dailyStarted <- time.Now()
		}
		return true
	}
	fastStarted := make(chan struct{})
	fastReturned := make(chan struct{})
	a.fastRun = func(ctx context.Context) error {
		close(fastStarted)
		<-ctx.Done()
		close(fastReturned)
		return ctx.Err()
	}

	t0 := time.Now()
	a.tick(context.Background())
	select {
	case at := <-dailyStarted:
		if at.Sub(t0) >= 500*time.Millisecond {
			t.Fatalf("daily start took %s, want under 500ms", at.Sub(t0))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first tick did not start daily")
	}

	select {
	case <-fastStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("delayed fast path did not start")
	}

	closeDone := make(chan struct{})
	go func() {
		a.Close()
		close(closeDone)
	}()
	select {
	case <-closeDone:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not finish within the graceful-stop budget")
	}
	select {
	case <-fastReturned:
	default:
		t.Fatal("fast goroutine had not returned when Close finished")
	}
	waited := make(chan struct{})
	go func() {
		a.fastWG.Wait()
		close(waited)
	}()
	select {
	case <-waited:
	case <-time.After(100 * time.Millisecond):
		t.Fatal("fastWG still busy after Close")
	}
}
