package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/overview"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/people"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/portrait"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func seedV5CLISyntheticDir(t *testing.T, dir string) {
	t.Helper()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Now = func() time.Time { return now }
	st.Lock()
	st.S.Installed = "2026-01-15T00:00:00Z"
	st.S.ActiveDays = []string{"2026-12-01", "2026-12-05", "2026-12-10"}
	st.S.Exits = &entry.Exits{
		Projects: entry.SealKBProjects([]entry.KBProject{
			{ID: "proj-orchard", Name: "Orchard", Aliases: []string{"orch"}, Dirs: []string{"/workspace/orchard"}},
		}),
	}
	st.S.Entries = map[string]*entry.Entry{
		"ent-work-01": {
			ID:                 "ent-work-01",
			Facet:              entry.Workflow,
			Grain:              entry.Class,
			Status:             entry.Stable,
			Text:               "Keep Orchard commits focused on one concern",
			First:              "2026-12-01",
			Last:               "2026-12-10",
			Updated:            "2026-12-10T09:00:00Z",
			Count:              4,
			Sessions:           2,
			ActiveDays:         []string{"2026-12-01", "2026-12-05", "2026-12-10"},
			Kinds:              []string{entry.SrcChat, entry.SrcAgent},
			ObservedUserWeeks:  []string{"2026-W49"},
			ObservedSceneTypes: []string{"assistant_chat", "agent_workflow"},
			Impact:             entry.Impact{Moment: "before_patch", Action: "Split unrelated edits", Object: "Orchard"},
			Pitfall:            "Mixing refactors with bug fixes",
			Fix:                "Separate mechanical edits",
			Members:            []string{"ent-cold-01"},
			MemberSummary: &entry.MemberSummary{
				Resolved:          1,
				ColdClaimsVersion: entry.ColdClaimsSummaryVersion,
				ColdClaims: []entry.ColdClaimMember{
					{ID: "ent-cold-01", RefID: "ent-cold-01"},
				},
				Overview: &entry.MemberOverviewSummary{
					Projects:         []entry.MemberDayTag{{Name: "Orchard", MinDay: "2026-12-01"}},
					CorrDays:         []string{"2026-12-05"},
					HasUserConfirmed: true,
				},
				People: &entry.MemberPeopleSummary{
					Lines:      2,
					Reported:   0,
					ReportedBy: nil,
				},
				PortraitQuotes: []entry.MemberPortraitQuote{
					{Quote: "Keep commits small.", Ref: "chat/room-1", Day: "2026-12-01", Source: "S1", Tier: 1, Depth: 1},
				},
			},
			Evidence: []entry.Evidence{
				{Source: "S1", Ref: "chat/room-1", Day: "2026-12-01", N: 1, Role: "user", Who: entry.WhoSelf, Authority: entry.AuthDirectSelfStatement, Quote: "Keep commits small and focused."},
			},
		},
		"ent-person-01": {
			ID:         "ent-person-01",
			Facet:      entry.People,
			Grain:      entry.Class,
			Status:     entry.Stable,
			Object:     "person:alex",
			Part:       entry.PartFact,
			Text:       "Alex leads Orchard release engineering",
			First:      "2026-12-02",
			Last:       "2026-12-10",
			Updated:    "2026-12-10T08:00:00Z",
			Count:      3,
			ActiveDays: []string{"2026-12-02", "2026-12-10"},
			Members:    []string{"ent-person-cold-01"},
			MemberSummary: &entry.MemberSummary{
				Resolved: 1,
				People: &entry.MemberPeopleSummary{
					Lines:            2,
					Reported:         1,
					ReportedBy:       []string{"Sam"},
					FallbackSpeakers: []string{"Sam"},
				},
			},
			Evidence: []entry.Evidence{
				{Source: "S1", Ref: "chat/room-2", Day: "2026-12-02", N: 1, Role: "user", Who: entry.WhoSelf, Quote: "Alex owns release engineering for Orchard."},
			},
		},
		"ent-persona-01": {
			ID:         "ent-persona-01",
			Facet:      entry.Persona,
			Grain:      entry.Action,
			Status:     entry.Stable,
			Text:       "Prefer direct written summaries over long calls",
			First:      "2026-12-01",
			Last:       "2026-12-10",
			Updated:    "2026-12-10T07:00:00Z",
			Count:      3,
			ActiveDays: []string{"2026-12-01", "2026-12-05", "2026-12-10"},
			Evidence: []entry.Evidence{
				{Source: "S1", Ref: "chat/room-1", Day: "2026-12-01", N: 2, Role: "user", Who: entry.WhoSelf, Authority: entry.AuthDirectSelfStatement, Quote: "Send a short written summary instead of a call."},
			},
		},
	}
	st.S.Contacts = map[string]*entry.Contact{
		"person:alex": {Person: "person:alex", Name: "Alex", Last: "2026-12-10"},
	}
	st.S.Corrections = []entry.Correction{
		{ID: "corr-001", Entry: "ent-work-01", Quote: "keep commits small", Day: "2026-12-05", At: "2026-12-05T10:00:00Z", Source: "S1", Ref: "chat/room-1"},
	}
	st.S.Rejections = []store.Rejection{
		{Key: "rej-001", Class: store.Fact, Code: "duplicate", Day: "2026-12-10", Claim: "Synthetic rejected line"},
	}
	st.S.Runs = []*store.Run{
		{ID: "daily-2026-12-10", Kind: "daily", Period: "2026-12-10", Started: "2026-12-10T01:00:00Z", Finished: "2026-12-10T01:02:00Z", Report: "# Daily\nSynthetic report\n"},
	}
	if err := st.Save(); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	st.Unlock()
	_ = st.Close()
}

func v5SnapshotDirHashes(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		out[filepath.ToSlash(rel)] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func runStateDigestForTest(t *testing.T, stateDir string) stateDigest {
	t.Helper()
	outDir, err := os.MkdirTemp("", "enkeep-v5-digest-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(outDir) })
	if err := os.Chmod(outDir, 0o700); err != nil {
		t.Fatal(err)
	}
	outFile := filepath.Join(outDir, "digest.json")
	if err := stateDigestCmd([]string{
		"-state", stateDir,
		"-day", "2026-12-10",
		"-exec-day", "2026-12-10",
		"-runs-since", "2026-12-01",
		"-out", outFile,
	}); err != nil {
		t.Fatalf("stateDigestCmd(%s): %v", stateDir, err)
	}
	raw, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	var dg stateDigest
	if err := json.Unmarshal(raw, &dg); err != nil {
		t.Fatal(err)
	}
	return dg
}

func TestV5Sharding_ReadOnlyCLIsZeroWriteAndDigestEquivalence(t *testing.T) {
	dir := t.TempDir()
	seedV5CLISyntheticDir(t, dir)

	// Capture v2 single-file state-digest baseline.
	dgV2 := runStateDigestForTest(t, dir)
	if dgV2.EntriesCount != 3 || dgV2.CorrectionsCount != 1 || len(dgV2.Rejections) != 1 || len(dgV2.Runs) != 1 {
		t.Fatalf("unexpected v2 digest baseline: entries=%d corr=%d rej=%d runs=%d",
			dgV2.EntriesCount, dgV2.CorrectionsCount, len(dgV2.Rejections), len(dgV2.Runs))
	}

	// Migrate to v5.
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Lock()
	if _, err := st.MigrateToSplit(store.SplitMigrateOptions{}); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	st.Unlock()
	_ = st.Close()

	// Snapshot the entire v5 directory tree before running all 6 read-only CLIs + state-digest.
	beforeTree := v5SnapshotDirHashes(t, dir)

	// 1. exit-gate
	if err := exitGateCmd([]string{"-state", dir, "-today", "2026-12-10", "-lang", "en"}); err != nil {
		t.Fatalf("exit-gate on v5 failed: %v", err)
	}
	// 2. exit-audit
	if err := exitAuditCmd([]string{"-state", dir, "-today", "2026-12-10", "-lang", "en", "-list", memsrc.StandingProfileLegacy, "-resident-bytes", "4096"}); err != nil {
		t.Fatalf("exit-audit on v5 failed: %v", err)
	}
	// 3. audit-secrets (read-only without -apply)
	if err := auditSecretsCmd([]string{"-state", dir, "-out", filepath.Join(t.TempDir(), "secrets.json")}); err != nil {
		t.Fatalf("audit-secrets on v5 failed: %v", err)
	}
	// 4. stance-audit
	var stanceBuf bytes.Buffer
	if err := runStanceAuditCommand([]string{"-state", dir, "-strict=false"}, &stanceBuf); err != nil {
		t.Fatalf("stance-audit on v5 failed: %v", err)
	}
	// 5. daily-status
	var dailyBuf bytes.Buffer
	if err := dailyStatusCmd([]string{"-state", dir, "-json"}, &dailyBuf); err != nil {
		t.Fatalf("daily-status on v5 failed: %v", err)
	}
	// 6. stancev2-report
	var sv2Buf bytes.Buffer
	if err := runStanceV2ReportCommand([]string{"-state", dir, "-json"}, &sv2Buf); err != nil {
		t.Fatalf("stancev2-report on v5 failed: %v", err)
	}
	// Also state-digest on v5.
	dgV5 := runStateDigestForTest(t, dir)

	// Verify ZERO writes / ZERO mutations to the v5 directory across all 6 CLIs + state-digest.
	afterTree := v5SnapshotDirHashes(t, dir)
	if len(beforeTree) != len(afterTree) {
		t.Fatalf("read-only CLIs changed file count in v5 dir: before=%d after=%d", len(beforeTree), len(afterTree))
	}
	for rel, h := range beforeTree {
		if afterTree[rel] != h {
			t.Fatalf("read-only CLIs modified %s in v5 dir", rel)
		}
	}

	// Verify state-digest equivalence across v2, v5, v4, v3 via state-rehydrate -target-version!
	assertDigestEqual := func(label string, got stateDigest) {
		t.Helper()
		if got.EntriesCount != dgV2.EntriesCount || got.CorrectionsCount != dgV2.CorrectionsCount ||
			len(got.Rejections) != len(dgV2.Rejections) || len(got.Runs) != len(dgV2.Runs) {
			t.Fatalf("%s counts differ from v2: got=(%d,%d,%d,%d) want=(%d,%d,%d,%d)",
				label, got.EntriesCount, got.CorrectionsCount, len(got.Rejections), len(got.Runs),
				dgV2.EntriesCount, dgV2.CorrectionsCount, len(dgV2.Rejections), len(dgV2.Runs))
		}
		for k, v := range dgV2.Entries {
			if got.Entries[k] != v {
				t.Fatalf("%s entry digest mismatch for %s: got=%q want=%q", label, k, got.Entries[k], v)
			}
		}
	}
	assertDigestEqual("v5", dgV5)

	// state-rehydrate -target-version 4
	if err := stateRehydrateCmd([]string{"-state", dir, "-target-version", "4"}); err != nil {
		t.Fatalf("state-rehydrate -target-version 4: %v", err)
	}
	assertDigestEqual("v4", runStateDigestForTest(t, dir))

	// state-rehydrate -target-version 3
	if err := stateRehydrateCmd([]string{"-state", dir, "-target-version", "3"}); err != nil {
		t.Fatalf("state-rehydrate -target-version 3: %v", err)
	}
	assertDigestEqual("v3", runStateDigestForTest(t, dir))

	// state-rehydrate -target-version 2 (default single state.json)
	if err := stateRehydrateCmd([]string{"-state", dir, "-target-version", "2"}); err != nil {
		t.Fatalf("state-rehydrate -target-version 2: %v", err)
	}
	assertDigestEqual("v2-after-roundtrip", runStateDigestForTest(t, dir))
}

func TestV5Sharding_ServeReadEquivalenceAndAsyncUpgrade(t *testing.T) {
	dir := t.TempDir()
	seedV5CLISyntheticDir(t, dir)

	// Open full non-lazy baseline and capture read surfaces.
	fullSt, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	fullCard := people.NewCardIndex(people.Input{
		Entries:         fullSt.S.Entries,
		Contacts:        fullSt.S.Contacts,
		Switches:        fullSt.S.Switches,
		QuoteOf:         fullSt.S.QuoteOf,
		EvidenceOf:      fullSt.S.EntryEvidence,
		MemberSummaryOf: fullSt.S.MemberSummaryOf,
		QuoteHint:       fullSt.S.QuoteHintLookup(),
		Today:           "2026-12-10",
	}).BuildCard("person:alex")
	fullPortrait := portrait.Build(fullSt.S, portrait.BuildOptions{DataThrough: "2026-12-10"})
	fullReview := toReview(fullSt.S, fullSt.S.Entries["ent-work-01"], true)
	fullSt.Lock()
	if _, err := fullSt.MigrateToSplit(store.SplitMigrateOptions{}); err != nil {
		fullSt.Unlock()
		t.Fatal(err)
	}
	fullSt.Unlock()
	_ = fullSt.Close()

	// Rehydrate to v4 to test async serve upgrade v4 -> v5 + Publish().
	if _, err := store.RehydrateSplitWithOptions(dir, store.SplitRehydrateOptions{TargetVersion: store.SplitV4ReaderVersion}); err != nil {
		t.Fatal(err)
	}

	serveSt, err := store.OpenWithOptions(dir, store.OpenOptions{
		LazyEvidence:      true,
		LazyLedgers:       true,
		LazyMemberSummary: true,
		SlimServeEntries:  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer serveSt.Close()

	need, reason := needsStateSplitMigration(serveSt, dir)
	if !need || reason != "" {
		t.Fatalf("needsStateSplitMigration on v4 = (%v, %q), want (true, \"\")", need, reason)
	}
	if !maybeMigrateStateSplitWith(serveSt, dir, store.SplitMigrateOptions{Context: context.Background()}) {
		t.Fatalf("expected maybeMigrateStateSplitWith to upgrade v4 -> v5")
	}
	if serveSt.SplitReaderVersionOnDisk() != store.SplitReaderVersion {
		t.Fatalf("expected v5 after async upgrade, got v%d", serveSt.SplitReaderVersionOnDisk())
	}

	// Build a fresh ReadProjection and verify serve read equivalence under lazy serve mode.
	serveSt.Lock()
	snap := serveSt.ReadProjection(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	serveSt.Unlock()
	defer snap.AcquireServeTransient()()

	lazyCard := people.NewCardIndex(people.Input{
		Entries:         snap.Entries,
		Contacts:        snap.Contacts,
		Switches:        snap.Switches,
		QuoteOf:         snap.QuoteOf,
		EvidenceOf:      snap.EntryEvidence,
		MemberSummaryOf: snap.MemberSummaryOf,
		QuoteHint:       snap.QuoteHintLookup(),
		Today:           "2026-12-10",
	}).BuildCard("person:alex")
	if (lazyCard == nil) != (fullCard == nil) {
		t.Fatalf("people card nil mismatch: lazy=%v full=%v", lazyCard != nil, fullCard != nil)
	}
	if lazyCard != nil {
		fullFact := fullCard.Parts[people.SecFacts]
		lazyFact := lazyCard.Parts[people.SecFacts]
		if len(lazyFact) != len(fullFact) || (len(lazyFact) > 0 && (lazyFact[0].Lines != fullFact[0].Lines || lazyFact[0].Reported != fullFact[0].Reported)) {
			t.Fatalf("people card MemberSummary mismatch: lazy=%+v full=%+v", lazyFact, fullFact)
		}
	}

	lazyPortrait := portrait.Build(snap, portrait.BuildOptions{DataThrough: "2026-12-10"})
	if len(lazyPortrait.Sections) != len(fullPortrait.Sections) || lazyPortrait.BasisHash != fullPortrait.BasisHash {
		t.Fatalf("portrait mismatch: lazy=(%d,%s) full=(%d,%s)",
			len(lazyPortrait.Sections), lazyPortrait.BasisHash, len(fullPortrait.Sections), fullPortrait.BasisHash)
	}

	lazyReview := toReview(snap, snap.Entries["ent-work-01"], true)
	if lazyReview.Impact.Action != fullReview.Impact.Action || len(lazyReview.Evidence) != len(fullReview.Evidence) {
		t.Fatalf("toReview mismatch under slim serve mode: lazy=%+v full=%+v", lazyReview, fullReview)
	}

	// Verify entryPage hydrates cold fields via EKIX without mutating snap.Entries.
	a := &app{c: &curate.Curator{St: serveSt}}
	v := a.entryPage(tr{en: true}, snap, "ent-work-01")
	if v == nil || len(v.Sections) == 0 {
		t.Fatalf("entryPage returned empty view")
	}
	rawView, _ := json.Marshal(v)
	if !strings.Contains(string(rawView), "Split unrelated edits") || !strings.Contains(string(rawView), "Separate mechanical edits") || !strings.Contains(string(rawView), "3 active days") {
		t.Fatalf("entryPage missing hydrated serve cold fields: %s", string(rawView))
	}
	if snap.Entries["ent-work-01"].ActiveDays != nil || snap.Entries["ent-work-01"].Impact.Action != "" {
		t.Fatalf("entryPage mutated live snapshot entry")
	}

	// Verify overview.ExitsWithState reads MemberSummary lazily without panicking or losing covered IDs.
	ov := &overview.State{
		Patterns: map[string]*overview.Pattern{
			"ov:abc0123456": {
				ID:          "ov:abc0123456",
				Facet:       string(entry.Workflow),
				Text:        "Keep Orchard commits small",
				Lifecycle:   overview.Core,
				EvidenceIDs: []string{"ent-work-01"},
			},
		},
	}
	exits := overview.ExitsWithState(snap, ov)
	if len(exits) != 1 || !slices.Contains(exits[0].CoveredIDs, "ent-cold-01") {
		t.Fatalf("overview.ExitsWithState lazy MemberSummary mismatch: %+v", exits)
	}
}
