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
			// Active rule listed BEFORE the Hard rule with identical body in the same BucketContract lane.
			ID:             "lr-g-active",
			Kind:           entry.LedgerKindRule,
			Scope:          "global",
			Polarity:       "check",
			Text:           "浇水前先核对湿度计读数",
			Status:         entry.LedgerStatusActive,
			Origin:         "user_authored",
			EvidenceCount:  3,
			CoveredIDs:     []string{"g-unstated"},
			LastEvidenceAt: "2026-11-22",
			UserEdited:     true,
		}, {
			ID:             "lr-g-hard",
			Kind:           entry.LedgerKindRule,
			Scope:          "global",
			Polarity:       "check",
			Text:           "浇水前先核对湿度计读数",
			Exception:      st.Entries["g-global"].Exception,
			Status:         entry.LedgerStatusHard,
			Origin:         "user_authored",
			EvidenceCount:  2,
			CoveredIDs:     []string{"g-global"},
			LastEvidenceAt: "2026-11-20",
			UserEdited:     true,
		}, {
			ID:             "lr-lib-1",
			Kind:           entry.LedgerKindRule,
			Scope:          "global",
			Polarity:       "check",
			Text:           "借阅登记簿按索书号升序整理",
			CompactText:    "",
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

// TestUnifiedLineOffByteIdentical verifies internal switch-default consistency
// (explicit UnifiedLine: false matches zero-value CompileOptions and Params).
// Byte-identical preservation of the off-mode path against the pre-change
// baseline is guaranteed by the unmodified existing replay and exit tests
// passing unchanged.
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
		t.Fatalf("off-mode CompileResidentWithOptions differs from default:\ndefault=%s\noff=%s", lb, ob)
	}
	ltb, _ := json.Marshal(legacyTraces)
	otb, _ := json.Marshal(offTraces)
	if string(ltb) != string(otb) {
		t.Fatalf("off-mode traces differ from default:\ndefault=%s\noff=%s", ltb, otb)
	}

	ClearPagePoolCache()
	pLegacy, _, err := PageWithContext(context.Background(), st, nil, extras, Params{Limit: 50, AsOfDay: "2026-12-01"})
	if err != nil {
		t.Fatalf("default Page: %v", err)
	}
	ClearPagePoolCache()
	pOff, _, err := PageWithContext(context.Background(), st, nil, extras, Params{Limit: 50, AsOfDay: "2026-12-01", UnifiedLine: false})
	if err != nil {
		t.Fatalf("off Page: %v", err)
	}
	plb, _ := json.Marshal(pLegacy)
	pob, _ := json.Marshal(pOff)
	if string(plb) != string(pob) {
		t.Fatalf("off-mode Page differs from default:\ndefault=%s\noff=%s", plb, pob)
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

	var foundGarden Candidate
	var foundLib string
	gardenCount := 0
	for _, c := range cands {
		if strings.Contains(c.Text, "浇水前先核对湿度计读数") {
			foundGarden = c
			gardenCount++
		}
		if strings.Contains(c.Text, "借阅登记簿按索书号升序整理") {
			foundLib = c.Text
		}
	}
	// Same-bucket active + hard rules merge into ONE line, Hard wins primary and keeps [硬],
	// unlimited member suppresses citation tail, differing conditions stay side-by-side, and
	// the >60-rune exception is never truncated.
	if gardenCount != 1 || foundGarden.Text == "" {
		t.Fatalf("expected 1 merged garden line in unified standing, got count=%d cands=%+v", gardenCount, cands)
	}
	if !foundGarden.Hard || !strings.HasPrefix(foundGarden.Text, HardTag) {
		t.Fatalf("expected Hard rule to win primary and keep [硬] prefix, got %+v", foundGarden)
	}
	if audit.MergedGroups < 1 {
		t.Fatalf("expected MergedGroups >= 1, got %+v", audit)
	}
	if !strings.Contains(foundGarden.Text, longExc) {
		t.Fatalf("long exception was truncated or dropped in unified mode: %q", foundGarden.Text)
	}
	if !strings.Contains(foundGarden.Text, "晴天午后巡检花房时") || !strings.Contains(foundGarden.Text, "温室北翼换盆后") {
		t.Fatalf("expected both differing conditions preserved side-by-side: %q", foundGarden.Text)
	}
	if strings.Contains(foundGarden.Text, "〔出自") {
		t.Fatalf("merged line with unlimited member must not carry citation tail: %q", foundGarden.Text)
	}
	// Unstated ledger rule backed by east-wing entry carries full text, exception, and citation tail at the end.
	if foundLib == "" {
		t.Fatalf("expected library ledger rule in unified standing, got %+v", cands)
	}
	if !strings.Contains(foundLib, "古籍特藏柜单独登记") || !strings.Contains(foundLib, "〔出自") || !strings.HasSuffix(foundLib, "〕") {
		t.Fatalf("expected full exception and trailing citation on unstated ledger rule: %q", foundLib)
	}
}

func TestUnifiedLineMergeRespectsBucketLaneAndStrongestIdentity(t *testing.T) {
	body := "烘烤前先校对烤炉温度探头"
	cands := []Candidate{
		// Same BucketContract lane: normal listed first, Hard listed second -> Hard must win primary.
		{ID: "c-normal", Bucket: BucketContract, Text: "[契]" + body, Hard: false},
		{ID: "c-hard", Bucket: BucketContract, Text: HardTag + body, Hard: true},
		// Different BucketGuardrail lane with identical body -> must NOT merge with BucketContract.
		{ID: "g-same", Bucket: BucketGuardrail, Text: GuardrailTag + body, GuardrailExempt: true},
	}
	items := map[string]exitline.Item{
		itemLaneKey("c-normal", BucketContract): {
			ID:       "c-normal",
			Lane:     BucketContract,
			Identity: candidateIdentity(cands[0]),
			Prefix:   "[契]",
			Body:     body,
		},
		itemLaneKey("c-hard", BucketContract): {
			ID:       "c-hard",
			Lane:     BucketContract,
			Identity: candidateIdentity(cands[1]),
			Prefix:   HardTag,
			Body:     body,
		},
		itemLaneKey("g-same", BucketGuardrail): {
			ID:       "g-same",
			Lane:     BucketGuardrail,
			Identity: candidateIdentity(cands[2]),
			Prefix:   GuardrailTag,
			Body:     body,
		},
	}

	merged := mergeUnifiedCandidates(cands, items, CompileOptions{UnifiedLine: true}, "2026-12-01", func(entry.ExitTraceItem) {})
	if len(merged) != 2 {
		t.Fatalf("expected 1 merged contract + 1 separate guardrail = 2 candidates, got %d: %+v", len(merged), merged)
	}
	var gotContract, gotGuard bool
	for _, c := range merged {
		switch c.Bucket {
		case BucketContract:
			gotContract = true
			if c.ID != "c-hard" || !c.Hard || !strings.HasPrefix(c.Text, HardTag) {
				t.Fatalf("expected Hard candidate to win same-bucket merge and retain [硬], got %+v", c)
			}
		case BucketGuardrail:
			gotGuard = true
			if c.ID != "g-same" || !c.GuardrailExempt || !strings.HasPrefix(c.Text, GuardrailTag) {
				t.Fatalf("different bucket guardrail must stay separate, got %+v", c)
			}
		}
	}
	if !gotContract || !gotGuard {
		t.Fatalf("expected both contract (%v) and guardrail (%v) candidates", gotContract, gotGuard)
	}
}

func TestUnifiedLineTraceDropReasons(t *testing.T) {
	ClearPagePoolCache()

	// 1. Over-budget drop must be recorded as ExitDispExcluded + ExitReasonLineOverBudget (never budget_full).
	stOver, extrasOver := synthUnifiedFixture()
	var overAudit exitline.AuditStats
	tightCands, tightTraces := CompileResidentWithOptions(stOver, extrasOver, ResidentBytes, CompileOptions{
		AsOfDay:            "2026-12-01",
		UnifiedLine:        true,
		UnifiedLineOptions: &exitline.Options{MaxBytes: 40},
		UnifiedLineAudit:   &overAudit,
	})
	if len(tightCands) != 0 || overAudit.OverBudgetDropped == 0 {
		t.Fatalf("expected all lines dropped over budget, got cands=%d audit=%+v", len(tightCands), overAudit)
	}
	foundOverTrace := false
	for _, tr := range tightTraces {
		if tr.ID == "lr-lib-1" {
			foundOverTrace = true
			if tr.Disposition != entry.ExitDispExcluded || tr.ExcludeReason != ExitReasonLineOverBudget {
				t.Fatalf("over-budget drop must use ExitDispExcluded + %q, got %+v", ExitReasonLineOverBudget, tr)
			}
			if tr.ExcludeReason == entry.ExitReasonBudgetFull {
				t.Fatalf("over-budget drop must never be labeled budget_full: %+v", tr)
			}
		}
	}
	if !foundOverTrace {
		t.Fatalf("expected trace record for over-budget lr-lib-1, got traces=%+v", tightTraces)
	}

	// 2. Reading-hidden drops (expired & place_mismatch) must carry the exact reading HideReason with ExitDispExcluded.
	stHide := &store.State{Entries: map[string]*entry.Entry{
		"e-expired": {
			ID:     "e-expired",
			Facet:  entry.Interaction,
			Status: entry.Stable,
			Origin: entry.SelfReport,
			Text:   "花展期间每日中午增开通风天窗",
			Choice: "花展期间每日中午增开通风天窗",
			Count:  2,
			First:  "2026-11-01",
			Last:   "2026-11-10",
			Vt:     &entry.ValidTime{F: "2026-11-01", T: "2026-11-15"},
			Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}},
			Evidence: []entry.Evidence{{
				Source: entry.SrcAbout,
				Ref:    "about/flower-show",
				Day:    "2026-11-01",
				N:      1,
			}},
		},
		"e-scoped": {
			ID:     "e-scoped",
			Facet:  entry.Interaction,
			Status: entry.Stable,
			Origin: entry.SelfReport,
			Text:   "南区果园采收前先核对果筐编号",
			Choice: "南区果园采收前先核对果筐编号",
			Count:  2,
			First:  "2026-11-05",
			Last:   "2026-11-12",
			Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "orchard-south"}},
			Evidence: []entry.Evidence{{
				Source:    entry.SrcAbout,
				Ref:       "about/orchard-south",
				Day:       "2026-11-05",
				Workspace: "orchard-south",
				N:         1,
			}},
		},
	}}
	extrasHide := []Extra{{
		LedgerItems: []entry.ResidentLedgerItem{
			{
				ID:             "lr-expired",
				Kind:           entry.LedgerKindRule,
				Scope:          "global",
				Polarity:       "check",
				Text:           "花展期间每日中午增开通风天窗",
				Status:         entry.LedgerStatusHard,
				Origin:         "user_authored",
				EvidenceCount:  2,
				CoveredIDs:     []string{"e-expired"},
				LastEvidenceAt: "2026-11-10",
				UserEdited:     true,
			},
			{
				ID:             "lr-scoped",
				Kind:           entry.LedgerKindRule,
				Scope:          "global",
				Polarity:       "check",
				Text:           "南区果园采收前先核对果筐编号",
				Status:         entry.LedgerStatusHard,
				Origin:         "user_authored",
				EvidenceCount:  2,
				CoveredIDs:     []string{"e-scoped"},
				LastEvidenceAt: "2026-11-12",
				UserEdited:     true,
			},
		},
	}}

	var hideAudit exitline.AuditStats
	hideCands, hideTraces := CompileResidentWithOptions(stHide, extrasHide, ResidentBytes, CompileOptions{
		AsOfDay:     "2026-12-01",
		UnifiedLine: true,
		UnifiedLineOptions: &exitline.Options{
			Now: "2026-12-01",
			Session: &settle.SessionFacts{
				Place: settle.Place{System: settle.SystemPersona, Space: "library", Project: "catalog-room"},
				Actor: settle.ActorWorker,
				Now:   "2026-12-01",
			},
		},
		UnifiedLineAudit: &hideAudit,
	})
	if len(hideCands) != 0 || hideAudit.Hidden < 2 {
		t.Fatalf("expected expired and place_mismatch rules hidden, got cands=%+v audit=%+v", hideCands, hideAudit)
	}
	byID := make(map[string]entry.ExitTraceItem, len(hideTraces))
	for _, tr := range hideTraces {
		byID[tr.ID] = tr
	}
	if tr, ok := byID["lr-expired"]; !ok || tr.Disposition != entry.ExitDispExcluded || tr.ExcludeReason != entry.ExitReasonApplicabilityExpired {
		t.Fatalf("expected lr-expired trace Excluded/%q, got ok=%v tr=%+v", entry.ExitReasonApplicabilityExpired, ok, tr)
	}
	if tr, ok := byID["lr-scoped"]; !ok || tr.Disposition != entry.ExitDispExcluded || tr.ExcludeReason != entry.ExitReasonPlaceMismatch {
		t.Fatalf("expected lr-scoped trace Excluded/%q, got ok=%v tr=%+v", entry.ExitReasonPlaceMismatch, ok, tr)
	}

	// 3. Verify every exitline/settle drop reason maps cleanly into entry.ExitReason*.
	reasonMap := map[string]string{
		exitline.DropOverBudget:           entry.ExitReasonLineOverBudget,
		exitline.DropEmptyBody:            entry.ExitReasonEmptyBody,
		string(settle.HideExpired):        entry.ExitReasonApplicabilityExpired,
		string(settle.HidePlaceMismatch):  entry.ExitReasonPlaceMismatch,
		string(settle.HidePlaceCorrected): entry.ExitReasonPlaceCorrected,
		string(settle.HideActorMismatch):  entry.ExitReasonActorMismatch,
		string(settle.HideActorCorrected): entry.ExitReasonActorCorrected,
		string(settle.HideUserRejected):   entry.ExitReasonNoGroupUserRejected,
		exitline.DropNoSend:               entry.ExitReasonApplicabilityNoSend,
		"unknown_future_reason":           entry.ExitReasonApplicabilityNoSend,
	}
	for in, want := range reasonMap {
		if got := mapUnifiedDropReason(in); got != want {
			t.Fatalf("mapUnifiedDropReason(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestUnifiedLineLedgerRawPolesWithSemicolonAndStrippedScope(t *testing.T) {
	ClearPagePoolCache()
	st := &store.State{Entries: map[string]*entry.Entry{}}
	poles := []entry.LedgerPole{
		{When: "清汤", Choice: "先撇浮油；再留半指缝"},
		{When: "浓汤", Choice: "转最小火；盖严保温"},
	}
	extras := []Extra{{
		LedgerItems: []entry.ResidentLedgerItem{
			{
				ID:             "lr-semi-standing",
				Kind:           entry.LedgerKindRule,
				Scope:          "global",
				Polarity:       "check",
				Text:           "炖汤转小火后按汤型处理锅盖",
				CompactText:    "炖汤按汤型控盖",
				Poles:          poles,
				Status:         entry.LedgerStatusHard,
				Origin:         "user_authored",
				EvidenceCount:  2,
				LastEvidenceAt: "2026-11-20",
				UserEdited:     true,
			},
			{
				ID:             "lr-semi-scoped",
				Kind:           entry.LedgerKindRule,
				Scope:          "project:orchard-east",
				Polarity:       "check",
				Text:           "果园育苗期按天气调整棚盖",
				CompactText:    "育苗期按天气控盖",
				Poles:          poles,
				Status:         entry.LedgerStatusHard,
				Origin:         "user_authored",
				EvidenceCount:  2,
				LastEvidenceAt: "2026-11-21",
				UserEdited:     true,
			},
		},
	}}

	// Global standing rule carries raw structured Poles with embedded semicolons intact.
	cands, _ := CompileResidentWithOptions(st, extras, MaxResidentBytes, CompileOptions{
		AsOfDay:     "2026-12-01",
		UnifiedLine: true,
	})
	if len(cands) != 1 || cands[0].ID != "lr-semi-standing" {
		t.Fatalf("expected 1 global standing candidate lr-semi-standing, got %d: %+v", len(cands), cands)
	}
	wantPoles := "清汤时→先撇浮油；再留半指缝；浓汤时→转最小火；盖严保温"
	if !strings.Contains(cands[0].Text, wantPoles) {
		t.Fatalf("memsrc standing line missing raw poles with semicolons %q: %q", wantPoles, cands[0].Text)
	}

	// Project-scoped rule stays in on-demand recall, preserves embedded semicolons, and strips internal project: prefix.
	page, _, err := PageWithContext(context.Background(), st, nil, extras, Params{
		Limit:         50,
		ResidentBytes: MaxResidentBytes,
		AsOfDay:       "2026-12-01",
		UnifiedLine:   true,
	})
	if err != nil {
		t.Fatalf("PageWithContext unified: %v", err)
	}
	var scopedText string
	for _, e := range page.Entries {
		if e.ID == "lr-semi-scoped" {
			scopedText = e.Text
			break
		}
	}
	if scopedText == "" {
		t.Fatalf("expected project-scoped recall entry lr-semi-scoped in page, got %+v", page.Entries)
	}
	if strings.Contains(scopedText, "project:") {
		t.Fatalf("internal project: scope prefix leaked into memsrc recall line: %q", scopedText)
	}
	for _, want := range []string{"orchard-east", wantPoles} {
		if !strings.Contains(scopedText, want) {
			t.Fatalf("memsrc recall line missing %q: %q", want, scopedText)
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

func TestClaimsDropReasonNoGroupClassificationAndStandingInvariants(t *testing.T) {
	mainSess := &settle.SessionFacts{
		Place:            settle.Place{System: settle.SystemPersona},
		MainConversation: true,
		Actor:            settle.ActorMain,
		Now:              "2026-12-15",
	}

	// 1. claimsDropReason distinguishes NoGroupUserRejected, NoGroupExpired,
	// and NoGroupUnstated in both session-agnostic and session-aware modes.
	rejRes := exitline.ResolvedReading{
		Reading: settle.ClaimsReading{ID: "lr-rej", NoGroupReason: settle.NoGroupUserRejected},
	}
	if got := claimsDropReason(rejRes, "2026-12-15", nil, true, nil, "lr-rej"); got != entry.ExitReasonNoGroupUserRejected {
		t.Fatalf("claimsDropReason(user_rejected, nil sess) = %q, want %q", got, entry.ExitReasonNoGroupUserRejected)
	}
	if got := claimsDropReason(rejRes, "2026-12-15", mainSess, true, nil, "lr-rej"); got != entry.ExitReasonNoGroupUserRejected {
		t.Fatalf("claimsDropReason(user_rejected, main sess) = %q, want %q", got, entry.ExitReasonNoGroupUserRejected)
	}

	expRes := exitline.ResolvedReading{
		Reading: settle.ClaimsReading{ID: "lr-exp", NoGroupReason: settle.NoGroupExpired},
	}
	if got := claimsDropReason(expRes, "2026-12-15", nil, true, nil, "lr-exp"); got != entry.ExitReasonApplicabilityExpired {
		t.Fatalf("claimsDropReason(expired, nil sess) = %q, want %q", got, entry.ExitReasonApplicabilityExpired)
	}
	if got := claimsDropReason(expRes, "2026-12-15", mainSess, true, nil, "lr-exp"); got != entry.ExitReasonApplicabilityExpired {
		t.Fatalf("claimsDropReason(expired, main sess) = %q, want %q", got, entry.ExitReasonApplicabilityExpired)
	}

	unstatedReading := settle.ReadClaimsMembers([]settle.ClaimsMember{{ID: "synth-live-empty"}}, settle.ClaimsContext{ID: "lr-unstated"})
	unstatedRes := exitline.ResolvedReading{Reading: unstatedReading}
	if got := claimsDropReason(unstatedRes, "2026-12-15", nil, true, nil, "lr-unstated"); got != "" {
		t.Fatalf("claimsDropReason(unstated, nil sess) = %q, want empty (allow)", got)
	}
	if got := claimsDropReason(unstatedRes, "2026-12-15", mainSess, true, nil, "lr-unstated"); got != "" {
		t.Fatalf("claimsDropReason(unstated, main sess) = %q, want empty (allow)", got)
	}

	// 2. Legacy standing invariant: claims_read=off stays unchanged, and shared
	// IDs between claims_read=off and claims_read=on have byte-identical Text.
	ClearPagePoolCache()
	evLive := []entry.Evidence{{
		Source: entry.SrcAssistant, Ref: "chats/synth-inv-live", Day: "2026-12-01",
		Who: entry.WhoSelf, Role: "user", SessionClass: entry.SessionDirectHuman,
		Authority: entry.AuthDirectSelfStatement,
	}}
	cLive := entry.NewClaims()
	obs, err := entry.NewClaimObs(
		entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeGlobal}}, Ss: entry.ClaimStated, D: true},
		"", "", "chats/synth-inv-live", "2026-12-01", false,
		[]entry.ClaimCoord{{S: entry.SrcAssistant, Cls: string(entry.SessionDirectHuman), Au: string(entry.AuthDirectSelfStatement), Ro: "user"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cLive.Observe(obs); err != nil {
		t.Fatal(err)
	}
	cLive.SetSeen(evLive)

	actLive := &entry.Entry{
		ID: "synth-inv-act", Facet: entry.Interaction, Kind: entry.KindRule, Grain: entry.Action,
		Status: entry.Stable, Origin: entry.Behavior, Text: "Confirm checklist before running backups.",
		Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}}, Evidence: evLive, Claims: cLive,
	}
	clsLive := &entry.Entry{
		ID: "synth-inv-cls", Facet: entry.Interaction, Kind: entry.KindRule, Grain: entry.Class,
		Status: entry.Stable, Origin: entry.Behavior, Text: "Backup checklist class.",
		Members: []string{actLive.ID},
	}
	absLive := &entry.Entry{
		ID: "synth-inv-abs", Facet: entry.Interaction, Kind: entry.KindRule, Grain: entry.Abstract,
		Status: entry.Stable, Origin: entry.Behavior, Text: "Backup discipline abstract.",
		Members: []string{clsLive.ID},
	}
	emptyClaims := entry.NewClaims()
	emptyClaims.SetSeen(nil)
	liveNoClaims := &entry.Entry{
		ID: "synth-inv-unstated", Facet: entry.Interaction, Kind: entry.KindRule, Grain: entry.Action,
		Status: entry.Stable, Origin: entry.Behavior, Text: "Label jars with harvest dates.",
		Claims: emptyClaims,
	}
	wrongMember := &entry.Entry{
		ID: "synth-inv-wrong", Facet: entry.Interaction, Kind: entry.KindRule, Grain: entry.Action,
		Status: entry.Stable, Origin: entry.Behavior, Text: "Rejected member.",
		Verdicts: []entry.Verdict{{Mark: "wrong", At: "2026-12-05T00:00:00Z", By: "user"}},
	}
	rejectedCls := &entry.Entry{
		ID: "synth-inv-rej-cls", Facet: entry.Interaction, Kind: entry.KindRule, Grain: entry.Class,
		Status: entry.Stable, Origin: entry.SelfReport, Text: "Rejected container.",
		Scopes:  []entry.Scope{{Kind: entry.ScopeGlobal}},
		Members: []string{wrongMember.ID},
	}

	st := &store.State{
		Entries: map[string]*entry.Entry{
			actLive.ID:      actLive,
			clsLive.ID:      clsLive,
			absLive.ID:      absLive,
			liveNoClaims.ID: liveNoClaims,
			wrongMember.ID:  wrongMember,
			rejectedCls.ID:  rejectedCls,
		},
	}
	extras := []Extra{{
		LedgerItems: []entry.ResidentLedgerItem{
			{
				ID: "lr-inv-3lvl", Kind: entry.LedgerKindRule, Scope: "global", Polarity: "check",
				Text: "Confirm checklist before running backups.", CompactText: "Confirm checklist before running backups.",
				Status: entry.LedgerStatusHard, Origin: "user_authored", EvidenceCount: 3,
				CoveredIDs: []string{absLive.ID}, LastEvidenceAt: "2026-12-01", UserEdited: true,
			},
			{
				ID: "lr-inv-unstated", Kind: entry.LedgerKindRule, Scope: "global", Polarity: "act",
				Text: "Label jars with harvest dates.", CompactText: "Label jars with harvest dates.",
				Status: entry.LedgerStatusHard, Origin: "user_authored", EvidenceCount: 2,
				CoveredIDs: []string{liveNoClaims.ID}, LastEvidenceAt: "2026-12-01", UserEdited: true,
			},
			{
				ID: "lr-inv-rej", Kind: entry.LedgerKindRule, Scope: "global", Polarity: "act",
				Text: "Rejected container rule.", CompactText: "Rejected container rule.",
				Status: entry.LedgerStatusHard, Origin: "user_authored", EvidenceCount: 2,
				CoveredIDs: []string{rejectedCls.ID}, LastEvidenceAt: "2026-12-01", UserEdited: true,
			},
		},
	}}

	lookup := func(id string) *entry.Entry { return st.Entries[id] }
	offCands, _ := CompileResidentWithOptions(st, extras, ResidentBytes, CompileOptions{
		AsOfDay:      "2026-12-15",
		ClaimsSource: &exitline.ClaimsSource{Mode: exitline.ClaimsReadOff, Lookup: lookup},
	})
	onCands, onTraces := CompileResidentWithOptions(st, extras, ResidentBytes, CompileOptions{
		AsOfDay:      "2026-12-15",
		ClaimsSource: &exitline.ClaimsSource{Mode: exitline.ClaimsReadOn, Lookup: lookup, CorrectionsLoaded: true},
	})

	offText := map[string]string{}
	for _, c := range offCands {
		offText[c.ID] = c.Text
	}
	onText := map[string]string{}
	for _, c := range onCands {
		onText[c.ID] = c.Text
	}
	if _, ok := onText["lr-inv-3lvl"]; !ok {
		t.Fatalf("claims_read=on must retain 3-level container rule lr-inv-3lvl: got %+v", onText)
	}
	if _, ok := onText["lr-inv-unstated"]; !ok {
		t.Fatalf("claims_read=on must retain NoGroupUnstated rule lr-inv-unstated: got %+v", onText)
	}
	if _, ok := onText["lr-inv-rej"]; ok {
		t.Fatalf("claims_read=on must exclude user-rejected container rule lr-inv-rej: got %+v", onText)
	}
	for id, textOn := range onText {
		if textOff, shared := offText[id]; shared && textOn != textOff {
			t.Fatalf("shared standing ID %s text diverged between off and on:\noff: %q\non:  %q", id, textOff, textOn)
		}
	}
	traceByID := map[string]entry.ExitTraceItem{}
	for _, tr := range onTraces {
		traceByID[tr.ID] = tr
	}
	if tr := traceByID["lr-inv-rej"]; tr.Disposition != entry.ExitDispExcluded || tr.ExcludeReason != entry.ExitReasonNoGroupUserRejected {
		t.Fatalf("lr-inv-rej trace = %+v, want Excluded/%q", tr, entry.ExitReasonNoGroupUserRejected)
	}
}
