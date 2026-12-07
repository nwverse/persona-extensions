package curate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// TestColdTierSettleSubsetStreamingModes verifies M1 & S2:
//   - under direct unit-test applicability_merge=on, partial settleSubset
//     followed by full settleSubsetStreaming over a cold-tier Store never flips
//     status or widens scopes;
//   - cold birth-channel explicit-global members propagate explicit global;
//   - under applicability_merge=shadow, full settleSubsetStreaming appends a
//     non-zero snapshot (quiet dormancy prevented + class scope diff) and does
//     not accumulate across repeated runs.
func TestColdTierSettleSubsetStreamingModes(t *testing.T) {
	t.Setenv("ENKEEP_COLD_TIER", "on")
	t.Setenv(ApplicabilityMergeEnv, "")
	fixedNow := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	var activeDays []string
	startDay := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 200; i++ {
		activeDays = append(activeDays, startDay.AddDate(0, 0, i).Format("2006-01-02"))
	}
	activeDays = append(activeDays, "2026-12-06")

	setupColdCurator := func(mode string) *Curator {
		dir := t.TempDir()
		st, err := store.Open(dir)
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })
		st.S.ActiveDays = slices.Clone(activeDays)
		st.S.Entries["act-cold-ephem"] = &entry.Entry{
			ID: "act-cold-ephem", Facet: entry.Workflow, Grain: entry.Action, Type: "task_note",
			Text: "Check cold queue metrics", Status: entry.Stable, Origin: entry.Behavior,
			Clock: entry.ClockEphemeral, MemoryClass: entry.ClassEphemeral,
			First: "2026-09-25", Last: "2026-10-01", Count: 2,
			Evidence: []entry.Evidence{
				{Source: entry.SrcAssistant, Ref: "chats/ce1", Day: "2026-09-25", Who: entry.WhoSelf, Role: "user", Quote: "Check cold queue metrics"},
				{Source: entry.SrcAssistant, Ref: "chats/ce2", Day: "2026-10-01", Who: entry.WhoSelf, Role: "user", Quote: "Check cold queue metrics"},
			},
		}
		st.S.Entries["act-cold-cand-ephem"] = &entry.Entry{
			ID: "act-cold-cand-ephem", Facet: entry.Workflow, Grain: entry.Action, Type: "task_note",
			Text: "Inspect cold candidate queue lag", Status: entry.Candidate, Origin: entry.Behavior,
			Clock: entry.ClockEphemeral, MemoryClass: entry.ClassEphemeral,
			First: "2026-08-01", Last: "2026-08-01", Count: 1,
			Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/cce1", Day: "2026-08-01", Who: entry.WhoSelf, Role: "user"}},
		}
		st.S.Entries["act-cold-m1"] = &entry.Entry{
			ID: "act-cold-m1", Facet: entry.Interaction, Grain: entry.Action,
			Text: "Cold member scoped to ProjectAlpha", Status: entry.Candidate, Origin: entry.Behavior,
			Parent: "cls-cold-mix", First: "2026-08-01", Last: "2026-08-01", Count: 1,
			Scopes:   []entry.Scope{{Kind: entry.ScopeProject, Name: "ProjectAlpha"}},
			Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/cm1", Day: "2026-08-01", Workspace: "ProjectAlpha", Who: entry.WhoSelf, Role: "user"}},
		}
		st.S.Entries["act-cold-m2"] = &entry.Entry{
			ID: "act-cold-m2", Facet: entry.Interaction, Grain: entry.Action,
			Text: "Cold member defaulted global", Status: entry.Candidate, Origin: entry.Behavior,
			Parent: "cls-cold-mix", OriginVersion: "daily/21@rules/5",
			First: "2026-08-05", Last: "2026-08-05", Count: 1,
			Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}}, ScopeDefaulted: true,
			Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/cm2", Day: "2026-08-05", Who: entry.WhoSelf, Role: "user"}},
		}
		st.S.Entries["cls-cold-mix"] = &entry.Entry{
			ID: "cls-cold-mix", Facet: entry.Interaction, Grain: entry.Class, Type: "diff",
			Text: "Show diff summary before edits", Status: entry.Stable, Origin: entry.Behavior,
			Members: []string{"act-cold-m1", "act-cold-m2"}, First: "2026-08-01", Last: "2026-08-05", Count: 2,
			Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "ProjectAlpha"}},
		}
		// Second class mixing a cold concrete member (act-cold-m1) with a live explicit-global birth-channel member (SelfReport).
		st.S.Entries["act-cold-eg"] = &entry.Entry{
			ID: "act-cold-eg", Facet: entry.Interaction, Grain: entry.Action,
			Text: "Explicit global cold member", Status: entry.Candidate, Origin: entry.SelfReport,
			Parent: "cls-cold-eg", First: "2026-08-05", Last: "2026-08-05", Count: 1,
			Scopes:   []entry.Scope{{Kind: entry.ScopeGlobal}},
			Evidence: []entry.Evidence{{Source: entry.SrcAbout, Ref: "about/self", Day: "2026-08-05", Who: entry.WhoSelf, Role: "user"}},
		}
		st.S.Entries["cls-cold-eg"] = &entry.Entry{
			ID: "cls-cold-eg", Facet: entry.Interaction, Grain: entry.Class, Type: "verify",
			Text: "Verify state everywhere", Status: entry.Stable, Origin: entry.Behavior,
			Members: []string{"act-cold-m1", "act-cold-eg"}, First: "2026-08-01", Last: "2026-08-05", Count: 2,
			Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "ProjectAlpha"}},
		}
		st.Lock()
		if err := st.Save(); err != nil {
			st.Unlock()
			t.Fatalf("Save before Retier: %v", err)
		}
		if err := st.Retier("2026-12-06"); err != nil {
			st.Unlock()
			t.Fatalf("Retier: %v", err)
		}
		st.Unlock()
		if err := st.Close(); err != nil {
			t.Fatalf("Close after Retier: %v", err)
		}
		st2, err := store.Open(dir)
		if err != nil {
			t.Fatalf("reopen store with cold tier: %v", err)
		}
		t.Cleanup(func() { _ = st2.Close() })
		if !st2.S.HasColdStore() || st2.ColdLoaded() {
			t.Fatalf("expected unloaded cold tier: HasColdStore=%v ColdLoaded=%v", st2.S.HasColdStore(), st2.ColdLoaded())
		}
		cfg := Defaults()
		cfg.Language = "en"
		cfg.ApplicabilityMerge = mode
		c := &Curator{St: st2, Cfg: cfg, Loc: time.UTC, Now: func() time.Time { return fixedNow }}
		return c
	}

	// 1. Direct unit-test On mode: partial settle -> full streaming settle MUST NOT flip status or widen scopes.
	{
		c := setupColdCurator(ApplicabilityMergeOn)
		c.St.Lock()
		run1 := &store.Run{ID: "partial-on", Counts: map[string]int{}}
		c.settleSubsetStreaming("2026-12-06", run1, map[string]bool{"act-cold-ephem": true, "cls-cold-mix": true, "cls-cold-eg": true})
		if c.St.S.Entries["act-cold-ephem"].Status != entry.Stable {
			c.St.Unlock()
			t.Fatalf("partial settle flipped ephemeral to %q", c.St.S.Entries["act-cold-ephem"].Status)
		}
		if hasGlobalScope(c.St.S.Entries["cls-cold-mix"].Scopes) {
			c.St.Unlock()
			t.Fatalf("partial settle widened cls-cold-mix to global: %+v", c.St.S.Entries["cls-cold-mix"].Scopes)
		}
		if !hasGlobalScope(c.St.S.Entries["cls-cold-eg"].Scopes) || !hasConcreteScope(c.St.S.Entries["cls-cold-eg"].Scopes) {
			c.St.Unlock()
			t.Fatalf("cold explicit-global member should preserve union [global, project:ProjectAlpha], got %+v", c.St.S.Entries["cls-cold-eg"].Scopes)
		}

		// Now run full streaming settle (onlyIDs == nil).
		run2 := &store.Run{ID: "full-on", Counts: map[string]int{}}
		c.settleSubsetStreaming("2026-12-06", run2, nil)
		c.St.Unlock()
		if c.St.S.Entries["act-cold-ephem"].Status != entry.Stable {
			t.Fatalf("full streaming settle flipped ephemeral to %q", c.St.S.Entries["act-cold-ephem"].Status)
		}
		if hasGlobalScope(c.St.S.Entries["cls-cold-mix"].Scopes) {
			t.Fatalf("full streaming settle widened cls-cold-mix to global: %+v", c.St.S.Entries["cls-cold-mix"].Scopes)
		}
	}

	// 1b. Fresh unloaded cold store: full streaming settle FIRST (members strictly cold -> exercises coldLeaves.explicitGlobal).
	{
		c := setupColdCurator(ApplicabilityMergeOn)
		c.St.Lock()
		c.settleSubsetStreaming("2026-12-06", &store.Run{ID: "full-cold-first", Counts: map[string]int{}}, nil)
		c.St.Unlock()
		if c.St.S.Entries["act-cold-ephem"].Status != entry.Stable {
			t.Fatalf("cold-first full settle flipped ephemeral to %q", c.St.S.Entries["act-cold-ephem"].Status)
		}
		if hasGlobalScope(c.St.S.Entries["cls-cold-mix"].Scopes) {
			t.Fatalf("cold-first full settle widened cls-cold-mix to global: %+v", c.St.S.Entries["cls-cold-mix"].Scopes)
		}
		if !hasGlobalScope(c.St.S.Entries["cls-cold-eg"].Scopes) || !hasConcreteScope(c.St.S.Entries["cls-cold-eg"].Scopes) {
			t.Fatalf("cold-first full settle lost explicit-global union on cls-cold-eg: %+v", c.St.S.Entries["cls-cold-eg"].Scopes)
		}
	}

	// 2. Shadow mode: full streaming settle emits non-zero snapshot (quiet dormancy + S2 class scope diff)
	//    and repeating it does NOT accumulate counts.
	{
		c := setupColdCurator(ApplicabilityMergeShadow)
		c.St.Lock()
		c.settleSubsetStreaming("2026-12-06", &store.Run{ID: "full-sh-1", Counts: map[string]int{}}, nil)
		c.settleSubsetStreaming("2026-12-06", &store.Run{ID: "full-sh-2", Counts: map[string]int{}}, nil)
		c.St.Unlock()

		shadowPath := filepath.Join(c.St.Dir, ApplicabilityMergeShadowFile)
		snaps := readJSONLLines[CurateShadowSnapshot](t, shadowPath)
		if len(snaps) != 2 {
			t.Fatalf("expected 2 shadow snapshots from 2 full streaming runs, got %d", len(snaps))
		}
		if snaps[0].QuietDormancyPreventedTotal < 1 || snaps[0].ClassScopeDiffs < 1 {
			t.Fatalf("expected non-zero quiet dormancy and class scope diff in streaming shadow snapshot, got %+v", snaps[0])
		}
		if snaps[0].QuietDormancyPreventedTotal != snaps[1].QuietDormancyPreventedTotal {
			t.Fatalf("streaming shadow counts must not accumulate: %d vs %d", snaps[0].QuietDormancyPreventedTotal, snaps[1].QuietDormancyPreventedTotal)
		}
	}
}

// TestExplicitGlobalLiveChannelsAndEnvCoercion verifies:
//   - empty-scope SelfReport / FromOnboarding returns EntryHasExplicitGlobal=false,
//     while global-scope SelfReport (even ScopeDefaulted=true) returns true;
//   - merging empty-scope SelfReport + defaulted-global Behavior never forges
//     explicit global or writes any applies:* flags;
//   - current-system (persona) confirmed global Seed yields TriUnlimited live,
//     whereas legacy/external-platform confirmed global Seed evaluates standalone
//     as TriUnstated with provenance citation (zero applies:* flags in all modes);
//   - ENKEEP_APPLICABILITY_MERGE=on coerces curate to shadow and increments the
//     coercion warning counter + run count.
func TestExplicitGlobalLiveChannelsAndEnvCoercion(t *testing.T) {
	t.Setenv(ApplicabilityMergeEnv, "")
	fixedNow := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	// 1. Empty-scope SelfReport vs global-scope SelfReport.
	aboutEmpty := &entry.Entry{
		ID: "ab-empty", Facet: entry.Interaction, Grain: entry.Action,
		Text: "Keep answers concise", Origin: entry.SelfReport,
		Evidence: []entry.Evidence{{Source: entry.SrcAbout, Ref: "about/self", Day: "2026-11-01", Who: entry.WhoSelf, Role: "user"}},
	}
	if EntryHasExplicitGlobal(aboutEmpty) {
		t.Fatal("empty-scope SelfReport must have EntryHasExplicitGlobal=false")
	}

	aboutGlobalDefaulted := &entry.Entry{
		ID: "ab-glob-def", Facet: entry.Interaction, Grain: entry.Action,
		Text: "Keep answers concise", Origin: entry.SelfReport,
		Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}}, ScopeDefaulted: true,
		Evidence: []entry.Evidence{{Source: entry.SrcAbout, Ref: "about/self", Day: "2026-11-01", Who: entry.WhoSelf, Role: "user"}},
	}
	if !EntryHasExplicitGlobal(aboutGlobalDefaulted) {
		t.Fatal("global-scope SelfReport (even ScopeDefaulted=true) must have EntryHasExplicitGlobal=true")
	}

	// 2. Class entry with empty-scope SelfReport member + defaulted-global member -> NOT explicit global.
	clsSt := &store.State{Entries: map[string]*entry.Entry{
		"m-about-empty": aboutEmpty,
		"m-def-global": {
			ID: "m-def-global", Facet: entry.Interaction, Grain: entry.Action,
			Origin: entry.Behavior, OriginVersion: "daily/21@rules/5",
			Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}}, ScopeDefaulted: true,
		},
		"cls-bad": {
			ID: "cls-bad", Facet: entry.Interaction, Grain: entry.Class,
			Origin: entry.Behavior, OriginVersion: ConsolidatePrompt,
			Scopes:  []entry.Scope{{Kind: entry.ScopeGlobal}},
			Members: []string{"m-about-empty", "m-def-global"},
		},
	}}
	if EntryHasExplicitGlobalInState(clsSt, clsSt.Entries["cls-bad"]) {
		t.Fatal("class with empty-scope SelfReport + defaulted-global members must NOT be explicit global")
	}
	if !EntryLegacyDefaultGlobalInState(clsSt, clsSt.Entries["cls-bad"]) {
		t.Fatal("class with empty-scope SelfReport + defaulted-global members must be LegacyDefaultGlobal=true")
	}

	// 3. ImportSeeds writes ZERO applies:* flags under all modes; current-system
	//    (persona) confirmed global seed evaluates live as TriUnlimited, whereas
	//    legacy/external-platform confirmed global seed evaluates standalone as
	//    TriUnstated with provenance citation.
	seedStub := stubModelFunc(func(_ context.Context, _ model.Request) (model.Response, error) {
		return model.Response{Text: `{"items":[{"i":0,"category":""},{"i":1,"category":""}]}`, Model: "stub"}, nil
	})
	for _, mode := range []string{ApplicabilityMergeOff, ApplicabilityMergeShadow, ApplicabilityMergeOn} {
		c, _ := newCurator(t, seedStub, "shadow")
		c.Cfg.Language = "en"
		c.Cfg.ApplicabilityMerge = mode
		c.Now = func() time.Time { return fixedNow }
		rep, err := c.ImportSeeds(context.Background(), SeedFormat{
			Source: settle.SystemPersona,
			Items: []SeedItem{
				{ID: "sg-1", Kind: "rule", Text: "Always attach verification evidence", Scope: "global", Confirmed: "2026-11-01", TrustLevel: entry.SeedTrustUserConfirmed},
				{ID: "sp-1", Kind: "rule", Text: "Use alpha staging checks", Scope: "project:ProjectAlpha", Confirmed: "2026-11-01", TrustLevel: entry.SeedTrustUserConfirmed},
			},
		}, true, 0)
		if err != nil {
			t.Fatalf("ImportSeeds(%s): %v", mode, err)
		}
		var eGlob, eProj *entry.Entry
		for _, it := range rep.Items {
			if it.ID == "sg-1" {
				eGlob = c.St.S.Entries[it.Entry]
			}
			if it.ID == "sp-1" {
				eProj = c.St.S.Entries[it.Entry]
			}
		}
		for _, f := range append(slices.Clone(eGlob.Flags), eProj.Flags...) {
			if strings.HasPrefix(f, "applies:") {
				t.Fatalf("mode=%s ImportSeeds wrote unexpected applies:* flag %q", mode, f)
			}
		}
		if !EntryHasExplicitGlobal(eGlob) || EntryLegacyDefaultGlobal(eGlob) {
			t.Fatalf("mode=%s current-system confirmed global seed must evaluate explicit global live", mode)
		}
		appGlob := settle.ComputeApplicability(settle.ApplicabilityFromEntry(eGlob, EntryLegacyDefaultGlobal(eGlob), nil, nil))
		if appGlob.Place.Value != settle.TriUnlimited {
			t.Fatalf("mode=%s current-system confirmed global seed Place = %q, want unlimited", mode, appGlob.Place.Value)
		}
		if EntryHasExplicitGlobal(eProj) {
			t.Fatalf("mode=%s project seed must not evaluate explicit global", mode)
		}
	}

	// Legacy/external-platform confirmed global seed: NO applies:* flag, live Place == TriUnstated with citation.
	{
		c, _ := newCurator(t, seedStub, "shadow")
		c.Cfg.Language = "en"
		c.Cfg.ApplicabilityMerge = ApplicabilityMergeShadow
		c.Now = func() time.Time { return fixedNow }
		rep, err := c.ImportSeeds(context.Background(), SeedFormat{
			Source: "legacy_platform",
			Items: []SeedItem{
				{ID: "ext-1", Kind: "rule", Text: "Keep external archive guidance explicit", Scope: "global", Confirmed: "2026-11-01", TrustLevel: entry.SeedTrustUserConfirmed},
				{ID: "ext-2", Kind: "rule", Text: "Keep external project guidance explicit", Scope: "project:ProjectAlpha", Confirmed: "2026-11-01", TrustLevel: entry.SeedTrustUserConfirmed},
			},
		}, true, 0)
		if err != nil {
			t.Fatalf("ImportSeeds legacy_platform: %v", err)
		}
		eExt := c.St.S.Entries[rep.Items[0].Entry]
		for _, f := range eExt.Flags {
			if strings.HasPrefix(f, "applies:") {
				t.Fatalf("legacy-platform seed must NOT write applies:* flags: %v", eExt.Flags)
			}
		}
		if EntryHasExplicitGlobal(eExt) {
			t.Fatal("legacy-platform confirmed global seed must have EntryHasExplicitGlobal=false")
		}
		if !EntryLegacyDefaultGlobal(eExt) {
			t.Fatal("legacy-platform confirmed global seed must have EntryLegacyDefaultGlobal=true")
		}
		app := settle.ComputeApplicability(settle.ApplicabilityFromEntry(eExt, EntryLegacyDefaultGlobal(eExt), nil, nil))
		if app.Place.Value != settle.TriUnstated {
			t.Fatalf("legacy-platform confirmed global seed standalone Place = %q, want unstated", app.Place.Value)
		}
		m := settle.Match(app, settle.SessionFacts{
			Place: settle.Place{System: settle.SystemPersona, Project: "ProjectAlpha"},
			Now:   "2026-12-06",
		})
		if !m.Shown || !m.Cite {
			t.Fatalf("legacy-platform global seed in Persona must be shown WITH provenance citation, got %+v", m)
		}
	}

	// 4. ENKEEP_APPLICABILITY_MERGE=on coerces curate runtime to shadow, runs legacy
	//    thresholds as effective, writes shadow JSONL, and records warning count.
	{
		t.Setenv(ApplicabilityMergeEnv, "on")
		beforeCount := ApplicabilityMergeOnCoercedCount()
		var activeDays []string
		startDay := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
		for i := 0; i < 200; i++ {
			activeDays = append(activeDays, startDay.AddDate(0, 0, i).Format("2006-01-02"))
		}
		activeDays = append(activeDays, "2026-12-06")

		c, _ := newCurator(t, nil, "shadow")
		c.Cfg.Language = "en"
		c.Cfg.ApplicabilityMerge = ApplicabilityMergeOff
		c.Now = func() time.Time { return fixedNow }
		c.St.S.ActiveDays = activeDays
		c.St.S.Entries["ephem-env"] = &entry.Entry{
			ID: "ephem-env", Facet: entry.Workflow, Grain: entry.Action, Type: "task_note",
			Text: "Check staging queue metrics", Status: entry.Stable, Origin: entry.Behavior,
			Clock: entry.ClockEphemeral, MemoryClass: entry.ClassEphemeral,
			First: "2026-09-25", Last: "2026-10-01", Count: 2,
			Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/env1", Day: "2026-10-01", Who: entry.WhoSelf, Role: "user"}},
		}
		run := &store.Run{ID: "env-on-coerced", Counts: map[string]int{}}
		c.settleAll("2026-12-06", run)

		if c.St.S.Entries["ephem-env"].Status != entry.Dormant {
			t.Fatalf("env=on must execute shadow (legacy Dormant effective), got %q", c.St.S.Entries["ephem-env"].Status)
		}
		if ApplicabilityMergeOnCoercedCount() <= beforeCount {
			t.Fatalf("ApplicabilityMergeOnCoercedCount did not increment: before=%d after=%d", beforeCount, ApplicabilityMergeOnCoercedCount())
		}
		if run.Counts["applicability_merge_on_coerced_to_shadow"] < 1 {
			t.Fatalf("run.Counts missing applicability_merge_on_coerced_to_shadow: %+v", run.Counts)
		}
		snaps := readJSONLLines[CurateShadowSnapshot](t, filepath.Join(c.St.Dir, ApplicabilityMergeShadowFile))
		if len(snaps) != 1 || snaps[0].QuietDormancyPreventedTotal != 1 {
			t.Fatalf("expected 1 shadow snapshot from env=on coercion, got %+v", snaps)
		}
	}
}

type stubModelFunc func(ctx context.Context, r model.Request) (model.Response, error)

func (f stubModelFunc) Complete(ctx context.Context, r model.Request) (model.Response, error) {
	return f(ctx, r)
}

// TestDecideApplicabilityMergeFiveSceneProperty verifies finalized §5.7 #1:
//   - unresolved-name counterexample (Alpha in main vs defaulted global in W) is kept separate;
//   - cross-system unresolved-name counterexample (both Alpha, different systems) is kept separate;
//   - PersonFact is exempt from unresolved-name separation;
//   - across all 11 table rows and 6 scenes, for both KnownProjects=nil and
//     KnownProjects=["Alpha","W1","W2"], whenever DecideApplicabilityMerge
//     approves a merge (with KnownProjects=nil), the merged candidate matches
//     neither wider nor narrower than wider(A, B) at every scene.
func TestDecideApplicabilityMergeFiveSceneProperty(t *testing.T) {
	mkEntry := func(id string, origin entry.Origin, scopes []entry.Scope, def bool, evs []entry.Evidence) *entry.Entry {
		return &entry.Entry{
			ID: id, Facet: entry.Interaction, Grain: entry.Action,
			Text: "Follow deployment checklist", Origin: origin, OriginVersion: "daily/21@rules/5",
			Scopes: scopes, ScopeDefaulted: def, Evidence: evs,
		}
	}

	// 1. Direct counterexample 1: Alpha only in Scopes (main dialogue evidence) + defaulted global in W -> KEPT SEPARATE.
	alphaUnresMain := mkEntry("unres-alpha-main", entry.Behavior,
		[]entry.Scope{{Kind: entry.ScopeProject, Name: "Alpha"}}, false,
		[]entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/m1", Day: "2026-12-01", Who: entry.WhoSelf, Role: "user", SessionClass: entry.SessionDirectHuman}},
	)
	defInW := mkEntry("def-in-w", entry.Behavior,
		[]entry.Scope{{Kind: entry.ScopeGlobal}}, true,
		[]entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/w1", Day: "2026-12-02", Space: "work", Workspace: "W1", Who: entry.WhoSelf, Role: "user"}},
	)
	d1 := DecideApplicabilityMerge(alphaUnresMain, defInW, ApplicabilityMergeOptions{})
	d1Rev := DecideApplicabilityMerge(defInW, alphaUnresMain, ApplicabilityMergeOptions{})
	if d1.Merge || d1Rev.Merge || d1.Reason != KeepSeparatePostCheckMismatch || d1Rev.Reason != KeepSeparatePostCheckMismatch {
		t.Fatalf("unresolved Alpha + defaulted W must stay separate both ways: fwd=(%v,%s) rev=(%v,%s)", d1.Merge, d1.Reason, d1Rev.Merge, d1Rev.Reason)
	}
	if EntryDecisionSignature(alphaUnresMain, ApplicabilityMergeOptions{}) == EntryDecisionSignature(defInW, ApplicabilityMergeOptions{}) {
		t.Fatal("EntryDecisionSignature must distinguish unresolved project scope names")
	}

	// 2. Direct counterexample 2: both carry unresolved Alpha, but evidence on DIFFERENT systems -> KEPT SEPARATE.
	alphaSys2 := mkEntry("unres-alpha-sys2", entry.Behavior,
		[]entry.Scope{{Kind: entry.ScopeProject, Name: "Alpha"}}, false,
		[]entry.Evidence{{Source: "feishu", Ref: "feishu/c1", Day: "2026-12-02", Space: "work", Workspace: "W1", Who: entry.WhoSelf, Role: "user"}},
	)
	d2 := DecideApplicabilityMerge(alphaUnresMain, alphaSys2, ApplicabilityMergeOptions{})
	d2Rev := DecideApplicabilityMerge(alphaSys2, alphaUnresMain, ApplicabilityMergeOptions{})
	if d2.Merge || d2Rev.Merge || d2.Reason != KeepSeparatePostCheckMismatch || d2Rev.Reason != KeepSeparatePostCheckMismatch {
		t.Fatalf("cross-system unresolved Alpha must stay separate both ways: fwd=(%v,%s) rev=(%v,%s)", d2.Merge, d2.Reason, d2Rev.Merge, d2Rev.Reason)
	}

	// 3. PersonFact is exempt from unresolved project name separation.
	pfA := &entry.Entry{
		ID: "pf-a", Facet: entry.Persona, Grain: entry.Action, Type: "role",
		Text: "User leads infra team", Origin: entry.Behavior, OriginVersion: "daily/21@rules/5",
		Scopes:   []entry.Scope{{Kind: entry.ScopeProject, Name: "Alpha"}},
		Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/pf1", Day: "2026-12-01", Who: entry.WhoSelf, Role: "user", Quote: "I lead infra"}},
	}
	pfB := &entry.Entry{
		ID: "pf-b", Facet: entry.Persona, Grain: entry.Action, Type: "role",
		Text: "User leads infra team", Origin: entry.Behavior, OriginVersion: "daily/21@rules/5",
		Scopes:   []entry.Scope{{Kind: entry.ScopeProject, Name: "Beta"}},
		Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/pf2", Day: "2026-12-02", Who: entry.WhoSelf, Role: "user", Quote: "I lead infra"}},
	}
	if dPF := DecideApplicabilityMerge(pfA, pfB, ApplicabilityMergeOptions{}); !dPF.Merge {
		t.Fatalf("PersonFact must be exempt from unresolved-name check, got %+v", dPF)
	}

	// 4. Exhaustive 6-scene property test across all 11 table rows + unresolved pairs,
	//    checked under BOTH KnownProjects=nil AND KnownProjects=["Alpha","W1","W2"].
	unlimited := mkEntry("p-unl", entry.SelfReport,
		[]entry.Scope{{Kind: entry.ScopeGlobal}}, false,
		[]entry.Evidence{{Source: entry.SrcAbout, Ref: "about/self", Day: "2026-12-01", Who: entry.WhoSelf, Role: "user", SessionClass: entry.SessionDirectHuman, Authority: entry.AuthDirectSelfStatement}},
	)
	limW1 := mkEntry("p-lim-w1", entry.Behavior,
		[]entry.Scope{{Kind: entry.ScopeProject, Name: "W1"}}, false,
		[]entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/lw1", Day: "2026-12-01", Space: "work", Workspace: "W1", Who: entry.WhoSelf, Role: "user"}},
	)
	limW2 := mkEntry("p-lim-w2", entry.Behavior,
		[]entry.Scope{{Kind: entry.ScopeProject, Name: "W2"}}, false,
		[]entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/lw2", Day: "2026-12-02", Space: "work", Workspace: "W2", Who: entry.WhoSelf, Role: "user"}},
	)
	unstW1 := mkEntry("p-unst-w1", entry.Behavior,
		[]entry.Scope{{Kind: entry.ScopeGlobal}}, true,
		[]entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/uw1", Day: "2026-12-01", Space: "work", Workspace: "W1", Who: entry.WhoSelf, Role: "user"}},
	)
	unstW2 := mkEntry("p-unst-w2", entry.Behavior,
		[]entry.Scope{{Kind: entry.ScopeGlobal}}, true,
		[]entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/uw2", Day: "2026-12-02", Space: "work", Workspace: "W2", Who: entry.WhoSelf, Role: "user"}},
	)
	unstMain := mkEntry("p-unst-main", entry.Behavior,
		[]entry.Scope{{Kind: entry.ScopeGlobal}}, true,
		[]entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/um1", Day: "2026-12-01", Who: entry.WhoSelf, Role: "user", SessionClass: entry.SessionDirectHuman}},
	)
	unstNone := mkEntry("p-unst-none", entry.Behavior,
		[]entry.Scope{{Kind: entry.ScopeGlobal}}, true,
		[]entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/un1", Day: "2026-12-01", Who: entry.WhoSelf, Role: "user"}},
	)
	alphaUnresW1 := mkEntry("unres-alpha-w1", entry.Behavior,
		[]entry.Scope{{Kind: entry.ScopeProject, Name: "Alpha"}}, false,
		[]entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/aw1", Day: "2026-12-02", Space: "work", Workspace: "W1", Who: entry.WhoSelf, Role: "user"}},
	)

	scenes := []struct {
		name   string
		place  settle.Place
		isMain bool
	}{
		{"main_dialogue", settle.Place{System: settle.SystemPersona}, true},
		{"W1", settle.Place{System: settle.SystemPersona, Space: "work", Project: "W1"}, false},
		{"W2", settle.Place{System: settle.SystemPersona, Space: "work", Project: "W2"}, false},
		{"Alpha", settle.Place{System: settle.SystemPersona, Space: "work", Project: "Alpha"}, false},
		{"sibling_workspace", settle.Place{System: settle.SystemPersona, Space: "work", Project: "W3"}, false},
		{"other_system", settle.Place{System: "feishu", Space: "work", Project: "W1"}, false},
	}
	// matchRank orders visibility strength: hidden(0) < shown+citation(1) < shown-no-citation(2).
	matchRank := func(m settle.MatchResult) int {
		if !m.Shown {
			return 0
		}
		if m.Cite {
			return 1
		}
		return 2
	}

	pairs := []struct {
		name string
		a, b *entry.Entry
	}{
		{"row1_unl_unl", unlimited, unlimited},
		{"row2_unl_lim", unlimited, limW1},
		{"row3_unl_unst", unlimited, unstW1},
		{"row4_lim_lim", limW1, limW2},
		{"row5_lim_unst_place", limW1, unstW2},
		{"row6_lim_unst_main", limW1, unstMain},
		{"row7_lim_unst_none", limW1, unstNone},
		{"row8_unst_place_pair", unstW1, unstW2},
		{"row9_unst_place_main", unstW1, unstMain},
		{"row10_unst_with_none", unstW1, unstNone},
		{"row11_unst_main_pair", unstMain, unstMain},
		{"same_sys_unresolved_alpha_pair", alphaUnresMain, alphaUnresW1},
		{"diff_sys_unresolved_alpha_pair", alphaUnresMain, alphaSys2},
		{"unresolved_alpha_and_default_w", alphaUnresMain, defInW},
	}

	catalogs := [][]string{nil, {"Alpha", "W1", "W2"}}
	for _, p := range pairs {
		dec := DecideApplicabilityMerge(p.a, p.b, ApplicabilityMergeOptions{})
		if !dec.Merge {
			continue
		}
		for _, known := range catalogs {
			appA := settle.ComputeApplicability(settle.ApplicabilityFromEntry(p.a, EntryLegacyDefaultGlobal(p.a), nil, known))
			appB := settle.ComputeApplicability(settle.ApplicabilityFromEntry(p.b, EntryLegacyDefaultGlobal(p.b), nil, known))
			appM := settle.ComputeApplicability(settle.ApplicabilityFromEntry(dec.Candidate, dec.CandidateLegacyDefaultGlobal, nil, known))
			for _, sc := range scenes {
				facts := settle.SessionFacts{Place: sc.place, MainConversation: sc.isMain, Now: "2026-12-06"}
				rA := matchRank(settle.Match(appA, facts))
				rB := matchRank(settle.Match(appB, facts))
				rM := matchRank(settle.Match(appM, facts))
				want := max(rA, rB)
				if rM != want {
					t.Fatalf("pair=%s known=%v scene=%s: merged rank=%d, want wider(%d,%d)=%d",
						p.name, known, sc.name, rM, rA, rB, want)
				}
			}
		}
	}
}

// TestEvidenceDedupAndClassMergeNoMemberCopy verifies evidence dedup preference
// (preserving Quote and direct-user Authority) and that Class Merge never copies
// member evidence onto the parent class.
func TestEvidenceDedupAndClassMergeNoMemberCopy(t *testing.T) {
	t.Setenv(ApplicabilityMergeEnv, "")

	// 1. evidenceDedupKey / evidenceBetter preserves Quote & direct-user Authority.
	bare := entry.Evidence{Source: entry.SrcAssistant, Ref: "chats/q1", Day: "2026-12-01", Who: entry.WhoSelf, Role: "user"}
	quoted := entry.Evidence{Source: entry.SrcAssistant, Ref: "chats/q1", Day: "2026-12-01", Who: entry.WhoSelf, Role: "user", Quote: "Keep rollback notes", Authority: entry.AuthDirectSelfStatement}
	merged := mergeEvidenceDedupSorted([]entry.Evidence{bare}, []entry.Evidence{quoted})
	if !slices.ContainsFunc(merged, func(ev entry.Evidence) bool {
		return ev.Quote == "Keep rollback notes" && ev.Authority == entry.AuthDirectSelfStatement
	}) {
		t.Fatalf("mergeEvidenceDedupSorted dropped quoted/direct-authority row: %+v", merged)
	}

	// 2. Class Merge must NOT copy member evidence onto parent into.Evidence.
	c, _ := newCurator(t, nil, "shadow")
	c.Cfg.Language = "en"
	c.Cfg.ApplicabilityMerge = ApplicabilityMergeShadow
	c.St.S.Entries["act-1"] = &entry.Entry{
		ID: "act-1", Facet: entry.Interaction, Grain: entry.Action, Parent: "cls-1",
		Scopes:   []entry.Scope{{Kind: entry.ScopeProject, Name: "ProjectAlpha"}},
		Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/a1", Day: "2026-11-10", Workspace: "ProjectAlpha", Who: entry.WhoSelf, Role: "user"}},
	}
	c.St.S.Entries["act-2"] = &entry.Entry{
		ID: "act-2", Facet: entry.Interaction, Grain: entry.Action, Parent: "cls-2",
		Scopes:   []entry.Scope{{Kind: entry.ScopeProject, Name: "ProjectBeta"}},
		Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/a2", Day: "2026-11-12", Workspace: "ProjectBeta", Who: entry.WhoSelf, Role: "user"}},
	}
	c.St.S.Entries["cls-1"] = &entry.Entry{
		ID: "cls-1", Facet: entry.Interaction, Grain: entry.Class, Type: "diff",
		Text: "Show diff summary", Members: []string{"act-1"}, Status: entry.Stable, Origin: entry.Behavior,
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "ProjectAlpha"}},
	}
	c.St.S.Entries["cls-2"] = &entry.Entry{
		ID: "cls-2", Facet: entry.Interaction, Grain: entry.Class, Type: "diff",
		Text: "Present diff summary", Members: []string{"act-2"}, Status: entry.Stable, Origin: entry.Behavior,
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "ProjectBeta"}},
	}
	if err := c.Merge("cls-2", "cls-1", "same-system limited class merge", "r1"); err != nil {
		t.Fatalf("class Merge: %v", err)
	}
	if len(c.St.S.Entries["cls-1"].Evidence) != 0 {
		t.Fatalf("class Merge copied member evidence onto parent cls-1: %+v", c.St.S.Entries["cls-1"].Evidence)
	}
}

// TestShadowDecisionTelemetryWithoutSiblings verifies that shadow mode (and
// ENKEEP_APPLICABILITY_MERGE=on) never creates -ap<N> siblings or applies:*
// flags, while recording cell, keep-separate reason, reach bucket, scope/leverage
// diff, and same-text signature upper bound in applicability-merge-shadow-curate.jsonl.
func TestShadowDecisionTelemetryWithoutSiblings(t *testing.T) {
	fixedNow := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		name string
		cfg  string
		env  string
	}{
		{"shadow_cfg", ApplicabilityMergeShadow, ""},
		{"env_on_coerced", ApplicabilityMergeOff, ApplicabilityMergeOn},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(ApplicabilityMergeEnv, tc.env)
			cs, _ := newCurator(t, nil, "shadow")
			cs.Cfg.Language = "en"
			cs.Cfg.ApplicabilityMerge = tc.cfg
			cs.Now = func() time.Time { return fixedNow }

			sid1 := cs.Observe(&entry.Entry{
				Facet: entry.Interaction, Grain: entry.Action, Text: "Shadow sibling probe",
				Origin: entry.Behavior, OriginVersion: "daily/21@rules/5",
				Scopes:   []entry.Scope{{Kind: entry.ScopeProject, Name: "ProjectAlpha"}},
				Leverage: &entry.Leverage{Reach: entry.ReachProject, Horizon: entry.HorizonWeeks},
				Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/ss1", Day: "2026-11-10", Workspace: "ProjectAlpha", Who: entry.WhoSelf, Role: "user"}},
			}, "r1")
			sid2 := cs.Observe(&entry.Entry{
				Facet: entry.Interaction, Grain: entry.Action, Text: "Shadow sibling probe",
				Origin: entry.Behavior, OriginVersion: "daily/21@rules/5",
				Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}}, ScopeDefaulted: true,
				Leverage: &entry.Leverage{Reach: entry.ReachEveryTurn, Horizon: entry.HorizonLasting},
				Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/ss2", Day: "2026-11-12", Workspace: "ProjectBeta", Who: entry.WhoSelf, Role: "user"}},
			}, "r2")
			if sid1 != sid2 || len(cs.St.S.Entries) != 1 {
				t.Fatalf("must not create -ap1 sibling: sid1=%q sid2=%q entries=%d", sid1, sid2, len(cs.St.S.Entries))
			}
			for _, f := range cs.St.S.Entries[sid1].Flags {
				if strings.HasPrefix(f, "applies:") {
					t.Fatalf("must not write applies:* flags: %v", cs.St.S.Entries[sid1].Flags)
				}
			}
			snaps := readJSONLLines[CurateShadowSnapshot](t, filepath.Join(cs.St.Dir, ApplicabilityMergeShadowFile))
			if len(snaps) == 0 {
				t.Fatal("expected shadow decision snapshot line")
			}
			last := snaps[len(snaps)-1]
			if last.MergeCellCounts[string(MergeCellRow5LimitedUnstatedPlace)] != 1 ||
				last.KeepSeparateReasonCounts[string(KeepSeparateLimitedUnstated)] != 1 ||
				last.ReachCompareCounts["binding_diff"] != 1 ||
				last.ScopeMergeDiffs != 1 ||
				last.LeverageMergeDiffs != 1 ||
				last.SameTextGroupSigUpperBound[SameTextGroupID(sid1)] < 2 {
				t.Fatalf("unexpected shadow decision telemetry: %+v", last)
			}
		})
	}
}

// TestSettleScopedS3StableFallbackAndExpiryGap verifies S3:
//   - removing supporting evidence or detaching members drops Stable -> Candidate under direct on mode;
//   - after valid-time expiry -> Retired: a different-Text new entry takes effect cleanly, while
//     same-Text reactivation with a later end date is dropped by Observe (documented follow-up gap).
func TestSettleScopedS3StableFallbackAndExpiryGap(t *testing.T) {
	t.Setenv(ApplicabilityMergeEnv, "")
	fixedNow := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	// 1. Stable behavioral entry falls back to Candidate when evidence is forgotten.
	c, _ := newCurator(t, nil, "shadow")
	c.Cfg.Language = "en"
	c.Cfg.ApplicabilityMerge = ApplicabilityMergeOn
	c.Now = func() time.Time { return fixedNow }
	c.St.S.ActiveDays = []string{"2026-11-10", "2026-11-12", "2026-12-06"}

	c.St.S.Entries["cls-fb"] = &entry.Entry{
		ID: "cls-fb", Facet: entry.Interaction, Grain: entry.Class, Type: "style",
		Text: "Keep logs brief", Status: entry.Stable, Origin: entry.Behavior,
		Members: []string{"act-fb1", "act-fb2"}, First: "2026-11-10", Last: "2026-11-12", Count: 2,
	}
	c.St.S.Entries["act-fb1"] = &entry.Entry{
		ID: "act-fb1", Facet: entry.Interaction, Grain: entry.Action, Parent: "cls-fb",
		Text: "Keep logs brief 1", Status: entry.Candidate, Origin: entry.Behavior,
		First: "2026-11-10", Last: "2026-11-10", Count: 1,
		Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/fb1", Day: "2026-11-10", Who: entry.WhoSelf, Role: "user"}},
	}
	c.St.S.Entries["act-fb2"] = &entry.Entry{
		ID: "act-fb2", Facet: entry.Interaction, Grain: entry.Action, Parent: "cls-fb",
		Text: "Keep logs brief 2", Status: entry.Candidate, Origin: entry.Behavior,
		First: "2026-11-12", Last: "2026-11-12", Count: 1,
		Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/fb2", Day: "2026-11-12", Who: entry.WhoSelf, Role: "user"}},
	}
	// Forget chats/fb2 -> cls-fb drops to 1 day / 1 occurrence -> MUST drop Stable -> Candidate!
	c.forgetEntries(func(ref string) bool { return ref == "chats/fb2" })
	c.settleAll("2026-12-06", &store.Run{ID: "r-fb", Counts: map[string]int{}})
	if got := c.St.S.Entries["cls-fb"].Status; got != entry.Candidate {
		t.Fatalf("S3: stable class after forgetting member evidence stayed %q, want candidate", got)
	}

	// 2. Valid-time expiry -> Retired: different-Text new entry succeeds; same-Text sighting is dropped (known gap).
	idExp := c.Observe(&entry.Entry{
		Facet: entry.Workflow, Grain: entry.Action, Text: "Freeze schema migrations",
		Origin: entry.SelfReport, First: "2026-11-01", Last: "2026-11-01",
		Vt:       &entry.ValidTime{F: "2026-11-01", T: "2026-12-01", P: entry.VTPrecDay, B: entry.VTBasisStated},
		Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/exp1", Day: "2026-11-01", Who: entry.WhoSelf, Role: "user"}},
	}, "r-exp1")
	c.settleAll("2026-12-06", &store.Run{ID: "r-exp2", Counts: map[string]int{}})
	if c.St.S.Entries[idExp].Status != entry.Retired {
		t.Fatalf("expired entry status = %q, want retired", c.St.S.Entries[idExp].Status)
	}

	// Different text with extended end date takes effect cleanly.
	idExtNew := c.Observe(&entry.Entry{
		Facet: entry.Workflow, Grain: entry.Action, Text: "Freeze schema migrations through December 31",
		Origin: entry.SelfReport, First: "2026-12-06", Last: "2026-12-06",
		Vt:       &entry.ValidTime{F: "2026-12-06", T: "2026-12-31", P: entry.VTPrecDay, B: entry.VTBasisStated},
		Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/exp2", Day: "2026-12-06", Who: entry.WhoSelf, Role: "user"}},
	}, "r-exp3")
	c.settleAll("2026-12-06", &store.Run{ID: "r-exp4", Counts: map[string]int{}})
	if c.St.S.Entries[idExtNew] == nil || c.St.S.Entries[idExtNew].Status != entry.Stable {
		t.Fatalf("different-text extended entry should become Stable, got %+v", c.St.S.Entries[idExtNew])
	}

	// Documented follow-up gap: exact same Text with later end date hits Retired in Observe and returns "".
	idSameDrop := c.Observe(&entry.Entry{
		Facet: entry.Workflow, Grain: entry.Action, Text: "Freeze schema migrations",
		Origin: entry.SelfReport, First: "2026-12-06", Last: "2026-12-06",
		Vt:       &entry.ValidTime{F: "2026-12-06", T: "2026-12-31", P: entry.VTPrecDay, B: entry.VTBasisStated},
		Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/exp3", Day: "2026-12-06", Who: entry.WhoSelf, Role: "user"}},
	}, "r-exp5")
	if idSameDrop != "" {
		t.Fatalf("expected documented S3 gap (same-Text post-Retired Observe drop), got %q", idSameDrop)
	}
}

// TestCurateSecondaryFixesS8S11S13 verifies recountWithMode, S8 sidecar forget
// scrubbing, S11 text-only weekly suggestion, and S13 depth-2 citations.
func TestCurateSecondaryFixesS8S11S13(t *testing.T) {
	t.Setenv(ApplicabilityMergeEnv, "")
	fixedNow := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	// 1. recount always uses legacy off accumulation (safe for ReplayEvents),
	//    while recountWithMode(..., ApplicabilityMergeOn) uses scoped accumulation.
	{
		st := &store.State{Entries: map[string]*entry.Entry{
			"m1": {
				ID: "m1", Facet: entry.Interaction, Grain: entry.Action,
				Scopes:   []entry.Scope{{Kind: entry.ScopeProject, Name: "ProjectAlpha"}},
				Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/s4a", Day: "2026-11-10", Workspace: "ProjectAlpha"}},
			},
			"m2": {
				ID: "m2", Facet: entry.Interaction, Grain: entry.Action, OriginVersion: "daily/21@rules/5",
				Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}}, ScopeDefaulted: true,
				Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/s4b", Day: "2026-11-12"}},
			},
		}}
		clsOn := &entry.Entry{ID: "cls-on", Facet: entry.Interaction, Grain: entry.Class, Members: []string{"m1", "m2"}}
		st.Entries[clsOn.ID] = clsOn
		recountWithMode(st, clsOn, ApplicabilityMergeOn)
		if hasGlobalScope(clsOn.Scopes) {
			t.Fatalf("recountWithMode(on) widened class to global: %+v", clsOn.Scopes)
		}
		clsLegacy := &entry.Entry{ID: "cls-legacy", Facet: entry.Interaction, Grain: entry.Class, Members: []string{"m1", "m2"}}
		st.Entries[clsLegacy.ID] = clsLegacy
		recount(st, clsLegacy)
		if !hasGlobalScope(clsLegacy.Scopes) {
			t.Fatalf("recount(legacy) should preserve legacy union, got %+v", clsLegacy.Scopes)
		}
	}

	// 2. S8: ForgetSources scrubs periodic-evidence.jsonl and periodic-suggestions.jsonl;
	//    provenance is capped at 20 with provenance_total.
	{
		c, _ := newCurator(t, nil, "shadow")
		c.Cfg.Language = "en"
		c.Cfg.ApplicabilityMerge = ApplicabilityMergeShadow
		c.Now = func() time.Time { return fixedNow }

		id := c.Observe(&entry.Entry{
			Facet: entry.Interaction, Grain: entry.Action, Text: "Verify state everywhere",
			Origin: entry.Behavior, OriginVersion: "daily/21@rules/5",
			Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}},
			Evidence: []entry.Evidence{
				{Source: entry.SrcAssistant, Ref: "chats/keep-1", Day: "2026-11-10", Who: entry.WhoSelf, Role: "user"},
				{Source: entry.SrcAssistant, Ref: "chats/drop-1", Day: "2026-11-12", Who: entry.WhoSelf, Role: "user"},
			},
		}, "r1")
		var manyCites []PeriodicCitation
		for i := 0; i < 25; i++ {
			manyCites = append(manyCites, PeriodicCitation{EntryID: id, Source: entry.SrcAssistant, Ref: fmt.Sprintf("chats/keep-%d", i+1), Day: "2026-11-10"})
		}
		evCap := PeriodicEvidenceRecord{ID: "pev-cap", TargetID: id, TargetKind: "entry", SourceTier: SourceTierPeriodic, Pass: "curate_weekly", Period: "2026-W49", Day: "2026-12-06", Action: "cap_test", Summary: "cap test"}
		c.recordPeriodicSidecars(&evCap, nil, manyCites, []string{id})

		evDrop := PeriodicEvidenceRecord{ID: "pev-drop", TargetID: "target-other", TargetKind: "entry", SourceTier: SourceTierPeriodic, Pass: "curate_weekly", Period: "2026-W49", Day: "2026-12-06", Action: "drop_test", Summary: "drop test"}
		sugDrop := PeriodicSuggestionRecord{ID: "psg-drop", TargetID: "target-other", TargetKind: "entry", SourceTier: SourceTierPeriodic, Pass: "curate_weekly", Period: "2026-W49", Day: "2026-12-06", Action: "drop_test"}
		c.recordPeriodicSidecars(&evDrop, &sugDrop, []PeriodicCitation{{EntryID: "e-x", Source: entry.SrcAssistant, Ref: "chats/drop-1", Day: "2026-11-12"}}, []string{"target-other"})

		evsBefore := readJSONLLines[PeriodicEvidenceRecord](t, filepath.Join(c.St.Dir, PeriodicEvidenceFile))
		if len(evsBefore) != 2 || len(evsBefore[0].Provenance) != maxPeriodicProvenance || evsBefore[0].ProvenanceTotal != 25 {
			t.Fatalf("expected 20-capped provenance + total=25, got %+v", evsBefore)
		}

		if _, _, err := c.forgetWithStatus(func(ref string) bool { return ref == "chats/drop-1" }); err != nil {
			t.Fatalf("forgetWithStatus: %v", err)
		}
		evsAfter := readJSONLLines[PeriodicEvidenceRecord](t, filepath.Join(c.St.Dir, PeriodicEvidenceFile))
		sugsAfter := readJSONLLines[PeriodicSuggestionRecord](t, filepath.Join(c.St.Dir, PeriodicSuggestionsFile))
		if len(evsAfter) != 1 || evsAfter[0].ID != "pev-cap" || len(sugsAfter) != 0 {
			t.Fatalf("S8: forgotten sidecar records not scrubbed: evs=%+v sugs=%+v", evsAfter, sugsAfter)
		}
	}

	// 3. S11: applyMerges under direct on mode emits suggestion when ONLY k.Text changes.
	{
		c, _ := newCurator(t, nil, "shadow")
		c.Cfg.Language = "en"
		c.Cfg.ApplicabilityMerge = ApplicabilityMergeOn
		c.Now = func() time.Time { return fixedNow }
		k := &entry.Entry{
			ID: "cls-reword", Facet: entry.Interaction, Grain: entry.Class, Type: "style",
			Text: "Old class wording", Situation: "Same situation", Status: entry.Stable, Origin: entry.Behavior,
			Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/rw1", Day: "2026-11-10", Who: entry.WhoSelf, Role: "user"}},
		}
		c.St.S.Entries[k.ID] = k
		run := &store.Run{ID: "w-s11", Period: "2026-W49", Counts: map[string]int{}}
		c.applyMerges(map[string]*entry.Entry{"k1": k}, []mergeKind{{
			Classes:   []string{"k1"},
			Situation: "Same situation",
			Text:      "Improved class wording",
			Reason:    "clearer phrasing",
		}}, "2026-12-06", run)
		if run.Counts["periodic_merge_suggestions"] != 1 {
			t.Fatalf("S11: text-only change did not emit periodic suggestion: %+v", run.Counts)
		}
		if c.St.S.Entries[k.ID].Text != "Old class wording" {
			t.Fatalf("S11: on mode mutated text: %q", c.St.S.Entries[k.ID].Text)
		}
	}

	// 4. S13: collectEntryCitations walks Abstract -> Class -> Action (depth 2).
	{
		st := &store.State{Entries: map[string]*entry.Entry{
			"act-d2": {
				ID: "act-d2", Facet: entry.Judgement, Grain: entry.Action,
				Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/d2", Day: "2026-11-10", Workspace: "ProjectAlpha"}},
			},
			"cls-d1": {
				ID: "cls-d1", Facet: entry.Judgement, Grain: entry.Class,
				Members: []string{"act-d2"},
			},
			"abs-d0": {
				ID: "abs-d0", Facet: entry.Judgement, Grain: entry.Abstract,
				Members: []string{"cls-d1"},
			},
		}}
		cites := collectEntryCitations(st, st.Entries["abs-d0"])
		if len(cites) != 1 || cites[0].Ref != "chats/d2" {
			t.Fatalf("S13: collectEntryCitations did not reach action depth: %+v", cites)
		}
	}
}

// TestCurateShadowMatchesOffByteIdentical verifies that both applicability_merge=shadow
// and ENKEEP_APPLICABILITY_MERGE=on produce 100% byte-identical state.Entries (including
// Flags, with ZERO exclusions) and 100% byte-identical Events() compared to off mode.
func TestCurateShadowMatchesOffByteIdentical(t *testing.T) {
	fixedNow := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

	runWorkload := func(cfgMode, envMode string) (entriesJSON, eventsJSON []byte) {
		t.Setenv(ApplicabilityMergeEnv, envMode)
		c, _ := newCurator(t, nil, "shadow")
		c.Cfg.Language = "en"
		c.Cfg.ApplicabilityMerge = cfgMode
		c.Now = func() time.Time { return fixedNow }
		c.St.S.ActiveDays = []string{"2026-10-01", "2026-11-10", "2026-11-20", "2026-12-06"}

		idA := c.Observe(&entry.Entry{
			Facet: entry.Interaction, Grain: entry.Action, Text: "Attach rollback notes before config edits",
			Origin: entry.Behavior, OriginVersion: "daily/21@rules/5",
			Scopes:   []entry.Scope{{Kind: entry.ScopeProject, Name: "ProjectAlpha"}},
			Leverage: &entry.Leverage{Reach: entry.ReachProject, Horizon: entry.HorizonWeeks},
			Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/so1", Day: "2026-11-10", Workspace: "ProjectAlpha", Who: entry.WhoSelf, Role: "user", Quote: "Attach rollback notes"}},
		}, "r1")
		c.Observe(&entry.Entry{
			Facet: entry.Interaction, Grain: entry.Action, Text: "Attach rollback notes before config edits",
			Origin: entry.Behavior, OriginVersion: "daily/21@rules/5",
			Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}}, ScopeDefaulted: true,
			Leverage: &entry.Leverage{Reach: entry.ReachEveryTurn, Horizon: entry.HorizonLasting},
			Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/so2", Day: "2026-11-20", Who: entry.WhoSelf, Role: "user", Quote: "Attach rollback notes"}},
		}, "r2")
		idB := c.Observe(&entry.Entry{
			Facet: entry.Interaction, Grain: entry.Action, Text: "Verify state everywhere",
			Origin:   entry.SelfReport,
			Scopes:   []entry.Scope{{Kind: entry.ScopeGlobal}},
			Evidence: []entry.Evidence{{Source: entry.SrcAbout, Ref: "about/self", Day: "2026-11-20", Who: entry.WhoSelf, Role: "user", SessionClass: entry.SessionDirectHuman, Authority: entry.AuthDirectSelfStatement, Quote: "Verify state everywhere"}},
		}, "r3")
		idC := c.Observe(&entry.Entry{
			Facet: entry.Interaction, Grain: entry.Action, Text: "Include rollback instructions for config edits",
			Origin: entry.Behavior, OriginVersion: "daily/21@rules/5",
			Scopes:   []entry.Scope{{Kind: entry.ScopeProject, Name: "ProjectBeta"}},
			Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/so4", Day: "2026-11-22", Workspace: "ProjectBeta", Who: entry.WhoSelf, Role: "user"}},
		}, "r4")
		if err := c.Merge(idC, idA, "merge action pair", "r5"); err != nil {
			t.Fatalf("Merge(%s/%s): %v", cfgMode, envMode, err)
		}
		_ = idB
		c.settleAll("2026-12-06", &store.Run{ID: "r6", Counts: map[string]int{}})

		rawEntries, err := json.Marshal(c.St.S.Entries)
		if err != nil {
			t.Fatalf("marshal entries (%s/%s): %v", cfgMode, envMode, err)
		}
		evs, err := c.St.Events()
		if err != nil {
			t.Fatalf("Events (%s/%s): %v", cfgMode, envMode, err)
		}
		rawEvents, err := json.Marshal(evs)
		if err != nil {
			t.Fatalf("marshal events (%s/%s): %v", cfgMode, envMode, err)
		}
		return rawEntries, rawEvents
	}

	offEntries, offEvents := runWorkload(ApplicabilityMergeOff, "")
	shadowEntries, shadowEvents := runWorkload(ApplicabilityMergeShadow, "")
	envOnEntries, envOnEvents := runWorkload(ApplicabilityMergeOff, ApplicabilityMergeOn)

	if !bytes.Equal(offEntries, shadowEntries) {
		t.Fatalf("shadow Entries diverged from off (zero exclusions):\noff:    %s\nshadow: %s", string(offEntries), string(shadowEntries))
	}
	if !bytes.Equal(offEvents, shadowEvents) {
		t.Fatalf("shadow Events diverged from off (zero exclusions):\noff:    %s\nshadow: %s", string(offEvents), string(shadowEvents))
	}
	if !bytes.Equal(offEntries, envOnEntries) {
		t.Fatalf("env=on Entries diverged from off (zero exclusions):\noff:    %s\nenv_on: %s", string(offEntries), string(envOnEntries))
	}
	if !bytes.Equal(offEvents, envOnEvents) {
		t.Fatalf("env=on Events diverged from off (zero exclusions):\noff:    %s\nenv_on: %s", string(offEvents), string(envOnEvents))
	}
}
