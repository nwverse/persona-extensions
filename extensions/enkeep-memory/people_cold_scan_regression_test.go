package main

import (
	"context"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/people"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona/sdk/go/wire"
)

func TestPeoplePortraitExportAndPoolBuildZeroColdScan(t *testing.T) {
	t.Cleanup(memsrc.ClearPagePoolCache)
	asOf := "2026-12-14"
	dir := t.TempDir()

	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Lock()
	st.S.ActiveDays = []string{asOf}
	st.S.Switches = map[string]entry.SwitchSetting{
		entry.K14People:   {Value: "on"},
		entry.K15Inferred: {Value: "on"},
	}

	pOak := "person:oak_gardener"
	pMaple := "person:maple_baker"
	pCedar := "person:cedar_potter"
	st.S.Contacts[pOak] = &entry.Contact{
		Person: pOak, Name: "Oak Gardener", PortraitTier: entry.PortraitTierFocus,
		Ties: map[string]int{people.TieDM: 8}, Score: 40, First: "2026-07-01", Last: asOf,
	}
	st.S.Contacts[pMaple] = &entry.Contact{
		Person: pMaple, Name: "Maple Baker", PortraitTier: entry.PortraitTierFocus,
		Ties: map[string]int{people.TieDM: 7}, Score: 35, First: "2026-07-01", Last: asOf,
	}
	st.S.Contacts[pCedar] = &entry.Contact{
		Person: pCedar, Name: "Cedar Potter", PortraitTier: entry.PortraitTierFocus,
		Ties: map[string]int{people.TieDM: 6}, Score: 30, First: "2026-07-01", Last: asOf,
	}

	// Cold person leaf entries (archived into cold/entries + cold/person_index).
	st.S.Entries["oak-cold-fact-ok"] = &entry.Entry{
		ID: "oak-cold-fact-ok", Facet: entry.People, Grain: entry.Action,
		Person: pOak, Part: entry.PartFact, Type: "habit",
		Text:   "Oak Gardener tends the greenhouse seedlings every morning",
		Origin: entry.Behavior, Status: entry.Dormant,
		First: "2026-07-10", Last: "2026-07-12", Count: 2,
		Evidence: []entry.Evidence{{Day: "2026-07-10", Ref: "chat:garden", Who: entry.WhoSelf, Quote: "Oak tends seedlings early."}},
	}
	st.S.Entries["maple-cold-fact-ok"] = &entry.Entry{
		ID: "maple-cold-fact-ok", Facet: entry.People, Grain: entry.Action,
		Person: pMaple, Part: entry.PartFact, Type: "habit",
		Text:   "Maple Baker tests sourdough hydration on weekends",
		Origin: entry.Behavior, Status: entry.Dormant,
		First: "2026-07-11", Last: "2026-07-13", Count: 2,
		Evidence: []entry.Evidence{{Day: "2026-07-11", Ref: "chat:bakery", Who: entry.WhoSelf, Quote: "Maple tests sourdough on weekends."}},
	}
	st.S.Entries["maple-cold-fact-blocked"] = &entry.Entry{
		ID: "maple-cold-fact-blocked", Facet: entry.People, Grain: entry.Action,
		Person: pMaple, Part: entry.PartFact, Type: "habit",
		Text:   "Maple Baker shared an excluded temporary oven note",
		Origin: entry.Behavior, Status: entry.Dormant,
		First: "2026-07-12", Last: "2026-07-14", Count: 1,
		Evidence: []entry.Evidence{{Day: "2026-07-12", Ref: "chat:bakery", Who: entry.WhoSelf, Quote: "Temporary oven note."}},
	}

	// Cold non-person entries (NOT in person_index; resolved via MemberSummary.ColdClaims).
	st.S.Entries["shared-cold-note-ok"] = &entry.Entry{
		ID: "shared-cold-note-ok", Facet: entry.Workflow, Kind: entry.KindRule, Grain: entry.Action,
		Text:   "Archived greenhouse watering checklist",
		Origin: entry.Behavior, Status: entry.Dormant,
		First: "2026-07-05", Last: "2026-07-06", Count: 1,
		Evidence: []entry.Evidence{{Day: "2026-07-05", Ref: "chat:garden", Who: entry.WhoSelf, Quote: "Greenhouse watering checklist."}},
	}
	st.S.Entries["cedar-cold-nonperson-blocked"] = &entry.Entry{
		ID: "cedar-cold-nonperson-blocked", Facet: entry.Workflow, Kind: entry.KindRule, Grain: entry.Action,
		Text:   "Archived kiln schedule excluded everywhere",
		Origin: entry.Behavior, Status: entry.Dormant,
		First: "2026-07-05", Last: "2026-07-06", Count: 1,
		Evidence: []entry.Evidence{{Day: "2026-07-05", Ref: "chat:kiln", Who: entry.WhoSelf, Quote: "Excluded kiln schedule."}},
	}

	// Hot people containers referencing cold entries.
	st.S.Entries["oak-hot-class"] = &entry.Entry{
		ID: "oak-hot-class", Facet: entry.People, Grain: entry.Class,
		Person: pOak, Part: entry.PartFact, Type: "habit",
		Text:    "Oak Gardener maintains a consistent morning greenhouse routine",
		Members: []string{"oak-cold-fact-ok", "shared-cold-note-ok"},
		Origin:  entry.Behavior, Status: entry.Stable,
		First: "2026-07-10", Last: asOf, Count: 3,
	}
	st.S.Entries["oak-summary"] = &entry.Entry{
		ID: "oak-summary", Facet: entry.People, Grain: entry.Abstract,
		Person: pOak, Part: people.PartPortraitSummary, Type: "portrait_summary",
		Text:    "Oak Gardener focuses on reliable greenhouse seedling care (for reference only).",
		Members: []string{"oak-cold-fact-ok", "shared-cold-note-ok"},
		Inferred: true, Origin: entry.Behavior, Status: entry.Stable,
		First: "2026-07-10", Last: asOf, Count: 2,
	}
	st.S.Entries["oak-advice"] = &entry.Entry{
		ID: "oak-advice", Facet: entry.People, Grain: entry.Class,
		Person: pOak, Part: people.PartAdvice, Type: "communication",
		Text:     "Share greenhouse supply lists with Oak Gardener before noon.",
		Inferred: true, Origin: entry.Behavior, Status: entry.Stable,
		First: "2026-07-10", Last: asOf, Count: 1,
	}

	st.S.Entries["maple-summary-members"] = &entry.Entry{
		ID: "maple-summary-members", Facet: entry.People, Grain: entry.Abstract,
		Person: pMaple, Part: people.PartPortraitSummary, Type: "portrait_summary",
		Text:    "Maple Baker summary referencing an excluded oven note (for reference only).",
		Members: []string{"maple-cold-fact-blocked"},
		Inferred: true, Origin: entry.Behavior, Status: entry.Stable,
		First: "2026-07-12", Last: asOf, Count: 1,
	}
	st.S.Entries["maple-advice-fallback"] = &entry.Entry{
		ID: "maple-advice-fallback", Facet: entry.People, Grain: entry.Class,
		Person: pMaple, Part: people.PartAdvice, Type: "communication",
		Text:     "Fallback advice for Maple Baker without explicit members.",
		Inferred: true, Origin: entry.Behavior, Status: entry.Stable,
		First: "2026-07-12", Last: asOf, Count: 1,
	}

	st.S.Entries["cedar-hot-fact"] = &entry.Entry{
		ID: "cedar-hot-fact", Facet: entry.People, Grain: entry.Class,
		Person: pCedar, Part: entry.PartFact, Type: "habit",
		Text:   "Cedar Potter fires stoneware mugs on Thursdays",
		Origin: entry.Behavior, Status: entry.Stable,
		First: "2026-08-01", Last: asOf, Count: 2,
		Evidence: []entry.Evidence{{Day: "2026-08-01", Ref: "chat:kiln", Who: entry.WhoSelf, Quote: "Cedar fires mugs on Thursdays."}},
	}
	st.S.Entries["cedar-summary-cold-blocked"] = &entry.Entry{
		ID: "cedar-summary-cold-blocked", Facet: entry.People, Grain: entry.Abstract,
		Person: pCedar, Part: people.PartPortraitSummary, Type: "portrait_summary",
		Text:    "Cedar Potter summary backed by an excluded non-person cold member (for reference only).",
		Members: []string{"cedar-cold-nonperson-blocked"},
		Inferred: true, Origin: entry.Behavior, Status: entry.Stable,
		First: "2026-08-01", Last: asOf, Count: 1,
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

	// Append user-grade exclusions for the two blocked cold entries.
	ev1 := settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
		At:        "2026-12-10T10:00:00Z",
		Type:      settle.ApplicabilityNotHere,
		Group:     "maple-cold-fact-blocked",
		Dimension: settle.CorrectionDimensionPlace,
		All:       true,
		By:        settle.ApplicabilityByUser,
		Basis:     settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: "S1", Ref: "main:1", Day: "2026-12-10", N: 1},
	})
	ev2 := settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
		At:        "2026-12-10T10:01:00Z",
		Type:      settle.ApplicabilityNotHere,
		Group:     "cedar-cold-nonperson-blocked",
		Dimension: settle.CorrectionDimensionPlace,
		All:       true,
		By:        settle.ApplicabilityByUser,
		Basis:     settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: "S1", Ref: "main:2", Day: "2026-12-10", N: 1},
	})
	if _, _, err := store.AppendApplicabilityCorrections(dir, []settle.ApplicabilityLogEvent{ev1, ev2}); err != nil {
		t.Fatalf("AppendApplicabilityCorrections: %v", err)
	}

	// Reopen tiered store (cold entries on disk, ColdClaims ready on hot containers).
	tiered, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer tiered.Close()
	if !tiered.S.HasColdStore() {
		t.Fatal("expected cold store after Retier")
	}
	for _, cid := range []string{"oak-cold-fact-ok", "maple-cold-fact-ok", "maple-cold-fact-blocked", "shared-cold-note-ok", "cedar-cold-nonperson-blocked"} {
		if tiered.S.Entries[cid] != nil {
			t.Fatalf("expected %s to be tiered cold", cid)
		}
	}
	for _, hid := range []string{"oak-hot-class", "oak-summary", "maple-summary-members", "cedar-summary-cold-blocked"} {
		e := tiered.S.Entries[hid]
		if e == nil || !e.MemberSummary.ColdClaimsReady() {
			t.Fatalf("expected %s to remain hot with ColdClaimsReady()=true", hid)
		}
	}

	// 1. Direct ExportPersonPortraitsWithIndex path with ColdScanHook + ColdLookupHook == 0.
	var scans, lookups atomic.Int64
	tiered.S.ColdScanHook = func() { scans.Add(1) }
	tiered.S.ColdLookupHook = func(string) { lookups.Add(1) }

	tieredClaims := buildSharedClaimsInput(tiered.S, dir, curate.ClaimsReadOn, nil, nil, false)
	cleanupTiered := attachScopedClaimsCaches(tiered.S, &tieredClaims)
	var tieredAudit people.ClaimsFilterAudit
	tieredPortraits := exportPersonPortraitsFromStateWithClaims(tiered.S, asOf, people.DefaultFocusLimit, "en", true, tieredClaims, &tieredAudit)
	cleanupTiered()

	if got := scans.Load(); got != 0 {
		t.Fatalf("ExportPersonPortraitsWithIndex triggered %d ColdScanHook calls, want 0", got)
	}
	if got := lookups.Load(); got != 0 {
		t.Fatalf("ExportPersonPortraitsWithIndex triggered %d ColdLookupHook calls, want 0", got)
	}

	// 2. Full online memoryPageCtx build (person portraits + standing + wire + unified recall) == 0 cold scans.
	a := &app{
		c: &curate.Curator{
			St: tiered,
			Cfg: curate.Config{
				ClaimsRead:        curate.ClaimsReadOn,
				StandingProfile:   memsrc.StandingProfileApplicability,
				WireApplicability: true,
				ResidentBytes:     memsrc.ApplicabilityMaxResidentBytes,
			},
			Live: &curate.Live{},
		},
		dataDir: dir,
	}
	a.setHubCapabilities([]string{
		wire.HubCapabilityMemoryApplicability,
		wire.HubCapabilityMemoryApplicabilityReincluded,
	})
	a.c.Publish()
	snap := a.c.Live.Snapshot()
	if snap == nil || snap.State == nil {
		t.Fatal("expected published snapshot")
	}
	snap.State.ColdScanHook = func() { scans.Add(1) }
	snap.State.ColdLookupHook = func(string) { lookups.Add(1) }

	res, _, err := a.memoryPageCtx(context.Background(), memsrc.Params{
		Contribution:  memorySourceID,
		Limit:         200,
		ResidentBytes: memsrc.ApplicabilityMaxResidentBytes,
		AsOfDay:       asOf,
	})
	if err != nil {
		t.Fatalf("memoryPageCtx failed: %v", err)
	}
	if len(res.Entries) == 0 {
		t.Fatal("expected non-empty memory.entries result")
	}
	if got := scans.Load(); got != 0 {
		t.Fatalf("online memoryPageCtx with cold person entries triggered %d ColdScanHook calls, want 0", got)
	}
	if got := lookups.Load(); got != 0 {
		t.Fatalf("online memoryPageCtx with cold person entries triggered %d ColdLookupHook calls, want 0", got)
	}

	// 3. Compare tiered portraits + audit against fully rehydrated (all-hot) reference state.
	if err := tiered.Close(); err != nil {
		t.Fatal(err)
	}
	rehydrated, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer rehydrated.Close()
	rehydrated.Lock()
	rel, err := rehydrated.AcquireCold()
	if err != nil {
		rehydrated.Unlock()
		t.Fatalf("AcquireCold: %v", err)
	}
	hotClaims := buildSharedClaimsInput(rehydrated.S, dir, curate.ClaimsReadOn, nil, nil, false)
	var hotAudit people.ClaimsFilterAudit
	hotPortraits := exportPersonPortraitsFromStateWithClaims(rehydrated.S, asOf, people.DefaultFocusLimit, "en", true, hotClaims, &hotAudit)
	rel()
	rehydrated.Unlock()

	if !reflect.DeepEqual(tieredPortraits, hotPortraits) {
		t.Fatalf("tiered vs rehydrated PersonPortraitExport mismatch:\ntiered=%+v\nhot=%+v", tieredPortraits, hotPortraits)
	}
	if !reflect.DeepEqual(tieredAudit, hotAudit) {
		t.Fatalf("tiered vs rehydrated ClaimsFilterAudit mismatch:\ntiered=%+v\nhot=%+v", tieredAudit, hotAudit)
	}

	// Verify semantic outcomes explicitly.
	byPerson := make(map[string]entry.PersonPortraitExport, len(tieredPortraits))
	for _, p := range tieredPortraits {
		byPerson[p.Person] = p
	}
	if oak := byPerson[pOak]; oak.PortraitSummary == "" {
		t.Fatalf("expected Oak Gardener summary to emit, got %+v", oak)
	}
	if maple := byPerson[pMaple]; maple.PortraitSummary != "" {
		t.Fatalf("expected Maple Baker summary to be suppressed by excluded cold member, got %q", maple.PortraitSummary)
	}
	if cedar := byPerson[pCedar]; cedar.PortraitSummary != "" {
		t.Fatalf("expected Cedar Potter summary to be suppressed by excluded non-person ColdClaimMember, got %q", cedar.PortraitSummary)
	}
}
