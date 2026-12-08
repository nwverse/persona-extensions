package overview

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func synthOverviewUnifiedFixture() (*State, *store.State) {
	st := &store.State{Entries: map[string]*entry.Entry{}}
	st.Entries["ov-e-global"] = &entry.Entry{
		ID:     "ov-e-global",
		Facet:  entry.Workflow,
		Status: entry.Stable,
		Origin: entry.SelfReport,
		Choice: "修剪果枝前先用酒精擦拭剪刀",
		Count:  1,
		Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{
			Source: entry.SrcAbout,
			Ref:    "about/orchard-notes",
			Day:    "2026-11-05",
			N:      1,
		}},
	}
	st.Entries["ov-e-unstated"] = &entry.Entry{
		ID:        "ov-e-unstated",
		Facet:     entry.Workflow,
		Status:    entry.Stable,
		Origin:    entry.Behavior,
		Choice:    "修剪果枝前先用酒精擦拭剪刀",
		Situation: "修剪柑橘幼树时",
		Count:     1,
		Scopes:    []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{
			Source:       entry.SrcAssistant,
			Ref:          "chats/orchard-east",
			Day:          "2026-11-08",
			N:            1,
			Space:        "orchard",
			Workspace:    "citrus-row",
			SessionClass: entry.SessionCodingAgent,
		}},
	}
	st.Entries["ov-e-lib"] = &entry.Entry{
		ID:        "ov-e-lib",
		Facet:     entry.Judgement,
		Status:    entry.Stable,
		Origin:    entry.Behavior,
		Choice:    "新到图书先核对馆藏目录再贴标签",
		Exception: "赠阅期刊直接入阅览架",
		Count:     1,
		Scopes:    []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{
			Source:       entry.SrcAssistant,
			Ref:          "chats/lib-cat",
			Day:          "2026-11-10",
			N:            1,
			Space:        "library",
			Workspace:    "catalog-room",
			SessionClass: entry.SessionCodingAgent,
		}},
	}

	ov := &State{
		Patterns: map[string]*Pattern{
			"ov:p001": {
				ID:           "ov:p001",
				Facet:        string(entry.Workflow),
				Kind:         KindPrinciple,
				Lifecycle:    Core,
				Text:         "修剪果枝前先用酒精擦拭剪刀",
				EvidenceIDs:  []string{"ov-e-global"},
				ScenesCount:  2,
				SourcesCount: 2,
				LastEvidence: "2026-11-05",
			},
			"ov:p002": {
				ID:           "ov:p002",
				Facet:        string(entry.Workflow),
				Kind:         KindPrinciple,
				Lifecycle:    Core,
				Text:         "修剪果枝前先用酒精擦拭剪刀",
				Exception:    "干枯死枝除外",
				EvidenceIDs:  []string{"ov-e-unstated"},
				ScenesCount:  2,
				SourcesCount: 2,
				LastEvidence: "2026-11-08",
			},
			"ov:p003": {
				ID:           "ov:p003",
				Facet:        string(entry.Judgement),
				Kind:         KindPrinciple,
				Lifecycle:    Core,
				Text:         "新到图书先核对馆藏目录再贴标签",
				Exception:    "赠阅期刊直接入阅览架",
				Poles:        []Pole{{When: "孤本", Choice: "手写索引卡"}, {When: "复本", Choice: "自动套打条码"}},
				EvidenceIDs:  []string{"ov-e-lib"},
				ScenesCount:  2,
				SourcesCount: 2,
				LastEvidence: "2026-11-10",
			},
		},
	}
	return ov, st
}

func TestOverviewUnifiedLineOffByteIdentical(t *testing.T) {
	t.Setenv(ApplicabilityMergeEnv, "")
	SetExitApplicabilityMerge(ApplicabilityMergeOff)
	t.Cleanup(func() { SetExitApplicabilityMerge(ApplicabilityMergeOff) })

	ov, st := synthOverviewUnifiedFixture()
	if got := ExitStateFor(st, false); got != nil {
		t.Fatalf("ExitStateFor must return nil when both applicability_merge and unifiedLine are off")
	}

	legacy := Exits(ov)
	off := ExitsWithOptions(st, ov, ExitOptions{UnifiedLine: false})
	lb, _ := json.Marshal(legacy)
	ob, _ := json.Marshal(off)
	if string(lb) != string(ob) {
		t.Fatalf("off-mode ExitsWithOptions differs from legacy:\nlegacy=%s\noff=%s", lb, ob)
	}

	legacyRO := ExitsRecallOnly(nil, ov)
	offRO := ExitsWithOptions(st, ov, ExitOptions{UnifiedLine: false, RecallOnly: true})
	lrb, _ := json.Marshal(legacyRO)
	orb, _ := json.Marshal(offRO)
	if string(lrb) != string(orb) {
		t.Fatalf("off-mode RecallOnly differs from legacy:\nlegacy=%s\noff=%s", lrb, orb)
	}
}

func TestOverviewUnifiedLineOnMergeAndAudit(t *testing.T) {
	t.Setenv(ApplicabilityMergeEnv, "")
	SetExitApplicabilityMerge(ApplicabilityMergeOff)
	t.Cleanup(func() { SetExitApplicabilityMerge(ApplicabilityMergeOff) })

	ov, st := synthOverviewUnifiedFixture()
	if got := ExitStateFor(st, true); got != st {
		t.Fatalf("ExitStateFor must return st when unifiedLine is true")
	}

	var audit exitline.AuditStats
	extras := ExitsWithOptions(st, ov, ExitOptions{
		UnifiedLine: true,
		LineOptions: exitline.Options{Now: "2026-12-01"},
		Audit:       &audit,
	})
	if len(extras) != 2 {
		t.Fatalf("expected same-body orchard patterns merged into 2 total extras, got %d: %+v", len(extras), extras)
	}
	if audit.MergedGroups != 1 || audit.Emitted != 2 {
		t.Fatalf("unexpected overview unified audit stats: %+v", audit)
	}

	var orchardText, libText string
	for _, x := range extras {
		if strings.Contains(x.Entry.Text, "修剪果枝前先用酒精擦拭剪刀") {
			orchardText = x.Entry.Text
		}
		if strings.Contains(x.Entry.Text, "新到图书先核对馆藏目录再贴标签") {
			libText = x.Entry.Text
		}
	}
	if strings.Contains(orchardText, "〔出自") {
		t.Fatalf("merged pattern with unlimited member must not carry citation tail: %q", orchardText)
	}
	if !strings.Contains(orchardText, "干枯死枝除外") || !strings.Contains(orchardText, "修剪柑橘幼树时") {
		t.Fatalf("merged pattern must preserve differing condition and exception: %q", orchardText)
	}
	for _, want := range []string{"孤本时→手写索引卡；复本时→自动套打条码", "赠阅期刊直接入阅览架", "〔出自"} {
		if !strings.Contains(libText, want) {
			t.Fatalf("unified overview line missing %q: %q", want, libText)
		}
	}
	if !strings.HasSuffix(libText, "〕") {
		t.Fatalf("citation tail must appear last: %q", libText)
	}

	// Over-budget omits full pattern and increments OverBudgetDropped.
	var tightAudit exitline.AuditStats
	tight := ExitsWithOptions(st, ov, ExitOptions{
		UnifiedLine: true,
		LineOptions: exitline.Options{Now: "2026-12-01", MaxBytes: 30},
		Audit:       &tightAudit,
	})
	if len(tight) != 0 || tightAudit.OverBudgetDropped == 0 {
		t.Fatalf("expected over-budget overview lines omitted, got len=%d audit=%+v", len(tight), tightAudit)
	}
}

func TestExitStateForGuardrailInRestrictedSpaceUnderMergeOn(t *testing.T) {
	t.Setenv(ApplicabilityMergeEnv, "")
	SetExitApplicabilityMerge(ApplicabilityMergeOn)
	t.Cleanup(func() { SetExitApplicabilityMerge(ApplicabilityMergeOff) })

	st := &store.State{Entries: map[string]*entry.Entry{}}
	st.Entries["guard-restricted"] = &entry.Entry{
		ID:              "guard-restricted",
		Facet:           entry.Persona,
		Type:            entry.LedgerKindGuardrail,
		Status:          entry.Stable,
		Origin:          entry.SelfReport,
		Choice:          "不要把温室休眠期剪枝误当成枯死清理",
		GuardrailExempt: true,
		Count:           2,
		Evidence: []entry.Evidence{{
			Source: entry.SrcAbout,
			Ref:    "about/greenhouse-guard",
			Day:    "2026-11-12",
			Space:  "greenhouse-private",
			N:      1,
		}},
	}
	ov := &State{
		Patterns: map[string]*Pattern{
			"ov:guard1": {
				ID:           "ov:guard1",
				Facet:        string(entry.Persona),
				Kind:         KindProfileCore,
				RuleType:     "guardrail",
				Lifecycle:    Core,
				Text:         "不要把温室休眠期剪枝误当成枯死清理",
				OriginSpace:  "greenhouse-private",
				EvidenceIDs:  []string{"guard-restricted"},
				ScenesCount:  2,
				SourcesCount: 2,
				LastEvidence: "2026-11-12",
			},
		},
	}

	// With applicability_merge=on, ExitStateFor returns st so backing GuardrailExempt entry lets the guardrail export.
	if got := ExitStateFor(st, false); got != st {
		t.Fatalf("ExitStateFor must return st under applicability_merge=on")
	}
	extras := ExitsWithState(ExitStateFor(st, false), ov)
	if len(extras) != 1 || !strings.HasPrefix(extras[0].Entry.ID, "ov:guardrail:") || !extras[0].GuardrailExempt {
		t.Fatalf("expected guardrail-exempt pattern in restricted space to export as ov:guardrail under merge=on, got %+v", extras)
	}
}
