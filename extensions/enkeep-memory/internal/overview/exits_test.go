package overview

import (
	"slices"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// TestExitsWithStateAuthorityCoverageAndGuardrailExempt verifies Block 4 overview/exits.go alignment:
//   - Uses entry.IsUntrustedAgentOnly: blocks Persona/ProfileCore backed solely by coding/dispatched S3 evidence,
//     while allowing SessionDirectHuman S3 direct self-statements.
//   - Pure interaction guardrails with GuardrailExempt route to memsrc.BucketGuardrail (ov:guardrail:*) and stay
//     exempt from non-user sensitive eviction, while genuine sensitive patterns stay ov:cat:*.
//   - CoveredIDs expands to include p.CoveredIDs + p.EvidenceIDs + live class members for L1 semantic coverage.
func TestExitsWithStateAuthorityCoverageAndGuardrailExempt(t *testing.T) {
	st := &store.State{Entries: map[string]*entry.Entry{
		"p-untrusted": {
			ID: "p-untrusted", Facet: entry.Persona, Origin: entry.Behavior, Status: entry.Stable,
			Text: "用户担任占位岗位甲的总负责人", Last: "2026-11-28", Tagged: true,
			Evidence: []entry.Evidence{{Source: entry.SrcAgent, SessionClass: entry.SessionDispatchedTask, Authority: entry.AuthAIInferred, Day: "2026-11-28", Who: entry.WhoSelf}},
		},
		"p-direct-human": {
			ID: "p-direct-human", Facet: entry.Persona, Origin: entry.Behavior, Status: entry.Stable,
			Text: "用户在深度反思中偏好先拆清核心矛盾再展开细节", Last: "2026-11-28", Tagged: true,
			Evidence: []entry.Evidence{{Source: entry.SrcAgent, SessionClass: entry.SessionDirectHuman, Authority: entry.AuthDirectSelfStatement, Day: "2026-11-28", Who: entry.WhoSelf}},
		},
		"g-exempt": {
			ID: "g-exempt", Facet: entry.Persona, Origin: entry.SelfReport, Status: entry.Stable,
			Text: "不要把理性直接的反馈误读为冷漠", GuardrailExempt: true, Last: "2026-11-28", Tagged: true,
		},
		"c-class": {
			ID: "c-class", Facet: entry.Interaction, Grain: entry.Class, Origin: entry.Behavior, Status: entry.Stable,
			Text: "交付前逐条核对验收标准并附证据", Members: []string{"c-act-1", "c-act-2"}, Last: "2026-11-28", Tagged: true,
		},
		"c-act-1": {
			ID: "c-act-1", Facet: entry.Interaction, Grain: entry.Action, Origin: entry.Behavior, Status: entry.Stable,
			Text: "还书前逐页核对并附照片", Last: "2026-11-27", Tagged: true,
		},
		"c-act-2": {
			ID: "c-act-2", Facet: entry.Interaction, Grain: entry.Action, Origin: entry.Behavior, Status: entry.Retired,
			Text: "已退役旧动作", Last: "2026-11-20", Tagged: true,
		},
	}}

	s := newState()
	s.Patterns["ov:bad01"] = &Pattern{
		ID: "ov:bad01", Facet: string(entry.Persona), Kind: KindProfileCore, Lifecycle: Core,
		Text: "用户担任占位岗位甲的总负责人", EvidenceIDs: []string{"p-untrusted"},
		ScenesCount: 2, SourcesCount: 3, LastEvidence: "2026-11-28",
	}
	s.Patterns["ov:good01"] = &Pattern{
		ID: "ov:good01", Facet: string(entry.Persona), Kind: KindProfileCore, Lifecycle: Core,
		Text: "用户在深度反思中偏好先拆清核心矛盾再展开细节", EvidenceIDs: []string{"p-direct-human"},
		ScenesCount: 2, SourcesCount: 3, LastEvidence: "2026-11-28",
	}
	s.Patterns["ov:guard01"] = &Pattern{
		ID: "ov:guard01", Facet: string(entry.Persona), Kind: KindProfileCore, Lifecycle: Core,
		RuleType: entry.LedgerKindGuardrail, Text: "不要把理性直接的反馈误读为冷漠",
		Categories: []string{entry.CatEmotion}, EvidenceIDs: []string{"g-exempt"},
		ScenesCount: 2, SourcesCount: 2, LastEvidence: "2026-11-28",
	}
	s.Patterns["ov:sens01"] = &Pattern{
		ID: "ov:sens01", Facet: string(entry.Persona), Kind: KindPrinciple, Lifecycle: Core,
		Text: "占位健康事项需要固定作息窗口", Categories: []string{entry.CatHealth},
		ScenesCount: 2, SourcesCount: 3, LastEvidence: "2026-11-28",
	}
	s.Patterns["ov:cont01"] = &Pattern{
		ID: "ov:cont01", Facet: string(entry.Interaction), Kind: KindContract, Lifecycle: Core,
		Hard: true, Polarity: PolarityCheck, ViolationCount: 4,
		Text: "交付前逐条核对验收标准并附证据", CoveredIDs: []string{"c-user-0"}, EvidenceIDs: []string{"c-class"},
		ScenesCount: 3, SourcesCount: 5, LastEvidence: "2026-11-28",
	}

	ex := ExitsWithState(st, s)
	byID := map[string]memsrc.Extra{}
	for _, x := range ex {
		byID[x.Entry.ID] = x
	}

	if _, ok := byID["ov:profile:bad01"]; ok {
		t.Error("untrusted dispatched-agent-only persona pattern must be excluded by ExitsWithState")
	}
	if gp, ok := byID["ov:profile:good01"]; !ok || gp.L1Kind != memsrc.BucketProfile {
		t.Errorf("SessionDirectHuman persona pattern must pass ExitsWithState: %+v", gp)
	}
	if gr, ok := byID["ov:guardrail:guard01"]; !ok || !gr.GuardrailExempt || gr.L1Kind != memsrc.BucketGuardrail || len(gr.Entry.Categories) != 0 {
		t.Errorf("pure guardrail pattern must route to BucketGuardrail with GuardrailExempt=true and no sensitive categories: %+v", gr)
	}
	if sp, ok := byID["ov:cat:health:sens01"]; !ok || sp.Kind != "" || sp.L1Kind != "" || !slices.Contains(sp.Entry.Categories, entry.CatHealth) {
		t.Errorf("genuine sensitive pattern must remain ov:cat:health:* non-standing: %+v", sp)
	}
	cont, ok := byID["ov:pattern:cont01"]
	if !ok {
		t.Fatalf("missing contract ov:pattern:cont01 in %v", ex)
	}
	if cont.ViolationCount != 4 {
		t.Errorf("ViolationCount = %d, want 4", cont.ViolationCount)
	}
	for _, wantCov := range []string{"c-user-0", "c-class", "c-act-1"} {
		if !slices.Contains(cont.CoveredIDs, wantCov) {
			t.Errorf("CoveredIDs = %v, missing %q", cont.CoveredIDs, wantCov)
		}
	}
	if slices.Contains(cont.CoveredIDs, "c-act-2") {
		t.Errorf("retired member c-act-2 should not be included in CoveredIDs: %v", cont.CoveredIDs)
	}
}
