package exitline

import (
	"fmt"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
)

func TestSynthesizedCarrierCompactsVerboseBranchesAndPreservesExclusions(t *testing.T) {
	groups := make([]settle.ClaimGroupReading, 0, 14)
	// One unlimited group so the line has a general branch alongside scoped branches.
	groups = append(groups, settle.ClaimGroupReading{
		App: settle.Applicability{
			Place: settle.PlaceApplicability{Value: settle.TriUnlimited},
			Actor: settle.ActorApplicability{Value: settle.TriUnlimited},
			Time:  settle.TimeApplicability{Value: settle.TriUnlimited},
		},
	})
	// One explicit user exclusion branch that must never be summarized away.
	groups = append(groups, settle.ClaimGroupReading{
		App: settle.Applicability{
			Place: settle.PlaceApplicability{
				Value:           settle.TriUnlimited,
				NotApplicableAt: []settle.Place{{System: settle.SystemPersona, Project: "project-salt-marsh"}},
			},
			Actor: settle.ActorApplicability{Value: settle.TriUnlimited},
			Time:  settle.TimeApplicability{Value: settle.TriUnlimited},
		},
	})
	// Twelve distinct positive-only project branches that would otherwise bloat one line.
	for i := 0; i < 12; i++ {
		groups = append(groups, settle.ClaimGroupReading{
			App: settle.Applicability{
				Place: settle.PlaceApplicability{
					Value:     settle.TriLimited,
					LimitedTo: []settle.Place{{System: settle.SystemPersona, Project: fmt.Sprintf("project-kiln-%02d", i)}},
				},
				Actor: settle.ActorApplicability{Value: settle.TriUnlimited},
				Time:  settle.TimeApplicability{Value: settle.TriUnlimited},
			},
		})
	}
	reading := settle.ClaimsReading{ID: "lg-verbose-branches", Groups: groups}

	res := FormatLine(Item{
		ID:                   "lr-verbose-branches",
		Prefix:               "[Rule] ",
		Body:                 "Verify kiln glaze batch cards before assigning shelf numbers",
		IsSynthesizedCarrier: true,
		ProtectedCore:        false,
		Reading:              &reading,
	}, Options{Now: "2026-12-14", Lang: "en"})
	if res.Dropped {
		t.Fatalf("unexpected drop: %+v", res)
	}
	if !strings.Contains(res.Text, "not in project-salt-marsh") {
		t.Fatalf("user exclusion was lost during branch compaction: %q", res.Text)
	}
	if !strings.Contains(res.Text, "+10 more conditions") {
		t.Fatalf("expected positive branch summary (+10 more conditions), got %q", res.Text)
	}
	if strings.Contains(res.Text, "project-kiln-11") {
		t.Fatalf("omitted trailing positive branch leaked into compacted line: %q", res.Text)
	}
	if len(res.Text) >= 320 {
		t.Fatalf("compacted unified line still bloated (%d B): %q", len(res.Text), res.Text)
	}
}

func TestRenderAppliesCompactsManyPositivePlacesAndCarrierSituations(t *testing.T) {
	places := make([]settle.Place, 0, 8)
	for i := 0; i < 8; i++ {
		places = append(places, settle.Place{System: settle.SystemPersona, Project: fmt.Sprintf("orchard-%02d", i)})
	}
	reading := settle.ClaimsReading{
		ID: "lg-many-places",
		Groups: []settle.ClaimGroupReading{{
			App: settle.Applicability{
				Place: settle.PlaceApplicability{
					Value:           settle.TriLimited,
					LimitedTo:       places,
					NotApplicableAt: []settle.Place{{System: settle.SystemPersona, Project: "restricted-barn"}},
				},
				Actor: settle.ActorApplicability{Value: settle.TriUnlimited},
				Time:  settle.TimeApplicability{Value: settle.TriUnlimited},
			},
		}},
	}
	res := FormatLine(Item{
		ID:                   "lr-many-places",
		Prefix:               "[Rule] ",
		Body:                 "Inspect cedar drying racks before stacking trays",
		Situation:            "autumn harvest; winter storage; spring thaw; summer misting",
		IsSynthesizedCarrier: true,
		ProtectedCore:        false,
		Reading:              &reading,
	}, Options{Now: "2026-12-14", Lang: "en"})
	if res.Dropped {
		t.Fatalf("unexpected drop: %+v", res)
	}
	for _, want := range []string{"(8 places total)", "not in restricted-barn", "(4 situations total)"} {
		if !strings.Contains(res.Text, want) {
			t.Fatalf("compacted line missing %q: %q", want, res.Text)
		}
	}
	if strings.Contains(res.Text, "orchard-07") {
		t.Fatalf("omitted positive place leaked into compacted line: %q", res.Text)
	}
}

func TestProtectedCoreAndProhibitiveAndExceptionClausesNeverCompact(t *testing.T) {
	// 1. ProtectedCore guardrail with 8 limited places and 3-clause situation carrying
	// an explicit "unless" exception must keep every place and clause verbatim.
	places := make([]settle.Place, 0, 8)
	for i := 0; i < 8; i++ {
		places = append(places, settle.Place{System: settle.SystemPersona, Project: fmt.Sprintf("kiln-bay-%02d", i)})
	}
	reading := settle.ClaimsReading{
		ID: "lg-protected-full",
		Groups: []settle.ClaimGroupReading{{
			App: settle.Applicability{
				Place: settle.PlaceApplicability{Value: settle.TriLimited, LimitedTo: places},
				Actor: settle.ActorApplicability{Value: settle.TriUnlimited},
				Time:  settle.TimeApplicability{Value: settle.TriUnlimited},
			},
		}},
	}
	const conjSit = "deploying to production; not during incident response; unless the owner explicitly waives review"
	protRes := FormatLine(Item{
		ID:                   "lg-protected-full",
		Prefix:               "[Guardrail] ",
		Body:                 "Check synthetic checksum manifests before releasing firmware",
		Situation:            conjSit,
		IsSynthesizedCarrier: true,
		ProtectedCore:        true,
		Reading:              &reading,
	}, Options{Now: "2026-12-14", Lang: "en"})
	if protRes.Dropped {
		t.Fatalf("protected guardrail dropped unexpectedly: %+v", protRes)
	}
	for i := 0; i < 8; i++ {
		wantPlace := fmt.Sprintf("kiln-bay-%02d", i)
		if !strings.Contains(protRes.Text, wantPlace) {
			t.Fatalf("protected guardrail truncated place %q: %q", wantPlace, protRes.Text)
		}
	}
	for _, wantClause := range []string{"deploying to production", "not during incident response", "unless the owner explicitly waives review"} {
		if !strings.Contains(protRes.Text, wantClause) {
			t.Fatalf("protected guardrail lost situation clause %q: %q", wantClause, protRes.Text)
		}
	}
	if strings.Contains(protRes.Text, "situations total") || strings.Contains(protRes.Text, "places total") {
		t.Fatalf("protected guardrail must never be summarized: %q", protRes.Text)
	}

	// 2. Non-protected rule with 3 conjunctive clauses containing "not" and "unless"
	// must keep all 3 clauses verbatim and never rewrite conjunction into "situations total".
	nonProtExcRes := FormatLine(Item{
		ID:                   "lr-nonprot-unless",
		Prefix:               "[Rule] ",
		Body:                 "Archive synthetic kiln logs before rotating storage drums",
		Situation:            conjSit,
		IsSynthesizedCarrier: true,
		ProtectedCore:        false,
	}, Options{Now: "2026-12-14", Lang: "en"})
	if nonProtExcRes.Dropped {
		t.Fatalf("non-protected exception line dropped: %+v", nonProtExcRes)
	}
	for _, wantClause := range []string{"deploying to production", "not during incident response", "unless the owner explicitly waives review"} {
		if !strings.Contains(nonProtExcRes.Text, wantClause) {
			t.Fatalf("non-protected line lost exception/negation clause %q: %q", wantClause, nonProtExcRes.Text)
		}
	}
	if strings.Contains(nonProtExcRes.Text, "situations total") {
		t.Fatalf("conjunctive clause with unless/not was rewritten to situations total: %q", nonProtExcRes.Text)
	}

	// 3. Non-protected prohibitive rule with 8 limited places must retain all 8 places
	// so the prohibition scope is never silently narrowed.
	prohibRes := FormatLine(Item{
		ID:                   "lr-prohib-8places",
		Prefix:               "[Rule] ",
		Body:                 "Never trigger automated kiln purge during active firing cycles",
		IsSynthesizedCarrier: true,
		ProtectedCore:        false,
		Reading:              &reading,
	}, Options{Now: "2026-12-14", Lang: "en"})
	if prohibRes.Dropped {
		t.Fatalf("prohibitive line dropped: %+v", prohibRes)
	}
	for i := 0; i < 8; i++ {
		wantPlace := fmt.Sprintf("kiln-bay-%02d", i)
		if !strings.Contains(prohibRes.Text, wantPlace) {
			t.Fatalf("prohibitive rule narrowed place scope (missing %q): %q", wantPlace, prohibRes.Text)
		}
	}
	if strings.Contains(prohibRes.Text, "places total") {
		t.Fatalf("prohibitive rule place list must not be truncated: %q", prohibRes.Text)
	}
}
