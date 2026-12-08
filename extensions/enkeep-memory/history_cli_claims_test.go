package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func TestRunHistoryPurgeScrubsMixedClaimsEventsAndPeriodicSidecars(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	histOnly := &entry.Entry{
		ID:      "e-hist-only",
		Facet:   entry.Interaction,
		Grain:   entry.Action,
		Text:    "history only garden note",
		Status:  entry.Candidate,
		Origin:  entry.Behavior,
		Count:   1,
		Updated: "2026-08-01T08:00:00Z",
		Evidence: []entry.Evidence{{
			Source: entry.SrcChat,
			Ref:    "chats/old-garden",
			Day:    "2026-08-01",
			N:      1,
			Who:    entry.WhoSelf,
			Role:   "user",
			Era:    entry.EraHistory,
		}},
	}
	mixedEv := []entry.Evidence{
		{
			Source:       entry.SrcChat,
			Ref:          "chats/old-garden",
			Day:          "2026-08-01",
			N:            1,
			Who:          entry.WhoSelf,
			Role:         "user",
			SessionClass: entry.SessionDirectHuman,
			Space:        "greenhouse",
			Era:          entry.EraHistory,
		},
		{
			Source:       entry.SrcChat,
			Ref:          "chats/garden-club",
			Day:          "2026-12-01",
			N:            2,
			Who:          entry.WhoSelf,
			Role:         "user",
			SessionClass: entry.SessionDirectHuman,
			Space:        "greenhouse",
		},
	}
	mixedClaims := entry.NewClaims()
	k := entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "Greenhouse"}}, Ss: entry.ClaimStated, D: true}
	oH, err := entry.NewClaimObs(k, "", "", "chats/old-garden", "2026-08-01", true, []entry.ClaimCoord{
		{S: entry.SrcChat, Sp: "greenhouse", Cls: string(entry.SessionDirectHuman), Era: entry.EraHistory},
	})
	if err != nil {
		t.Fatal(err)
	}
	oL, err := entry.NewClaimObs(k, "", "", "chats/garden-club", "2026-12-01", false, []entry.ClaimCoord{
		{S: entry.SrcChat, Sp: "greenhouse", Cls: string(entry.SessionDirectHuman)},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = mixedClaims.Observe(oH)
	_, _ = mixedClaims.Observe(oL)
	mixedClaims.SetSeen(mixedEv)

	mixed := &entry.Entry{
		ID:       "e-mixed-garden",
		Facet:    entry.Interaction,
		Grain:    entry.Action,
		Text:     "mist ferns in the greenhouse",
		Status:   entry.Stable,
		Origin:   entry.Behavior,
		Count:    3,
		Updated:  "2026-12-01T08:00:00Z",
		Evidence: mixedEv,
		Claims:   mixedClaims,
	}

	st.Lock()
	st.S.Entries[histOnly.ID] = histOnly
	st.S.Entries[mixed.ID] = mixed
	if err := st.AppendEvents(entry.Event{
		V:     entry.EventVersionV2,
		At:    mixed.Updated,
		Kind:  entry.EvCreate,
		Entry: mixed.ID,
		Patch: entry.MarshalPatch(&entry.EventPatch{Entry: mixed}),
	}); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	if err := st.Save(); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	st.Unlock()

	// Seed periodic-evidence.jsonl and periodic-suggestions.jsonl with history-era citations and purged targets.
	evRecs := []curate.PeriodicEvidenceRecord{
		{
			ID: "pe-1", TargetID: histOnly.ID, TargetKind: "entry", SourceTier: "periodic", Pass: "curate_weekly",
			Period: "2026-W49", Day: "2026-12-06", Summary: "hist target",
			Provenance: []curate.PeriodicCitation{{EntryID: histOnly.ID, Ref: "chats/old-garden", Day: "2026-08-01", Era: entry.EraHistory}},
		},
		{
			ID: "pe-2", TargetID: mixed.ID, TargetKind: "entry", SourceTier: "periodic", Pass: "curate_weekly",
			Period: "2026-W49", Day: "2026-12-06", Summary: "mixed provenance", ProvenanceTotal: 2,
			Provenance: []curate.PeriodicCitation{
				{EntryID: mixed.ID, Ref: "chats/old-garden", Day: "2026-08-01", Era: entry.EraHistory},
				{EntryID: mixed.ID, Ref: "chats/garden-club", Day: "2026-12-01"},
			},
		},
	}
	var evLines []string
	for _, r := range evRecs {
		b, _ := json.Marshal(r)
		evLines = append(evLines, string(b))
	}
	if err := os.WriteFile(filepath.Join(dir, curate.PeriodicEvidenceFile), []byte(strings.Join(evLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sugRec := curate.PeriodicSuggestionRecord{
		ID: "ps-1", TargetID: mixed.ID, TargetKind: "entry", SourceTier: "periodic", Pass: "curate_weekly",
		Period: "2026-W49", Day: "2026-12-06", Action: "review",
		RelatedIDs: []string{histOnly.ID, "e-other"},
		Provenance: []curate.PeriodicCitation{
			{EntryID: histOnly.ID, Ref: "chats/old-garden", Day: "2026-08-01", Era: entry.EraHistory},
			{EntryID: mixed.ID, Ref: "chats/garden-club", Day: "2026-12-01"},
		},
	}
	sugRaw, _ := json.Marshal(sugRec)
	if err := os.WriteFile(filepath.Join(dir, curate.PeriodicSuggestionsFile), append(sugRaw, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	rep, err := runHistoryPurge(dir, false)
	if err != nil {
		t.Fatalf("runHistoryPurge: %v", err)
	}
	if rep.Report.PurgedEntries != 1 || rep.Report.TrimmedMixedClaims != 1 {
		t.Fatalf("unexpected purge report: %+v", rep.Report)
	}

	reopened, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.S.Entries[histOnly.ID] != nil {
		t.Fatal("all-history entry was not deleted")
	}
	gotMixed := reopened.S.Entries[mixed.ID]
	if gotMixed == nil || len(gotMixed.Evidence) != 1 || gotMixed.Count != 3 {
		t.Fatalf("unexpected mixed entry after purge: %+v", gotMixed)
	}
	if ok, why := gotMixed.Claims.ReadableFor(gotMixed.Evidence); !ok {
		t.Fatalf("mixed Claims not readable after purge: %s", why)
	}

	// Event replay must reproduce post-purge mixed.Claims byte-for-byte.
	evs, err := reopened.Events()
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := curate.ReplayEntries(evs)
	if err != nil {
		t.Fatal(err)
	}
	wantC, _ := json.Marshal(gotMixed.Claims)
	gotC, _ := json.Marshal(replayed[mixed.ID].Claims)
	if string(gotC) != string(wantC) {
		t.Fatalf("replayed mixed Claims mismatch:\ngot =%s\nwant=%s", gotC, wantC)
	}

	// Verify periodic-evidence.jsonl dropped pe-1 and stripped era=history citation from pe-2.
	peRaw, err := os.ReadFile(filepath.Join(dir, curate.PeriodicEvidenceFile))
	if err != nil {
		t.Fatal(err)
	}
	peText := string(peRaw)
	if strings.Contains(peText, "pe-1") || strings.Contains(peText, "old-garden") {
		t.Fatalf("periodic-evidence.jsonl still contains purged/history data: %s", peText)
	}
	if !strings.Contains(peText, "pe-2") || !strings.Contains(peText, "chats/garden-club") {
		t.Fatalf("periodic-evidence.jsonl lost live citation: %s", peText)
	}

	// Verify periodic-suggestions.jsonl stripped purged related ID and history citation.
	psRaw, err := os.ReadFile(filepath.Join(dir, curate.PeriodicSuggestionsFile))
	if err != nil {
		t.Fatal(err)
	}
	psText := string(psRaw)
	if strings.Contains(psText, histOnly.ID) || strings.Contains(psText, "old-garden") {
		t.Fatalf("periodic-suggestions.jsonl still contains purged/history data: %s", psText)
	}
	if !strings.Contains(psText, "chats/garden-club") {
		t.Fatalf("periodic-suggestions.jsonl lost live citation: %s", psText)
	}
}
