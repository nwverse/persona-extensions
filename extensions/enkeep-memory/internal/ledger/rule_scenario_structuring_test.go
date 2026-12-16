package ledger

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// All fixtures in this file use clearly fictional garden, bakery, and library scenarios.

func TestAccountFromEntryPropagatesSituationAndScenarioTags(t *testing.T) {
	st := &store.State{Entries: map[string]*entry.Entry{}}
	e := &entry.Entry{
		ID:        "e-bakery-oven-check",
		Facet:     entry.Workflow,
		Grain:     entry.Class,
		Type:      "rule",
		Text:      "Check the bakery oven thermometer before loading sourdough trays.",
		Situation: "when preheating the bakery deck oven",
		Flags:     []string{"custom_flag", entry.FlagScenarioPrefix + entry.ScenarioVerifyGate, entry.FlagScenarioPrefix + "unknown_tag"},
		Status:    entry.Stable,
		Origin:    entry.SelfReport,
		Count:     2,
		First:     "2026-12-01",
		Last:      "2026-12-10",
		Evidence: []entry.Evidence{
			{Source: entry.SrcChat, Day: "2026-12-10", Ref: "bakery-chat-1", Who: entry.WhoSelf, Quote: "Check the bakery oven thermometer first."},
		},
	}
	st.Entries[e.ID] = e

	s := NewState()
	ar := AccountFromEntryWithPolicy(s, st, e, RelReinforce, "2026-12-10", DefaultPolicy())
	r := s.Resolve(ar.RuleID)
	if r == nil {
		t.Fatalf("expected created rule, got %+v", ar)
	}
	if r.Situation != e.Situation {
		t.Fatalf("Situation = %q, want %q", r.Situation, e.Situation)
	}
	if want := []string{entry.ScenarioVerifyGate}; !reflect.DeepEqual(r.ScenarioTags, want) {
		t.Fatalf("ScenarioTags = %v, want %v", r.ScenarioTags, want)
	}

	// Impact.Moment fallback derives a canonical scenario tag when no scenario:* flag is present.
	eMoment := &entry.Entry{
		ID:        "e-library-report",
		Facet:     entry.Interaction,
		Grain:     entry.Class,
		Type:      "rule",
		Text:      "Summarize overdue library returns in two bullet points.",
		Situation: "when closing the library daily desk shift",
		Impact:    entry.Impact{Moment: "report", Action: "summarize overdue returns"},
		Status:    entry.Stable,
		Origin:    entry.SelfReport,
		Count:     2,
		First:     "2026-12-02",
		Last:      "2026-12-11",
		Evidence: []entry.Evidence{
			{Source: entry.SrcChat, Day: "2026-12-11", Ref: "library-chat-1", Who: entry.WhoSelf, Quote: "Summarize overdue returns briefly."},
		},
	}
	st.Entries[eMoment.ID] = eMoment
	ar2 := AccountFromEntryWithPolicy(s, st, eMoment, RelReinforce, "2026-12-11", DefaultPolicy())
	r2 := s.Resolve(ar2.RuleID)
	if r2 == nil {
		t.Fatalf("expected second rule, got %+v", ar2)
	}
	if want := []string{entry.ScenarioReport}; !reflect.DeepEqual(r2.ScenarioTags, want) {
		t.Fatalf("moment-derived ScenarioTags = %v, want %v", r2.ScenarioTags, want)
	}

	// Matching a user-edited rule must never overwrite its locked Situation or existing tags.
	s.EditRuleText(r.ID, "Locked bakery deck oven check", "2026-12-12")
	r.Situation = "locked oven situation"
	r.ScenarioTags = []string{entry.ScenarioConfigOps}
	arMatch := RecordWithStorePolicy(s, st, ObservationEvent{
		EntryID:      "e-bakery-oven-follow",
		LedgerRef:    r.ID,
		Text:         "Locked bakery deck oven check",
		Situation:    "new situation must not overwrite locked rule",
		ScenarioTags: []string{entry.ScenarioReport},
		Day:          "2026-12-13",
		Origin:       OriginExtracted,
	}, "2026-12-13", DefaultPolicy())
	if !arMatch.Matched {
		t.Fatalf("expected match against locked rule, got %+v", arMatch)
	}
	if r.Situation != "locked oven situation" {
		t.Fatalf("locked Situation changed to %q", r.Situation)
	}
	if want := []string{entry.ScenarioConfigOps}; !reflect.DeepEqual(r.ScenarioTags, want) {
		t.Fatalf("existing ScenarioTags overwritten: got %v, want %v", r.ScenarioTags, want)
	}
}

func TestMergeRulesPreservesSituationAndScenarioTags(t *testing.T) {
	s := NewState()
	keep := &LedgerRule{
		ID:             "lr-garden-keep",
		Kind:           KindRule,
		Scope:          "global",
		Status:         StatusActive,
		Text:           "Log greenhouse humidity before opening roof vents.",
		ScenarioTags:   []string{entry.ScenarioVerifyGate},
		Origin:         OriginExtracted,
		FirstSeen:      "2026-12-01",
		LastEvidenceAt: "2026-12-08",
	}
	drop := &LedgerRule{
		ID:             "lr-garden-drop",
		Kind:           KindRule,
		Scope:          "global",
		Status:         StatusProposed,
		Text:           "Record greenhouse humidity before venting.",
		Situation:      "when adjusting garden greenhouse ventilation",
		ScenarioTags:   []string{entry.ScenarioVerifyGate, entry.ScenarioConfigOps, entry.ScenarioReport},
		Origin:         OriginExtracted,
		FirstSeen:      "2026-12-02",
		LastEvidenceAt: "2026-12-09",
	}
	s.Rules[keep.ID] = keep
	s.Rules[drop.ID] = drop

	if err := s.MergeRules(keep.ID, []string{drop.ID}, "", "", "", nil, "2026-12-10"); err != nil {
		t.Fatalf("MergeRules failed: %v", err)
	}
	if keep.Situation != drop.Situation {
		t.Fatalf("keep.Situation = %q, want inherited %q", keep.Situation, drop.Situation)
	}
	if want := []string{entry.ScenarioVerifyGate, entry.ScenarioConfigOps}; !reflect.DeepEqual(keep.ScenarioTags, want) {
		t.Fatalf("merged ScenarioTags = %v, want %v (capped at MaxScenarioTags)", keep.ScenarioTags, want)
	}
	if drop.Status != StatusRetired || drop.MergedInto != keep.ID {
		t.Fatalf("drop rule not retired into keep: status=%q merged_into=%q", drop.Status, drop.MergedInto)
	}

	// UserEdited keep rule must not adopt drop.Situation.
	lockedKeep := &LedgerRule{
		ID:             "lr-bakery-locked",
		Kind:           KindRule,
		Scope:          "global",
		Status:         StatusActive,
		Text:           "Keep sourdough starter jar labeled with feed time.",
		UserEdited:     true,
		Origin:         OriginUserAuthored,
		FirstSeen:      "2026-12-01",
		LastEvidenceAt: "2026-12-08",
	}
	drop2 := &LedgerRule{
		ID:             "lr-bakery-drop",
		Kind:           KindRule,
		Scope:          "global",
		Status:         StatusProposed,
		Text:           "Label sourdough jar with feed time.",
		Situation:      "when feeding bakery starter",
		ScenarioTags:   []string{entry.ScenarioDocFormat},
		Origin:         OriginExtracted,
		FirstSeen:      "2026-12-02",
		LastEvidenceAt: "2026-12-09",
	}
	s.Rules[lockedKeep.ID] = lockedKeep
	s.Rules[drop2.ID] = drop2
	if err := s.MergeRules(lockedKeep.ID, []string{drop2.ID}, "", "", "", nil, "2026-12-10"); err != nil {
		t.Fatalf("MergeRules locked failed: %v", err)
	}
	if lockedKeep.Situation != "" {
		t.Fatalf("UserEdited rule adopted dropped Situation %q", lockedKeep.Situation)
	}
	if want := []string{entry.ScenarioDocFormat}; !reflect.DeepEqual(lockedKeep.ScenarioTags, want) {
		t.Fatalf("UserEdited rule with empty tags should inherit canonical tags: got %v, want %v", lockedKeep.ScenarioTags, want)
	}
}

func TestMapModelCuratedMetaTakesPrecedenceOverRawEntryAndFallsBackCleanly(t *testing.T) {
	eCurated := makeSyntheticEntry("e-garden-curated", "Inspect garden irrigation valves before winter freeze", entry.SelfReport)
	eCurated.Situation = "raw garden note"
	eCurated.Flags = []string{entry.FlagScenarioPrefix + entry.ScenarioReport}

	eFallback := makeSyntheticEntry("e-library-fallback", "Archive library catalog backup before shelf reorganization", entry.SelfReport)
	eFallback.Situation = "when reorganizing library shelves"
	eFallback.Flags = []string{entry.FlagScenarioPrefix + entry.ScenarioDocFormat}

	st := &store.State{Entries: map[string]*entry.Entry{
		eCurated.ID:  eCurated,
		eFallback.ID: eFallback,
	}}
	m := &rawMapModel{fn: func(_ context.Context, _ int, _ model.Request, in mapInput) (string, error) {
		out := mapOutput{
			Mappings: []mapAssignment{
				{
					EntryID:      eCurated.ID,
					Action:       "new",
					Kind:         "rule",
					Polarity:     "check",
					Text:         eCurated.Text,
					CompactText:  "Inspect garden irrigation valves before frost arrives",
					Situation:    "when preparing garden pipes for seasonal frost",
					ScenarioTags: []string{entry.ScenarioVerifyGate, entry.ScenarioConfigOps},
				},
				{
					EntryID:     eFallback.ID,
					Action:      "new",
					Kind:        "rule",
					Polarity:    "act",
					Text:        eFallback.Text,
					CompactText: "Archive library catalog backup before moving shelves",
					// Intentionally omit Situation and ScenarioTags to test entry fallback.
				},
			},
			Merges:   []mapMerge{},
			Compacts: []mapCompact{},
		}
		b, _ := json.Marshal(out)
		return string(b), nil
	}}

	s := NewState()
	res, err := Map(context.Background(), st, s, MapOptions{
		Model:   m,
		Lang:    "en",
		AsOfDay: "2026-12-14",
	})
	if err != nil {
		t.Fatalf("Map failed: %v", err)
	}

	rCurated := s.Resolve(res.LinkedRefs[eCurated.ID])
	if rCurated == nil {
		t.Fatalf("curated rule missing: %+v", res)
	}
	if rCurated.Situation != "when preparing garden pipes for seasonal frost" {
		t.Fatalf("model curated Situation was shadowed by raw entry: got %q", rCurated.Situation)
	}
	if want := []string{entry.ScenarioVerifyGate, entry.ScenarioConfigOps}; !reflect.DeepEqual(rCurated.ScenarioTags, want) {
		t.Fatalf("model curated ScenarioTags = %v, want %v", rCurated.ScenarioTags, want)
	}

	rFallback := s.Resolve(res.LinkedRefs[eFallback.ID])
	if rFallback == nil {
		t.Fatalf("fallback rule missing: %+v", res)
	}
	if rFallback.Situation != eFallback.Situation {
		t.Fatalf("fallback Situation = %q, want %q", rFallback.Situation, eFallback.Situation)
	}
	if want := []string{entry.ScenarioDocFormat}; !reflect.DeepEqual(rFallback.ScenarioTags, want) {
		t.Fatalf("fallback ScenarioTags = %v, want %v", rFallback.ScenarioTags, want)
	}
}

func TestLedgerStateBackwardForwardCompatForScenarioAndSituation(t *testing.T) {
	// Legacy ledger-state.json with zero situation/scenario_tags fields.
	legacyJSON := []byte(`{
  "version": 1,
  "rules": {
    "lr-legacy-library": {
      "id": "lr-legacy-library",
      "kind": "rule",
      "scope": "global",
      "text": "Keep reference atlases on the library reading tables.",
      "status": "active",
      "origin": "extracted",
      "evidence_count": 2,
      "violation_count": 0,
      "recent_violations_14d": 0,
      "counter_count": 0,
      "first_seen": "2026-11-01",
      "last_evidence_at": "2026-11-15"
    }
  }
}`)
	s, err := parseStateBytes(legacyJSON)
	if err != nil {
		t.Fatalf("parseStateBytes legacy failed: %v", err)
	}
	r := s.Rules["lr-legacy-library"]
	if r == nil {
		t.Fatal("legacy rule missing after decode")
	}
	if r.Situation != "" || len(r.ScenarioTags) != 0 {
		t.Fatalf("legacy rule unexpectedly gained metadata: situation=%q tags=%v", r.Situation, r.ScenarioTags)
	}

	// Re-marshaling legacy rule must omit empty situation and scenario_tags (zero wire/disk noise).
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("marshal legacy rule: %v", err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatalf("unmarshal legacy map: %v", err)
	}
	if _, ok := fields["situation"]; ok {
		t.Fatalf("empty situation should be omitted in JSON: %s", raw)
	}
	if _, ok := fields["scenario_tags"]; ok {
		t.Fatalf("empty scenario_tags should be omitted in JSON: %s", raw)
	}

	// Populating situation and scenario_tags round-trips cleanly.
	r.Situation = "when shelving reference volumes in the library"
	r.ScenarioTags = entry.NormalizeScenarioTags([]string{"doc_format", "verify_gate", "extra"})
	roundTrip, err := parseStateBytes(mustMarshalState(t, s))
	if err != nil {
		t.Fatalf("round-trip parse failed: %v", err)
	}
	got := roundTrip.Rules["lr-legacy-library"]
	if got.Situation != r.Situation {
		t.Fatalf("round-trip Situation = %q, want %q", got.Situation, r.Situation)
	}
	if want := []string{entry.ScenarioDocFormat, entry.ScenarioVerifyGate}; !reflect.DeepEqual(got.ScenarioTags, want) {
		t.Fatalf("round-trip ScenarioTags = %v, want %v", got.ScenarioTags, want)
	}
}

func mustMarshalState(t *testing.T, s *State) []byte {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	return b
}
