package store

import (
	"fmt"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

func TestColdLookupBatch_NoPerMissFullScan(t *testing.T) {
	t.Setenv("ENKEEP_COLD_TIER", "on")
	const asOf = "2026-12-15"

	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Lock()
	st.S.ActiveDays = []string{"2026-08-01", asOf}

	// Seed 40 cold dormant entries (half with evidence, half without) and 5 hot stable entries.
	wantCold := make(map[string]*entry.Entry, 40)
	for i := 0; i < 40; i++ {
		id := fmt.Sprintf("synth-cold-item-%03d", i)
		e := &entry.Entry{
			ID:     id,
			Facet:  entry.Workflow,
			Kind:   entry.KindRule,
			Grain:  entry.Action,
			Status: entry.Dormant,
			Origin: entry.Behavior,
			Text:   fmt.Sprintf("Synthetic build rule %03d", i),
			First:  "2026-08-01",
			Last:   "2026-08-05",
			Count:  1,
		}
		if i%2 == 0 {
			e.Evidence = []entry.Evidence{{
				Source: entry.SrcChat,
				Ref:    fmt.Sprintf("chats/synth-cold-%03d", i),
				Day:    "2026-08-05",
				N:      i + 1,
				Who:    entry.WhoSelf,
				Role:   "user",
				Quote:  fmt.Sprintf("Synthetic quote %03d", i),
			}}
		}
		st.S.Entries[id] = e
		wantCold[id] = e
	}
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("synth-hot-item-%03d", i)
		st.S.Entries[id] = &entry.Entry{
			ID:     id,
			Facet:  entry.Workflow,
			Kind:   entry.KindRule,
			Grain:  entry.Action,
			Status: entry.Stable,
			Origin: entry.Behavior,
			Text:   fmt.Sprintf("Synthetic hot rule %03d", i),
			First:  "2026-12-01",
			Last:   asOf,
			Count:  3,
		}
	}
	if err := st.Save(); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	if err := st.Retier(asOf); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	st.Unlock()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	st2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st2.Close() })
	if !st2.S.HasColdStore() {
		t.Fatal("expected unloaded cold store after reopen")
	}

	var scans atomic.Int64
	var coldLookups atomic.Int64
	st2.S.ColdScanHook = func() { scans.Add(1) }
	st2.S.ColdLookupHook = func(string) { coldLookups.Add(1) }

	cache := NewEntryLookupCache(st2.S)
	if cache == nil {
		t.Fatal("NewEntryLookupCache returned nil")
	}

	// Hot-only hits must trigger zero cold scans and zero cold lookups.
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("synth-hot-item-%03d", i)
		if got := cache.Lookup(id); got == nil || got.ID != id {
			t.Fatalf("hot lookup %s = %+v, want non-nil", id, got)
		}
	}
	if scans.Load() != 0 || coldLookups.Load() != 0 {
		t.Fatalf("hot-only lookups triggered scans=%d coldLookups=%d, want 0/0", scans.Load(), coldLookups.Load())
	}

	// Perform 200 mixed cold hits, repeated cold hits, and missing IDs.
	for round := 0; round < 3; round++ {
		for i := 0; i < 40; i++ {
			id := fmt.Sprintf("synth-cold-item-%03d", i)
			got := cache.Lookup(id)
			if got == nil {
				t.Fatalf("round %d: missing cold entry %s", round, id)
			}
			want := wantCold[id]
			if got.ID != want.ID || got.Text != want.Text || got.Status != want.Status || !reflect.DeepEqual(got.Evidence, want.Evidence) {
				t.Fatalf("round %d: cold entry %s mismatch:\ngot:  %+v\nwant: %+v", round, id, got, want)
			}
		}
		for i := 0; i < 30; i++ {
			missID := fmt.Sprintf("synth-missing-id-%03d", i)
			if got := cache.Lookup(missID); got != nil {
				t.Fatalf("round %d: missing ID %s unexpectedly returned %+v", round, missID, got)
			}
		}
	}

	if gotScans := scans.Load(); gotScans != 1 {
		t.Fatalf("ColdScanHook calls = %d, want exactly 1 (single lazy index build)", gotScans)
	}
	// Each distinct cold/missing ID hits batch.Lookup at most once thanks to the pass cache.
	if gotLookups := coldLookups.Load(); gotLookups != 70 {
		t.Fatalf("ColdLookupHook calls = %d, want 70 (40 cold + 30 missing, cached on repeat)", gotLookups)
	}

	// Verify Close releases file handles and transient index state cleanly.
	cache.Close()
	if got := cache.Lookup("synth-cold-item-000"); got != nil {
		t.Fatalf("lookup after Close = %+v, want nil", got)
	}
	if scans.Load() != 1 {
		t.Fatalf("lookup after Close triggered extra scan: %d", scans.Load())
	}

	// Verify EntryLookupWithBatch with an explicitly closed batch stays safe.
	batch := st2.S.NewColdEntryBatchLookup()
	if batch == nil {
		t.Fatal("NewColdEntryBatchLookup returned nil")
	}
	fn := EntryLookupWithBatch(st2.S, batch)
	if got := fn("synth-cold-item-001"); got == nil || got.ID != "synth-cold-item-001" {
		t.Fatalf("EntryLookupWithBatch cold hit = %+v", got)
	}
	if got := fn("synth-absent-id"); got != nil {
		t.Fatalf("EntryLookupWithBatch missing ID = %+v, want nil", got)
	}
	if scans.Load() != 2 {
		t.Fatalf("second independent batch expected scans=2, got %d", scans.Load())
	}
	batch.Close()
	if batch.entryFile != nil || batch.evFile != nil || batch.offsets != nil {
		t.Fatal("ColdEntryBatchLookup.Close did not release file handles and index map")
	}
	if got := batch.Lookup("synth-cold-item-002"); got != nil {
		t.Fatalf("batch.Lookup after Close = %+v, want nil", got)
	}
}
