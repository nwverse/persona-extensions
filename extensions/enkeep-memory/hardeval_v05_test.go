package main

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/overview"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/people"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/portrait"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// All fixtures in this file are strictly synthetic anonymized placeholders.

func makeSyntheticV05Fixtures() (*store.State, *overview.State, *ledger.State, *portrait.Portrait) {
	st := &store.State{
		ActiveDays: []string{"2026-10-10", "2026-11-05", "2026-11-10", "2026-11-14", "2026-11-20", "2026-11-25"},
		Contacts: map[string]*entry.Contact{
			"person:p-alpha": {
				Person:       "person:p-alpha",
				Name:         "占位同事甲",
				Aliases:      []string{"AliasAlpha", "小甲"},
				Ties:         map[string]int{people.TieDM: 8},
				Score:        24,
				First:        "2026-10-01",
				Last:         "2026-11-14",
				PortraitTier: entry.PortraitTierFocus,
			},
			"person:p-future": {
				Person:       "person:p-future",
				Name:         "未来联系人丙",
				Ties:         map[string]int{people.TieDM: 5},
				Score:        15,
				First:        "2026-11-22",
				Last:         "2026-11-25",
				PortraitTier: entry.PortraitTierFocus,
			},
		},
		Graph: &store.Graph{
			Nodes: map[string]*store.Node{
				"n-gw":    {ID: "n-gw", Type: "project", Name: "示例服务", Status: "active", Created: "2026-10-01"},
				"n-alpha": {ID: "n-alpha", Type: "person", Name: "占位同事甲", Status: "active", Created: "2026-10-01"},
				"n-cache": {ID: "n-cache", Type: "system", Name: "极光缓存", Status: "active", Created: "2026-10-01"},
				"n-later": {ID: "n-later", Type: "person", Name: "未来接手人", Status: "active", Created: "2026-11-22"},
			},
			Assertions: map[string]*store.Assertion{
				"a-own":   {ID: "a-own", S: "n-alpha", P: "owns", O: "n-gw", Status: "active", ValidFrom: "2026-10-02"},
				"a-dep":   {ID: "a-dep", S: "n-gw", P: "depends_on", O: "n-cache", Status: "active", ValidFrom: "2026-10-02"},
				"a-later": {ID: "a-later", S: "n-later", P: "owns", O: "n-gw", Status: "active", ValidFrom: "2026-11-22"},
			},
		},
		Entries: map[string]*entry.Entry{
			// Pre-cutoff Focus person objective fact & deep portrait entries.
			"p-alpha-fact": {
				ID: "p-alpha-fact", Facet: entry.People, Grain: entry.Class, Person: "person:p-alpha",
				Part: entry.PartFact, Type: "role", Text: "负责示例服务核心路由模块与容量评审",
				Status: entry.Stable, Count: 3, First: "2026-10-10", Last: "2026-11-10", Tagged: true, Origin: entry.Behavior,
				Evidence: []entry.Evidence{{Source: entry.SrcChat, Ref: "chats/g1", Day: "2026-11-10", Who: "person:p-alpha", Quote: "示例服务核心路由这边我负责"}},
			},
			"p-alpha-eval": {
				ID: "p-alpha-eval", Facet: entry.People, Grain: entry.Class, Person: "person:p-alpha",
				Part: entry.PartUserEval, Type: "reliability", Text: "技术判断稳健且看重基线数据",
				Status: entry.Stable, Count: 2, First: "2026-10-15", Last: "2026-11-10", Tagged: true, Origin: entry.Behavior,
				Categories: []entry.Category{{Name: entry.CatRelationships, By: entry.ByModel}},
				Evidence:   []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/a1", Day: "2026-11-10", Who: entry.WhoSelf, Quote: "占位同事甲沟通架构时很看重基线数据"}},
			},
			"p-alpha-inf": {
				ID: "p-alpha-inf", Facet: entry.People, Grain: entry.Class, Person: "person:p-alpha",
				Part: entry.PartInferred, Inferred: true, Type: "decision_style", Text: "评审前偏好先看到量化指标和回滚预案",
				Status: entry.Stable, Count: 2, First: "2026-10-20", Last: "2026-11-12", Tagged: true, Origin: entry.Behavior,
				Evidence: []entry.Evidence{{Source: entry.SrcChat, Ref: "chats/g2", Day: "2026-11-12", Who: "person:p-alpha", Quote: "先看量化指标和回滚方案"}},
			},
			"p-alpha-sum": {
				ID: "p-alpha-sum", Facet: entry.People, Grain: entry.Abstract, Person: "person:p-alpha",
				Part: people.PartPortraitSummary, Inferred: true, Type: "portrait_summary",
				Text:   "示例服务核心负责人，沟通直接偏数据驱动，对齐方案时建议附量化基线与备选路径。",
				Status: entry.Stable, Count: 2, First: "2026-11-01", Last: "2026-11-12", Tagged: true, Origin: entry.Behavior,
			},
			// Post-cutoff Focus person entry that must NOT leak before 2026-11-15.
			"p-alpha-future": {
				ID: "p-alpha-future", Facet: entry.People, Grain: entry.Class, Person: "person:p-alpha",
				Part: entry.PartFact, Type: "role", Text: "未来调岗负责全新离线队列服务",
				Status: entry.Stable, Count: 2, First: "2026-11-22", Last: "2026-11-22", Tagged: true, Origin: entry.Behavior,
			},
			// Same-topic old fact vs newer pre-cutoff decision (tests 0.5 recall decision supersede demotion).
			"w-cache-old": {
				ID: "w-cache-old", Facet: entry.World, Type: "fact", Object: "极光缓存",
				Text:   "极光缓存默认超时参数配置为 30 秒",
				Status: entry.Stable, Count: 6, First: "2026-10-05", Last: "2026-10-10", Tagged: true, Origin: entry.Behavior,
			},
			"w-cache-new": {
				ID: "w-cache-new", Facet: entry.World, Type: "decision", Object: "极光缓存",
				Text:   "决定将极光缓存默认超时参数切换到 10 秒",
				Status: entry.Stable, Count: 1, First: "2026-11-12", Last: "2026-11-12", Tagged: true, Origin: entry.Behavior,
			},
			// Weak relation triples (must be filtered by 0.5 recall denoising).
			"w-weak-self": {
				ID: "w-weak-self", Facet: entry.World, Predicate: "collaborates_with",
				Subject: "person:p-alpha", Target: "self", Text: "占位同事甲 和 self 合作",
				Status: entry.Stable, Count: 5, First: "2026-10-10", Last: "2026-11-12", Tagged: true, Origin: entry.Behavior,
			},
			"w-weak-bare": {
				ID: "w-weak-bare", Facet: entry.World, Predicate: "collaborates_with",
				Subject: "占位同事甲", Target: "占位同事乙", Text: "占位同事甲 和 占位同事乙 合作",
				Status: entry.Stable, Count: 5, First: "2026-10-10", Last: "2026-11-12", Tagged: true, Origin: entry.Behavior,
			},
			"w-weak-stale": {
				ID: "w-weak-stale", Facet: entry.World, Predicate: "waiting_on",
				Subject: "示例服务", Target: "占位同事甲", Text: "示例服务 waiting_on 占位同事甲 审批旧工单",
				Status: entry.Stable, Count: 3, First: "2026-10-01", Last: "2026-10-05", Tagged: true, Origin: entry.Behavior,
			},
			// Pre-cutoff and post-cutoff entries backing portrait claims (Origin=Behavior keeps e-pt-pre out of Band 1B
			// when primary portrait Band 1B claims exist, so pt-val-pre remains strictly recall-only in values_beliefs).
			"e-pt-pre": {
				ID: "e-pt-pre", Facet: entry.Persona, Origin: entry.Behavior, Status: entry.Stable,
				Text: "工程评审时优先追问证据链与边界条件", Count: 2, First: "2026-10-12", Last: "2026-11-25", Tagged: true,
			},
			"e-pt-post": {
				ID: "e-pt-post", Facet: entry.Persona, Origin: entry.SelfReport, Status: entry.Stable,
				Text: "未来才新增的画像自述不能泄题", Count: 2, First: "2026-11-20", Last: "2026-11-20", Tagged: true,
			},
		},
	}

	ov := &overview.State{
		Patterns: map[string]*overview.Pattern{
			"ov:princ-pre": {
				ID: "ov:princ-pre", Facet: string(entry.Judgement), Kind: overview.KindPrinciple, Lifecycle: overview.Core,
				Text:        "复杂方案评审先看真实数据基线与可逆回滚路径再拍板。",
				Dimension:   "decision",
				ScenesCount: 3, SourcesCount: 4, UniqueQuotes: 4, ActiveWeeks: []string{"2026-W44", "2026-W45"},
				LastEvidence: "2026-11-10",
			},
		},
	}

	ls := ledger.NewState()
	// 1. Pre-cutoff anti-misread guardrail -> Band 1A [界].
	ls.Rules["lg-guard-pre"] = &ledger.LedgerRule{
		ID: "lg-guard-pre", Kind: ledger.KindGuardrail, Scope: "global",
		Text:            "不要把直接追问证据链误读为不耐烦或否定协作。",
		Status:          ledger.StatusActive,
		Origin:          ledger.OriginSeedConfirmed,
		ConfirmedBy:     "seed",
		ConfirmedAt:     "2026-10-01",
		GuardrailExempt: true,
		Categories:      []string{entry.CatEmotion}, // exempt pure guardrail
		EvidenceCount:   4,
		FirstSeen:       "2026-10-01",
		LastEvidenceAt:  "2026-11-10",
	}
	// 2. Undated confirmed seed -> MUST be included across time slices.
	ls.Rules["lr-seed-undated"] = &ledger.LedgerRule{
		ID: "lr-seed-undated", Kind: ledger.KindRule, Scope: "global", Polarity: ledger.PolarityCheck,
		CompactText:   "陈述代码或系统状态前必须先查原始文件与命令输出，禁止凭印象回答。",
		Text:          "陈述代码或系统状态前必须先查原始文件与命令输出，禁止凭印象回答。",
		Status:        ledger.StatusHard,
		Origin:        ledger.OriginSeedConfirmed,
		ConfirmedBy:   "seed",
		HardReason:    ledger.HardSeedHard,
		EvidenceCount: 3,
	}
	// 3. Pre-cutoff hard rule with post-cutoff violations (rule kept, future violations stripped!).
	ls.Rules["lr-hard-pre"] = &ledger.LedgerRule{
		ID: "lr-hard-pre", Kind: ledger.KindRule, Scope: "global", Polarity: ledger.PolarityAct,
		CompactText:    "已放行的常规工程任务遇阻时先自主排查替代路径，不要把手工步骤甩回给用户。",
		Text:           "已放行的常规工程任务遇阻时先自主排查替代路径，不要把手工步骤甩回给用户。",
		Status:         ledger.StatusHard,
		Origin:         ledger.OriginUserAuthored,
		ConfirmedBy:    "user",
		ConfirmedAt:    "2026-10-15",
		HardReason:     ledger.HardUserConfirmed,
		EvidenceCount:  5,
		DistinctDays:   []string{"2026-10-15", "2026-11-05", "2026-11-20"},
		ViolationCount: 3,
		ViolationDays:  []string{"2026-11-18", "2026-11-19", "2026-11-20"},
		ViolationEvents: []ledger.SightingEvent{
			{ID: "v-post-1", Day: "2026-11-18", Quote: "未来违规一"},
			{ID: "v-post-2", Day: "2026-11-19", Quote: "未来违规二"},
			{ID: "v-post-3", Day: "2026-11-20", Quote: "未来违规三"},
		},
		RecentViol14d:   3,
		FirstSeen:       "2026-10-15",
		LastEvidenceAt:  "2026-11-20",
		LastViolationAt: "2026-11-20",
	}
	// 4. Pre-cutoff project-scoped rule -> stays out of global standing, reachable via recall & decisions_query.
	ls.Rules["lr-proj-gw"] = &ledger.LedgerRule{
		ID: "lr-proj-gw", Kind: ledger.KindRule, Scope: "project:示例服务", Polarity: ledger.PolarityCheck,
		CompactText:    "示例服务灰度变更前必须核对上游配额与回滚快照。",
		Text:           "示例服务灰度变更前必须核对上游配额与回滚快照。",
		Status:         ledger.StatusActive,
		Origin:         ledger.OriginExtracted,
		Subjects:       []string{"示例服务", "灰度"},
		EvidenceCount:  3,
		DistinctDays:   []string{"2026-10-20", "2026-11-02"},
		FirstSeen:      "2026-10-20",
		LastEvidenceAt: "2026-11-02",
	}
	// 5. Same-day & post-cutoff ledger rules -> MUST be excluded at cutoff=2026-11-15.
	ls.Rules["lr-sameday"] = &ledger.LedgerRule{
		ID: "lr-sameday", Kind: ledger.KindRule, Scope: "global", Polarity: ledger.PolarityCommunicate,
		CompactText:    "事故当日才首次建立的同日规则不可泄题。",
		Text:           "事故当日才首次建立的同日规则不可泄题。",
		Status:         ledger.StatusHard,
		Origin:         ledger.OriginUserAuthored,
		ConfirmedAt:    "2026-11-15",
		FirstSeen:      "2026-11-15",
		LastEvidenceAt: "2026-11-15",
	}
	ls.Rules["lr-future"] = &ledger.LedgerRule{
		ID: "lr-future", Kind: ledger.KindRule, Scope: "global", Polarity: ledger.PolarityRoute,
		CompactText:    "未来才首次产生的规则严禁出现在历史切片常驻中。",
		Text:           "未来才首次产生的规则严禁出现在历史切片常驻中。",
		Status:         ledger.StatusHard,
		Origin:         ledger.OriginExtracted,
		FirstSeen:      "2026-11-25",
		LastEvidenceAt: "2026-11-25",
	}
	ls.Rules["lr-seed-future"] = &ledger.LedgerRule{
		ID: "lr-seed-future", Kind: ledger.KindRule, Scope: "global", Polarity: ledger.PolarityCheck,
		CompactText:    "未来日期才确认的种子规则不可泄题。",
		Text:           "未来日期才确认的种子规则不可泄题。",
		Status:         ledger.StatusHard,
		Origin:         ledger.OriginSeedConfirmed,
		ConfirmedBy:    "seed",
		ConfirmedAt:    "2026-11-20",
		FirstSeen:      "2026-11-20",
		LastEvidenceAt: "2026-11-20",
	}
	// 6. Hypothesis seed (proposed), ops_runbook, and sensitive finance rule -> NEVER stand.
	ls.Rules["lr-hyp"] = &ledger.LedgerRule{
		ID: "lr-hyp", Kind: ledger.KindRule, Scope: "global",
		Text:      "未确认假设种子不可进入常驻。",
		Status:    ledger.StatusProposed,
		Origin:    ledger.OriginSeedHypothesis,
		FirstSeen: "2026-10-01",
	}
	ls.Rules["lr-ops"] = &ledger.LedgerRule{
		ID: "lr-ops", Kind: ledger.KindRule, Scope: "runtime:build-host-01",
		Text:      "在 build-host-01 执行测试前必须清理临时缓存目录。",
		Status:    ledger.StatusActive,
		Origin:    ledger.OriginExtracted,
		FirstSeen: "2026-10-10",
	}
	ls.Rules["lr-sens-fin"] = &ledger.LedgerRule{
		ID: "lr-sens-fin", Kind: ledger.KindRule, Scope: "global",
		Text:       "个人房贷月供与存款余额仅在财务空间讨论。",
		Status:     ledger.StatusActive,
		Origin:     ledger.OriginUserAuthored,
		Categories: []string{entry.CatFinance},
		FirstSeen:  "2026-10-10",
	}

	pt := portrait.New("zh-Hans")
	pt.Mode = portrait.ModeModel
	pt.Day = "2026-11-28"
	pt.DataThrough = "2026-11-28"
	pt.BioOverview = "专注高自主度工程自动化与清晰边界协作的技术从业者，重视先小样本验证再放大投入。"
	addClaim := func(dim string, cl portrait.PortraitClaim) {
		sec, ok := pt.Section(dim)
		if ok {
			sec.Claims = append(sec.Claims, cl)
		}
	}
	// Pre-cutoff confirmed guardrail -> Band 1A [界].
	addClaim(entry.PortraitDimGuardrails, portrait.PortraitClaim{
		ID: "pt-guard-1", Dimension: entry.PortraitDimGuardrails, Status: entry.PortraitStatusConfirmed,
		SourceKind: portrait.SourceSeedConfirmed, Confidence: portrait.ConfidenceHigh, GuardrailExempt: true,
		Text: "简洁直接的回复风格代表聚焦推进，不代表情绪不满。", UpdatedAt: "2026-10-05",
	})
	// Pre-cutoff identity_stage -> Band 1B [画].
	addClaim(entry.PortraitDimIdentityStage, portrait.PortraitClaim{
		ID: "pt-ident-1", Dimension: entry.PortraitDimIdentityStage, Status: entry.PortraitStatusConfirmed,
		SourceKind: portrait.SourceSelfStatement, Confidence: portrait.ConfidenceHigh,
		Text: "聚焦分布式系统与高自主度研发工具链构建。", UpdatedAt: "2026-10-08",
	})
	// Pre-cutoff general values_beliefs (updated later, backed by e-pt-pre whose First=2026-10-12) -> recallable portrait:values_beliefs!
	addClaim(entry.PortraitDimValuesBeliefs, portrait.PortraitClaim{
		ID: "pt-val-pre", Dimension: entry.PortraitDimValuesBeliefs, Status: entry.PortraitStatusConfirmed,
		SourceKind: portrait.SourceSelfStatement, Confidence: portrait.ConfidenceHigh,
		Text: "工程评审优先追问可复现证据链与边界条件。", Subjects: []string{"证据链", "评审原则"},
		EvidenceIDs: []string{"e-pt-pre"}, UpdatedAt: "2026-11-25",
	})
	// Post-cutoff general portrait claim -> MUST be excluded at cutoff=2026-11-15.
	addClaim(entry.PortraitDimIdentityStage, portrait.PortraitClaim{
		ID: "pt-ident-future", Dimension: entry.PortraitDimIdentityStage, Status: entry.PortraitStatusConfirmed,
		SourceKind: portrait.SourceSelfStatement, Confidence: portrait.ConfidenceHigh,
		Text: "未来日期才出现的身份定位描述不得泄题。", UpdatedAt: "2026-11-22",
	})
	addClaim(entry.PortraitDimThinkingDecision, portrait.PortraitClaim{
		ID: "pt-think-future", Dimension: entry.PortraitDimThinkingDecision, Status: entry.PortraitStatusConfirmed,
		SourceKind: portrait.SourceSelfStatement, Confidence: portrait.ConfidenceHigh,
		Text: "未来才新增的画像自述不能泄题。", EvidenceIDs: []string{"e-pt-post"}, UpdatedAt: "2026-11-20",
	})
	// Sensitive 4 dimensions -> NEVER enter standing, NEVER enter ordinary non-sensitive decisions-query-sim.
	addClaim(entry.PortraitDimEmotionStress, portrait.PortraitClaim{
		ID: "pt-emo-1", Dimension: entry.PortraitDimEmotionStress, Status: entry.PortraitStatusConfirmed,
		Text: "高压阶段偏好安静独处恢复精力。", Categories: []string{entry.CatEmotion}, UpdatedAt: "2026-10-10",
	})
	addClaim(entry.PortraitDimRelationshipsFamily, portrait.PortraitClaim{
		ID: "pt-rel-1", Dimension: entry.PortraitDimRelationshipsFamily, Status: entry.PortraitStatusConfirmed,
		Text: "周末留给家人并尽量减少非紧急消息。", Categories: []string{entry.CatRelationships}, UpdatedAt: "2026-10-10",
	})
	addClaim(entry.PortraitDimHealthLifestyle, portrait.PortraitClaim{
		ID: "pt-hlth-1", Dimension: entry.PortraitDimHealthLifestyle, Status: entry.PortraitStatusConfirmed,
		Text: "保持固定睡眠窗口与每周耐力训练。", Categories: []string{entry.CatHealth}, UpdatedAt: "2026-10-10",
	})
	addClaim(entry.PortraitDimFinanceLegal, portrait.PortraitClaim{
		ID: "pt-fin-1", Dimension: entry.PortraitDimFinanceLegal, Status: entry.PortraitStatusConfirmed,
		Text: "年末核对报税清单与证件续期节点。", Categories: []string{entry.CatFinance, entry.CatLegalID}, UpdatedAt: "2026-10-10",
	})
	pt.Normalize()

	return st, ov, ls, pt
}

// TestHardEvalV05ResidentFourSectionsAndZeroPollution verifies that passing synthetic ledger + portrait + Focus
// people into heMemoriesWithV05 at 16 KB compiles real 0.5.1 four-section standing ([界]/[画]/[硬]/[原]) with
// zero sensitive claims, zero ops_runbook/hypothesis leakage, and zero person:portrait:* pollution.
func TestHardEvalV05ResidentFourSectionsAndZeroPollution(t *testing.T) {
	st, ov, ls, pt := makeSyntheticV05Fixtures()
	f := heFilter{leak: map[string]bool{}, units: map[string]bool{}}
	v05 := heV05Options{
		Ledger:                 ls,
		Portrait:               pt,
		IncludePeoplePortraits: true,
		SourceState:            st,
	}

	mems := heMemoriesWithV05(st, ov, nil, f, "2026-11-15", 16384, v05)
	res := mems["resident"]
	if len(res) == 0 || len(res) > 16384 {
		t.Fatalf("resident bytes = %d, want in (0, 16384]", len(res))
	}

	// Must contain [界], [画], [硬], [原].
	for _, want := range []string{
		memsrc.GuardrailTag,
		memsrc.ProfileTag,
		memsrc.HardTag,
		memsrc.PrincipleTag,
		"不要把直接追问证据链误读为不耐烦",
		"简洁直接的回复风格代表聚焦推进",
		"聚焦分布式系统与高自主度研发工具链构建",
		"陈述代码或系统状态前必须先查原始文件",
		"已放行的常规工程任务遇阻时先自主排查",
		"复杂方案评审先看真实数据基线",
	} {
		if !strings.Contains(res, want) {
			t.Errorf("16 KB resident missing %q:\n%s", want, res)
		}
	}

	// Hard zero-pollution invariants: 0 sensitive dims, 0 sensitive ledger, 0 ops, 0 hypothesis, 0 person:portrait:*.
	for _, forbidden := range []string{
		"安静独处恢复精力",
		"留给家人",
		"固定睡眠窗口",
		"报税清单",
		"个人房贷月供",
		"未确认假设种子",
		"build-host-01",
		"人物画像（",
		"人物客观信息（",
		"示例服务核心负责人",
		"技术判断稳健且看重基线数据",
		"评审前偏好先看到量化指标",
	} {
		if strings.Contains(res, forbidden) {
			t.Errorf("16 KB resident polluted with %q:\n%s", forbidden, res)
		}
	}
}

// TestHardEvalV05TimeCleanSlicingNoLeak verifies strict < day time-clean slicing for ledger rules (including
// same-day/future rules, future confirmed seeds, undated confirmed seeds, and post-cutoff violation stripping),
// portrait claims, and Focus people entries.
func TestHardEvalV05TimeCleanSlicingNoLeak(t *testing.T) {
	st, ov, ls, pt := makeSyntheticV05Fixtures()
	f := heFilter{leak: map[string]bool{}, units: map[string]bool{}}

	slicedLed := sliceLedgerBefore(ls, st, f, "2026-11-15")
	if slicedLed == nil {
		t.Fatal("sliceLedgerBefore returned nil")
	}
	for _, wantID := range []string{"lg-guard-pre", "lr-seed-undated", "lr-hard-pre", "lr-proj-gw"} {
		if slicedLed.Rules[wantID] == nil {
			t.Errorf("expected pre-cutoff/undated rule %q to survive slicing", wantID)
		}
	}
	for _, dropID := range []string{"lr-sameday", "lr-future", "lr-seed-future"} {
		if slicedLed.Rules[dropID] != nil {
			t.Errorf("rule %q born on/after cutoff leaked into sliced ledger: %+v", dropID, slicedLed.Rules[dropID])
		}
	}
	// Verify post-cutoff violations on lr-hard-pre were stripped so RecentViol14d == 0 as of 2026-11-14.
	rHard := slicedLed.Rules["lr-hard-pre"]
	if rHard == nil {
		t.Fatal("lr-hard-pre missing from sliced ledger")
	}
	if rHard.ViolationCount != 0 || rHard.RecentViol14d != 0 || rHard.LastViolationAt != "" {
		t.Errorf("post-cutoff violations leaked on lr-hard-pre: viol=%d recent14d=%d lastViol=%q",
			rHard.ViolationCount, rHard.RecentViol14d, rHard.LastViolationAt)
	}
	// Original ledger must remain unmodified.
	if ls.Rules["lr-hard-pre"].RecentViol14d != 3 {
		t.Errorf("original ledger was mutated: RecentViol14d=%d", ls.Rules["lr-hard-pre"].RecentViol14d)
	}

	v05 := heV05Options{
		Ledger:                 ls,
		Portrait:               pt,
		IncludePeoplePortraits: true,
		SourceState:            st,
	}
	mems := heMemoriesWithV05(st, ov, nil, f, "2026-11-15", 16384, v05)
	page := collabHubPage1WithV05(st, ov, f, "2026-11-15", 16384, v05)
	rec := collabNames(st).recallTwoLayerWithV05(st, ov, f, "2026-11-15", "需要找占位同事甲和未来联系人丙讨论示例服务", mems["resident"], 2048, true, v05)

	var pageTexts strings.Builder
	for _, e := range page {
		pageTexts.WriteString(e.ID + " " + e.Text + "\n")
	}
	combined := mems["resident"] + "\n" + pageTexts.String() + "\n" + rec
	for _, leaked := range []string{
		"事故当日才首次建立",
		"未来才首次产生的规则",
		"未来日期才确认的种子规则",
		"未来日期才出现的身份定位",
		"未来才新增的画像自述",
		"未来调岗负责全新离线队列",
		"未来联系人丙",
		"未来接手人",
	} {
		if strings.Contains(combined, leaked) {
			t.Errorf("post-cutoff data %q leaked across resident/hubPage1/recall:\n%s", leaked, combined)
		}
	}
	// Pre-cutoff portrait claim backed by e-pt-pre (First=2026-10-12, Last=2026-11-25) MUST survive.
	if !strings.Contains(pageTexts.String(), "工程评审优先追问可复现证据链") {
		t.Errorf("pre-cutoff portrait claim backed by e-pt-pre was unexpectedly dropped:\n%s", pageTexts.String())
	}
}

// TestHardEvalV05HubPage1AndDecisionsQueryHitsPortraitAndFocusPerson verifies that collabHubPage1WithV05 and
// hubDecisionsQuery hit general portrait:* and Focus person:portrait:* / person:fact:* while preserving
// Standing=false for all person exports and excluding sensitive 4-dim self-portrait entries.
func TestHardEvalV05HubPage1AndDecisionsQueryHitsPortraitAndFocusPerson(t *testing.T) {
	st, ov, ls, pt := makeSyntheticV05Fixtures()
	f := heFilter{leak: map[string]bool{}, units: map[string]bool{}}
	v05 := heV05Options{
		Ledger:                 ls,
		Portrait:               pt,
		IncludePeoplePortraits: true,
		SourceState:            st,
	}

	page := collabHubPage1WithV05(st, ov, f, "2026-11-15", 16384, v05)
	if len(page) == 0 {
		t.Fatal("collabHubPage1WithV05 returned empty page")
	}

	byID := map[string]memsrc.Entry{}
	for _, e := range page {
		byID[e.ID] = e
		if e.Standing {
			if strings.HasPrefix(e.ID, "person:") || strings.HasPrefix(e.ID, "portrait:cat:") || len(e.Categories) > 0 {
				t.Errorf("standing privacy violation on %s: %+v", e.ID, e)
			}
		}
		if strings.HasPrefix(e.ID, "portrait:cat:") {
			if e.Standing || len(e.Categories) == 0 {
				t.Errorf("sensitive self-portrait entry %s must be tagged non-standing (single-source export): %+v", e.ID, e)
			}
			if hubVisible(e) {
				t.Errorf("sensitive self-portrait entry %s must be hidden by hubVisible", e.ID)
			}
		}
	}

	// Focus person dual-channel invariants.
	pp, ok := byID["person:portrait:p-alpha"]
	if !ok {
		t.Fatalf("missing Focus person:portrait:p-alpha in page")
	}
	if pp.Standing || !slices.Equal(pp.Categories, []string{entry.CatRelationships}) {
		t.Errorf("unexpected person:portrait:p-alpha metadata: standing=%v cats=%v", pp.Standing, pp.Categories)
	}
	pf, ok := byID["person:fact:p-alpha"]
	if !ok {
		t.Fatalf("missing Focus person:fact:p-alpha in page")
	}
	if pf.Standing || len(pf.Categories) != 0 {
		t.Errorf("unexpected person:fact:p-alpha metadata: standing=%v cats=%v", pf.Standing, pf.Categories)
	}

	// hubDecisionsQuery must hit portrait:* and Focus person:portrait:* / person:fact:* and project ledger rules.
	dqPortrait := hubDecisionsQuery(page, []string{"我的画像"}, decisionsQueryMaxBytes)
	if !strings.Contains(dqPortrait, "[portrait:overview]") || !strings.Contains(dqPortrait, "[portrait:values_beliefs]") {
		t.Errorf("hubDecisionsQuery missed portrait entries:\n%s", dqPortrait)
	}
	if strings.Contains(dqPortrait, "报税清单") || strings.Contains(dqPortrait, "固定睡眠窗口") {
		t.Errorf("hubDecisionsQuery leaked sensitive portrait dims:\n%s", dqPortrait)
	}

	// Ordinary non-sensitive scene: person:fact hits while relationships-tagged person:portrait is scene-gated.
	dqPerson := hubDecisionsQuery(page, []string{"占位同事甲"}, decisionsQueryMaxBytes)
	if !strings.Contains(dqPerson, "[person:fact:p-alpha]") {
		t.Errorf("hubDecisionsQuery missed Focus person objective fact entry:\n%s", dqPerson)
	}
	if strings.Contains(dqPerson, "[person:portrait:p-alpha]") {
		t.Errorf("ordinary non-sensitive hubDecisionsQuery leaked relationships-tagged person portrait:\n%s", dqPerson)
	}
	// Private 1:1 scene with relationships allowed: both person:portrait and person:fact hit cleanly.
	dqPersonPrivate, _ := hubRecallScoped(page, []string{"占位同事甲"}, []string{entry.CatRelationships}, decisionsQueryMaxBytes)
	if !strings.Contains(dqPersonPrivate, "[person:portrait:p-alpha]") || !strings.Contains(dqPersonPrivate, "[person:fact:p-alpha]") {
		t.Errorf("private 1:1 hubRecallScoped missed Focus person dual-channel entries:\n%s", dqPersonPrivate)
	}

	dqProjRule := hubDecisionsQuery(page, []string{"示例服务 灰度"}, decisionsQueryMaxBytes)
	if !strings.Contains(dqProjRule, "[lr-proj-gw]") {
		t.Errorf("hubDecisionsQuery missed project-scoped ledger rule lr-proj-gw:\n%s", dqProjRule)
	}

	// Explicit opt-out: IncludePeoplePortraits=false omits person:* exports cleanly.
	v05NoPeople := v05
	v05NoPeople.IncludePeoplePortraits = false
	pageNoPeople := collabHubPage1WithV05(st, ov, f, "2026-11-15", 16384, v05NoPeople)
	for _, e := range pageNoPeople {
		if strings.HasPrefix(e.ID, "person:portrait:") || strings.HasPrefix(e.ID, "person:fact:") {
			t.Errorf("person export %s appeared when IncludePeoplePortraits=false", e.ID)
		}
	}
}

// TestHardEvalV05RecallTwoLayerAndDenoising verifies v0.5 recallTwoLayerWithV05 surfaces non-standing ledger rules,
// general portrait claims, Focus people dual-channel lines (ablated when entities=false), filters weak relation
// triples, and ranks newer decisions ahead of superseded facts.
func TestHardEvalV05RecallTwoLayerAndDenoising(t *testing.T) {
	st, ov, ls, pt := makeSyntheticV05Fixtures()
	f := heFilter{leak: map[string]bool{}, units: map[string]bool{}}
	v05 := heV05Options{
		Ledger:                 ls,
		Portrait:               pt,
		IncludePeoplePortraits: true,
		SourceState:            st,
	}
	idx := collabNames(st)
	mems := heMemoriesWithV05(st, ov, nil, f, "2026-11-15", 16384, v05)

	// Verify recall-only values_beliefs claim stays out of resident yet surfaces on demand in recallTwoLayerWithV05.
	if strings.Contains(mems["resident"], "工程评审优先追问可复现证据链") {
		t.Errorf("values_beliefs portrait claim should remain recall-only, not standing:\n%s", mems["resident"])
	}
	sit := "准备找小甲推进示例服务灰度变更，并核对极光缓存默认超时参数配置以及评审原则和证据链边界条件。"
	withEnt := idx.recallTwoLayerWithV05(st, ov, f, "2026-11-15", sit, mems["resident"], 2048, true, v05)
	if !strings.Contains(withEnt, "核对上游配额与回滚快照") {
		t.Errorf("recallTwoLayerWithV05 missing non-standing project ledger rule:\n%s", withEnt)
	}
	if !strings.Contains(withEnt, "工程评审优先追问可复现证据链") {
		t.Errorf("recallTwoLayerWithV05 missing non-standing general portrait claim:\n%s", withEnt)
	}
	if !strings.Contains(withEnt, "人物画像（占位同事甲）") || !strings.Contains(withEnt, "人物客观信息（占位同事甲）") {
		t.Errorf("recallTwoLayerWithV05 missing Focus person dual-channel recall:\n%s", withEnt)
	}
	if !strings.Contains(withEnt, "切换到 10 秒") {
		t.Errorf("recallTwoLayerWithV05 missing newer decision on 极光缓存:\n%s", withEnt)
	}
	if iNew, iOld := strings.Index(withEnt, "切换到 10 秒"), strings.Index(withEnt, "配置为 30 秒"); iOld >= 0 && iNew > iOld {
		t.Errorf("newer decision should outrank superseded old fact:\n%s", withEnt)
	}
	for _, weak := range []string{"和 self 合作", "占位同事甲 和 占位同事乙 合作", "审批旧工单"} {
		if strings.Contains(withEnt, weak) {
			t.Errorf("weak/stale relation triple %q leaked into v0.5 recall:\n%s", weak, withEnt)
		}
	}

	// entities=false (recall-noent) ablates Focus person dual-channel & skeleton while keeping ledger rules.
	noEnt := idx.recallTwoLayerWithV05(st, ov, f, "2026-11-15", sit, mems["resident"], 2048, false, v05)
	if !strings.Contains(noEnt, "核对上游配额与回滚快照") {
		t.Errorf("recall-noent should keep non-standing ledger rule:\n%s", noEnt)
	}
	if strings.Contains(noEnt, "人物画像（占位同事甲）") || strings.Contains(noEnt, "[实体骨架]") {
		t.Errorf("recall-noent must ablate person portraits and entity skeleton:\n%s", noEnt)
	}
}

// TestHardEvalV05LegacyCompatibilityAndHelpers verifies zero regression when v0.5 flags are omitted,
// CLI flag defaults for -include-people-portraits, file/dir loading, and collabTable v0.5 header reporting.
func TestHardEvalV05LegacyCompatibilityAndHelpers(t *testing.T) {
	st, ov, ls, pt := makeSyntheticV05Fixtures()
	f := heFilter{leak: map[string]bool{}, units: map[string]bool{}}

	// Zero heV05Options produces byte-identical output to legacy helpers.
	legacyMems := heMemories(st, ov, nil, f, "2026-11-15", 4096)
	v05EmptyMems := heMemoriesWithV05(st, ov, nil, f, "2026-11-15", 4096, heV05Options{})
	if legacyMems["resident"] != v05EmptyMems["resident"] {
		t.Fatalf("empty heV05Options diverged from legacy heMemories:\nlegacy=%q\nv05=%q", legacyMems["resident"], v05EmptyMems["resident"])
	}
	legacyPage := collabHubPage1(st, ov, f, "2026-11-15", 4096)
	v05EmptyPage := collabHubPage1WithV05(st, ov, f, "2026-11-15", 4096, heV05Options{})
	if len(legacyPage) != len(v05EmptyPage) {
		t.Fatalf("empty heV05Options diverged from legacy collabHubPage1: %d vs %d", len(legacyPage), len(v05EmptyPage))
	}
	idx := collabNames(st)
	sit := "示例服务需要检查极光缓存配置。"
	if idx.recallTwoLayer(st, ov, f, "2026-11-15", sit, legacyMems["resident"], 2048, true) !=
		idx.recallTwoLayerWithV05(st, ov, f, "2026-11-15", sit, legacyMems["resident"], 2048, true, heV05Options{}) {
		t.Fatal("empty heV05Options diverged from legacy recallTwoLayer")
	}

	// Flag default resolution: false when no v0.5 flags, true when -ledger/-portrait set, explicit override respected.
	checkFlag := func(args []string, want bool) {
		t.Helper()
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		lp := fs.String("ledger", "", "")
		pp := fs.String("portrait", "", "")
		inc := fs.Bool("include-people-portraits", false, "")
		if err := fs.Parse(args); err != nil {
			t.Fatal(err)
		}
		if got := parseIncludePeopleFlag(fs, *inc, *lp, *pp); got != want {
			t.Errorf("parseIncludePeopleFlag(%v) = %v, want %v", args, got, want)
		}
	}
	checkFlag(nil, false)
	checkFlag([]string{"-ledger", "ledger-state.json"}, true)
	checkFlag([]string{"-portrait", "portrait.json"}, true)
	checkFlag([]string{"-ledger", "ledger-state.json", "-include-people-portraits=false"}, false)
	checkFlag([]string{"-include-people-portraits=true"}, true)

	// File and directory loading round-trip.
	dir := t.TempDir()
	ledBytes, _ := json.Marshal(ls)
	ptBytes, _ := json.Marshal(pt)
	ledFile := filepath.Join(dir, ledger.File)
	ptFile := filepath.Join(dir, portrait.FileName)
	if err := os.WriteFile(ledFile, ledBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ptFile, ptBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{ledFile, dir} {
		loaded, err := loadLedgerFile(p)
		if err != nil || loaded == nil || len(loaded.Rules) != len(ls.Rules) {
			t.Fatalf("loadLedgerFile(%q) failed: err=%v loaded=%v", p, err, loaded)
		}
	}
	for _, p := range []string{ptFile, dir} {
		loaded, err := loadPortraitFile(p)
		if err != nil || loaded == nil || loaded.Mode != portrait.ModeModel {
			t.Fatalf("loadPortraitFile(%q) failed: err=%v loaded=%v", p, err, loaded)
		}
	}

	// collabTable prints v0.5 summary header only when V05 != nil.
	baseRes := collabResult{
		Model: "m", Judge: "j", N: 1, Repeats: 1,
		Score:  map[string]map[string]map[string]float64{"16384": {"resident": {"avoided": 1}}},
		Bytes:  map[string]map[string]int{"16384": {"resident": 12000}},
		PerInc: map[string]map[string]map[string]float64{"16384": {"resident": {"i1": 1}}},
	}
	if md := collabTable(baseRes, []string{"resident"}); strings.Contains(md, "v0.5 inputs:") {
		t.Errorf("legacy collabTable unexpectedly printed v0.5 header:\n%s", md)
	}
	v05 := heV05Options{Ledger: ls, Portrait: pt, IncludePeoplePortraits: true, SourceState: st}
	baseRes.V05 = computeCollabV05Summary(st, ov, nil, map[string][]collabIncident{"2026-11-15": {{ID: "i1", Day: "2026-11-15"}}}, []string{"2026-11-15"}, v05)
	mdV05 := collabTable(baseRes, []string{"resident"})
	for _, want := range []string{"v0.5 inputs:", "ledger=true", "portrait=true (mode=model", "people_portraits=true"} {
		if !strings.Contains(mdV05, want) {
			t.Errorf("v0.5 collabTable missing %q:\n%s", want, mdV05)
		}
	}
}
