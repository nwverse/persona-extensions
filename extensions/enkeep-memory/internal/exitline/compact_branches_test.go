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
		ID:                   "lg-verbose-branches",
		Prefix:               "[Guardrail] ",
		Body:                 "Verify kiln glaze batch cards before assigning shelf numbers",
		IsSynthesizedCarrier: true,
		ProtectedCore:        true,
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
		ID:                   "lg-many-places",
		Prefix:               "[Guardrail] ",
		Body:                 "Inspect cedar drying racks before stacking trays",
		Situation:            "autumn harvest; winter storage; spring thaw; summer misting",
		IsSynthesizedCarrier: true,
		ProtectedCore:        true,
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
