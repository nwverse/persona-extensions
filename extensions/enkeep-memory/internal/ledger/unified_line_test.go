package ledger

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func synthLedgerUnifiedFixture() (*State, *store.State) {
	st := &store.State{Entries: map[string]*entry.Entry{}}
	st.Entries["k-global"] = &entry.Entry{
		ID:     "k-global",
		Facet:  entry.Workflow,
		Status: entry.Stable,
		Origin: entry.SelfReport,
		Choice: "烘焙完成后关闭烤箱总电源",
		Count:  1,
		Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{
			Source: entry.SrcAbout,
			Ref:    "about/kitchen-rules",
			Day:    "2026-11-10",
			N:      1,
		}},
	}
	st.Entries["k-unstated"] = &entry.Entry{
		ID:        "k-unstated",
		Facet:     entry.Workflow,
		Status:    entry.Stable,
		Origin:    entry.Behavior,
		Choice:    "烘焙完成后关闭烤箱总电源",
		Situation: "制作酸面团面包时",
		Count:     1,
		Scopes:    []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{
			Source:       entry.SrcAssistant,
			Ref:          "chats/bakery-log",
			Day:          "2026-11-12",
			N:            1,
			Space:        "kitchen",
			Workspace:    "bakery",
			SessionClass: entry.SessionCodingAgent,
		}},
	}
	st.Entries["k-soup"] = &entry.Entry{
		ID:        "k-soup",
		Facet:     entry.Workflow,
		Status:    entry.Stable,
		Origin:    entry.Behavior,
		Choice:    "炖汤转小火后半掩锅盖",
		Situation: "使用铸铁锅慢炖时",
		Exception: "熬高汤需要敞口收汁时除外",
		Count:     1,
		Scopes:    []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{
			Source:       entry.SrcAssistant,
			Ref:          "chats/soup-log",
			Day:          "2026-11-15",
			N:            1,
			Space:        "kitchen",
			Workspace:    "stove-north",
			SessionClass: entry.SessionCodingAgent,
		}},
	}

	s := &State{
		Rules: map[string]*LedgerRule{
			"lr-bake-1": {
				ID:             "lr-bake-1",
				Kind:           KindRule,
				Scope:          "global",
				Polarity:       PolarityCheck,
				Text:           "烘焙完成后关闭烤箱总电源",
				CompactText:    "烘焙完关总电源",
				Status:         StatusHard,
				Origin:         OriginUserAuthored,
				EvidenceCount:  2,
				EvidenceIDs:    []string{"k-global"},
				LastEvidenceAt: "2026-11-10",
				UserEdited:     true,
			},
			"lr-bake-2": {
				ID:             "lr-bake-2",
				Kind:           KindRule,
				Scope:          "global",
				Polarity:       PolarityCheck,
				Text:           "烘焙完成后关闭烤箱总电源",
				Exception:      "发酵保温模式除外",
				Status:         StatusActive,
				Origin:         OriginUserAuthored,
				EvidenceCount:  2,
				EvidenceIDs:    []string{"k-unstated"},
				LastEvidenceAt: "2026-11-12",
				UserEdited:     true,
			},
			"lr-soup-1": {
				ID:             "lr-soup-1",
				Kind:           KindRule,
				Scope:          "global",
				Polarity:       PolarityAct,
				Text:           "炖汤转小火后半掩锅盖",
				CompactText:    "炖汤半掩锅盖",
				Exception:      "熬高汤需要敞口收汁时除外",
				Poles:          []Pole{{When: "清汤", Choice: "留半指缝"}, {When: "浓汤", Choice: "盖严保温"}},
				Status:         StatusHard,
				Origin:         OriginUserAuthored,
				EvidenceCount:  2,
				EvidenceIDs:    []string{"k-soup"},
				LastEvidenceAt: "2026-11-15",
				UserEdited:     true,
			},
		},
	}
	return s, st
}

func TestLedgerUnifiedLineOffByteIdentical(t *testing.T) {
	s, st := synthLedgerUnifiedFixture()
	pol := DefaultPolicy()

	legacyRes := s.ExportResidentWithPolicy(st, "2026-12-01", pol)
	offRes := s.ExportResidentWithOptions(st, "2026-12-01", pol, ExportOptions{UnifiedLine: false})
	lb, _ := json.Marshal(legacyRes)
	ob, _ := json.Marshal(offRes)
	if string(lb) != string(ob) {
		t.Fatalf("off-mode ExportResidentWithOptions differs from legacy:\nlegacy=%s\noff=%s", lb, ob)
	}

	legacyAll := s.ExportAllWithPolicy(st, "2026-12-01", pol)
	offAll := s.ExportAllWithOptions(st, "2026-12-01", pol, ExportOptions{UnifiedLine: false})
	lab, _ := json.Marshal(legacyAll)
	oab, _ := json.Marshal(offAll)
	if string(lab) != string(oab) {
		t.Fatalf("off-mode ExportAllWithOptions differs from legacy:\nlegacy=%s\noff=%s", lab, oab)
	}
}

func TestLedgerUnifiedLineOnMergeAndAudit(t *testing.T) {
	s, st := synthLedgerUnifiedFixture()
	pol := DefaultPolicy()

	var audit exitline.AuditStats
	items := s.ExportResidentWithOptions(st, "2026-12-01", pol, ExportOptions{
		UnifiedLine: true,
		Audit:       &audit,
	})
	if len(items) != 2 {
		t.Fatalf("expected same-body bake rules merged into 2 total items, got %d: %+v", len(items), items)
	}
	if audit.MergedGroups != 1 || audit.Emitted != 2 {
		t.Fatalf("unexpected ledger unified audit stats: %+v", audit)
	}

	var bakeLine, soupLine string
	for _, it := range items {
		if strings.Contains(it.Text, "烘焙完成后关闭烤箱总电源") {
			bakeLine = it.Text
		}
		if strings.Contains(it.Text, "炖汤转小火后半掩锅盖") {
			soupLine = it.Text
		}
	}
	// Same-body merge: lr-bake-1 is unlimited, so merged line suppresses citation tail while keeping lr-bake-2's condition/exception.
	if strings.Contains(bakeLine, "〔出自") {
		t.Fatalf("merged line with unlimited member must not carry citation tail: %q", bakeLine)
	}
	if !strings.Contains(bakeLine, "发酵保温模式除外") || !strings.Contains(bakeLine, "制作酸面团面包时") {
		t.Fatalf("merged line must preserve differing condition and exception: %q", bakeLine)
	}
	// Soup rule: full text (not clipped CompactText), poles, exception, and unstated citation tail at the end.
	for _, want := range []string{"炖汤转小火后半掩锅盖", "清汤时→留半指缝；浓汤时→盖严保温", "熬高汤需要敞口收汁时除外", "〔出自"} {
		if !strings.Contains(soupLine, want) {
			t.Fatalf("unified ledger line missing %q: %q", want, soupLine)
		}
	}
	if !strings.HasSuffix(soupLine, "〕") {
		t.Fatalf("citation tail must appear last: %q", soupLine)
	}

	// Over-budget omits full line and increments OverBudgetDropped.
	var tightAudit exitline.AuditStats
	tight := s.ExportResidentWithOptions(st, "2026-12-01", pol, ExportOptions{
		UnifiedLine: true,
		LineOptions: exitline.Options{MaxBytes: 30},
		Audit:       &tightAudit,
	})
	if len(tight) != 0 || tightAudit.OverBudgetDropped == 0 {
		t.Fatalf("expected all over-budget ledger lines omitted, got len=%d audit=%+v", len(tight), tightAudit)
	}
}
