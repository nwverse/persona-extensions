package store

import (
	"fmt"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

func seedSyntheticColdCorpus(t *testing.T, st *Store, count int) map[string]string {
	t.Helper()
	st.S.ActiveDays = []string{"2026-11-01", "2026-12-10"}
	want := make(map[string]string, count)
	for i := 1; i <= count; i++ {
		id := fmt.Sprintf("syn-cold-%03d", i)
		txt := fmt.Sprintf("synthetic observation number %d", i)
		status := entry.Dormant
		if i%5 == 0 {
			status = entry.Stable
		}
		st.PutNewEntry(&entry.Entry{
			ID:     id,
			Facet:  entry.Workflow,
			Grain:  entry.Action,
			Text:   txt,
			Status: status,
			Origin: entry.Behavior,
			First:  "2026-10-01",
			Last:   "2026-10-15",
			Count:  1,
			Evidence: []entry.Evidence{{
				Source: entry.SrcChat,
				Ref:    "chats/synth-room",
				Day:    "2026-10-15",
				Who:    entry.WhoSelf,
				Quote:  "quote " + txt,
			}},
		})
		want[id] = txt
	}
	return want
}

// TestColdFlattenedRecoveredOnSaveWithoutLoss verifies that when a process exits after Save()
// while the cold tier was loaded (leaving state.json with MinReaderVersion==0 alongside an
// existing cold/manifest.json), reopening flags ColdFlattened() and the next coldRefs==0 Save()
// or RetierIfNeededLocked() cleanly restores the tiered cold boundary with zero entry loss.
func TestColdFlattenedRecoveredOnSaveWithoutLoss(t *testing.T) {
	t.Setenv("ENKEEP_COLD_TIER", "force")
	dir := t.TempDir()

	st, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	want := seedSyntheticColdCorpus(t, st, 25)
	if err := st.Save(); err != nil {
		t.Fatalf("Save seed: %v", err)
	}
	if err := st.Retier("2026-12-10"); err != nil {
		t.Fatalf("Retier initial: %v", err)
	}
	if st.ColdLoaded() {
		t.Fatal("expected cold tier unloaded after initial Retier")
	}

	// Simulate an interrupted pass that loaded cold and saved flattened state.json without re-tiering.
	rel, err := st.AcquireCold()
	if err != nil {
		t.Fatalf("AcquireCold: %v", err)
	}
	if err := st.Save(); err != nil {
		t.Fatalf("Save flattened: %v", err)
	}
	// Close without calling rel() to mimic crash/interruption leaving MinReaderVersion==0 on disk.
	_ = rel
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()

	if !reopened.ColdFlattened() {
		t.Fatal("expected ColdFlattened() == true after reopening flattened state alongside cold manifest")
	}
	if !reopened.NeedsColdRetier() {
		t.Fatal("expected NeedsColdRetier() == true when ColdFlattened() and coldRefs == 0")
	}

	// Safe Save() boundary with coldRefs == 0 must re-tier automatically and clear ColdFlattened.
	if err := reopened.Save(); err != nil {
		t.Fatalf("Save recover: %v", err)
	}
	if reopened.ColdFlattened() {
		t.Fatal("expected ColdFlattened() == false after Save recovery")
	}
	if reopened.ColdLoaded() {
		t.Fatal("expected ColdLoaded() == false after Save recovery")
	}
	if reopened.S.MinReaderVersion == 0 {
		t.Fatal("expected MinReaderVersion > 0 after Save recovery")
	}

	// Verify 100% zero entry loss across hot + cold.
	rel2, err := reopened.AcquireCold()
	if err != nil {
		t.Fatalf("AcquireCold verify: %v", err)
	}
	defer rel2()
	for id, txt := range want {
		e := reopened.S.Entries[id]
		if e == nil || e.Text != txt {
			t.Fatalf("entry %s missing or altered after flatten recovery: got %+v", id, e)
		}
	}
}

// TestColdAutoRetierWhenEntriesExceedThreshold verifies that when hot entries exceed
// ColdTierMinEntries with coldRefs == 0 and no prior cold tier, Save() automatically tiers
// eligible cold entries and preserves 100% of entries.
func TestColdAutoRetierWhenEntriesExceedThreshold(t *testing.T) {
	t.Setenv("ENKEEP_COLD_TIER", "")
	defer SetColdTierMinEntriesForTest(20)()

	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	want := seedSyntheticColdCorpus(t, st, 25)
	if err := st.Save(); err != nil {
		t.Fatalf("Save auto-retier: %v", err)
	}
	if st.ColdLoaded() {
		t.Fatal("expected Save() to auto-retier once len(Entries) >= ColdTierMinEntries")
	}
	if !st.S.HasColdStore() {
		t.Fatal("expected active cold store after auto-retier")
	}

	rel, err := st.AcquireCold()
	if err != nil {
		t.Fatalf("AcquireCold verify: %v", err)
	}
	defer rel()
	for id, txt := range want {
		e := st.S.Entries[id]
		if e == nil || e.Text != txt {
			t.Fatalf("entry %s missing or altered after auto-retier: got %+v", id, e)
		}
	}
}
