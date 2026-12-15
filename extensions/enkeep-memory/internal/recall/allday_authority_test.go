package recall

import (
	"math"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func TestAmbientReportedCandidateDecisionDoesNotSupersedeOrAnchor(t *testing.T) {
	oldOwnerFact := &entry.Entry{
		ID:      "w-owner-confirmed",
		Facet:   entry.World,
		Type:    "status",
		Status:  entry.Stable,
		Origin:  entry.SelfReport,
		Count:   3,
		Last:    "2026-12-10",
		Subject: "Nebula Queue",
		Object:  "Nebula Queue",
		Text:    "Nebula Queue runs metadata compaction in the midnight maintenance window",
		Evidence: []entry.Evidence{{
			Source:    entry.SrcChat,
			Ref:       "chats/synth-dm-01",
			Day:       "2026-12-10",
			N:         1,
			Who:       entry.WhoSelf,
			Authority: entry.AuthDirectSelfStatement,
			Quote:     "Nebula Queue runs metadata compaction in the midnight maintenance window",
		}},
	}
	ambientCandidateDecision := &entry.Entry{
		ID:      "w-ambient-cand-dec",
		Facet:   entry.World,
		Type:    "decision",
		Status:  entry.Candidate,
		Origin:  entry.Behavior,
		Count:   1,
		Last:    "2026-12-13",
		Subject: "Nebula Queue",
		Object:  "Nebula Queue",
		Text:    "Nebula Queue decided to move metadata compaction into the afternoon window",
		Evidence: []entry.Evidence{{
			Source:     entry.SrcRecording,
			Ref:        "recordings/synth-allday-01",
			Day:        "2026-12-13",
			N:          4,
			Who:        "",
			Reported:   true,
			ReportedBy: "recordings/synth-allday-01",
			Authority:  entry.AuthReportedByOther,
			Quote:      "Nebula Queue decided to move metadata compaction into the afternoon window",
		}},
	}
	stableDecision := &entry.Entry{
		ID:      "w-stable-dec",
		Facet:   entry.World,
		Type:    "decision",
		Status:  entry.Stable,
		Origin:  entry.Behavior,
		Count:   2,
		Last:    "2026-12-14",
		Subject: "Nebula Queue",
		Object:  "Nebula Queue",
		Text:    "Nebula Queue decided to move metadata compaction into the weekend window",
		Evidence: []entry.Evidence{{
			Source:     entry.SrcRecording,
			Ref:        "recordings/synth-allday-02",
			Day:        "2026-12-14",
			N:          2,
			Who:        "",
			Reported:   true,
			ReportedBy: "recordings/synth-allday-02",
			Authority:  entry.AuthReportedByOther,
			Quote:      "Nebula Queue decided to move metadata compaction into the weekend window",
		}},
	}

	if isDecisionOrDurable(ambientCandidateDecision, ambientCandidateDecision.Text) {
		t.Fatal("unverified reported Candidate decision must not be treated as decision/durable superseder")
	}
	if isAnchoredRuleOrDecision(ambientCandidateDecision) {
		t.Fatal("unverified reported Candidate decision must not be treated as an anchored decision")
	}
	if !isDecisionOrDurable(stableDecision, stableDecision.Text) {
		t.Fatal("corroborated Stable decision should remain eligible as decision superseder")
	}
	if !isAnchoredRuleOrDecision(stableDecision) {
		t.Fatal("corroborated Stable decision should remain eligible as an anchored decision")
	}

	st := &store.State{
		Entries: map[string]*entry.Entry{
			oldOwnerFact.ID:             oldOwnerFact,
			ambientCandidateDecision.ID: ambientCandidateDecision,
		},
		Graph: &store.Graph{
			Nodes: map[string]*store.Node{
				"n-nq": {ID: "n-nq", Type: "project", Name: "Nebula Queue", Status: "active"},
			},
			Assertions: map[string]*store.Assertion{},
		},
	}

	// 1. Direct demotion check: Candidate ambient decision must NOT apply the 0.4x demotion
	// to an older owner-confirmed fact.
	const origScore = 1.25
	cands := []searchCand{
		{e: oldOwnerFact, score: origScore, text: oldOwnerFact.Text, auth: entryAuthorityWeight(oldOwnerFact)},
		{e: ambientCandidateDecision, score: 1.0, text: ambientCandidateDecision.Text, auth: entryAuthorityWeight(ambientCandidateDecision)},
	}
	applyDecisionSupersedeDemotion(st, cands)
	if math.Abs(cands[0].score-origScore) > 1e-12 {
		t.Fatalf("owner-confirmed fact was demoted by ambient Candidate decision: score=%v, want %v", cands[0].score, origScore)
	}

	// 2. End-to-end Search (unindexed and indexed): owner-confirmed fact outranks ambient Candidate
	// decision and entity expansion must not pull the ambient Candidate decision into anchored rules.
	for name, res := range map[string]Result{
		"direct":  Search(st, Query{Text: "Nebula Queue metadata compaction", Today: "2026-12-14", Limit: 5}),
		"indexed": SearchWithIndex(NewIndex(st), Query{Text: "Nebula Queue metadata compaction", Today: "2026-12-14", Limit: 5}),
	} {
		if len(res.Hits) == 0 || res.Hits[0].ID != oldOwnerFact.ID {
			t.Errorf("%s search top hit = %+v, want %s first", name, res.Hits, oldOwnerFact.ID)
		}
		for _, ec := range res.Entities {
			for _, r := range ec.Rules {
				if r.ID == ambientCandidateDecision.ID {
					t.Errorf("%s entity expansion anchored unverified ambient Candidate decision %s", name, r.ID)
				}
			}
		}
	}

	// 3. Control: a corroborated Stable decision still applies the 0.4x supersede demotion.
	candsStable := []searchCand{
		{e: oldOwnerFact, score: origScore, text: oldOwnerFact.Text, auth: entryAuthorityWeight(oldOwnerFact)},
		{e: stableDecision, score: 1.0, text: stableDecision.Text, auth: entryAuthorityWeight(stableDecision)},
	}
	applyDecisionSupersedeDemotion(st, candsStable)
	wantDemoted := origScore * decisionSupersedeFactor
	if math.Abs(candsStable[0].score-wantDemoted) > 1e-12 {
		t.Fatalf("corroborated Stable decision score = %v, want demoted %v", candsStable[0].score, wantDemoted)
	}
}
