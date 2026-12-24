package curate

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/pressure"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

type pauseAfterFirstConsolidation struct {
	calls atomic.Int32
	c     *Curator
}

func (m *pauseAfterFirstConsolidation) Complete(_ context.Context, _ model.Request) (model.Response, error) {
	if m.calls.Add(1) == 1 {
		m.c.SetPauseBackground(true)
	}
	return model.Response{Text: `{"decisions":[]}`, InTokens: 8, OutTokens: 4}, nil
}

func TestStreamingConsolidationPausesAtTheNextBatchBoundary(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	day := "2026-12-20"
	st.Lock()
	for i := 0; i < 40; i++ {
		a := synthTieredAction(entry.Workflow, "review",
			fmt.Sprintf("synthetic garden review %02d", i),
			"check the garden gate", "record the result", "garden",
			fmt.Sprintf("chats/garden-%02d", i), day, entry.Candidate)
		st.S.Entries[a.ID] = a
	}
	st.Unlock()

	cfg := Defaults()
	c := &Curator{St: st, Cfg: cfg, Loc: time.UTC, Workers: 1,
		Now:   func() time.Time { return time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC) },
		Logf:  func(string, ...any) {},
		Live:  &Live{},
		Model: nil,
	}
	c.SetPauseBackground(false)
	m := &pauseAfterFirstConsolidation{c: c}
	c.Model = m
	run := &store.Run{ID: "synthetic-pause", Kind: "daily", Period: day, Counts: map[string]int{}}

	err = c.consolidateStreamingExec(context.Background(), m, day, run, nil, true, true)
	if !errors.Is(err, ErrBackgroundPaused) {
		t.Fatalf("consolidation error = %v, want ErrBackgroundPaused", err)
	}
	if got := m.calls.Load(); got != 1 {
		t.Fatalf("model calls after hot pause = %d, want 1 (the in-flight batch finishes, no next batch starts)", got)
	}
	if !st.TryLock() {
		t.Fatal("store lock remained held after the paused return")
	}
	st.Unlock()

	c.SetPauseBackground(false)
}

type syntheticHighPressureSource struct{}

func (syntheticHighPressureSource) Read(context.Context) pressure.Reading {
	return pressure.Reading{Tier: pressure.L2, Reasons: []string{"synthetic_pressure"}}
}

func TestStreamingConsolidationReturnsPressureSuspension(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	day := "2026-12-20"
	st.Lock()
	a := synthTieredAction(entry.Workflow, "review", "synthetic pressure action",
		"check the gate", "record the result", "garden", "chats/garden-pressure", day, entry.Candidate)
	st.S.Entries[a.ID] = a
	st.Unlock()

	c := &Curator{St: st, Cfg: Defaults(), Loc: time.UTC, Workers: 1,
		Now:  func() time.Time { return time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC) },
		Logf: func(string, ...any) {}, Live: &Live{}}
	var calls atomic.Int32
	m := stubModelFunc(func(context.Context, model.Request) (model.Response, error) {
		calls.Add(1)
		return model.Response{Text: `{"decisions":[]}`}, nil
	})
	run := &store.Run{ID: "synthetic-pressure", Kind: "daily", Period: day, Counts: map[string]int{}}

	cur := time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC)
	g := pressure.NewGovernor(syntheticHighPressureSource{}, 1, nil)
	g.Now = func() time.Time { return cur }
	g.Sleep = func(_ context.Context, d time.Duration) error {
		cur = cur.Add(d)
		return nil
	}
	ctx := pressure.With(context.Background(), g)
	err = c.consolidateStreamingExec(ctx, m, day, run, nil, true, true)
	if !errors.Is(err, pressure.ErrSuspended) {
		t.Fatalf("consolidation error = %v, want pressure.ErrSuspended", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("model calls = %d, want 0 at the pressure yield", calls.Load())
	}
	if !st.TryLock() {
		t.Fatal("store lock remained held after pressure suspension")
	}
	st.Unlock()
}
