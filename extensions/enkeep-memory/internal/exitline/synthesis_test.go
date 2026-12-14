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
