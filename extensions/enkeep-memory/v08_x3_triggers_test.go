package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

type mockTriggerModel struct {
	calls int
	fn    func(req model.Request) (model.Response, error)
}

func (m *mockTriggerModel) Complete(_ context.Context, r model.Request) (model.Response, error) {
	m.calls++
	return m.fn(r)
}

func makeSyntheticCorrectionEntry(id string, facet entry.Facet, day, text, situation, object, quote string) *entry.Entry {
	return &entry.Entry{
		ID:        id,
		Facet:     facet,
		Grain:     entry.Class,
		Type:      "correction",
		Text:      text,
		Situation: situation,
		Object:    object,
		Status:    entry.Stable,
		Origin:    entry.Behavior,
		First:     day,
		Last:      day,
		Count:     2,
		Tagged:    true,
		Evidence: []entry.Evidence{{
			Source:    entry.SrcAssistant,
			Ref:       "chats/syn-room",
			Day:       day,
			N:         2,
			Who:       entry.WhoSelf,
			Authority: entry.AuthDirectSelfCorrection,
			Quote:     quote,
		}},
	}
}

// TestV08X3_PopulationCapFacetBalanceAndAdmissionGates verifies Opus P0-1 & §6.2:
//   - Hard cap N <= 400.
//   - Behavioral 4 facets balanced with every behavioral facet <= 40%.
//   - Dedicated [界] guardrail quota never squeezed out and excluded from 4-facet ratio.
//   - Standing rules, candidate entries, S6-only assistant notes, rules without correction evidence,
//     and post-cutoff rules (first_seen >= as_of) are all strictly rejected.
func TestV08X3_PopulationCapFacetBalanceAndAdmissionGates(t *testing.T) {
	st := &store.State{
		Version: store.Version,
		Entries: map[string]*entry.Entry{},
	}
	ls := ledger.NewState()

	// Populate heavily skewed behavioral facets: interaction=260, tools=100, judgement=100, workflow=80 (sum 540 > 400)
	// plus 12 [界] guardrails.
	addBatch := func(prefix string, facet entry.Facet, n int) {
		for i := 0; i < n; i++ {
			id := fmt.Sprintf("%s-%03d", prefix, i)
			st.Entries[id] = makeSyntheticCorrectionEntry(
				id, facet, "2026-06-01",
				fmt.Sprintf("Verify checkpoint-%s-%03d before proceeding.", prefix, i),
				fmt.Sprintf("preparing artifact-%s-%03d", prefix, i),
				fmt.Sprintf("module-%s-%03d", prefix, i),
				fmt.Sprintf("Always validate module-%s-%03d first.", prefix, i),
			)
		}
	}
	addBatch("int", entry.Interaction, 260)
	addBatch("tls", entry.Tools, 100)
	addBatch("jdg", entry.Judgement, 100)
	addBatch("wfl", entry.Workflow, 80)

	for i := 0; i < 12; i++ {
		gid := fmt.Sprintf("lg-guard-%02d", i)
		ls.Rules[gid] = &ledger.LedgerRule{
			ID:              gid,
			Kind:            ledger.KindGuardrail,
			Scope:           "global",
			Text:            fmt.Sprintf("Never infer motive-%02d without explicit confirmation.", i),
			Status:          ledger.StatusActive,
			Origin:          ledger.OriginExtracted,
			GuardrailExempt: true,
			ViolationCount:  2,
			ViolationDays:   []string{"2026-06-01"},
			FirstSeen:       "2026-06-01",
			LastEvidenceAt:  "2026-06-01",
		}
	}

	// Negative admission cases that MUST be rejected:
	// 1. Standing rule (in StandingIDs)
	st.Entries["int-standing"] = makeSyntheticCorrectionEntry("int-standing", entry.Interaction, "2026-06-01", "Standing rule", "standing sit", "standing-mod", "Standing quote")
	// 2. Candidate status (not stable/shifting)
	cand := makeSyntheticCorrectionEntry("int-candidate", entry.Interaction, "2026-06-01", "Candidate rule", "cand sit", "cand-mod", "Cand quote")
	cand.Status = entry.Candidate
	st.Entries[cand.ID] = cand
	// 3. Pure S6 assistant_note (no non-S6 correction)
	st.Entries["int-s6"] = &entry.Entry{
		ID: "int-s6", Facet: entry.Interaction, Status: entry.Stable, Origin: entry.OriginAssistantNote,
		Text: "S6 inferred preference", Object: "s6-tool", First: "2026-06-01", Last: "2026-06-01", Count: 3, Tagged: true,
		Evidence: []entry.Evidence{{Source: entry.SrcMemory, Day: "2026-06-01", Authority: entry.AuthAIInferred, Quote: "S6 note"}},
	}
	// 4. Stable behavioral rule with ZERO correction/violation evidence
	st.Entries["int-no-corr"] = &entry.Entry{
		ID: "int-no-corr", Facet: entry.Interaction, Status: entry.Stable, Origin: entry.Behavior,
		Type: "preference", Text: "Likes dark terminal themes", Object: "terminal-theme", First: "2026-06-01", Last: "2026-06-01", Count: 3, Tagged: true,
		Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Day: "2026-06-01", Who: entry.WhoSelf, Authority: entry.AuthDirectSelfStatement, Quote: "I like dark themes."}},
	}
	// 5. Post-cutoff rule (first_seen >= AsOfDay 2026-06-10)
	st.Entries["int-post-cut"] = makeSyntheticCorrectionEntry("int-post-cut", entry.Interaction, "2026-06-10", "Future rule", "future sit", "future-mod", "Future quote")

	rep, err := curate.CompileRuleTriggers(context.Background(), st, ls, curate.TriggerCompileOptions{
		DetOnly:     true,
		DryRun:      true,
		AsOfDay:     "2026-06-10",
		StandingIDs: map[string]bool{"int-standing": true},
		CorpusTurns: []string{"Routine unrelated discussion about coffee and weather."},
	})
	if err != nil {
		t.Fatalf("CompileRuleTriggers: %v", err)
	}
	if rep.ModelCalls != 0 {
		t.Fatalf("det-only must make 0 model calls, got %d", rep.ModelCalls)
	}
	if rep.AdmittedTotal > curate.DefaultTriggerMaxPopulation {
		t.Fatalf("population cap violated: AdmittedTotal=%d > %d", rep.AdmittedTotal, curate.DefaultTriggerMaxPopulation)
	}
	if rep.AdmittedGuardrails != 12 {
		t.Fatalf("expected all 12 dedicated [界] guardrails preserved, got %d", rep.AdmittedGuardrails)
	}
	if rep.AdmittedMaxFacetShare > 0.40+1e-9 {
		t.Fatalf("behavioral 4-facet <=40%% violated: maxShare=%.4f byFacet=%+v", rep.AdmittedMaxFacetShare, rep.AdmittedByFacet)
	}
	if rep.ActiveMaxFacetShare > 0.40+1e-9 {
		t.Fatalf("active behavioral 4-facet <=40%% violated: maxShare=%.4f byFacet=%+v", rep.ActiveMaxFacetShare, rep.ActiveByFacet)
	}
	if rep.DetFallbackMomentWordHits != 0 {
		t.Fatalf("det_fallback must have 0 momentWord hits, got %d", rep.DetFallbackMomentWordHits)
	}

	admittedIDs := map[string]bool{}
	for _, c := range rep.Compiled {
		admittedIDs[c.RuleID] = true
	}
	for _, rejected := range []string{"int-standing", "int-candidate", "int-s6", "int-no-corr", "int-post-cut"} {
		if admittedIDs[rejected] {
			t.Fatalf("ineligible rule %q must not be admitted", rejected)
		}
	}
}

// TestV08X3_ExplicitOnlyAntiAndModelOverwritesDetFallback verifies Opus P0-2 & D9:
//   - Curator-inferred Exception (not in user's own verbatim quote) NEVER produces Anti terms, even if the model suggests them.
//   - User-explicit exception in user's own quote DOES allow grounded Anti terms.
//   - Successful model compile overwrites previous det_fallback spec (never coexists).
func TestV08X3_ExplicitOnlyAntiAndModelOverwritesDetFallback(t *testing.T) {
	st := &store.State{
		Version: store.Version,
		Entries: map[string]*entry.Entry{
			// Rule A: curator-inferred Exception ONLY (user quote states no exception).
			"rule-inferred-exc": {
				ID:        "rule-inferred-exc",
				Facet:     entry.Workflow,
				Grain:     entry.Class,
				Type:      "correction",
				Text:      "Run canary validation before flipping traffic.",
				Situation: "canary rollout on cluster",
				Object:    "canary-controller",
				Exception: "skip when running sandbox tests", // curator-inferred only!
				Status:    entry.Stable,
				Origin:    entry.Behavior,
				First:     "2026-06-01",
				Last:      "2026-06-01",
				Count:     2,
				Tagged:    true,
				Evidence: []entry.Evidence{{
					Source:    entry.SrcAssistant,
					Ref:       "chats/r1",
					Day:       "2026-06-01",
					N:         2,
					Who:       entry.WhoSelf,
					Authority: entry.AuthDirectSelfCorrection,
					Quote:     "Stop flipping cluster traffic before canary validation finishes.",
				}},
			},
			// Rule B: user explicitly states exception in their own verbatim quote.
			"rule-explicit-exc": {
				ID:        "rule-explicit-exc",
				Facet:     entry.Tools,
				Grain:     entry.Class,
				Type:      "correction",
				Text:      "Always verify checksum before uploading release bundle.",
				Situation: "uploading release bundle",
				Object:    "artifact-uploader",
				Status:    entry.Stable,
				Origin:    entry.Behavior,
				First:     "2026-06-01",
				Last:      "2026-06-01",
				Count:     2,
				Tagged:    true,
				Evidence: []entry.Evidence{{
					Source:    entry.SrcAssistant,
					Ref:       "chats/r2",
					Day:       "2026-06-01",
					N:         2,
					Who:       entry.WhoSelf,
					Authority: entry.AuthDirectSelfCorrection,
					Quote:     "Always verify bundle checksum before uploading, unless I explicitly ask for a draft-preview.",
				}},
			},
			// Rule C: abstract rule with only broad/momentWord text -> det_fallback must NOT use momentWords and demotes.
			"rule-broad-only": {
				ID:        "rule-broad-only",
				Facet:     entry.Interaction,
				Grain:     entry.Class,
				Type:      "correction",
				Text:      "汇报工具任务",
				Situation: "汇报",
				Impact:    entry.Impact{Moment: "report", Action: "keep brief"},
				Status:    entry.Stable,
				Origin:    entry.Behavior,
				First:     "2026-06-01",
				Last:      "2026-06-01",
				Count:     2,
				Tagged:    true,
				Evidence: []entry.Evidence{{
					Source:    entry.SrcAssistant,
					Ref:       "chats/r3",
					Day:       "2026-06-01",
					N:         2,
					Who:       entry.WhoSelf,
					Authority: entry.AuthDirectSelfCorrection,
					Quote:     "汇报时工具任务简短点",
				}},
			},
		},
	}

	// Step 1: det-only pass writes det_fallback.
	detRep, err := curate.CompileRuleTriggers(context.Background(), st, nil, curate.TriggerCompileOptions{
		DetOnly:     true,
		DryRun:      false,
		CorpusTurns: []string{"Unrelated chat about lunch menus."},
	})
	if err != nil {
		t.Fatalf("det compile: %v", err)
	}
	if detRep.DetFallbackMomentWordHits != 0 {
		t.Fatalf("expected 0 momentWords in det_fallback, got %d", detRep.DetFallbackMomentWordHits)
	}
	if st.Entries["rule-inferred-exc"].Triggers == nil || st.Entries["rule-inferred-exc"].Triggers.Source != entry.TriggerSourceDetFallback {
		t.Fatalf("expected det_fallback on rule-inferred-exc: %+v", st.Entries["rule-inferred-exc"].Triggers)
	}
	for _, cl := range st.Entries["rule-inferred-exc"].Triggers.Clauses {
		if len(cl.Anti) != 0 {
			t.Fatalf("curator-inferred Exception leaked into det_fallback Anti: %+v", cl.Anti)
		}
	}
	// Broad-only rule must be demoted cleanly (no wire triggers, zero momentWords).
	if st.Entries["rule-broad-only"].Triggers == nil || !st.Entries["rule-broad-only"].Triggers.Demoted || st.Entries["rule-broad-only"].Triggers.ToWire() != nil {
		t.Fatalf("expected broad-only rule demoted to recall-only, got %+v", st.Entries["rule-broad-only"].Triggers)
	}

	// Step 2: model-enabled pass with synthetic mock model attempting to emit Anti on BOTH rules.
	// Rule A's Anti must be stripped (no user-explicit exception); Rule B's grounded Anti ("draft-preview") must survive.
	// And Source must upgrade cleanly from det_fallback -> model (D9).
	mock := &mockTriggerModel{
		fn: func(req model.Request) (model.Response, error) {
			out := map[string]any{
				"items": []map[string]any{
					{
						"rule_id": "rule-inferred-exc",
						"clauses": []map[string]any{
							{"all": []string{"canary-controller", "traffic"}, "anti": []string{"sandbox"}},
						},
					},
					{
						"rule_id": "rule-explicit-exc",
						"clauses": []map[string]any{
							{"all": []string{"artifact-uploader", "checksum"}, "anti": []string{"draft-preview", "hallucinated-exc"}},
						},
					},
					{
						"rule_id": "rule-broad-only",
						"clauses": []map[string]any{},
					},
				},
			}
			b, _ := json.Marshal(out)
			return model.Response{Text: string(b), Model: "synthetic-mock"}, nil
		},
	}
	modRep, err := curate.CompileRuleTriggers(context.Background(), st, nil, curate.TriggerCompileOptions{
		Model:       mock,
		DryRun:      false,
		CorpusTurns: []string{"Unrelated chat about lunch menus."},
	})
	if err != nil {
		t.Fatalf("model compile: %v", err)
	}
	if modRep.ModelCalls != 1 || modRep.ModelUpgrades < 2 {
		t.Fatalf("expected 1 mock call and det_fallback->model upgrades, got calls=%d upgrades=%d", modRep.ModelCalls, modRep.ModelUpgrades)
	}
	spA := st.Entries["rule-inferred-exc"].Triggers
	if spA.Source != entry.TriggerSourceModel {
		t.Fatalf("D9 failed: expected model to overwrite det_fallback, got source=%q", spA.Source)
	}
	if len(spA.Clauses) != 1 || len(spA.Clauses[0].Anti) != 0 {
		t.Fatalf("P0-2 violation: curator-inferred Exception Anti must be stripped on model output, got %+v", spA.Clauses)
	}
	spB := st.Entries["rule-explicit-exc"].Triggers
	if spB.Source != entry.TriggerSourceModel || len(spB.Clauses) != 1 || len(spB.Clauses[0].Anti) != 1 || spB.Clauses[0].Anti[0] != "draft-preview" {
		t.Fatalf("expected only user-explicit grounded Anti 'draft-preview', got %+v", spB)
	}

	// Step 3: Re-running model compile with unchanged Basis must hit cache with 0 additional model calls.
	prevCalls := mock.calls
	cachedRep, err := curate.CompileRuleTriggers(context.Background(), st, nil, curate.TriggerCompileOptions{
		Model:       mock,
		DryRun:      false,
		CorpusTurns: []string{"Unrelated chat about lunch menus."},
	})
	if err != nil {
		t.Fatalf("cached model compile: %v", err)
	}
	if mock.calls != prevCalls || cachedRep.CacheHits != 3 {
		t.Fatalf("Basis cache miss: calls delta=%d cacheHits=%d, want 0 / 3", mock.calls-prevCalls, cachedRep.CacheHits)
	}
}

// TestV08X3_BudgetedReplayTighteningAndGlobalCap verifies Opus P0-3:
//   - Rule with p̂_i > 0.5% is auto-tightened (wide clause dropped or All anchor added).
//   - Rule that remains > 0.5% even after tightening is demoted to recall-only (empty wire triggers).
//   - When Σ p̂_i > 2.5 across surviving rules, rules are demoted in descending p̂_i order until Σ p̂_i <= 2.5.
func TestV08X3_BudgetedReplayTighteningAndGlobalCap(t *testing.T) {
	// Build a 1,000-turn corpus so 0.5% = 5 turns.
	corpus := make([]string, 1000)
	for i := range corpus {
		switch {
		case i < 40: // 4.0% hit rate for "alpha-broad" alone; only 2 turns (0.2%) have both "alpha-broad" + "narrow-anchor"
			if i < 2 {
				corpus[i] = "Please inspect alpha-broad with narrow-anchor enabled."
			} else {
				corpus[i] = "General note mentioning alpha-broad only."
			}
		case i < 80: // 4.0% hit rate for "always-flood" with no narrower anchor
			corpus[i] = "Routine chatter mentioning always-flood everywhere."
		default:
			corpus[i] = fmt.Sprintf("Ordinary conversation turn %d with no special trigger terms.", i)
		}
	}

	st := &store.State{
		Version: store.Version,
		Entries: map[string]*entry.Entry{
			"r-tighten": makeSyntheticCorrectionEntry(
				"r-tighten", entry.Workflow, "2026-06-01",
				"Check narrow-anchor whenever touching alpha-broad.",
				"updating alpha-broad with narrow-anchor",
				"narrow-anchor",
				"Verify narrow-anchor before changing alpha-broad.",
			),
			"r-untightenable": makeSyntheticCorrectionEntry(
				"r-untightenable", entry.Tools, "2026-06-01",
				"Always double check always-flood.",
				"always-flood",
				"always-flood",
				"Careful with always-flood.",
			),
		},
	}

	mock := &mockTriggerModel{
		fn: func(req model.Request) (model.Response, error) {
			out := map[string]any{
				"items": []map[string]any{
					{
						"rule_id": "r-tighten",
						"clauses": []map[string]any{
							{"all": []string{"alpha-broad"}}, // 4% -> must auto-tighten by adding narrow-anchor (0.2%)
						},
					},
					{
						"rule_id": "r-untightenable",
						"clauses": []map[string]any{
							{"all": []string{"always-flood"}}, // 4% -> no narrower anchor -> must demote!
						},
					},
				},
			}
			b, _ := json.Marshal(out)
			return model.Response{Text: string(b)}, nil
		},
	}

	rep, err := curate.CompileRuleTriggers(context.Background(), st, nil, curate.TriggerCompileOptions{
		Model:       mock,
		DryRun:      false,
		CorpusTurns: corpus,
	})
	if err != nil {
		t.Fatalf("CompileRuleTriggers: %v", err)
	}
	spTight := st.Entries["r-tighten"].Triggers
	if spTight == nil || spTight.Demoted || len(spTight.Clauses) == 0 {
		t.Fatalf("expected r-tighten to survive via auto-tightening, got %+v", spTight)
	}
	if spTight.EstRate > curate.DefaultTriggerMaxRuleRate {
		t.Fatalf("tightened rule EstRate=%.4f exceeded 0.005", spTight.EstRate)
	}
	if rep.TightenedCount != 1 {
		t.Fatalf("expected TightenedCount=1, got %d", rep.TightenedCount)
	}

	spDem := st.Entries["r-untightenable"].Triggers
	if spDem == nil || !spDem.Demoted || spDem.DemoteReason != entry.TriggerDemoteRateExceeded || spDem.ToWire() != nil {
		t.Fatalf("expected r-untightenable demoted (rate_exceeded) with nil wire, got %+v", spDem)
	}
	if rep.DemotedRateCount != 1 {
		t.Fatalf("expected DemotedRateCount=1, got %d", rep.DemotedRateCount)
	}

	// Part 2: Global budget Σ p̂_i <= MaxTotalRate (test with MaxTotalRate = 0.010 and 4 rules at 0.004, 0.004, 0.003, 0.002 -> sum 0.013).
	// Highest-rate rules (0.004) must be demoted first until Σ p̂_i <= 0.010!
	globalCorpus := make([]string, 1000)
	for i := range globalCorpus {
		switch {
		case i < 4:
			globalCorpus[i] = "mentioning token-high-a"
		case i < 8:
			globalCorpus[i] = "mentioning token-high-b"
		case i < 11:
			globalCorpus[i] = "mentioning token-mid-c"
		case i < 13:
			globalCorpus[i] = "mentioning token-low-d"
		default:
			globalCorpus[i] = "plain neutral line"
		}
	}
	st2 := &store.State{
		Version: store.Version,
		Entries: map[string]*entry.Entry{
			"g-high-a": makeSyntheticCorrectionEntry("g-high-a", entry.Interaction, "2026-06-01", "Rule A", "token-high-a", "token-high-a", "Quote A"),
			"g-high-b": makeSyntheticCorrectionEntry("g-high-b", entry.Tools, "2026-06-01", "Rule B", "token-high-b", "token-high-b", "Quote B"),
			"g-mid-c":  makeSyntheticCorrectionEntry("g-mid-c", entry.Judgement, "2026-06-01", "Rule C", "token-mid-c", "token-mid-c", "Quote C"),
			"g-low-d":  makeSyntheticCorrectionEntry("g-low-d", entry.Workflow, "2026-06-01", "Rule D", "token-low-d", "token-low-d", "Quote D"),
		},
	}
	rep2, err := curate.CompileRuleTriggers(context.Background(), st2, nil, curate.TriggerCompileOptions{
		DetOnly:      true,
		DryRun:       false,
		CorpusTurns:  globalCorpus,
		MaxRuleRate:  0.005,
		MaxTotalRate: 0.010,
	})
	if err != nil {
		t.Fatalf("global budget compile: %v", err)
	}
	if rep2.SumEstRate > 0.010+1e-9 {
		t.Fatalf("global budget violated: SumEstRate=%.5f > 0.010", rep2.SumEstRate)
	}
	if rep2.DemotedBudgetCount != 1 {
		t.Fatalf("expected exactly 1 highest-rate rule demoted by global budget, got %d", rep2.DemotedBudgetCount)
	}
	// The lowest-rate rules (g-mid-c=0.003, g-low-d=0.002) MUST stay active while one 0.004 rule was demoted.
	if st2.Entries["g-low-d"].Triggers.Demoted || st2.Entries["g-mid-c"].Triggers.Demoted {
		t.Fatalf("global budget demoted lower-rate rules instead of highest-rate rule")
	}
	if !(st2.Entries["g-high-a"].Triggers.Demoted || st2.Entries["g-high-b"].Triggers.Demoted) {
		t.Fatalf("expected one of the highest-rate (0.004) rules to be demoted by global budget")
	}
}

// TestV08X3_CLIAndIncrementalByteForByteIdenticalAndBoundaryWiring verifies Opus D8 & X0/X3 integration:
//   - `backfill-triggers` CLI and `Curator.CompileIncrementalTriggers` produce byte-for-byte identical TriggerSpecs
//     for the exact same Basis.
//   - `hardeval trigger-boundary` directly reads persisted X3 TriggerSpecs & Basis from state.json/ledger-state.json
//     with ZERO manual `-triggers` file and achieves 0.0% BasisMismatchRate.
func TestV08X3_CLIAndIncrementalByteForByteIdenticalAndBoundaryWiring(t *testing.T) {
	setupDir := func() string {
		dir := t.TempDir()
		st, err := store.Open(dir)
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		st.S.Entries["i-canary"] = makeSyntheticCorrectionEntry(
			"i-canary", entry.Workflow, "2026-06-01",
			"Check canary-monitor before flipping staging traffic.",
			"flipping staging traffic on canary-monitor",
			"canary-monitor",
			"Always inspect canary-monitor before traffic cutover.",
		)
		st.S.Entries["t-schema"] = makeSyntheticCorrectionEntry(
			"t-schema", entry.Tools, "2026-06-02",
			"Run schema-lint before applying database migration.",
			"applying schema-lint database migration",
			"schema-lint",
			"Never apply migration without schema-lint.",
		)
		// Add 300 neutral pre-split background turns and 300 post-split turns for replay + boundary measurement.
		for i := 0; i < 300; i++ {
			st.S.Entries[fmt.Sprintf("w-bg-pre-%03d", i)] = &entry.Entry{
				ID: fmt.Sprintf("w-bg-pre-%03d", i), Facet: entry.World, Status: entry.Stable,
				Text: fmt.Sprintf("Background fact %d", i), First: "2026-06-03", Last: "2026-06-03", Count: 1, Tagged: true,
				Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Day: "2026-06-03", Who: entry.WhoSelf, Quote: fmt.Sprintf("Neutral pre-split note number %d about docs.", i)}},
			}
			st.S.Entries[fmt.Sprintf("w-bg-post-%03d", i)] = &entry.Entry{
				ID: fmt.Sprintf("w-bg-post-%03d", i), Facet: entry.World, Status: entry.Stable,
				Text: fmt.Sprintf("Post background fact %d", i), First: "2026-06-12", Last: "2026-06-12", Count: 1, Tagged: true,
				Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Day: "2026-06-12", Who: entry.WhoSelf, Quote: fmt.Sprintf("Neutral post-split note number %d about icons.", i)}},
			}
		}
		if err := st.Save(); err != nil {
			t.Fatalf("save state: %v", err)
		}
		ls := ledger.NewState()
		ls.Rules["lr-deploy-check"] = &ledger.LedgerRule{
			ID:             "lr-deploy-check",
			Kind:           ledger.KindRule,
			Scope:          "project:Helios-Core",
			Text:           "Verify helios-checklist before cutting Helios-Core release.",
			Status:         ledger.StatusActive,
			Origin:         ledger.OriginExtracted,
			ViolationCount: 2,
			ViolationDays:  []string{"2026-06-02"},
			ViolationEvents: []ledger.SightingEvent{{
				ID:    "ev-v1",
				Day:   "2026-06-02",
				Quote: "Do not cut Helios-Core release before checking helios-checklist.",
			}},
			FirstSeen:      "2026-06-02",
			LastEvidenceAt: "2026-06-02",
		}
		if err := ledger.SaveState(dir, ls); err != nil {
			t.Fatalf("save ledger: %v", err)
		}
		return dir
	}

	// Path A: backfill-triggers CLI
	dirCLI := setupDir()
	cliRep, err := runBackfillTriggers(context.Background(), backfillTriggersConfig{
		StateArg:      dirCLI,
		DryRun:        false,
		DetOnly:       true,
		AsOfDay:       "2026-06-10",
		ResidentBytes: 4096,
		Quiet:         true,
	})
	if err != nil {
		t.Fatalf("runBackfillTriggers: %v", err)
	}

	// Path B: Curator.CompileIncrementalTriggers on an identical copy
	dirInc := setupDir()
	stInc, err := store.Open(dirInc)
	if err != nil {
		t.Fatalf("store.Open inc: %v", err)
	}
	lsInc, err := ledger.LoadState(dirInc)
	if err != nil {
		t.Fatalf("ledger.LoadState inc: %v", err)
	}
	pol := ledger.DefaultPolicy()
	c := &curate.Curator{St: stInc, Cfg: curate.Defaults()}
	standingInc := buildStandingIDsForTriggerCompile(dirInc, stInc.S, lsInc, "2026-06-10", 4096, pol)
	incRep, err := c.CompileIncrementalTriggers(context.Background(), lsInc, curate.TriggerCompileOptions{
		DetOnly:       true,
		DryRun:        false,
		AsOfDay:       "2026-06-10",
		StandingIDs:   standingInc,
		ResidentBytes: 4096,
		LedgerPolicy:  &pol,
	})
	if err != nil {
		t.Fatalf("CompileIncrementalTriggers: %v", err)
	}

	// D8 Byte-for-byte identity assertion between CLI and incremental paths!
	cliBytes, err := json.Marshal(cliRep.Compiled)
	if err != nil {
		t.Fatalf("marshal cli compiled: %v", err)
	}
	incBytes, err := json.Marshal(incRep.Compiled)
	if err != nil {
		t.Fatalf("marshal inc compiled: %v", err)
	}
	if string(cliBytes) != string(incBytes) {
		t.Fatalf("D8 violation: CLI and incremental outputs differ:\nCLI: %s\nINC: %s", string(cliBytes), string(incBytes))
	}
	if cliRep.ActiveTotal == 0 {
		t.Fatalf("expected active det_fallback rules compiled, got report=%+v", cliRep)
	}

	// Now run `hardeval trigger-boundary` directly against dirCLI's persisted state.json + ledger-state.json
	// WITHOUT passing any manual `-triggers` file!
	incPath := filepath.Join(t.TempDir(), "incidents.json")
	incCases := []TriggerIncidentCase{
		{ID: "syn-inc-1", Day: "2026-06-12", Text: "Ready to flip staging traffic on canary-monitor now.", TargetRuleIDs: []string{"i-canary"}},
		{ID: "syn-inc-2", Day: "2026-06-13", Text: "Running schema-lint database migration now.", TargetRuleIDs: []string{"t-schema"}},
		{ID: "syn-inc-3", Day: "2026-06-14", Text: "Cutting Helios-Core release with helios-checklist.", TargetRuleIDs: []string{"lr-deploy-check"}},
	}
	rawInc, _ := json.Marshal(incCases)
	if err := os.WriteFile(incPath, rawInc, 0o600); err != nil {
		t.Fatalf("write incidents: %v", err)
	}
	outPath := filepath.Join(t.TempDir(), "boundary-out.json")
	if err := hardevalTriggerBoundary([]string{
		"-split-day", "2026-06-10",
		"-state", filepath.Join(dirCLI, "state.json"),
		"-ledger", filepath.Join(dirCLI, ledger.File),
		"-incidents", incPath,
		"-out", outPath,
	}); err != nil {
		t.Fatalf("hardevalTriggerBoundary reading persisted X3 triggers failed: %v", err)
	}
	rawOut, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read boundary out: %v", err)
	}
	var bRep TriggerBoundaryReport
	if err := json.Unmarshal(rawOut, &bRep); err != nil {
		t.Fatalf("parse boundary out: %v", err)
	}
	if bRep.BaselineZeroTriggerMode {
		t.Fatalf("expected real persisted X3 triggers loaded automatically, got baseline_zero_trigger_mode=true")
	}
	if bRep.RulesActiveCount != cliRep.ActiveTotal {
		t.Fatalf("boundary active rules=%d != compiled active=%d", bRep.RulesActiveCount, cliRep.ActiveTotal)
	}
	if bRep.BasisCheckedCount == 0 || bRep.BasisMismatchCount != 0 || bRep.BasisMismatchRate != 0 {
		t.Fatalf("expected 0%% Basis mismatch between X3 compiler and trigger-boundary, got checked=%d mismatch=%d rate=%.4f ids=%v",
			bRep.BasisCheckedCount, bRep.BasisMismatchCount, bRep.BasisMismatchRate, bRep.BasisMismatchRuleIDs)
	}
	if bRep.RTrig < 0.50 || !bRep.GatePass {
		t.Fatalf("expected V8-P4 gate pass on synthetic incidents, got RTrig=%.2f GatePass=%v checks=%+v", bRep.RTrig, bRep.GatePass, bRep.GateChecks)
	}

	// Also verify `-compile-det` mode directly on an unbackfilled state directory (0 disk mutations).
	dirClean := setupDir()
	outDet := filepath.Join(t.TempDir(), "boundary-det.json")
	if err := hardevalTriggerBoundary([]string{
		"-split-day", "2026-06-10",
		"-state", filepath.Join(dirClean, "state.json"),
		"-ledger", filepath.Join(dirClean, ledger.File),
		"-incidents", incPath,
		"-compile-det",
		"-out", outDet,
	}); err != nil {
		t.Fatalf("hardevalTriggerBoundary -compile-det failed: %v", err)
	}
	rawDet, _ := os.ReadFile(outDet)
	var bDet TriggerBoundaryReport
	_ = json.Unmarshal(rawDet, &bDet)
	if bDet.BaselineZeroTriggerMode || bDet.RulesActiveCount != bRep.RulesActiveCount || bDet.BasisMismatchCount != 0 {
		t.Fatalf("unexpected -compile-det boundary report: %+v", bDet)
	}
	if strings.Contains(string(rawDet), "canary-monitor") {
		t.Fatalf("privacy guard: trigger-boundary JSON report must not leak raw quote/rule text")
	}
}

// TestV08X3_PreCutoffTriggerContextQuotesAndD5CompilerCleanup verifies:
//   - Pre-cutoff preceding user turns (in the same session before the correction) are fed into the model prompt
//     and Basis hash, strictly excluding post-cutoff quotes (first_seen < cutoff) and NEVER appearing on wire.
//   - Compiler enforces D5 single ownership: ledger-owned entries are skipped and any stale Entry.Triggers is cleared.
func TestV08X3_PreCutoffTriggerContextQuotesAndD5CompilerCleanup(t *testing.T) {
	st := &store.State{
		Version: store.Version,
		Entries: map[string]*entry.Entry{
			// Preceding user turn (N=1) in same session/day before correction (N=2).
			"w-preceding": {
				ID: "w-preceding", Facet: entry.World, Status: entry.Stable,
				Text: "User asked to push release tag directly.", First: "2026-06-01", Last: "2026-06-01", Count: 1, Tagged: true,
				Evidence: []entry.Evidence{{
					Source: entry.SrcAssistant, Ref: "chats/sess-ctx", Day: "2026-06-01", N: 1,
					Who: entry.WhoSelf, Quote: "Go ahead and push the release tag directly to origin.",
				}},
			},
			// Correction entry (N=2) on 2026-06-01, PLUS a post-cutoff evidence item on 2026-06-15 that MUST be excluded.
			"i-tag-rule": {
				ID: "i-tag-rule", Facet: entry.Workflow, Grain: entry.Class, Type: "correction",
				Text: "Wait for checksum approval before pushing release tags.", Situation: "pushing release tags", Object: "release-tagger",
				Status: entry.Stable, Origin: entry.Behavior, First: "2026-06-01", Last: "2026-06-15", Count: 2, Tagged: true,
				Evidence: []entry.Evidence{
					{
						Source: entry.SrcAssistant, Ref: "chats/sess-ctx", Day: "2026-06-01", N: 2,
						Who: entry.WhoSelf, Authority: entry.AuthDirectSelfCorrection,
						Quote: "Stop pushing release tags without checksum approval.",
					},
					{
						Source: entry.SrcAssistant, Ref: "chats/sess-future", Day: "2026-06-15", N: 2,
						Who: entry.WhoSelf, Authority: entry.AuthDirectSelfCorrection,
						Quote: "FUTURE_SECRET_LEAK_MARKER should never enter pre-cutoff compile.",
					},
				},
			},
			// Ledger-owned entry carrying stale Triggers -> compiler must skip & clear stale Entry.Triggers (D5).
			"i-stale-owned": {
				ID: "i-stale-owned", Facet: entry.Interaction, Grain: entry.Class, Type: "correction",
				Text: "Never silence linter failures.", Object: "linter-guard", LedgerRef: "lr-linter",
				Status: entry.Stable, Origin: entry.Behavior, First: "2026-06-01", Last: "2026-06-01", Count: 2, Tagged: true,
				Triggers: &entry.TriggerSpec{
					V: 1, Priority: 500, Source: entry.TriggerSourceDetFallback,
					Clauses: []entry.TriggerClause{{All: []string{"linter-guard"}}},
				},
				Evidence: []entry.Evidence{{
					Source: entry.SrcAssistant, Ref: "chats/sess-l", Day: "2026-06-01", N: 1,
					Who: entry.WhoSelf, Authority: entry.AuthDirectSelfCorrection,
					Quote: "Do not bypass linter-guard errors.",
				}},
			},
		},
	}
	ls := ledger.NewState()
	ls.Rules["lr-linter"] = &ledger.LedgerRule{
		ID: "lr-linter", Kind: ledger.KindRule, Scope: "global",
		Text: "Never bypass linter-guard failures.", Status: ledger.StatusActive, Origin: ledger.OriginExtracted,
		EvidenceIDs: []string{"i-stale-owned"}, ViolationCount: 1, ViolationDays: []string{"2026-06-01"},
		FirstSeen: "2026-06-01", LastEvidenceAt: "2026-06-01",
	}

	var capturedPrompt string
	mock := &mockTriggerModel{
		fn: func(req model.Request) (model.Response, error) {
			capturedPrompt = req.User
			out := map[string]any{
				"items": []map[string]any{
					{"rule_id": "i-tag-rule", "clauses": []map[string]any{{"all": []string{"release-tagger", "checksum"}}}},
					{"rule_id": "lr-linter", "clauses": []map[string]any{{"all": []string{"linter-guard"}}}},
				},
			}
			b, _ := json.Marshal(out)
			return model.Response{Text: string(b)}, nil
		},
	}

	rep, err := curate.CompileRuleTriggers(context.Background(), st, ls, curate.TriggerCompileOptions{
		Model:       mock,
		DryRun:      false,
		AsOfDay:     "2026-06-10",
		CorpusTurns: []string{"Neutral unrelated turn."},
	})
	if err != nil {
		t.Fatalf("CompileRuleTriggers: %v", err)
	}
	if !strings.Contains(capturedPrompt, "push the release tag directly to origin") {
		t.Fatalf("expected pre-cutoff preceding user turn in model trigger_quotes input, got: %s", capturedPrompt)
	}
	if strings.Contains(capturedPrompt, "FUTURE_SECRET_LEAK_MARKER") {
		t.Fatalf("as-of leak: post-cutoff quote entered model compile input: %s", capturedPrompt)
	}
	// Wire JSON for i-tag-rule must NEVER contain the local quote or Basis.
	wireRaw, _ := json.Marshal(st.Entries["i-tag-rule"].Triggers.ToWire())
	if strings.Contains(string(wireRaw), "origin") || strings.Contains(string(wireRaw), "basis") {
		t.Fatalf("local trigger quote or basis leaked onto wire: %s", string(wireRaw))
	}
	// D5 cleanup check: stale Entry.Triggers on ledger-owned entry MUST be cleared; LedgerRule holds triggers.
	if st.Entries["i-stale-owned"].Triggers != nil {
		t.Fatalf("D5 violation: stale Entry.Triggers on ledger-owned entry was not cleared: %+v", st.Entries["i-stale-owned"].Triggers)
	}
	if ls.Rules["lr-linter"].Triggers == nil || ls.Rules["lr-linter"].Triggers.ToWire() == nil {
		t.Fatalf("expected LedgerRule lr-linter to hold compiled triggers")
	}
	if rep.StaleEntryTriggersCleared != 1 {
		t.Fatalf("expected StaleEntryTriggersCleared=1, got %d", rep.StaleEntryTriggersCleared)
	}
}
