package memsrc

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func synthUnifiedFixture() (*store.State, []Extra) {
	st := &store.State{Entries: map[string]*entry.Entry{}}
	st.Entries["g-global"] = &entry.Entry{
		ID:        "g-global",
		Facet:     entry.Interaction,
		Status:    entry.Stable,
		Origin:    entry.SelfReport,
		Pinned:    true,
		Text:      "浇水前先核对湿度计读数",
		Choice:    "浇水前先核对湿度计读数",
		Situation: "晴天午后巡检花房时",
		Exception: "刚移栽超过七十个字说明仍然完整的幼苗育苗盘在移栽后的前三天必须按单独喷雾表执行并且不能省略这一条例外说明",
		Count:     2,
		First:     "2026-11-01",
		Last:      "2026-11-20",
		Scopes:    []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{
			Source: entry.SrcAbout,
			Ref:    "about/garden-log",
			Day:    "2026-11-01",
			N:      1,
		}, {
			Source: entry.SrcAbout,
			Ref:    "about/garden-log-2",
			Day:    "2026-11-20",
			N:      1,
		}},
	}
	st.Entries["g-unstated"] = &entry.Entry{
		ID:        "g-unstated",
		Facet:     entry.Workflow,
		Status:    entry.Stable,
		Origin:    entry.Behavior,
		Text:      "浇水前先核对湿度计读数",
		Choice:    "浇水前先核对湿度计读数",
		Situation: "温室北翼换盆后",
		Count:     3,
		First:     "2026-11-05",
		Last:      "2026-11-22",
		Scopes:    []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{
			Source:       entry.SrcAssistant,
			Ref:          "chats/garden-north",
			Day:          "2026-11-22",
			N:            1,
			Space:        "garden",
			Workspace:    "north-wing",
			SessionClass: entry.SessionCodingAgent,
		}},
	}
	st.Entries["lib-unstated"] = &entry.Entry{
		ID:        "lib-unstated",
		Facet:     entry.Interaction,
		Status:    entry.Stable,
		Origin:    entry.Behavior,
		Text:      "借阅登记簿按索书号升序整理",
		Choice:    "借阅登记簿按索书号升序整理",
		Situation: "每晚闭馆前整理柜台时",
		Exception: "古籍特藏柜单独登记",
		Count:     3,
		First:     "2026-11-02",
		Last:      "2026-11-25",
		Scopes:    []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{
			Source:       entry.SrcAssistant,
			Ref:          "chats/lib-desk",
			Day:          "2026-11-25",
			N:            1,
			Space:        "library",
			Workspace:    "east-wing",
			SessionClass: entry.SessionCodingAgent,
		}},
	}

	extras := []Extra{{
		LedgerItems: []entry.ResidentLedgerItem{{
			ID:             "lr-g-unstated",
			Kind:           entry.LedgerKindRule,
			Scope:          "global",
			Polarity:       "check",
			Text:           "浇水前先核对湿度计读数",
			Status:         entry.LedgerStatusHard,
			Origin:         "user_authored",
			EvidenceCount:  3,
			CoveredIDs:     []string{"g-unstated"},
			LastEvidenceAt: "2026-11-22",
			UserEdited:     true,
		}, {
			ID:             "lr-lib-1",
			Kind:           entry.LedgerKindRule,
			Scope:          "global",
			Polarity:       "check",
			Text:           "借阅登记簿按索书号升序整理",
			CompactText:    "借阅登记簿按索书号升序",
			Exception:      "古籍特藏柜单独登记",
			Status:         entry.LedgerStatusHard,
			Origin:         "user_authored",
			EvidenceCount:  3,
			CoveredIDs:     []string{"lib-unstated"},
			LastEvidenceAt: "2026-11-25",
			UserEdited:     true,
		}},
	}}
	return st, extras
}

func TestUnifiedLineOffByteIdentical(t *testing.T) {
	ClearPagePoolCache()
	st, extras := synthUnifiedFixture()

	legacyCands, legacyTraces := CompileResident(st, extras, ResidentBytes)
	offCands, offTraces := CompileResidentWithOptions(st, extras, ResidentBytes, CompileOptions{
		UnifiedLine: false,
	})
	lb, _ := json.Marshal(legacyCands)
	ob, _ := json.Marshal(offCands)
	if string(lb) != string(ob) {
		t.Fatalf("off-mode CompileResidentWithOptions differs from legacy:\nlegacy=%s\noff=%s", lb, ob)
	}
	ltb, _ := json.Marshal(legacyTraces)
	otb, _ := json.Marshal(offTraces)
	if string(ltb) != string(otb) {
		t.Fatalf("off-mode traces differ from legacy:\nlegacy=%s\noff=%s", ltb, otb)
	}

	// Page output with UnifiedLine=false must be byte-identical to default Params.
	ClearPagePoolCache()
	pLegacy, _, err := PageWithContext(context.Background(), st, nil, extras, Params{Limit: 50, AsOfDay: "2026-12-01"})
	if err != nil {
		t.Fatalf("legacy Page: %v", err)
	}
	ClearPagePoolCache()
	pOff, _, err := PageWithContext(context.Background(), st, nil, extras, Params{Limit: 50, AsOfDay: "2026-12-01", UnifiedLine: false})
	if err != nil {
		t.Fatalf("off Page: %v", err)
	}
	plb, _ := json.Marshal(pLegacy)
	pob, _ := json.Marshal(pOff)
	if string(plb) != string(pob) {
		t.Fatalf("off-mode Page differs from legacy:\nlegacy=%s\noff=%s", plb, pob)
	}
}

func TestUnifiedLineOnFormattingMergeAndAudit(t *testing.T) {
	ClearPagePoolCache()
	st, extras := synthUnifiedFixture()
	longExc := st.Entries["g-global"].Exception

	var audit exitline.AuditStats
	cands, _ := CompileResidentWithOptions(st, extras, MaxResidentBytes, CompileOptions{
		AsOfDay:          "2026-12-01",
		UnifiedLine:      true,
		UnifiedLineAudit: &audit,
	})
	if audit.Total == 0 || audit.Emitted == 0 {
		t.Fatalf("expected non-empty unified audit stats, got %+v", audit)
	}

	var foundGlobal, foundLib string
	gardenCount := 0
	for _, c := range cands {
		if strings.Contains(c.Text, "浇水前先核对湿度计读数") {
			foundGlobal = c.Text
			gardenCount++
		}
		if strings.Contains(c.Text, "借阅登记簿按索书号升序整理") {
			foundLib = c.Text
		}
	}
	// Same-body L0 global entry + ledger unstated rule must merge into ONE line, suppress citation tail,
	// keep differing conditions side-by-side, and NEVER truncate the >60-rune exception.
	if gardenCount != 1 || foundGlobal == "" {
		t.Fatalf("expected 1 merged garden line in unified standing, got count=%d cands=%+v", gardenCount, cands)
	}
	if audit.MergedGroups < 1 {
		t.Fatalf("expected MergedGroups >= 1, got %+v", audit)
	}
	if !strings.Contains(foundGlobal, longExc) {
		t.Fatalf("long exception was truncated or dropped in unified mode: %q", foundGlobal)
	}
	if !strings.Contains(foundGlobal, "晴天午后巡检花房时") || !strings.Contains(foundGlobal, "温室北翼换盆后") {
		t.Fatalf("expected both differing conditions preserved side-by-side: %q", foundGlobal)
	}
	if strings.Contains(foundGlobal, "〔出自") {
		t.Fatalf("merged line with unlimited member must not carry citation tail: %q", foundGlobal)
	}
	// Unstated ledger rule backed by east-wing entry carries full text, exception, and citation tail at the end.
	if foundLib == "" {
		t.Fatalf("expected library ledger rule in unified standing, got %+v", cands)
	}
	if !strings.Contains(foundLib, "古籍特藏柜单独登记") || !strings.Contains(foundLib, "〔出自") || !strings.HasSuffix(foundLib, "〕") {
		t.Fatalf("expected full exception and trailing citation on unstated ledger rule: %q", foundLib)
	}

	// Over-budget line omits the whole line and increments AuditStats.OverBudgetDropped.
	var tightAudit exitline.AuditStats
	tightCands, _ := CompileResidentWithOptions(st, extras, ResidentBytes, CompileOptions{
		AsOfDay:            "2026-12-01",
		UnifiedLine:        true,
		UnifiedLineOptions: &exitline.Options{MaxBytes: 40},
		UnifiedLineAudit:   &tightAudit,
	})
	if tightAudit.OverBudgetDropped == 0 || len(tightAudit.DroppedIDs) == 0 {
		t.Fatalf("expected over-budget lines omitted and counted, got audit=%+v cands=%+v", tightAudit, tightCands)
	}
	for _, c := range tightCands {
		if len(c.Text) > 40 {
			t.Fatalf("emitted line exceeded MaxBytes: %q", c.Text)
		}
	}
}

func TestUnifiedLinePageCacheIsolation(t *testing.T) {
	ClearPagePoolCache()
	st, extras := synthUnifiedFixture()

	legacyPage, _, err := PageWithContext(context.Background(), st, nil, extras, Params{Limit: 50, AsOfDay: "2026-12-01", UnifiedLine: false})
	if err != nil {
		t.Fatalf("legacy Page: %v", err)
	}
	unifiedPage, _, err := PageWithContext(context.Background(), st, nil, extras, Params{Limit: 50, AsOfDay: "2026-12-01", UnifiedLine: true})
	if err != nil {
		t.Fatalf("unified Page: %v", err)
	}
	sessPage, _, err := PageWithContext(context.Background(), st, nil, extras, Params{
		Limit:       50,
		AsOfDay:     "2026-12-01",
		UnifiedLine: true,
		UnifiedLineSession: &settle.SessionFacts{
			Place: settle.Place{System: settle.SystemPersona, Space: "library", Project: "east-wing"},
			Actor: settle.ActorWorker,
			Now:   "2026-12-01",
		},
	})
	if err != nil {
		t.Fatalf("session Page: %v", err)
	}
	// Legacy page must remain identical even after unified pages were cached.
	legacyAgain, _, err := PageWithContext(context.Background(), st, nil, extras, Params{Limit: 50, AsOfDay: "2026-12-01", UnifiedLine: false})
	if err != nil {
		t.Fatalf("legacy Page again: %v", err)
	}
	b1, _ := json.Marshal(legacyPage)
	b2, _ := json.Marshal(legacyAgain)
	if string(b1) != string(b2) {
		t.Fatalf("cache leaked unified mode into legacy page")
	}
	// In unified static page, east-wing library rule has citation tail; in east-wing session, evidenced_here suppresses tail.
	findStanding := func(res Result, id string) string {
		for _, e := range res.Entries {
			if e.ID == id {
				return e.Text
			}
		}
		return ""
	}
	staticLib := findStanding(unifiedPage, "lr-lib-1")
	sessLib := findStanding(sessPage, "lr-lib-1")
	if !strings.Contains(staticLib, "〔出自") {
		t.Fatalf("expected citation tail in static unified page: %q", staticLib)
	}
	if strings.Contains(sessLib, "〔出自") {
		t.Fatalf("expected citation tail suppressed at evidenced session: %q", sessLib)
	}
}
