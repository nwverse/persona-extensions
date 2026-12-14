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
	srcExclAll := &ClaimsSource{
		Mode: ClaimsReadOn,
		Corrections: func(id string) []settle.ClaimsCorrection {
			if id != eExclAll.ID {
				return nil
			}
			return []settle.ClaimsCorrection{{
				Event: settle.ApplicabilityCorrection{
					ID:   "synth-ea-1",
					At:   "2026-12-11T00:00:00Z",
					Type: settle.ApplicabilityNotHere,
					All:  true,
				},
			}}
		},
	}
	ok, reason = EntryAllowedInSynthesis(srcExclAll, eExclAll, settle.ClaimsContext{}, "2026-12-15")
	if ok || reason != settle.FoldNoSendExcludedEverywhere {
		t.Fatalf("excluded-everywhere entry = (%v, %q), want (false, %q)", ok, reason, settle.FoldNoSendExcludedEverywhere)
	}

	// 3. Entry with >32 user exclusions -> blocked with FoldNoSendUserExclusionsOver32.
	var over32 []settle.ClaimsCorrection
	for i := 0; i < 33; i++ {
		p := settle.Place{System: settle.SystemPersona, Project: fmt.Sprintf("project-synth-%02d", i)}
		over32 = append(over32, settle.ClaimsCorrection{
			Event: settle.ApplicabilityCorrection{
				ID:    fmt.Sprintf("synth-u33-%02d", i),
				At:    fmt.Sprintf("2026-12-11T00:%02d:00Z", i),
				Type:  settle.ApplicabilityNotHere,
				Place: &p,
			},
		})
	}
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
	srcOver32 := &ClaimsSource{
		Mode: ClaimsReadOn,
		Corrections: func(id string) []settle.ClaimsCorrection {
			if id == eOver32.ID {
				return over32
			}
			return nil
		},
	}
	ok, reason = EntryAllowedInSynthesis(srcOver32, eOver32, settle.ClaimsContext{}, "2026-12-15")
	if ok || reason != settle.FoldNoSendUserExclusionsOver32 {
		t.Fatalf("over-32 exclusions entry = (%v, %q), want (false, %q)", ok, reason, settle.FoldNoSendUserExclusionsOver32)
	}
}
