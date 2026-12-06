package curate

import (
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// WP-3.1 / I-8 curate-side predicates (locked master plan §4.3 invariant I-8
// and §6 WP-3.1). All fixtures are synthetic and de-identified. These tests
// pin the two curate halves of I-8: history-era evidence never feeds the
// global active-day set and never promotes rule/trait entries by frequency.
// The slot-adjudication half is covered by internal/settle G16 fixtures and
// the history executor tests.

func synthHistoryEvidence(day string) entry.Evidence {
	return entry.Evidence{
		Source: entry.SrcChat, Ref: "chats/synth-history", Day: day, N: 1,
		Speaker: "Me", Who: entry.WhoSelf, Role: "user", Era: entry.EraHistory,
	}
}

func TestHistoryEraPredicates(t *testing.T) {
	histOnly := &entry.Entry{
		ID:       "e-hist-only",
		Evidence: []entry.Evidence{synthHistoryEvidence("2015-01-01"), synthHistoryEvidence("2015-02-01")},
	}
	if !EntryAllHistoryEvidence(histOnly) {
		t.Fatal("an entry whose rows all carry era=history must be all-history")
	}
	if !EvidenceIsHistory(histOnly.Evidence[0]) {
		t.Fatal("EvidenceIsHistory must recognize the stamp")
	}

	mixed := &entry.Entry{ID: "e-mixed", Evidence: []entry.Evidence{
		synthHistoryEvidence("2015-01-01"),
		{Source: entry.SrcChat, Ref: "chats/synth-live", Day: "2024-01-01", Who: entry.WhoSelf, Role: "user"},
	}}
	if EntryAllHistoryEvidence(mixed) {
		t.Fatal("a mixed-era entry must not be classified all-history")
	}

	legacy := &entry.Entry{ID: "e-legacy", Evidence: []entry.Evidence{
		{Source: entry.SrcChat, Ref: "chats/synth-live", Day: "2024-01-01"},
	}}
	if EntryAllHistoryEvidence(legacy) || EvidenceIsHistory(legacy.Evidence[0]) {
		t.Fatal("unstamped legacy evidence must not be history")
	}

	// HistoryFreeOccurrences drops history days and dedups live (ref,day).
	occ := HistoryFreeOccurrences(mixed)
	if len(occ) != 1 {
		t.Fatalf("history-free occurrences = %+v, want only the 2024 live day", occ)
	}
	if occ[0].day != "2024-01-01" || occ[0].ref != "chats/synth-live" {
		t.Fatalf("unexpected occurrence %+v", occ[0])
	}

	ruleHist := &entry.Entry{Kind: entry.KindRule, Evidence: histOnly.Evidence}
	if !HistoryOnlyRuleOrTrait(ruleHist) {
		t.Fatal("history-only rule must be blocked from frequency promotion")
	}
	traitHist := &entry.Entry{Kind: entry.KindTrait, Evidence: histOnly.Evidence}
	if !HistoryOnlyRuleOrTrait(traitHist) {
		t.Fatal("history-only trait must be blocked from frequency promotion")
	}
	ruleLive := &entry.Entry{Kind: entry.KindRule, Evidence: legacy.Evidence}
	if HistoryOnlyRuleOrTrait(ruleLive) {
		t.Fatal("a live rule must not be blocked by the history predicate")
	}
	stateHist := &entry.Entry{Kind: entry.KindState, Evidence: histOnly.Evidence}
	if HistoryOnlyRuleOrTrait(stateHist) {
		t.Fatal("slot state entries are adjudicated by the settler, not the rule/trait gate")
	}
}

// TestThresholdSettleHistoryRuleNotPromoted is the end-to-end predicate at
// the status decision boundary: a history-only rule with three recurrence
// days that would clear the stable threshold stays Candidate with the I-8
// reason; the same evidence without the era stamp promotes to Stable.
func TestThresholdSettleHistoryRuleNotPromoted(t *testing.T) {
	histEv := []entry.Evidence{
		synthHistoryEvidence("2015-01-01"),
		synthHistoryEvidence("2015-02-01"),
		synthHistoryEvidence("2015-03-01"),
	}
	histEv[1].Ref = "chats/synth-history-2"
	histEv[2].Ref = "chats/synth-history-3"
	histRule := &entry.Entry{
		ID: "e-hist-rule", Facet: entry.Interaction, Grain: entry.Action,
		Kind: entry.KindRule, Status: entry.Candidate, Origin: entry.Behavior,
		Text:     "synthetic historical collaboration rule",
		Evidence: histEv, First: "2015-01-01", Last: "2015-03-01", Count: 3,
	}
	tally := Tally{
		For: []occurrence{
			{ref: "chats/synth-history", day: "2015-01-01"},
			{ref: "chats/synth-history-2", day: "2015-02-01"},
			{ref: "chats/synth-history-3", day: "2015-03-01"},
		},
		Days: []string{"2015-01-01", "2015-02-01", "2015-03-01"},
	}
	d, ask := Settle(&store.State{}, histRule, tally, "2026-12-05")
	if d.Status != entry.Candidate {
		t.Fatalf("history-only rule status = %s, want candidate (decision=%+v)", d.Status, d)
	}
	if !strings.Contains(d.Why, "I-8") {
		t.Fatalf("history rule decision reason = %q, want an I-8 marker", d.Why)
	}
	if ask {
		t.Fatal("history-only rule must not raise a dormant ask")
	}

	// Control: identical recurrence without the era stamp follows the normal
	// frequency channel and reaches Stable.
	liveEv := make([]entry.Evidence, len(histEv))
	copy(liveEv, histEv)
	for i := range liveEv {
		liveEv[i].Era = ""
	}
	liveRule := &entry.Entry{
		ID: "e-live-rule", Facet: entry.Interaction, Grain: entry.Action,
		Kind: entry.KindRule, Status: entry.Candidate, Origin: entry.Behavior,
		Text:     "synthetic current collaboration rule",
		Evidence: liveEv, First: "2024-01-01", Last: "2024-03-01", Count: 3,
	}
	liveTally := Tally{
		For: []occurrence{
			{ref: "chats/synth-live-1", day: "2024-01-01"},
			{ref: "chats/synth-live-2", day: "2024-02-01"},
			{ref: "chats/synth-live-3", day: "2024-03-01"},
		},
		Days: []string{"2024-01-01", "2024-02-01", "2024-03-01"},
	}
	d2, _ := Settle(&store.State{}, liveRule, liveTally, "2026-12-05")
	if strings.Contains(d2.Why, "I-8") {
		t.Fatalf("live rule must not be blocked by the I-8 gate: %q", d2.Why)
	}
	if d2.Status != entry.Stable {
		t.Fatalf("live control rule status = %s why=%q, want stable via frequency", d2.Status, d2.Why)
	}
}

// TestNoteActiveDaysHistoryAware pins the active-day half of I-8: the
// streaming active-day fold adds live occurrence days but never history days.
func TestNoteActiveDaysHistoryAware(t *testing.T) {
	s := &store.State{
		ActiveDays: []string{"2024-01-01"},
		Entries: map[string]*entry.Entry{
			"e-hist": {
				ID: "e-hist", Grain: entry.Action, First: "2015-01-01",
				Evidence: []entry.Evidence{
					synthHistoryEvidence("2015-02-01"),
					{Source: entry.SrcChat, Ref: "chats/synth-history-3", Day: "2015-03-01", Era: entry.EraHistory},
				},
			},
			"e-live": {
				ID: "e-live", Grain: entry.Action, First: "2024-01-01",
				Evidence: []entry.Evidence{
					{Source: entry.SrcChat, Ref: "chats/synth-live", Day: "2024-02-01", Who: entry.WhoSelf, Role: "user"},
				},
			},
		},
	}
	noteActiveDaysHistoryAware(s, "2026-12-05")
	got := strings.Join(s.ActiveDays, ",")
	if strings.Contains(got, "2015-") {
		t.Fatalf("history days leaked into global ActiveDays: %v", s.ActiveDays)
	}
	if !containsDay(s.ActiveDays, "2024-02-01") {
		t.Fatalf("live occurrence day missing from ActiveDays: %v", s.ActiveDays)
	}
	if !containsDay(s.ActiveDays, "2024-01-01") {
		t.Fatalf("pre-existing active day lost: %v", s.ActiveDays)
	}

	// The streaming Curator method routes through the same predicate on the
	// hot state (no cold store in this minimal state).
	c := &Curator{St: &store.Store{S: s}}
	c.noteActiveDaysStreaming("2026-12-05")
	if strings.Contains(strings.Join(s.ActiveDays, ","), "2015-") {
		t.Fatalf("streaming noteActiveDaysStreaming added history days: %v", s.ActiveDays)
	}
}

func containsDay(days []string, want string) bool {
	for _, d := range days {
		if d == want {
			return true
		}
	}
	return false
}
