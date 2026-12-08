package portrait

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func synthPortraitUnifiedFixture() (*Portrait, *store.State) {
	st := &store.State{Entries: map[string]*entry.Entry{}}
	st.Entries["pt-e-global"] = &entry.Entry{
		ID:     "pt-e-global",
		Facet:  entry.Workflow,
		Status: entry.Stable,
		Origin: entry.SelfReport,
		Choice: "图书编目先写分类号再写著者号",
		Count:  1,
		Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{
			Source: entry.SrcAbout,
			Ref:    "about/library-guide",
			Day:    "2026-11-01",
			N:      1,
		}},
	}
	st.Entries["pt-e-unstated"] = &entry.Entry{
		ID:        "pt-e-unstated",
		Facet:     entry.Workflow,
		Status:    entry.Stable,
		Origin:    entry.Behavior,
		Choice:    "图书编目先写分类号再写著者号",
		Situation: "整理外文期刊合订本时",
		Exception: "地图册单独按地区编号",
		Count:     1,
		Scopes:    []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{
			Source:       entry.SrcAssistant,
			Ref:          "chats/lib-stacks",
			Day:          "2026-11-04",
			N:            1,
			Space:        "library",
			Workspace:    "stacks-b2",
			SessionClass: entry.SessionCodingAgent,
		}},
	}
	st.Entries["pt-e-garden"] = &entry.Entry{
		ID:        "pt-e-garden",
		Facet:     entry.Workflow,
		Status:    entry.Stable,
		Origin:    entry.Behavior,
		Choice:    "苗圃灌溉优先选用雨水桶储水",
		Exception: "连续干旱超过十天改用井水",
		Count:     1,
		Scopes:    []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{
			Source:       entry.SrcAssistant,
			Ref:          "chats/garden-rain",
			Day:          "2026-11-06",
			N:            1,
			Space:        "garden",
			Workspace:    "rain-barrel",
			SessionClass: entry.SessionCodingAgent,
		}},
	}

	p := &Portrait{
		Version:     CurrentVersion,
		GeneratedAt: "2026-12-01T00:00:00Z",
		DataThrough: "2026-11-30",
		BioOverview: "花房与图书室日常维护记录摘要。",
		Sections: []DimensionSection{
			{
				Dimension: entry.PortraitDimValuesBeliefs,
				Group:     GroupGeneral,
				Claims: []PortraitClaim{
					{
						ID:          "pc-1",
						Dimension:   entry.PortraitDimValuesBeliefs,
						Text:        "图书编目先写分类号再写著者号",
						Status:      entry.PortraitStatusConfirmed,
						SourceKind:  SourceSelfStatement,
						Confidence:  ConfidenceHigh,
						EvidenceIDs: []string{"pt-e-global"},
						UpdatedAt:   "2026-11-01",
					},
					{
						ID:          "pc-2",
						Dimension:   entry.PortraitDimValuesBeliefs,
						Text:        "图书编目先写分类号再写著者号",
						Status:      entry.PortraitStatusConfirmed,
						SourceKind:  SourceMultiScene,
						Confidence:  ConfidenceHigh,
						EvidenceIDs: []string{"pt-e-unstated"},
						UpdatedAt:   "2026-11-04",
					},
					{
						ID:          "pc-3",
						Dimension:   entry.PortraitDimValuesBeliefs,
						Text:        "苗圃灌溉优先选用雨水桶储水",
						Status:      entry.PortraitStatusConfirmed,
						SourceKind:  SourceMultiScene,
						Confidence:  ConfidenceHigh,
						EvidenceIDs: []string{"pt-e-garden"},
						UpdatedAt:   "2026-11-06",
					},
				},
			},
		},
	}
	return p, st
}

func TestPortraitUnifiedLineOffByteIdentical(t *testing.T) {
	p, st := synthPortraitUnifiedFixture()
	legacy := p.ExportView()
	off := p.ExportViewWithOptions(st, ExportOptions{UnifiedLine: false})
	lb, _ := json.Marshal(legacy)
	ob, _ := json.Marshal(off)
	if string(lb) != string(ob) {
		t.Fatalf("off-mode ExportViewWithOptions differs from legacy:\nlegacy=%s\noff=%s", lb, ob)
	}
}

func TestPortraitUnifiedLineOnMergeAndAudit(t *testing.T) {
	p, st := synthPortraitUnifiedFixture()
	var audit exitline.AuditStats
	view := p.ExportViewWithOptions(st, ExportOptions{
		UnifiedLine: true,
		LineOptions: exitline.Options{Now: "2026-12-01"},
		Audit:       &audit,
	})
	if len(view.Claims) != 2 {
		t.Fatalf("expected same-body portrait claims merged into 2, got %d: %+v", len(view.Claims), view.Claims)
	}
	if audit.MergedGroups != 1 || audit.Emitted != 2 {
		t.Fatalf("unexpected portrait unified audit stats: %+v", audit)
	}

	var libText, gardenText string
	for _, cl := range view.Claims {
		if strings.Contains(cl.Text, "图书编目先写分类号再写著者号") {
			libText = cl.Text
		}
		if strings.Contains(cl.Text, "苗圃灌溉优先选用雨水桶储水") {
			gardenText = cl.Text
		}
	}
	// Merged claim has unlimited member -> no citation tail, preserves backing condition & exception.
	if strings.Contains(libText, "〔出自") {
		t.Fatalf("merged portrait claim with unlimited member must not carry tail: %q", libText)
	}
	if !strings.Contains(libText, "整理外文期刊合订本时") || !strings.Contains(libText, "地图册单独按地区编号") {
		t.Fatalf("merged portrait claim must preserve backing condition and exception: %q", libText)
	}
	// Unstated garden claim carries backing exception and citation tail at the end.
	if !strings.Contains(gardenText, "连续干旱超过十天改用井水") || !strings.Contains(gardenText, "〔出自") || !strings.HasSuffix(gardenText, "〕") {
		t.Fatalf("expected backing exception and trailing citation on unstated portrait claim: %q", gardenText)
	}

	// Over-budget omits full claim and increments OverBudgetDropped.
	var tightAudit exitline.AuditStats
	tight := p.ExportViewWithOptions(st, ExportOptions{
		UnifiedLine: true,
		LineOptions: exitline.Options{Now: "2026-12-01", MaxBytes: 30},
		Audit:       &tightAudit,
	})
	if len(tight.Claims) != 0 || tightAudit.OverBudgetDropped == 0 {
		t.Fatalf("expected over-budget portrait claims omitted, got len=%d audit=%+v", len(tight.Claims), tightAudit)
	}
}
