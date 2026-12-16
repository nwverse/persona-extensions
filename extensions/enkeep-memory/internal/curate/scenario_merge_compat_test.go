package curate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// All fixtures in this file use clearly fictional garden, bakery, and library scenarios.

func TestCuratorMergePreservesCanonicalScenarioFlagsAndReplayParity(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	into := &entry.Entry{
		ID:        "e-garden-into",
		Facet:     entry.Workflow,
		Grain:     entry.Class,
		Type:      "procedure",
		Text:      "Check garden watering timers before evening shift.",
		Situation: "when closing the garden greenhouse",
		Status:    entry.Stable,
		Origin:    entry.Behavior,
		Count:     2,
		First:     "2026-12-01",
		Last:      "2026-12-05",
		Flags:     []string{"keep_me", entry.FlagScenarioPrefix + entry.ScenarioVerifyGate},
	}
	from := &entry.Entry{
		ID:        "e-garden-from",
		Facet:     entry.Workflow,
		Grain:     entry.Action,
		Type:      "procedure",
		Text:      "Record garden valve pressure before closing.",
		Situation: "when inspecting garden valves",
		Status:    entry.Candidate,
		Origin:    entry.Behavior,
		Count:     1,
		First:     "2026-12-06",
		Last:      "2026-12-06",
		Flags: []string{
			entry.FlagScenarioPrefix + entry.ScenarioVerifyGate,
			entry.FlagScenarioPrefix + entry.ScenarioConfigOps,
			entry.FlagScenarioPrefix + entry.ScenarioReport,
		},
	}
	st.Lock()
	st.S.Entries[into.ID] = into
	st.S.Entries[from.ID] = from
	st.Unlock()

	c := &Curator{St: st}
	if err := c.Merge(from.ID, into.ID, "synthetic duplicate", "run-scenario-merge"); err != nil {
		t.Fatalf("Curator.Merge: %v", err)
	}

	gotTags := entry.EntryScenarioTags(st.S.Entries[into.ID].Flags)
	wantTags := []string{entry.ScenarioVerifyGate, entry.ScenarioConfigOps}
	if !reflect.DeepEqual(gotTags, wantTags) {
		t.Fatalf("merged scenario tags = %v, want %v (capped at %d)", gotTags, wantTags, entry.MaxScenarioTags)
	}
	if !slices.Contains(st.S.Entries[into.ID].Flags, "keep_me") {
		t.Fatalf("non-scenario flag dropped during merge: %v", st.S.Entries[into.ID].Flags)
	}

	// Verify the committed EvMerge patch carries the newly added scenario flag for replay parity.
	evs, err := st.Events()
	if err != nil {
		t.Fatalf("st.Events: %v", err)
	}
	var foundPatch bool
	for _, ev := range evs {
		if ev.Kind == entry.EvMerge && ev.Entry == into.ID {
			var p entry.EventPatch
			if err := json.Unmarshal(ev.Patch, &p); err != nil {
				t.Fatalf("json.Unmarshal patch: %v", err)
			}
			if slices.Contains(p.FlagsAdd, entry.FlagScenarioPrefix+entry.ScenarioConfigOps) {
				foundPatch = true
			}
		}
	}
	if !foundPatch {
		t.Fatalf("EvMerge patch for %s did not record added scenario flag", into.ID)
	}
}

func TestLegacyStateJSONWithoutScenarioFlagsLoadsAndMergesCleanly(t *testing.T) {
	dir := t.TempDir()
	legacyState := map[string]any{
		"version": store.Version,
		"entries": map[string]any{
			"e-bakery-legacy": map[string]any{
				"id":     "e-bakery-legacy",
				"facet":  "workflow",
				"grain":  "class",
				"type":   "procedure",
				"text":   "Preheat bakery hearth stones thirty minutes before baking.",
				"status": "stable",
				"origin": "behavior",
				"count":  2,
				"first":  "2026-11-01",
				"last":   "2026-11-10",
			},
			"e-bakery-tagged": map[string]any{
				"id":     "e-bakery-tagged",
				"facet":  "workflow",
				"grain":  "action",
				"type":   "procedure",
				"text":   "Verify bakery oven thermometer before loading loaves.",
				"status": "candidate",
				"origin": "behavior",
				"count":  1,
				"first":  "2026-12-01",
				"last":   "2026-12-01",
				"flags":  []string{entry.FlagScenarioPrefix + entry.ScenarioVerifyGate},
			},
		},
	}
	raw, err := json.Marshal(legacyState)
	if err != nil {
		t.Fatalf("marshal legacy state: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), raw, 0o600); err != nil {
		t.Fatalf("write legacy state.json: %v", err)
	}

	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("store.Open legacy state: %v", err)
	}
	defer st.Close()

	if tags := entry.EntryScenarioTags(st.S.Entries["e-bakery-legacy"].Flags); len(tags) != 0 {
		t.Fatalf("legacy entry unexpectedly had scenario tags: %v", tags)
	}
	c := &Curator{St: st}
	if err := c.Merge("e-bakery-tagged", "e-bakery-legacy", "synthetic legacy merge", "run-legacy-merge"); err != nil {
		t.Fatalf("merge into legacy entry failed: %v", err)
	}
	if got := entry.EntryScenarioTags(st.S.Entries["e-bakery-legacy"].Flags); !reflect.DeepEqual(got, []string{entry.ScenarioVerifyGate}) {
		t.Fatalf("legacy entry scenario tags after merge = %v, want [%s]", got, entry.ScenarioVerifyGate)
	}
}
