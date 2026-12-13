package memsrc

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func recallWireFixture(id string, score float64) entry.ResidentLedgerItem {
	return entry.ResidentLedgerItem{
		ID:                   id,
		Kind:                 entry.LedgerKindRule,
		Scope:                "project:amber-kiln",
		Text:                 "Check the synthetic calibration log before continuing.",
		Status:               entry.LedgerStatusProposed,
		Origin:               "extracted",
		PermissionPolarity:   entry.PermissionRestrictOrVerify,
		StandingDisqualified: true,
		RecallQualified:      true,
		VisibilityTier:       int(ledger.VisibilityTier1RecallActive),
		RankScore:            score,
		BackingFacet:         string(entry.Workflow),
		Situation:            "before starting a synthetic batch",
		ScenarioTags:         []string{entry.ScenarioVerifyGate},
		CoveredIDs:           []string{"e-backing"},
	}
}

func poolEntryByID(t *testing.T, got []item, id string) *Entry {
	t.Helper()
	for i := range got {
		if got[i].x != nil && got[i].x.ID == id {
			return got[i].x
		}
	}
	t.Fatalf("pool entry %s not found", id)
	return nil
}

func TestRecallTier1WireStatusRankFacetAndSubjects(t *testing.T) {
	st := &store.State{Entries: map[string]*entry.Entry{
		"e-backing": {
			ID:        "e-backing",
			Facet:     entry.Workflow,
			Status:    entry.Stable,
			Origin:    entry.Behavior,
			Text:      "Run amber-calibrator before the synthetic batch.",
			Object:    "amber-kiln",
			Scopes:    []entry.Scope{{Kind: entry.ScopeProject, Name: "amber-kiln"}},
			Situation: "before starting a synthetic batch",
		},
	}}
	stand := map[string]standing{
		"lr-tier-low":  {rank: 999, text: "must not capture standing"},
		"lr-tier-mid":  {rank: 998, text: "must not capture standing"},
		"lr-tier-high": {rank: 997, text: "must not capture standing"},
	}

	t.Setenv(ledger.RecallTier1Env, "1")
	got := ledgerPoolItems(st, []entry.ResidentLedgerItem{
		recallWireFixture("lr-tier-low", 0),
		recallWireFixture("lr-tier-mid", 0.5),
		recallWireFixture("lr-tier-high", 1),
	}, stand, map[string]bool{})

	wantRank := map[string]int{"lr-tier-low": 860, "lr-tier-mid": 878, "lr-tier-high": 895}
	for id, rank := range wantRank {
		e := poolEntryByID(t, got, id)
		if e.Status != "active" || e.Standing {
			t.Errorf("%s status/standing = %q/%t, want active/false", id, e.Status, e.Standing)
		}
		if e.Rank != rank {
			t.Errorf("%s rank = %d, want %d", id, e.Rank, rank)
		}
		if e.Facet != string(entry.Workflow) {
			t.Errorf("%s facet = %q, want workflow", id, e.Facet)
		}
		for _, subject := range []string{"amber-kiln", "scope:project:amber-kiln", "amber-calibrator", "验收", "verify"} {
			if !slices.Contains(e.Subjects, subject) {
				t.Errorf("%s subjects %v missing %q", id, e.Subjects, subject)
			}
		}
	}

	t.Setenv(ledger.RecallTier1Env, "0")
	legacy := ledgerPoolItems(st, []entry.ResidentLedgerItem{recallWireFixture("lr-tier-low", 0)}, nil, map[string]bool{})
	e := poolEntryByID(t, legacy, "lr-tier-low")
	if e.Status != "candidate" || e.Rank != 910 || e.Facet != string(entry.Interaction) || e.Standing {
		t.Fatalf("switch-off legacy wire projection = %+v", e)
	}
	if slices.Contains(e.Subjects, "amber-calibrator") {
		t.Fatalf("switch-off inherited backing subjects changed legacy output: %v", e.Subjects)
	}
}

func TestStandingWireEntryBytesAreUnchangedByRecallTier(t *testing.T) {
	st := &store.State{Entries: map[string]*entry.Entry{}}
	active := entry.ResidentLedgerItem{
		ID:                 "lr-fixed-standing",
		Kind:               entry.LedgerKindRule,
		Scope:              "global",
		Text:               "Verify the synthetic standing fixture.",
		Status:             entry.LedgerStatusActive,
		Origin:             "user_authored",
		ConfirmedBy:        "user",
		PermissionPolarity: entry.PermissionRestrictOrVerify,
		VisibilityTier:     int(ledger.VisibilityTier2StandingCandidate),
		Subjects:           []string{"synthetic-standing"},
	}
	stand := map[string]standing{"lr-fixed-standing": {rank: 981, text: "Verify the synthetic standing fixture."}}

	marshalStanding := func() []byte {
		got := ledgerPoolItems(st, []entry.ResidentLedgerItem{active}, stand, map[string]bool{})
		e := poolEntryByID(t, got, active.ID)
		if !e.Standing || e.Rank != 981 {
			t.Fatalf("active rule did not keep its standing winner: %+v", e)
		}
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	t.Setenv(ledger.RecallTier1Env, "0")
	off := marshalStanding()
	t.Setenv(ledger.RecallTier1Env, "1")
	on := marshalStanding()
	if string(off) != string(on) {
		t.Fatalf("standing wire bytes changed:\noff=%s\non =%s", off, on)
	}
}

func TestStableBehaviorRecallRankAndSubjectExtraction(t *testing.T) {
	st := &store.State{Entries: map[string]*entry.Entry{}}
	work := &entry.Entry{
		ID:     "e-stable-work",
		Facet:  entry.Workflow,
		Status: entry.Stable,
		Origin: entry.Behavior,
		Text:   "Run amber-calibrator before the synthetic batch.",
		Object: "",
		Scopes: nil,
		Impact: entry.Impact{Moment: "task_start", Action: "prepare the synthetic batch"},
	}
	world := &entry.Entry{
		ID:     "e-stable-world",
		Facet:  entry.World,
		Type:   "evaluation",
		Status: entry.Stable,
		Origin: entry.Behavior,
		Text:   "The synthetic evaluation selects amber-analyzer for the next batch.",
	}
	st.Entries[work.ID] = work
	st.Entries[world.ID] = world

	t.Setenv(ledger.RecallTier1Env, "0")
	workRankOff := RankAsOf(work, "2026-12-12")
	worldRankOff := RankAsOf(world, "2026-12-12")
	workSubjectsOff := Subjects(st, work)
	if slices.Contains(workSubjectsOff, "amber-calibrator") {
		t.Fatalf("legacy subjects unexpectedly contain new identifier extraction: %v", workSubjectsOff)
	}

	t.Setenv(ledger.RecallTier1Env, "1")
	if got := RankAsOf(work, "2026-12-12"); got < 720 {
		t.Errorf("stable workflow rank = %d, want >= 720 (legacy %d)", got, workRankOff)
	}
	if got := RankAsOf(world, "2026-12-12"); got < 620 {
		t.Errorf("substantive world rank = %d, want >= 620 (legacy %d)", got, worldRankOff)
	}
	workSubjects := Subjects(st, work)
	if !slices.Contains(workSubjects, "amber-calibrator") {
		t.Errorf("stable workflow subjects %v missing extracted identifier", workSubjects)
	}
	if standingSubjects := subjects(st, work, false); !slices.Equal(standingSubjects, workSubjectsOff) {
		t.Errorf("standing L0 subjects changed: off=%v on=%v", workSubjectsOff, standingSubjects)
	}
	worldSubjects := Subjects(st, world)
	if !slices.Contains(worldSubjects, "amber-analyzer") {
		t.Errorf("substantive world subjects %v missing extracted identifier", worldSubjects)
	}
}
