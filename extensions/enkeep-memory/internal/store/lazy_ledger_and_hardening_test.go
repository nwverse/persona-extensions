package store

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

func seedPRASyntheticState(st *Store) {
	now := "2026-12-10T10:00:00Z"
	st.S.Entries["e-multi-1"] = &entry.Entry{
		ID:      "e-multi-1",
		Facet:   entry.Workflow,
		Grain:   entry.Action,
		Status:  entry.Stable,
		Text:    "Run static verification before opening a pull request",
		First:   "2025-11-01",
		Last:    "2026-12-09",
		Count:   3,
		Updated: now,
		Origin:  entry.Behavior,
		Evidence: []entry.Evidence{
			{Source: entry.SrcChat, Ref: "chats/eng-1", Day: "2025-11-01", N: 1, Who: entry.WhoSelf, Role: "user", Quote: "Always verify builds first"},
			{Source: entry.SrcChat, Ref: "chats/eng-2", Day: "2026-06-15", N: 4, Who: entry.WhoSelf, Role: "user", Quote: "Keep checks green before review"},
			{Source: entry.SrcChat, Ref: "chats/eng-3", Day: "2026-12-09", N: 9, Who: entry.WhoSelf, Role: "user", Quote: "Run lint and tests prior to merge"},
		},
	}
	cl, err := entry.LegacyClaims(st.S.Entries["e-multi-1"], entry.ClaimBirthChannel(st.S.Entries["e-multi-1"]))
	if err != nil {
		panic(err)
	}
	cl.SetSeen(st.S.Entries["e-multi-1"].Evidence)
	st.S.Entries["e-multi-1"].Claims = cl

	st.S.Entries["e-multi-2"] = &entry.Entry{
		ID:      "e-multi-2",
		Facet:   entry.Tools,
		Grain:   entry.Action,
		Status:  entry.Stable,
		Text:    "Prefer explicit timeouts on network clients",
		First:   "2026-12-01",
		Last:    "2026-12-08",
		Count:   2,
		Updated: now,
		Evidence: []entry.Evidence{
			{Source: entry.SrcChat, Ref: "chats/ops-1", Day: "2026-12-01", N: 2, Who: entry.WhoSelf, Role: "user", Quote: "Never leave HTTP clients without timeout"},
			{Source: entry.SrcChat, Ref: "chats/ops-2", Day: "2026-12-08", N: 5, Who: entry.WhoSelf, Role: "user", Quote: "Set explicit request deadlines"},
		},
	}

	st.S.Rejections = []Rejection{
		{Day: "2026-12-09", Key: "chats/eng-1@2026-12-09", Class: Fact, Code: "low_signal", Claim: "Synthetic rejected line"},
	}
	st.S.Proposals = []*Proposal{
		{ID: "P-0001", Kind: "graph_merge", Status: "pending", Title: "Merge synthetic project alias", Created: "2026-12-09"},
	}
	st.S.Digests["chats/eng-1@2026-12-09"] = &Digest{
		Key: "chats/eng-1@2026-12-09", Chat: "chats/eng-1", Day: "2026-12-09",
		Points: []Point{{Text: "Synthetic digest point"}},
	}
	st.S.Usage = []*Usage{{Day: "2026-12-09", Step: "daily", Calls: 4, In: 1200, Out: 300}}
	st.S.Funnel["2026-12-09"] = Funnel{Admitted: 4, Chats: map[string]int{"digest": 4}, Tokens: map[string]int{"daily": 1500}}
	st.S.Samples["2026-W50"] = []string{"I-0001"}
	st.S.Readings = []entry.Reading{{Code: "R1", Period: "2026-W50", Value: 0.92, Note: "Synthetic reading"}}
	st.S.SpeakerChecks = []entry.SpeakerCheck{{Source: "chats", Ref: "chats/eng-1", Day: "2026-12-09", N: 1, Name: "Alex", Quote: "Synthetic check line"}}
	st.S.DirtyRecordings["rec-synth-1"] = "kb.changed"
	st.S.Graph = &Graph{
		Nodes: map[string]*Node{
			"n-proj-1": {ID: "n-proj-1", Type: entry.ScopeProject, Name: "Beacon", Status: "active", Aliases: []Alias{{Name: "beacon-core"}}},
			"n-task-1": {ID: "n-task-1", Type: "task", Name: "Ship v2", Status: "active", Attrs: map[string]string{"project": "Beacon", "status": "open"}},
			"n-org-1":  {ID: "n-org-1", Type: "org", Name: "Northwind Lab", Status: "active"},
		},
		Assertions: map[string]*Assertion{
			"a-1": {ID: "a-1", S: "n-proj-1", P: "owned_by", O: "n-org-1", Status: "active"},
		},
	}
	st.S.Runs = []*Run{
		{ID: "daily-2026-12-09-1", Kind: "daily", Period: "2026-12-09", Started: now, Finished: now, Report: "# Synthetic Daily Report\nAll checks green.\n"},
	}
}

func TestSplitFourNewLedgers_MigrateVerifyRehydrateAndLegacyUpgrade(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Now = func() time.Time { return now }
	st.Lock()
	seedPRASyntheticState(st)
	if err := st.Save(); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	beforeFP, err := ComputeSplitFingerprint(st.S, now, st.S.DirtyRecordings)
	if err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	rep, err := st.MigrateToSplit(SplitMigrateOptions{})
	st.Unlock()
	if err != nil {
		t.Fatalf("MigrateToSplit: %v", err)
	}
	if !rep.Migrated {
		t.Fatalf("expected Migrated=true")
	}

	// All 4 new historical ledger sidecars must exist on disk and appear in split-manifest.json.
	manRaw, err := os.ReadFile(filepath.Join(dir, SplitManifestName))
	if err != nil {
		t.Fatal(err)
	}
	var man SplitManifest
	if err := json.Unmarshal(manRaw, &man); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{LedgerRejectionsFile, LedgerProposalsFile, LedgerDigestsFile, LedgerTelemetryFile} {
		if _, err := os.Stat(splitPath(dir, rel)); err != nil {
			t.Fatalf("missing new sidecar %s: %v", rel, err)
		}
		if _, ok := man.Files[rel]; !ok {
			t.Fatalf("manifest missing entry for %s", rel)
		}
	}

	// Core state.json must not inline the 4 externalized historical ledger domains.
	coreRaw, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{`"rejections"`, `"proposals"`, `"digests"`, `"usage"`, `"funnel"`, `"samples"`, `"readings"`, `"speaker_checks"`} {
		if strings.Contains(string(coreRaw), forbidden) {
			t.Fatalf("split core state.json unexpectedly contains %s", forbidden)
		}
	}

	// Streaming verification must succeed and match the pre-split fingerprint.
	vfp, err := verifySplitStateStreaming(dir, filepath.Join(dir, "state.json"), now)
	if err != nil {
		t.Fatalf("verifySplitStateStreaming: %v", err)
	}
	if !reflect.DeepEqual(vfp, beforeFP) {
		t.Fatalf("verifySplitStateStreaming mismatch:\ngot =%+v\nwant=%+v", *vfp, *beforeFP)
	}

	// Rehydrate back to a single file and confirm zero loss across all 4 new ledger domains.
	if _, err := RehydrateSplit(dir, false); err != nil {
		t.Fatalf("RehydrateSplit: %v", err)
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	reopened.Now = func() time.Time { return now }
	afterFP, err := ComputeSplitFingerprint(reopened.S, now, reopened.S.DirtyRecordings)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(afterFP, beforeFP) {
		t.Fatalf("rehydrated fingerprint mismatch:\ngot =%+v\nwant=%+v", *afterFP, *beforeFP)
	}
	if len(reopened.S.Rejections) != 1 || len(reopened.S.Proposals) != 1 || len(reopened.S.Digests) != 1 ||
		len(reopened.S.Usage) != 1 || len(reopened.S.Funnel) != 1 || len(reopened.S.Samples) != 1 ||
		len(reopened.S.Readings) != 1 || len(reopened.S.SpeakerChecks) != 1 {
		t.Fatalf("rehydrated state lost historical ledger data")
	}
	if len(reopened.S.Runs) != 1 || !strings.Contains(reopened.S.Runs[0].Report, "Synthetic Daily Report") {
		t.Fatalf("rehydrated run report lost: %+v", reopened.S.Runs)
	}

	// Simulate an earlier schema-3 split directory where the 4 new sidecars are absent from
	// split-manifest.json and still live inline inside state.json, then verify seamless upgrade.
	reopened.Lock()
	if _, err := reopened.MigrateToSplit(SplitMigrateOptions{}); err != nil {
		reopened.Unlock()
		t.Fatal(err)
	}
	reopened.Unlock()

	var legacyCore map[string]any
	coreBytes, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(coreBytes, &legacyCore); err != nil {
		t.Fatal(err)
	}
	legacyCore["rejections"] = reopened.S.Rejections
	legacyCore["proposals"] = reopened.S.Proposals
	legacyCore["digests"] = reopened.S.Digests
	legacyCore["usage"] = reopened.S.Usage
	legacyCore["funnel"] = reopened.S.Funnel
	legacyCore["samples"] = reopened.S.Samples
	legacyCore["readings"] = reopened.S.Readings
	legacyCore["speaker_checks"] = reopened.S.SpeakerChecks
	patchedCore, err := json.Marshal(legacyCore)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeAtomic(filepath.Join(dir, "state.json"), patchedCore); err != nil {
		t.Fatal(err)
	}
	manRaw, err = os.ReadFile(filepath.Join(dir, SplitManifestName))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(manRaw, &man); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{LedgerRejectionsFile, LedgerProposalsFile, LedgerDigestsFile, LedgerTelemetryFile} {
		_ = os.Remove(splitPath(dir, rel))
		delete(man.Files, rel)
	}
	manBytes, _ := json.Marshal(man)
	if err := writeAtomic(filepath.Join(dir, SplitManifestName), manBytes); err != nil {
		t.Fatal(err)
	}

	// verifySplitStateStreaming must accept the legacy v3 inline directory before upgrade.
	if _, err := verifySplitStateStreaming(dir, filepath.Join(dir, "state.json"), now); err != nil {
		t.Fatalf("verifySplitStateStreaming legacy v3 failed: %v", err)
	}

	// Open with LazyLedgers+LazyEvidence: legacy inline domains stay resident until Save externalizes them.
	upgraded, err := OpenWithOptions(dir, OpenOptions{LazyEvidence: true, LazyLedgers: true})
	if err != nil {
		t.Fatalf("OpenWithOptions legacy v3: %v", err)
	}
	if len(upgraded.S.Rejections) != 1 || len(upgraded.S.Proposals) != 1 || len(upgraded.S.Digests) != 1 || len(upgraded.S.Readings) != 1 {
		t.Fatalf("legacy v3 inline ledgers not preserved on lazy open")
	}
	upgraded.Lock()
	if err := upgraded.Save(); err != nil {
		upgraded.Unlock()
		t.Fatalf("Save after legacy v3 open: %v", err)
	}
	upgraded.Unlock()
	for _, rel := range []string{LedgerRejectionsFile, LedgerProposalsFile, LedgerDigestsFile, LedgerTelemetryFile} {
		if _, err := os.Stat(splitPath(dir, rel)); err != nil {
			t.Fatalf("expected Save to externalize %s: %v", rel, err)
		}
	}
	if _, err := verifySplitStateStreaming(dir, filepath.Join(dir, "state.json"), now); err != nil {
		t.Fatalf("verifySplitStateStreaming after upgrade failed: %v", err)
	}
}

func TestLazyLedgersAndLazyEvidence_ZeroOverwriteAndRefcountAndRaceSafety(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Now = func() time.Time { return now }
	st.Lock()
	seedPRASyntheticState(st)
	if err := st.Save(); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	if _, err := st.MigrateToSplit(SplitMigrateOptions{}); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	st.Unlock()

	// Capture sidecar hashes before lazy open.
	beforeHashes := map[string]string{}
	for _, rel := range []string{LedgerRejectionsFile, LedgerProposalsFile, LedgerDigestsFile, LedgerTelemetryFile, LedgerGraphFile} {
		b, err := os.ReadFile(splitPath(dir, rel))
		if err != nil {
			t.Fatal(err)
		}
		beforeHashes[rel] = splitSHA256Hex(b)
	}

	lazy, err := OpenWithOptions(dir, OpenOptions{
		LazyEvidence: true,
		LazyLedgers:  true,
		BuildGraphHotIndex: func(s *State) *GraphHotIndex {
			return &GraphHotIndex{
				ProjectNodes:      ExtractGraphProjectNodes(s.Graph),
				EntityDir:         ExtractGraphEntityDir(s.Graph),
				ProjectTaskCounts: ExtractGraphProjectTaskCounts(s.Graph),
				NodeCount:         len(s.Graph.Nodes),
				MergeCount:        len(s.Graph.Merges),
			}
		},
	})
	if err != nil {
		t.Fatalf("OpenWithOptions: %v", err)
	}

	// Verify unloaded ledgers stay empty in memory while GraphHotIndex & LatestFunnel & Runs headers remain available.
	for _, dom := range AllLazyLedgerDomains() {
		if lazy.LedgerLoaded(dom) {
			t.Fatalf("expected domain %s unloaded at lazy startup", dom)
		}
	}
	if lazy.S.Graph != nil {
		t.Fatalf("expected raw Graph released after building GraphHotIndex")
	}
	if gh := lazy.S.GraphHotIndex(); gh == nil || len(gh.ProjectNodes) != 1 || gh.ProjectNodes[0].Name != "Beacon" || gh.ProjectTaskCounts["beacon"].Active != 1 {
		t.Fatalf("GraphHotIndex missing expected projections: %+v", gh)
	}
	if day, toks := lazy.S.LatestFunnel(); day != "2026-12-09" || toks["daily"] != 1500 {
		t.Fatalf("LatestFunnel mismatch: day=%q toks=%v", day, toks)
	}
	if len(lazy.S.Runs) != 1 || lazy.S.Runs[0].Report != "" {
		t.Fatalf("expected header-only Runs in lazy mode: %+v", lazy.S.Runs)
	}
	if body := lazy.RunReport(lazy.S.Runs[0]); !strings.Contains(body, "Synthetic Daily Report") {
		t.Fatalf("RunReport on-demand load failed: %q", body)
	}

	// Verify M1 lazy evidence metadata resolves with zero disk lookups.
	e1 := lazy.S.Entries["e-multi-1"]
	if !lazy.S.IsEvidenceLazy(e1) || len(e1.Evidence) != 1 {
		t.Fatalf("expected e-multi-1 lazy with 1 representative row, got len=%d lazy=%v", len(e1.Evidence), lazy.S.IsEvidenceLazy(e1))
	}
	if cnt := lazy.S.EntryEvidenceCount(e1); cnt != 3 {
		t.Fatalf("EntryEvidenceCount = %d, want 3", cnt)
	}
	if days := lazy.S.EntryEvidenceDays(e1); days != 3 {
		t.Fatalf("EntryEvidenceDays = %d, want 3", days)
	}
	years := map[string]int{}
	lazy.S.EntryEvidenceYearCounts(e1, func(y string, n int) { years[y] = n })
	if years["2025"] != 1 || years["2026"] != 2 {
		t.Fatalf("EntryEvidenceYearCounts = %v, want 2025:1 2026:2", years)
	}
	if ok, reason := lazy.S.ClaimsReadable(e1, e1.Claims); !ok {
		t.Fatalf("ClaimsReadable failed on lazy entry: %s", reason)
	}
	if got := lazy.S.EvidenceDiskReads(); got != 0 {
		t.Fatalf("metadata queries triggered %d evidence disk lookups, want 0", got)
	}

	// Zero-overwrite invariant: Save while cold ledgers are unloaded and e-multi-1 is lazy must preserve
	// every cold sidecar byte-for-byte and keep e-multi-1's full 3 evidence rows intact on disk.
	lazy.Lock()
	e2 := lazy.MutateEntry("e-multi-2")
	e2.Text = "Prefer explicit deadlines on network clients"
	if err := lazy.Save(); err != nil {
		lazy.Unlock()
		t.Fatalf("lazy Save: %v", err)
	}
	lazy.Unlock()

	for rel, wantHash := range beforeHashes {
		b, err := os.ReadFile(splitPath(dir, rel))
		if err != nil {
			t.Fatal(err)
		}
		if got := splitSHA256Hex(b); got != wantHash {
			t.Fatalf("unloaded sidecar %s was overwritten on Save: got=%s want=%s", rel, got, wantHash)
		}
	}
	if _, err := verifySplitStateStreaming(dir, filepath.Join(dir, "state.json"), now); err != nil {
		t.Fatalf("verifySplitStateStreaming after lazy Save failed: %v", err)
	}

	// On-demand EntryEvidence returns all 3 rows and increments lookup counter.
	fullEv := lazy.S.EntryEvidence(lazy.S.Entries["e-multi-1"])
	if len(fullEv) != 3 {
		t.Fatalf("EntryEvidence returned %d rows, want 3", len(fullEv))
	}
	if lazy.S.EvidenceDiskReads() == 0 {
		t.Fatalf("expected EvidenceDiskReads > 0 after EntryEvidence lookup")
	}

	// Refcounted AcquireLedger / ReleaseLedger and concurrent lazy evidence reads + saves (-race).
	lazy.Lock()
	rel1, err := lazy.AcquireLedger(LedgerDomainProposals)
	if err != nil {
		lazy.Unlock()
		t.Fatal(err)
	}
	rel2, err := lazy.AcquireLedger(LedgerDomainProposals)
	if err != nil {
		lazy.Unlock()
		t.Fatal(err)
	}
	if lazy.LedgerRefs(LedgerDomainProposals) != 2 || len(lazy.S.Proposals) != 1 {
		lazy.Unlock()
		t.Fatalf("nested AcquireLedger failed: refs=%d len=%d", lazy.LedgerRefs(LedgerDomainProposals), len(lazy.S.Proposals))
	}
	rel1()
	if !lazy.LedgerLoaded(LedgerDomainProposals) || lazy.LedgerRefs(LedgerDomainProposals) != 1 {
		lazy.Unlock()
		t.Fatalf("first ReleaseLedger unloaded domain while refcount=1")
	}
	// Mutate proposals without calling MarkLedgerDirty: ReleaseLedger must detect dirty state and keep it until Save.
	lazy.S.Proposals = append(lazy.S.Proposals, &Proposal{ID: "P-0002", Kind: "graph_merge", Status: "pending", Title: "Second synthetic proposal"})
	rel2()
	if !lazy.LedgerLoaded(LedgerDomainProposals) {
		lazy.Unlock()
		t.Fatalf("ReleaseLedger dropped unsaved in-memory mutation")
	}
	if err := lazy.Save(); err != nil {
		lazy.Unlock()
		t.Fatal(err)
	}
	if lazy.LedgerLoaded(LedgerDomainProposals) {
		lazy.Unlock()
		t.Fatalf("expected refcount-0 Proposals unloaded after Save")
	}
	lazy.Unlock()

	// Concurrent lazy readers vs Save writer (-race).
	snap := lazy.ReadProjection(now)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				ev := snap.EntryEvidence(snap.Entries["e-multi-1"])
				if len(ev) != 3 {
					t.Errorf("concurrent EntryEvidence len=%d, want 3", len(ev))
				}
			}
		}()
	}
	for j := 0; j < 5; j++ {
		lazy.Lock()
		em := lazy.MutateEntry("e-multi-2")
		em.Count++
		_ = lazy.Save()
		lazy.Unlock()
	}
	wg.Wait()

	// Re-open eagerly and confirm P-0002 persisted and e-multi-1 still has all 3 rows.
	check, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(check.S.Proposals) != 2 {
		t.Fatalf("reopened Proposals = %d, want 2", len(check.S.Proposals))
	}
	if len(check.S.Entries["e-multi-1"].Evidence) != 3 {
		t.Fatalf("reopened e-multi-1 evidence = %d, want 3", len(check.S.Entries["e-multi-1"].Evidence))
	}
}

func TestSplitHardening_DirtyRecordingsAbortCancelAndUnsortedFallbackMark(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	// 1. Missing man.Files[LedgerDirtyRecordingsFile] must fail verifySplitStateStreaming symmetrically.
	dir1 := t.TempDir()
	st1, err := Open(dir1)
	if err != nil {
		t.Fatal(err)
	}
	st1.Now = func() time.Time { return now }
	st1.Lock()
	seedPRASyntheticState(st1)
	if err := st1.Save(); err != nil {
		st1.Unlock()
		t.Fatal(err)
	}
	if _, err := st1.MigrateToSplit(SplitMigrateOptions{}); err != nil {
		st1.Unlock()
		t.Fatal(err)
	}
	st1.Unlock()

	manPath := filepath.Join(dir1, SplitManifestName)
	raw, err := os.ReadFile(manPath)
	if err != nil {
		t.Fatal(err)
	}
	var man SplitManifest
	if err := json.Unmarshal(raw, &man); err != nil {
		t.Fatal(err)
	}
	delete(man.Files, LedgerDirtyRecordingsFile)
	patched, _ := json.Marshal(man)
	if err := writeAtomic(manPath, patched); err != nil {
		t.Fatal(err)
	}
	if _, err := verifySplitStateStreaming(dir1, filepath.Join(dir1, "state.json"), now); err == nil || !strings.Contains(err.Error(), LedgerDirtyRecordingsFile) {
		t.Fatalf("expected missing %s error in verifySplitStateStreaming, got: %v", LedgerDirtyRecordingsFile, err)
	}

	// 2. Context cancellation during MigrateToSplit returns context.Canceled and abort() cleans uncommitted
	// split artifacts while preserving persistent dirty-recordings.json and kb-projects.json.
	dir2 := t.TempDir()
	st2, err := Open(dir2)
	if err != nil {
		t.Fatal(err)
	}
	st2.Now = func() time.Time { return now }
	st2.Lock()
	seedPRASyntheticState(st2)
	if err := st2.Save(); err != nil {
		st2.Unlock()
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir2, LedgerDirName), 0o700); err != nil {
		st2.Unlock()
		t.Fatal(err)
	}
	if err := writeAtomic(splitPath(dir2, LedgerKBProjectsFile), []byte(`{"projects":[{"id":"p1","name":"Beacon"}]}`+"\n")); err != nil {
		st2.Unlock()
		t.Fatal(err)
	}
	if err := writeAtomic(splitPath(dir2, LedgerDirtyRecordingsFile), []byte(`{"rec-synth-1":"kb.changed"}`+"\n")); err != nil {
		st2.Unlock()
		t.Fatal(err)
	}
	if err := writeAtomic(splitPath(dir2, LedgerProposalsFile), []byte(`[]`)); err != nil {
		st2.Unlock()
		t.Fatal(err)
	}
	runReportsDir := filepath.Join(dir2, "archive", "run-reports")
	if err := os.MkdirAll(runReportsDir, 0o700); err != nil {
		st2.Unlock()
		t.Fatal(err)
	}
	// Cancel context right after sidecars are written so abort() runs cleanupUncommittedSplitArtifacts.
	ctx, cancel := context.WithCancel(context.Background())
	_, merr := st2.MigrateToSplit(SplitMigrateOptions{
		Context: ctx,
		AfterSidecarsHook: func() error {
			// Verify the uncommitted sidecar was written before cancel triggers abort().
			if _, err := os.Stat(splitPath(dir2, LedgerProposalsFile)); err != nil {
				return err
			}
			cancel()
			return nil
		},
	})
	st2.Unlock()
	if merr == nil || !strings.Contains(merr.Error(), "context canceled") {
		t.Fatalf("expected context canceled from MigrateToSplit, got: %v", merr)
	}
	if _, err := os.Stat(splitPath(dir2, LedgerKBProjectsFile)); err != nil {
		t.Fatalf("abort deleted persistent %s: %v", LedgerKBProjectsFile, err)
	}
	if _, err := os.Stat(splitPath(dir2, LedgerDirtyRecordingsFile)); err != nil {
		t.Fatalf("abort deleted persistent %s: %v", LedgerDirtyRecordingsFile, err)
	}
	for _, rel := range []string{LedgerProposalsFile, LedgerRejectionsFile, LedgerDigestsFile, LedgerTelemetryFile} {
		if _, err := os.Stat(splitPath(dir2, rel)); !os.IsNotExist(err) {
			t.Fatalf("abort left uncommitted %s behind: %v", rel, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir2, SplitManifestName)); !os.IsNotExist(err) {
		t.Fatalf("abort left uncommitted %s behind: %v", SplitManifestName, err)
	}

	// 3. Unsorted fallback verification must cross-check core splitMark.Seq and EvidenceRef against manifest.
	dir3 := t.TempDir()
	st3, err := Open(dir3)
	if err != nil {
		t.Fatal(err)
	}
	st3.Now = func() time.Time { return now }
	st3.Lock()
	seedPRASyntheticState(st3)
	if err := st3.Save(); err != nil {
		st3.Unlock()
		t.Fatal(err)
	}
	if _, err := st3.MigrateToSplit(SplitMigrateOptions{}); err != nil {
		st3.Unlock()
		t.Fatal(err)
	}
	st3.Unlock()

	coreRaw, err := os.ReadFile(filepath.Join(dir3, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var coreObj map[string]any
	if err := json.Unmarshal(coreRaw, &coreObj); err != nil {
		t.Fatal(err)
	}
	markObj := coreObj[splitCoreMarkKey].(map[string]any)
	entriesMap := coreObj["entries"].(map[string]any)
	e1Raw, _ := json.Marshal(entriesMap["e-multi-1"])
	e2Raw, _ := json.Marshal(entriesMap["e-multi-2"])
	delete(coreObj, "entries")
	// Valid unsorted core must pass fallback verification.
	baseRaw, _ := json.Marshal(coreObj)
	unsortedCore := string(baseRaw[:len(baseRaw)-1]) + `,"entries":{"e-multi-2":` + string(e2Raw) + `,"e-multi-1":` + string(e1Raw) + `}}`
	if err := writeAtomic(filepath.Join(dir3, "state.json"), []byte(unsortedCore)); err != nil {
		t.Fatal(err)
	}
	if _, err := verifySplitStateStreaming(dir3, filepath.Join(dir3, "state.json"), now); err != nil {
		t.Fatalf("expected valid unsorted core to pass fallback verification, got: %v", err)
	}

	// Tampered splitMark.Seq must be rejected by unsorted fallback.
	markObj["seq"] = float64(999999)
	coreObj[splitCoreMarkKey] = markObj
	baseRaw, _ = json.Marshal(coreObj)
	unsortedCore = string(baseRaw[:len(baseRaw)-1]) + `,"entries":{"e-multi-2":` + string(e2Raw) + `,"e-multi-1":` + string(e1Raw) + `}}`
	if err := writeAtomic(filepath.Join(dir3, "state.json"), []byte(unsortedCore)); err != nil {
		t.Fatal(err)
	}
	if _, err := verifySplitStateStreaming(dir3, filepath.Join(dir3, "state.json"), now); err == nil || !strings.Contains(err.Error(), "seq") {
		t.Fatalf("expected unsorted fallback to reject mismatched splitMark.Seq, got: %v", err)
	}

	// Tampered splitMark evidence gen must be rejected by unsorted fallback.
	var man3 SplitManifest
	m3Raw, _ := os.ReadFile(filepath.Join(dir3, SplitManifestName))
	_ = json.Unmarshal(m3Raw, &man3)
	markObj["seq"] = float64(man3.Seq)
	markObj["evidence_gen"] = float64(man3.Evidence.Gen + 7)
	coreObj[splitCoreMarkKey] = markObj
	baseRaw, _ = json.Marshal(coreObj)
	unsortedCore = string(baseRaw[:len(baseRaw)-1]) + `,"entries":{"e-multi-2":` + string(e2Raw) + `,"e-multi-1":` + string(e1Raw) + `}}`
	if err := writeAtomic(filepath.Join(dir3, "state.json"), []byte(unsortedCore)); err != nil {
		t.Fatal(err)
	}
	if _, err := verifySplitStateStreaming(dir3, filepath.Join(dir3, "state.json"), now); err == nil || !strings.Contains(err.Error(), "core mark evidence") {
		t.Fatalf("expected unsorted fallback to reject mismatched evidence ref, got: %v", err)
	}
}
