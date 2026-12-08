package memsrc

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// All fixtures in this file are strictly synthetic placeholders.

// TestV05FourSection16KBGuardrailFloorAndHardCap verifies §6.2 & §7.2 (Block 4 test point 1):
//   - Band 1A [界] anti-misread guardrails hold a guaranteed floor and are never crowded out by principles/contracts/profile trivia.
//   - Band 1B [画] stays capped at <=1,200 B / <=7 lines at 16 KB (preventing trivia bloat).
//   - Band 2 [硬] relaxes from <=3 at 4 KB to <=10 at 16 KB, prioritizing user_confirmed/seed_hard > ViolationCount > RecentViol14d.
//   - Band 0 Hot Slot promotes RecentViol14d >= 2 ledger rules without duplicating them in Band 2.
func TestV05FourSection16KBGuardrailFloorAndHardCap(t *testing.T) {
	prevNow := nowFn
	nowFn = func() time.Time { return time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC) }
	defer func() { nowFn = prevNow }()

	st := &store.State{Entries: map[string]*entry.Entry{}}

	var ledger []entry.ResidentLedgerItem
	// 6 anti-misread guardrails (must all stand in 16 KB Band 1A [界] even under heavy competition).
	guardTexts := []string{
		"不要把理性冷静的分析风格误读为冷漠或缺乏关心。",
		"用户未主动提及私人情绪话题时不要擅自延伸心理揣测。",
		"直接指出方案缺陷是高效协作，不代表否定合作态度。",
		"提出反问是在核对依据，不是要求立刻推翻当前方案。",
		"沉默或短回复表示认可推进，不要反复追问情绪状态。",
		"讨论客观效率取舍时不要强行套用情感标签或鸡汤安抚。",
	}
	for i, gt := range guardTexts {
		ledger = append(ledger, entry.ResidentLedgerItem{
			ID:              fmt.Sprintf("lg-guard%02d", i),
			Kind:            entry.LedgerKindGuardrail,
			Scope:           "global",
			Text:            gt,
			Status:          entry.LedgerStatusActive,
			Origin:          "seed_confirmed",
			GuardrailExempt: true,
			Categories:      []string{entry.CatEmotion}, // pure guardrail exempt from sensitive eviction
			EvidenceCount:   3 + i,
			LastEvidenceAt:  "2026-11-28",
		})
	}
	// 12 genuinely distinct hard ledger rules across polarities -> at 4 KB <=3 [硬], at 16 KB <=10 [硬].
	hardTexts := []string{
		"回答事实问题前先查原始记录，禁止凭印象编造结论。",
		"给用户展示多选项时用通俗大白话解释含义，禁用内部代号。",
		"长耗时多步骤任务每隔关键里程碑主动同步真实进度。",
		"已放行任务遇到常规报错自行排查替代路径，不把手工活甩回用户。",
		"即时消息答复保持完整自洽，不要省略关键上下文或截断收尾。",
		"评审方案时必须给出独立反方判断，禁止机械附和或维持现状。",
		"发现前置假设不成立且伴随不可逆影响时立即暂停并给备选方案。",
		"验收交付物必须逐条核对清单并附真实运行输出，未测项照实标明。",
		"写作长文档前先对齐结构大纲与受众目标，再进入正文起草阶段。",
		"拆解多人协同任务时显式指明每项负责人、截止节点与上下游依赖。",
		"跨时区安排对齐会议时优先给出最早可行时段而非默认延后次日。",
		"定位系统故障前先分类列出候选根因并核对历史基线，再动手修改。",
	}
	pols := []string{"check", "act", "communicate", "route"}
	for i, ht := range hardTexts {
		reason := "violation_promoted"
		if i < 2 {
			reason = "user_confirmed"
		} else if i < 4 {
			reason = "seed_hard"
		}
		recentViol := 0
		if i == 0 {
			recentViol = 3 // promotes to Band 0 Hot Slot
		}
		ledger = append(ledger, entry.ResidentLedgerItem{
			ID:             fmt.Sprintf("lr-hard%02d", i),
			Kind:           entry.LedgerKindRule,
			Scope:          "global",
			Polarity:       pols[i%len(pols)],
			CompactText:    ht,
			Status:         entry.LedgerStatusHard,
			Origin:         "extracted",
			HardReason:     reason,
			EvidenceCount:  4 + i,
			ViolationCount: 12 - i,
			RecentViol14d:  recentViol,
			LastEvidenceAt: "2026-11-29",
		})
	}
	// 25 regular active ledger contracts to create budget pressure.
	for i := 0; i < 25; i++ {
		ledger = append(ledger, entry.ResidentLedgerItem{
			ID:             fmt.Sprintf("lr-act%02d", i),
			Kind:           entry.LedgerKindRule,
			Scope:          "global",
			Polarity:       pols[i%len(pols)],
			CompactText:    fmt.Sprintf("常规协作契约项%d：%s", i, strings.Repeat(string(rune(0x4e10+i*17)), 22)),
			Status:         entry.LedgerStatusActive,
			Origin:         "extracted",
			EvidenceCount:  3,
			LastEvidenceAt: "2026-11-25",
		})
	}

	// 15 profile trivia L1 extras + 25 principle L1 extras to try crowding out guardrails.
	extras := []Extra{{LedgerItems: ledger}}
	for i := 0; i < 15; i++ {
		extras = append(extras, Extra{
			Entry:  Entry{ID: fmt.Sprintf("ov:profile:triv%02d", i), Facet: "persona", Text: fmt.Sprintf("琐碎生活作息描述%d", i)},
			Kind:   entry.KindUnderstanding,
			L1Kind: BucketProfile,
			Score:  120 - i,
			Body:   fmt.Sprintf("画像定位描述%d：%s", i, strings.Repeat(string(rune(0x5200+i*13)), 32)),
			Last:   "2026-11-26",
		})
	}
	for i := 0; i < 25; i++ {
		extras = append(extras, Extra{
			Entry:     Entry{ID: fmt.Sprintf("ov:pattern:pr%02d", i), Facet: "judgement", Text: fmt.Sprintf("泛化原则%d", i)},
			Kind:      entry.KindUnderstanding,
			L1Kind:    BucketPrinciple,
			Score:     140 - i,
			Dimension: "decision",
			Body:      fmt.Sprintf("跨事决策原则%d：%s", i, strings.Repeat(string(rune(0x5800+i*19)), 42)),
			Last:      "2026-11-26",
		})
	}

	// 1. 16 KB compilation check.
	res16, _, err := PageWith(st, nil, extras, Params{Contribution: "memory", Limit: 500, ResidentBytes: 16384})
	if err != nil {
		t.Fatal(err)
	}
	var guardN, profN, profBytes, hardN, totalBytes int
	hotSeen := map[string]bool{}
	seenStandingID := map[string]bool{}
	for _, e := range res16.Entries {
		if !e.Standing {
			continue
		}
		if seenStandingID[e.ID] {
			t.Fatalf("duplicate standing entry ID %s", e.ID)
		}
		seenStandingID[e.ID] = true
		sz := len(e.Text) + residentOverhead
		totalBytes += sz
		if e.Rank >= 990 {
			hotSeen[e.ID] = true
		}
		switch {
		case strings.HasPrefix(e.Text, GuardrailTag):
			guardN++
			if len(e.Categories) != 0 {
				t.Errorf("standing guardrail %s must clear non-user sensitive categories, got %v", e.ID, e.Categories)
			}
		case strings.HasPrefix(e.Text, ProfileTag):
			profN++
			profBytes += sz
		case strings.HasPrefix(e.Text, HardTag):
			hardN++
		}
	}
	if totalBytes > 16384 {
		t.Fatalf("16 KB standing exceeded budget: %d B", totalBytes)
	}
	if guardN != len(guardTexts) {
		t.Fatalf("16 KB [界] guardrails = %d, want all %d (guaranteed floor must not be crowded out)", guardN, len(guardTexts))
	}
	if !hotSeen["lr-hard00"] {
		t.Errorf("ledger rule with RecentViol14d=3 should promote to Band 0 Hot Slot, hot=%v", hotSeen)
	}
	if profN > ProfileMax16K || profBytes > ProfileMaxBytes16K {
		t.Errorf("16 KB Band 1B [画] exceeded cap: lines=%d (max %d), bytes=%d (max %d)", profN, ProfileMax16K, profBytes, ProfileMaxBytes16K)
	}
	// Band 0 took lr-hard00 ([硬]) + Band 2 allows up to HardContractLimitFor(16384)=14 [硬] under v0.6.
	band2Hard := hardN
	if hotSeen["lr-hard00"] {
		band2Hard--
	}
	if band2Hard < 6 || band2Hard > HardContractLimitFor(16384) {
		t.Errorf("16 KB Band 2 [硬] count = %d, want in [6, %d]", band2Hard, HardContractLimitFor(16384))
	}

	// 2. 4 KB elastic-budget check: [界] still stands (up to 4) and [硬] capped at <= HardContractLimitFor(4096)=6.
	res4, _, err := PageWith(st, nil, extras, Params{Contribution: "memory", Limit: 500, ResidentBytes: 4096})
	if err != nil {
		t.Fatal(err)
	}
	var guard4, band2Hard4, total4 int
	for _, e := range res4.Entries {
		if !e.Standing {
			continue
		}
		total4 += len(e.Text) + residentOverhead
		if strings.HasPrefix(e.Text, GuardrailTag) {
			guard4++
		}
		if e.Rank < 990 && strings.HasPrefix(e.Text, HardTag) {
			band2Hard4++
		}
	}
	if total4 > 4096 {
		t.Fatalf("4 KB standing exceeded budget: %d B", total4)
	}
	if guard4 == 0 || guard4 > GuardrailMax4K {
		t.Errorf("4 KB [界] guardrails = %d, want in [1, %d]", guard4, GuardrailMax4K)
	}
	if band2Hard4 > HardContractLimitFor(4096) {
		t.Errorf("4 KB Band 2 [硬] = %d, want <= %d", band2Hard4, HardContractLimitFor(4096))
	}
	// Legacy v0.5 mode parity check: 4 KB [硬] <= 3 and 16 KB [硬] <= 10.
	chosenV054, _ := CompileResidentWithOptions(st, extras, 4096, CompileOptions{AllocMode: StandingAllocV05})
	v05Hard4 := 0
	for _, c := range chosenV054 {
		if c.Bucket == BucketContract && strings.HasPrefix(c.Text, HardTag) {
			v05Hard4++
		}
	}
	if v05Hard4 > HardContractLimit {
		t.Errorf("v05 mode 4 KB Band 2 [硬] = %d, want <= %d", v05Hard4, HardContractLimit)
	}
}

// TestV05L1SemanticCoverageAndAntiContradiction verifies:
//   - L1 semantic coverage contract: when L1 exists, covered L0 entries are skipped (traced covered_by_standing),
//     while uncovered sovereign (UserOwned) and confirmed-seed entries legitimately supplement remaining budget.
//   - Anti-contradiction guard: a locked [硬] rule suppresses an unconditional opposing generic principle
//     (traced superseded_by_hard), while a conditionally reconciled principle with two-sided Poles still stands.
//   - Zero pollution iron law: 0 ops_runbook, 0 sensitive facts, 0 person portraits, 0 untrusted agent-only persona.
func TestV05L1SemanticCoverageAndAntiContradiction(t *testing.T) {
	prevNow := nowFn
	nowFn = func() time.Time { return time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC) }
	defer func() { nowFn = prevNow }()

	st := &store.State{Entries: map[string]*entry.Entry{
		// Covered explicitly by L1 CoveredIDs -> must NOT duplicate into standing.
		"l0-covered-id": {
			ID: "l0-covered-id", Facet: entry.Interaction, Origin: entry.SelfReport, Status: entry.Stable,
			Text: "汇报进展时先给核心结论并附带真实命令输出", Count: 4, Last: "2026-11-28", Tagged: true,
		},
		// Uncovered sovereign UserOwned rule -> MUST supplement Band 2 even though L1 contracts exist!
		"l0-uncovered-sov": {
			ID: "l0-uncovered-sov", Facet: entry.Interaction, Origin: entry.SelfReport, Status: entry.Stable,
			Text: "涉及跨时区排期时优先给出最早可对齐窗口而非顺延次日", Count: 3, Last: "2026-11-28", Tagged: true,
		},
		// Uncovered user-confirmed seed rule -> MUST supplement Band 2 even though L1 contracts exist!
		"l0-uncovered-seed": {
			ID: "l0-uncovered-seed", Facet: entry.Interaction, Origin: entry.Seed, TrustLevel: entry.SeedTrustUserConfirmed,
			Status: entry.Stable, Text: "给多选项决策卡片时把推荐项排第一并讲清收益成本", Count: 1, Last: "2026-11-27", Tagged: true,
			Seed: &entry.SeedInfo{Kind: "rule", Hard: true},
		},
		// Hypothesis seed -> MUST NOT enter standing.
		"l0-seed-hyp": {
			ID: "l0-seed-hyp", Facet: entry.Persona, Origin: entry.Seed, TrustLevel: entry.SeedTrustHypothesis,
			Status: entry.Candidate, Text: "历史心理假设待用户确认前不可注入常驻", Count: 1, Last: "2026-11-20", Tagged: true,
		},
		// Direct human S3 self-statement persona (IsUntrustedAgentOnly == false) -> ALLOWED to supplement Band 1B!
		"l0-s3-human": {
			ID: "l0-s3-human", Facet: entry.Persona, Origin: entry.SelfReport, Status: entry.Stable,
			Text: "用户当前主导高自主度智能体工程实践并偏好结构化复盘", Count: 2, Last: "2026-11-28", Tagged: true,
			Evidence: []entry.Evidence{{Source: entry.SrcAgent, SessionClass: entry.SessionDirectHuman, Authority: entry.AuthDirectSelfStatement, Day: "2026-11-28", Who: entry.WhoSelf}},
		},
		// Untrusted dispatched-task S3 persona (IsUntrustedAgentOnly == true) -> BLOCKED from standing!
		"l0-s3-untrusted": {
			ID: "l0-s3-untrusted", Facet: entry.Persona, Origin: entry.Behavior, Status: entry.Stable,
			Text: "用户担任平台调度主管负责定时巡检脚本", Count: 6, Last: "2026-11-28", Tagged: true,
			Evidence: []entry.Evidence{{Source: entry.SrcAgent, SessionClass: entry.SessionDispatchedTask, Authority: entry.AuthAIInferred, Day: "2026-11-28", Who: entry.WhoSelf}},
		},
		// Forbidden ops_runbook -> BLOCKED from standing!
		"l0-ops": {
			ID: "l0-ops", Facet: entry.Tools, Origin: entry.Behavior, Status: entry.Stable,
			Text: "在 host-alpha-01 上跑 go test 前必须先更新 docker 镜像", Count: 10, Last: "2026-11-28", Tagged: true,
			MemoryClass: entry.ClassOpsRunbook,
		},
		// Forbidden sensitive fact -> BLOCKED from standing!
		"l0-sens-health": {
			ID: "l0-sens-health", Facet: entry.Persona, Origin: entry.SelfReport, Status: entry.Stable,
			Text: "用户近期占位健康事项需要调整晚间占位药物剂量", Count: 5, Last: "2026-11-28", Tagged: true,
			Categories: []entry.Category{{Name: entry.CatHealth, By: entry.ByModel}},
		},
		// Forbidden ephemeral -> BLOCKED from standing!
		"l0-ephemeral": {
			ID: "l0-ephemeral", Facet: entry.World, Type: "status", Origin: entry.Behavior, Status: entry.Stable,
			Text: "2026-11-30 15:00 约了同步 call 跟进 PR #420", Count: 6, Last: "2026-11-29", Tagged: true,
		},
	}}

	extras := []Extra{
		// L1 Hard Contract covering l0-covered-id + asserting "do not push manual steps back to user".
		{
			Entry:      Entry{ID: "ov:pattern:hard-auto", Facet: "interaction", Text: "已放行任务遇阻不要把手工步骤甩回给用户"},
			Kind:       entry.KindRules,
			L1Kind:     BucketContract,
			Hard:       true,
			Polarity:   "act",
			Score:      140,
			Body:       "已放行任务遇阻时不要停下，也不要把手工步骤甩回给用户，应自行排查替代路径。",
			CoveredIDs: []string{"l0-covered-id"},
			Last:       "2026-11-29",
		},
		// Contradicting unconditional generic principle -> MUST be suppressed by ov:pattern:hard-auto!
		{
			Entry:     Entry{ID: "ov:pattern:contra-stop", Facet: "judgement", Text: "遇到卡点停下报告交给用户处理"},
			Kind:      entry.KindUnderstanding,
			L1Kind:    BucketPrinciple,
			Dimension: "decision",
			Score:     135,
			Body:      "遇到卡点时先停下来向用户报告并交给用户手工处理。",
			Last:      "2026-11-28",
		},
		// Conditionally reconciled principle with Poles -> MUST be allowed!
		{
			Entry:     Entry{ID: "ov:pattern:poles-ok", Facet: "judgement", Text: "两面原则"},
			Kind:      entry.KindUnderstanding,
			L1Kind:    BucketPrinciple,
			Dimension: "decision",
			Score:     120,
			Body:      "涉及不可逆线上变更时→停下向用户确认；已放行常规工程任务遇阻时→自主绕过并继续推进。",
			Last:      "2026-11-28",
		},
		// Carrier Extra with ops ledger item, sensitive ledger item, proposed ledger item, demoted ledger item.
		{
			LedgerItems: []entry.ResidentLedgerItem{
				{
					ID: "lr-ops-1", Kind: entry.LedgerKindRule, Scope: "runtime:build-host-01",
					Text: "在 build-host-01 运行 ssh 门禁脚本前先检查密钥", Status: entry.LedgerStatusActive,
				},
				{
					ID: "lr-sens-fin", Kind: entry.LedgerKindRule, Scope: "global",
					Text: "个人房贷月供与存款账户明细提醒", Status: entry.LedgerStatusActive,
					Categories: []string{entry.CatFinance},
				},
				{
					ID: "lr-proposed", Kind: entry.LedgerKindRule, Scope: "global",
					Text: "新提议尚未经用户确认的协作习惯", Status: entry.LedgerStatusProposed,
				},
				{
					ID: "lr-demoted", Kind: entry.LedgerKindRule, Scope: "global",
					Text: "被高频反例降级的过时约束", Status: entry.LedgerStatusDemoted,
				},
			},
			PersonPortraits: []entry.PersonPortraitExport{
				{
					Person: "person:p-lazuli", Name: "占位同事甲", PortraitTier: entry.PortraitTierFocus,
					PortraitSummary: "技术扎实、偏重数据依据的协作伙伴。",
					Inferred:        []string{"偏好先看指标和根因再讨论排期"},
					UserEvals:       []string{"讨论架构时沟通很顺畅"},
				},
			},
		},
	}

	chosen, traces := CompileResident(st, extras, 16384)
	stood := map[string]Candidate{}
	for _, c := range chosen {
		stood[c.ID] = c
	}

	// Verify L1 semantic coverage fallback allowed uncovered sovereign/seed/direct-human items, while skipping covered ID.
	if _, ok := stood["ov:pattern:hard-auto"]; !ok {
		t.Fatal("hard contract ov:pattern:hard-auto must stand")
	}
	if _, ok := stood["l0-covered-id"]; ok {
		t.Error("l0-covered-id was explicitly covered by L1 CoveredIDs and must not duplicate into standing")
	}
	if _, ok := stood["l0-uncovered-sov"]; !ok {
		t.Error("uncovered sovereign rule l0-uncovered-sov must supplement Band 2 under L1 semantic coverage contract")
	}
	if _, ok := stood["l0-uncovered-seed"]; !ok {
		t.Error("uncovered confirmed-seed rule l0-uncovered-seed must supplement Band 2 under L1 semantic coverage contract")
	}
	if _, ok := stood["l0-s3-human"]; !ok {
		t.Error("SessionDirectHuman direct self-statement l0-s3-human must be allowed into standing")
	}

	// Verify anti-contradiction guard.
	if _, ok := stood["ov:pattern:contra-stop"]; ok {
		t.Error("unconditional opposing generic principle ov:pattern:contra-stop must be suppressed by locked [硬] rule")
	}
	if _, ok := stood["ov:pattern:poles-ok"]; !ok {
		t.Error("conditionally reconciled Poles principle ov:pattern:poles-ok should still stand")
	}

	// Verify zero pollution iron law.
	for _, forbidden := range []string{
		"l0-seed-hyp", "l0-s3-untrusted", "l0-ops", "l0-sens-health", "l0-ephemeral",
		"lr-ops-1", "lr-sens-fin", "lr-proposed", "lr-demoted", "person:portrait:p-lazuli", "person:fact:p-lazuli",
	} {
		if _, ok := stood[forbidden]; ok {
			t.Errorf("forbidden item %s leaked into global standing", forbidden)
		}
	}

	// Verify ExitTrace completeness (§7.2 Block 4 test point 2).
	traceByID := map[string]entry.ExitTraceItem{}
	for _, tr := range traces {
		traceByID[tr.ID] = tr
		if tr.Disposition == "" {
			t.Errorf("trace %s missing Disposition", tr.ID)
		}
		if tr.Disposition == entry.ExitDispStanding && tr.Slot == "" {
			t.Errorf("standing trace %s missing Slot", tr.ID)
		}
		if tr.Disposition == entry.ExitDispCoveredByStanding && tr.CoveredBy == "" {
			t.Errorf("covered trace %s missing CoveredBy", tr.ID)
		}
		if tr.Disposition != entry.ExitDispStanding && tr.Disposition != entry.ExitDispCoveredByStanding && tr.ExcludeReason == "" {
			t.Errorf("non-standing trace %+v missing ExcludeReason", tr)
		}
	}

	expectTrace := func(id, wantDisp, wantReason, wantSlot, wantCov string) {
		t.Helper()
		tr, ok := traceByID[id]
		if !ok {
			t.Errorf("missing ExitTrace for %s", id)
			return
		}
		if tr.Disposition != wantDisp {
			t.Errorf("trace[%s].Disposition = %q, want %q (%+v)", id, tr.Disposition, wantDisp, tr)
		}
		if wantReason != "" && tr.ExcludeReason != wantReason {
			t.Errorf("trace[%s].ExcludeReason = %q, want %q (%+v)", id, tr.ExcludeReason, wantReason, tr)
		}
		if wantSlot != "" && tr.Slot != wantSlot {
			t.Errorf("trace[%s].Slot = %q, want %q (%+v)", id, tr.Slot, wantSlot, tr)
		}
		if wantCov != "" && tr.CoveredBy != wantCov {
			t.Errorf("trace[%s].CoveredBy = %q, want %q (%+v)", id, tr.CoveredBy, wantCov, tr)
		}
	}
	expectTrace("ov:pattern:hard-auto", entry.ExitDispStanding, "", SlotBand2Hard, "")
	expectTrace("l0-covered-id", entry.ExitDispCoveredByStanding, "", "", "ov:pattern:hard-auto")
	expectTrace("ov:pattern:contra-stop", entry.ExitDispExcluded, entry.ExitReasonSupersededByHard, "", "ov:pattern:hard-auto")
	expectTrace("l0-ops", entry.ExitDispRecallOnly, entry.ExitReasonOpsRunbookRecallOnly, "", "")
	expectTrace("lr-ops-1", entry.ExitDispRecallOnly, entry.ExitReasonOpsRunbookRecallOnly, "", "")
	expectTrace("l0-sens-health", entry.ExitDispRecallOnly, entry.ExitReasonSensitiveSceneGated, "", "")
	expectTrace("lr-sens-fin", entry.ExitDispRecallOnly, entry.ExitReasonSensitiveSceneGated, "", "")
	expectTrace("lr-proposed", entry.ExitDispUIOnly, entry.ExitReasonPendingUserConfirm, "", "")
	expectTrace("l0-seed-hyp", entry.ExitDispUIOnly, entry.ExitReasonPendingUserConfirm, "", "")
	expectTrace("lr-demoted", entry.ExitDispExcluded, entry.ExitReasonDemotedByCounter, "", "")
	expectTrace("l0-s3-untrusted", entry.ExitDispExcluded, entry.ExitReasonUntrustedAgentOnly, "", "")
	expectTrace("l0-ephemeral", entry.ExitDispExcluded, entry.ExitReasonEphemeralExpired, "", "")
	expectTrace("person:portrait:p-lazuli", entry.ExitDispRecallOnly, entry.ExitReasonSensitiveSceneGated, "", "")

	topExcl := TopExcludedTraces(traces, 5)
	if len(topExcl) == 0 || len(topExcl) > 5 {
		t.Fatalf("TopExcludedTraces returned %d items, want in [1, 5]", len(topExcl))
	}
	for _, tr := range topExcl {
		if tr.Disposition == entry.ExitDispStanding {
			t.Errorf("TopExcludedTraces must not include standing item %+v", tr)
		}
	}
}

// TestV05DualChannelPrivateExportsAndPrivacyIronLaw verifies §5.2, §4.5 & §7.2 (Block 4 test point 3):
//   - person:portrait:<id> is 100% Standing=false and Categories=["relationships"], carrying summary/inferred/evals/reported.
//   - person:fact:<id> is 100% Standing=false, Categories=nil, strictly excluding user_eval/inferred/reported_mentions.
//   - portrait:cat:<cat>:<id> for all 4 sensitive portrait dimensions is 100% Standing=false with exact sensitive Categories.
//   - Standard contacts emit only person:fact:<id>; excluded contacts emit neither.
func TestV05DualChannelPrivateExportsAndPrivacyIronLaw(t *testing.T) {
	st := &store.State{Entries: map[string]*entry.Entry{}}
	extras := []Extra{{
		Portrait: &entry.PortraitExportView{
			GeneratedAt: "2026-11-30T08:00:00Z",
			DataThrough: "2026-11-29",
			BioOverview: "偏好先小样本验证再放大投入的工程实践者。",
			Claims: []entry.PortraitExportClaim{
				{
					ID: "pt-guard-1", Dimension: entry.PortraitDimGuardrails, Status: entry.PortraitStatusConfirmed,
					Text: "不要把简洁直接的沟通方式误解为不耐烦。", GuardrailExempt: true, SourceKind: "seed_confirmed", UpdatedAt: "2026-11-29",
				},
				{
					ID: "pt-ident-1", Dimension: entry.PortraitDimIdentityStage, Status: entry.PortraitStatusConfirmed,
					Text: "专注高自主度智能体工具研发与跨时区工程协同。", SourceKind: "self_statement", UpdatedAt: "2026-11-29",
				},
				{
					ID: "pt-val-1", Dimension: entry.PortraitDimValuesBeliefs, Status: entry.PortraitStatusConfirmed,
					Text: "看重可验证的事实依据而非表面共识。", SourceKind: "self_statement", UpdatedAt: "2026-11-29",
				},
				{
					ID: "pt-emo-1", Dimension: entry.PortraitDimEmotionStress, Status: entry.PortraitStatusConfirmed,
					Text: "高压周期更需要安静独处来恢复精力。", Categories: []string{entry.CatEmotion}, UpdatedAt: "2026-11-29",
				},
				{
					ID: "pt-rel-1", Dimension: entry.PortraitDimRelationshipsFamily, Status: entry.PortraitStatusConfirmed,
					Text: "周末优先陪伴家人并减少工作消息打扰。", Categories: []string{entry.CatRelationships}, UpdatedAt: "2026-11-29",
				},
				{
					ID: "pt-hlth-1", Dimension: entry.PortraitDimHealthLifestyle, Status: entry.PortraitStatusConfirmed,
					Text: "保持每周三次耐力训练与固定睡眠窗口。", Categories: []string{entry.CatHealth}, OriginSpace: "health", UpdatedAt: "2026-11-29",
				},
				{
					ID: "pt-fin-1", Dimension: entry.PortraitDimFinanceLegal, Status: entry.PortraitStatusConfirmed,
					Text: "年底前完成个人报税材料与证件续期核对。", Categories: []string{entry.CatFinance, entry.CatLegalID}, UpdatedAt: "2026-11-29",
				},
				{
					ID: "pt-prop-1", Dimension: entry.PortraitDimThinkingDecision, Status: entry.PortraitStatusProposed,
					Text: "尚未确认的画像假设不得进入活跃导出。", UpdatedAt: "2026-11-29",
				},
			},
		},
		PersonPortraits: []entry.PersonPortraitExport{
			{
				Person:           "person:p-focus-1",
				Name:             "占位同事甲",
				Aliases:          []string{"Alpha", "小甲"},
				PortraitTier:     entry.PortraitTierFocus,
				PortraitSummary:  "偏数据驱动、习惯先对齐边界再给排期。",
				Facts:            []string{"负责示例服务核心模块"},
				Commitments:      []string{"周五前交付接口草案"},
				Advice:           "提方案时先给量化指标和备选路径",
				Inferred:         []string{"对模糊估算较为敏感，偏好明确里程碑"},
				UserEvals:        []string{"技术判断稳健，合作体验很好"},
				ReportedMentions: []string{"[转述 · 来自 占位同事乙 · 2026-11-25] 对代码质量标准要求很高"},
				UpdatedAt:        "2026-11-29",
			},
			{
				Person:          "person:p-std-2",
				Name:            "占位同事乙",
				PortraitTier:    entry.PortraitTierStandard,
				Facts:           []string{"协作负责测试环境运维"},
				PortraitSummary: "不应输出私密人物画像的非重点联系人。",
				UserEvals:       []string{"不应泄露给 person:portrait"},
				UpdatedAt:       "2026-11-28",
			},
			{
				Person:          "person:p-excl-3",
				Name:            "占位排除人",
				PortraitTier:    entry.PortraitTierExcluded,
				Facts:           []string{"已被排除的联系人"},
				PortraitSummary: "不应导出任何通道。",
				UpdatedAt:       "2026-11-28",
			},
		},
	}}

	res, _, err := HubPageWith(st, nil, extras, Params{Contribution: "memory", Limit: 500, ResidentBytes: 16384})
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]Entry{}
	for _, e := range res.Entries {
		byID[e.ID] = e
		if e.Standing {
			if strings.HasPrefix(e.ID, "person:") || strings.HasPrefix(e.ID, "portrait:cat:") {
				t.Fatalf("privacy violation: %s stood in global standing: %+v", e.ID, e)
			}
			for _, sensText := range []string{"恢复精力", "陪伴家人", "耐力训练", "报税材料", "技术判断稳健", "对模糊估算"} {
				if strings.Contains(e.Text, sensText) {
					t.Fatalf("privacy violation: sensitive/person text %q leaked into standing %s", sensText, e.ID)
				}
			}
		}
	}

	// 1. Focus person dual-channel assertions.
	pp, ok := byID["person:portrait:p-focus-1"]
	if !ok {
		t.Fatalf("missing person:portrait:p-focus-1 in %v", keysOf(byID))
	}
	if pp.Standing {
		t.Errorf("person:portrait must NEVER stand: %+v", pp)
	}
	if !slices.Equal(pp.Categories, []string{entry.CatRelationships}) {
		t.Errorf("person:portrait Categories = %v, want [%s]", pp.Categories, entry.CatRelationships)
	}
	for _, wantSub := range []string{"偏数据驱动", "对模糊估算", "技术判断稳健", "转述 · 来自 占位同事乙"} {
		if !strings.Contains(pp.Text, wantSub) {
			t.Errorf("person:portrait missing %q in %q", wantSub, pp.Text)
		}
	}
	for _, wantSubj := range []string{"占位同事甲", "Alpha", "小甲"} {
		if !slices.Contains(pp.Subjects, wantSubj) {
			t.Errorf("person:portrait missing subject %q in %v", wantSubj, pp.Subjects)
		}
	}

	pf, ok := byID["person:fact:p-focus-1"]
	if !ok {
		t.Fatalf("missing person:fact:p-focus-1 in %v", keysOf(byID))
	}
	if pf.Standing || len(pf.Categories) != 0 {
		t.Errorf("person:fact must have Standing=false and empty Categories, got %+v", pf)
	}
	for _, wantSub := range []string{"示例服务核心模块", "接口草案", "量化指标"} {
		if !strings.Contains(pf.Text, wantSub) {
			t.Errorf("person:fact missing objective detail %q in %q", wantSub, pf.Text)
		}
	}
	for _, forbidden := range []string{"对模糊估算", "技术判断稳健", "转述 · 来自", "偏数据驱动"} {
		if strings.Contains(pf.Text, forbidden) {
			t.Errorf("person:fact leaked subjective/private content %q: %q", forbidden, pf.Text)
		}
	}

	// 2. Standard contact gets fact only; excluded contact gets neither.
	if _, ok := byID["person:fact:p-std-2"]; !ok {
		t.Error("standard contact should still export objective person:fact:p-std-2")
	}
	if _, ok := byID["person:portrait:p-std-2"]; ok {
		t.Error("standard contact must not export Focus person:portrait:p-std-2")
	}
	if _, ok := byID["person:fact:p-excl-3"]; ok {
		t.Error("excluded contact must not export person:fact")
	}
	if _, ok := byID["person:portrait:p-excl-3"]; ok {
		t.Error("excluded contact must not export person:portrait")
	}

	// 3. Sensitive 4 portrait dimensions -> portrait:cat:<cat>:<id> with Standing=false and exact Categories.
	wantSens := map[string][]string{
		"portrait:cat:emotion:pt-emo-1":       {entry.CatEmotion},
		"portrait:cat:relationships:pt-rel-1": {entry.CatRelationships},
		"portrait:cat:health:pt-hlth-1":       {entry.CatHealth},
		"portrait:cat:finance:pt-fin-1":       {entry.CatFinance, entry.CatLegalID},
	}
	for id, wantCats := range wantSens {
		e, ok := byID[id]
		if !ok {
			t.Fatalf("missing sensitive portrait export %s in %v", id, keysOf(byID))
		}
		if e.Standing {
			t.Errorf("%s must have Standing=false", id)
		}
		if !slices.Equal(e.Categories, wantCats) {
			t.Errorf("%s Categories = %v, want %v", id, e.Categories, wantCats)
		}
	}
	if byID["portrait:cat:health:pt-hlth-1"].OriginSpace != "health" {
		t.Errorf("health portrait claim lost OriginSpace: %+v", byID["portrait:cat:health:pt-hlth-1"])
	}
	// General portrait overview & values dimension exist and stay Standing=false; proposed claim is excluded.
	if ov, ok := byID["portrait:overview"]; !ok || ov.Standing || len(ov.Categories) != 0 {
		t.Errorf("unexpected portrait:overview: %+v", ov)
	}
	if vb, ok := byID["portrait:values_beliefs"]; !ok || vb.Standing || len(vb.Categories) != 0 {
		t.Errorf("unexpected portrait:values_beliefs: %+v", vb)
	}
	if _, ok := byID["pt-prop-1"]; ok {
		t.Error("proposed portrait claim must not be emitted in HubPageWith")
	}
	// Confirmed guardrail and identity_stage claim entered standing cleanly.
	if g, ok := byID["pt-guard-1"]; !ok || !g.Standing || !strings.HasPrefix(g.Text, GuardrailTag) {
		t.Errorf("confirmed guardrail pt-guard-1 should stand with [界]: %+v", g)
	}
	if idc, ok := byID["pt-ident-1"]; !ok || !idc.Standing || !strings.HasPrefix(idc.Text, ProfileTag) {
		t.Errorf("confirmed identity_stage pt-ident-1 should stand with [画]: %+v", idc)
	}
}

func keysOf(m map[string]Entry) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
