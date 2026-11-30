package curate

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/kbsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/schema"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/triage"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/verify"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/voice"
	"github.com/nwverse/persona/sdk/go/wire"
)

// Synthetic de-identified fixtures only.

// recordingMetaSource wraps a kbsrc.Source to serve custom recording meta.json (minutes_version / revision).
type recordingMetaSource struct {
	kbsrc.Source
	meta map[string]json.RawMessage
}

func (s *recordingMetaSource) Get(ctx context.Context, kind, id string) (wire.KBDetail, error) {
	if kind == "recordings" {
		if m, ok := s.meta[id]; ok {
			return wire.KBDetail{ID: id, Kind: "recordings", Meta: m}, nil
		}
	}
	return s.Source.Get(ctx, kind, id)
}

// Daily digestRequest omits ledger_digest when ledger is empty (byte-identical compatibility) and injects compact
// ledger digest when populated; daily ingest accounts observations via ledger_ref across multiple days into 1 rule
// and emits a rule_promote_hard proposal once RecentViol14d >= 2.
func TestDailyLedgerDigestInjectionAndMultiDayFeedback(t *testing.T) {
	c, _ := newCurator(t, nil, "review")
	k := d8known()
	u0, d0 := d8unit("chats/persona-s1", "assistant",
		"10:00 我: 汇报前一定要先核查原始日志，不要猜测",
		"10:01 助手: 收到，后续先核查再汇报",
	)
	reqEmpty, _ := c.digestRequest(c.builder(u0.Day, nil), u0, d0, []string{"Sam Rivera"}, k)
	if strings.Contains(reqEmpty.User, `"ledger_digest"`) {
		t.Fatalf("empty ledger should not add ledger_digest field: %s", reqEmpty.User)
	}

	// Day 1: initial rule observation ingested -> creates 1 ledger rule and persists ledger-state.json.
	u1, d1 := d8unit("chats/persona-s1", "assistant",
		"10:00 我: 做结论汇报前必须先核查原始状态，不能凭印象猜",
		"10:01 助手: 明白了",
	)
	u1.Day = "2026-11-10"
	day1JSON := `{
		"summary": [],
		"facts": [],
		"mentions": [],
		"assertions": [],
		"observations": [{
			"facet": "interaction",
			"type": "rule",
			"text": "做结论汇报前必须先核查原始状态再汇报",
			"situation": "汇报任务结论",
			"choice": "先核查原始状态再汇报",
			"domain": "work",
			"confidence": "high",
			"impact": {"moment": "report", "action": "汇报结论前先核查原始状态"},
			"evidence": [{"n": 1, "quote": "必须先核查原始状态"}]
		}]
	}`
	run1 := &store.Run{ID: "run-d1", Counts: map[string]int{}}
	c.ingest(c.builder(u1.Day, nil), u1, d1, []string{"Sam Rivera"}, k, day1JSON,
		&store.Done{Key: "k-d1", Prompt: schema.DailyPrompt, Day: u1.Day}, run1, nil)

	ls, err := ledger.LoadState(c.St.Dir)
	if err != nil {
		t.Fatalf("load ledger after day 1: %v", err)
	}
	if len(ls.Rules) != 1 {
		t.Fatalf("day 1 expected 1 ledger rule, got %d", len(ls.Rules))
	}
	var ruleID string
	for id := range ls.Rules {
		ruleID = id
	}
	e1 := entryWith(c, "做结论汇报前必须先核查原始状态再汇报")
	if e1 == nil || e1.LedgerRef != ruleID {
		t.Fatalf("expected e.LedgerRef=%q backfilled, got %+v", ruleID, e1)
	}

	// Now digestRequest MUST inject ledger_digest containing ruleID.
	reqPopulated, _ := c.digestRequest(c.builder("2026-11-12", nil), u0, d0, []string{"Sam Rivera"}, k)
	if !strings.Contains(reqPopulated.User, `"ledger_digest"`) || !strings.Contains(reqPopulated.User, ruleID) {
		t.Fatalf("populated ledger must inject ledger_digest with %s, got: %s", ruleID, reqPopulated.User)
	}

	// Day 2 & Day 3: two violations referencing ledger_ref fold into the SAME rule and emit rule_promote_hard.
	for _, tc := range []struct {
		day   string
		ref   string
		line  string
		quote string
		text  string
	}{
		{
			day:   "2026-11-12",
			ref:   "chats/persona-s2",
			line:  "11:00 我: 你又没核查原始日志就直接下结论了，必须先核实",
			quote: "没核查原始日志就直接下结论了",
			text:  "每次下结论前都要先核查原始日志不能跳过",
		},
		{
			day:   "2026-11-15",
			ref:   "chats/persona-s3",
			line:  "12:00 我: 说过很多次不要直接猜，先看原始状态再汇报",
			quote: "不要直接猜，先看原始状态再汇报",
			text:  "禁止凭猜测汇报，必须先确认原始状态",
		},
	} {
		u, d := d8unit(tc.ref, "assistant", tc.line)
		u.Day = tc.day
		payload := map[string]any{
			"summary":    []any{},
			"facts":      []any{},
			"mentions":   []any{},
			"assertions": []any{},
			"observations": []map[string]any{{
				"facet":      "interaction",
				"type":       "correction",
				"text":       tc.text,
				"situation":  "汇报结果",
				"choice":     "先看原始状态再汇报",
				"rejected":   "直接猜测",
				"domain":     "work",
				"confidence": "high",
				"impact":     map[string]any{"moment": "report", "action": "先核查原始日志再汇报"},
				"evidence":   []map[string]any{{"n": 1, "quote": tc.quote}},
				"ledger_ref": ruleID,
				"ledger_rel": "violation",
			}},
		}
		raw, _ := json.Marshal(payload)
		run := &store.Run{ID: "run-" + tc.day, Counts: map[string]int{}}
		c.ingest(c.builder(u.Day, nil), u, d, []string{"Sam Rivera"}, k, string(raw),
			&store.Done{Key: "k-" + tc.day, Prompt: schema.DailyPrompt, Day: u.Day}, run, nil)
	}

	ls, err = ledger.LoadState(c.St.Dir)
	if err != nil {
		t.Fatalf("reload ledger after day 3: %v", err)
	}
	if len(ls.Rules) != 1 {
		t.Fatalf("expected zero fragmentation (1 ledger rule), got %d", len(ls.Rules))
	}
	r := ls.Rules[ruleID]
	if r.EvidenceCount != 3 || r.ViolationCount != 2 || r.RecentViol14d != 2 || r.LastViolationAt != "2026-11-15" {
		t.Fatalf("unexpected ledger counters: %+v", r)
	}
	foundPromote := false
	for _, p := range c.St.S.Proposals {
		if p.Kind == ledger.PropRulePromoteHard {
			foundPromote = true
			break
		}
	}
	if !foundPromote {
		t.Fatalf("expected rule_promote_hard proposal after 2 violations in 14d, got proposals: %+v", c.St.S.Proposals)
	}
}

// Finance mail relaxation: structured CatFinance bill facts from finance-triaged mail (including automated bank
// alert senders) pass itemGate instead of NOT_ABOUT_OWNER / PRIVATE_FINANCE, carry CatFinance, and stay out of
// resident exits while K22.finance is off; non-finance or marketing mail remains blocked.
func TestDailyFinanceMailRelaxationAndNonFinanceBlock(t *testing.T) {
	c, _ := newCurator(t, nil, "shadow")
	k := d8known()
	owner := []string{"Sam Rivera"}

	// 1. Finance-triaged billing mail from automated noreply sender (no owner name in body).
	uBill := &Unit{
		Ref:    "chats/mail-bank-1",
		Entity: "chats",
		Day:    "2026-11-18",
		Meta:   kbsrc.Meta{ID: "mail-bank-1", Kind: "mail", Name: "Card Statement Alert"},
		Lines: []norm.Line{
			voice.Relabel(norm.Parse(1, "08:00 noreply@bank.example: Your monthly credit card statement is ready. Payment due 2026-12-05.")),
		},
	}
	c.St.S.Triage[uBill.Ref] = &store.TriageTag{
		Chat:     uBill.Ref,
		Admit:    "include",
		Category: "transactional",
		Reason:   "银行信用卡账单通知",
		At:       "2026-11-18",
	}
	dBill := triage.Decision{Chat: uBill.Ref, Action: triage.Include, Tier: triage.TierOwn, Shown: map[int]bool{1: true}, Reason: "模型：银行账单（transactional）"}
	billItem := schema.Item{
		Claim:        "用户的银行信用卡本期账单到期日为 2026-12-05",
		About:        "银行信用卡账单",
		Kind:         "status",
		Moment:       "kb_lookup",
		Impact:       "查询财务账单时提醒 2026-12-05 还款截止日",
		ImpactObject: "银行信用卡账单",
		Domain:       entry.Life,
		Confidence:   "high",
		Evidence:     []schema.Evidence{{N: 1, Quote: "monthly credit card statement is ready. Payment due 2026-12-05"}},
	}
	d8ingest(t, c, uBill, dBill, schema.DailyOutput{Facts: []schema.Item{billItem}}, nil)

	if code := rejected(c, billItem.Claim); code != "" {
		t.Fatalf("finance-triaged bill fact should not be rejected, got %q", code)
	}
	eBill := entryWith(c, billItem.Claim)
	if eBill == nil {
		t.Fatalf("expected world entry for finance-triaged bill fact")
	}
	if !slices.Contains(eBill.Cats(), entry.CatFinance) {
		t.Fatalf("bill entry must be tagged CatFinance, got %v", eBill.Cats())
	}
	if eBill.Resident(c.St.S.Switches) {
		t.Fatalf("CatFinance entry must NOT enter general resident when K22.finance is off")
	}
	if len(eBill.Evidence) == 0 {
		t.Fatalf("bill entry must retain mail sender evidence")
	}

	// 2. Non-finance marketing mail from another sender without owner mention MUST still be rejected.
	uMkt := &Unit{
		Ref:    "chats/mail-promo-1",
		Entity: "chats",
		Day:    "2026-11-18",
		Meta:   kbsrc.Meta{ID: "mail-promo-1", Kind: "mail", Name: "Promo Newsletter"},
		Lines: []norm.Line{
			voice.Relabel(norm.Parse(1, "09:00 deals@shop.example: 会员周优惠券满 300 减 50，本周五截止")),
		},
	}
	c.St.S.Triage[uMkt.Ref] = &store.TriageTag{
		Chat:     uMkt.Ref,
		Admit:    "include",
		Category: "marketing",
		Reason:   "促销推广",
		At:       "2026-11-18",
	}
	dMkt := triage.Decision{Chat: uMkt.Ref, Action: triage.Include, Tier: triage.TierOwn, Shown: map[int]bool{1: true}}
	mktItem := schema.Item{
		Claim:        "商店会员周满 300 减 50 活动周五截止",
		About:        "商店促销",
		Kind:         "status",
		Moment:       "kb_lookup",
		Impact:       "查促销时参考活动时间",
		ImpactObject: "商店促销",
		Domain:       entry.Life,
		Confidence:   "high",
		Evidence:     []schema.Evidence{{N: 1, Quote: "会员周优惠券满 300 减 50"}},
	}
	d8ingest(t, c, uMkt, dMkt, schema.DailyOutput{Facts: []schema.Item{mktItem}}, nil)
	if code := rejected(c, mktItem.Claim); code != verify.NotAboutOwner {
		t.Fatalf("non-finance marketing mail must stay rejected with NOT_ABOUT_OWNER, got %q", code)
	}

	// 3. Even in a finance-triaged mail, an agent-draft / assistant line is NEVER admitted.
	uDraft := &Unit{
		Ref:    "chats/mail-bank-draft",
		Entity: "chats",
		Day:    "2026-11-18",
		Meta:   kbsrc.Meta{ID: "mail-bank-draft", Kind: "mail", Name: "Draft Reply"},
		Lines: []norm.Line{
			voice.Relabel(norm.Parse(1, "10:00 助手: 信用卡账单到期日是 12 月 5 日")),
		},
	}
	c.St.S.Triage[uDraft.Ref] = &store.TriageTag{Chat: uDraft.Ref, Admit: "include", Category: "transactional", At: "2026-11-18"}
	dDraft := triage.Decision{Chat: uDraft.Ref, Action: triage.Include, Tier: triage.TierOwn, Shown: map[int]bool{1: true}}
	draftItem := schema.Item{
		Claim:        "信用卡账单 12 月 5 日到期",
		About:        "信用卡账单",
		Kind:         "status",
		Moment:       "kb_lookup",
		Impact:       "查账单时提醒还款日期",
		ImpactObject: "信用卡账单",
		Domain:       entry.Life,
		Confidence:   "high",
		Evidence:     []schema.Evidence{{N: 1, Quote: "信用卡账单到期日是 12 月 5 日"}},
	}
	d8ingest(t, c, uDraft, dDraft, schema.DailyOutput{Facts: []schema.Item{draftItem}}, nil)
	if code := rejected(c, draftItem.Claim); code != verify.AssistantSource {
		t.Fatalf("assistant line in finance mail must be rejected with ASSISTANT_SOURCE, got %q (owner=%v k=%v)", code, owner, k != nil)
	}
}

// Recording version upgrade old-entry retirement (source coverage audit §4 B):
// When recordings/<id> is re-digested at a newer MinutesVersion/SourceRev, prior Candidate world/people entries
// solely backed by older versions and no longer covered by the new version are retired with EvInvalid, while
// covered, multi-source, Stable, or Pinned entries are preserved.
func TestDailyRecordingUpgradeRetiresSupersededOldCandidates(t *testing.T) {
	c, fx := newCurator(t, nil, "shadow")
	recID := "rec-sync-01"
	recRef := "recordings/" + recID
	c.Src = &recordingMetaSource{
		Source: fx,
		meta: map[string]json.RawMessage{
			recID: json.RawMessage(`{"id":"rec-sync-01","revision":2,"minutes_version":2,"writer":{"sum":"sha256:v2"}}`),
		},
	}
	c.St.S.Cursors["S11/"+recID] = "1|1|sha256:v1"
	c.St.S.DirtyRecordings[recID] = "2026-11-20T08:00:00Z|minutes_updated"

	seedOld := func(e *entry.Entry) string {
		e.ID = EntryID(e.Facet, e.Grain, e.Text, e.Person)
		e.First, e.Last, e.Updated = "2026-11-10", "2026-11-10", "2026-11-10T00:00:00Z"
		c.St.S.Entries[e.ID] = e
		return e.ID
	}

	// 1. Old world Candidate solely backed by v1, NOT covered by v2 -> MUST retire.
	idOldWorld := seedOld(&entry.Entry{
		Facet: entry.World, Grain: entry.Action, Status: entry.Candidate, Origin: entry.Behavior,
		Text: "旧纪要误记：发布窗口改到周二凌晨",
		Evidence: []entry.Evidence{{
			Source: entry.SrcRecording, Ref: recRef, Day: "2026-11-10", N: 1,
			SourceRev: "1|1|sha256:v1", MinutesVersion: 1, Quote: "发布窗口改到周二",
		}},
	})
	// 2. Old people Candidate solely backed by v1, NOT covered by v2 -> MUST retire.
	idOldPeople := seedOld(&entry.Entry{
		Facet: entry.People, Grain: entry.Action, Status: entry.Candidate, Origin: entry.Behavior,
		Person: "person:pa", Part: entry.PartFact,
		Text: "旧纪要误记：Alex Park 负责财务结算",
		Evidence: []entry.Evidence{{
			Source: entry.SrcRecording, Ref: recRef, Day: "2026-11-10", N: 2,
			SourceRev: "1|1|sha256:v1", MinutesVersion: 1, Quote: "Alex Park 负责财务结算",
		}},
	})
	// 3. Old world Candidate solely backed by v1, COVERED by v2 -> MUST stay live and upgrade to MinutesVersion 2.
	idCovered := seedOld(&entry.Entry{
		Facet: entry.World, Grain: entry.Action, Status: entry.Candidate, Origin: entry.Behavior,
		Text: "project-x 本周五冻结发布分支",
		Evidence: []entry.Evidence{{
			Source: entry.SrcRecording, Ref: recRef, Day: "2026-11-10", N: 1,
			SourceRev: "1|1|sha256:v1", MinutesVersion: 1, Quote: "周五冻结发布分支",
		}},
	})
	// 4. Multi-source world Candidate (recording v1 + lark chat) -> MUST stay live.
	idMulti := seedOld(&entry.Entry{
		Facet: entry.World, Grain: entry.Action, Status: entry.Candidate, Origin: entry.Behavior,
		Text: "多源确认：数据库迁移安排在下周",
		Evidence: []entry.Evidence{
			{Source: entry.SrcRecording, Ref: recRef, Day: "2026-11-10", N: 3, SourceRev: "1|1|sha256:v1", MinutesVersion: 1},
			{Source: entry.SrcChat, Ref: "chats/lark-dm-1", Day: "2026-11-11", N: 5},
		},
	})
	// 5. Already Stable world entry from v1 -> MUST stay Stable.
	idStable := seedOld(&entry.Entry{
		Facet: entry.World, Grain: entry.Action, Status: entry.Stable, Origin: entry.Behavior,
		Text: "已稳定结论：核心服务保留双活架构",
		Evidence: []entry.Evidence{{
			Source: entry.SrcRecording, Ref: recRef, Day: "2026-11-10", N: 4,
			SourceRev: "1|1|sha256:v1", MinutesVersion: 1,
		}},
	})
	// 6. Pinned Candidate from v1 -> MUST stay live.
	idPinned := seedOld(&entry.Entry{
		Facet: entry.World, Grain: entry.Action, Status: entry.Candidate, Origin: entry.Behavior,
		Pinned: true, Text: "用户置顶条目不受旧版退役影响",
		Evidence: []entry.Evidence{{
			Source: entry.SrcRecording, Ref: recRef, Day: "2026-11-10", N: 5,
			SourceRev: "1|1|sha256:v1", MinutesVersion: 1,
		}},
	})

	// Digest recording v2 with corrected minutes covering only "project-x 本周五冻结发布分支" + a new decision.
	uV2 := &Unit{
		Ref:    recRef,
		Entity: "recordings",
		Day:    "2026-11-20",
		Meta:   kbsrc.Meta{ID: recID, Name: "Weekly Sync", People: []string{"pa"}, Projects: []string{"px"}},
		Lines: []norm.Line{
			voice.Relabel(norm.Parse(1, "10:00 我: 确认一下，project-x 本周五冻结发布分支，发布窗口定在周四下午")),
		},
	}
	dV2 := triage.Decision{Chat: recRef, Action: triage.Include, Tier: triage.TierOwn, Shown: map[int]bool{1: true}}
	outV2 := schema.DailyOutput{
		Facts: []schema.Item{
			{
				Claim:        "project-x 本周五冻结发布分支",
				About:        "projects/px",
				Kind:         "decision",
				Moment:       "kb_lookup",
				Impact:       "排期时知道 project-x 周五冻结分支",
				ImpactObject: "project-x",
				Domain:       entry.Work,
				Confidence:   "high",
				Evidence:     []schema.Evidence{{N: 1, Quote: "project-x 本周五冻结发布分支"}},
			},
			{
				Claim:        "project-x 发布窗口定在周四下午",
				About:        "projects/px",
				Kind:         "decision",
				Moment:       "kb_lookup",
				Impact:       "安排发布时对齐周四下午窗口",
				ImpactObject: "project-x",
				Domain:       entry.Work,
				Confidence:   "high",
				Evidence:     []schema.Evidence{{N: 1, Quote: "发布窗口定在周四下午"}},
			},
		},
	}
	runV2 := d8ingest(t, c, uV2, dV2, outV2, nil)

	if got := runV2.Counts["recording_old_entries_retired"]; got != 2 {
		t.Fatalf("expected 2 old uncovered candidates retired, got %d", got)
	}
	for _, id := range []string{idOldWorld, idOldPeople} {
		e := c.St.S.Entries[id]
		if e.Status != entry.Retired || e.ValidTo == "" {
			t.Errorf("old uncovered entry %s should be Retired with ValidTo, got status=%s validTo=%q", id, e.Status, e.ValidTo)
		}
	}
	// Verify EvInvalid events were persisted to the event log.
	evs, err := c.St.Events()
	if err != nil {
		t.Fatalf("read events: %v", err)
	}
	invalidCount := 0
	for _, ev := range evs {
		if ev.Kind == entry.EvInvalid && (ev.Entry == idOldWorld || ev.Entry == idOldPeople) {
			invalidCount++
		}
	}
	if invalidCount != 2 {
		t.Fatalf("expected 2 EvInvalid events for retired recording candidates, got %d", invalidCount)
	}

	// Covered, multi-source, Stable, and Pinned entries MUST remain live.
	if e := c.St.S.Entries[idCovered]; e.Status != entry.Candidate {
		t.Errorf("covered entry %s should remain live Candidate, got %s", idCovered, e.Status)
	} else {
		hasV2 := false
		for _, ev := range e.Evidence {
			if ev.Ref == recRef && ev.MinutesVersion == 2 && ev.SourceRev == "2|2|sha256:v2" {
				hasV2 = true
			}
		}
		if !hasV2 {
			t.Errorf("covered entry should be stamped with MinutesVersion=2: %+v", e.Evidence)
		}
	}
	for _, id := range []string{idMulti, idStable, idPinned} {
		if !c.St.S.Entries[id].Live() {
			t.Errorf("protected entry %s must remain live, got %s", id, c.St.S.Entries[id].Status)
		}
	}
	if c.St.S.Cursors["S11/"+recID] != "2|2|sha256:v2" {
		t.Errorf("cursor not updated to v2: %q", c.St.S.Cursors["S11/"+recID])
	}
	if _, stillDirty := c.St.S.DirtyRecordings[recID]; stillDirty {
		t.Errorf("DirtyRecordings[%s] should be cleared after upgraded digest", recID)
	}

	// Re-digesting v2 again (same MinutesVersion=2) MUST NOT retire v2's newly created entry.
	newID := EntryID(entry.World, entry.Action, "project-x 发布窗口定在周四下午", "")
	runAgain := d8ingest(t, c, uV2, dV2, schema.DailyOutput{Facts: outV2.Facts[:1]}, nil)
	if runAgain.Counts["recording_old_entries_retired"] != 0 {
		t.Errorf("same-version re-digest must retire 0 entries, got %d", runAgain.Counts["recording_old_entries_retired"])
	}
	if !c.St.S.Entries[newID].Live() {
		t.Errorf("v2 entry %s must not be retired on same-version re-digest", newID)
	}
}
