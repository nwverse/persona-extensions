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
