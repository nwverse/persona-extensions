package store

import (
	"slices"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

func TestEnsureProvenanceCacheRecomputesAndIsIdempotent(t *testing.T) {
	st := &State{
		Version: Version,
		SeenSessions: map[string]*SeenSession{
			"host-a/ses-auto": {
				ByPersona:    true,
				SessionClass: entry.SessionDispatchedTask,
			},
			"host-a/ses-human": {
				SessionClass: entry.SessionDirectHuman,
			},
		},
		Entries: map[string]*entry.Entry{
			"e-polluted": {
				ID:                 "e-polluted",
				Facet:              entry.Interaction,
				Grain:              entry.Action,
				Status:             entry.Stable,
				ObservedUserWeeks:  []string{"2026-W49", "2026-W50"}, // W49 came from automated session
				ObservedSceneTypes: []string{entry.SceneAgentWorkflow, entry.SceneAssistantChat},
				Evidence: []entry.Evidence{
					{
						Source:    entry.SrcAgent,
						Ref:       "agents/host-a/ses-auto",
						Day:       "2026-12-02", // 2026-W49
						Who:       entry.WhoSelf,
						Role:      "user",
						Authority: entry.AuthDirectSelfStatement,
						Quote:     "Automated prompt line",
					},
					{
						Source:       entry.SrcAssistant,
						Ref:          "chats/c1",
						Day:          "2026-12-09", // 2026-W50
						Who:          entry.WhoSelf,
						Role:         "user",
						Authority:    entry.AuthDirectSelfStatement,
						SessionClass: entry.SessionDirectHuman,
						Quote:        "Direct human quote",
					},
				},
			},
			// Detached cold MemberSummary with polluted automated refs.
			"e-cold-summary": {
				ID:      "e-cold-summary",
				Facet:   entry.Interaction,
				Grain:   entry.Class,
				Status:  entry.Stable,
				Members: []string{"cold-leaf-1"},
				MemberSummary: &entry.MemberSummary{
					Ledger: &entry.MemberLedgerSummary{
						Leaves: []entry.MemberLeafEvent{
							{Day: "2026-12-02", Ref: "agents/host-a/ses-auto", LeafID: "cold-leaf-1"},
							{Day: "2026-12-09", Ref: "agents/host-a/ses-human", LeafID: "cold-leaf-2"},
						},
					},
					Overview: &entry.MemberOverviewSummary{
						Sources: []entry.MemberOverviewSource{
							{Day: "2026-12-02", Ref: "agents/host-a/ses-auto", Group: "agents/host-a/ses-auto"},
							{Day: "2026-12-09", Ref: "agents/host-a/ses-human", Group: "agents/host-a/ses-human"},
						},
						CorrRefs: []string{"agents/host-a/ses-auto@2026-12-02", "agents/host-a/ses-human@2026-12-09"},
					},
				},
			},
		},
	}

	rep1 := EnsureProvenanceCache(st)
	if rep1.Skipped {
		t.Fatalf("first EnsureProvenanceCache unexpectedly skipped")
	}
	if st.Version != Version {
		t.Fatalf("State.Version changed to %d, want %d", st.Version, Version)
	}
	if st.ProvenanceCacheVersion != CurrentProvenanceCacheVersion {
		t.Fatalf("ProvenanceCacheVersion = %d, want %d", st.ProvenanceCacheVersion, CurrentProvenanceCacheVersion)
	}
	e := st.Entries["e-polluted"]
	if !slices.Equal(e.ObservedUserWeeks, []string{"2026-W50"}) {
		t.Fatalf("ObservedUserWeeks = %v, want [2026-W50]", e.ObservedUserWeeks)
	}
	if !slices.Equal(e.ObservedSceneTypes, []string{entry.SceneAssistantChat}) {
		t.Fatalf("ObservedSceneTypes = %v, want [%s]", e.ObservedSceneTypes, entry.SceneAssistantChat)
	}
	if rep1.WeeksRemoved != 1 || rep1.ScenesRemoved != 1 {
		t.Fatalf("expected WeeksRemoved=1 ScenesRemoved=1, got %+v", rep1)
	}

	ms := st.Entries["e-cold-summary"].MemberSummary
	if len(ms.Ledger.Leaves) != 1 || ms.Ledger.Leaves[0].Ref != "agents/host-a/ses-human" {
		t.Fatalf("detached MemberSummary.Ledger.Leaves not scrubbed: %+v", ms.Ledger.Leaves)
	}
	if len(ms.Overview.Sources) != 1 || ms.Overview.Sources[0].Ref != "agents/host-a/ses-human" {
		t.Fatalf("detached MemberSummary.Overview.Sources not scrubbed: %+v", ms.Overview.Sources)
	}
	if len(ms.Overview.CorrRefs) != 1 || ms.Overview.CorrRefs[0] != "agents/host-a/ses-human@2026-12-09" {
		t.Fatalf("detached MemberSummary.Overview.CorrRefs not scrubbed: %+v", ms.Overview.CorrRefs)
	}

	// Second call must be a strict zero-work no-op.
	rep2 := EnsureProvenanceCache(st)
	if !rep2.Skipped || rep2.EntriesUpdated != 0 {
		t.Fatalf("second EnsureProvenanceCache was not a no-op: %+v", rep2)
	}
}
