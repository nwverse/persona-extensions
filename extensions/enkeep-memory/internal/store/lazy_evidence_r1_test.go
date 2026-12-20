package store

import (
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

func buildLazyTestSplitStore(t *testing.T, entries []*entry.Entry) string {
	t.Helper()
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	st.Lock()
	for _, e := range entries {
		st.S.Entries[e.ID] = e
	}
	if err := st.Save(); err != nil {
		st.Unlock()
		t.Fatalf("Save: %v", err)
	}
	if _, err := st.MigrateToSplit(SplitMigrateOptions{}); err != nil {
		st.Unlock()
		t.Fatalf("MigrateToSplit: %v", err)
	}
	st.Unlock()
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	return dir
}

func TestApplyLiveDeltaOverlayConcurrentWithTransientCacheRace(t *testing.T) {
	baseEntry := &entry.Entry{
		ID:         "ent-overlay-race-1",
		Facet:      entry.Interaction,
		Grain:      entry.Action,
		Type:       "rule",
		Status:     entry.Stable,
		Origin:     entry.Behavior,
		Text:       "Always check overlay slice isolation under concurrency",
		First:      "2026-11-10",
		Last:       "2026-12-01",
		Count:      3,
		ActiveDays: []string{"2026-11-10", "2026-11-20", "2026-12-01"},
		Kinds:      []string{entry.SrcChat},
		Evidence: []entry.Evidence{
			{Source: entry.SrcChat, Ref: "chats/base-1", Day: "2026-11-10", N: 1, Who: entry.WhoSelf, Role: "user", Authority: entry.AuthDirectSelfCorrection, Quote: "Quote one."},
			{Source: entry.SrcChat, Ref: "chats/base-2", Day: "2026-11-20", N: 2, Who: entry.WhoSelf, Role: "user", Authority: entry.AuthDirectSelfCorrection, Quote: "Quote two."},
			{Source: entry.SrcChat, Ref: "chats/base-3", Day: "2026-12-01", N: 3, Who: entry.WhoSelf, Role: "user", Authority: entry.AuthDirectSelfStatement, Quote: "Quote three."},
		},
	}
	dir := buildLazyTestSplitStore(t, []*entry.Entry{baseEntry})

	lazyStore, err := OpenWithOptions(dir, OpenOptions{
		LazyEvidence:      true,
		LazyLedgers:       true,
		LazyMemberSummary: true,
		SlimServeEntries:  true,
	})
	if err != nil {
		t.Fatalf("OpenWithOptions lazy: %v", err)
	}
	defer lazyStore.Close()
	base := lazyStore.ReadProjection(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))
	if !base.IsEvidenceLazy(base.Entries[baseEntry.ID]) {
		t.Fatalf("expected %s to be lazy in base snapshot", baseEntry.ID)
	}

	// Keep transient evidence cache actively populated with baseEntry.ID across concurrent overlays.
	release := base.AcquireEvidenceTransient()
	defer release()
	base.PrefetchEvidenceTransient([]string{baseEntry.ID})
	gotCached := base.EntryEvidence(base.Entries[baseEntry.ID])
	if len(gotCached) != 3 {
		t.Fatalf("prefetched evidence len = %d, want 3", len(gotCached))
	}
	if cap(gotCached) != len(gotCached) {
		t.Fatalf("cached evidence slice must be capacity-capped: len=%d cap=%d", len(gotCached), cap(gotCached))
	}

	const workers = 8
	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for g := 0; g < workers; g++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for iter := 0; iter < 5; iter++ {
				cand := baseEntry.Clone()
				cand.Evidence = []entry.Evidence{
					{
						Source:    entry.SrcChat,
						Ref:       fmt.Sprintf("chats/delta-%d-%d", idx, iter),
						Day:       "2026-12-10",
						N:         10 + idx*10 + iter,
						Who:       entry.WhoSelf,
						Role:      "user",
						Authority: entry.AuthDirectSelfStatement,
						Quote:     fmt.Sprintf("Delta quote %d-%d", idx, iter),
					},
				}
				snap := &LiveDeltaSnapshot{
					Gen: uint64(idx*100 + iter + 1),
					Events: []LiveDeltaEvent{
						{
							EventID: fmt.Sprintf("ev-%d-%d", idx, iter),
							Kind:    LiveDeltaFastObserve,
							Day:     "2026-12-10",
							At:      "2026-12-10T10:00:00Z",
							Entry:   cand,
						},
					},
				}
				out, _, _ := ApplyLiveDeltaOverlay(base, snap)
				if out.transient != nil {
					errCh <- fmt.Errorf("worker %d: overlay must isolate transient cache (want nil)", idx)
					return
				}
				merged := out.Entries[baseEntry.ID]
				if merged == nil || len(merged.Evidence) != 4 {
					errCh <- fmt.Errorf("worker %d: merged evidence len = %d, want 4", idx, len(merged.Evidence))
					return
				}
				// Concurrent reader on base must still see the exact 3 unmodified rows.
				baseRows := base.EntryEvidence(base.Entries[baseEntry.ID])
				if len(baseRows) != 3 || baseRows[2].Ref != "chats/base-3" {
					errCh <- fmt.Errorf("worker %d: base evidence corrupted: %+v", idx, baseRows)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}

func TestEvidenceSidecarCorruptionReturnsError(t *testing.T) {
	e1 := &entry.Entry{
		ID:     "ent-corrupt-1",
		Facet:  entry.Workflow,
		Grain:  entry.Action,
		Type:   "rule",
		Status: entry.Stable,
		Text:   "Keep sidecar reads fail-loud on corrupted records",
		First:  "2026-11-10",
		Last:   "2026-12-01",
		Count:  2,
		Evidence: []entry.Evidence{
			{Source: entry.SrcChat, Ref: "chats/c-1", Day: "2026-11-10", N: 1, Who: entry.WhoSelf, Quote: "First quote."},
			{Source: entry.SrcChat, Ref: "chats/c-2", Day: "2026-12-01", N: 2, Who: entry.WhoSelf, Quote: "Second quote."},
		},
	}
	e2 := &entry.Entry{
		ID:     "ent-corrupt-2",
		Facet:  entry.Workflow,
		Grain:  entry.Action,
		Type:   "rule",
		Status: entry.Stable,
		Text:   "Second entry sharing sorted sidecar block",
		First:  "2026-11-11",
		Last:   "2026-12-02",
		Count:  2,
		Evidence: []entry.Evidence{
			{Source: entry.SrcChat, Ref: "chats/c-3", Day: "2026-11-11", N: 3, Who: entry.WhoSelf, Quote: "Third quote."},
			{Source: entry.SrcChat, Ref: "chats/c-4", Day: "2026-12-02", N: 4, Who: entry.WhoSelf, Quote: "Fourth quote."},
		},
	}
	dir := buildLazyTestSplitStore(t, []*entry.Entry{e1, e2})

	lazyStore, err := OpenWithOptions(dir, OpenOptions{LazyEvidence: true})
	if err != nil {
		t.Fatalf("OpenWithOptions lazy: %v", err)
	}
	defer lazyStore.Close()
	st := lazyStore.S
	if st.evSidecar == nil {
		t.Fatal("expected evSidecar to be initialized")
	}

	// Corrupt the sidecar JSON payload in place (same byte length so committed size matches).
	evPath := evidenceGenPath(st.evSidecar.dataDir, st.evSidecar.gen)
	raw, err := os.ReadFile(evPath)
	if err != nil {
		t.Fatalf("read sidecar: %v", err)
	}
	corrupt := append([]byte(nil), raw...)
	if len(corrupt) < 20 {
		t.Fatalf("unexpected tiny sidecar (%d bytes)", len(corrupt))
	}
	for i := 5; i < 15; i++ {
		corrupt[i] = '{'
	}
	if err := os.WriteFile(evPath, corrupt, 0o600); err != nil {
		t.Fatalf("write corrupt sidecar: %v", err)
	}

	if _, err := st.evSidecar.lookupBatch([]string{e1.ID, e2.ID}); err == nil {
		t.Fatal("lookupBatch must return an error on corrupted sidecar JSON")
	}
	if err := st.evSidecar.streamLazy(nil, func(string, []entry.Evidence) {}); err == nil {
		t.Fatal("streamLazy must return an error on corrupted sidecar JSON")
	}
	if err := st.ForEachEntryEvidenceE(nil, func(*entry.Entry, []entry.Evidence) {}); err == nil {
		t.Fatal("ForEachEntryEvidenceE must return an error on corrupted sidecar JSON")
	}

	// Truncating the file mid-record (no trailing newline) must also error explicitly.
	if err := os.WriteFile(evPath, raw[:len(raw)/2], 0o600); err != nil {
		t.Fatalf("write truncated sidecar: %v", err)
	}
	if _, err := st.evSidecar.lookupBatch([]string{e1.ID, e2.ID}); err == nil {
		t.Fatal("lookupBatch must return an error on truncated sidecar line")
	}
	if err := st.evSidecar.streamLazy(nil, func(string, []entry.Evidence) {}); err == nil {
		t.Fatal("streamLazy must return an error on truncated sidecar line")
	}
}

func TestLazyEvidenceMinDayAndPtrIsolation(t *testing.T) {
	e := &entry.Entry{
		ID:     "ent-minday-ptr-1",
		Facet:  entry.Workflow,
		Grain:  entry.Action,
		Type:   "rule",
		Status: entry.Stable,
		Text:   "Ignore malformed non-YYYY-MM-DD day strings in minDay",
		First:  "2026-11-10",
		Last:   "2026-12-05",
		Count:  3,
		Evidence: []entry.Evidence{
			{Source: entry.SrcChat, Ref: "chats/m-0", Day: "2025", N: 1, Who: entry.WhoSelf, Quote: "Short malformed day."},
			{Source: entry.SrcChat, Ref: "chats/m-1", Day: "2026-11-10", N: 2, Who: entry.WhoSelf, Quote: "Valid earlier day."},
			{Source: entry.SrcChat, Ref: "chats/m-2", Day: "2026-12-05", N: 3, Who: entry.WhoSelf, Quote: "Valid later day."},
		},
	}
	dir := buildLazyTestSplitStore(t, []*entry.Entry{e})

	eagerStore, err := OpenWithOptions(dir, OpenOptions{LazyEvidence: false})
	if err != nil {
		t.Fatalf("OpenWithOptions eager: %v", err)
	}
	defer eagerStore.Close()
	lazyStore, err := OpenWithOptions(dir, OpenOptions{LazyEvidence: true})
	if err != nil {
		t.Fatalf("OpenWithOptions lazy: %v", err)
	}
	defer lazyStore.Close()

	gotEager := eagerStore.S.EntryEvidenceMinDay(eagerStore.S.Entries[e.ID])
	gotLazy := lazyStore.S.EntryEvidenceMinDay(lazyStore.S.Entries[e.ID])
	if gotEager != "2026-11-10" || gotLazy != "2026-11-10" {
		t.Fatalf("EntryEvidenceMinDay mismatch: eager=%q lazy=%q want 2026-11-10", gotEager, gotLazy)
	}

	// Pointer binding check: a fresh *entry.Entry with the same ID must NOT match stale evLazy metadata.
	fresh := lazyStore.S.Entries[e.ID].Clone()
	if lazyStore.S.IsEvidenceLazy(fresh) {
		t.Fatal("cloned entry with distinct pointer must not match original state's evLazy metadata")
	}

	// State.Clone() must clone evLazy independently and rebind ptr to cloned Entries[id].
	cloned, err := lazyStore.S.Clone(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("State.Clone: %v", err)
	}
	if !cloned.IsEvidenceLazy(cloned.Entries[e.ID]) {
		t.Fatal("cloned state entry must remain lazy with rebound ptr")
	}
	if got := cloned.EntryEvidenceCount(cloned.Entries[e.ID]); got != 3 {
		t.Fatalf("cloned EntryEvidenceCount = %d, want 3", got)
	}
	delete(cloned.evLazy, e.ID)
	if !lazyStore.S.IsEvidenceLazy(lazyStore.S.Entries[e.ID]) {
		t.Fatal("mutating cloned.evLazy must not affect source state's evLazy")
	}
}
