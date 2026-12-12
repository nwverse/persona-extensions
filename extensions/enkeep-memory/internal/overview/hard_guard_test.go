package overview

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
)

type stubModel struct {
	fn func(step string, user string) any
}

func (m *stubModel) Complete(_ context.Context, r model.Request) (model.Response, error) {
	out := m.fn(r.Step, r.User)
	b, _ := json.Marshal(out)
	return model.Response{Text: string(b)}, nil
}

// Case #1: Both recount paths (RefreshWithOptions standard weekly.go:recount and
// ApplicabilityMergeOn weekly_scoped.go:recountScopedWithClaims) preserve Hard,
// HardSource, Rooted, Lifecycle, and Gate for hard contracts even with single-scene
// non-confirmed evidence.
func TestHardRatchetBothRecountPaths(t *testing.T) {
	e1 := action("e1", entry.Interaction, "greenhouse", entry.SrcAssistant, "2026-11-10", "water herbs before sunrise")
	st := state(e1)
	ts := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	makePattern := func() *Pattern {
		return &Pattern{
			ID:          "ov:0000000001",
			Facet:       string(entry.Interaction),
			Kind:        KindContract,
			Lifecycle:   Core,
			Hard:        true,
			HardSource:  HardSourceLegacyGrandfathered,
			Rooted:      true,
			Text:        "Always water the greenhouse herbs before sunrise",
			EvidenceIDs: []string{"e1"},
			Created:     "2026-10-01T00:00:00Z",
		}
	}

	// Path 1: standard RefreshWithOptions (ApplicabilityMergeOff -> weekly.go recount).
	sOff := newState()
	sOff.Patterns["ov:0000000001"] = makePattern()
	RefreshWithOptions(st, sOff, ts, RefreshOptions{ApplicabilityMerge: ApplicabilityMergeOff})
	pOff := sOff.Patterns["ov:0000000001"]
	if !pOff.Hard || pOff.HardSource != HardSourceLegacyGrandfathered || !pOff.Rooted || pOff.Lifecycle != Core || pOff.Gate != "" {
		t.Fatalf("standard refresh broke hard invariant: Hard=%v HardSource=%q Rooted=%v Lifecycle=%q Gate=%q",
			pOff.Hard, pOff.HardSource, pOff.Rooted, pOff.Lifecycle, pOff.Gate)
	}

	// Path 2: ApplicabilityMergeOn RefreshWithOptions + direct recountScopedWithClaims (weekly_scoped.go).
	sOn := newState()
	sOn.Patterns["ov:0000000001"] = makePattern()
	RefreshWithOptions(st, sOn, ts, RefreshOptions{ApplicabilityMerge: ApplicabilityMergeOn})
	pOn := sOn.Patterns["ov:0000000001"]
	if !pOn.Hard || pOn.HardSource != HardSourceLegacyGrandfathered || !pOn.Rooted || pOn.Lifecycle != Core || pOn.Gate != "" {
		t.Fatalf("scoped refresh broke hard invariant: Hard=%v HardSource=%q Rooted=%v Lifecycle=%q Gate=%q",
			pOn.Hard, pOn.HardSource, pOn.Rooted, pOn.Lifecycle, pOn.Gate)
	}

	pScoped := makePattern()
	recountScopedWithClaims(st, pScoped, "", curate.ClaimsReadOff, nil)
	if !pScoped.Hard || pScoped.HardSource != HardSourceLegacyGrandfathered || !pScoped.Rooted || pScoped.Lifecycle != Core || pScoped.Gate != "" {
		t.Fatalf("recountScopedWithClaims broke hard invariant: Hard=%v HardSource=%q Rooted=%v Lifecycle=%q Gate=%q",
			pScoped.Hard, pScoped.HardSource, pScoped.Rooted, pScoped.Lifecycle, pScoped.Gate)
	}
}

// Case #2: Merge protection in Reconcile and Monthly rejects hard patterns as merged-away
// targets, preserves stronger HardSource on keep, and prevents model text from overwriting
// a hard keep pattern's text.
func TestHardMergeProtectionAndInheritance(t *testing.T) {
	e1 := action("e1", entry.Interaction, "library", entry.SrcAssistant, "2026-11-01", "keep shelves sorted")
	e2 := action("e2", entry.Interaction, "kitchen", entry.SrcAsk, "2026-11-10", "label spice jars")
	e3 := action("e3", entry.Interaction, "garden", entry.SrcAgent, "2026-11-18", "lock shed at dusk")
	st := state(e1, e2, e3)

	// Subtest A: Reconcile rejects hard x as merge source, and preserves keep.Text + keep.HardSource when merging non-hard y.
	s := newState()
	s.Patterns["ov:0000000001"] = &Pattern{
		ID: "ov:0000000001", Facet: string(entry.Interaction), Kind: KindContract, Lifecycle: Core,
		Text: "Keep library shelves sorted by author", EvidenceIDs: []string{"e1"},
	}
	s.Patterns["ov:0000000002"] = &Pattern{
		ID: "ov:0000000002", Facet: string(entry.Interaction), Kind: KindContract, Lifecycle: Core,
		Hard: true, HardSource: HardSourceLegacyGrandfathered, Rooted: true,
		Text: "Never leave the greenhouse gate unlatched", EvidenceIDs: []string{"e2"},
	}
	s.Patterns["ov:0000000003"] = &Pattern{
		ID: "ov:0000000003", Facet: string(entry.Interaction), Kind: KindContract, Lifecycle: Core,
		Hard: true, HardSource: HardSourceUserConfirmed, Rooted: true,
		Text: "Always label kitchen spice jars clearly", EvidenceIDs: []string{"e3"},
	}
	s.Patterns["ov:0000000004"] = &Pattern{
		ID: "ov:0000000004", Facet: string(entry.Interaction), Kind: KindContract, Lifecycle: Core,
		Text: "Put dates on kitchen jars", EvidenceIDs: []string{"e1"},
	}

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(origOut)

	r := &Runner{
		Route: &model.Route{Medium: []string{"stub"}},
		Model: &stubModel{fn: func(step, user string) any {
			var in reconcileInput
			_ = json.Unmarshal([]byte(user), &in)
			byText := map[string]string{}
			for _, p := range in.Patterns {
				byText[p.Text] = p.ID
			}
			return reconcileOutput{
				Merges: []reconcileMerge{
					{
						Keep:  byText["Keep library shelves sorted by author"],
						Merge: []string{byText["Never leave the greenhouse gate unlatched"]},
						Text:  "Merged model text that should not apply",
					},
					{
						Keep:  byText["Always label kitchen spice jars clearly"],
						Merge: []string{byText["Put dates on kitchen jars"]},
						Text:  "Model rewrite that must not overwrite hard keep text",
					},
				},
			}
		}},
	}
	if _, err := r.Reconcile(context.Background(), st, s, &Run{Counts: map[string]int{}}, "", "2026-12-12T00:00:00Z"); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}

	hardX := s.Patterns["ov:0000000002"]
	if !hardX.Used() || hardX.HardSource != HardSourceLegacyGrandfathered || !hardX.Hard {
		t.Fatalf("hard pattern was merged away: Lifecycle=%q Hard=%v HardSource=%q", hardX.Lifecycle, hardX.Hard, hardX.HardSource)
	}
	hardKeep := s.Patterns["ov:0000000003"]
	if hardKeep.HardSource != HardSourceUserConfirmed || hardKeep.Text != "Always label kitchen spice jars clearly" {
		t.Fatalf("hard keep mutated: HardSource=%q Text=%q", hardKeep.HardSource, hardKeep.Text)
	}
	if s.Patterns["ov:0000000004"].Lifecycle != Retired {
		t.Fatalf("expected non-hard y to be retired after merge, got %q", s.Patterns["ov:0000000004"].Lifecycle)
	}
	if !strings.Contains(logBuf.String(), `"op":"merge_blocked"`) || !strings.Contains(logBuf.String(), `"id":"ov:0000000002"`) {
		t.Fatalf("expected merge_blocked audit log for ov:0000000002, got: %s", logBuf.String())
	}

	// Subtest B: mergeHardSource precedence.
	k := &Pattern{HardSource: HardSourceLegacyGrandfathered}
	mergeHardSource(k, &Pattern{HardSource: HardSourceSeedHard})
	if k.HardSource != HardSourceSeedHard || !k.Hard || !k.Rooted {
		t.Fatalf("expected seed_hard to beat legacy_grandfathered, got %+v", k)
	}
	mergeHardSource(k, &Pattern{HardSource: HardSourceUserConfirmed})
	if k.HardSource != HardSourceUserConfirmed {
		t.Fatalf("expected user_confirmed to beat seed_hard, got %q", k.HardSource)
	}
	mergeHardSource(k, &Pattern{HardSource: HardSourceLegacyGrandfathered})
	if k.HardSource != HardSourceUserConfirmed {
		t.Fatalf("mergeHardSource must not downgrade user_confirmed, got %q", k.HardSource)
	}
}

// Case #3: Ops-runbook heuristic must not change Kind or strip Hard on hard patterns
// across recount, recountScopedWithClaims, syncOpsRunbookEntries, and Reconcile.
// Also verifies samePattern includes HardSource.
func TestHardOpsRunbookHeuristicExemptAndSamePattern(t *testing.T) {
	e1 := action("e1", entry.Interaction, "workshop", entry.SrcAssistant, "2026-11-10", "never run docker prune without asking")
	st := state(e1)

	p := &Pattern{
		ID:          "ov:0000000005",
		Facet:       string(entry.Interaction),
		Kind:        KindContract,
		Lifecycle:   Core,
		Hard:        true,
		HardSource:  HardSourceLegacyGrandfathered,
		Rooted:      true,
		Text:        "Never run docker system prune or systemctl restart without confirmation",
		EvidenceIDs: []string{"e1"},
	}

	recount(st, p, "")
	if p.Kind != KindContract || !p.Hard {
		t.Fatalf("recount diverted hard contract to ops_runbook: Kind=%q Hard=%v", p.Kind, p.Hard)
	}

	recountScopedWithClaims(st, p, "", curate.ClaimsReadOff, nil)
	if p.Kind != KindContract || !p.Hard {
		t.Fatalf("recountScopedWithClaims diverted hard contract: Kind=%q Hard=%v", p.Kind, p.Hard)
	}

	s := newState()
	s.Patterns[p.ID] = p
	r := &Runner{Route: &model.Route{Medium: []string{"stub"}}, Model: &stubModel{fn: func(string, string) any { return reconcileOutput{} }}}
	if _, err := r.Reconcile(context.Background(), st, s, &Run{Counts: map[string]int{}}, "", "2026-12-12T00:00:00Z"); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if p.Kind != KindContract || !p.Hard {
		t.Fatalf("Reconcile stage 0 diverted hard contract: Kind=%q Hard=%v", p.Kind, p.Hard)
	}

	// samePattern must detect HardSource changes.
	cp := clonePattern(p)
	if !samePattern(p, cp) {
		t.Fatalf("expected identical patterns to match in samePattern")
	}
	cp.HardSource = HardSourceUserConfirmed
	if samePattern(p, cp) {
		t.Fatalf("expected samePattern to return false when HardSource differs")
	}
}

// Case #5 (overview part): Holder.Update blocks automatic mutations on all hard patterns
// and logs text-free hard_guard_blocked; Holder.UpdateExplicitUser exempts ONLY allowedIDs
// (logging explicit_user_update) while still guarding all other hard patterns.
func TestHolderUpdateGuardAndExplicitUserAllowlist(t *testing.T) {
	dir := t.TempDir()
	h, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	// Seed two hard patterns (prev has none yet, so initial insert is allowed).
	err = h.Update(func(s *State) (bool, error) {
		s.Patterns["ov:0000000001"] = &Pattern{
			ID: "ov:0000000001", Facet: string(entry.Interaction), Kind: KindContract,
			Lifecycle: Core, Hard: true, HardSource: HardSourceLegacyGrandfathered, Rooted: true,
			Text: "Keep garden tools dry in the shed",
		}
		s.Patterns["ov:0000000002"] = &Pattern{
			ID: "ov:0000000002", Facet: string(entry.Interaction), Kind: KindContract,
			Lifecycle: Core, Hard: true, HardSource: HardSourceLegacyGrandfathered, Rooted: true,
			Text: "Lock the library reading room at sunset",
		}
		return true, nil
	})
	if err != nil {
		t.Fatalf("seed Update: %v", err)
	}

	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(origOut)

	// 1) Automatic Holder.Update tries to strip Hard and rewrite Text on both.
	err = h.Update(func(s *State) (bool, error) {
		for _, id := range []string{"ov:0000000001", "ov:0000000002"} {
			p := s.Patterns[id]
			p.Hard = false
			p.HardSource = ""
			p.Rooted = false
			p.Lifecycle = Candidate
			p.Text = "rewritten"
		}
		return true, nil
	})
	if err != nil {
		t.Fatalf("auto Update: %v", err)
	}
	snap := h.Snapshot()
	for id, wantText := range map[string]string{
		"ov:0000000001": "Keep garden tools dry in the shed",
		"ov:0000000002": "Lock the library reading room at sunset",
	} {
		p := snap.Patterns[id]
		if !p.Hard || p.HardSource != HardSourceLegacyGrandfathered || !p.Rooted || p.Lifecycle != Core || p.Text != wantText {
			t.Fatalf("auto Update was not guarded for %s: %+v", id, p)
		}
	}
	logs := logBuf.String()
	if strings.Count(logs, `"op":"hard_guard_blocked"`) != 2 {
		t.Fatalf("expected 2 hard_guard_blocked log lines, got:\n%s", logs)
	}
	if strings.Contains(logs, "garden tools") || strings.Contains(logs, "reading room") || strings.Contains(logs, "rewritten") {
		t.Fatalf("audit log must be text-free, got:\n%s", logs)
	}

	// 2) UpdateExplicitUser allows ONLY ov:0000000001; ov:0000000002 must still be guarded!
	logBuf.Reset()
	err = h.UpdateExplicitUser("user_unhard", []string{"ov:0000000001"}, func(s *State) (bool, error) {
		p1 := s.Patterns["ov:0000000001"]
		p1.Hard = false
		p1.HardSource = ""
		p1.Text = "Updated by user"

		p2 := s.Patterns["ov:0000000002"]
		p2.Hard = false
		p2.HardSource = ""
		p2.Text = "Unauthorized side-effect rewrite"
		return true, nil
	})
	if err != nil {
		t.Fatalf("UpdateExplicitUser: %v", err)
	}
	snap = h.Snapshot()
	if p1 := snap.Patterns["ov:0000000001"]; p1.Hard || p1.HardSource != "" || p1.Text != "Updated by user" {
		t.Fatalf("allowed ID ov:0000000001 should have been updated, got %+v", p1)
	}
	if p2 := snap.Patterns["ov:0000000002"]; !p2.Hard || p2.HardSource != HardSourceLegacyGrandfathered || p2.Text != "Lock the library reading room at sunset" {
		t.Fatalf("non-allowed ID ov:0000000002 must remain guarded, got %+v", p2)
	}
	logs = logBuf.String()
	if !strings.Contains(logs, `"op":"explicit_user_update"`) || !strings.Contains(logs, `"id":"ov:0000000001"`) || !strings.Contains(logs, `"reason":"user_unhard"`) {
		t.Fatalf("expected explicit_user_update log for ov:0000000001, got:\n%s", logs)
	}
	if !strings.Contains(logs, `"op":"hard_guard_blocked"`) || !strings.Contains(logs, `"id":"ov:0000000002"`) {
		t.Fatalf("expected hard_guard_blocked log for ov:0000000002, got:\n%s", logs)
	}
}
