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

// TestV08X3b_AbsolutePerFacetCapAndScarceFacetWaterFilling verifies Root Cause 1 fix:
//   - Scarce behavioral facets (tools=4, workflow=3) MUST NOT collapse the overall population to ~35;
//     scarce facets are filled 100% first via equal-share water-filling, and remaining facets grow up to
//     the absolute per-facet hard cap floor(0.40 * maxPop) = 160 (and total <= maxPop = 400).
//   - Dedicated [界] guardrails remain reserved independently.
//   - Single-facet and post-budget scenarios also obey the absolute cap without collapsing active counts.
func TestV08X3b_AbsolutePerFacetCapAndScarceFacetWaterFilling(t *testing.T) {
	t.Run("scarce_facets_no_collapse_and_absolute_cap_160", func(t *testing.T) {
		st := &store.State{Version: store.Version, Entries: map[string]*entry.Entry{}}
		ls := ledger.NewState()

		addBatch := func(prefix string, facet entry.Facet, n int) {
			for i := 0; i < n; i++ {
				id := fmt.Sprintf("%s-skew-%03d", prefix, i)
				st.Entries[id] = makeSyntheticCorrectionEntry(
					id, facet, "2026-06-01",
					fmt.Sprintf("检查合成模块-%s-%03d 的灰度探针状态。", prefix, i),
					fmt.Sprintf("准备发布-%s-%03d", prefix, i),
					fmt.Sprintf("synth-svc-%s-%03d", prefix, i),
					fmt.Sprintf("发布 synth-svc-%s-%03d 前先核对探针。", prefix, i),
				)
			}
		}
		addBatch("int", entry.Interaction, 300)
		addBatch("jdg", entry.Judgement, 250)
		addBatch("tls", entry.Tools, 4)
		addBatch("wfl", entry.Workflow, 3)

		for i := 0; i < 5; i++ {
			gid := fmt.Sprintf("lg-skew-guard-%02d", i)
			ls.Rules[gid] = &ledger.LedgerRule{
				ID:              gid,
				Kind:            ledger.KindGuardrail,
				Scope:           "global",
				Text:            fmt.Sprintf("严禁在未确认前猜测合成边界-%02d。", i),
				Status:          ledger.StatusActive,
				Origin:          ledger.OriginExtracted,
				GuardrailExempt: true,
				ViolationCount:  1,
				ViolationDays:   []string{"2026-06-01"},
				FirstSeen:       "2026-06-01",
				LastEvidenceAt:  "2026-06-01",
			}
		}

		rep, err := curate.CompileRuleTriggers(context.Background(), st, ls, curate.TriggerCompileOptions{
			DetOnly:     true,
			DryRun:      true,
			AsOfDay:     "2026-06-10",
			CorpusTurns: []string{"Ordinary neutral turn about quarterly calendar scheduling."},
		})
		if err != nil {
			t.Fatalf("CompileRuleTriggers: %v", err)
		}
		if rep.PerFacetCap != 160 {
			t.Fatalf("expected PerFacetCap=160 for maxPop=400, got %d", rep.PerFacetCap)
		}
		if rep.AdmittedGuardrails != 5 {
			t.Fatalf("expected 5 dedicated guardrails preserved, got %d", rep.AdmittedGuardrails)
		}
		if rep.AdmittedByFacet["tools"] != 4 || rep.AdmittedByFacet["workflow"] != 3 {
			t.Fatalf("scarce facets must be filled 100%% first, got %+v", rep.AdmittedByFacet)
		}
		if rep.AdmittedByFacet["interaction"] != 160 || rep.AdmittedByFacet["judgement"] != 160 {
			t.Fatalf("abundant facets must fill up to absolute cap 160 without collapse, got %+v", rep.AdmittedByFacet)
		}
		if rep.AdmittedTotal != 332 {
			t.Fatalf("expected AdmittedTotal=332 (5+4+3+160+160), got %d", rep.AdmittedTotal)
		}
		// Post-budget Step 10 must NOT collapse active counts either.
		if rep.ActiveByFacet["interaction"] != 160 || rep.ActiveByFacet["judgement"] != 160 {
			t.Fatalf("post-budget active counts unexpectedly collapsed: %+v", rep.ActiveByFacet)
		}
	})

	t.Run("water_fill_reaches_400_when_facets_moderate", func(t *testing.T) {
		st := &store.State{Version: store.Version, Entries: map[string]*entry.Entry{}}
		addBatch := func(prefix string, facet entry.Facet, n int) {
			for i := 0; i < n; i++ {
				id := fmt.Sprintf("%s-wf-%03d", prefix, i)
				st.Entries[id] = makeSyntheticCorrectionEntry(
					id, facet, "2026-06-01",
					fmt.Sprintf("Verify widget-%s-%03d before rollout.", prefix, i),
					fmt.Sprintf("widget rollout %s-%03d", prefix, i),
					fmt.Sprintf("widget-%s-%03d", prefix, i),
					fmt.Sprintf("Check widget-%s-%03d first.", prefix, i),
				)
			}
		}
		addBatch("int", entry.Interaction, 200)
		addBatch("jdg", entry.Judgement, 200)
		addBatch("tls", entry.Tools, 80)
		addBatch("wfl", entry.Workflow, 60)

		rep, err := curate.CompileRuleTriggers(context.Background(), st, nil, curate.TriggerCompileOptions{
			DetOnly:     true,
			DryRun:      true,
			AsOfDay:     "2026-06-10",
			CorpusTurns: []string{"Unrelated weather update."},
		})
		if err != nil {
			t.Fatalf("CompileRuleTriggers: %v", err)
		}
		if rep.AdmittedTotal != 400 {
			t.Fatalf("expected AdmittedTotal=400, got %d (%+v)", rep.AdmittedTotal, rep.AdmittedByFacet)
		}
		if rep.AdmittedByFacet["workflow"] != 60 || rep.AdmittedByFacet["tools"] != 80 ||
			rep.AdmittedByFacet["interaction"] != 130 || rep.AdmittedByFacet["judgement"] != 130 {
			t.Fatalf("unexpected water-filling allocation: %+v", rep.AdmittedByFacet)
		}
	})

	t.Run("single_facet_still_capped_at_floor_40pct", func(t *testing.T) {
		st := &store.State{Version: store.Version, Entries: map[string]*entry.Entry{}}
		for i := 0; i < 220; i++ {
			id := fmt.Sprintf("only-int-%03d", i)
			st.Entries[id] = makeSyntheticCorrectionEntry(
				id, entry.Interaction, "2026-06-01",
				fmt.Sprintf("Check solo-gate-%03d.", i),
				fmt.Sprintf("solo stage %03d", i),
				fmt.Sprintf("solo-gate-%03d", i),
				fmt.Sprintf("Never bypass solo-gate-%03d.", i),
			)
		}
		rep, err := curate.CompileRuleTriggers(context.Background(), st, nil, curate.TriggerCompileOptions{
			DetOnly:     true,
			DryRun:      true,
			AsOfDay:     "2026-06-10",
			CorpusTurns: []string{"Unrelated chat."},
		})
		if err != nil {
			t.Fatalf("CompileRuleTriggers: %v", err)
		}
		if rep.AdmittedTotal != 160 || rep.AdmittedByFacet["interaction"] != 160 {
			t.Fatalf("single facet must cap at absolute floor(0.40*400)=160, got total=%d byFacet=%+v",
				rep.AdmittedTotal, rep.AdmittedByFacet)
		}
	})
}

// TestV08X3b_MultiClausePromptContractAndReplayTightener verifies Root Cause 2 fix:
//   - Prompt contract requests 2–4 complementary OR clauses (domain, colloquial EN/ZH, action+object),
//     uses any[<=4] and 280 B budget, cites replay/tightener precision enforcement, limits [] abstention,
//     and preserves all P0-2 hard guards.
//   - Default batch size is 25 (~16 calls for 400 rules) and max tokens >= 8000 for multi-clause output.
//   - Multi-clause EN/ZH model output with one overly broad clause is auto-tightened while preserving precise clauses.
func TestV08X3b_MultiClausePromptContractAndReplayTightener(t *testing.T) {
	if curate.TriggerCompilePromptVersion != "triggers/2" {
		t.Fatalf("expected TriggerCompilePromptVersion=triggers/2, got %q", curate.TriggerCompilePromptVersion)
	}
	if curate.DefaultTriggerBatchSize != 25 {
		t.Fatalf("expected DefaultTriggerBatchSize=25, got %d", curate.DefaultTriggerBatchSize)
	}
	if curate.DefaultTriggerMaxTokens < 8000 {
		t.Fatalf("expected DefaultTriggerMaxTokens >= 8000 for multi-clause batches, got %d", curate.DefaultTriggerMaxTokens)
	}
	prompt := curate.TriggerCompilePrompt()
	for _, want := range []string{
		"2–4", "any[<=4]", "280", "0.5%", "2.5",
		"explicit_exceptions", "whole-word", ">= 3", "2-character CJK",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("triggers.md missing required mechanism guidance %q", want)
		}
	}

	// Build 1,000-turn synthetic EN/ZH corpus: "broad-chatter" hits 3.0% (30/1000 > 0.5%),
	// while the 2 complementary clauses hit 0.2% each (combined 0.4% <= 0.5%).
	corpus := make([]string, 1000)
	for i := range corpus {
		switch {
		case i < 30:
			corpus[i] = "Routine broad-chatter discussion with no release step."
		case i < 32:
			corpus[i] = "准备执行灰度切流并检查回滚脚本。"
		case i < 34:
			corpus[i] = "Please inspect canary-cutover health before rollout."
		default:
			corpus[i] = fmt.Sprintf("Normal daily planning message number %d.", i)
		}
	}

	st := &store.State{
		Version: store.Version,
		Entries: map[string]*entry.Entry{
			"r-multi-zh-en": makeSyntheticCorrectionEntry(
				"r-multi-zh-en", entry.Workflow, "2026-06-01",
				"执行灰度切流前必须先验证回滚脚本并检查探针指标。",
				"灰度切流与版本上线",
				"canary-cutover",
				"先验证回滚脚本再切灰度流量。",
			),
		},
	}

	mock := &mockTriggerModel{
		fn: func(req model.Request) (model.Response, error) {
			out := map[string]any{
				"items": []map[string]any{
					{
						"rule_id": "r-multi-zh-en",
						"clauses": []map[string]any{
							{"all": []string{"canary-cutover"}, "any": []string{"rollout", "traffic"}},
							{"all": []string{"灰度切流"}, "any": []string{"回滚脚本", "先验证回滚"}},
							{"all": []string{"broad-chatter"}}, // 3.0% -> must be dropped by auto-tightener!
						},
					},
				},
			}
			b, _ := json.Marshal(out)
			return model.Response{Text: string(b), Model: "synthetic-mock"}, nil
		},
	}

	rep, err := curate.CompileRuleTriggers(context.Background(), st, nil, curate.TriggerCompileOptions{
		Model:       mock,
		DryRun:      false,
		AsOfDay:     "2026-06-10",
		CorpusTurns: corpus,
	})
	if err != nil {
		t.Fatalf("CompileRuleTriggers: %v", err)
	}
	sp := st.Entries["r-multi-zh-en"].Triggers
	if sp == nil || sp.Demoted || len(sp.Clauses) != 2 {
		t.Fatalf("expected auto-tightener to keep 2 complementary clauses and drop broad clause, got %+v", sp)
	}
	if rep.TightenedCount != 1 {
		t.Fatalf("expected TightenedCount=1, got %d", rep.TightenedCount)
	}
	if sp.EstRate > curate.DefaultTriggerMaxRuleRate {
		t.Fatalf("expected tightened EstRate <= 0.005, got %.5f", sp.EstRate)
	}
	if !entry.EvalTriggerSpec("请帮忙检查灰度切流和回滚脚本。", *sp) {
		t.Fatal("expected Chinese paraphrase clause to match")
	}
	if !entry.EvalTriggerSpec("Check canary-cutover traffic switch now.", *sp) {
		t.Fatal("expected English domain clause to match")
	}
}

// TestV08X3b_BoundedBasisStabilityAcrossLaterCutoffDays verifies Root Cause 3 fix:
//   - Once an Entry or LedgerRule has K=3 pre-cutoff anchor quotes, adding 4th..8th post-cutoff
//     recurrences, exception-like routine quotes, or post-cutoff backing entries with alphabetically
//     earlier IDs causes 0.0% Basis drift across later evaluation cutoff days.
//   - Genuine semantic changes (Text/Situation/Object/User.Text) still invalidate Basis.
//   - ComputeAsOfTriggerBasisBatch matches ComputeAsOfTriggerBasis 100% identically.
func TestV08X3b_BoundedBasisStabilityAcrossLaterCutoffDays(t *testing.T) {
	st := &store.State{
		Version: store.Version,
		Entries: map[string]*entry.Entry{
			"e-zh-stable": {
				ID: "e-zh-stable", Facet: entry.Workflow, Grain: entry.Class, Type: "correction",
				Text: "发布前必须验证表结构脚本与回滚预案。", Situation: "表结构迁移发布", Object: "schema-migrator",
				Status: entry.Stable, Origin: entry.Behavior, First: "2026-06-01", Last: "2026-07-02", Count: 6, Tagged: true,
				Evidence: []entry.Evidence{
					{Source: entry.SrcAssistant, Ref: "chats/s1", Day: "2026-06-01", N: 1, Who: entry.WhoSelf, Authority: entry.AuthDirectSelfCorrection, Quote: "迁移脚本上线前必须先跑校验。"},
					{Source: entry.SrcAssistant, Ref: "chats/s2", Day: "2026-06-03", N: 1, Who: entry.WhoSelf, Authority: entry.AuthDirectSelfCorrection, Quote: "Always check schema-migrator rollback plan first."},
					{Source: entry.SrcAssistant, Ref: "chats/s3", Day: "2026-06-05", N: 1, Who: entry.WhoSelf, Authority: entry.AuthDirectSelfCorrection, Quote: "数据库迁移不要跳过回滚预案演练。"},
					// Post-cutoff recurrences (4th..6th), including one containing "除非" — MUST NOT drift Basis!
					{Source: entry.SrcAssistant, Ref: "chats/s4", Day: "2026-06-14", N: 1, Who: entry.WhoSelf, Authority: entry.AuthDirectSelfCorrection, Quote: "今天又忘了校验迁移脚本，除非是临时表否则别跳过。"},
					{Source: entry.SrcAssistant, Ref: "chats/s5", Day: "2026-06-22", N: 1, Who: entry.WhoSelf, Authority: entry.AuthDirectSelfStatement, Quote: "aaa post-cutoff recurrence quote sorting alphabetically first."},
					{Source: entry.SrcAssistant, Ref: "chats/s6", Day: "2026-07-02", N: 1, Who: entry.WhoSelf, Authority: entry.AuthDirectSelfStatement, Quote: "Another post-cutoff recurrence after compilation."},
				},
			},
			// Pre-cutoff backing entry for ledger rule (alphabetically LARGER ID than post-cutoff backing entry!)
			"i-zzz-pre-backing": {
				ID: "i-zzz-pre-backing", Facet: entry.Interaction, Grain: entry.Action, Type: "correction",
				Text: "Always list exact failing commands in CI summaries.", Situation: "summarizing build failures", Object: "ci-summarizer",
				Status: entry.Stable, Origin: entry.Behavior, First: "2026-06-02", Last: "2026-06-06", Count: 3, Tagged: true,
				Evidence: []entry.Evidence{
					{Source: entry.SrcAssistant, Ref: "chats/l1", Day: "2026-06-02", N: 1, Who: entry.WhoSelf, Authority: entry.AuthDirectSelfCorrection, Quote: "Include the exact failing test command in the summary."},
					{Source: entry.SrcAssistant, Ref: "chats/l2", Day: "2026-06-04", N: 1, Who: entry.WhoSelf, Authority: entry.AuthDirectSelfCorrection, Quote: "汇报失败时请写明复现指令。"},
					{Source: entry.SrcAssistant, Ref: "chats/l3", Day: "2026-06-06", N: 1, Who: entry.WhoSelf, Authority: entry.AuthDirectSelfCorrection, Quote: "Do not omit exact stderr line numbers in ci-summarizer."},
				},
			},
			// Post-cutoff backing entry with alphabetically SMALLER ID ("i-000-post" < "i-zzz-pre") and different Situation/Object!
			"i-000-post-backing": {
				ID: "i-000-post-backing", Facet: entry.Interaction, Grain: entry.Action, Type: "correction",
				Text: "Post-cutoff recurrence entry.", Situation: "different post-cutoff situation", Object: "post-only-obj",
				Status: entry.Stable, Origin: entry.Behavior, First: "2026-06-18", Last: "2026-06-28", Count: 2, Tagged: true,
				Evidence: []entry.Evidence{
					{Source: entry.SrcAssistant, Ref: "chats/l4", Day: "2026-06-18", N: 1, Who: entry.WhoSelf, Authority: entry.AuthDirectSelfCorrection, Quote: "Post-cutoff ledger recurrence unless dry-run."},
				},
			},
		},
	}
	ls := ledger.NewState()
	ls.Rules["lr-ci-summary"] = &ledger.LedgerRule{
		ID:             "lr-ci-summary",
		Kind:           ledger.KindRule,
		Scope:          "global",
		Text:           "Always include exact failing command and stderr lines in CI failure reports.",
		Status:         ledger.StatusActive,
		Origin:         ledger.OriginExtracted,
		EvidenceIDs:    []string{"i-zzz-pre-backing", "i-000-post-backing"},
		ViolationCount: 2,
		ViolationDays:  []string{"2026-06-02", "2026-06-18"},
		ViolationEvents: []ledger.SightingEvent{
			{ID: "i-zzz-pre-backing", Day: "2026-06-02", Quote: "Include the exact failing test command in the summary."},
			{ID: "i-000-post-backing", Day: "2026-06-18", Quote: "Post-cutoff violation event quote."},
		},
		FirstSeen:      "2026-06-02",
		LastEvidenceAt: "2026-06-28",
	}

	baseEntry, ok1 := curate.ComputeAsOfTriggerBasis("e-zh-stable", st, ls, "2026-06-10")
	baseLedger, ok2 := curate.ComputeAsOfTriggerBasis("lr-ci-summary", st, ls, "2026-06-10")
	if !ok1 || !ok2 {
		t.Fatalf("failed to compute baseline Basis at 2026-06-10")
	}

	laterDays := []string{"2026-06-10", "2026-06-15", "2026-06-25", "2026-07-05"}
	for _, d := range laterDays {
		gotE, okE := curate.ComputeAsOfTriggerBasis("e-zh-stable", st, ls, d)
		gotL, okL := curate.ComputeAsOfTriggerBasis("lr-ci-summary", st, ls, d)
		if !okE || gotE != baseEntry {
			t.Fatalf("Entry Basis drifted at %s: got %s want %s", d, gotE, baseEntry)
		}
		if !okL || gotL != baseLedger {
			t.Fatalf("Ledger Basis drifted at %s (chronological baseID/K=3 guard failed): got %s want %s", d, gotL, baseLedger)
		}
		batch := curate.ComputeAsOfTriggerBasisBatch([]string{"e-zh-stable", "lr-ci-summary"}, st, ls, d)
		if batch["e-zh-stable"] != gotE || batch["lr-ci-summary"] != gotL {
			t.Fatalf("ComputeAsOfTriggerBasisBatch diverged from single ComputeAsOfTriggerBasis at %s", d)
		}
	}

	// Verify per-incident-day boundary evaluation sees 0.0% Basis mismatch across all 3 post-split days.
	rules := []TriggerRuleSpec{
		{RuleID: "e-zh-stable", FirstSeen: "2026-06-01", Facet: "workflow", Basis: baseEntry, Triggers: entry.TriggerSpec{V: 1, Priority: 700, Basis: baseEntry, Clauses: []entry.TriggerClause{{All: []string{"schema-migrator"}}}}},
		{RuleID: "lr-ci-summary", FirstSeen: "2026-06-02", Facet: "interaction", Basis: baseLedger, Triggers: entry.TriggerSpec{V: 1, Priority: 800, Basis: baseLedger, Clauses: []entry.TriggerClause{{All: []string{"ci-summarizer"}}}}},
	}
	rep, err := evaluateTriggerBoundary(TriggerBoundaryInput{
		SplitDay:                 "2026-06-10",
		Rules:                    rules,
		State:                    st,
		Ledger:                   ls,
		CheckBasisPerIncidentDay: true,
		Turns:                    []TriggerUserTurn{{ID: "t1", Day: "2026-06-15", Text: "Neutral schedule message."}},
		Incidents: []TriggerIncidentCase{
			{ID: "i1", Day: "2026-06-15", Text: "Running schema-migrator now.", TargetRuleIDs: []string{"e-zh-stable"}},
			{ID: "i2", Day: "2026-06-25", Text: "Check ci-summarizer output.", TargetRuleIDs: []string{"lr-ci-summary"}},
			{ID: "i3", Day: "2026-07-05", Text: "Another schema-migrator rollout.", TargetRuleIDs: []string{"e-zh-stable"}},
		},
	})
	if err != nil {
		t.Fatalf("evaluateTriggerBoundary: %v", err)
	}
	if rep.BasisCheckedCount != 6 || rep.BasisMismatchCount != 0 || rep.BasisMismatchRate != 0 {
		t.Fatalf("expected 0/6 Basis mismatch across later days, got %d/%d (rate=%.4f ids=%v)",
			rep.BasisMismatchCount, rep.BasisCheckedCount, rep.BasisMismatchRate, rep.BasisMismatchRuleIDs)
	}

	// Genuine semantic edit to Text MUST invalidate Basis.
	st.Entries["e-zh-stable"].Text = "修改后的语义正文：增加影子库预检。"
	afterEdit, _ := curate.ComputeAsOfTriggerBasis("e-zh-stable", st, ls, "2026-07-05")
	if afterEdit == baseEntry {
		t.Fatal("genuine semantic Text edit must change Basis")
	}

	// Rule born with ONLY 1 quote before T that later receives 2nd..4th recurrences on post-T days
	// MUST ALSO keep 0% Basis drift (anchored to earliest birth day d0, up to K=3).
	st.Entries["e-single-pre-anchor"] = &entry.Entry{
		ID: "e-single-pre-anchor", Facet: entry.Tools, Grain: entry.Class, Type: "correction",
		Text: "Run bundle-checksum before uploading build artifacts.", Situation: "artifact upload", Object: "bundle-checksum",
		Status: entry.Stable, Origin: entry.Behavior, First: "2026-06-05", Last: "2026-07-01", Count: 4, Tagged: true,
		Evidence: []entry.Evidence{
			{Source: entry.SrcAssistant, Ref: "chats/a1", Day: "2026-06-05", N: 1, Who: entry.WhoSelf, Authority: entry.AuthDirectSelfCorrection, Quote: "Run bundle-checksum before upload."},
			{Source: entry.SrcAssistant, Ref: "chats/a2", Day: "2026-06-18", N: 1, Who: entry.WhoSelf, Authority: entry.AuthDirectSelfStatement, Quote: "Second day recurrence after split."},
			{Source: entry.SrcAssistant, Ref: "chats/a3", Day: "2026-06-24", N: 1, Who: entry.WhoSelf, Authority: entry.AuthDirectSelfStatement, Quote: "Third day recurrence after split."},
			{Source: entry.SrcAssistant, Ref: "chats/a4", Day: "2026-07-01", N: 1, Who: entry.WhoSelf, Authority: entry.AuthDirectSelfStatement, Quote: "Fourth day recurrence after split."},
		},
	}
	bSinglePre, okS := curate.ComputeAsOfTriggerBasis("e-single-pre-anchor", st, ls, "2026-06-10")
	if !okS {
		t.Fatal("expected baseline Basis for e-single-pre-anchor")
	}
	for _, d := range []string{"2026-06-20", "2026-06-28", "2026-07-05"} {
		if got, ok := curate.ComputeAsOfTriggerBasis("e-single-pre-anchor", st, ls, d); !ok || got != bSinglePre {
			t.Fatalf("single-pre-anchor rule drifted at %s: got %s want %s", d, got, bSinglePre)
		}
	}
}

// TestV08X3b_ExplicitBehavioralRuleEligibilityAndPriority verifies Root Cause 4 part 1:
//   - Admits historical explicit behavioral rules (hard ledger rule with 0 violations, user-owned/confirmed,
//     guardrail-clock, consolidated behavioral rule classes with direct non-S6 WhoSelf quotes, and
//     non-S6 corroborated assistant notes) while strictly rejecting inferred, reported-only, third-party-only,
//     pure S6, untyped preferences, non-behavioral facets, candidates, and post-cutoff entries.
//   - Enforces priority ordering: explicit correction/violation > hard/user-confirmed > explicit behavioral rule.
func TestV08X3b_ExplicitBehavioralRuleEligibilityAndPriority(t *testing.T) {
	st := &store.State{
		Version: store.Version,
		Entries: map[string]*entry.Entry{
			// Tier 3: explicit correction (workflow)
			"w-tier3-corr": makeSyntheticCorrectionEntry(
				"w-tier3-corr", entry.Workflow, "2026-06-01",
				"Run integration-harness before merging release branches.",
				"merging release branch", "integration-harness", "Always run integration-harness first.",
			),
			// Tier 2: user-confirmed / seed-hard behavioral rule without correction tag (workflow)
			"w-tier2-hard": {
				ID: "w-tier2-hard", Facet: entry.Workflow, Grain: entry.Class, Type: "workflow_policy",
				MemoryClassV06: entry.ClassWorkflowPolicy, TrustLevel: entry.SeedTrustUserConfirmed,
				Seed: &entry.SeedInfo{Source: "seed", ID: "s1", Kind: "rule", Hard: true},
				Text: "发布变更必须附带回滚检查清单。", Situation: "生产发布变更", Object: "release-checklist",
				Status: entry.Stable, Origin: entry.Behavior, First: "2026-06-02", Last: "2026-06-02", Count: 2, Tagged: true,
				Evidence: []entry.Evidence{{
					Source: entry.SrcAgent, Ref: "chats/w2", Day: "2026-06-02", Who: entry.WhoSelf,
					Authority: entry.AuthUserConfirmedSeed, Quote: "每次生产发布变更都要附带回滚检查清单。",
				}},
			},
			// Tier 1: consolidated Class behavioral rule with direct non-S6 WhoSelf quote (tools)
			"t-tier1-class": {
				ID: "t-tier1-class", Facet: entry.Tools, Grain: entry.Class, Type: "env_procedure",
				MemoryClassV06: entry.ClassEnvProcedure,
				Text:           "打包流水统一放在远端编译节点执行。", Situation: "远端打包流水", Object: "remote-builder",
				Status: entry.Stable, Origin: entry.Behavior, First: "2026-06-02", Last: "2026-06-04", Count: 4, Tagged: true,
				Evidence: []entry.Evidence{{
					Source: entry.SrcAgent, Ref: "chats/t1", Day: "2026-06-02", Who: entry.WhoSelf,
					Authority: entry.AuthDirectSelfStatement, Quote: "所有打包流水放到 remote-builder 跑。",
				}},
			},
			// Tier 1: S6-origin operational rule corroborated by real non-S6 direct WhoSelf quotes (judgement)
			"j-tier1-corrob-s6": {
				ID: "j-tier1-corrob-s6", Facet: entry.Judgement, Grain: entry.Action, Type: "policy",
				MemoryClassV06: entry.ClassUniversalContract,
				Text:           "灰度指标未收敛前禁止全量放量。", Situation: "灰度指标评估", Object: "canary-metric",
				Status: entry.Stable, Origin: entry.OriginAssistantNote, First: "2026-06-02", Last: "2026-06-04", Count: 3, Tagged: true,
				Evidence: []entry.Evidence{
					{Source: entry.SrcMemory, Day: "2026-06-02", Authority: entry.AuthAIInferred, Quote: "S6 note"},
					{Source: entry.SrcAgent, Ref: "chats/j1", Day: "2026-06-04", Who: entry.WhoSelf, Authority: entry.AuthDirectSelfStatement, Quote: "canary-metric 没收敛之前不要全量放量。"},
				},
			},
			// REJECTED 1: Inferred entry without explicit correction
			"j-rej-inferred": {
				ID: "j-rej-inferred", Facet: entry.Judgement, Grain: entry.Class, MemoryClassV06: entry.ClassUniversalContract,
				Inferred: true, Text: "Inferred style preference.", Object: "style-guess",
				Status: entry.Stable, Origin: entry.Behavior, First: "2026-06-02", Last: "2026-06-02", Count: 3, Tagged: true,
				Evidence: []entry.Evidence{{Source: entry.SrcAgent, Day: "2026-06-02", Who: entry.WhoSelf, Authority: entry.AuthDirectSelfStatement, Quote: "Maybe try style-guess."}},
			},
			// REJECTED 2: Third-party-only (no WhoSelf evidence)
			"t-rej-third-party": {
				ID: "t-rej-third-party", Facet: entry.Tools, Grain: entry.Class, MemoryClassV06: entry.ClassEnvProcedure,
				Text: "Peer uses custom linter flags.", Object: "peer-linter",
				Status: entry.Stable, Origin: entry.Behavior, First: "2026-06-02", Last: "2026-06-02", Count: 2, Tagged: true,
				Evidence: []entry.Evidence{{Source: entry.SrcChat, Day: "2026-06-02", Who: "person:peer-01", Quote: "I use peer-linter flags."}},
			},
			// REJECTED 3: Pure S6 assistant note without non-S6 self quotes
			"w-rej-pure-s6": {
				ID: "w-rej-pure-s6", Facet: entry.Workflow, Grain: entry.Action, MemoryClassV06: entry.ClassWorkflowPolicy,
				Text: "Pure assistant note.", Object: "s6-only-obj",
				Status: entry.Stable, Origin: entry.OriginAssistantNote, First: "2026-06-02", Last: "2026-06-02", Count: 2, Tagged: true,
				Evidence: []entry.Evidence{{Source: entry.SrcMemory, Day: "2026-06-02", Authority: entry.AuthAIInferred, Quote: "S6 only."}},
			},
			// REJECTED 4: Untyped bare preference without rule MemoryClass or UserOwned/Hard
			"i-rej-bare-pref": {
				ID: "i-rej-bare-pref", Facet: entry.Interaction, Type: "preference",
				Text: "Likes monospace editor fonts.", Object: "editor-font",
				Status: entry.Stable, Origin: entry.Behavior, First: "2026-06-02", Last: "2026-06-02", Count: 2, Tagged: true,
				Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Day: "2026-06-02", Who: entry.WhoSelf, Authority: entry.AuthDirectSelfStatement, Quote: "I like editor-font."}},
			},
			// REJECTED 5: Non-behavioral world facet
			"wo-rej-world": {
				ID: "wo-rej-world", Facet: entry.World, Grain: entry.Class, MemoryClassV06: entry.ClassEntityDossier,
				Text: "Cluster-Beta runs in zone east.", Object: "cluster-beta",
				Status: entry.Stable, Origin: entry.Behavior, First: "2026-06-02", Last: "2026-06-02", Count: 3, Tagged: true,
				Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Day: "2026-06-02", Who: entry.WhoSelf, Authority: entry.AuthDirectSelfCorrection, Quote: "Cluster-Beta is in east."}},
			},
		},
	}
	ls := ledger.NewState()
	// Tier 2: Hard seed-confirmed ledger rule with 0 violations (must now be admitted!).
	ls.Rules["lr-tier2-hard-zero-viol"] = &ledger.LedgerRule{
		ID:             "lr-tier2-hard-zero-viol",
		Kind:           ledger.KindRule,
		Scope:          "global",
		Text:           "禁止在未验证快照完整性前删除临时校验文件。",
		Status:         ledger.StatusHard,
		Origin:         ledger.OriginSeedConfirmed,
		ConfirmedBy:    "seed",
		HardReason:     ledger.HardSeedHard,
		ViolationCount: 0,
		EvidenceCount:  3,
		FirstSeen:      "2026-06-01",
		LastEvidenceAt: "2026-06-04",
	}

	eligIDs, admIDs, _ := curate.TriggerCandidatePoolSummary(st, ls, curate.TriggerCompileOptions{
		AsOfDay: "2026-06-10",
	})
	for _, want := range []string{"w-tier3-corr", "w-tier2-hard", "t-tier1-class", "j-tier1-corrob-s6", "lr-tier2-hard-zero-viol"} {
		if !eligIDs[want] || !admIDs[want] {
			t.Fatalf("expected explicit behavioral rule %q to be eligible & admitted (elig=%v adm=%v)", want, eligIDs[want], admIDs[want])
		}
	}
	for _, rej := range []string{"j-rej-inferred", "t-rej-third-party", "w-rej-pure-s6", "i-rej-bare-pref", "wo-rej-world"} {
		if eligIDs[rej] || admIDs[rej] {
			t.Fatalf("expected ineligible entry %q to be rejected (elig=%v adm=%v)", rej, eligIDs[rej], admIDs[rej])
		}
	}

	// Verify strict tier priority order within the same facet (workflow):
	// Add a Tier 1 workflow rule with huge Count=50 and cap per-facet to 2 -> Tier 3 + Tier 2 MUST beat Tier 1!
	st.Entries["w-tier1-high-count"] = &entry.Entry{
		ID: "w-tier1-high-count", Facet: entry.Workflow, Grain: entry.Class, MemoryClassV06: entry.ClassWorkflowPolicy,
		Text: "Record changelog notes after nightly builds.", Situation: "nightly builds", Object: "nightly-changelog",
		Status: entry.Stable, Origin: entry.Behavior, First: "2026-06-02", Last: "2026-06-09", Count: 50, Tagged: true,
		Evidence: []entry.Evidence{{Source: entry.SrcAgent, Day: "2026-06-02", Who: entry.WhoSelf, Authority: entry.AuthDirectSelfStatement, Quote: "Update nightly-changelog after builds."}},
	}
	// MaxPopulation=5 with MaxFacetShare=0.40 -> perFacetCap = floor(0.40*5) = 2 per facet!
	_, cap2Adm, _ := curate.TriggerCandidatePoolSummary(st, ls, curate.TriggerCompileOptions{
		AsOfDay:       "2026-06-10",
		MaxPopulation: 5,
		MaxFacetShare: 0.40,
	})
	if !cap2Adm["w-tier3-corr"] || !cap2Adm["w-tier2-hard"] || cap2Adm["w-tier1-high-count"] {
		t.Fatalf("priority tier order violated in workflow (want tier3 & tier2 over tier1): adm=%+v", cap2Adm)
	}
}

// TestV08X3b_TriggerBoundaryDualDenominatorsAndFunnel verifies Root Cause 4 part 2:
//   - hardeval trigger-boundary explicitly outputs BOTH R_trig_eligible (Opus §2.4 primary denominator:
//     >= T incidents whose targets were born < T and belong to 2A behavioral/[界] facets) and R_trig_all
//     (end-to-end reference over all >= T incidents with targets), plus exact funnel counts.
func TestV08X3b_TriggerBoundaryDualDenominatorsAndFunnel(t *testing.T) {
	st := &store.State{
		Version: store.Version,
		Entries: map[string]*entry.Entry{
			"w-pre-hit": makeSyntheticCorrectionEntry(
				"w-pre-hit", entry.Workflow, "2026-06-01",
				"Verify release-gate before rollout.", "release rollout", "release-gate", "Always verify release-gate.",
			),
			"t-pre-miss": makeSyntheticCorrectionEntry(
				"t-pre-miss", entry.Tools, "2026-06-02",
				"Run artifact-verify before upload.", "uploading release artifact", "artifact-verify", "Run artifact-verify first.",
			),
			"w-post-born": makeSyntheticCorrectionEntry(
				"w-post-born", entry.Workflow, "2026-06-12", // >= splitDay 2026-06-10!
				"Post-split rule born after T.", "post split", "post-gate", "Post-split quote.",
			),
			"wo-pre-world": {
				ID: "wo-pre-world", Facet: entry.World, Status: entry.Stable, Origin: entry.Behavior,
				Text: "Server-Omega hosts nightly snapshots.", Object: "server-omega",
				First: "2026-06-01", Last: "2026-06-01", Count: 2, Tagged: true,
				Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Day: "2026-06-01", Who: entry.WhoSelf, Quote: "Server-Omega hosts snapshots."}},
			},
		},
	}
	ls := ledger.NewState()
	ls.Rules["lg-pre-guard-hit"] = &ledger.LedgerRule{
		ID: "lg-pre-guard-hit", Kind: ledger.KindGuardrail, Scope: "global", GuardrailExempt: true,
		Text: "切勿把分步排障流程误判为跳过检查。", Status: ledger.StatusActive, Origin: ledger.OriginExtracted,
		ViolationCount: 1, ViolationDays: []string{"2026-06-03"}, FirstSeen: "2026-06-03", LastEvidenceAt: "2026-06-03",
	}

	b1, _ := curate.ComputeAsOfTriggerBasis("w-pre-hit", st, ls, "2026-06-10")
	b2, _ := curate.ComputeAsOfTriggerBasis("t-pre-miss", st, ls, "2026-06-10")
	b3, _ := curate.ComputeAsOfTriggerBasis("lg-pre-guard-hit", st, ls, "2026-06-10")

	rules := []TriggerRuleSpec{
		{RuleID: "w-pre-hit", FirstSeen: "2026-06-01", Facet: "workflow", Basis: b1, Triggers: entry.TriggerSpec{V: 1, Priority: 800, Basis: b1, Clauses: []entry.TriggerClause{{All: []string{"release-gate"}}}}},
		{RuleID: "t-pre-miss", FirstSeen: "2026-06-02", Facet: "tools", Basis: b2, Triggers: entry.TriggerSpec{V: 1, Priority: 800, Basis: b2, Clauses: []entry.TriggerClause{{All: []string{"artifact-verify"}}}}},
		{RuleID: "lg-pre-guard-hit", FirstSeen: "2026-06-03", Facet: "persona", Basis: b3, Triggers: entry.TriggerSpec{V: 1, Priority: 900, Basis: b3, Clauses: []entry.TriggerClause{{All: []string{"分步排障"}}}}},
	}

	turns := make([]TriggerUserTurn, 400)
	for i := range turns {
		turns[i] = TriggerUserTurn{ID: fmt.Sprintf("bg-%03d", i), Day: "2026-06-14", Text: "Ordinary neutral turn about calendar sync."}
	}

	incidents := []TriggerIncidentCase{
		{ID: "inc-hit-beh", Day: "2026-06-11", Text: "Preparing rollout on release-gate now.", TargetRuleIDs: []string{"w-pre-hit"}},
		{ID: "inc-hit-guard", Day: "2026-06-12", Text: "先做分步排障，随后展开核验。", TargetRuleIDs: []string{"lg-pre-guard-hit"}},
		{ID: "inc-miss-beh", Day: "2026-06-13", Text: "Uploading package without mentioning tool name.", TargetRuleIDs: []string{"t-pre-miss"}},
		{ID: "inc-post-t", Day: "2026-06-14", Text: "Post-split incident targeting future rule.", TargetRuleIDs: []string{"w-post-born"}},
		{ID: "inc-world", Day: "2026-06-15", Text: "Checking server-omega status.", TargetRuleIDs: []string{"wo-pre-world"}},
	}

	rep, err := evaluateTriggerBoundary(TriggerBoundaryInput{
		SplitDay:  "2026-06-10",
		Rules:     rules,
		Turns:     turns,
		Incidents: incidents,
		State:     st,
		Ledger:    ls,
	})
	if err != nil {
		t.Fatalf("evaluateTriggerBoundary: %v", err)
	}
	if rep.IncidentsEvaluated != 5 ||
		rep.IncidentsTargetBornPreSplit != 4 ||
		rep.IncidentsTarget2AFacet != 3 ||
		rep.IncidentsTargetInCandidatePool != 3 ||
		rep.IncidentsWithTargetRule != 3 {
		t.Fatalf("unexpected funnel counts: eval=%d bornPre=%d facet2A=%d candPool=%d compiled=%d",
			rep.IncidentsEvaluated, rep.IncidentsTargetBornPreSplit, rep.IncidentsTarget2AFacet,
			rep.IncidentsTargetInCandidatePool, rep.IncidentsWithTargetRule)
	}
	if rep.TriggerRecallHits != 2 || rep.TriggerRecallEligibleHits != 2 {
		t.Fatalf("unexpected hit counts: allHits=%d eligHits=%d", rep.TriggerRecallHits, rep.TriggerRecallEligibleHits)
	}
	if !almostEqual(rep.RTrigEligible, 2.0/3.0, 1e-9) {
		t.Fatalf("RTrigEligible = %.6f, want %.6f (2/3)", rep.RTrigEligible, 2.0/3.0)
	}
	if !almostEqual(rep.RTrigAll, 2.0/5.0, 1e-9) {
		t.Fatalf("RTrigAll = %.6f, want %.6f (2/5)", rep.RTrigAll, 2.0/5.0)
	}
	if !rep.GateChecks["r_trig_eligible_ge_50pct"] || rep.GateChecks["r_trig_all_ge_50pct"] || !rep.GateChecks["r_trig_ge_50pct"] || !rep.GatePass {
		t.Fatalf("expected primary eligible gate (66.7%%) to pass while r_trig_all (40%%) is informational: pass=%v checks=%+v",
			rep.GatePass, rep.GateChecks)
	}
}
