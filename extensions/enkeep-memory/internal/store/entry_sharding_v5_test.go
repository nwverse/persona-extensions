package store

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

func seedV5ShardingSyntheticState(st *Store) {
	st.S.Installed = "2026-01-15T00:00:00Z"
	st.S.ActiveDays = []string{"2026-12-01", "2026-12-05", "2026-12-10"}
	st.S.Exits = &entry.Exits{
		Projects: entry.SealKBProjects([]entry.KBProject{
			{ID: "proj-orchard", Name: "Orchard", Aliases: []string{"orch", "orchard-app"}, Dirs: []string{"/workspace/orchard"}},
			{ID: "proj-harbor", Name: "Harbor", Aliases: []string{"harbor-cli"}, Dirs: []string{"/workspace/harbor"}},
		}),
	}
	st.S.Entries = map[string]*entry.Entry{
		"ent-alpha": {
			ID:                 "ent-alpha",
			Facet:              entry.Workflow,
			Grain:              entry.Class,
			Status:             entry.Stable,
			Text:               "Prefer small reviewable patches in Orchard",
			First:              "2026-12-01",
			Last:               "2026-12-10",
			Updated:            "2026-12-10T09:00:00Z",
			Count:              4,
			Sessions:           2,
			ActiveDays:         []string{"2026-12-01", "2026-12-05", "2026-12-10"},
			Kinds:              []string{entry.SrcChat, entry.SrcAgent},
			ObservedUserWeeks:  []string{"2026-W49"},
			ObservedSceneTypes: []string{"assistant_chat", "agent_workflow"},
			Impact:             entry.Impact{Moment: "before_patch", Action: "Split large diffs into focused commits", Object: "Orchard"},
			Pitfall:            "Bundling unrelated refactors hides regressions",
			Fix:                "Keep mechanical renames in their own commit",
			Qual:               "mostly during release weeks",
			Origin:             entry.Seed,
			Seed: &entry.SeedInfo{
				Source:    "import-archive",
				ID:        "seed-001",
				Kind:      "rule",
				Category:  "workflow",
				Confirmed: "2026-12-01",
				Hard:      true,
				Text:      "Original verbose seed text preserved for write paths",
			},
			Leverage: &entry.Leverage{
				Principle: "Focused changes lower review latency",
				Reach:     "cross_project",
				Horizon:   "long",
				Dimension: "work_method",
				Hint:      "Synthetic leverage hint kept on disk",
			},
			Export: &entry.ExportText{
				Text:  "Keep Orchard patches small and focused.",
				Basis: "basis-alpha-v1",
				At:    "2026-12-10T08:30:00Z",
			},
			Members: []string{"ent-cold-member-1"},
			MemberSummary: &entry.MemberSummary{
				Resolved:          1,
				ColdClaimsVersion: entry.ColdClaimsSummaryVersion,
				ColdClaims: []entry.ColdClaimMember{
					{
						ID:    "ent-cold-member-1",
						RefID: "ent-cold-member-1",
					},
				},
				DeadMembers:     []string{"ent-dead-001"},
				GrandLineageIDs: []string{"ent-grand-001"},
				Overview: &entry.MemberOverviewSummary{
					Projects:         []entry.MemberDayTag{{Name: "Orchard", MinDay: "2026-12-01"}},
					People:           []entry.MemberDayTag{{Name: "person:alex", MinDay: "2026-12-02"}},
					CorrDays:         []string{"2026-12-05"},
					CueDays:          []string{"2026-12-05"},
					CorrRefs:         []string{"chat/room-1@2026-12-05"},
					HasUserConfirmed: true,
				},
				People: &entry.MemberPeopleSummary{
					Lines:            2,
					Reported:         1,
					ReportedBy:       []string{"Alex"},
					FallbackSpeakers: []string{"Alex"},
				},
				Ledger: &entry.MemberLedgerSummary{
					Hydrate: &entry.MemberLedgerHydrate{
						Days:       []string{"2026-12-01"},
						Weeks:      []string{"2026-W49"},
						Scenes:     []string{"chat"},
						Workspaces: []string{"/workspace/orchard"},
					},
				},
				PortraitQuotes: []entry.MemberPortraitQuote{
					{Quote: "Keep commits small.", Ref: "chat/room-1", Day: "2026-12-01", Source: "S1", Tier: 1, Depth: 1},
				},
			},
			Evidence: []entry.Evidence{
				{Source: "S1", Ref: "chat/room-1", Day: "2026-12-01", N: 1, Role: "user", Who: entry.WhoSelf, Quote: "Keep Orchard commits small and easy to review."},
				{Source: "S2", Ref: "agents/host-a/sess-1", Day: "2026-12-10", N: 2, Role: "user", Who: entry.WhoSelf, Quote: "Split the refactor from the bug fix."},
			},
		},
		"ent-beta": {
			ID:                 "ent-beta",
			Facet:              entry.Tools,
			Grain:              entry.Action,
			Status:             entry.Stable,
			Text:               "Run static analysis before opening a pull request",
			First:              "2026-12-02",
			Last:               "2026-12-09",
			Updated:            "2026-12-09T11:00:00Z",
			Count:              3,
			ActiveDays:         []string{"2026-12-02", "2026-12-09"},
			ObservedUserWeeks:  []string{"2026-W49"},
			ObservedSceneTypes: []string{"agent_workflow"},
			Impact:             entry.Impact{Moment: "before_pr", Action: "Run vet and race tests first", Object: "Harbor"},
			Pitfall:            "Skipping race detector misses goroutine leaks",
			Fix:                "Execute -race pass before review",
			Evidence: []entry.Evidence{
				{Source: "S2", Ref: "agents/host-a/sess-2", Day: "2026-12-02", N: 1, Role: "user", Who: entry.WhoSelf, Quote: "Always run the race detector before review."},
			},
		},
		"ent-gamma": {
			ID:      "ent-gamma",
			Facet:   entry.Persona,
			Grain:   entry.Action,
			Status:  entry.Candidate,
			Text:    "Prefer concise status updates",
			First:   "2026-12-03",
			Last:    "2026-12-03",
			Updated: "2026-12-03T10:00:00Z",
			Count:   1,
			Evidence: []entry.Evidence{
				{Source: "S1", Ref: "chat/room-2", Day: "2026-12-03", N: 1, Role: "user", Who: entry.WhoSelf, Quote: "Keep status updates short."},
			},
		},
	}
	st.S.Corrections = []entry.Correction{
		{ID: "corr-001", Entry: "ent-alpha", Quote: "keep commits focused", Day: "2026-12-05", At: "2026-12-05T10:00:00Z", Source: "S1", Ref: "chat/room-1"},
	}
	st.S.Rejections = []Rejection{
		{Key: "rej-001", Class: Fact, Code: "duplicate", Day: "2026-12-10", Claim: "Synthetic rejected line"},
	}
	st.S.Runs = []*Run{
		{ID: "daily-2026-12-10", Kind: "daily", Period: "2026-12-10", Started: "2026-12-10T01:00:00Z", Finished: "2026-12-10T01:02:00Z", Report: "# Daily\nSynthetic report body\n"},
	}
	st.S.Digests["chat/room-1@2026-12-10"] = &Digest{
		Key: "chat/room-1@2026-12-10", Chat: "chat/room-1", Day: "2026-12-10",
		Points: []Point{{Text: "Synthetic digest point"}},
	}
	st.S.Proposals = []*Proposal{
		{ID: "prop-001", Kind: "graph_merge", Target: "projects/orchard.md", Status: "pending", Title: "Synthetic proposal", Created: "2026-12-10"},
	}
	st.S.Usage = []*Usage{{Day: "2026-12-10", Step: "daily", In: 100, Out: 50, Calls: 1}}
	st.S.Funnel["2026-12-10"] = Funnel{Admitted: 2, Chats: map[string]int{"digest": 2}, Tokens: map[string]int{"daily": 150}}
	st.S.Samples["2026-W50"] = []string{"I-0001"}
	st.S.Readings = []entry.Reading{{Code: "R1", Period: "2026-W50", Value: 0.9, Note: "Synthetic reading"}}
	st.S.SpeakerChecks = []entry.SpeakerCheck{{Source: "chat", Ref: "chat/room-1", Day: "2026-12-10", N: 1, Name: "Alex", Quote: "Synthetic speaker check"}}
	st.S.Contacts = map[string]*entry.Contact{
		"person:alex": {Person: "person:alex", Name: "Alex", Last: "2026-12-10"},
	}
}

func mustSplitFP(t *testing.T, st *State, now time.Time) *SplitFingerprint {
	t.Helper()
	fp, err := ComputeSplitFingerprint(st, now, nil)
	if err != nil {
		t.Fatalf("ComputeSplitFingerprint: %v", err)
	}
	return fp
}

func TestV5EntrySharding_IncrementalAppendCompactAndTornTail(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Now = func() time.Time { return now }
	st.Lock()
	seedV5ShardingSyntheticState(st)
	if err := st.Save(); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	baseline := mustSplitFP(t, st.S, now)
	rep, err := st.MigrateToSplit(SplitMigrateOptions{})
	st.Unlock()
	if err != nil {
		t.Fatalf("MigrateToSplit: %v", err)
	}
	if !rep.Migrated || rep.Fingerprint == nil || baseline.Diff(rep.Fingerprint) != "" {
		t.Fatalf("migration mismatch: rep=%+v diff=%s", rep, baseline.Diff(rep.Fingerprint))
	}

	// Verify v5 state.json omits inline entries and records min_reader_version=5.
	top := splitTopLevel(t, dir)
	if got := string(top["min_reader_version"]); got != "5" {
		t.Fatalf("state.json min_reader_version = %s, want 5", got)
	}
	if _, hasEntries := top["entries"]; hasEntries {
		t.Fatalf("v5 state.json unexpectedly contains inline entries")
	}

	man, err := ReadSplitManifest(dir)
	if err != nil || man == nil {
		t.Fatalf("ReadSplitManifest: %v", err)
	}
	if man.MinReaderVersion != SplitReaderVersion || man.HotEntries.Gen != 1 || man.MemberSummaries.Gen != 1 {
		t.Fatalf("unexpected v5 manifest refs: %+v", man)
	}
	hotPath1 := hotEntriesGenPath(dir, 1)
	msPath1 := memberSummaryGenPath(dir, 1)
	for _, p := range []string{hotPath1, hotEntriesIdxPath(dir, 1), msPath1, memberSummaryIdxPath(dir, 1)} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected v5 artifact %s: %v", p, err)
		}
	}

	// Verify EKIX direct point lookup on both sidecars.
	if got, ok, err := st.S.hotSidecar.lookup("ent-alpha"); err != nil || !ok || got == nil || got.Impact.Action != "Split large diffs into focused commits" {
		t.Fatalf("hotSidecar.lookup(ent-alpha) failed: got=%+v ok=%v err=%v", got, ok, err)
	}
	if got, ok, err := st.S.hotSidecar.lookup("ent-missing"); err != nil || ok || got != nil {
		t.Fatalf("hotSidecar.lookup(ent-missing) = (%+v, %v, %v), want nil/false/nil", got, ok, err)
	}
	if got, ok, err := st.S.msSidecar.lookup("ent-alpha"); err != nil || !ok || got == nil || got.Overview == nil || len(got.ColdClaims) != 1 {
		t.Fatalf("msSidecar.lookup(ent-alpha) failed: got=%+v ok=%v err=%v", got, ok, err)
	}

	// Incremental Save: modify 1 entry, add 1 entry, delete 1 entry -> append-only on gen 1.
	sizeBefore := man.HotEntries.Bytes
	st.Lock()
	mut := st.MutateEntry("ent-beta")
	mut.Text = "Run static analysis and race tests before review"
	st.PutNewEntry(&entry.Entry{
		ID:      "ent-delta",
		Facet:   entry.Tools,
		Grain:   entry.Action,
		Status:  entry.Stable,
		Text:    "Verify formatting before push",
		First:   "2026-12-10",
		Last:    "2026-12-10",
		Updated: "2026-12-10T12:05:00Z",
		Count:   1,
	})
	delete(st.S.Entries, "ent-gamma")
	if err := st.Save(); err != nil {
		st.Unlock()
		t.Fatalf("incremental Save: %v", err)
	}
	st.Unlock()

	man2, err := ReadSplitManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if man2.HotEntries.Gen != 1 || man2.HotEntries.Bytes <= sizeBefore {
		t.Fatalf("expected append-only gen 1 growth: before=%d after=%+v", sizeBefore, man2.HotEntries)
	}
	if got, ok, err := st.S.hotSidecar.lookup("ent-gamma"); err != nil || ok || got != nil {
		t.Fatalf("deleted entry still returned by hotSidecar.lookup: got=%+v ok=%v err=%v", got, ok, err)
	}
	if got, ok, err := st.S.hotSidecar.lookup("ent-delta"); err != nil || !ok || got == nil || got.Text != "Verify formatting before push" {
		t.Fatalf("added entry not found via hotSidecar.lookup: got=%+v ok=%v err=%v", got, ok, err)
	}

	// Force compaction across multiple saves until gen advances to 2 and stale gen 1 is removed.
	prevMinGarbage := entryCompactMinGarbage
	entryCompactMinGarbage = 4
	defer func() { entryCompactMinGarbage = prevMinGarbage }()
	for i := 0; i < 8; i++ {
		st.Lock()
		m := st.MutateEntry("ent-beta")
		m.Text = "Run static analysis iteration " + string(rune('a'+i))
		m.Pitfall = strings.Repeat("pitfall-padding-", 16)
		if err := st.Save(); err != nil {
			st.Unlock()
			t.Fatalf("compaction loop save %d: %v", i, err)
		}
		st.Unlock()
	}
	manComp, err := ReadSplitManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if manComp.HotEntries.Gen < 2 {
		t.Fatalf("expected hot-entries compaction to advance generation >=2, got gen=%d", manComp.HotEntries.Gen)
	}
	if _, err := os.Stat(hotPath1); !os.IsNotExist(err) {
		t.Fatalf("stale hot-entries gen-1 was not removed after compaction")
	}
	if _, err := os.Stat(hotEntriesIdxPath(dir, 1)); !os.IsNotExist(err) {
		t.Fatalf("stale hot-entries gen-1 .idx was not removed after compaction")
	}
	fpExpected := mustSplitFP(t, st.S, now)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	// Append torn trailing bytes to both hot-entries and member-summary JSONL beyond committedBytes.
	for _, p := range []string{
		hotEntriesGenPath(dir, manComp.HotEntries.Gen),
		memberSummaryGenPath(dir, manComp.MemberSummaries.Gen),
	} {
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(`{"id":"torn-partial","entry":{"id":"broken`); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}

	// Reopening (both full non-lazy and lazy serve mode) must ignore the torn tail beyond committedBytes.
	fullRe, err := Open(dir)
	if err != nil {
		t.Fatalf("Open full with torn tail: %v", err)
	}
	if d := fpExpected.Diff(mustSplitFP(t, fullRe.S, now)); d != "" {
		_ = fullRe.Close()
		t.Fatalf("full fingerprint after torn-tail recovery differs: %s", d)
	}
	_ = fullRe.Close()

	re, err := OpenWithOptions(dir, OpenOptions{
		LazyEvidence:      true,
		LazyLedgers:       true,
		LazyMemberSummary: true,
		SlimServeEntries:  true,
	})
	if err != nil {
		t.Fatalf("OpenWithOptions with torn tail: %v", err)
	}
	defer re.Close()
	if got := len(re.S.Entries); got != fpExpected.Entries {
		t.Fatalf("lazy entries after torn-tail recovery = %d, want %d", got, fpExpected.Entries)
	}
	// A subsequent Save heals the torn tail via compaction.
	re.Lock()
	m := re.MutateEntry("ent-delta")
	m.Count++
	if err := re.Save(); err != nil {
		re.Unlock()
		t.Fatalf("Save after torn-tail recovery: %v", err)
	}
	re.Unlock()
	if _, err := verifySplitStateStreaming(dir, filepath.Join(dir, "state.json"), now); err != nil {
		t.Fatalf("verifySplitStateStreaming after torn-tail heal: %v", err)
	}
}

func TestV5EntrySharding_VersionMismatchAndFutureRejection(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	makeV5Dir := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		st, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		st.Now = func() time.Time { return now }
		st.Lock()
		seedV5ShardingSyntheticState(st)
		if err := st.Save(); err != nil {
			st.Unlock()
			t.Fatal(err)
		}
		if _, err := st.MigrateToSplit(SplitMigrateOptions{}); err != nil {
			st.Unlock()
			t.Fatal(err)
		}
		st.Unlock()
		_ = st.Close()
		return dir
	}

	pairs := []struct {
		name    string
		coreVer int
		manVer  int
		baseVer int // 3, 4, or 5
	}{
		{"core3_man4", 3, 4, 3},
		{"core3_man5", 3, 5, 3},
		{"core4_man3", 4, 3, 4},
		{"core4_man5", 4, 5, 4},
		{"core5_man3", 5, 3, 5},
		{"core5_man4", 5, 4, 5},
		{"future_v6", SplitReaderVersion + 1, SplitReaderVersion + 1, 5},
	}

	for _, tc := range pairs {
		t.Run(tc.name, func(t *testing.T) {
			dir := makeV5Dir(t)
			if tc.baseVer != 5 {
				if _, err := RehydrateSplitWithOptions(dir, SplitRehydrateOptions{TargetVersion: tc.baseVer}); err != nil {
					t.Fatalf("rehydrate base v%d: %v", tc.baseVer, err)
				}
			}
			// Patch state.json min_reader_version.
			rawCore, err := os.ReadFile(filepath.Join(dir, "state.json"))
			if err != nil {
				t.Fatal(err)
			}
			var coreObj map[string]any
			if err := json.Unmarshal(rawCore, &coreObj); err != nil {
				t.Fatal(err)
			}
			coreObj["min_reader_version"] = float64(tc.coreVer)
			patchedCore, _ := json.Marshal(coreObj)
			if err := writeAtomic(filepath.Join(dir, "state.json"), patchedCore); err != nil {
				t.Fatal(err)
			}
			// Patch split-manifest.json min_reader_version.
			rawMan, err := os.ReadFile(filepath.Join(dir, SplitManifestName))
			if err != nil {
				t.Fatal(err)
			}
			var manObj map[string]any
			if err := json.Unmarshal(rawMan, &manObj); err != nil {
				t.Fatal(err)
			}
			manObj["min_reader_version"] = float64(tc.manVer)
			patchedMan, _ := json.Marshal(manObj)
			if err := writeAtomic(filepath.Join(dir, SplitManifestName), patchedMan); err != nil {
				t.Fatal(err)
			}

			if _, err := OpenWithOptions(dir, OpenOptions{LazyEvidence: true, LazyLedgers: true}); err == nil {
				t.Fatalf("OpenWithOptions unexpectedly succeeded for %s", tc.name)
			}
			if _, err := verifySplitStateStreaming(dir, filepath.Join(dir, "state.json"), now); err == nil {
				t.Fatalf("verifySplitStateStreaming unexpectedly succeeded for %s", tc.name)
			}
		})
	}

	// A v5 core that illegally embeds inline "entries" must be rejected.
	t.Run("v5_inline_entries_rejected", func(t *testing.T) {
		dir := makeV5Dir(t)
		rawCore, err := os.ReadFile(filepath.Join(dir, "state.json"))
		if err != nil {
			t.Fatal(err)
		}
		var coreObj map[string]any
		if err := json.Unmarshal(rawCore, &coreObj); err != nil {
			t.Fatal(err)
		}
		coreObj["entries"] = map[string]any{"ent-rogue": map[string]any{"id": "ent-rogue", "text": "rogue"}}
		patchedCore, _ := json.Marshal(coreObj)
		if err := writeAtomic(filepath.Join(dir, "state.json"), patchedCore); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenWithOptions(dir, OpenOptions{}); err == nil {
			t.Fatalf("OpenWithOptions unexpectedly accepted v5 core with inline entries")
		}
		if _, err := verifySplitStateStreaming(dir, filepath.Join(dir, "state.json"), now); err == nil {
			t.Fatalf("verifySplitStateStreaming unexpectedly accepted v5 core with inline entries")
		}
	})
}

func TestV5EntrySharding_UpgradeFromV3V4AndAbortCleanup(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	for _, startVer := range []int{SplitV3ReaderVersion, SplitV4ReaderVersion} {
		t.Run("upgrade_from_v"+string(rune('0'+startVer)), func(t *testing.T) {
			dir := t.TempDir()
			st, err := Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			st.Now = func() time.Time { return now }
			st.Lock()
			seedV5ShardingSyntheticState(st)
			if err := st.Save(); err != nil {
				st.Unlock()
				t.Fatal(err)
			}
			baseline := mustSplitFP(t, st.S, now)
			if _, err := st.MigrateToSplit(SplitMigrateOptions{}); err != nil {
				st.Unlock()
				t.Fatal(err)
			}
			st.Unlock()
			_ = st.Close()

			// Downgrade to startVer (v3 or v4).
			if _, err := RehydrateSplitWithOptions(dir, SplitRehydrateOptions{TargetVersion: startVer}); err != nil {
				t.Fatalf("rehydrate to v%d: %v", startVer, err)
			}

			// Open in serve mode and verify SplitNeedsUpgrade is true.
			re, err := OpenWithOptions(dir, OpenOptions{
				LazyEvidence:      true,
				LazyLedgers:       true,
				LazyMemberSummary: true,
				SlimServeEntries:  true,
			})
			if err != nil {
				t.Fatalf("OpenWithOptions v%d: %v", startVer, err)
			}
			re.Now = func() time.Time { return now }
			if got := re.SplitReaderVersionOnDisk(); got != startVer {
				t.Fatalf("SplitReaderVersionOnDisk = %d, want %d", got, startVer)
			}
			if !re.SplitNeedsUpgrade() {
				t.Fatalf("SplitNeedsUpgrade = false for v%d, want true", startVer)
			}

			// Simulate cancellation mid-upgrade via BeforeSwapHook.
			cancelErr := errors.New("synthetic cancel before swap")
			re.Lock()
			_, err = re.MigrateToSplit(SplitMigrateOptions{
				BeforeSwapHook: func() error { return cancelErr },
			})
			re.Unlock()
			if !errors.Is(err, cancelErr) {
				t.Fatalf("expected cancelErr, got %v", err)
			}
			// Pending artifacts must be cleaned up and live v3/v4 must remain intact.
			for _, p := range []string{
				filepath.Join(dir, splitPendingStateName),
				filepath.Join(dir, splitPendingManifestName),
				filepath.Join(dir, EntriesDirName),
			} {
				if _, err := os.Stat(p); !os.IsNotExist(err) {
					t.Fatalf("uncommitted upgrade artifact %s was not cleaned up", p)
				}
			}
			if got := re.SplitReaderVersionOnDisk(); got != startVer {
				t.Fatalf("aborted upgrade altered version to %d, want %d", got, startVer)
			}
			if _, err := verifySplitStateStreaming(dir, filepath.Join(dir, "state.json"), now); err != nil {
				t.Fatalf("live v%d corrupted after aborted upgrade: %v", startVer, err)
			}

			// Pre-cancelled context must also abort cleanly before writing.
			cctx, cancel := context.WithCancel(context.Background())
			cancel()
			re.Lock()
			_, err = re.MigrateToSplit(SplitMigrateOptions{Context: cctx})
			re.Unlock()
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("expected context.Canceled, got %v", err)
			}

			// Now complete the upgrade v3/v4 -> v5 cleanly.
			re.Lock()
			rep, err := re.MigrateToSplit(SplitMigrateOptions{})
			re.Unlock()
			if err != nil {
				t.Fatalf("upgrade v%d -> v5 failed: %v", startVer, err)
			}
			if !rep.Migrated || baseline.Diff(rep.Fingerprint) != "" {
				t.Fatalf("upgrade v%d -> v5 fingerprint diff: %s", startVer, baseline.Diff(rep.Fingerprint))
			}
			if got := re.SplitReaderVersionOnDisk(); got != SplitReaderVersion {
				t.Fatalf("SplitReaderVersionOnDisk after upgrade = %d, want %d", got, SplitReaderVersion)
			}
			if re.SplitNeedsUpgrade() {
				t.Fatalf("SplitNeedsUpgrade still true after v5 upgrade")
			}
			// After v5 upgrade in serve mode, lazy MemberSummary and cold-field dehydration must be active.
			re.Lock()
			alpha := re.S.Entries["ent-alpha"]
			re.Unlock()
			if alpha == nil || alpha.MemberSummary != nil || alpha.ActiveDays != nil || alpha.Impact.Action != "" {
				t.Fatalf("expected serve-mode dehydration after v%d->v5 upgrade: ms=%v days=%v action=%q",
					startVer, alpha.MemberSummary != nil, alpha.ActiveDays, alpha.Impact.Action)
			}
			_ = re.Close()
		})
	}
}

func TestV5EntrySharding_RehydrateRoundTripTargets234(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Now = func() time.Time { return now }
	st.Lock()
	seedV5ShardingSyntheticState(st)
	if err := st.Save(); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	baseline := mustSplitFP(t, st.S, now)
	if _, err := st.MigrateToSplit(SplitMigrateOptions{}); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	st.Unlock()
	_ = st.Close()

	// Invalid target versions must fail without modifying disk.
	for _, bad := range []int{1, 5, 99} {
		if _, err := RehydrateSplitWithOptions(dir, SplitRehydrateOptions{TargetVersion: bad}); err == nil {
			t.Fatalf("expected error for invalid target version %d", bad)
		}
	}

	// Dry-run for targets 2, 3, 4 must not alter layout.
	for _, target := range []int{CurrentReaderVersion, SplitV3ReaderVersion, SplitV4ReaderVersion} {
		rep, err := RehydrateSplitWithOptions(dir, SplitRehydrateOptions{DryRun: true, TargetVersion: target})
		if err != nil || !rep.DryRun || !rep.Split || rep.Rehydrated {
			t.Fatalf("dry-run target=%d unexpected: rep=%+v err=%v", target, rep, err)
		}
	}
	if man, err := ReadSplitManifest(dir); err != nil || man == nil || man.MinReaderVersion != SplitReaderVersion {
		t.Fatalf("dry-run altered manifest: %+v err=%v", man, err)
	}

	// Round-trip v5 -> v4 -> v5.
	rep4, err := RehydrateSplitWithOptions(dir, SplitRehydrateOptions{TargetVersion: SplitV4ReaderVersion})
	if err != nil || !rep4.Rehydrated || rep4.MinReaderVersion != SplitV4ReaderVersion || baseline.Diff(rep4.After) != "" {
		t.Fatalf("rehydrate to v4 failed: rep=%+v err=%v diff=%s", rep4, err, baseline.Diff(rep4.After))
	}
	if _, err := os.Stat(filepath.Join(dir, EntriesDirName)); !os.IsNotExist(err) {
		t.Fatalf("entries/ directory still exists after v4 rehydrate")
	}
	if _, err := verifySplitStateStreaming(dir, filepath.Join(dir, "state.json"), now); err != nil {
		t.Fatalf("verify v4 rehydrate: %v", err)
	}
	re4, err := Open(dir)
	if err != nil {
		t.Fatalf("Open v4: %v", err)
	}
	re4.Now = func() time.Time { return now }
	if d := baseline.Diff(mustSplitFP(t, re4.S, now)); d != "" {
		t.Fatalf("v4 fingerprint diff: %s", d)
	}
	re4.Lock()
	if _, err := re4.MigrateToSplit(SplitMigrateOptions{}); err != nil {
		re4.Unlock()
		t.Fatalf("re-upgrade v4->v5: %v", err)
	}
	re4.Unlock()
	_ = re4.Close()

	// Round-trip v5 -> v3 -> v5.
	rep3, err := RehydrateSplitWithOptions(dir, SplitRehydrateOptions{TargetVersion: SplitV3ReaderVersion})
	if err != nil || !rep3.Rehydrated || rep3.MinReaderVersion != SplitV3ReaderVersion || baseline.Diff(rep3.After) != "" {
		t.Fatalf("rehydrate to v3 failed: rep=%+v err=%v diff=%s", rep3, err, baseline.Diff(rep3.After))
	}
	for _, rel := range []string{LedgerRejectionsFile, LedgerProposalsFile, LedgerDigestsFile, LedgerTelemetryFile} {
		if _, err := os.Stat(splitPath(dir, rel)); !os.IsNotExist(err) {
			t.Fatalf("v4 ledger %s still present after v3 rehydrate", rel)
		}
	}
	if _, err := verifySplitStateStreaming(dir, filepath.Join(dir, "state.json"), now); err != nil {
		t.Fatalf("verify v3 rehydrate: %v", err)
	}
	re3, err := Open(dir)
	if err != nil {
		t.Fatalf("Open v3: %v", err)
	}
	re3.Now = func() time.Time { return now }
	if d := baseline.Diff(mustSplitFP(t, re3.S, now)); d != "" {
		t.Fatalf("v3 fingerprint diff: %s", d)
	}
	re3.Lock()
	if _, err := re3.MigrateToSplit(SplitMigrateOptions{}); err != nil {
		re3.Unlock()
		t.Fatalf("re-upgrade v3->v5: %v", err)
	}
	re3.Unlock()
	_ = re3.Close()

	// Round-trip v5 -> v2 (single state.json) and verify deep field fidelity on every entry.
	rep2, err := RehydrateSplitWithOptions(dir, SplitRehydrateOptions{TargetVersion: CurrentReaderVersion})
	if err != nil || !rep2.Rehydrated || baseline.Diff(rep2.After) != "" {
		t.Fatalf("rehydrate to v2 failed: rep=%+v err=%v diff=%s", rep2, err, baseline.Diff(rep2.After))
	}
	for _, p := range []string{SplitManifestName, LedgerDirName, EvidenceDirName, EntriesDirName} {
		if _, err := os.Stat(filepath.Join(dir, p)); !os.IsNotExist(err) {
			t.Fatalf("split artifact %s still present after v2 rehydrate", p)
		}
	}
	re2, err := Open(dir)
	if err != nil {
		t.Fatalf("Open v2: %v", err)
	}
	defer re2.Close()
	if re2.SplitActive() {
		t.Fatalf("rehydrated v2 store still reports SplitActive")
	}
	if d := baseline.Diff(mustSplitFP(t, re2.S, now)); d != "" {
		t.Fatalf("v2 fingerprint diff: %s", d)
	}
	a := re2.S.Entries["ent-alpha"]
	if a == nil || a.MemberSummary == nil || a.MemberSummary.Overview == nil || len(a.MemberSummary.ColdClaims) != 1 ||
		len(a.ActiveDays) != 3 || len(a.ObservedUserWeeks) != 1 || len(a.ObservedSceneTypes) != 2 ||
		a.Impact.Action != "Split large diffs into focused commits" ||
		a.Pitfall != "Bundling unrelated refactors hides regressions" ||
		a.Fix != "Keep mechanical renames in their own commit" ||
		a.Qual != "mostly during release weeks" ||
		a.Seed == nil || a.Seed.Text != "Original verbose seed text preserved for write paths" ||
		a.Leverage == nil || a.Leverage.Hint != "Synthetic leverage hint kept on disk" ||
		a.Export == nil || a.Export.Basis != "basis-alpha-v1" || a.Export.At != "2026-12-10T08:30:00Z" ||
		len(a.Evidence) != 2 {
		t.Fatalf("v2 rehydrated ent-alpha lost fields: %+v", a)
	}
}

func TestV5ServeLazy_MemberSummaryAndColdFieldsZeroOverwrite(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Now = func() time.Time { return now }
	st.Lock()
	seedV5ShardingSyntheticState(st)
	if err := st.Save(); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	if _, err := st.MigrateToSplit(SplitMigrateOptions{}); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	st.Unlock()
	_ = st.Close()

	// Open in serve mode with LazyMemberSummary and SlimServeEntries enabled.
	serve, err := OpenWithOptions(dir, OpenOptions{
		LazyEvidence:      true,
		LazyLedgers:       true,
		LazyMemberSummary: true,
		SlimServeEntries:  true,
	})
	if err != nil {
		t.Fatalf("OpenWithOptions serve: %v", err)
	}
	serve.Now = func() time.Time { return now }

	alpha := serve.S.Entries["ent-alpha"]
	if alpha == nil {
		t.Fatal("ent-alpha missing")
	}
	// Verify lazy MemberSummary and slim cold fields are stripped in resident memory while keeping hot/required fields.
	if alpha.MemberSummary != nil {
		t.Fatalf("expected resident MemberSummary == nil under LazyMemberSummary")
	}
	if alpha.ActiveDays != nil || alpha.ObservedUserWeeks != nil || alpha.ObservedSceneTypes != nil || alpha.Impact.Action != "" ||
		alpha.Pitfall != "" || alpha.Fix != "" || alpha.Qual != "" ||
		alpha.Seed.Text != "" || alpha.Leverage.Hint != "" || alpha.Export.At != "" {
		t.Fatalf("expected serve-slimmed cold fields stripped in serve mode: %+v", alpha)
	}
	if alpha.Export.Basis != "basis-alpha-v1" || alpha.Seed.Source != "import-archive" || !alpha.Seed.Hard ||
		alpha.Leverage.Dimension != "work_method" || alpha.Impact.Moment != "before_patch" {
		t.Fatalf("required hot fields unexpectedly cleared: %+v", alpha)
	}

	// Verify O(1) metadata accessors and EKIX point lookup accessors (without transient cache).
	if ver, n := serve.S.EntryColdClaimsMeta(alpha); ver != entry.ColdClaimsSummaryVersion || n != 1 {
		t.Fatalf("EntryColdClaimsMeta = (%d,%d), want (%d,1)", ver, n, entry.ColdClaimsSummaryVersion)
	}
	if !serve.S.EntryColdClaimsReady(alpha) {
		t.Fatalf("EntryColdClaimsReady = false, want true")
	}
	if got := serve.S.EntryActiveDaysCount(alpha); got != 3 {
		t.Fatalf("EntryActiveDaysCount = %d, want 3", got)
	}
	if days := serve.S.EntryActiveDays(alpha); !slices.Equal(days, []string{"2026-12-01", "2026-12-05", "2026-12-10"}) {
		t.Fatalf("EntryActiveDays = %v", days)
	}
	if weeks, scenes := serve.S.EntryObservedProvenance(alpha); !slices.Equal(weeks, []string{"2026-W49"}) || !slices.Equal(scenes, []string{"assistant_chat", "agent_workflow"}) {
		t.Fatalf("EntryObservedProvenance = (%v, %v)", weeks, scenes)
	}
	if act := serve.S.EntryImpactAction(alpha); act != "Split large diffs into focused commits" {
		t.Fatalf("EntryImpactAction = %q", act)
	}
	if pit, fix := serve.S.EntryPitfallFix(alpha); pit != "Bundling unrelated refactors hides regressions" || fix != "Keep mechanical renames in their own commit" {
		t.Fatalf("EntryPitfallFix = (%q, %q)", pit, fix)
	}
	if ms := serve.S.MemberSummaryOf(alpha); ms == nil || ms.Overview == nil || len(ms.ColdClaims) != 1 || ms.People == nil || ms.People.Lines != 2 {
		t.Fatalf("MemberSummaryOf via EKIX failed: %+v", ms)
	}
	view := serve.S.HydrateEntryView(alpha)
	if view == alpha || view.Seed.Text != "Original verbose seed text preserved for write paths" || view.MemberSummary == nil {
		t.Fatalf("HydrateEntryView failed or mutated live pointer")
	}
	if alpha.MemberSummary != nil || alpha.ActiveDays != nil {
		t.Fatalf("read accessors unexpectedly mutated resident alpha")
	}

	// Verify AcquireServeTransient batch cache populates and releases cleanly.
	release := serve.S.AcquireServeTransient()
	if ms := serve.S.MemberSummaryOf(alpha); ms == nil || ms.Overview == nil {
		release()
		t.Fatalf("MemberSummaryOf under transient cache failed")
	}
	if act := serve.S.EntryImpactAction(alpha); act != "Split large diffs into focused commits" {
		release()
		t.Fatalf("EntryImpactAction under transient cache = %q", act)
	}
	release()
	serve.S.transient.mu.Lock()
	refsAfter := serve.S.transient.refs
	msNil := serve.S.transient.ms == nil
	hotNil := serve.S.transient.entries == nil
	serve.S.transient.mu.Unlock()
	if refsAfter != 0 || !msNil || !hotNil {
		t.Fatalf("transient cache not released after pool build: refs=%d msNil=%v hotNil=%v", refsAfter, msNil, hotNil)
	}

	// Mutate UNRELATED entry ent-beta and trigger compaction WITHOUT hydrating ent-alpha.
	prevMinGarbage := entryCompactMinGarbage
	entryCompactMinGarbage = 4
	defer func() { entryCompactMinGarbage = prevMinGarbage }()
	for i := 0; i < 10; i++ {
		serve.Lock()
		b := serve.MutateEntry("ent-beta")
		b.Text = "Updated beta without touching alpha " + string(rune('0'+i))
		if err := serve.Save(); err != nil {
			serve.Unlock()
			t.Fatalf("Save %d: %v", i, err)
		}
		serve.Unlock()
	}

	// Verify MutateEntry on ent-alpha hydrates completely, preserves cold fields, and re-dehydrates on Save.
	serve.Lock()
	mutA := serve.MutateEntry("ent-alpha")
	if mutA.MemberSummary == nil || len(mutA.ActiveDays) != 3 || mutA.Seed.Text != "Original verbose seed text preserved for write paths" {
		serve.Unlock()
		t.Fatalf("MutateEntry did not hydrate full entry: %+v", mutA)
	}
	mutA.Text = "Prefer focused reviewable patches in Orchard"
	if err := serve.Save(); err != nil {
		serve.Unlock()
		t.Fatalf("Save after MutateEntry(ent-alpha): %v", err)
	}
	afterSaveAlpha := serve.S.Entries["ent-alpha"]
	serve.Unlock()
	if afterSaveAlpha.MemberSummary != nil || afterSaveAlpha.ActiveDays != nil || afterSaveAlpha.Impact.Action != "" {
		t.Fatalf("ent-alpha was not re-dehydrated after Save commit")
	}
	_ = serve.Close()

	// Reopen in full non-lazy mode and confirm zero overwrite on ent-alpha's MemberSummary and cold fields.
	full, err := Open(dir)
	if err != nil {
		t.Fatalf("Open full: %v", err)
	}
	defer full.Close()
	fa := full.S.Entries["ent-alpha"]
	if fa == nil || fa.Text != "Prefer focused reviewable patches in Orchard" ||
		fa.MemberSummary == nil || fa.MemberSummary.Overview == nil || len(fa.MemberSummary.ColdClaims) != 1 ||
		len(fa.ActiveDays) != 3 || len(fa.ObservedUserWeeks) != 1 || len(fa.ObservedSceneTypes) != 2 ||
		fa.Impact.Action != "Split large diffs into focused commits" ||
		fa.Pitfall != "Bundling unrelated refactors hides regressions" ||
		fa.Fix != "Keep mechanical renames in their own commit" ||
		fa.Qual != "mostly during release weeks" ||
		fa.Seed == nil || fa.Seed.Text != "Original verbose seed text preserved for write paths" ||
		fa.Leverage == nil || fa.Leverage.Hint != "Synthetic leverage hint kept on disk" ||
		fa.Export == nil || fa.Export.Basis != "basis-alpha-v1" || fa.Export.At != "2026-12-10T08:30:00Z" ||
		len(fa.Evidence) != 2 {
		t.Fatalf("zero-overwrite check failed on reopened ent-alpha: %+v", fa)
	}
}

func TestV5ServeLazy_SharedImmutableKBProjects(t *testing.T) {
	in := make([]entry.KBProject, 2, 10)
	in[0] = entry.KBProject{ID: "p1", Name: "Orchard", Aliases: make([]string, 1, 8), Dirs: make([]string, 1, 8)}
	in[0].Aliases[0] = "orch"
	in[0].Dirs[0] = "/workspace/orchard"
	in[1] = entry.KBProject{ID: "p2", Name: "Harbor"}

	sealed := entry.SealKBProjects(in)
	if cap(sealed) != len(sealed) || cap(sealed[0].Aliases) != len(sealed[0].Aliases) || cap(sealed[0].Dirs) != len(sealed[0].Dirs) {
		t.Fatalf("SealKBProjects did not clip capacities: outer=%d/%d aliases=%d/%d dirs=%d/%d",
			len(sealed), cap(sealed), len(sealed[0].Aliases), cap(sealed[0].Aliases), len(sealed[0].Dirs), cap(sealed[0].Dirs))
	}
	// Mutating original input must not affect sealed copy.
	in[0].Name = "Mutated"
	in[0].Aliases[0] = "mutated"
	if sealed[0].Name != "Orchard" || sealed[0].Aliases[0] != "orch" {
		t.Fatalf("SealKBProjects aliased caller slice")
	}

	// ReadProjection must share the exact sealed backing array zero-copy.
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	st.Lock()
	seedV5ShardingSyntheticState(st)
	proj := st.ReadProjection(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	st.Unlock()
	if proj.Exits == nil || len(proj.Exits.Projects) != 2 {
		t.Fatalf("ReadProjection missing Projects")
	}
	if unsafe.SliceData(proj.Exits.Projects) != unsafe.SliceData(st.S.Exits.Projects) {
		t.Fatalf("ReadProjection deep-copied sealed KBProjects instead of zero-copy sharing")
	}
}

func TestV5ServeLazy_ConcurrentReadsSavesCompactionRace(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Now = func() time.Time { return now }
	st.Lock()
	seedV5ShardingSyntheticState(st)
	if err := st.Save(); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	if _, err := st.MigrateToSplit(SplitMigrateOptions{}); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	st.Unlock()
	_ = st.Close()

	serve, err := OpenWithOptions(dir, OpenOptions{
		LazyEvidence:      true,
		LazyLedgers:       true,
		LazyMemberSummary: true,
		SlimServeEntries:  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer serve.Close()
	serve.Now = func() time.Time { return now }

	var snapMu sync.RWMutex
	serve.Lock()
	curSnap := serve.ReadProjection(now)
	serve.Unlock()
	getSnap := func() *State {
		snapMu.RLock()
		s := curSnap
		snapMu.RUnlock()
		return s
	}

	prevMinGarbage := entryCompactMinGarbage
	entryCompactMinGarbage = 4
	defer func() { entryCompactMinGarbage = prevMinGarbage }()

	stop := make(chan struct{})
	var wg sync.WaitGroup

	// 4 concurrent readers exercising transient batch cache + EKIX point lookups + accessors.
	for r := 0; r < 4; r++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				s := getSnap()
				var rel func()
				if i%3 == 0 {
					rel = s.AcquireServeTransient()
				}
				if a := s.Entries["ent-alpha"]; a != nil {
					_ = s.MemberSummaryOf(a)
					_, _ = s.EntryColdClaimsMeta(a)
					_ = s.EntryActiveDaysCount(a)
					_ = s.EntryActiveDays(a)
					_, _ = s.EntryObservedProvenance(a)
					_ = s.EntryImpactAction(a)
					_, _ = s.EntryPitfallFix(a)
					_ = s.HydrateEntryView(a)
					_ = s.EntryEvidence(a)
				}
				if rel != nil {
					rel()
				}
			}
		}(r)
	}

	// Writer goroutine performing MutateEntry + Save + SaveReleasingLock + ledger leases + ReadProjection.
	for iter := 0; iter < 15; iter++ {
		serve.Lock()
		if iter%5 == 0 {
			rel, lerr := serve.AcquireAllLedgers()
			if lerr != nil {
				serve.Unlock()
				close(stop)
				wg.Wait()
				t.Fatalf("AcquireAllLedgers iter %d: %v", iter, lerr)
			}
			if herr := serve.HydrateAllEntriesLocked(); herr != nil {
				rel()
				serve.Unlock()
				close(stop)
				wg.Wait()
				t.Fatalf("HydrateAllEntriesLocked iter %d: %v", iter, herr)
			}
			b := serve.MutateEntry("ent-beta")
			b.Text = "Concurrent batch mutation " + string(rune('A'+iter))
			if err := serve.Save(); err != nil {
				rel()
				serve.Unlock()
				close(stop)
				wg.Wait()
				t.Fatalf("Save iter %d: %v", iter, err)
			}
			rel()
		} else {
			b := serve.MutateEntry("ent-beta")
			b.Text = "Concurrent detached mutation " + string(rune('a'+iter))
			b.Pitfall = strings.Repeat("race-pad-", 8)
			if err := serve.SaveReleasingLock(); err != nil {
				serve.Unlock()
				close(stop)
				wg.Wait()
				t.Fatalf("SaveReleasingLock iter %d: %v", iter, err)
			}
		}
		next := serve.ReadProjection(now)
		serve.Unlock()

		snapMu.Lock()
		curSnap = next
		snapMu.Unlock()
	}

	close(stop)
	wg.Wait()

	if _, err := verifySplitStateStreaming(dir, filepath.Join(dir, "state.json"), now); err != nil {
		t.Fatalf("verifySplitStateStreaming after concurrent stress: %v", err)
	}
}
