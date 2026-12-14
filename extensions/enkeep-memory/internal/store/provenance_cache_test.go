package store

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

func TestEnsureProvenanceCacheRecomputesAndIsIdempotent(t *testing.T) {
	st := &State{
		Version: Version,
		SeenSessions: map[string]*SeenSession{
			"host-a/ses-auto": {
				ByPersona:    true,
				SessionClass: entry.SessionDispatchedTask,
			},
			"host-a/ses-human": {
				SessionClass: entry.SessionDirectHuman,
			},
		},
		Entries: map[string]*entry.Entry{
			"e-polluted": {
				ID:                 "e-polluted",
				Facet:              entry.Interaction,
				Grain:              entry.Action,
				Status:             entry.Stable,
				ObservedUserWeeks:  []string{"2026-W49", "2026-W50"}, // W49 came from automated session
				ObservedSceneTypes: []string{entry.SceneAgentWorkflow, entry.SceneAssistantChat},
				Evidence: []entry.Evidence{
					{
						Source:    entry.SrcAgent,
						Ref:       "agents/host-a/ses-auto",
						Day:       "2026-12-02", // 2026-W49
						Who:       entry.WhoSelf,
						Role:      "user",
						Authority: entry.AuthDirectSelfStatement,
						Quote:     "Automated prompt line",
					},
					{
						Source:       entry.SrcAssistant,
						Ref:          "chats/c1",
						Day:          "2026-12-09", // 2026-W50
						Who:          entry.WhoSelf,
						Role:         "user",
						Authority:    entry.AuthDirectSelfStatement,
						SessionClass: entry.SessionDirectHuman,
						Quote:        "Direct human quote",
					},
				},
			},
			// Detached cold MemberSummary with polluted automated refs.
			"e-cold-summary": {
				ID:      "e-cold-summary",
				Facet:   entry.Interaction,
				Grain:   entry.Class,
				Status:  entry.Stable,
				Members: []string{"cold-leaf-1"},
				MemberSummary: &entry.MemberSummary{
					Ledger: &entry.MemberLedgerSummary{
						Leaves: []entry.MemberLeafEvent{
							{Day: "2026-12-02", Ref: "agents/host-a/ses-auto", LeafID: "cold-leaf-1"},
							{Day: "2026-12-09", Ref: "agents/host-a/ses-human", LeafID: "cold-leaf-2"},
						},
					},
					Overview: &entry.MemberOverviewSummary{
						Sources: []entry.MemberOverviewSource{
							{Day: "2026-12-02", Ref: "agents/host-a/ses-auto", Group: "agents/host-a/ses-auto"},
							{Day: "2026-12-09", Ref: "agents/host-a/ses-human", Group: "agents/host-a/ses-human"},
						},
						CorrRefs: []string{"agents/host-a/ses-auto@2026-12-02", "agents/host-a/ses-human@2026-12-09"},
					},
				},
			},
		},
	}

	rep1 := EnsureProvenanceCache(st)
	if rep1.Skipped {
		t.Fatalf("first EnsureProvenanceCache unexpectedly skipped")
	}
	if st.Version != Version {
		t.Fatalf("State.Version changed to %d, want %d", st.Version, Version)
	}
	if st.ProvenanceCacheVersion != CurrentProvenanceCacheVersion {
		t.Fatalf("ProvenanceCacheVersion = %d, want %d", st.ProvenanceCacheVersion, CurrentProvenanceCacheVersion)
	}
	e := st.Entries["e-polluted"]
	if !slices.Equal(e.ObservedUserWeeks, []string{"2026-W50"}) {
		t.Fatalf("ObservedUserWeeks = %v, want [2026-W50]", e.ObservedUserWeeks)
	}
	if !slices.Equal(e.ObservedSceneTypes, []string{entry.SceneAssistantChat}) {
		t.Fatalf("ObservedSceneTypes = %v, want [%s]", e.ObservedSceneTypes, entry.SceneAssistantChat)
	}
	if rep1.WeeksRemoved != 1 || rep1.ScenesRemoved != 1 {
		t.Fatalf("expected WeeksRemoved=1 ScenesRemoved=1, got %+v", rep1)
	}

	ms := st.Entries["e-cold-summary"].MemberSummary
	if len(ms.Ledger.Leaves) != 1 || ms.Ledger.Leaves[0].Ref != "agents/host-a/ses-human" {
		t.Fatalf("detached MemberSummary.Ledger.Leaves not scrubbed: %+v", ms.Ledger.Leaves)
	}
	if len(ms.Overview.Sources) != 1 || ms.Overview.Sources[0].Ref != "agents/host-a/ses-human" {
		t.Fatalf("detached MemberSummary.Overview.Sources not scrubbed: %+v", ms.Overview.Sources)
	}
	if len(ms.Overview.CorrRefs) != 1 || ms.Overview.CorrRefs[0] != "agents/host-a/ses-human@2026-12-09" {
		t.Fatalf("detached MemberSummary.Overview.CorrRefs not scrubbed: %+v", ms.Overview.CorrRefs)
	}

	// Second call must be a strict zero-work no-op.
	rep2 := EnsureProvenanceCache(st)
	if !rep2.Skipped || rep2.EntriesUpdated != 0 {
		t.Fatalf("second EnsureProvenanceCache was not a no-op: %+v", rep2)
	}
}

func countOSOpenFDsUnderDir(dir string) (int, bool) {
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return 0, false
	}
	prefix := filepath.Clean(dir) + string(filepath.Separator)
	n := 0
	for _, e := range entries {
		link, err := os.Readlink(filepath.Join("/proc/self/fd", e.Name()))
		if err == nil && strings.HasPrefix(filepath.Clean(link), prefix) {
			n++
		}
	}
	return n, true
}

// TestEnsureProvenanceCacheLocked_BoundedColdScansParityAndZeroFDLeak verifies
// that EnsureProvenanceCacheLocked Pass 2 uses a pass-scoped untrimmed lookup
// cache so:
//   - Snapshots with entries_index incur 0 full cold scans (ColdScanHook == 0);
//   - Legacy snapshots without entries_index incur at most 1 full cold scan
//     (ColdScanHook <= 1) regardless of container/member count;
//   - Every unique cold member, depth-2 grandchild, and counter is read at most
//     once from cold storage across all hot containers;
//   - Rebuilt MemberSummary values match direct ColdEntryByID rebuilds 100%
//     (including untrimmed Why/Pitfall/Fix/Quote fields);
//   - Zero cold segment file descriptors remain open after return.
func TestEnsureProvenanceCacheLocked_BoundedColdScansParityAndZeroFDLeak(t *testing.T) {
	t.Setenv("ENKEEP_COLD_TIER", "on")
	const asOf = "2026-12-14"
	const oldDay = "2026-08-05"

	buildTieredFixture := func(t *testing.T, stripIndex bool) (dir string, containerIDs []string) {
		t.Helper()
		dir = t.TempDir()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		s.Lock()
		s.S.ActiveDays = []string{oldDay, asOf}
		s.S.SeenSessions = map[string]*SeenSession{
			"node-synth/ses-auto":  {ByPersona: true, SessionClass: entry.SessionDispatchedTask},
			"node-synth/ses-human": {SessionClass: entry.SessionDirectHuman},
		}

		makeColdLeaf := func(id, facetText, quote, ref string) *entry.Entry {
			return &entry.Entry{
				ID:      id,
				Facet:   entry.Interaction,
				Kind:    entry.KindRule,
				Grain:   entry.Action,
				Status:  entry.Dormant,
				Origin:  entry.SelfReport,
				Text:    facetText,
				Why:     "Synthetic why rationale for " + id,
				Pitfall: "Synthetic pitfall note for " + id,
				Fix:     "Synthetic fix step for " + id,
				First:   oldDay,
				Last:    oldDay,
				Count:   2,
				Evidence: []entry.Evidence{{
					Source:       entry.SrcAgent,
					Ref:          ref,
					Day:          oldDay,
					N:            1,
					Who:          entry.WhoSelf,
					Role:         "user",
					Authority:    entry.AuthDirectSelfStatement,
					SessionClass: entry.SessionDirectHuman,
					Quote:        quote,
				}},
			}
		}

		// Shared cold leaves, depth-2 cold grandchild + cold parent container,
		// cold counter, and dead cold entry.
		coldLeafA := makeColdLeaf("synth-prov-cold-a", "Prefer concise changelogs", "Always keep changelog bullets short", "agents/node-synth/ses-human")
		coldLeafB := makeColdLeaf("synth-prov-cold-b", "Avoid noisy wrappers", "Skip redundant wrapper logs", "agents/node-synth/ses-human")
		coldLeafAuto := makeColdLeaf("synth-prov-cold-auto", "Automated prompt echo", "Dispatched task boilerplate", "agents/node-synth/ses-auto")
		coldGrandLeaf := makeColdLeaf("synth-prov-cold-grand", "Verify checksums before upload", "Double check sha256 before publishing", "agents/node-synth/ses-human")
		coldMidContainer := &entry.Entry{
			ID:      "synth-prov-cold-mid",
			Facet:   entry.Interaction,
			Kind:    entry.KindRule,
			Grain:   entry.Class,
			Status:  entry.Dormant,
			Origin:  entry.Behavior,
			Text:    "Synthetic intermediate cold container",
			Members: []string{coldGrandLeaf.ID, coldLeafA.ID},
			First:   oldDay,
			Last:    oldDay,
			Count:   2,
		}
		coldCounterLive := makeColdLeaf("synth-prov-cold-ctr-live", "Counter example keeping verbose output", "Exception when debugging trace failures", "agents/node-synth/ses-human")
		coldCounterDead := &entry.Entry{
			ID:     "synth-prov-cold-ctr-dead",
			Facet:  entry.Interaction,
			Kind:   entry.KindRule,
			Grain:  entry.Action,
			Status: entry.Retired,
			Text:   "Retired counter example",
			First:  oldDay,
			Last:   oldDay,
			Count:  1,
		}
		coldDeadMember := &entry.Entry{
			ID:      "synth-prov-cold-dead",
			Facet:   entry.Interaction,
			Kind:    entry.KindRule,
			Grain:   entry.Action,
			Status:  entry.Retired,
			Deleted: true,
			Text:    "Deleted cold member",
			First:   oldDay,
			Last:    oldDay,
			Count:   1,
		}

		for _, e := range []*entry.Entry{
			coldLeafA, coldLeafB, coldLeafAuto, coldGrandLeaf,
			coldMidContainer, coldCounterLive, coldCounterDead, coldDeadMember,
		} {
			s.S.Entries[e.ID] = e
		}

		// Create 6 hot containers sharing overlapping cold members & counters so
		// uncached ColdEntryByID would scan cold segments dozens of times.
		for i := 0; i < 6; i++ {
			cid := fmt.Sprintf("synth-prov-hot-cont-%02d", i)
			containerIDs = append(containerIDs, cid)
			s.S.Entries[cid] = &entry.Entry{
				ID:       cid,
				Facet:    entry.Interaction,
				Kind:     entry.KindRule,
				Grain:    entry.Class,
				Status:   entry.Stable,
				Origin:   entry.Behavior,
				Text:     fmt.Sprintf("Synthetic hot summary container %02d", i),
				Members:  []string{coldLeafA.ID, coldLeafB.ID, coldLeafAuto.ID, coldMidContainer.ID, coldDeadMember.ID, "synth-prov-dangling"},
				Counters: []string{coldCounterLive.ID, coldCounterDead.ID},
				First:    oldDay,
				Last:     asOf,
				Count:    4,
			}
		}

		// Force ProvenanceCacheVersion back to 0 so EnsureProvenanceCacheLocked runs Pass 1+2.
		s.S.ProvenanceCacheVersion = 0
		if err := s.Save(); err != nil {
			t.Fatal(err)
		}
		if err := s.Retier(asOf); err != nil {
			t.Fatal(err)
		}
		s.S.ProvenanceCacheVersion = 0
		if err := s.Save(); err != nil {
			t.Fatal(err)
		}
		s.Unlock()
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if stripIndex {
			stripColdEntriesIndexForTest(t, dir)
		}
		return dir, containerIDs
	}

	for _, tc := range []struct {
		name         string
		stripIndex   bool
		wantMaxScans int64
	}{
		{name: "with_entries_index", stripIndex: false, wantMaxScans: 0},
		{name: "legacy_without_entries_index", stripIndex: true, wantMaxScans: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, containerIDs := buildTieredFixture(t, tc.stripIndex)

			reopened, err := Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = reopened.Close() }()

			if !reopened.S.HasColdStore() {
				t.Fatal("expected cold store attached after Retier")
			}
			if tc.stripIndex && reopened.S.HasColdEntriesIndex() {
				t.Fatal("expected stripped fixture to report HasColdEntriesIndex()==false")
			}
			if !tc.stripIndex && !reopened.S.HasColdEntriesIndex() {
				t.Fatal("expected indexed fixture to report HasColdEntriesIndex()==true")
			}

			// Verify cold members were actually tiered off hot heap.
			for _, coldID := range []string{"synth-prov-cold-a", "synth-prov-cold-mid", "synth-prov-cold-grand", "synth-prov-cold-ctr-live"} {
				if reopened.S.Entries[coldID] != nil {
					t.Fatalf("expected %s to be tiered to cold, still hot", coldID)
				}
			}

			// Compute direct uncached reference MemberSummary for every container on an independent handle.
			refHandle, err := Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = refHandle.Close() }()
			hotMap := make(map[string]bool, len(refHandle.S.Entries))
			for id := range refHandle.S.Entries {
				hotMap[id] = true
			}
			bareLookup := func(id string) *entry.Entry {
				if e := refHandle.S.Entries[id]; e != nil {
					return e
				}
				return refHandle.S.ColdEntryByID(id)
			}
			getMerges := func() []entry.PersonMerge {
				return mergePersonGroups(refHandle.S.PersonMerges, graphPersonMerges(refHandle.S))
			}
			wantSummaries := make(map[string]*entry.MemberSummary, len(containerIDs))
			for _, cid := range containerIDs {
				ms := buildEntryMemberSummaryWith(refHandle.S, hotMap, refHandle.S.Entries[cid], getMerges, bareLookup)
				if ms != nil && !ms.IsEmpty() {
					internMemberSummary(ms)
					wantSummaries[cid] = ms
				}
			}

			var coldScans atomic.Int64
			var lookupMu sync.Mutex
			lookupHits := make(map[string]int)
			reopened.S.ColdScanHook = func() { coldScans.Add(1) }
			reopened.S.ColdLookupHook = func(id string) {
				lookupMu.Lock()
				lookupHits[id]++
				lookupMu.Unlock()
			}

			reopened.Lock()
			reopened.S.ProvenanceCacheVersion = 0
			rep := reopened.EnsureProvenanceCacheLocked()
			reopened.Unlock()

			if rep.Skipped {
				t.Fatalf("EnsureProvenanceCacheLocked unexpectedly skipped: %+v", rep)
			}
			if rep.SummariesRebuilt != len(containerIDs) {
				t.Fatalf("SummariesRebuilt = %d, want %d", rep.SummariesRebuilt, len(containerIDs))
			}
			if gotScans := coldScans.Load(); gotScans > tc.wantMaxScans {
				t.Fatalf("%s: ColdScanHook = %d, want <= %d", tc.name, gotScans, tc.wantMaxScans)
			}
			if tc.stripIndex && coldScans.Load() != 1 {
				t.Fatalf("%s: expected exactly 1 cold offset-index scan, got %d", tc.name, coldScans.Load())
			}
			// Every unique cold ID (including depth-2 grandchild & counters) must be read at most once.
			if len(lookupHits) == 0 {
				t.Fatalf("%s: expected cold lookups during Pass 2, got 0", tc.name)
			}
			for id, cnt := range lookupHits {
				if cnt > 1 {
					t.Fatalf("%s: cold entry %q looked up %d times during Pass 2, want <= 1", tc.name, id, cnt)
				}
			}

			// Rebuilt MemberSummary must match the direct uncached ColdEntryByID reference 100%.
			for _, cid := range containerIDs {
				gotMS := reopened.S.Entries[cid].MemberSummary
				wantMS := wantSummaries[cid]
				if !reflect.DeepEqual(gotMS, wantMS) {
					t.Fatalf("%s: container %s MemberSummary mismatch:\ngot:  %+v\nwant: %+v", tc.name, cid, gotMS, wantMS)
				}
			}

			// Zero cold segment file descriptors may remain open after EnsureProvenanceCacheLocked returns.
			coldDir := filepath.Join(dir, ColdDirName)
			if openFDs, supported := countOSOpenFDsUnderDir(coldDir); supported && openFDs != 0 {
				t.Fatalf("%s: %d open cold-tier FDs remain after EnsureProvenanceCacheLocked, want 0", tc.name, openFDs)
			}
		})
	}
}
