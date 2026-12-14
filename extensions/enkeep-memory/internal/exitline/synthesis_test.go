package exitline

import (
	"fmt"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
)

func TestEntryAllowedInSynthesisUsesCheckFoldNoSendWithoutFoldCache(t *testing.T) {
	rc := NewClaimsReadCache(64)
	defer rc.Clear()

	// 1. Live unrestricted entry -> allowed, populates readings cache only (zero fold cache entries).
	eLive := &entry.Entry{
		ID:     "synth-s-live",
		Text:   "Keep weekly status notes brief",
		Facet:  entry.Workflow,
		Kind:   entry.KindRule,
		Grain:  entry.Action,
		Origin: entry.Behavior,
		Status: entry.Stable,
		First:  "2026-12-01",
		Last:   "2026-12-10",
		Count:  1,
	}
	src := &ClaimsSource{
		Mode:      ClaimsReadOn,
		ReadCache: rc,
	}
	ok, reason := EntryAllowedInSynthesis(src, eLive, settle.ClaimsContext{}, "2026-12-15")
	if !ok || reason != "" {
		t.Fatalf("live entry = (%v, %q), want (true, \"\")", ok, reason)
	}
	readings, folds := rc.Len()
	if readings == 0 || folds != 0 {
		t.Fatalf("ReadCache after EntryAllowedInSynthesis: readings=%d folds=%d, want readings>0 folds=0", readings, folds)
	}

	// 2. Entry excluded everywhere -> blocked with FoldNoSendExcludedEverywhere.
	eExclAll := &entry.Entry{
		ID:     "synth-s-excl-all",
		Text:   "Synthetic globally excluded preference",
		Facet:  entry.Workflow,
		Kind:   entry.KindRule,
		Grain:  entry.Action,
		Origin: entry.Behavior,
		Status: entry.Stable,
		First:  "2026-12-01",
		Last:   "2026-12-10",
		Count:  1,
	}
	exclAllEv := settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
		At:        "2026-12-11T00:00:00Z",
		Type:      settle.ApplicabilityNotHere,
		Group:     eExclAll.ID,
		Dimension: settle.CorrectionDimensionPlace,
		All:       true,
		By:        settle.ApplicabilityByUser,
		Basis:     settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: "S1", Ref: "chats/synth-ea-1", Day: "2026-12-11", N: 1},
	})
	srcExclAll := &ClaimsSource{
		Mode:              ClaimsReadOn,
		Corrections:       []settle.ApplicabilityLogEvent{exclAllEv},
		CorrectionsLoaded: true,
	}
	ok, reason = EntryAllowedInSynthesis(srcExclAll, eExclAll, settle.ClaimsContext{}, "2026-12-15")
	if ok || reason != settle.FoldNoSendExcludedEverywhere {
		t.Fatalf("excluded-everywhere entry = (%v, %q), want (false, %q)", ok, reason, settle.FoldNoSendExcludedEverywhere)
	}

	// 3. Entry with >32 user exclusions -> blocked with FoldNoSendUserExclusionsOver32.
	eOver32 := &entry.Entry{
		ID:     "synth-s-over32",
		Text:   "Synthetic over-32 exclusions rule",
		Facet:  entry.Workflow,
		Kind:   entry.KindRule,
		Grain:  entry.Action,
		Origin: entry.Behavior,
		Status: entry.Stable,
		First:  "2026-12-01",
		Last:   "2026-12-10",
		Count:  1,
	}
	over32 := make([]settle.ApplicabilityLogEvent, 0, 33)
	for i := 0; i < 33; i++ {
		p := settle.Place{System: settle.SystemPersona, Project: fmt.Sprintf("project-synth-%02d", i)}
		over32 = append(over32, settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
			At:        fmt.Sprintf("2026-12-11T00:%02d:00Z", i),
			Type:      settle.ApplicabilityNotHere,
			Group:     eOver32.ID,
			Dimension: settle.CorrectionDimensionPlace,
			Place:     &p,
			By:        settle.ApplicabilityByUser,
			Basis:     settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: "S1", Ref: fmt.Sprintf("chats/synth-u33-%02d", i), Day: "2026-12-11", N: i + 1},
		}))
	}
	srcOver32 := &ClaimsSource{
		Mode:              ClaimsReadOn,
		Corrections:       over32,
		CorrectionsLoaded: true,
	}
	ok, reason = EntryAllowedInSynthesis(srcOver32, eOver32, settle.ClaimsContext{}, "2026-12-15")
	if ok || reason != settle.FoldNoSendUserExclusionsOver32 {
		t.Fatalf("over-32 exclusions entry = (%v, %q), want (false, %q)", ok, reason, settle.FoldNoSendUserExclusionsOver32)
	}
}

func TestColdClaimMemberAllowedInSynthesis_UnstatedPersonFactParity(t *testing.T) {
	// Unstated core-profile leaf entry (no Claims groups, no Evidence, PersonFact=true)
	// vs its ColdClaimMember projection must produce identical synthesis decisions
	// across no-correction, partial place-exclusion, and global exclusion cases.
	hotLeaf := &entry.Entry{
		ID:          "synth-pf-leaf",
		Text:        "Synthetic core profile leaf note",
		Facet:       entry.Persona,
		Grain:       entry.Action,
		MemoryClass: entry.ClassCoreProfile,
		Origin:      entry.Behavior,
		Status:      entry.Stable,
		First:       "2026-12-01",
		Last:        "2026-12-10",
		Count:       1,
	}
	coldLeaf := &entry.ColdClaimMember{
		ID:         hotLeaf.ID,
		PersonFact: true,
	}

	// Non-person unstated leaf for contrast.
	hotPlain := &entry.Entry{
		ID:     "synth-plain-leaf",
		Text:   "Synthetic workflow leaf note",
		Facet:  entry.Workflow,
		Grain:  entry.Action,
		Origin: entry.Behavior,
		Status: entry.Stable,
		First:  "2026-12-01",
		Last:   "2026-12-10",
		Count:  1,
	}
	coldPlain := &entry.ColdClaimMember{
		ID:         hotPlain.ID,
		PersonFact: false,
	}

	makePlaceNotHere := func(groupID string) settle.ApplicabilityLogEvent {
		return settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
			At:        "2026-12-11T00:00:00Z",
			Type:      settle.ApplicabilityNotHere,
			Group:     groupID,
			Dimension: settle.CorrectionDimensionPlace,
			Place:     &settle.Place{System: settle.SystemPersona, Project: "project-orchard"},
			By:        settle.ApplicabilityByUser,
			Basis:     settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: "S1", Ref: "chats/synth-pf-1", Day: "2026-12-11", N: 1},
		})
	}
	makeAllNotHere := func(groupID string) settle.ApplicabilityLogEvent {
		return settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
			At:        "2026-12-11T00:01:00Z",
			Type:      settle.ApplicabilityNotHere,
			Group:     groupID,
			Dimension: settle.CorrectionDimensionPlace,
			All:       true,
			By:        settle.ApplicabilityByUser,
			Basis:     settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: "S1", Ref: "chats/synth-pf-2", Day: "2026-12-11", N: 1},
		})
	}

	cases := []struct {
		name  string
		hot   *entry.Entry
		cold  *entry.ColdClaimMember
		corrs []settle.ApplicabilityLogEvent
	}{
		{name: "person_fact_clean", hot: hotLeaf, cold: coldLeaf},
		{name: "person_fact_partial_place_excl", hot: hotLeaf, cold: coldLeaf, corrs: []settle.ApplicabilityLogEvent{makePlaceNotHere(hotLeaf.ID)}},
		{name: "person_fact_all_excl", hot: hotLeaf, cold: coldLeaf, corrs: []settle.ApplicabilityLogEvent{makeAllNotHere(hotLeaf.ID)}},
		{name: "plain_clean", hot: hotPlain, cold: coldPlain},
		{name: "plain_partial_place_excl", hot: hotPlain, cold: coldPlain, corrs: []settle.ApplicabilityLogEvent{makePlaceNotHere(hotPlain.ID)}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := &ClaimsSource{
				Mode:              ClaimsReadOn,
				Corrections:       tc.corrs,
				CorrectionIndex:   settle.NewApplicabilityCorrectionIndex(tc.corrs),
				CorrectionsLoaded: true,
				KnownProjects:     []string{"project-orchard"},
			}
			hotOK, hotReason := EntryAllowedInSynthesis(src, tc.hot, settle.ClaimsContext{}, "2026-12-15")
			coldOK, coldReason := ColdClaimMemberAllowedInSynthesis(src, tc.cold, settle.ClaimsContext{}, "2026-12-15")
			if coldOK != hotOK || coldReason != hotReason {
				t.Fatalf("%s: ColdClaimMemberAllowedInSynthesis=(%v,%q) != EntryAllowedInSynthesis=(%v,%q)",
					tc.name, coldOK, coldReason, hotOK, hotReason)
			}
		})
	}

	// Verify the underlying synthetic unstated group actually carries PersonFact=true
	// (base place unlimited) for the cold person-fact leaf.
	member, ok := settle.BuildColdClaimMemberWithHotLookup(coldLeaf, nil, nil, nil, entry.ClaimBirthChannel)
	if !ok {
		t.Fatal("expected BuildColdClaimMemberWithHotLookup to succeed")
	}
	reading := settle.ReadClaimsMembers([]settle.ClaimsMember{member}, settle.ClaimsContext{ID: coldLeaf.ID, PersonFact: coldLeaf.PersonFact})
	if len(reading.Groups) != 1 || !reading.Groups[0].Input.PersonFact || reading.Groups[0].App.Place.Value != settle.TriUnlimited {
		t.Fatalf("expected unstated person-fact cold leaf to produce PersonFact=true unlimited place, got %+v", reading.Groups)
	}
}
