package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/history"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona/sdk/go/wire"
)

// seedSplitApp saves a few synthetic entries, moves the store to the split layout and publishes, so memory.entries
// has a page to serve.
func seedSplitApp(t *testing.T, a *app, st *store.Store) {
	t.Helper()
	a.c.Live = &curate.Live{}
	a.c.OnPublish = a.onPublish
	st.Lock()
	for i := 1; i <= 6; i++ {
		st.PutNewEntry(&entry.Entry{
			ID:    fmt.Sprintf("entry-%03d", i),
			Facet: entry.Workflow,
			Grain: entry.Action,
			Text:  fmt.Sprintf("synthetic habit %d for proj-001", i),
			Evidence: []entry.Evidence{
				{Source: "S1", Ref: "chat/chat-alpha", Day: "2026-11-01", N: i, Role: "user", Quote: "sample line one"},
				{Source: "S1", Ref: "chat/chat-alpha", Day: "2026-11-02", N: i, Role: "user", Quote: "sample line two"},
			},
		})
	}
	if err := st.Save(); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	// The tests run on the split layout: its sidecar writes are the paths under test.
	if rep, err := st.MigrateToSplit(store.SplitMigrateOptions{}); err != nil || !rep.Migrated {
		st.Unlock()
		t.Fatalf("migrate to the split layout: %+v, %v", rep, err)
	}
	a.c.Publish()
	st.Unlock()
	// Let the background publish refresh finish: it invalidates the memory caches once, after which the tests
	// measure what their own events change.
	a.DrainPublish()
}

func memoryPageJSON(t *testing.T, a *app) string {
	t.Helper()
	res, _, err := a.memoryPageCtx(t.Context(), memsrc.Params{Contribution: memorySourceID, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestDirtyRecordingAndHistoryDirty_ZeroStateRewriteAndZeroCacheInvalidation(t *testing.T) {
	a, st := newH2TestApp(t, true, nil)
	seedSplitApp(t, a, st)
	page := memoryPageJSON(t, a)
	gen := a.memCacheGeneration()
	snap := a.c.Live.Snapshot()
	saves := st.StateSaveCount()

	var wg sync.WaitGroup
	for i := range 100 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ev := wire.KBChangedEvent{Kind: "recordings", ID: fmt.Sprintf("rec-%03d", i), What: "minutes_updated"}
			if i%2 == 1 {
				ev = wire.KBChangedEvent{Kind: "chats", ID: fmt.Sprintf("chat-%03d", i), What: "messages"}
			}
			if _, err := a.event(context.Background(), "kb.changed", h2EventRaw(t, ev)); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	a.dirtyWG.Wait()

	if got := st.StateSaveCount(); got != saves {
		t.Fatalf("kb.changed rewrote state.json %d times, want 0", got-saves)
	}
	if got := a.memCacheGeneration(); got != gen {
		t.Fatalf("memory cache generation %d -> %d: kb.changed invalidated memory.entries", gen, got)
	}
	if a.c.Live.Snapshot() != snap {
		t.Fatal("kb.changed published a new snapshot")
	}
	if got := memoryPageJSON(t, a); got != page {
		t.Fatal("memory.entries changed after kb.changed")
	}

	var want []string
	for i := 0; i < 100; i += 2 {
		want = append(want, fmt.Sprintf("rec-%03d", i))
	}
	side := st.DirtyRecordingsSidecar()
	var got []string
	for id, reason := range side {
		if reason != "kb.changed:minutes_updated" {
			t.Fatalf("%s reason = %q", id, reason)
		}
		got = append(got, id)
	}
	sort.Strings(got)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("dirty recordings sidecar = %v, want %v", got, want)
	}
	reloaded, err := readState(filepath.Join(st.Dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range want {
		if reloaded.DirtyRecordings[id] != "kb.changed:minutes_updated" {
			t.Fatalf("%s not durable for the next daily pass: %+v", id, reloaded.DirtyRecordings)
		}
	}
	hs, err := history.Open(st.Dir)
	if err != nil {
		t.Fatal(err)
	}
	merged, err := hs.DirtySet().Merged()
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) != 50 {
		t.Fatalf("history dirty hints = %d, want 50", len(merged))
	}
}

func TestSaveOutsideStoreLock_ConcurrentMemoryEntriesP99(t *testing.T) {
	a, st := toolApp(t)
	seedSplitApp(t, a, st)
	memoryPageJSON(t, a) // warm the page cache

	const delay = 500 * time.Millisecond
	started := make(chan struct{})
	var once sync.Once
	st.SaveWriteHook = func() {
		once.Do(func() { close(started) })
		time.Sleep(delay)
	}
	sink := &historyStateSink{a: a}
	if err := sink.CommitHistoryUnit(context.Background(), synthHistoryProjection(), history.ModePilot); err != nil {
		t.Fatal(err)
	}
	saves := st.StateSaveCount()
	type result struct {
		saved bool
		err   error
		took  time.Duration
	}
	done := make(chan result, 1)
	go func() {
		t0 := time.Now()
		saved, err := sink.FlushHistory()
		done <- result{saved, err, time.Since(t0)}
	}()
	var r result
	received := false
	defer func() {
		// Wait for the flush even when the test stops early, so nothing reads the hook while it is cleared.
		if !received {
			r = <-done
		}
		st.SaveWriteHook = nil
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the checkpoint save never started writing")
	}

	// While the snapshot is written the store lock is free: kb.changed and actions take it at once.
	if !st.TryLock() {
		t.Fatal("store lock held while the checkpoint is written")
	}
	st.Unlock()

	var lat []time.Duration
	deadline := time.Now().Add(delay * 3 / 4)
	for time.Now().Before(deadline) {
		t0 := time.Now()
		if _, _, err := a.memoryPageCtx(t.Context(), memsrc.Params{Contribution: memorySourceID, Limit: 50}); err != nil {
			t.Fatal(err)
		}
		lat = append(lat, time.Since(t0))
	}
	r = <-done
	received = true
	if r.err != nil || !r.saved {
		t.Fatalf("checkpoint flush = saved %v, err %v", r.saved, r.err)
	}
	if r.took < delay {
		t.Fatalf("checkpoint flush took %v, less than the injected write delay", r.took)
	}
	if st.StateSaveCount() <= saves {
		t.Fatal("the checkpoint was not saved")
	}
	if len(lat) < 5 {
		t.Fatalf("only %d memory.entries reads during the save", len(lat))
	}
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	p99 := lat[(len(lat)*99)/100]
	if p99 >= 50*time.Millisecond {
		t.Fatalf("memory.entries P99 during a save = %v, want < 50ms", p99)
	}
	reloaded, err := readState(filepath.Join(st.Dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Entries["h3-synthetic-checkpoint"] == nil {
		t.Fatal("the detached checkpoint save lost the history entry")
	}
}

// TestApplyReruns_ConcurrentWithReleasedLockSaves checks that concurrent applyReruns calls, whose saves release the
// store lock while writing, never trim a request another call has not applied: every queued day reaches the state.
func TestApplyReruns_ConcurrentWithReleasedLockSaves(t *testing.T) {
	a, st := toolApp(t)
	seedSplitApp(t, a, st)
	st.SaveWriteHook = func() { time.Sleep(2 * time.Millisecond) }

	const n = 20
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			day := fmt.Sprintf("2026-01-%02d", i+1)
			a.rerunsMu.Lock()
			q := append(a.readReruns(), queuedRerun{From: day, To: day, Today: "2026-02-01", At: "2026-02-01T00:00:00Z"})
			b, err := json.Marshal(q)
			if err == nil {
				err = os.WriteFile(a.rerunsPath(), b, 0o600)
			}
			a.rerunsMu.Unlock()
			if err != nil {
				t.Error(err)
				return
			}
			a.applyReruns()
		}(i)
	}
	wg.Wait()
	st.SaveWriteHook = nil // every applyReruns has returned: no save is in flight

	if _, err := os.Stat(a.rerunsPath()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s still holds requests after every applyReruns returned (stat err %v)", rerunsFile, err)
	}
	st.Lock()
	queued := slices.Clone(st.S.RerunQueue)
	st.Unlock()
	for i := range n {
		if day := fmt.Sprintf("2026-01-%02d", i+1); !slices.Contains(queued, day) {
			t.Fatalf("rerun request for %s was lost: queue %v", day, queued)
		}
	}
	reloaded, err := readState(filepath.Join(st.Dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.RerunQueue) != len(queued) {
		t.Fatalf("saved rerun queue has %d days, in memory %d", len(reloaded.RerunQueue), len(queued))
	}
}
