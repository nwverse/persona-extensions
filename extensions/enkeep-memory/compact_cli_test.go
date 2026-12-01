package main

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func TestCompactEventsLosslessRoundTrip(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	// Record completed daily & weekly runs in state.json (weekly-orphan is NOT completed).
	st.Lock()
	st.S.Runs = []*store.Run{
		{ID: "daily-2026-10-05", Kind: "daily", Period: "2026-10-05", Started: "2026-10-05T01:00:00Z", Finished: "2026-10-05T01:05:00Z"},
		{ID: "weekly-2026-W42", Kind: "weekly", Period: "2026-W42", Started: "2026-10-18T01:00:00Z", Finished: "2026-10-18T01:20:00Z"},
		{ID: "weekly-2026-W45", Kind: "weekly", Period: "2026-W45", Started: "2026-11-08T01:00:00Z", Finished: ""}, // incomplete!
	}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	st.Unlock()

	// Build a realistic legacy v1 events.jsonl spanning 2026-10 and 2026-11, plus orphan weekly-2026-W44 & W45 events.
	eClass := &entry.Entry{
		ID: "j-cls-1", Facet: entry.Judgement, Grain: entry.Class, Text: "use checklists before release",
		Origin: entry.Behavior, Status: entry.Candidate, StatusAt: "2026-10-05T01:00:00Z",
		Updated: "2026-10-05T01:00:00Z",
	}
	eAct := &entry.Entry{
		ID: "j-act-1", Facet: entry.Judgement, Grain: entry.Action, Text: "wrote release checklist",
		Domain: entry.Work, Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "project-alpha"}},
		Evidence: []entry.Evidence{{Source: entry.SrcChat, Ref: "chats/team-a", Day: "2026-10-05", N: 1, Who: entry.WhoSelf, Quote: "check migrations first"}},
		First:    "2026-10-05", Last: "2026-10-05", Count: 1, Chances: 1, Sessions: 1,
		ActiveDays: []string{"2026-10-05"}, Kinds: []string{entry.SrcChat},
		Origin: entry.Behavior, Status: entry.Candidate, StatusAt: "2026-10-05T01:00:00Z",
		Updated: "2026-10-05T01:00:00Z",
	}
	eAct2 := eAct.Clone()
	eAct2.Evidence = append(eAct2.Evidence, entry.Evidence{Source: entry.SrcChat, Ref: "chats/team-b", Day: "2026-10-18", N: 2, Who: entry.WhoSelf, Quote: "verified rollback checklist"})
	eAct2.Last = "2026-10-18"
	eAct2.Count = 2
	eAct2.Chances = 2
	eAct2.Sessions = 2
	eAct2.ActiveDays = []string{"2026-10-05", "2026-10-18"}
	eAct2.Parent = eClass.ID
	eAct2.Updated = "2026-10-18T01:05:00Z"

	eClassFiled := eClass.Clone()
	eClassFiled.Members = []string{eAct.ID}
	eClassFiled.First = "2026-10-05"
	eClassFiled.Last = "2026-10-18"
	eClassFiled.Count = 2
	eClassFiled.Chances = 2
	eClassFiled.Sessions = 2
	eClassFiled.ActiveDays = []string{"2026-10-05", "2026-10-18"}
	eClassFiled.Kinds = []string{entry.SrcChat}
	eClassFiled.Scopes = []entry.Scope{{Kind: entry.ScopeProject, Name: "project-alpha"}}
	eClassFiled.Updated = "2026-10-18T01:05:00Z"

	eClassStable := eClassFiled.Clone()
	eClassStable.Status = entry.Stable
	eClassStable.StatusAt = "2026-11-02T01:00:00Z"
	eClassStable.Updated = "2026-11-02T01:00:00Z"

	eClassUser := eClassStable.Clone()
	eClassUser.Pinned = true
	eClassUser.User = &entry.UserEdit{Text: "always use release checklists", At: "2026-11-05T01:00:00Z"}
	eClassUser.Updated = "2026-11-05T01:00:00Z"

	// Orphan uncommitted weekly event (mutating status to dormant, must be separated out!).
	eClassOrphan := eClassStable.Clone()
	eClassOrphan.Status = entry.Dormant
	eClassOrphan.StatusAt = "2026-11-08T01:05:00Z"
	eClassOrphan.Updated = "2026-11-08T01:05:00Z"

	mustJSON := func(v any) []byte {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	validV1 := []entry.Event{
		{At: "2026-10-05T01:00:00Z", Run: "daily-2026-10-05", Kind: entry.EvCreate, Entry: eClass.ID, Data: mustJSON(eClass)},
		{At: "2026-10-05T01:00:01Z", Run: "daily-2026-10-05", Kind: entry.EvObserve, Entry: eAct.ID, Data: mustJSON(eAct)},
		{At: "2026-10-18T01:05:00Z", Run: "weekly-2026-W42", Kind: entry.EvFile, Entry: eAct.ID, Other: eClass.ID, Data: mustJSON(eAct2)},
		{At: "2026-10-18T01:05:00Z", Run: "weekly-2026-W42", Kind: entry.EvFile, Entry: eClass.ID, Other: eAct.ID, Detail: "member", Data: mustJSON(eClassFiled)},
		{At: "2026-11-02T01:00:00Z", Run: "daily-2026-11-02", Kind: entry.EvStatus, Entry: eClass.ID, From: "candidate", To: "stable", Data: mustJSON(eClassStable)},
		{At: "2026-11-05T01:00:00Z", Run: "", Kind: entry.EvUser, Entry: eClass.ID, Detail: "pin", Data: mustJSON(eClassUser)},
		{At: "2026-11-06T01:00:00Z", Run: "daily-2026-11-06", Kind: entry.EvExport, Entry: eClass.ID, Detail: "exit_a"},
	}
	orphanV1 := []entry.Event{
		{At: "2026-11-08T01:05:00Z", Run: "weekly-2026-W45", Kind: entry.EvStatus, Entry: eClass.ID, From: "stable", To: "dormant", Data: mustJSON(eClassOrphan)},
		{At: "2026-11-09T01:05:00Z", Run: "weekly-2026-W44-aborted", Kind: entry.EvStatus, Entry: eClass.ID, From: "dormant", To: "stable", Data: mustJSON(eClassStable)},
	}
	allV1 := append(append([]entry.Event{}, validV1...), orphanV1...)

	var buf strings.Builder
	for _, ev := range allV1 {
		b, _ := json.Marshal(ev)
		buf.Write(b)
		buf.WriteByte('\n')
	}
	evPath := filepath.Join(dir, "events.jsonl")
	if err := os.WriteFile(evPath, []byte(buf.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	wantEntries, err := curate.ReplayEntries(validV1)
	if err != nil {
		t.Fatal(err)
	}

	// Dry run must leave files untouched.
	dryRep, err := compactEvents(dir, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if dryRep.OrigLines != len(allV1) || dryRep.ValidLines != len(validV1) || dryRep.OrphanLines != len(orphanV1) || !dryRep.Verified {
		t.Fatalf("unexpected dry report: %+v", dryRep)
	}
	if _, err := os.Stat(filepath.Join(dir, "backups")); err == nil {
		t.Fatal("dry run should not create backups dir")
	}

	// Real compaction.
	rep, err := compactEvents(dir, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Verified || rep.ValidLines != len(validV1) || rep.OrphanLines != len(orphanV1) || rep.ArchiveSegments != 1 || rep.ActiveLines != 3 {
		t.Fatalf("unexpected compact report: %+v", rep)
	}

	// Verify backup + SHA256SUMS + orphan archive.
	sumsRaw, err := os.ReadFile(filepath.Join(rep.BackupDir, "SHA256SUMS"))
	if err != nil {
		t.Fatal(err)
	}
	origSum := sha256.Sum256([]byte(buf.String()))
	if !strings.Contains(string(sumsRaw), hex.EncodeToString(origSum[:])) {
		t.Fatalf("SHA256SUMS missing original events.jsonl hash: %s", sumsRaw)
	}
	if rep.OrphanArchive == "" {
		t.Fatal("expected orphan-weekly-events.jsonl.gz to be created")
	}
	orf, err := os.Open(rep.OrphanArchive)
	if err != nil {
		t.Fatal(err)
	}
	gzr, err := gzip.NewReader(orf)
	if err != nil {
		t.Fatal(err)
	}
	orphanLines := 0
	sc := bufio.NewScanner(gzr)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) != "" {
			orphanLines++
		}
	}
	_ = gzr.Close()
	_ = orf.Close()
	if orphanLines != len(orphanV1) {
		t.Fatalf("orphan archive lines=%d, want %d", orphanLines, len(orphanV1))
	}

	// Verify all compacted events (archived + active) are v2 with zero Data and replay losslessly.
	reSt := &store.Store{Dir: dir, Now: time.Now}
	evs, err := reSt.Events()
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != len(validV1) {
		t.Fatalf("compacted stream len=%d, want %d", len(evs), len(validV1))
	}
	for _, ev := range evs {
		if ev.V != entry.EventVersionV2 || len(ev.Data) != 0 {
			t.Fatalf("compacted event is not clean v2: %+v", ev)
		}
	}
	gotEntries, err := curate.ReplayEventsFrom(reSt.StreamEvents)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotEntries, wantEntries) {
		for id, want := range wantEntries {
			if !reflect.DeepEqual(gotEntries[id], want) {
				gx, _ := json.Marshal(gotEntries[id])
				wx, _ := json.Marshal(want)
				t.Errorf("replay mismatch on %s:\ngot:  %s\nwant: %s", id, gx, wx)
			}
		}
	}

	// Running compactEvents a second time on the already-compacted archive+active layout must be idempotent.
	rep2, err := compactEvents(dir, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if !rep2.Verified || rep2.ValidLines != len(validV1) || rep2.OrphanLines != 0 || rep2.ArchiveSegments != 1 {
		t.Fatalf("second compactEvents was not idempotent: %+v", rep2)
	}
	gotEntries2, err := curate.ReplayEventsFrom(reSt.StreamEvents)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotEntries2, wantEntries) {
		t.Fatal("replay diverged after second idempotent compactEvents")
	}
}

func TestCompactStateLosslessRoundTrip(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Lock()
	st.S.ActiveDays = []string{"2026-07-01", "2026-10-01", "2026-11-30"}
	st.S.Entries["e-live-1"] = &entry.Entry{
		ID: "e-live-1", Facet: entry.Judgement, Grain: entry.Class, Status: entry.Stable,
		Text: "keep deploys small and reversible", Last: "2026-11-29", Updated: "2026-11-29T00:00:00Z",
	}
	st.S.Entries["e-cold-merged"] = &entry.Entry{
		ID: "e-cold-merged", Facet: entry.Judgement, Grain: entry.Class, Status: entry.Retired,
		MergedInto: "e-live-1", Text: "old merged wording", Last: "2026-08-01", Updated: "2026-08-01T00:00:00Z",
	}
	for i := 0; i < 35; i++ {
		st.S.Runs = append(st.S.Runs, &store.Run{
			ID:     fmt.Sprintf("daily-%02d", i+1),
			Kind:   "daily",
			Period: "2026-10-01",
			Report: fmt.Sprintf("synthetic report %d: %s", i+1, strings.Repeat("details ", 40)),
		})
	}
	st.S.Done["d-1"] = &store.Done{Key: "d-1", Step: "daily", Chat: "chats/team-a", Day: "2026-10-01", Shown: []int{1, 2, 3, 4}}
	st.S.Digests["dg-old"] = &store.Digest{Key: "dg-old", Chat: "chats/team-a", Day: "2026-08-10"}
	st.S.LegacyMemory = json.RawMessage(`{"entries":{"legacy-1":{"id":"legacy-1"}}}`)
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	st.Unlock()

	dryRep, err := compactState(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	if !dryRep.LiveEntriesHashMatch || dryRep.LiveEntriesBefore != 1 || dryRep.Tiering.ColdEntriesArchived != 1 {
		t.Fatalf("unexpected dry compact-state report: %+v", dryRep)
	}

	rep, err := compactState(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.LiveEntriesHashMatch || rep.LiveEntriesBefore != 1 || rep.LiveEntriesAfter != 1 ||
		rep.RunsBefore != 35 || rep.RunsAfter != 35 || rep.NewBytes >= rep.OrigBytes {
		t.Fatalf("unexpected compact-state report: %+v", rep)
	}
	if _, err := os.Stat(filepath.Join(rep.BackupDir, "SHA256SUMS")); err != nil {
		t.Fatalf("missing backup SHA256SUMS: %v", err)
	}

	reopened, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.S.Entries["e-live-1"] == nil || reopened.S.Entries["e-cold-merged"] != nil {
		t.Fatalf("unexpected reopened entries: live=%v cold=%v", reopened.S.Entries["e-live-1"] != nil, reopened.S.Entries["e-cold-merged"] != nil)
	}
	if got := reopened.RunReport(reopened.S.Runs[0]); !strings.Contains(got, "synthetic report 1") {
		t.Fatalf("archived run report unreadable after compact-state: %q", got)
	}
}

func TestLedgerMapReadOnlyEntriesCoW(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Lock()
	st.S.Entries["e-rule-1"] = &entry.Entry{
		ID:       "e-rule-1",
		Facet:    entry.Interaction,
		Grain:    entry.Class,
		Type:     "correction",
		Origin:   entry.SelfReport,
		Status:   entry.Stable,
		Count:    2,
		Text:     "always run database migration dry-run before applying schema changes",
		Domain:   entry.Work,
		First:    "2026-11-20",
		Last:     "2026-11-28",
		Updated:  "2026-11-28T00:00:00Z",
		Evidence: []entry.Evidence{{Source: entry.SrcChat, Ref: "chats/team-1", Day: "2026-11-28", Quote: "run dry-run first"}},
	}
	snap := st.ReadProjection(time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC))
	st.Unlock()

	ls := ledger.NewState()
	res, err := ledger.Map(context.Background(), snap, ls, ledger.MapOptions{
		AsOfDay:         "2026-11-29",
		Force:           true,
		ReadOnlyEntries: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if snap.Entries["e-rule-1"].LedgerRef != "" {
		t.Fatalf("ReadOnlyEntries=true mutated snapshot entry in place: %q", snap.Entries["e-rule-1"].LedgerRef)
	}
	if len(res.LinkedRefs) == 0 {
		t.Fatal("expected deterministic offline ledger.Map to return LinkedRefs")
	}

	// Sync back via CoW MutateEntry and confirm snapshot entry stays untouched while live store updates.
	st.Lock()
	for id, ref := range res.LinkedRefs {
		if live := st.MutateEntry(id); live != nil {
			live.LedgerRef = ref
		}
	}
	st.Unlock()

	if snap.Entries["e-rule-1"].LedgerRef != "" {
		t.Fatal("CoW MutateEntry mutated previously published snapshot")
	}
	if st.S.Entries["e-rule-1"].LedgerRef == "" {
		t.Fatal("live store entry did not receive LinkedRef")
	}
}
