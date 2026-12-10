package main

import (
	"fmt"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/overview"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func reviewAliasEvent(group, ref string) settle.ApplicabilityLogEvent {
	return settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
		At:        "2026-12-06T10:00:00Z",
		Type:      settle.ApplicabilityNotHere,
		Group:     group,
		Dimension: settle.CorrectionDimensionPlace,
		Place:     &settle.Place{System: settle.SystemPersona, Project: "project-orchard"},
		By:        settle.ApplicabilityByUser,
		Basis: settle.ApplicabilityBasis{
			Kind:   settle.BasisUserSaid,
			Source: entry.SrcAssistant,
			Ref:    ref,
			Day:    "2026-12-06",
		},
	})
}

func TestApplicabilityProfileAliasesUseRenderState(t *testing.T) {
	t.Setenv(curate.ClaimsReadEnv, "")
	t.Setenv(memsrc.StandingProfileEnv, "")
	const today = "2026-12-07"
	dir := t.TempDir()

	stH, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	backing := &entry.Entry{
		ID: "synth-guard-backing", Facet: entry.Persona, Kind: entry.KindRule,
		Status: entry.Stable, Origin: entry.SelfReport,
		Text: "Verify the valve rating before opening the greenhouse line", GuardrailExempt: true,
		Last: today,
	}
	stH.S.Entries[backing.ID] = backing
	stH.S.ActiveDays = []string{today}
	if err := stH.Save(); err != nil {
		t.Fatal(err)
	}

	ovH, err := overview.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := ovH.Update(func(s *overview.State) (bool, error) {
		s.Patterns["ov:pat1"] = &overview.Pattern{
			ID: "ov:pat1", Facet: string(entry.Persona), Kind: overview.KindPrinciple,
			Lifecycle:   overview.Core,
			Text:        "Verify the valve rating before opening the greenhouse line",
			EvidenceIDs: []string{backing.ID},
			ScenesCount: 3, SourcesCount: 3, UniqueQuotes: 3, LastEvidence: today,
		}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	p := ovH.Snapshot().Patterns["ov:pat1"]
	if got := overview.ExitID(nil, p); got != "ov:pattern:pat1" {
		t.Fatalf("nil-state exit ID = %q, want ov:pattern:pat1", got)
	}
	if got := overview.ExitID(stH.S, p); got != "ov:guardrail:pat1" {
		t.Fatalf("render-state exit ID = %q, want ov:guardrail:pat1", got)
	}

	ev := reviewAliasEvent("ov:pattern:pat1", "chats/synth-review-guard")
	if _, _, err := store.AppendApplicabilityCorrections(dir, []settle.ApplicabilityLogEvent{ev}); err != nil {
		t.Fatal(err)
	}

	a := &app{
		c:       &curate.Curator{St: stH, Cfg: curate.Config{ClaimsRead: curate.ClaimsReadOn, StandingProfile: memsrc.StandingProfileApplicability}, Live: &curate.Live{}},
		ov:      ovH,
		dataDir: dir,
	}
	a.c.Publish()
	in := a.claimsInputForState(stH.S)
	aliases := in.Source.CarrierAliases["ov:guardrail:pat1"]
	if len(aliases) != 1 || aliases[0].From != "ov:pattern:pat1" {
		t.Fatalf("aliases for rendered guardrail ID = %+v, want one from ov:pattern:pat1; all=%+v", aliases, in.Source.CarrierAliases)
	}
	corrs := in.Source.CorrectionIndex.SelectWithAliases("ov:guardrail:pat1", settle.DefaultCorrectionGroupID, in.Source.CarrierAliases)
	if len(corrs) != 1 || corrs[0].Event.ID != ev.ID {
		t.Fatalf("inherited corrections = %+v, want event %s", corrs, ev.ID)
	}
}

func TestAliasCacheHitsAcrossEquivalentShallowStateCopies(t *testing.T) {
	t.Setenv(curate.ClaimsReadEnv, "")
	t.Setenv(memsrc.StandingProfileEnv, "")
	dir := t.TempDir()
	stH, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	oldEntry := &entry.Entry{ID: "synth-merged-old", Status: entry.Retired, MergedInto: "synth-merged-new"}
	newEntry := &entry.Entry{ID: "synth-merged-new", Status: entry.Stable}
	stH.S.Entries[oldEntry.ID] = oldEntry
	stH.S.Entries[newEntry.ID] = newEntry

	ev := reviewAliasEvent(oldEntry.ID, "chats/synth-review-cache")
	if _, _, err := store.AppendApplicabilityCorrections(dir, []settle.ApplicabilityLogEvent{ev}); err != nil {
		t.Fatal(err)
	}
	a := &app{
		c:       &curate.Curator{St: stH, Cfg: curate.Config{ClaimsRead: curate.ClaimsReadOn}, Live: &curate.Live{}},
		dataDir: dir,
	}
	a.c.Publish()

	first := a.claimsInputForState(stH.S)
	if len(first.Source.CarrierAliases[newEntry.ID]) == 0 {
		t.Fatalf("entry merge produced no alias: %+v", first.Source.CarrierAliases)
	}
	builds := a.memCache.aliasBuilds
	secondSame := a.claimsInputForState(stH.S)
	if len(secondSame.Source.CarrierAliases[newEntry.ID]) == 0 {
		t.Fatalf("same input lost aliases: %+v", secondSame.Source.CarrierAliases)
	}
	if a.memCache.aliasBuilds != builds {
		t.Fatalf("same input rebuilt aliases: builds %d -> %d", builds, a.memCache.aliasBuilds)
	}
	stateCopy := *stH.S
	secondCopy := a.claimsInputForState(&stateCopy)
	if a.memCache.aliasBuilds != builds {
		t.Fatalf("equivalent shallow state copy rebuilt aliases: builds %d -> %d", builds, a.memCache.aliasBuilds)
	}
	if len(secondCopy.Source.CarrierAliases[newEntry.ID]) == 0 {
		t.Fatalf("copied state lost aliases: %+v", secondCopy.Source.CarrierAliases)
	}
}

func TestNonMergedInactiveEntriesRemainMissingGroups(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*entry.Entry)
	}{
		{name: "deleted", mutate: func(e *entry.Entry) { e.Deleted = true }},
		{name: "retired", mutate: func(e *entry.Entry) { e.Status = entry.Retired }},
		{name: "marked wrong", mutate: func(e *entry.Entry) { e.Verdicts = []entry.Verdict{{Mark: "wrong"}} }},
		{name: "expired", mutate: func(e *entry.Entry) { e.ValidTo = "2026-01-01" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := &entry.Entry{ID: "synth-inactive-entry", Status: entry.Stable}
			tc.mutate(e)
			st := &store.State{Entries: map[string]*entry.Entry{e.ID: e}}
			log := []settle.ApplicabilityLogEvent{{Group: e.ID}}
			transitions, _ := resolveCarrierTransitionsAndAliases(log, st, nil, offlineExitSources{}, settle.DefaultCorrectionGroupID)
			if tr, ok := transitions[e.ID]; ok {
				t.Fatalf("non-merged inactive entry produced transition %+v, want correction_group_missing", tr)
			}
		})
	}
}

func TestCarrierShapedGroupsDoNotScanColdTier(t *testing.T) {
	const day = "2026-12-07"
	dir := t.TempDir()
	stH, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	const coldID = "synth-review-cold-entry"
	stH.Lock()
	stH.S.ActiveDays = []string{"2026-09-01", day}
	stH.S.Entries[coldID] = &entry.Entry{
		ID: coldID, Facet: entry.Interaction, Grain: entry.Class, Kind: entry.KindRule,
		Status: entry.Dormant, Origin: entry.Behavior,
		Text:  "Verify the stored valve rating before the weekly check.",
		First: "2026-09-01", Last: "2026-09-02", Count: 2,
		Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/synth-review-cold", Day: "2026-09-02"}},
	}
	if err := stH.Retier(day); err != nil {
		stH.Unlock()
		t.Fatalf("Retier: %v", err)
	}
	stH.Unlock()

	stRe, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if stRe.S.Entries[coldID] != nil {
		t.Fatalf("fixture entry did not move to cold tier")
	}
	if got := stRe.S.ColdEntryByID(coldID); got == nil {
		t.Fatalf("cold fixture is not readable")
	}
	lookups, scans := 0, 0
	stRe.S.ColdLookupHook = func(string) { lookups++ }
	stRe.S.ColdScanHook = func() { scans++ }

	log := make([]settle.ApplicabilityLogEvent, 0, 24)
	for i := 0; i < 10; i++ {
		log = append(log, settle.ApplicabilityLogEvent{Group: fmt.Sprintf("lr-missing-review-%d", i)})
		log = append(log, settle.ApplicabilityLogEvent{Group: fmt.Sprintf("ov:pattern:missing-review-%d", i)})
	}
	log = append(log,
		settle.ApplicabilityLogEvent{Group: coldID},
		settle.ApplicabilityLogEvent{Group: "synth-review-missing-a"},
		settle.ApplicabilityLogEvent{Group: "synth-review-missing-b"},
	)
	_, _ = resolveCarrierTransitionsAndAliases(log, stRe.S, nil, offlineExitSources{}, settle.DefaultCorrectionGroupID, true)
	if scans > 1 {
		t.Fatalf("cold stream scans = %d, want at most 1", scans)
	}
	if lookups != 0 {
		t.Fatalf("single-entry cold lookups = %d, want 0 (batch only; carrier IDs skipped)", lookups)
	}
}
