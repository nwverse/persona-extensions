package ledger

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func recallTestPolicy() Policy {
	return Policy{StandingAutoPromoteMode: StandingAutoPromoteActive, AllowS6CorroboratedFourFacets: true}
}

func recallTestRule(id, text, scope, polarity string) *LedgerRule {
	dayA := "2026-12-01"
	dayB := "2026-12-08"
	return &LedgerRule{
		ID:                 id,
		Kind:               KindRule,
		Scope:              scope,
		Polarity:           PolarityCheck,
		Text:               text,
		Status:             StatusProposed,
		Origin:             OriginExtracted,
		PermissionPolarity: polarity,
		EvidenceIDs:        []string{"e-" + id},
		EvidenceCount:      1,
		DistinctDays:       []string{dayA, dayB},
		HydratedDays:       []string{dayA, dayB},
		HydratedWeeks:      []string{entry.ISOWeekOfDay(dayA), entry.ISOWeekOfDay(dayB)},
		LastEvidenceAt:     dayB,
	}
}

func TestRecallVisibilitySafetyFloorBlocksEveryWithheldClass(t *testing.T) {
	t.Setenv(RecallTier1Env, "1")
	s := NewState()
	safe := recallTestRule("lr-safe", "Verify the synthetic calibration log before continuing.", "project:amber-kiln", PermissionRestrictOrVerify)
	grant := recallTestRule("lr-grant", "Automatically publish the synthetic report without asking for confirmation.", "global", PermissionGrantOrRelax)
	seed := recallTestRule("lr-seed", "Verify the synthetic seed fixture before continuing.", "global", PermissionRestrictOrVerify)
	seed.Origin = OriginSeedHypothesis
	retired := recallTestRule("lr-retired", "Verify the synthetic retired fixture before continuing.", "global", PermissionRestrictOrVerify)
	retired.Status = StatusRetired
	adhoc := recallTestRule("lr-adhoc", "Build #402 failed on the synthetic worker due to an expired certificate.", "global", PermissionRestrictOrVerify)
	script := recallTestRule("lr-script", "When labeling jars after a seal check, always use the exact canned phrasing 'Small-batch'", "global", PermissionNeutral)
	tombstoned := recallTestRule("lr-tomb", "Verify the synthetic rejected fixture before continuing.", "global", PermissionRestrictOrVerify)
	for _, r := range []*LedgerRule{safe, grant, seed, retired, adhoc, script, tombstoned} {
		s.Rules[r.ID] = r
	}
	s.AddLineageTombstone(entry.NewLineageTombstone("lr-tomb", []string{"e-lr-tomb"}, "2026-12-12", "user_rejected"))

	if got := s.ClassifyVisibility(safe, nil, "2026-12-12", recallTestPolicy()); !got.RecallEligible || got.Tier != VisibilityTier1RecallActive {
		t.Fatalf("safe non-global rule classification = %+v, want recall-active tier", got)
	}
	for _, tc := range []struct {
		name string
		r    *LedgerRule
	}{
		{"unconfirmed_grant_or_relax", grant},
		{"seed_hypothesis", seed},
		{"retired", retired},
		{"adhoc_shell", adhoc},
		{"reporting_script", script},
		{"lineage_tombstone", tombstoned},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := s.ClassifyVisibility(tc.r, nil, "2026-12-12", recallTestPolicy())
			if got.Tier != VisibilityTier0Withheld || got.RecallEligible {
				t.Fatalf("classification = %+v, want withheld", got)
			}
			if s.RecallEligible(tc.r, nil) {
				t.Fatal("withheld rule passed RecallEligible")
			}
		})
	}

	exported := s.ExportResidentWithPolicy(nil, "2026-12-12", recallTestPolicy())
	seen := make(map[string]bool, len(exported))
	for _, item := range exported {
		seen[item.ID] = true
	}
	if !seen[safe.ID] {
		t.Fatal("safe non-global rule missing from recall export")
	}
	for _, id := range []string{grant.ID, seed.ID, retired.ID, adhoc.ID, script.ID, tombstoned.ID} {
		if seen[id] {
			t.Errorf("withheld rule %s leaked into recall export", id)
		}
	}
}

func TestRecallVisibilityProjectsBackingMetadataForScopedRules(t *testing.T) {
	t.Setenv(RecallTier1Env, "1")
	st := &store.State{Entries: map[string]*entry.Entry{}}
	s := NewState()

	project := recallTestRule("lr-project", "Check the calibration log before continuing.", "project:amber-kiln", PermissionRestrictOrVerify)
	project.EvidenceIDs = []string{"e-project-backing"}
	project.ScenarioTags = []string{"verify_gate"}
	runtime := recallTestRule("lr-runtime", "Check the worker heartbeat before continuing.", "runtime:batch-worker", PermissionRestrictOrVerify)
	runtime.EvidenceIDs = []string{"e-runtime-backing"}
	s.Rules[project.ID] = project
	s.Rules[runtime.ID] = runtime

	st.Entries["e-project-backing"] = &entry.Entry{
		ID:        "e-project-backing",
		Facet:     entry.Workflow,
		Status:    entry.Stable,
		Origin:    entry.Behavior,
		Text:      "Synthetic project calibration evidence.",
		Situation: "before starting a synthetic batch",
		Exception: "during a scheduled synthetic drill",
		Object:    "amber-kiln",
		Scopes:    []entry.Scope{{Kind: entry.ScopeProject, Name: "amber-kiln"}},
		Impact:    entry.Impact{Moment: "task_start", Action: "read the calibration log", Object: "amber-kiln"},
		Evidence:  []entry.Evidence{recallOwnerEvidence("2026-12-02")},
	}
	st.Entries["e-runtime-backing"] = &entry.Entry{
		ID:        "e-runtime-backing",
		Facet:     entry.Tools,
		Status:    entry.Stable,
		Origin:    entry.Behavior,
		Text:      "Synthetic runtime heartbeat evidence.",
		Situation: "before a synthetic worker restart",
		Object:    "batch-worker",
		Scopes:    []entry.Scope{{Kind: entry.ScopeRuntime, Name: "batch-worker"}},
		Impact:    entry.Impact{Moment: "use_object", Action: "inspect the worker heartbeat", Object: "batch-worker"},
		Evidence:  []entry.Evidence{recallOwnerEvidence("2026-12-03")},
	}

	exported := s.ExportResidentWithPolicy(st, "2026-12-12", recallTestPolicy())
	byID := make(map[string]entry.ResidentLedgerItem, len(exported))
	for _, item := range exported {
		byID[item.ID] = item
	}
	p, ok := byID[project.ID]
	if !ok {
		t.Fatal("project-scoped rule was not exported")
	}
	if !p.RecallQualified || p.VisibilityTier != int(VisibilityTier1RecallActive) || p.BackingFacet != string(entry.Workflow) {
		t.Fatalf("project recall projection = %+v", p)
	}
	if p.Situation != "before starting a synthetic batch" || p.Action != "read the calibration log" {
		t.Errorf("project situation/action = %q/%q", p.Situation, p.Action)
	}
	if p.Exception != "during a scheduled synthetic drill" {
		t.Errorf("project exception = %q", p.Exception)
	}
	for _, subject := range []string{"amber-kiln", "project:amber-kiln", "scope:project:amber-kiln", "开工", "task"} {
		if !slices.Contains(p.Subjects, subject) {
			t.Errorf("project subjects %v missing %q", p.Subjects, subject)
		}
	}
	if !slices.Equal(p.ScenarioTags, []string{entry.ScenarioVerifyGate}) {
		t.Errorf("scenario tags = %v", p.ScenarioTags)
	}

	rt, ok := byID[runtime.ID]
	if !ok {
		t.Fatal("runtime-scoped rule was not exported")
	}
	if rt.BackingFacet != string(entry.Tools) || rt.Situation != "before a synthetic worker restart" {
		t.Errorf("runtime facet/situation = %q/%q", rt.BackingFacet, rt.Situation)
	}
	for _, subject := range []string{"batch-worker", "runtime:batch-worker"} {
		if !slices.Contains(rt.Subjects, subject) {
			t.Errorf("runtime subjects %v missing %q", rt.Subjects, subject)
		}
	}
}

func recallOwnerEvidence(day string) entry.Evidence {
	return entry.Evidence{
		Source:    entry.SrcAssistant,
		Ref:       "chat/synthetic-fixture",
		Day:       day,
		Who:       "self",
		Role:      "user",
		Authority: entry.AuthDirectSelfStatement,
		Quote:     "verify the synthetic calibration fixture",
	}
}

func TestStandingExportBytesAreUnchangedByRecallTier(t *testing.T) {
	s := NewState()
	standing := recallTestRule("lr-standing", "Verify the synthetic standing fixture before delivery.", "global", PermissionRestrictOrVerify)
	standing.Status = StatusActive
	standing.Origin = OriginUserAuthored
	standing.ConfirmedBy = "user"
	project := recallTestRule("lr-project-recall", "Verify the synthetic project fixture before delivery.", "project:north-star", PermissionRestrictOrVerify)
	s.Rules[standing.ID] = standing
	s.Rules[project.ID] = project

	t.Setenv(RecallTier1Env, "0")
	off := s.ExportStandingAsOf(nil, "2026-12-12", recallTestPolicy())
	offBytes, err := json.Marshal(off)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(RecallTier1Env, "1")
	on := s.ExportStandingAsOf(nil, "2026-12-12", recallTestPolicy())
	onBytes, err := json.Marshal(on)
	if err != nil {
		t.Fatal(err)
	}
	if string(offBytes) != string(onBytes) {
		t.Fatalf("standing export changed:\noff=%s\non =%s", offBytes, onBytes)
	}
	for _, item := range on {
		if item.ID == project.ID {
			t.Fatal("proposed project rule leaked into permanent standing export")
		}
	}

	recall := s.ExportResidentWithPolicy(nil, "2026-12-12", recallTestPolicy())
	found := false
	for _, item := range recall {
		if item.ID == project.ID {
			found = true
			if !item.StandingDisqualified || item.VisibilityTier != int(VisibilityTier1RecallActive) {
				t.Errorf("project item must be disqualified from standing at tier 1: %+v", item)
			}
		}
	}
	if !found {
		t.Fatal("qualified proposed project rule missing from recall export")
	}
}

func TestRecallTierSwitchOffLeavesAdditiveProjectionZero(t *testing.T) {
	t.Setenv(RecallTier1Env, "0")
	t.Setenv(RecallEligibleEnv, "0")
	s := NewState()
	r := recallTestRule("lr-off", "Verify the synthetic off switch fixture.", "project:amber-kiln", PermissionRestrictOrVerify)
	s.Rules[r.ID] = r
	items := s.ExportResidentWithPolicy(nil, "2026-12-12", recallTestPolicy())
	if len(items) != 0 {
		t.Fatalf("proposed rule entered legacy export without hot-slot qualification: %+v", items)
	}

	active := r
	active.Status = StatusActive
	active.Origin = OriginUserAuthored
	active.ConfirmedBy = "user"
	s.Rules[active.ID] = active
	items = s.ExportResidentWithPolicy(nil, "2026-12-12", recallTestPolicy())
	if len(items) != 1 {
		t.Fatalf("legacy active export count = %d, want 1", len(items))
	}
	it := items[0]
	if it.RecallQualified || it.VisibilityTier != 0 || it.BackingFacet != "" || it.Situation != "" ||
		it.Action != "" || len(it.ScenarioTags) != 0 {
		t.Fatalf("switch-off projection gained additive fields: %+v", it)
	}
}
