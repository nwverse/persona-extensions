package settle

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

// This file pins the E1 review findings M1-M6 and suggestions S1-S4 with
// synthetic English inputs only. Every review "trigger input" is reproduced
// and the post-ruling output is asserted.

func reviewSession(place Place, main bool, actor ActorRole, now string) SessionFacts {
	return SessionFacts{Place: place, MainConversation: main, Actor: actor, Now: now}
}

func reviewPersonaProject(project string) Place {
	return Place{System: SystemPersona, Project: project}
}

// TestReviewM1ReachEveryTurnNeverWidensPlace pins ruling R1: the every_turn
// frequency reading and cross-project breadth never make Place unlimited;
// unlimited has exactly three paths and always carries an empty LimitedTo.
func TestReviewM1ReachEveryTurnNeverWidensPlace(t *testing.T) {
	// A: legacy default global + every_turn + legacy evidence: the default
	// global protection must survive the frequency reading.
	a := ComputeApplicability(ApplicabilityInput{
		ID:                  "m1-a",
		Scopes:              []entry.Scope{{Kind: entry.ScopeGlobal}},
		LegacyDefaultGlobal: true,
		Reach:               entry.ReachEveryTurn,
		Evidence: []entry.Evidence{{
			Source: "legacy-archive", Ref: "archive/m1-a", Day: "2026-11-20",
		}},
	})
	if a.Place.Value != TriUnstated {
		t.Fatalf("M1-A value=%q, want unstated (basis=%v)", a.Place.Value, a.Place.Basis)
	}
	if !containsString(a.Place.Basis, "reach_every_turn_frequency_only") {
		t.Errorf("M1-A basis=%v missing frequency-only trace", a.Place.Basis)
	}
	got := Match(a, reviewSession(Place{System: SystemPersona}, true, ActorMain, "2026-12-06"))
	if !got.Shown || !got.Cite || !strings.Contains(got.CitationNote, "legacy-archive") {
		t.Errorf("M1-A main match: shown=%v cite=%v note=%q reason=%q", got.Shown, got.Cite, got.CitationNote, got.Reason)
	}

	// B: explicit project scope + every_turn must stay project-limited.
	b := ComputeApplicability(ApplicabilityInput{
		ID:            "m1-b",
		Scopes:        []entry.Scope{{Kind: entry.ScopeProject, Name: "project-alpha"}},
		KnownProjects: []string{"project-alpha"},
		Reach:         entry.ReachEveryTurn,
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/m1-b", Day: "2026-12-01",
			Who: entry.WhoSelf, Role: "user", SessionClass: entry.SessionDirectHuman, Workspace: "project-alpha",
		}},
	})
	if b.Place.Value != TriLimited || len(b.Place.LimitedTo) != 1 {
		t.Fatalf("M1-B value=%q limited=%+v, want limited with one node", b.Place.Value, b.Place.LimitedTo)
	}
	if got := Match(b, reviewSession(reviewPersonaProject("project-beta"), false, ActorMain, "2026-12-06")); got.Shown || got.Reason != HidePlaceMismatch {
		t.Errorf("M1-B beta: shown=%v reason=%q want place_mismatch", got.Shown, got.Reason)
	}
	if got := Match(b, reviewSession(reviewPersonaProject("project-alpha"), false, ActorMain, "2026-12-06")); !got.Shown {
		t.Errorf("M1-B alpha should show: %s", got.Detail)
	}
	if got := Match(b, reviewSession(Place{System: "legacy-platform", Project: "project-alpha"}, false, ActorMain, "2026-12-06")); got.Shown || got.Reason != HidePlaceMismatch {
		t.Errorf("M1-B cross-system same project name: shown=%v reason=%q", got.Shown, got.Reason)
	}

	// C: explicit non-default global + every_turn is unlimited with empty set.
	c := ComputeApplicability(ApplicabilityInput{
		ID:     "m1-c",
		Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}},
		Reach:  entry.ReachEveryTurn,
	})
	if c.Place.Value != TriUnlimited || len(c.Place.LimitedTo) != 0 {
		t.Fatalf("M1-C value=%q limited=%+v, want unlimited with empty LimitedTo", c.Place.Value, c.Place.LimitedTo)
	}
	if got := Match(c, reviewSession(reviewPersonaProject("project-beta"), false, ActorMain, "2026-12-06")); !got.Shown || got.Cite {
		t.Errorf("M1-C unlimited: shown=%v cite=%v", got.Shown, got.Cite)
	}

	// D: person fact with imported workspace + project reach: unlimited and
	// no binding nodes; the workspace survives only in UsedAt.
	d := ComputeApplicability(ApplicabilityInput{
		ID:         "m1-d",
		PersonFact: true,
		Scopes:     []entry.Scope{{Kind: entry.ScopeProject, Name: "old-ws"}},
		Reach:      entry.ReachProject,
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/m1-d", Day: "2026-11-12", Workspace: "old-ws",
		}},
	})
	if d.Place.Value != TriUnlimited || len(d.Place.LimitedTo) != 0 {
		t.Fatalf("M1-D value=%q limited=%+v", d.Place.Value, d.Place.LimitedTo)
	}
	if !containsPlace(d.Place.UsedAt, Place{System: SystemPersona, Project: "old-ws"}) {
		t.Errorf("M1-D UsedAt=%+v missing old-ws citation", d.Place.UsedAt)
	}
	if got := Match(d, reviewSession(Place{System: SystemPersona}, true, ActorMain, "2026-12-06")); !got.Shown {
		t.Errorf("M1-D person fact should show in main: %s", got.Reason)
	}
}

// TestReviewM2UnresolvedReachStaysUnstated pins ruling R2: a reach reading
// that cannot land on a concrete place/role keeps the dimension unstated with
// a basis trace, instead of producing an empty limited set.
func TestReviewM2UnresolvedReachStaysUnstated(t *testing.T) {
	// ReachProject with no workspace stamp.
	p := ComputeApplicability(ApplicabilityInput{
		ID:    "m2-place",
		Reach: entry.ReachProject,
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/1", Day: "2026-12-01",
		}},
	})
	if p.Place.Value != TriUnstated || len(p.Place.LimitedTo) != 0 {
		t.Fatalf("M2 place value=%q limited=%+v, want unstated/empty", p.Place.Value, p.Place.LimitedTo)
	}
	if !containsString(p.Place.Basis, "reach_project") {
		t.Errorf("M2 basis=%v missing reach_project", p.Place.Basis)
	}
	got := Match(p, reviewSession(reviewPersonaProject("project-beta"), false, ActorMain, "2026-12-06"))
	if !got.Shown || !got.Cite || !strings.Contains(got.CitationNote, "chats/1") {
		t.Errorf("M2 unresolved reach must show with citation: shown=%v cite=%v note=%q", got.Shown, got.Cite, got.CitationNote)
	}

	// ReachOneOff with no unit ref resolves no task node AND must not
	// masquerade as a main root to suppress citations (N5 Trigger A).
	oneOff := ComputeApplicability(ApplicabilityInput{
		ID:       "m2-oneoff",
		Reach:    entry.ReachOneOff,
		Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Day: "2026-12-01"}},
	})
	if oneOff.Place.Value != TriUnstated {
		t.Errorf("M2 one-off value=%q, want unstated", oneOff.Place.Value)
	}
	if gotOneOff := Match(oneOff, reviewSession(reviewPersonaProject("project-beta"), false, ActorMain, "2026-12-06")); !gotOneOff.Shown || !gotOneOff.Cite {
		t.Errorf("M2/N5 unlocated S1 without ref must cite in beta: shown=%v cite=%v note=%q", gotOneOff.Shown, gotOneOff.Cite, gotOneOff.CitationNote)
	}

	// Cross-project is basis-only.
	cross := ComputeApplicability(ApplicabilityInput{ID: "m2-cross", Reach: entry.ReachCrossProject})
	if cross.Place.Value != TriUnstated || !containsString(cross.Place.Basis, "reach_cross_project_claim") {
		t.Errorf("M2 cross value=%q basis=%v", cross.Place.Value, cross.Place.Basis)
	}

	// Blank addressed actors normalize to no role limit.
	actors := ComputeApplicability(ApplicabilityInput{
		ID:              "m2-actor",
		AddressedActors: []ActorRole{"", "  "},
	})
	if actors.Actor.Value != TriUnstated || len(actors.Actor.LimitedTo) != 0 {
		t.Fatalf("M2 actor value=%q limited=%+v", actors.Actor.Value, actors.Actor.LimitedTo)
	}
}

// TestReviewM3OrderedCorrectionStateMachine pins ruling R3 and the M3 fixes:
// append-order override, revocation chains, limited-entry widening and the
// actor dimension closed loop.
func TestReviewM3OrderedCorrectionStateMachine(t *testing.T) {
	alphaBase := func() ApplicabilityInput {
		return ApplicabilityInput{
			ID:            "m3-limited",
			Scopes:        []entry.Scope{{Kind: entry.ScopeProject, Name: "project-alpha"}},
			KnownProjects: []string{"project-alpha"},
			Evidence: []entry.Evidence{{
				Source: entry.SrcAssistant, Ref: "chats/m3", Day: "2026-12-01", Workspace: "project-alpha",
			}},
		}
	}
	beta := reviewPersonaProject("project-beta")
	gamma := reviewPersonaProject("project-gamma")

	// 1. HereToo on a limited entry widens the allowed set.
	widen := alphaBase()
	widen.Corrections = []ApplicabilityCorrection{{
		ID: "w1", Type: ApplicabilityHereToo, Dimension: CorrectionDimensionPlace,
		Place: &Place{System: SystemPersona, Project: "project-beta"},
	}}
	wApp := ComputeApplicability(widen)
	if wApp.Place.Value != TriLimited || !containsPlace(wApp.Place.LimitedTo, beta) {
		t.Fatalf("M3.1 limited=%+v want alpha+beta", wApp.Place.LimitedTo)
	}
	if got := Match(wApp, reviewSession(beta, false, ActorMain, "2026-12-06")); !got.Shown {
		t.Errorf("M3.1 beta must be widened in: %s %s", got.Reason, got.Detail)
	}
	// Revoking the widen restores the hide.
	widenRevoked := widen
	widenRevoked.Corrections = append(append([]ApplicabilityCorrection{}, widen.Corrections...),
		ApplicabilityCorrection{ID: "w2", Type: ApplicabilityRevoke, Revokes: "w1"})
	wrApp := ComputeApplicability(widenRevoked)
	if containsPlace(wrApp.Place.LimitedTo, beta) {
		t.Fatalf("M3.1 after revoke LimitedTo=%+v still has beta", wrApp.Place.LimitedTo)
	}
	if got := Match(wrApp, reviewSession(beta, false, ActorMain, "2026-12-06")); got.Shown || got.Reason != HidePlaceMismatch {
		t.Errorf("M3.1 beta after revoke: shown=%v reason=%q want place_mismatch", got.Shown, got.Reason)
	}

	// 2. Same target: narrow then widen -> later widen lifts exclusion.
	orderNW := ComputeApplicability(ApplicabilityInput{Corrections: []ApplicabilityCorrection{
		{ID: "n1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionPlace, Place: &beta},
		{ID: "h1", Type: ApplicabilityHereToo, Dimension: CorrectionDimensionPlace, Place: &beta},
	}})
	if len(orderNW.Place.NotApplicableAt) != 0 {
		t.Errorf("M3.2 narrow-then-widen exclusions=%+v want empty", orderNW.Place.NotApplicableAt)
	}
	if got := Match(orderNW, reviewSession(beta, false, ActorMain, "2026-12-06")); !got.Shown {
		t.Errorf("M3.2 beta should show after later widen: %s", got.Reason)
	}

	// 3. Same target: widen then narrow -> later narrow excludes.
	orderWN := ComputeApplicability(ApplicabilityInput{Corrections: []ApplicabilityCorrection{
		{ID: "h1", Type: ApplicabilityHereToo, Dimension: CorrectionDimensionPlace, Place: &beta},
		{ID: "n1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionPlace, Place: &beta},
	}})
	if !containsPlace(orderWN.Place.NotApplicableAt, beta) {
		t.Errorf("M3.3 exclusions=%+v want beta", orderWN.Place.NotApplicableAt)
	}
	if got := Match(orderWN, reviewSession(beta, false, ActorMain, "2026-12-06")); got.Shown || got.Reason != HidePlaceCorrected {
		t.Errorf("M3.3 beta after later narrow: shown=%v reason=%q", got.Shown, got.Reason)
	}

	// 4. R3 order one: local B exclusion then direct global everywhere clears it.
	globalAfterLocal := ComputeApplicability(ApplicabilityInput{Corrections: []ApplicabilityCorrection{
		{ID: "n1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionPlace, Place: &beta},
		{ID: "g1", Type: ApplicabilityHereToo, Dimension: CorrectionDimensionPlace, All: true, DirectUser: true},
	}})
	if globalAfterLocal.Place.Value != TriUnlimited || len(globalAfterLocal.Place.NotApplicableAt) != 0 {
		t.Fatalf("M3.4 value=%q exclusions=%+v want unlimited/empty", globalAfterLocal.Place.Value, globalAfterLocal.Place.NotApplicableAt)
	}
	if got := Match(globalAfterLocal, reviewSession(beta, false, ActorMain, "2026-12-06")); !got.Shown {
		t.Errorf("M3.4 B must be cleared by later global widen: %s", got.Reason)
	}
	if got := Match(globalAfterLocal, reviewSession(gamma, false, ActorMain, "2026-12-06")); !got.Shown {
		t.Errorf("M3.4 C should show: %s", got.Reason)
	}

	// 5. R3 order two: direct global everywhere then local B exclusion persists.
	localAfterGlobal := ComputeApplicability(ApplicabilityInput{Corrections: []ApplicabilityCorrection{
		{ID: "g1", Type: ApplicabilityHereToo, Dimension: CorrectionDimensionPlace, All: true, DirectUser: true},
		{ID: "n1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionPlace, Place: &beta},
	}})
	if localAfterGlobal.Place.Value != TriUnlimited || !containsPlace(localAfterGlobal.Place.NotApplicableAt, beta) {
		t.Fatalf("M3.5 value=%q exclusions=%+v want unlimited with B excluded", localAfterGlobal.Place.Value, localAfterGlobal.Place.NotApplicableAt)
	}
	if got := Match(localAfterGlobal, reviewSession(beta, false, ActorMain, "2026-12-06")); got.Shown || got.Reason != HidePlaceCorrected {
		t.Errorf("M3.5 B must stay excluded: shown=%v reason=%q", got.Shown, got.Reason)
	}
	if got := Match(localAfterGlobal, reviewSession(gamma, false, ActorMain, "2026-12-06")); !got.Shown {
		t.Errorf("M3.5 C should show: %s", got.Reason)
	}

	// 6. Revoke a narrow correction restores the place.
	revokedNarrow := ComputeApplicability(ApplicabilityInput{Corrections: []ApplicabilityCorrection{
		{ID: "n1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionPlace, Place: &beta},
		{ID: "r1", Type: ApplicabilityRevoke, Revokes: "n1"},
	}})
	if len(revokedNarrow.Place.NotApplicableAt) != 0 {
		t.Errorf("M3.6 exclusions=%+v want empty after revoke", revokedNarrow.Place.NotApplicableAt)
	}
	if got := Match(revokedNarrow, reviewSession(beta, false, ActorMain, "2026-12-06")); !got.Shown {
		t.Errorf("M3.6 beta should show after revoke: %s", got.Reason)
	}

	// 7. Revoke of a revoke restores the original exclusion.
	revokeOfRevoke := ComputeApplicability(ApplicabilityInput{Corrections: []ApplicabilityCorrection{
		{ID: "n1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionPlace, Place: &beta},
		{ID: "r1", Type: ApplicabilityRevoke, Revokes: "n1"},
		{ID: "r2", Type: ApplicabilityRevoke, Revokes: "r1"},
	}})
	if !containsPlace(revokeOfRevoke.Place.NotApplicableAt, beta) {
		t.Errorf("M3.7 exclusions=%+v want beta restored", revokeOfRevoke.Place.NotApplicableAt)
	}
	if got := Match(revokeOfRevoke, reviewSession(beta, false, ActorMain, "2026-12-06")); got.Shown || got.Reason != HidePlaceCorrected {
		t.Errorf("M3.7 beta should be excluded again: shown=%v reason=%q", got.Shown, got.Reason)
	}

	// 8. A revoke written before its target has no effect.
	earlyRevoke := ComputeApplicability(ApplicabilityInput{Corrections: []ApplicabilityCorrection{
		{ID: "r0", Type: ApplicabilityRevoke, Revokes: "n1"},
		{ID: "n1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionPlace, Place: &beta},
	}})
	if !containsPlace(earlyRevoke.Place.NotApplicableAt, beta) {
		t.Errorf("M3.8 early revoke must not cancel later event: exclusions=%+v", earlyRevoke.Place.NotApplicableAt)
	}

	// 9. Actor dimension: HereToo widens a worker-limited entry to leader.
	actorApp := ComputeApplicability(ApplicabilityInput{
		AddressedActors: []ActorRole{ActorWorker},
		Corrections: []ApplicabilityCorrection{{
			ID: "aw1", Type: ApplicabilityHereToo, Dimension: CorrectionDimensionActor, Actor: ActorLeader,
		}},
	})
	if actorApp.Actor.Value != TriLimited || !roleIn(ActorLeader, actorApp.Actor.LimitedTo) || !roleIn(ActorWorker, actorApp.Actor.LimitedTo) {
		t.Fatalf("M3.9 actor limited=%+v want worker+leader", actorApp.Actor.LimitedTo)
	}
	if got := Match(actorApp, reviewSession(Place{System: SystemPersona}, false, ActorLeader, "2026-12-06")); !got.Shown {
		t.Errorf("M3.9 leader session should show: %s", got.Detail)
	}

	// 10. Actor same-target order overrides.
	actorNW := ComputeApplicability(ApplicabilityInput{Corrections: []ApplicabilityCorrection{
		{ID: "an1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionActor, Actor: ActorLeader},
		{ID: "ah1", Type: ApplicabilityHereToo, Dimension: CorrectionDimensionActor, Actor: ActorLeader},
	}})
	if roleIn(ActorLeader, actorNW.Actor.Excluded) {
		t.Errorf("M3.10 narrow-then-widen actor excluded=%+v", actorNW.Actor.Excluded)
	}
	if got := Match(actorNW, reviewSession(Place{System: SystemPersona}, false, ActorLeader, "2026-12-06")); !got.Shown {
		t.Errorf("M3.10 leader should show after widen: %s", got.Reason)
	}
	actorWN := ComputeApplicability(ApplicabilityInput{Corrections: []ApplicabilityCorrection{
		{ID: "ah1", Type: ApplicabilityHereToo, Dimension: CorrectionDimensionActor, Actor: ActorLeader},
		{ID: "an1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionActor, Actor: ActorLeader},
	}})
	if !roleIn(ActorLeader, actorWN.Actor.Excluded) {
		t.Errorf("M3.10 widen-then-narrow actor excluded=%+v want leader", actorWN.Actor.Excluded)
	}
	if got := Match(actorWN, reviewSession(Place{System: SystemPersona}, false, ActorLeader, "2026-12-06")); got.Shown || got.Reason != HideActorCorrected {
		t.Errorf("M3.10 leader after narrow: shown=%v reason=%q", got.Shown, got.Reason)
	}

	// 11. Direct global actor widening is unlimited with empty role set.
	actorGlobal := ComputeApplicability(ApplicabilityInput{
		AddressedActors: []ActorRole{ActorWorker},
		Corrections: []ApplicabilityCorrection{{
			ID: "ag1", Type: ApplicabilityHereToo, Dimension: CorrectionDimensionActor, All: true, DirectUser: true,
		}},
	})
	if actorGlobal.Actor.Value != TriUnlimited || len(actorGlobal.Actor.LimitedTo) != 0 {
		t.Fatalf("M3.11 actor value=%q limited=%+v", actorGlobal.Actor.Value, actorGlobal.Actor.LimitedTo)
	}
	if got := Match(actorGlobal, reviewSession(Place{System: SystemPersona}, false, ActorLeader, "2026-12-06")); !got.Shown {
		t.Errorf("M3.11 any actor should show: %s", got.Reason)
	}

	// 12. Global place narrow followed by a concrete widen lifts the global
	// exclusion only at the widened target (ordered override principle).
	globalNarrowLocalWiden := ComputeApplicability(ApplicabilityInput{Corrections: []ApplicabilityCorrection{
		{ID: "na", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionPlace, All: true},
		{ID: "hb", Type: ApplicabilityHereToo, Dimension: CorrectionDimensionPlace, Place: &beta},
	}})
	if !globalNarrowLocalWiden.Place.ExcludeAll || !containsPlace(globalNarrowLocalWiden.Place.WidenedTo, beta) {
		t.Fatalf("M3.12 ExcludeAll=%v widened=%+v", globalNarrowLocalWiden.Place.ExcludeAll, globalNarrowLocalWiden.Place.WidenedTo)
	}
	if got := Match(globalNarrowLocalWiden, reviewSession(beta, false, ActorMain, "2026-12-06")); !got.Shown {
		t.Errorf("M3.12 B should be lifted by later widen: %s", got.Reason)
	}
	if got := Match(globalNarrowLocalWiden, reviewSession(gamma, false, ActorMain, "2026-12-06")); got.Shown || got.Reason != HidePlaceCorrected {
		t.Errorf("M3.12 C must stay globally excluded: shown=%v reason=%q", got.Shown, got.Reason)
	}
}

// TestReviewM4PlaceGeometry pins the geometry fixes and rulings R4①-⑤.
func TestReviewM4PlaceGeometry(t *testing.T) {
	// 1. An unlocated S3 row keeps its unit task coordinate and must not
	//    suppress the citation across the system like a main root.
	unlocated := ComputeApplicability(ApplicabilityInput{
		ID: "m4-1",
		Evidence: []entry.Evidence{{
			Source: entry.SrcAgent, Ref: "agents/1", Day: "2026-12-02", SessionClass: entry.SessionDispatchedTask,
		}},
	})
	if len(unlocated.Place.UsedAt) != 1 || unlocated.Place.UsedAt[0].Task != "agents/1" {
		t.Fatalf("M4.1 UsedAt=%+v want task coordinate agents/1", unlocated.Place.UsedAt)
	}
	got := Match(unlocated, reviewSession(reviewPersonaProject("project-beta"), false, ActorWorker, "2026-12-06"))
	if !got.Shown || !got.Cite {
		t.Fatalf("M4.1 unlocated agent evidence must cite: shown=%v cite=%v", got.Shown, got.Cite)
	}

	// 2. Space bridge: evidence with Space+Project matches sessions that omit
	//    Space (project-only or a task under the project) -> no citation.
	spaced := ComputeApplicability(ApplicabilityInput{
		ID: "m4-2",
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/m4-2", Day: "2026-12-01",
			Space: "work", Workspace: "project-alpha",
		}},
	})
	for name, sess := range map[string]SessionFacts{
		"project-only": {Place: Place{System: SystemPersona, Project: "project-alpha"}, Now: "2026-12-06"},
		"project-task": {Place: Place{System: SystemPersona, Project: "project-alpha", Task: "chats/task-1"}, Now: "2026-12-06"},
		"same-space":   {Place: Place{System: SystemPersona, Space: "work", Project: "project-alpha"}, Now: "2026-12-06"},
	} {
		got := Match(spaced, sess)
		if !got.Shown || got.Cite {
			t.Errorf("M4.2 %s: shown=%v cite=%v note=%q want evidenced here", name, got.Shown, got.Cite, got.CitationNote)
		}
	}
	gotOther := Match(spaced, reviewSession(reviewPersonaProject("project-beta"), false, ActorMain, "2026-12-06"))
	if !gotOther.Shown || !gotOther.Cite || !strings.Contains(gotOther.CitationNote, "project-alpha") {
		t.Errorf("M4.2 beta: shown=%v cite=%v note=%q", gotOther.Shown, gotOther.Cite, gotOther.CitationNote)
	}

	// 3. A space+project correction exclusion covers a lower task whose session
	//    omits Space (missing middle level does not break containment).
	excl := ComputeApplicability(ApplicabilityInput{Corrections: []ApplicabilityCorrection{{
		ID: "x1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionPlace,
		Place: &Place{System: SystemPersona, Space: "work", Project: "project-alpha"},
	}}})
	for _, sess := range []SessionFacts{
		reviewSession(Place{System: SystemPersona, Project: "project-alpha", Task: "chats/t1"}, false, ActorWorker, "2026-12-06"),
		reviewSession(Place{System: SystemPersona, Space: "work", Project: "project-alpha", Task: "chats/t2"}, false, ActorWorker, "2026-12-06"),
	} {
		got := Match(excl, sess)
		if got.Shown || got.Reason != HidePlaceCorrected {
			t.Errorf("M4.3 exclusion must cover descendants: shown=%v reason=%q", got.Shown, got.Reason)
		}
	}
	if got := Match(excl, reviewSession(reviewPersonaProject("project-beta"), false, ActorMain, "2026-12-06")); !got.Shown {
		t.Errorf("M4.3 unrelated project should show: %s", got.Reason)
	}

	// 4. Main conversation carrying a configured space name still matches a
	//    constraint that names a business space (main checks system only).
	mainSpaceApp := ComputeApplicability(ApplicabilityInput{
		ID:    "m4-4",
		Reach: entry.ReachProject,
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/m4-4", Day: "2026-12-01",
			Space: "work", Workspace: "project-alpha",
		}},
		MainSpaceNames: []string{"main"},
	})
	if !containsPlace(mainSpaceApp.Place.LimitedTo, Place{System: SystemPersona, Space: "work", Project: "project-alpha"}) {
		t.Fatalf("M4.4 LimitedTo=%+v want space+project node", mainSpaceApp.Place.LimitedTo)
	}
	mainWithSpace := reviewSession(Place{System: SystemPersona, Space: "main"}, true, ActorMain, "2026-12-06")
	if got := Match(mainSpaceApp, mainWithSpace); !got.Shown {
		t.Errorf("M4.4 main with space=main must match same-system constraint: %s", got.Detail)
	}

	// 5. A non-main system-only coarse session against a concrete constraint is
	//    carried with place_unverified (R4④), not treated as the system root.
	coarse := reviewSession(Place{System: SystemPersona}, false, ActorBackground, "2026-12-06")
	gotCoarse := Match(mainSpaceApp, coarse)
	if !gotCoarse.Shown || !gotCoarse.PlaceUnverified {
		t.Errorf("M4.5 coarse session: shown=%v unverified=%v want shown+mark", gotCoarse.Shown, gotCoarse.PlaceUnverified)
	}

	// 6. Empty session system: unknown -> carry + mark (R4⑤).
	emptySys := reviewSession(Place{}, false, ActorMain, "2026-12-06")
	gotEmpty := Match(mainSpaceApp, emptySys)
	if !gotEmpty.Shown || !gotEmpty.PlaceUnverified {
		t.Errorf("M4.6 empty session system: shown=%v unverified=%v", gotEmpty.Shown, gotEmpty.PlaceUnverified)
	}

	// 7. A constraint with an empty system is unknown: no exclusion, mark.
	unknownConstraint := ComputeApplicability(ApplicabilityInput{
		ID:            "m4-7",
		Scopes:        []entry.Scope{{Kind: entry.ScopeProject, Name: "old-ws"}},
		KnownProjects: []string{"old-ws"},
	})
	if !unknownConstraint.Place.SystemUnknown {
		t.Fatal("M4.7 expected Place.SystemUnknown for empty-system scope")
	}
	gotUC := Match(unknownConstraint, reviewSession(reviewPersonaProject("project-alpha"), false, ActorMain, "2026-12-06"))
	if !gotUC.Shown || !gotUC.PlaceUnverified {
		t.Errorf("M4.7 empty-system constraint: shown=%v unverified=%v", gotUC.Shown, gotUC.PlaceUnverified)
	}

	// 8. Cross-system same project name stays a hard mismatch.
	cross := ComputeApplicability(ApplicabilityInput{
		Scopes:        []entry.Scope{{Kind: entry.ScopeProject, Name: "project-alpha"}},
		KnownProjects: []string{"project-alpha"},
		Evidence: []entry.Evidence{{
			Source: "legacy-archive", Ref: "archive/m4-8", Day: "2026-11-18", Workspace: "project-alpha",
		}},
	})
	if got := Match(cross, reviewSession(reviewPersonaProject("project-alpha"), false, ActorMain, "2026-12-06")); got.Shown || got.Reason != HidePlaceMismatch {
		t.Errorf("M4.8 cross-system same name: shown=%v reason=%q", got.Shown, got.Reason)
	}

	// 9. Both sides name different spaces at the same project: conflict.
	spaceConflict := ComputeApplicability(ApplicabilityInput{Corrections: []ApplicabilityCorrection{{
		ID: "sc1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionPlace,
		Place: &Place{System: SystemPersona, Space: "work", Project: "project-alpha"},
	}}})
	conflictSess := reviewSession(Place{System: SystemPersona, Space: "life", Project: "project-alpha"}, false, ActorMain, "2026-12-06")
	if got := Match(spaceConflict, conflictSess); !got.Shown {
		t.Errorf("M4.9 different named spaces must not be excluded: %s", got.Reason)
	}
}

// TestReviewM5SeedOnlyOrigins pins ruling R5: seed-only entries keep their
// origin as system/citation, the seed and evidence spellings of one archive
// share one system key, and case is normalized.
func TestReviewM5SeedOnlyOrigins(t *testing.T) {
	// 1. Seed-only project scope must carry the seed system and stay isolated
	//    from the persona main conversation (no leak), even without KnownProjects (RE1-F8).
	seedProject := ComputeApplicability(ApplicabilityInput{
		ID:     "m5-1",
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "old-ws"}},
		Seed:   &entry.SeedInfo{Source: "legacy-archive", ID: "r1", Kind: "rule", Confirmed: "2026-11-10"},
	})
	if len(seedProject.Place.LimitedTo) != 1 || seedProject.Place.LimitedTo[0].System != "legacy-archive" {
		t.Fatalf("M5.1 LimitedTo=%+v want legacy-archive/old-ws", seedProject.Place.LimitedTo)
	}
	if got := Match(seedProject, reviewSession(Place{System: SystemPersona}, true, ActorMain, "2026-12-06")); got.Shown || got.Reason != HidePlaceMismatch {
		t.Errorf("M5.1 seed-only old workspace in main: shown=%v reason=%q", got.Shown, got.Reason)
	}

	// 2. Seed-only legacy global default: unstated but with the origin citation.
	seedGlobal := ComputeApplicability(ApplicabilityInput{
		ID:                  "m5-2",
		Scopes:              []entry.Scope{{Kind: entry.ScopeGlobal}},
		LegacyDefaultGlobal: true,
		Seed:                &entry.SeedInfo{Source: "legacy-archive", ID: "r2", Kind: "rule", Confirmed: "2026-11-10"},
	})
	if seedGlobal.Place.Value != TriUnstated || len(seedGlobal.Citations) != 1 {
		t.Fatalf("M5.2 value=%q citations=%+v", seedGlobal.Place.Value, seedGlobal.Citations)
	}
	if seedGlobal.Citations[0].System != "legacy-archive" {
		t.Errorf("M5.2 citation system=%q want legacy-archive", seedGlobal.Citations[0].System)
	}
	got := Match(seedGlobal, reviewSession(Place{System: SystemPersona}, true, ActorMain, "2026-12-06"))
	if !got.Shown || !got.Cite || !strings.Contains(got.CitationNote, "legacy-archive") {
		t.Errorf("M5.2 main match: shown=%v cite=%v note=%q", got.Shown, got.Cite, got.CitationNote)
	}

	// 3. seed/<origin> ref and <origin> source spellings unify to one key;
	//    no "seed:" prefix may appear in the JSON output.
	unified := ComputeApplicability(ApplicabilityInput{
		ID:     "m5-3",
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "old-ws"}},
		Seed:   &entry.SeedInfo{Source: "legacy-archive", ID: "r1", Kind: "rule", Confirmed: "2026-11-10"},
		Evidence: []entry.Evidence{
			{Source: "seed", Ref: "seed/legacy-archive/r1", Day: "2026-11-10"},
			{Source: "legacy-archive", Ref: "archive/ws-1", Day: "2026-11-18", Workspace: "old-ws"},
		},
	})
	b, err := json.Marshal(unified)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "seed:") {
		t.Errorf("M5.3 output still contains split seed: key: %s", b)
	}
	if !containsPlace(unified.Place.LimitedTo, Place{System: "legacy-archive", Project: "old-ws"}) {
		t.Errorf("M5.3 LimitedTo=%+v want unified legacy-archive node", unified.Place.LimitedTo)
	}

	// 4. Seed source case is normalized.
	seedCase := ComputeApplicability(ApplicabilityInput{
		ID:   "m5-4",
		Seed: &entry.SeedInfo{Source: "Legacy-Archive", ID: "r3", Confirmed: "2026-11-10"},
	})
	if len(seedCase.Citations) != 1 || seedCase.Citations[0].System != "legacy-archive" {
		t.Errorf("M5.4 citation=%+v want normalized legacy-archive", seedCase.Citations)
	}
}

// TestReviewM6TimeValueAndAdapter pins ruling R6 and the M6 adapter fixes.
func TestReviewM6TimeValueAndAdapter(t *testing.T) {
	empty := ComputeApplicability(ApplicabilityInput{})
	if empty.Time.Value != TriUnstated {
		t.Errorf("M6 empty time value=%q want unstated", empty.Time.Value)
	}
	withEnd := ComputeApplicability(ApplicabilityInput{Vt: &entry.ValidTime{T: "2026-11-30", P: entry.VTPrecDay}})
	if withEnd.Time.Value != TriLimited {
		t.Errorf("M6 vt end value=%q want limited", withEnd.Time.Value)
	}
	withTodo := ComputeApplicability(ApplicabilityInput{TodoEnd: &TodoEndRef{TodoID: "t1"}})
	if withTodo.Time.Value != TriLimited {
		t.Errorf("M6 todo ref value=%q want limited", withTodo.Time.Value)
	}
	lastingOnly := ComputeApplicability(ApplicabilityInput{Horizon: entry.HorizonLasting})
	if lastingOnly.Time.Value != TriUnstated || lastingOnly.Time.RoughHorizon != entry.HorizonLasting {
		t.Errorf("M6 model lasting must not unlimited: value=%q horizon=%q", lastingOnly.Time.Value, lastingOnly.Time.RoughHorizon)
	}
	directLong := ComputeApplicability(ApplicabilityInput{TimeUnlimitedStated: true, Horizon: entry.HorizonLasting})
	if directLong.Time.Value != TriUnlimited {
		t.Errorf("M6 direct long-term value=%q want unlimited", directLong.Time.Value)
	}
	// Unlimited time never expires even far in the future.
	if got := Match(directLong, reviewSession(Place{System: SystemPersona}, true, ActorMain, "2099-01-01")); !got.Shown {
		t.Errorf("M6 unlimited time must not expire: %s", got.Reason)
	}

	// Nil entry adapter is safe and yields a computable empty input.
	nilIn := ApplicabilityFromEntry(nil, true, nil, nil)
	nilApp := ComputeApplicability(nilIn)
	if nilApp.Place.Value != TriUnstated || nilApp.Actor.Value != TriUnstated || nilApp.Time.Value != TriUnstated {
		t.Fatalf("M6 nil adapter produced non-unstated readings: %+v %+v %+v", nilApp.Place.Value, nilApp.Actor.Value, nilApp.Time.Value)
	}

	// Legacy entry with only the old ValidTo field still expires.
	oldValidTo := ApplicabilityFromEntry(&entry.Entry{ID: "old", ValidTo: "2026-11-30"}, false, nil, nil)
	if oldValidTo.Vt == nil || oldValidTo.Vt.T != "2026-11-30" {
		t.Fatalf("M6 old ValidTo not projected: %+v", oldValidTo.Vt)
	}
	oldApp := ComputeApplicability(oldValidTo)
	if got := Match(oldApp, reviewSession(Place{System: SystemPersona}, true, ActorMain, "2026-12-06")); got.Shown || got.Reason != HideExpired {
		t.Errorf("M6 old ValidTo expiry: shown=%v reason=%q", got.Shown, got.Reason)
	}

	// Valid-from in the future: the start bound is not yet covered.
	futureFrom := ComputeApplicability(ApplicabilityInput{Vt: &entry.ValidTime{F: "2026-12-31", P: entry.VTPrecDay}})
	if got := Match(futureFrom, reviewSession(Place{System: SystemPersona}, true, ActorMain, "2026-12-06")); got.Shown || got.Reason != HideExpired {
		t.Errorf("M6 future F: shown=%v reason=%q want expired", got.Shown, got.Reason)
	}
}

// TestReviewS1ActorNormalizationAndUnknown pins S1 and ruling R7.
func TestReviewS1ActorNormalizationAndUnknown(t *testing.T) {
	app := ComputeApplicability(ApplicabilityInput{AddressedActors: []ActorRole{ActorWorker}})
	for _, raw := range []ActorRole{" Worker ", "WORKER", "worker"} {
		got := Match(app, reviewSession(Place{System: SystemPersona}, false, raw, "2026-12-06"))
		if !got.Shown {
			t.Errorf("S1 actor %q normalized should match worker: %s", raw, got.Detail)
		}
	}
	unknown := Match(app, reviewSession(Place{System: SystemPersona}, false, "", "2026-12-06"))
	if !unknown.Shown || !unknown.ActorUnverified {
		t.Errorf("R7 empty actor: shown=%v unverified=%v want shown+mark", unknown.Shown, unknown.ActorUnverified)
	}

	// Normalized actor also hits Excluded (S1).
	exclApp := ComputeApplicability(ApplicabilityInput{
		Corrections: []ApplicabilityCorrection{{
			ID: "ax1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionActor, Actor: ActorWorker,
		}},
	})
	for _, raw := range []ActorRole{" Worker ", "WORKER"} {
		got := Match(exclApp, reviewSession(Place{System: SystemPersona}, false, raw, "2026-12-06"))
		if got.Shown || got.Reason != HideActorCorrected {
			t.Errorf("S1 excluded actor %q: shown=%v reason=%q want actor_corrected", raw, got.Shown, got.Reason)
		}
	}
}

// TestReviewS3DeterministicDisplayAndCitationsCopy pins S3.
func TestReviewS3DeterministicDisplayAndCitationsCopy(t *testing.T) {
	mk := func(order []entry.Evidence) Applicability {
		return ComputeApplicability(ApplicabilityInput{ID: "s3", Evidence: order})
	}
	evUpperFirst := []entry.Evidence{
		{Source: entry.SrcAssistant, Ref: "chats/a", Day: "2026-12-01", Workspace: "Project-Alpha"},
		{Source: entry.SrcAssistant, Ref: "chats/b", Day: "2026-12-01", Workspace: "project-alpha"},
	}
	evLowerFirst := []entry.Evidence{evUpperFirst[1], evUpperFirst[0]}
	b1, _ := json.Marshal(mk(evUpperFirst))
	b2, _ := json.Marshal(mk(evLowerFirst))
	if !bytes.Equal(b1, b2) {
		t.Fatalf("S3 casing/order changed bytes:\n%s\n%s", b1, b2)
	}

	app := ComputeApplicability(ApplicabilityInput{
		ID:       "s3-copy",
		Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/c", Day: "2026-12-01", Workspace: "project-alpha"}},
	})
	got := Match(app, reviewSession(reviewPersonaProject("project-alpha"), false, ActorMain, "2026-12-06"))
	if len(got.Citations) != 1 {
		t.Fatalf("S3 citations len=%d", len(got.Citations))
	}
	got.Citations[0].Ref = "MUTATED-BY-CALLER"
	if app.Citations[0].Ref == "MUTATED-BY-CALLER" {
		t.Fatal("S3 MatchResult.Citations aliases the Applicability citations slice")
	}
}

// TestReviewS4BlindSpots covers the remaining S4-mandated gaps.
func TestReviewS4BlindSpots(t *testing.T) {
	// Multiple non-correction sightings at distinct places never promote the
	// unstated place value to unlimited.
	multi := ComputeApplicability(ApplicabilityInput{
		ID: "s4-multi",
		Evidence: []entry.Evidence{
			{Source: entry.SrcAssistant, Ref: "chats/1", Day: "2026-12-01", Workspace: "project-alpha"},
			{Source: entry.SrcAssistant, Ref: "chats/2", Day: "2026-12-02", Workspace: "project-beta"},
			{Source: entry.SrcAssistant, Ref: "chats/3", Day: "2026-12-03", Workspace: "project-gamma"},
		},
	})
	if multi.Place.Value != TriUnstated || len(multi.Place.UsedAt) != 3 {
		t.Fatalf("S4 multi-sighting value=%q used=%+v", multi.Place.Value, multi.Place.UsedAt)
	}

	// All:true without DirectUser must not promote a limited or unstated read.
	lowGradeGlobal := ComputeApplicability(ApplicabilityInput{
		Scopes:        []entry.Scope{{Kind: entry.ScopeProject, Name: "project-alpha"}},
		KnownProjects: []string{"project-alpha"},
		Corrections:   []ApplicabilityCorrection{{ID: "g", Type: ApplicabilityHereToo, All: true}},
	})
	if lowGradeGlobal.Place.Value != TriLimited || containsString(lowGradeGlobal.Place.Basis, "place_global_here_too_not_direct") == false {
		t.Errorf("S4 low-grade global on limited: value=%q basis=%v", lowGradeGlobal.Place.Value, lowGradeGlobal.Place.Basis)
	}
	lowGradeUnstated := ComputeApplicability(ApplicabilityInput{
		Corrections: []ApplicabilityCorrection{{ID: "g", Type: ApplicabilityHereToo, All: true}},
	})
	if lowGradeUnstated.Place.Value != TriUnstated {
		t.Errorf("S4 low-grade global on unstated: value=%q want unstated", lowGradeUnstated.Place.Value)
	}

	// Completely empty input computes and matches without panic and is stable.
	emptyApp := ComputeApplicability(ApplicabilityInput{})
	eb, err := json.Marshal(emptyApp)
	if err != nil {
		t.Fatal(err)
	}
	emptyMatch := Match(emptyApp, SessionFacts{Now: "2026-12-06"})
	if !emptyMatch.Shown || emptyMatch.Cite || len(emptyMatch.Citations) != 0 {
		t.Errorf("S4 empty match: %+v", emptyMatch)
	}
	eb2, _ := json.Marshal(ComputeApplicability(ApplicabilityInput{}))
	if !bytes.Equal(eb, eb2) {
		t.Fatal("S4 empty input not byte-stable")
	}

	// Person fact with no evidence still gets the unlimited place reading.
	personOnly := ComputeApplicability(ApplicabilityInput{PersonFact: true})
	if personOnly.Place.Value != TriUnlimited {
		t.Errorf("S4 person-only value=%q want unlimited", personOnly.Place.Value)
	}
}

func containsString(ss []string, want string) bool {
	for _, s := range ss {
		if s == want {
			return true
		}
	}
	return false
}

// TestReviewN1CoarseSessionChecksSystem pins N1 (ruling R4④): a non-main
// coarse session (system only) must reject foreign-system constraints rather
// than carrying them with PlaceUnverified.
func TestReviewN1CoarseSessionChecksSystem(t *testing.T) {
	now := "2026-12-06"
	foreign := ComputeApplicability(ApplicabilityInput{
		ID:     "n1-foreign",
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "old-ws"}},
		Evidence: []entry.Evidence{{
			Source: "legacy-archive", Ref: "archive/n1", Day: "2026-11-10", Workspace: "old-ws",
		}},
	})
	coarsePersona := reviewSession(Place{System: SystemPersona}, false, ActorBackground, now)
	got := Match(foreign, coarsePersona)
	if got.Shown || got.Reason != HidePlaceMismatch {
		t.Fatalf("N1 coarse persona vs foreign constraint: shown=%v reason=%q unverified=%v, want hidden place_mismatch",
			got.Shown, got.Reason, got.PlaceUnverified)
	}

	// Same-system concrete constraint: carry + PlaceUnverified.
	sameSys := ComputeApplicability(ApplicabilityInput{
		ID:            "n1-same",
		Scopes:        []entry.Scope{{Kind: entry.ScopeProject, Name: "project-alpha"}},
		KnownProjects: []string{"project-alpha"},
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/n1", Day: "2026-12-01", Workspace: "project-alpha",
		}},
	})
	gotSame := Match(sameSys, coarsePersona)
	if !gotSame.Shown || !gotSame.PlaceUnverified {
		t.Errorf("N1 coarse persona vs same-system project: shown=%v unverified=%v want shown+unverified",
			gotSame.Shown, gotSame.PlaceUnverified)
	}

	// Explicit system-level constraint in the same system matches directly (verified).
	widenedToRoot := ComputeApplicability(ApplicabilityInput{
		ID:            "n1-root",
		Scopes:        []entry.Scope{{Kind: entry.ScopeProject, Name: "project-alpha"}},
		KnownProjects: []string{"project-alpha"},
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/n1r", Day: "2026-12-01", Workspace: "project-alpha",
		}},
		Corrections: []ApplicabilityCorrection{{
			ID: "w1", Type: ApplicabilityHereToo, Dimension: CorrectionDimensionPlace,
			Place: &Place{System: SystemPersona},
		}},
	})
	gotRoot := Match(widenedToRoot, coarsePersona)
	if !gotRoot.Shown || gotRoot.PlaceUnverified {
		t.Errorf("N1 coarse persona vs explicit persona root: shown=%v unverified=%v want shown+verified",
			gotRoot.Shown, gotRoot.PlaceUnverified)
	}
}

// TestReviewN2CrossLayerCoverageAndMissingLayerUnverified pins N2:
//   - Space:"life" never excludes or suppresses citations on a Space-omitting
//     project session, and a Space:"work" positive limit carries with
//     PlaceUnverified on a Space-omitting project session;
//   - a ReachOneOff without Workspace never silently matches a project session
//     and hides a different concrete task;
//   - a Project exclusion/evidence never excludes or suppresses citations on a
//     Project-omitting task session.
func TestReviewN2CrossLayerCoverageAndMissingLayerUnverified(t *testing.T) {
	now := "2026-12-06"
	projAlphaNoSpace := reviewSession(Place{System: SystemPersona, Project: "project-alpha"}, false, ActorMain, now)

	// 1. NotHere(Space: "life") vs {persona, project-alpha} (omits Space):
	//    must NOT hide, and must mark PlaceUnverified.
	lifeExcl := ComputeApplicability(ApplicabilityInput{
		ID: "n2-life-excl",
		Corrections: []ApplicabilityCorrection{{
			ID: "n1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionPlace,
			Place: &Place{System: SystemPersona, Space: "life"},
		}},
	})
	gotLifeExcl := Match(lifeExcl, projAlphaNoSpace)
	if !gotLifeExcl.Shown || !gotLifeExcl.PlaceUnverified {
		t.Errorf("N2-A1 NotHere(life) vs alpha(no space): shown=%v unverified=%v reason=%q, want shown+unverified",
			gotLifeExcl.Shown, gotLifeExcl.PlaceUnverified, gotLifeExcl.Reason)
	}
	// With explicit Space:"work", conflict proves not excluded (PlaceUnverified=false).
	if gotWork := Match(lifeExcl, reviewSession(Place{System: SystemPersona, Space: "work", Project: "project-alpha"}, false, ActorMain, now)); !gotWork.Shown || gotWork.PlaceUnverified {
		t.Errorf("N2-A1 NotHere(life) vs work/alpha: shown=%v unverified=%v want shown+verified", gotWork.Shown, gotWork.PlaceUnverified)
	}
	// With explicit Space:"life", excluded.
	if gotLife := Match(lifeExcl, reviewSession(Place{System: SystemPersona, Space: "life", Project: "project-alpha"}, false, ActorMain, now)); gotLife.Shown || gotLife.Reason != HidePlaceCorrected {
		t.Errorf("N2-A1 NotHere(life) vs life/alpha: shown=%v reason=%q want place_corrected", gotLife.Shown, gotLife.Reason)
	}

	// 2. Evidence at Space:"life" vs {persona, project-alpha} (omits Space):
	//    must NOT suppress citation.
	lifeEv := ComputeApplicability(ApplicabilityInput{
		ID: "n2-life-ev",
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/n2-life", Day: "2026-12-01", Space: "life",
		}},
	})
	gotLifeEv := Match(lifeEv, projAlphaNoSpace)
	if !gotLifeEv.Shown || !gotLifeEv.Cite {
		t.Errorf("N2-A2 life evidence vs alpha(no space): shown=%v cite=%v, want shown+cite", gotLifeEv.Shown, gotLifeEv.Cite)
	}

	// 3. Limited to Space:"work" vs {persona, project-alpha} (omits Space):
	//    same system, no conflict, session omits Space -> carry + PlaceUnverified.
	workLimited := ComputeApplicability(ApplicabilityInput{
		ID: "n2-work-limited",
		Corrections: []ApplicabilityCorrection{
			{ID: "na", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionPlace, All: true},
			{ID: "hw", Type: ApplicabilityHereToo, Dimension: CorrectionDimensionPlace, Place: &Place{System: SystemPersona, Space: "work"}},
		},
	})
	gotWorkLim := Match(workLimited, projAlphaNoSpace)
	if !gotWorkLim.Shown || !gotWorkLim.PlaceUnverified {
		t.Errorf("N2-A3 limited(work) vs alpha(no space): shown=%v unverified=%v reason=%q, want shown+unverified",
			gotWorkLim.Shown, gotWorkLim.PlaceUnverified, gotWorkLim.Reason)
	}
	if gotWorkExact := Match(workLimited, reviewSession(Place{System: SystemPersona, Space: "work", Project: "project-alpha"}, false, ActorMain, now)); !gotWorkExact.Shown || gotWorkExact.PlaceUnverified {
		t.Errorf("N2-A3 limited(work) vs work/alpha: shown=%v unverified=%v want shown+verified", gotWorkExact.Shown, gotWorkExact.PlaceUnverified)
	}
	if gotLifeMismatch := Match(workLimited, reviewSession(Place{System: SystemPersona, Space: "life", Project: "project-alpha"}, false, ActorMain, now)); gotLifeMismatch.Shown {
		t.Errorf("N2-A3 limited(work) vs life/alpha: shown=%v want hidden", gotLifeMismatch.Shown)
	}

	// 4. ReachOneOff without Workspace ({persona, Task: "agents/1"}):
	//    - vs {persona, Project: "project-beta"} (no Task): indeterminate -> shown + PlaceUnverified (not silently verified!).
	//    - vs {persona, Project: "project-beta", Task: "chats/other"}: conflict -> HidePlaceMismatch.
	//    - vs {persona, Project: "project-beta", Task: "agents/1"}: exact task -> shown + verified.
	oneOffTask := ComputeApplicability(ApplicabilityInput{
		ID:    "n2-oneoff",
		Reach: entry.ReachOneOff,
		Evidence: []entry.Evidence{{
			Source: entry.SrcAgent, Ref: "agents/1", Day: "2026-12-02", SessionClass: entry.SessionDispatchedTask,
		}},
	})
	gotBetaNoTask := Match(oneOffTask, reviewSession(Place{System: SystemPersona, Project: "project-beta"}, false, ActorWorker, now))
	if !gotBetaNoTask.Shown || !gotBetaNoTask.PlaceUnverified {
		t.Errorf("N2-B1 oneoff(agents/1) vs beta(no task): shown=%v unverified=%v reason=%q, want shown+unverified",
			gotBetaNoTask.Shown, gotBetaNoTask.PlaceUnverified, gotBetaNoTask.Reason)
	}
	gotBetaOtherTask := Match(oneOffTask, reviewSession(Place{System: SystemPersona, Project: "project-beta", Task: "chats/other"}, false, ActorWorker, now))
	if gotBetaOtherTask.Shown || gotBetaOtherTask.Reason != HidePlaceMismatch {
		t.Errorf("N2-B1 oneoff(agents/1) vs beta/other-task: shown=%v reason=%q, want place_mismatch",
			gotBetaOtherTask.Shown, gotBetaOtherTask.Reason)
	}
	gotSameTask := Match(oneOffTask, reviewSession(Place{System: SystemPersona, Project: "project-beta", Task: "agents/1"}, false, ActorWorker, now))
	if !gotSameTask.Shown || gotSameTask.PlaceUnverified {
		t.Errorf("N2-B1 oneoff(agents/1) vs beta/agents/1: shown=%v unverified=%v, want shown+verified",
			gotSameTask.Shown, gotSameTask.PlaceUnverified)
	}

	// 5. Project exclusion & evidence vs Project-omitting task session ({persona, Task: "agents/unrelated"}):
	//    must NOT exclude (marks PlaceUnverified) and must NOT suppress citation.
	unrelatedTask := reviewSession(Place{System: SystemPersona, Task: "agents/unrelated"}, false, ActorWorker, now)
	projExcl := ComputeApplicability(ApplicabilityInput{
		ID: "n2-proj-excl",
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/a", Day: "2026-12-01", Workspace: "project-alpha",
		}},
		Corrections: []ApplicabilityCorrection{{
			ID: "np1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionPlace,
			Place: &Place{System: SystemPersona, Project: "project-alpha"},
		}},
	})
	gotTask := Match(projExcl, unrelatedTask)
	if !gotTask.Shown || !gotTask.PlaceUnverified || !gotTask.Cite {
		t.Errorf("N2-B2 alpha excl+evidence vs unprojected task: shown=%v unverified=%v cite=%v reason=%q, want shown+unverified+cite",
			gotTask.Shown, gotTask.PlaceUnverified, gotTask.Cite, gotTask.Reason)
	}
}

// TestReviewN3CitationsIncludeWidenedPlaces pins N3 and ruling R8: active
// "applies here too" places appear in structured Citations and CitationNote in
// deterministic order, disappear on revoke, and pure correction-widened entries
// with zero Evidence/Seed still produce citations.
func TestReviewN3CitationsIncludeWidenedPlaces(t *testing.T) {
	now := "2026-12-06"

	// Trigger A: evidence at alpha + HereToo at beta -> gamma cites BOTH alpha and beta.
	withWiden := ComputeApplicability(ApplicabilityInput{
		ID: "n3-a",
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/n3-a", Day: "2026-12-01", Workspace: "project-alpha",
		}},
		Corrections: []ApplicabilityCorrection{{
			ID: "w1", At: "2026-12-06", Type: ApplicabilityHereToo, Dimension: CorrectionDimensionPlace,
			Place: &Place{System: SystemPersona, Project: "project-beta"},
		}},
	})
	if len(withWiden.Citations) != 2 {
		t.Fatalf("N3-A Citations len=%d (%+v), want 2 (evidence + correction)", len(withWiden.Citations), withWiden.Citations)
	}
	gotGamma := Match(withWiden, reviewSession(reviewPersonaProject("project-gamma"), false, ActorMain, now))
	if !gotGamma.Shown || !gotGamma.Cite {
		t.Fatalf("N3-A gamma: shown=%v cite=%v", gotGamma.Shown, gotGamma.Cite)
	}
	if !strings.Contains(gotGamma.CitationNote, "project-alpha") || !strings.Contains(gotGamma.CitationNote, "project-beta") {
		t.Errorf("N3-A gamma note=%q must list both project-alpha and project-beta", gotGamma.CitationNote)
	}
	if len(gotGamma.Citations) != 2 {
		t.Errorf("N3-A gamma structured citations len=%d, want 2", len(gotGamma.Citations))
	}

	// Trigger B: pure correction widen with zero Evidence and zero Seed.
	pureWiden := ComputeApplicability(ApplicabilityInput{
		ID: "n3-b",
		Corrections: []ApplicabilityCorrection{{
			ID: "w1", At: "2026-12-06", Type: ApplicabilityHereToo, Dimension: CorrectionDimensionPlace,
			Place: &Place{System: SystemPersona, Project: "project-alpha"},
		}},
	})
	if len(pureWiden.Citations) != 1 || pureWiden.Citations[0].Source != SourceCorrection {
		t.Fatalf("N3-B pure widen citations=%+v, want 1 correction citation", pureWiden.Citations)
	}
	gotBeta := Match(pureWiden, reviewSession(reviewPersonaProject("project-beta"), false, ActorMain, now))
	if !gotBeta.Shown || !gotBeta.Cite || !strings.Contains(gotBeta.CitationNote, "project-alpha") {
		t.Errorf("N3-B pure widen in beta: shown=%v cite=%v note=%q, want shown+cite(project-alpha)",
			gotBeta.Shown, gotBeta.Cite, gotBeta.CitationNote)
	}
	gotAlpha := Match(pureWiden, reviewSession(reviewPersonaProject("project-alpha"), false, ActorMain, now))
	if !gotAlpha.Shown || gotAlpha.Cite || gotAlpha.CiteReason != CiteReasonEvidencedHere {
		t.Errorf("N3-B pure widen in alpha: shown=%v cite=%v reason=%q, want evidenced_here",
			gotAlpha.Shown, gotAlpha.Cite, gotAlpha.CiteReason)
	}

	// Fallback when Applicability is constructed with UsedAt only and empty Citations.
	manual := Applicability{
		Place: PlaceApplicability{
			Value:  TriUnstated,
			UsedAt: []Place{{System: SystemPersona, Project: "project-alpha"}},
		},
	}
	gotManual := Match(manual, reviewSession(reviewPersonaProject("project-beta"), false, ActorMain, now))
	if !gotManual.Shown || !gotManual.Cite || !strings.Contains(gotManual.CitationNote, "project-alpha") || len(gotManual.Citations) != 1 {
		t.Errorf("N3-fallback manual UsedAt: shown=%v cite=%v note=%q citations=%+v",
			gotManual.Shown, gotManual.Cite, gotManual.CitationNote, gotManual.Citations)
	}
}

// TestReviewN5UnlocatedEvidenceSeedAndMainSpaces pins N5, R4①/③, and R5 minor
// items: unlocated non-main evidence without Ref and Seed origins never act as
// main roots; lowercase "s1" and custom MainSpaceNames work for main roots;
// legacy evidence + persona HereToo does not pollute scopeSystem; case-mixed
// Seed.Source + Evidence.Ref deduplicate cleanly.
func TestReviewN5UnlocatedEvidenceSeedAndMainSpaces(t *testing.T) {
	now := "2026-12-06"
	beta := reviewSession(reviewPersonaProject("project-beta"), false, ActorMain, now)
	mainSess := reviewSession(Place{System: SystemPersona}, true, ActorMain, now)

	// Trigger A: non-main S3 with no Space, Workspace, or Ref -> never suppresses citations.
	s3Bare := ComputeApplicability(ApplicabilityInput{
		ID:       "n5-a-s3",
		Evidence: []entry.Evidence{{Source: entry.SrcAgent, Day: "2026-12-01"}},
	})
	if len(s3Bare.Place.MainRootSystems) != 0 {
		t.Fatalf("N5-A S3 bare must not set MainRootSystems: %+v", s3Bare.Place.MainRootSystems)
	}
	for name, sess := range map[string]SessionFacts{
		"beta":   beta,
		"main":   mainSess,
		"coarse": reviewSession(Place{System: SystemPersona}, false, ActorBackground, now),
	} {
		got := Match(s3Bare, sess)
		if !got.Shown || !got.Cite {
			t.Errorf("N5-A S3 bare in %s: shown=%v cite=%v, want shown+cite", name, got.Shown, got.Cite)
		}
	}

	// Trigger B: Seed with Source:"persona" + concrete Evidence at project-alpha:
	// Seed must NOT synthesize a bare system root that suppresses beta's citation.
	seedWithEv := ComputeApplicability(ApplicabilityInput{
		ID:   "n5-b",
		Seed: &entry.SeedInfo{Source: SystemPersona, ID: "r1", Confirmed: "2026-11-10"},
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/n5-b", Day: "2026-12-01", Workspace: "project-alpha",
		}},
	})
	if len(seedWithEv.Place.MainRootSystems) != 0 {
		t.Errorf("N5-B MainRootSystems=%+v want empty", seedWithEv.Place.MainRootSystems)
	}
	if len(seedWithEv.Place.UsedAt) != 1 || seedWithEv.Place.UsedAt[0].Project != "project-alpha" {
		t.Errorf("N5-B UsedAt=%+v want only project-alpha (no bare system root)", seedWithEv.Place.UsedAt)
	}
	gotBeta := Match(seedWithEv, beta)
	if !gotBeta.Shown || !gotBeta.Cite || !strings.Contains(gotBeta.CitationNote, "project-alpha") {
		t.Errorf("N5-B beta: shown=%v cite=%v note=%q, want shown+cite(project-alpha)", gotBeta.Shown, gotBeta.Cite, gotBeta.CitationNote)
	}

	// Seed-only from Source:"persona" is still NOT a main root.
	seedOnlyPersona := ComputeApplicability(ApplicabilityInput{
		ID:   "n5-seed-only-persona",
		Seed: &entry.SeedInfo{Source: SystemPersona, ID: "r2", Confirmed: "2026-11-10"},
	})
	if got := Match(seedOnlyPersona, beta); !got.Shown || !got.Cite {
		t.Errorf("N5 seed-only persona in beta: shown=%v cite=%v, want shown+cite", got.Shown, got.Cite)
	}

	// Lowercase "s1" and custom MainSpaceNames:["hq"] recognition (R4③).
	customMain := ComputeApplicability(ApplicabilityInput{
		ID:             "n5-custom-main",
		MainSpaceNames: []string{"hq"},
		Evidence: []entry.Evidence{{
			Source: "s1", Ref: "chats/hq-1", Day: "2026-12-01",
			SessionClass: entry.SessionDirectHuman, Space: "HQ",
		}},
	})
	if !containsString(customMain.Place.MainRootSystems, SystemPersona) {
		t.Fatalf("N5 custom main space hq with lowercase s1: MainRootSystems=%+v, want [persona]", customMain.Place.MainRootSystems)
	}
	if got := Match(customMain, beta); !got.Shown || got.Cite || got.CiteReason != CiteReasonEvidencedHere {
		t.Errorf("N5 custom main root should suppress citation in beta: shown=%v cite=%v reason=%q", got.Shown, got.Cite, got.CiteReason)
	}
	// Under MainSpaceNames:["hq"], Space:"main" is NOT a main space.
	notMainUnderCustom := ComputeApplicability(ApplicabilityInput{
		ID:             "n5-not-main-under-custom",
		MainSpaceNames: []string{"hq"},
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/main-1", Day: "2026-12-01",
			SessionClass: entry.SessionDirectHuman, Space: "main",
		}},
	})
	if len(notMainUnderCustom.Place.MainRootSystems) != 0 {
		t.Errorf("N5 Space=main under MainSpaceNames=[hq] must not be main root: %+v", notMainUnderCustom.Place.MainRootSystems)
	}
	if got := Match(notMainUnderCustom, beta); !got.Shown || !got.Cite {
		t.Errorf("N5 Space=main under MainSpaceNames=[hq] must cite in beta: shown=%v cite=%v", got.Shown, got.Cite)
	}

	// M5 minor ②: legacy evidence + persona HereToo must NOT pollute scopeSystem.
	legacyWidened := ComputeApplicability(ApplicabilityInput{
		ID:     "m5-no-pollute",
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "old-ws"}},
		Evidence: []entry.Evidence{{
			Source: "legacy-archive", Ref: "archive/np", Day: "2026-11-10", Workspace: "old-ws",
		}},
		Corrections: []ApplicabilityCorrection{{
			ID: "w1", At: now, Type: ApplicabilityHereToo, Dimension: CorrectionDimensionPlace,
			Place: &Place{System: SystemPersona, Project: "project-alpha"},
		}},
	})
	if !containsPlace(legacyWidened.Place.LimitedTo, Place{System: "legacy-archive", Project: "old-ws"}) {
		t.Fatalf("M5 scopeSystem polluted: LimitedTo=%+v, want legacy-archive/old-ws", legacyWidened.Place.LimitedTo)
	}
	if got := Match(legacyWidened, reviewSession(Place{System: SystemPersona, Project: "old-ws"}, false, ActorMain, now)); got.Shown || got.Reason != HidePlaceMismatch {
		t.Errorf("M5 persona/old-ws must stay hidden (old-ws kept legacy-archive system): shown=%v reason=%q", got.Shown, got.Reason)
	}
	if got := Match(legacyWidened, reviewSession(reviewPersonaProject("project-alpha"), false, ActorMain, now)); !got.Shown {
		t.Errorf("M5 widened persona/project-alpha must show: %s", got.Reason)
	}

	// M5 minor ③: uppercase Seed.Source + lowercase Evidence seed ref deduplicates cleanly.
	caseSeed := ComputeApplicability(ApplicabilityInput{
		ID:   "m5-case-dedup",
		Seed: &entry.SeedInfo{Source: "Legacy-Archive", ID: "r1", Confirmed: "2026-11-10"},
		Evidence: []entry.Evidence{{
			Source: "seed", Ref: "seed/legacy-archive/r1", Day: "2026-11-10",
		}},
	})
	if len(caseSeed.Citations) != 1 {
		t.Errorf("M5 case-mixed seed+evidence citations len=%d (%+v), want 1", len(caseSeed.Citations), caseSeed.Citations)
	}
}

// TestReviewN6UnverifiedMarksAndMinorFixes pins N6 (all three unverified marks)
// plus the M6 empty TodoEndRef and ReachTaskKind minor items.
func TestReviewN6UnverifiedMarksAndMinorFixes(t *testing.T) {
	now := "2026-12-06"
	alpha := reviewSession(reviewPersonaProject("project-alpha"), false, ActorMain, now)

	// Trigger A: completely empty source/ref evidence -> SystemUnknown + PlaceUnverified + Cite.
	emptyEv := ComputeApplicability(ApplicabilityInput{
		ID:       "n6-a",
		Evidence: []entry.Evidence{{Source: "", Ref: "", Day: "2026-12-01"}},
	})
	if !emptyEv.Place.SystemUnknown {
		t.Fatal("N6-A expected Place.SystemUnknown=true for empty-source evidence")
	}
	gotA := Match(emptyEv, alpha)
	if !gotA.Shown || !gotA.PlaceUnverified || !gotA.Cite || !strings.Contains(gotA.CitationNote, SystemUnknown) {
		t.Errorf("N6-A match: shown=%v unverified=%v cite=%v note=%q, want shown+unverified+cite(unknown-system)",
			gotA.Shown, gotA.PlaceUnverified, gotA.Cite, gotA.CitationNote)
	}

	// Active all-empty Place{} correction also marks SystemUnknown, and revoking clears it.
	emptyPlaceCorr := ComputeApplicability(ApplicabilityInput{
		Corrections: []ApplicabilityCorrection{{
			ID: "e1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionPlace, Place: &Place{},
		}},
	})
	if !emptyPlaceCorr.Place.SystemUnknown {
		t.Error("N6-A2 expected SystemUnknown=true for active empty Place{} correction")
	}
	revokedEmptyCorr := ComputeApplicability(ApplicabilityInput{
		Corrections: []ApplicabilityCorrection{
			{ID: "e1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionPlace, Place: &Place{}},
			{ID: "r1", Type: ApplicabilityRevoke, Revokes: "e1"},
		},
	})
	if revokedEmptyCorr.Place.SystemUnknown {
		t.Error("N6-A2 revoking empty Place{} correction must clear SystemUnknown")
	}

	// Trigger B: unstated entry with same-system local exclusion + coarse session -> PlaceUnverified=true.
	localExcl := ComputeApplicability(ApplicabilityInput{
		ID: "n6-b",
		Corrections: []ApplicabilityCorrection{{
			ID: "nb1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionPlace,
			Place: &Place{System: SystemPersona, Project: "project-beta"},
		}},
	})
	coarse := reviewSession(Place{System: SystemPersona}, false, ActorBackground, now)
	gotB := Match(localExcl, coarse)
	if !gotB.Shown || !gotB.PlaceUnverified {
		t.Errorf("N6-B coarse session vs same-system local exclusion: shown=%v unverified=%v, want shown+unverified",
			gotB.Shown, gotB.PlaceUnverified)
	}
	// Foreign local exclusion + coarse persona session -> confirmed not excluded (PlaceUnverified=false).
	foreignExcl := ComputeApplicability(ApplicabilityInput{
		ID: "n6-b-foreign",
		Corrections: []ApplicabilityCorrection{{
			ID: "nf1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionPlace,
			Place: &Place{System: "legacy-archive", Project: "old-ws"},
		}},
	})
	if gotBF := Match(foreignExcl, coarse); !gotBF.Shown || gotBF.PlaceUnverified {
		t.Errorf("N6-B coarse persona vs foreign exclusion: shown=%v unverified=%v, want shown+verified",
			gotBF.Shown, gotBF.PlaceUnverified)
	}

	// Trigger C: unstated actor with Excluded role + empty session Actor -> ActorUnverified=true.
	actorExcl := ComputeApplicability(ApplicabilityInput{
		ID: "n6-c",
		Corrections: []ApplicabilityCorrection{{
			ID: "nc1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionActor, Actor: ActorWorker,
		}},
	})
	emptyActorSess := reviewSession(Place{System: SystemPersona}, false, "", now)
	gotC := Match(actorExcl, emptyActorSess)
	if !gotC.Shown || !gotC.ActorUnverified {
		t.Errorf("N6-C empty actor vs Actor.Excluded: shown=%v actor_unverified=%v, want shown+actor_unverified",
			gotC.Shown, gotC.ActorUnverified)
	}
	// Actor ExcludeAll with NO WidenedTo hides even when session Actor is empty,
	// whereas Actor ExcludeAll WITH a later WidenedTo carries + ActorUnverified.
	actorExclAll := ComputeApplicability(ApplicabilityInput{
		Corrections: []ApplicabilityCorrection{{
			ID: "na1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionActor, All: true,
		}},
	})
	if got := Match(actorExclAll, emptyActorSess); got.Shown || got.Reason != HideActorCorrected {
		t.Errorf("N6-C2 empty actor vs ExcludeAll(no lift): shown=%v reason=%q want actor_corrected", got.Shown, got.Reason)
	}
	actorExclAllLift := ComputeApplicability(ApplicabilityInput{
		Corrections: []ApplicabilityCorrection{
			{ID: "na1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionActor, All: true},
			{ID: "nw1", Type: ApplicabilityHereToo, Dimension: CorrectionDimensionActor, Actor: ActorWorker},
		},
	})
	if got := Match(actorExclAllLift, emptyActorSess); !got.Shown || !got.ActorUnverified {
		t.Errorf("N6-C3 empty actor vs ExcludeAll+lift: shown=%v actor_unverified=%v want shown+actor_unverified",
			got.Shown, got.ActorUnverified)
	}

	// M6 minor: empty &TodoEndRef{} does not mark Time as limited.
	emptyTodo := ComputeApplicability(ApplicabilityInput{
		ID:      "m6-empty-todo",
		TodoEnd: &TodoEndRef{TodoID: "  ", ResolvedAt: "  "},
	})
	if emptyTodo.Time.Value != TriUnstated || emptyTodo.Time.TodoEnd != nil {
		t.Errorf("M6 empty TodoEndRef: value=%q todo=%+v, want unstated/nil", emptyTodo.Time.Value, emptyTodo.Time.TodoEnd)
	}

	// ReachTaskKind stays unstated with basis trace.
	taskKind := ComputeApplicability(ApplicabilityInput{ID: "reach-tk", Reach: entry.ReachTaskKind})
	if taskKind.Place.Value != TriUnstated || !containsString(taskKind.Place.Basis, "reach_task_kind_to_condition_sentence") {
		t.Errorf("ReachTaskKind: value=%q basis=%v", taskKind.Place.Value, taskKind.Place.Basis)
	}
}

// TestReviewRE1F1ScopeProjectRequiresKnownProjects pins RE1-F1 and RE1-F8:
// entry.ScopeProject binds a place limit when its normalized name matches
// KnownProjects, matches a code-stamped Evidence.Workspace on the entry, or
// the entry comes from an imported Seed (Seed != nil). Unresolved references,
// person names, machine names, and unbacked names with nil KnownProjects stay
// unstated (shown without note in their origin project; shown with citation
// in other projects).
func TestReviewRE1F1ScopeProjectRequiresKnownProjects(t *testing.T) {
	now := "2026-12-06"
	known := []string{"project-alpha", "project-beta"}
	alphaSess := reviewSession(Place{System: SystemPersona, Space: "work", Project: "project-alpha"}, false, ActorLeader, now)
	betaSess := reviewSession(Place{System: SystemPersona, Space: "work", Project: "project-beta"}, false, ActorWorker, now)

	unresolvedCases := []struct {
		name      string
		scopeName string
	}{
		{"dangling-reference", "this workspace"},
		{"person-name", "SynthPol"},
		{"machine-name", "build-box-01"},
	}
	for _, tc := range unresolvedCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			app := ComputeApplicability(ApplicabilityInput{
				ID:            "re1-f1-" + tc.name,
				Scopes:        []entry.Scope{{Kind: entry.ScopeProject, Name: tc.scopeName}},
				KnownProjects: known,
				Evidence: []entry.Evidence{{
					Source: entry.SrcAssistant, Ref: "chats/re1-f1-" + tc.name, Day: "2026-12-01",
					Space: "work", Workspace: "project-alpha",
				}},
			})
			if app.Place.Value != TriUnstated || len(app.Place.LimitedTo) != 0 {
				t.Fatalf("value=%q limited=%+v, want unstated/empty", app.Place.Value, app.Place.LimitedTo)
			}
			if !containsString(app.Place.Basis, "scope_name_unresolved_to_condition") {
				t.Errorf("basis=%v missing scope_name_unresolved_to_condition", app.Place.Basis)
			}
			// Origin project: shown, no citation (evidenced here).
			gotAlpha := Match(app, alphaSess)
			if !gotAlpha.Shown || gotAlpha.Cite || gotAlpha.CiteReason != CiteReasonEvidencedHere {
				t.Errorf("origin project-alpha: shown=%v cite=%v reason=%q, want shown+evidenced_here",
					gotAlpha.Shown, gotAlpha.Cite, gotAlpha.CiteReason)
			}
			// Other project: shown with citation naming project-alpha.
			gotBeta := Match(app, betaSess)
			if !gotBeta.Shown || !gotBeta.Cite || !strings.Contains(gotBeta.CitationNote, "project-alpha") {
				t.Errorf("other project-beta: shown=%v cite=%v note=%q, want shown+cite(project-alpha)",
					gotBeta.Shown, gotBeta.Cite, gotBeta.CitationNote)
			}
		})
	}

	// RE1-F8: nil KnownProjects STILL binds when the ScopeProject name matches
	// a code-stamped Evidence.Workspace on this entry (rule 2).
	nilListBackedByEv := ComputeApplicability(ApplicabilityInput{
		ID:     "re1-f1-nil-list",
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "project-alpha"}},
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/re1-f1-nil", Day: "2026-12-01", Workspace: "Project-Alpha",
		}},
	})
	if nilListBackedByEv.Place.Value != TriLimited || !containsPlace(nilListBackedByEv.Place.LimitedTo, Place{System: SystemPersona, Project: "project-alpha"}) {
		t.Fatalf("nil KnownProjects + matching evidence workspace: value=%q limited=%+v, want limited(project-alpha)",
			nilListBackedByEv.Place.Value, nilListBackedByEv.Place.LimitedTo)
	}
	if got := Match(nilListBackedByEv, alphaSess); !got.Shown {
		t.Errorf("nil KnownProjects + matching workspace in alpha should show: %s", got.Detail)
	}
	if got := Match(nilListBackedByEv, betaSess); got.Shown || got.Reason != HidePlaceMismatch {
		t.Errorf("nil KnownProjects + matching workspace in beta: shown=%v reason=%q want place_mismatch", got.Shown, got.Reason)
	}

	// Nil KnownProjects with NO matching evidence Workspace and NO Seed stays unstated.
	nilListUnbacked := ComputeApplicability(ApplicabilityInput{
		ID:     "re1-f8-nil-unbacked",
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "project-beta"}},
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/re1-f8-unbacked", Day: "2026-12-01",
		}},
	})
	if nilListUnbacked.Place.Value != TriUnstated || !containsString(nilListUnbacked.Place.Basis, "scope_name_unresolved_to_condition") {
		t.Fatalf("nil KnownProjects unbacked: value=%q basis=%v, want unstated+unresolved",
			nilListUnbacked.Place.Value, nilListUnbacked.Place.Basis)
	}

	// RE1-F8: C17 shape (seed-only, nil KnownProjects) stays limited and hidden in main.
	mainSess := reviewSession(Place{System: SystemPersona}, true, ActorMain, now)
	c17NilList := ComputeApplicability(ApplicabilityInput{
		ID:     "re1-f8-c17-nil",
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "old-ws"}},
		Seed:   &entry.SeedInfo{Source: "legacy-archive", ID: "r1", Kind: "rule", Confirmed: "2026-11-10"},
	})
	if c17NilList.Place.Value != TriLimited || !containsPlace(c17NilList.Place.LimitedTo, Place{System: "legacy-archive", Project: "old-ws"}) {
		t.Fatalf("RE1-F8 C17 nil list: value=%q limited=%+v, want limited(legacy-archive/old-ws)",
			c17NilList.Place.Value, c17NilList.Place.LimitedTo)
	}
	if got := Match(c17NilList, mainSess); got.Shown || got.Reason != HidePlaceMismatch {
		t.Errorf("RE1-F8 C17 nil list in main: shown=%v reason=%q want place_mismatch", got.Shown, got.Reason)
	}

	// RE1-F8: C2 shape (legacy evidence workspace, nil KnownProjects) stays limited and hidden in main.
	c2NilList := ComputeApplicability(ApplicabilityInput{
		ID:     "re1-f8-c2-nil",
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "old-workspace-alpha"}},
		Evidence: []entry.Evidence{{
			Source: "legacy-archive", Ref: "archive/ws-c2", Day: "2026-11-18", Workspace: "old-workspace-alpha",
		}},
	})
	if c2NilList.Place.Value != TriLimited || !containsPlace(c2NilList.Place.LimitedTo, Place{System: "legacy-archive", Project: "old-workspace-alpha"}) {
		t.Fatalf("RE1-F8 C2 nil list: value=%q limited=%+v, want limited(legacy-archive/old-workspace-alpha)",
			c2NilList.Place.Value, c2NilList.Place.LimitedTo)
	}
	if got := Match(c2NilList, mainSess); got.Shown || got.Reason != HidePlaceMismatch {
		t.Errorf("RE1-F8 C2 nil list in main: shown=%v reason=%q want place_mismatch", got.Shown, got.Reason)
	}

	// RE1-F8: M5-1 input with current-system-only KnownProjects (no legacy workspace names)
	// MUST stay limited and hidden in the main conversation via rule 3 (Seed != nil).
	m5OnlyCurrentKnown := ComputeApplicability(ApplicabilityInput{
		ID:            "re1-f8-m5-current-only",
		Scopes:        []entry.Scope{{Kind: entry.ScopeProject, Name: "old-ws"}},
		KnownProjects: []string{"project-alpha", "project-beta"},
		Seed:          &entry.SeedInfo{Source: "legacy-archive", ID: "r1", Kind: "rule", Confirmed: "2026-11-10"},
	})
	if m5OnlyCurrentKnown.Place.Value != TriLimited || !containsPlace(m5OnlyCurrentKnown.Place.LimitedTo, Place{System: "legacy-archive", Project: "old-ws"}) {
		t.Fatalf("RE1-F8 M5-1 with current-only KnownProjects: value=%q limited=%+v",
			m5OnlyCurrentKnown.Place.Value, m5OnlyCurrentKnown.Place.LimitedTo)
	}
	if got := Match(m5OnlyCurrentKnown, mainSess); got.Shown || got.Reason != HidePlaceMismatch {
		t.Errorf("RE1-F8 M5-1 with current-only KnownProjects in main: shown=%v reason=%q want place_mismatch", got.Shown, got.Reason)
	}

	// Known project name (case-insensitive) continues to bind as limited.
	knownApp := ComputeApplicability(ApplicabilityInput{
		ID:            "re1-f1-known",
		Scopes:        []entry.Scope{{Kind: entry.ScopeProject, Name: "project-alpha"}},
		KnownProjects: []string{"Project-Alpha"},
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/re1-f1-known", Day: "2026-12-01",
		}},
	})
	if knownApp.Place.Value != TriLimited || !containsPlace(knownApp.Place.LimitedTo, Place{System: SystemPersona, Project: "project-alpha"}) {
		t.Fatalf("known project: value=%q limited=%+v", knownApp.Place.Value, knownApp.Place.LimitedTo)
	}
	if got := Match(knownApp, alphaSess); !got.Shown {
		t.Errorf("known project alpha should show: %s", got.Detail)
	}
	if got := Match(knownApp, betaSess); got.Shown || got.Reason != HidePlaceMismatch {
		t.Errorf("known project beta: shown=%v reason=%q want place_mismatch", got.Shown, got.Reason)
	}

	// Mixed scopes: unresolved string is ignored while known project binds.
	mixed := ComputeApplicability(ApplicabilityInput{
		ID: "re1-f1-mixed",
		Scopes: []entry.Scope{
			{Kind: entry.ScopeProject, Name: "this workspace"},
			{Kind: entry.ScopeProject, Name: "project-alpha"},
		},
		KnownProjects: known,
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/re1-f1-mix", Day: "2026-12-01", Workspace: "project-alpha",
		}},
	})
	if mixed.Place.Value != TriLimited || len(mixed.Place.LimitedTo) != 1 || mixed.Place.LimitedTo[0].Project != "project-alpha" {
		t.Fatalf("mixed scopes: value=%q limited=%+v", mixed.Place.Value, mixed.Place.LimitedTo)
	}
	if !containsString(mixed.Place.Basis, "scope_name_unresolved_to_condition") || !containsString(mixed.Place.Basis, "project_scope") {
		t.Errorf("mixed basis=%v want both project_scope and scope_name_unresolved_to_condition", mixed.Place.Basis)
	}

	// ApplicabilityFromEntry forwards KnownProjects cleanly: unbacked scope
	// binds when KnownProjects names it and stays unstated when nil; a scope
	// backed by Evidence.Workspace binds even when KnownProjects is nil.
	eUnbacked := &entry.Entry{
		ID:       "re1-f1-entry-unbacked",
		Scopes:   []entry.Scope{{Kind: entry.ScopeProject, Name: "project-alpha"}},
		Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/re1-f1-e", Day: "2026-12-01"}},
	}
	if fromWithList := ComputeApplicability(ApplicabilityFromEntry(eUnbacked, false, nil, known)); fromWithList.Place.Value != TriLimited {
		t.Errorf("adapter with KnownProjects: value=%q want limited", fromWithList.Place.Value)
	}
	if fromNilList := ComputeApplicability(ApplicabilityFromEntry(eUnbacked, false, nil, nil)); fromNilList.Place.Value != TriUnstated {
		t.Errorf("adapter unbacked with nil KnownProjects: value=%q want unstated", fromNilList.Place.Value)
	}
	eBacked := &entry.Entry{
		ID:       "re1-f8-entry-backed",
		Scopes:   []entry.Scope{{Kind: entry.ScopeProject, Name: "project-alpha"}},
		Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/re1-f8-e", Day: "2026-12-01", Workspace: "project-alpha"}},
	}
	if fromBackedNil := ComputeApplicability(ApplicabilityFromEntry(eBacked, false, nil, nil)); fromBackedNil.Place.Value != TriLimited {
		t.Errorf("adapter workspace-backed with nil KnownProjects: value=%q want limited", fromBackedNil.Place.Value)
	}
}

// TestReviewRE1F2UnknownCorrectionDimensionIgnored pins RE1-F2 (final review
// 9.3 #2): a non-empty unrecognized Dimension is ignored with basis code
// "correction_dimension_unknown" rather than defaulting to a place exclusion.
func TestReviewRE1F2UnknownCorrectionDimensionIgnored(t *testing.T) {
	now := "2026-12-06"
	beta := reviewPersonaProject("project-beta")
	betaSess := reviewSession(beta, false, ActorMain, now)

	// Global NotHere with unrecognized dimension "time" must NOT hide anything.
	timeDim := ComputeApplicability(ApplicabilityInput{
		ID: "re1-f2-time",
		Corrections: []ApplicabilityCorrection{{
			ID: "u1", Type: ApplicabilityNotHere, Dimension: "time", All: true,
		}},
	})
	if timeDim.Place.ExcludeAll || timeDim.Actor.ExcludeAll {
		t.Fatalf("RE1-F2 unknown dim set ExcludeAll: place=%v actor=%v", timeDim.Place.ExcludeAll, timeDim.Actor.ExcludeAll)
	}
	if !containsString(timeDim.Place.Basis, "correction_dimension_unknown") {
		t.Errorf("RE1-F2 Place.Basis=%v missing correction_dimension_unknown", timeDim.Place.Basis)
	}
	if !containsString(timeDim.Actor.Basis, "correction_dimension_unknown") {
		t.Errorf("RE1-F2 Actor.Basis=%v missing correction_dimension_unknown", timeDim.Actor.Basis)
	}
	if got := Match(timeDim, betaSess); !got.Shown {
		t.Errorf("RE1-F2 unknown dim must not hide beta: %s %s", got.Reason, got.Detail)
	}

	// Concrete NotHere with unrecognized dimension "channel" is also ignored.
	chanDim := ComputeApplicability(ApplicabilityInput{
		ID: "re1-f2-channel",
		Corrections: []ApplicabilityCorrection{{
			ID: "u2", Type: ApplicabilityNotHere, Dimension: "channel", Place: &beta,
		}},
	})
	if len(chanDim.Place.NotApplicableAt) != 0 || !containsString(chanDim.Place.Basis, "correction_dimension_unknown") {
		t.Errorf("RE1-F2 channel dim: not_applicable=%+v basis=%v", chanDim.Place.NotApplicableAt, chanDim.Place.Basis)
	}

	// Direct global HereToo with unrecognized dimension must not promote to unlimited.
	widenDim := ComputeApplicability(ApplicabilityInput{
		ID: "re1-f2-widen",
		Corrections: []ApplicabilityCorrection{{
			ID: "u3", Type: ApplicabilityHereToo, Dimension: "channel", All: true, DirectUser: true,
		}},
	})
	if widenDim.Place.Value != TriUnstated || widenDim.Actor.Value != TriUnstated {
		t.Errorf("RE1-F2 unknown dim widen changed values: place=%q actor=%q", widenDim.Place.Value, widenDim.Actor.Value)
	}

	// Revoking an unknown-dimension event suppresses its basis trace.
	revoked := ComputeApplicability(ApplicabilityInput{
		ID: "re1-f2-revoked",
		Corrections: []ApplicabilityCorrection{
			{ID: "u1", Type: ApplicabilityNotHere, Dimension: "time", All: true},
			{ID: "r1", Type: ApplicabilityRevoke, Revokes: "u1"},
		},
	})
	if containsString(revoked.Place.Basis, "correction_dimension_unknown") {
		t.Errorf("RE1-F2 revoked unknown-dim event still emitted basis=%v", revoked.Place.Basis)
	}

	// Compatibility: empty Dimension still infers place/actor from targets.
	inferred := ComputeApplicability(ApplicabilityInput{
		ID: "re1-f2-infer",
		Corrections: []ApplicabilityCorrection{
			{ID: "p1", Type: ApplicabilityNotHere, Place: &beta},
			{ID: "a1", Type: ApplicabilityNotHere, Actor: ActorWorker},
		},
	})
	if !containsPlace(inferred.Place.NotApplicableAt, beta) || !roleIn(ActorWorker, inferred.Actor.Excluded) {
		t.Errorf("RE1-F2 empty-dimension inference broken: place=%+v actor=%+v", inferred.Place.NotApplicableAt, inferred.Actor.Excluded)
	}
}

// TestReviewRE1F3GlobalExcludeThenWidenShowsInMain pins RE1-F3 (final review
// 9.4 #1): ExcludeAll followed by a concrete HereToo at project B lifts via
// placeSameLine, so the main conversation shows the entry consistently with a
// normal project-B limited entry.
func TestReviewRE1F3GlobalExcludeThenWidenShowsInMain(t *testing.T) {
	now := "2026-12-06"
	beta := reviewPersonaProject("project-beta")
	gamma := reviewPersonaProject("project-gamma")
	app := ComputeApplicability(ApplicabilityInput{
		ID: "re1-f3",
		Corrections: []ApplicabilityCorrection{
			{ID: "na", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionPlace, All: true},
			{ID: "hb", Type: ApplicabilityHereToo, Dimension: CorrectionDimensionPlace, Place: &beta},
		},
	})
	if app.Place.Value != TriLimited || !containsPlace(app.Place.LimitedTo, beta) {
		t.Fatalf("RE1-F3 setup: value=%q limited=%+v", app.Place.Value, app.Place.LimitedTo)
	}
	for name, sess := range map[string]SessionFacts{
		"main-bare":       reviewSession(Place{System: SystemPersona}, true, ActorMain, now),
		"main-with-space": reviewSession(Place{System: SystemPersona, Space: "main"}, true, ActorMain, now),
		"beta-project":    reviewSession(beta, false, ActorLeader, now),
		"beta-task":       reviewSession(Place{System: SystemPersona, Project: "project-beta", Task: "chats/t1"}, false, ActorWorker, now),
	} {
		if got := Match(app, sess); !got.Shown {
			t.Errorf("RE1-F3 %s should show: reason=%q detail=%q", name, got.Reason, got.Detail)
		}
	}
	for name, sess := range map[string]SessionFacts{
		"gamma-project": reviewSession(gamma, false, ActorLeader, now),
		"foreign-main":  reviewSession(Place{System: "legacy-archive"}, true, ActorMain, now),
	} {
		if got := Match(app, sess); got.Shown || got.Reason != HidePlaceCorrected {
			t.Errorf("RE1-F3 %s: shown=%v reason=%q want place_corrected", name, got.Shown, got.Reason)
		}
	}
}

// TestReviewRE1F4ActorFromSessionClassOnlyS1DirectHumanIsMain pins RE1-F4
// (final review 9.4 #2): only S1 direct_human maps to ActorMain; interactive
// S3 direct_human sessions must not be recorded as main conversation.
func TestReviewRE1F4ActorFromSessionClassOnlyS1DirectHumanIsMain(t *testing.T) {
	cases := []struct {
		source string
		class  entry.SessionClass
		want   ActorRole
		wantOK bool
	}{
		{entry.SrcAssistant, entry.SessionDirectHuman, ActorMain, true},
		{"s1", "DIRECT_HUMAN", ActorMain, true},
		{entry.SrcAgent, entry.SessionDirectHuman, "", false},
		{entry.SrcChat, entry.SessionDirectHuman, "", false},
		{"", entry.SessionDirectHuman, "", false},
		{entry.SrcAgent, entry.SessionCodingAgent, ActorWorker, true},
		{entry.SrcAgent, entry.SessionDispatchedTask, ActorWorker, true},
		{entry.SrcAgent, entry.SessionMetaDev, ActorWorker, true},
		{entry.SrcAssistant, entry.SessionScheduled, ActorBackground, true},
		{entry.SrcAgent, entry.SessionScheduled, ActorBackground, true},
		{entry.SrcAssistant, "", "", false},
	}
	for _, tc := range cases {
		got, ok := ActorFromSessionClass(tc.source, tc.class)
		if got != tc.want || ok != tc.wantOK {
			t.Errorf("ActorFromSessionClass(%q, %q) = (%q, %v), want (%q, %v)",
				tc.source, tc.class, got, ok, tc.want, tc.wantOK)
		}
	}

	// End-to-end: S3 direct_human evidence must NOT put ActorMain in SeenAt.
	s3Interactive := ComputeApplicability(ApplicabilityInput{
		ID: "re1-f4-s3",
		Evidence: []entry.Evidence{{
			Source: entry.SrcAgent, Ref: "agents/interactive-1", Day: "2026-12-01",
			SessionClass: entry.SessionDirectHuman,
		}},
	})
	if len(s3Interactive.Actor.SeenAt) != 0 {
		t.Errorf("RE1-F4 S3 direct_human SeenAt=%+v, want empty (not main)", s3Interactive.Actor.SeenAt)
	}
	s1Main := ComputeApplicability(ApplicabilityInput{
		ID: "re1-f4-s1",
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/main-1", Day: "2026-12-01",
			SessionClass: entry.SessionDirectHuman,
		}},
	})
	if !roleIn(ActorMain, s1Main.Actor.SeenAt) || len(s1Main.Actor.SeenAt) != 1 {
		t.Errorf("RE1-F4 S1 direct_human SeenAt=%+v, want [main]", s1Main.Actor.SeenAt)
	}
}

// TestReviewRE1F6AddressedActorsKnownRolesOnly pins RE1-F6 (final review
// 9.4 #4): AddressedActors accepts only main/leader/worker/background;
// unrecognized tokens record a basis code and never turn into exclusions.
func TestReviewRE1F6AddressedActorsKnownRolesOnly(t *testing.T) {
	now := "2026-12-06"

	// Only unrecognized actor role -> stays unstated and shown for all 4 roles.
	unknownOnly := ComputeApplicability(ApplicabilityInput{
		ID:              "re1-f6-unknown",
		AddressedActors: []ActorRole{"assistant"},
	})
	if unknownOnly.Actor.Value != TriUnstated || len(unknownOnly.Actor.LimitedTo) != 0 {
		t.Fatalf("RE1-F6 unknown-only: value=%q limited=%+v, want unstated/empty",
			unknownOnly.Actor.Value, unknownOnly.Actor.LimitedTo)
	}
	if !containsString(unknownOnly.Actor.Basis, "addressed_actor_unknown") {
		t.Errorf("RE1-F6 basis=%v missing addressed_actor_unknown", unknownOnly.Actor.Basis)
	}
	for _, role := range []ActorRole{ActorMain, ActorLeader, ActorWorker, ActorBackground} {
		if got := Match(unknownOnly, reviewSession(Place{System: SystemPersona}, role == ActorMain, role, now)); !got.Shown {
			t.Errorf("RE1-F6 role %q hidden by unrecognized AddressedActors: %s", role, got.Reason)
		}
	}

	// Mixed known + unknown -> binds only known role and records basis trace.
	mixed := ComputeApplicability(ApplicabilityInput{
		ID:              "re1-f6-mixed",
		AddressedActors: []ActorRole{"assistant", " Worker "},
	})
	if mixed.Actor.Value != TriLimited || len(mixed.Actor.LimitedTo) != 1 || mixed.Actor.LimitedTo[0] != ActorWorker {
		t.Fatalf("RE1-F6 mixed: value=%q limited=%+v, want limited/[worker]", mixed.Actor.Value, mixed.Actor.LimitedTo)
	}
	if !containsString(mixed.Actor.Basis, "addressed_actor_unknown") {
		t.Errorf("RE1-F6 mixed basis=%v missing addressed_actor_unknown", mixed.Actor.Basis)
	}

	// Unrecognized role in an actor correction is also ignored safely.
	unknownCorr := ComputeApplicability(ApplicabilityInput{
		ID: "re1-f6-corr",
		Corrections: []ApplicabilityCorrection{
			{ID: "ac1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionActor, Actor: "assistant"},
			{ID: "ac2", Type: ApplicabilityHereToo, Dimension: CorrectionDimensionActor, Actor: "bot"},
		},
	})
	if len(unknownCorr.Actor.Excluded) != 0 || len(unknownCorr.Actor.WidenedTo) != 0 {
		t.Errorf("RE1-F6 unknown actor correction leaked: excluded=%+v widened=%+v",
			unknownCorr.Actor.Excluded, unknownCorr.Actor.WidenedTo)
	}
	if !containsString(unknownCorr.Actor.Basis, "actor_correction_role_unknown") {
		t.Errorf("RE1-F6 actor corr basis=%v missing actor_correction_role_unknown", unknownCorr.Actor.Basis)
	}
}

// TestReviewRE1F9UnknownSessionActorTreatedAsEmpty pins RE1-F9 (incremental
// review 10.2): an unrecognized SessionFacts.Actor (outside main/leader/
// worker/background, such as "assistant") is treated as empty/unknown so it
// carries with ActorUnverified instead of hiding with actor_mismatch.
func TestReviewRE1F9UnknownSessionActorTreatedAsEmpty(t *testing.T) {
	now := "2026-12-06"
	unknownSess := reviewSession(Place{System: SystemPersona}, false, "assistant", now)

	// 1. Actor-limited entry -> shown + ActorUnverified (not actor_mismatch).
	limited := ComputeApplicability(ApplicabilityInput{
		ID:              "re1-f9-limited",
		AddressedActors: []ActorRole{ActorWorker},
	})
	gotLim := Match(limited, unknownSess)
	if !gotLim.Shown || !gotLim.ActorUnverified {
		t.Errorf("RE1-F9 limited vs session actor=assistant: shown=%v unverified=%v reason=%q, want shown+actor_unverified",
			gotLim.Shown, gotLim.ActorUnverified, gotLim.Reason)
	}

	// 2. Actor-excluded entry -> shown + ActorUnverified.
	excluded := ComputeApplicability(ApplicabilityInput{
		ID: "re1-f9-excluded",
		Corrections: []ApplicabilityCorrection{{
			ID: "ax1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionActor, Actor: ActorWorker,
		}},
	})
	gotExcl := Match(excluded, unknownSess)
	if !gotExcl.Shown || !gotExcl.ActorUnverified {
		t.Errorf("RE1-F9 excluded vs session actor=assistant: shown=%v unverified=%v reason=%q, want shown+actor_unverified",
			gotExcl.Shown, gotExcl.ActorUnverified, gotExcl.Reason)
	}

	// 3. Global actor ExcludeAll with a later lift -> shown + ActorUnverified;
	//    without a lift -> still hidden (excluded for every actor).
	liftedAll := ComputeApplicability(ApplicabilityInput{
		ID: "re1-f9-lifted-all",
		Corrections: []ApplicabilityCorrection{
			{ID: "na1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionActor, All: true},
			{ID: "hw1", Type: ApplicabilityHereToo, Dimension: CorrectionDimensionActor, Actor: ActorWorker},
		},
	})
	if got := Match(liftedAll, unknownSess); !got.Shown || !got.ActorUnverified {
		t.Errorf("RE1-F9 lifted ExcludeAll vs actor=assistant: shown=%v unverified=%v want shown+actor_unverified",
			got.Shown, got.ActorUnverified)
	}
	pureAll := ComputeApplicability(ApplicabilityInput{
		ID: "re1-f9-pure-all",
		Corrections: []ApplicabilityCorrection{
			{ID: "na1", Type: ApplicabilityNotHere, Dimension: CorrectionDimensionActor, All: true},
		},
	})
	if got := Match(pureAll, unknownSess); got.Shown || got.Reason != HideActorCorrected {
		t.Errorf("RE1-F9 unlifted ExcludeAll vs actor=assistant: shown=%v reason=%q want actor_corrected",
			got.Shown, got.Reason)
	}
}
