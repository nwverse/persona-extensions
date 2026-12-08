package curate

import (
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/kbsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/relay"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/schema"
	srcs "github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/sources"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/triage"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/verify"
)

func TestPrecleanUnitsStripsBoilerplateAndMultiSessionTemplates(t *testing.T) {
	tplLine := "请严格按照占位派活模板执行，完成后汇报结果和验证命令。"
	units := []Unit{
		{
			Ref: "agents/m1/s1", Entity: srcs.KindAgents, Day: "2026-11-20",
			Lines: []norm.Line{
				{N: 1, Speaker: srcs.SpeakerPersona, Body: "<persona-context>背景</persona-context>\nKeep hub credentials private."},
				{N: 2, Speaker: srcs.SpeakerPersona, Body: tplLine},
				{N: 3, Speaker: norm.Me, Body: "这次先只改占位模块的超时参数"},
			},
		},
		{
			Ref: "agents/m1/s2", Entity: srcs.KindAgents, Day: "2026-11-20",
			Lines: []norm.Line{
				{N: 1, Speaker: srcs.SpeakerPersona, Body: tplLine},
			},
		},
		{
			Ref: "agents/m1/s3", Entity: srcs.KindAgents, Day: "2026-11-20",
			Lines: []norm.Line{
				{N: 1, Speaker: norm.Me, Body: tplLine},
				{N: 2, Speaker: norm.Me, Body: relay.RelayedMark + "别动线上配置，先跑单测"},
			},
		},
		{
			Ref: "chats/persona-c1", Entity: "chats", Day: "2026-11-20",
			Lines: []norm.Line{
				{N: 1, Speaker: norm.Me, Body: "主对话里的占位要求"},
			},
		},
	}

	got, stats := PrecleanUnits(units, nil)
	if stats.BoilerplateLines != 1 {
		t.Errorf("BoilerplateLines = %d, want 1", stats.BoilerplateLines)
	}
	if stats.TemplateLines != 3 {
		t.Errorf("TemplateLines = %d, want 3", stats.TemplateLines)
	}
	if stats.S3UnitsDropped != 1 {
		t.Errorf("S3UnitsDropped = %d, want 1 (s2 became empty)", stats.S3UnitsDropped)
	}
	if len(got) != 3 {
		t.Fatalf("remaining units = %d, want 3", len(got))
	}
	if len(got[0].Lines) != 1 || got[0].Lines[0].Body != "这次先只改占位模块的超时参数" {
		t.Errorf("s1 lines = %+v", got[0].Lines)
	}
	if len(got[1].Lines) != 1 || got[1].Lines[0].Body != relay.RelayedMark+"别动线上配置，先跑单测" {
		t.Errorf("s3 lines = %+v", got[1].Lines)
	}
}

func TestS3ScopingAllowsToolsAndWhoSelfInteractionJudgementOnly(t *testing.T) {
	c := &Curator{Cfg: Config{Language: "zh-Hans"}}
	u := &Unit{
		Ref:    "agents/m1/s1",
		Entity: srcs.KindAgents,
		Meta:   kbsrc.Meta{Kind: "agent", Name: "agent-s1"},
		Day:    "2026-11-20",
		Lines: []norm.Line{
			{N: 1, Speaker: norm.Me, Body: "在占位项目里别自动合并，先给我看结果"},
			{N: 2, Speaker: srcs.SpeakerAgent, Body: "工具 host-a 跑构建需要先设置环境变量"},
		},
		Who: map[int]string{1: entry.WhoSelf},
	}
	w := &verify.Window{Chat: u.Ref, Day: u.Day, Kind: "agent", All: map[int]norm.Line{1: u.Lines[0], 2: u.Lines[1]}, Shown: map[int]bool{1: true, 2: true}}

	// Workflow, Persona, People are disallowed from S3.
	for _, facet := range []string{string(entry.Workflow), string(entry.Persona), string(entry.People)} {
		r := c.checkObservation(w, u, nil, triage.TierOwn, schema.Observation{
			Facet: facet, Text: "用户在占位项目里习惯先看结果", Domain: entry.Work, Confidence: "high",
			Choice: "先看结果", Evidence: []schema.Evidence{{N: 1, Quote: "先给我看结果"}},
			Impact: schema.ObsImpact{Moment: "dispatch", Action: "先汇报再合并", Object: "占位项目"},
		})
		if r.rej != obsFacetNotAllowed {
			t.Errorf("S3 facet %s: rej = %q, want %q", facet, r.rej, obsFacetNotAllowed)
		}
	}

	// Tools from agent report is allowed.
	rTool := c.checkObservation(w, u, nil, triage.TierOwn, schema.Observation{
		Facet: string(entry.Tools), Object: "host-a", Text: "在 host-a 上跑构建需要先设置环境变量",
		Domain: entry.Work, Confidence: "high", Evidence: []schema.Evidence{{N: 2, Quote: "工具 host-a 跑构建需要先设置环境变量"}},
		Impact: schema.ObsImpact{Moment: "use_object", Action: "构建前设置环境变量", Object: "host-a"},
	})
	if rTool.rej != "" {
		t.Errorf("S3 tools rejected: %q", rTool.rej)
	}

	// Interaction from WhoSelf is allowed.
	rInt := c.checkObservation(w, u, nil, triage.TierOwn, schema.Observation{
		Facet: string(entry.Interaction), Text: "在占位项目里不要自动合并，先给用户看结果",
		Situation: "占位项目改动完成", Choice: "先给用户看结果再合并", Domain: entry.Work, Confidence: "high",
		Evidence: []schema.Evidence{{N: 1, Quote: "在占位项目里别自动合并，先给我看结果"}},
		Impact:   schema.ObsImpact{Moment: "dispatch", Action: "合并前先汇报结果", Object: "占位项目"},
	})
	if rInt.rej != "" {
		t.Errorf("S3 WhoSelf interaction rejected: %q", rInt.rej)
	}

	// Interaction from agent line (not WhoSelf) is rejected.
	rAgentInt := c.checkObservation(w, u, nil, triage.TierOwn, schema.Observation{
		Facet: string(entry.Interaction), Text: "在 host-a 上构建前设置环境变量",
		Situation: "构建", Choice: "先设置环境变量", Domain: entry.Work, Confidence: "high",
		Evidence: []schema.Evidence{{N: 2, Quote: "工具 host-a 跑构建需要先设置环境变量"}},
		Impact:   schema.ObsImpact{Moment: "dispatch", Action: "先设置环境变量", Object: "host-a"},
	})
	if rAgentInt.rej == "" {
		t.Errorf("S3 non-WhoSelf interaction should be rejected")
	}

	_ = store.State{}
}

func TestPrecleanStripsCronAndScheduledPrompts(t *testing.T) {
	units := []Unit{
		{
			Ref: "chats/persona-cron-1", Entity: "chats", Day: "2026-11-20",
			Meta: kbsrc.Meta{Kind: "scheduled", Name: "每日用量导出"},
			Lines: []norm.Line{
				{N: 1, Speaker: norm.Me, Body: "每日导出用量数据：先采集再校验，把摘要文本发给用户"},
			},
		},
		{
			Ref: "chats/persona-mixed", Entity: "chats", Day: "2026-11-20",
			Meta: kbsrc.Meta{Kind: "assistant", Name: "主对话"},
			Lines: []norm.Line{
				{N: 1, Speaker: norm.Me, Body: "每日导出用量数据：先采集再校验，把摘要文本发给用户"},
				{N: 2, Speaker: norm.Me, Body: "0 8 * * * 执行定时巡检脚本，无异常则静默"},
				{N: 3, Speaker: norm.Me, Body: "帮我把这篇设计文档的摘要发给我看看"},
			},
		},
		{
			Ref: "agents/m1/s-cron", Entity: srcs.KindAgents, Day: "2026-11-20",
			Lines: []norm.Line{
				{N: 1, Speaker: srcs.SpeakerPersona, Body: "定时任务触发：批量巡检全部仓库并把结果推送给用户"},
			},
		},
	}

	got, stats := PrecleanUnits(units, nil)
	if stats.CronUnitsDropped != 2 {
		t.Errorf("CronUnitsDropped = %d, want 2", stats.CronUnitsDropped)
	}
	if stats.CronLines != 4 {
		t.Errorf("CronLines = %d, want 4", stats.CronLines)
	}
	if len(got) != 1 || got[0].Ref != "chats/persona-mixed" {
		t.Fatalf("remaining units = %+v, want only chats/persona-mixed", got)
	}
	if len(got[0].Lines) != 1 || got[0].Lines[0].Body != "帮我把这篇设计文档的摘要发给我看看" {
		t.Errorf("human line should survive cron preclean: %+v", got[0].Lines)
	}
}

func TestS3S4AuthorityAndCronObserveGates(t *testing.T) {
	c, _ := newCurator(t, nil, "shadow")
	// 1. S3 AI supervisor self-description must be rejected from persona.
	uS3 := &Unit{
		Ref: "agents/m1/sup-1", Entity: srcs.KindAgents,
		Meta: kbsrc.Meta{Kind: "agent", Name: "supervisor-session"}, Day: "2026-11-20",
		Lines: []norm.Line{
			{N: 1, Speaker: srcs.SpeakerAgent, Body: "我担任占位平台主管和网关统筹，负责派活与验收。"},
			{N: 2, Speaker: norm.Me, Body: "我看看当前架构方案"},
			{N: 3, Speaker: norm.Me, Body: "别再把运维脚本写进全局规范，改放到工具手册里"},
			{N: 4, Speaker: norm.Me, Body: relay.RelayedMark + "别再把运维脚本写进全局规范"},
		},
		Who: map[int]string{2: entry.WhoSelf, 3: entry.WhoSelf, 4: entry.WhoSelf},
	}
	wS3 := &verify.Window{
		Chat: uS3.Ref, Day: uS3.Day, Kind: "agent",
		All:   map[int]norm.Line{1: uS3.Lines[0], 2: uS3.Lines[1], 3: uS3.Lines[2], 4: uS3.Lines[3]},
		Shown: map[int]bool{1: true, 2: true, 3: true, 4: true},
	}
	rSup := c.checkObservation(wS3, uS3, nil, triage.TierOwn, schema.Observation{
		Facet: string(entry.Persona), Type: "role", Text: "用户担任占位平台主管与网关统筹",
		Domain: entry.Work, Confidence: "high",
		Evidence: []schema.Evidence{{N: 1, Quote: "担任占位平台主管和网关统筹"}},
		Impact:   schema.ObsImpact{Moment: "every_turn", Action: "以平台主管视角汇报"},
	})
	if rSup.rej != obsFacetNotAllowed {
		t.Errorf("S3 supervisor self-description to persona: rej = %q, want %q", rSup.rej, obsFacetNotAllowed)
	}

	// 2. S3 ordinary judgement (not direct user correction) is rejected; direct WhoSelf correction is allowed.
	rOrdJ := c.checkObservation(wS3, uS3, nil, triage.TierOwn, schema.Observation{
		Facet: string(entry.Judgement), Type: "review", Text: "用户倾向先看架构方案",
		Situation: "新需求评审", Choice: "先看架构方案", Domain: entry.Work, Confidence: "high",
		Evidence: []schema.Evidence{{N: 2, Quote: "我看看当前架构方案"}},
		Impact:   schema.ObsImpact{Moment: "ask_user", Action: "先给架构方案"},
	})
	if rOrdJ.rej != obsFacetNotAllowed {
		t.Errorf("S3 non-correction judgement: rej = %q, want %q", rOrdJ.rej, obsFacetNotAllowed)
	}
	rRelayedJ := c.checkObservation(wS3, uS3, nil, triage.TierOwn, schema.Observation{
		Facet: string(entry.Judgement), Type: "correction", Text: "运维脚本放到工具手册里而不是全局规范",
		Situation: "沉淀运维脚本", Choice: "放到工具手册里", Rejected: "写进全局规范", Domain: entry.Work, Confidence: "high",
		Evidence: []schema.Evidence{{N: 4, Quote: "别再把运维脚本写进全局规范"}},
		Impact:   schema.ObsImpact{Moment: "dispatch", Action: "按手册分流", Object: "运维脚本"},
	})
	if rRelayedJ.rej != obsFacetNotAllowed {
		t.Errorf("S3 relayed judgement must be rejected: rej = %q, want %q", rRelayedJ.rej, obsFacetNotAllowed)
	}
	rCorrJ := c.checkObservation(wS3, uS3, nil, triage.TierOwn, schema.Observation{
		Facet: string(entry.Judgement), Type: "correction", Text: "运维脚本放到工具手册里而不是全局规范",
		Situation: "沉淀运维脚本", Choice: "放到工具手册里", Rejected: "写进全局规范", Domain: entry.Work, Confidence: "high",
		Evidence: []schema.Evidence{{N: 3, Quote: "别再把运维脚本写进全局规范，改放到工具手册里"}},
		Impact:   schema.ObsImpact{Moment: "dispatch", Action: "按手册分流", Object: "运维脚本"},
	})
	if rCorrJ.rej != "" {
		t.Errorf("S3 direct WhoSelf correction judgement should pass, got rej=%q", rCorrJ.rej)
	}

	// 3. Cron export script is blocked from writing workflow even if checkObservation is called directly.
	uCron := &Unit{
		Ref: "chats/persona-export", Entity: "chats",
		Meta: kbsrc.Meta{Kind: "assistant", Name: "用量导出"}, Day: "2026-11-20",
		Lines: []norm.Line{
			{N: 1, Speaker: norm.Me, Body: "每日导出用量数据：先采集再校验，把摘要文本发给用户"},
		},
		Who: map[int]string{1: entry.WhoSelf},
	}
	wCron := &verify.Window{Chat: uCron.Ref, Day: uCron.Day, Kind: "assistant", All: map[int]norm.Line{1: uCron.Lines[0]}, Shown: map[int]bool{1: true}}
	rCron := c.checkObservation(wCron, uCron, nil, triage.TierOwn, schema.Observation{
		Facet: string(entry.Workflow), Type: "export", Text: "每日导出用量数据先采集再校验并把摘要发给用户",
		Situation: "每日用量导出", Choice: "先采集再校验把摘要发给用户", Domain: entry.Work, Confidence: "high",
		Evidence: []schema.Evidence{{N: 1, Quote: "每日导出用量数据：先采集再校验，把摘要文本发给用户"}},
		Impact:   schema.ObsImpact{Moment: "task_start", Action: "按采集校验流程执行", Object: "用量导出"},
	})
	if rCron.rej != obsCronPrompt {
		t.Errorf("cron script to workflow: rej = %q, want %q", rCron.rej, obsCronPrompt)
	}

	// 4. Curator.Observe hard guard rejects pure S3/S4 entries for persona and workflow.
	c.St.Lock()
	defer c.St.Unlock()
	if id := c.Observe(&entry.Entry{
		Facet: entry.Persona, Text: "用户担任平台主管",
		Evidence: []entry.Evidence{{Source: entry.SrcAgent, Ref: "agents/m1/s1", Day: "2026-11-20", Quote: "担任平台主管"}},
	}, "test"); id != "" {
		t.Errorf("Observe accepted S3-only persona entry: %q", id)
	}
	if id := c.Observe(&entry.Entry{
		Facet: entry.Workflow, Text: "自动化巡检步骤",
		Evidence: []entry.Evidence{{Source: entry.SrcTools, Ref: "segments/s1", Day: "2026-11-20", Quote: "先采集再校验"}},
	}, "test"); id != "" {
		t.Errorf("Observe accepted S4-only workflow entry: %q", id)
	}
}

// v0.5 §1.2–1.3 & §7.2 item 1: S3 authority stratification via SessionClass + entry.IsUntrustedAgentOnly.
func TestV05S3AuthorityStratificationAndMetaDevIsolation(t *testing.T) {
	c, _ := newCurator(t, nil, "shadow")

	// 1. SessionDirectHuman S3 session (interactive reflection, no ByPersona, no file edits/builds):
	// allows direct user self-statements/corrections into Persona/Workflow/Judgement, while blocking Agent's own words.
	uDirect := &Unit{
		Ref:    "agents/m1/s-reflect",
		Entity: srcs.KindAgents,
		Meta:   kbsrc.Meta{Kind: "agent", Name: "reflection-chat", Tags: []string{"workspace:notes-hub"}},
		Day:    "2026-11-20",
		Lines: []norm.Line{
			{N: 1, Speaker: norm.Me, Body: "我最近正在把自己的角色从纯执行者往管理者方向补齐，评审方案时总是先追问依据和覆盖面。"},
			{N: 2, Speaker: srcs.SpeakerAgent, Body: "我担任占位系统的全权统筹主管，负责调度各模块任务。"},
			{N: 3, Speaker: norm.Me, Body: "做重要方案评审时，我会先要求拿出原始证据与反例，而不是直接采纳表面结论。"},
		},
		Who: map[int]string{1: entry.WhoSelf, 3: entry.WhoSelf},
	}
	if cls := ClassifyUnitSession(*uDirect, nil); cls != entry.SessionDirectHuman {
		t.Fatalf("uDirect SessionClass = %q, want %q", cls, entry.SessionDirectHuman)
	}
	wDirect := &verify.Window{
		Chat:  uDirect.Ref,
		Day:   uDirect.Day,
		Kind:  "agent",
		All:   map[int]norm.Line{1: uDirect.Lines[0], 2: uDirect.Lines[1], 3: uDirect.Lines[2]},
		Shown: map[int]bool{1: true, 2: true, 3: true},
	}

	rPersona := c.checkObservation(wDirect, uDirect, nil, triage.TierOwn, schema.Observation{
		Facet: string(entry.Persona), Type: "role", Text: "用户正在把自身角色从执行者往管理者方向补齐",
		Domain: entry.Work, Confidence: "high",
		Evidence: []schema.Evidence{{N: 1, Quote: "把自己的角色从纯执行者往管理者方向补齐"}},
		Impact:   schema.ObsImpact{Moment: "every_turn", Action: "汇报和建议方案时兼顾管理者视角"},
	})
	if rPersona.rej != "" || rPersona.e == nil {
		t.Fatalf("SessionDirectHuman S3 Persona should pass, got rej=%q", rPersona.rej)
	}
	if len(rPersona.e.Evidence) != 1 || rPersona.e.Evidence[0].SessionClass != entry.SessionDirectHuman ||
		rPersona.e.Evidence[0].Authority != entry.AuthDirectSelfStatement || rPersona.e.Evidence[0].Workspace != "notes-hub" {
		t.Errorf("SessionDirectHuman Persona evidence provenance mismatch: %+v", rPersona.e.Evidence)
	}
	if entry.IsUntrustedAgentOnly(rPersona.e) {
		t.Error("SessionDirectHuman Persona entry must NOT be flagged IsUntrustedAgentOnly")
	}

	rWorkflow := c.checkObservation(wDirect, uDirect, nil, triage.TierOwn, schema.Observation{
		Facet: string(entry.Workflow), Type: "review", Text: "评审重要方案时先要求拿出原始证据与反例再做判断",
		Situation: "评审重要方案", Choice: "先要求拿出原始证据与反例再判断", Domain: entry.Work, Confidence: "high",
		Evidence: []schema.Evidence{{N: 3, Quote: "先要求拿出原始证据与反例，而不是直接采纳表面结论"}},
		Impact:   schema.ObsImpact{Moment: "task_start", Action: "提交方案评审前附原始证据和反例", Object: "方案评审"},
	})
	if rWorkflow.rej != "" || rWorkflow.e == nil {
		t.Fatalf("SessionDirectHuman S3 Workflow should pass, got rej=%q", rWorkflow.rej)
	}

	rJudge := c.checkObservation(wDirect, uDirect, nil, triage.TierOwn, schema.Observation{
		Facet: string(entry.Judgement), Type: "review", Text: "评审方案时优先追问依据与反例，而不是直接采纳结论",
		Situation: "收到结论性方案", Choice: "先追问原始证据与反例", Rejected: "直接采纳表面结论", Domain: entry.Work, Confidence: "high",
		Evidence: []schema.Evidence{{N: 3, Quote: "先要求拿出原始证据与反例，而不是直接采纳表面结论"}},
		Impact:   schema.ObsImpact{Moment: "ask_user", Action: "给结论前先列出依据与潜在反例"},
	})
	if rJudge.rej != "" || rJudge.e == nil {
		t.Fatalf("SessionDirectHuman S3 Judgement should pass, got rej=%q", rJudge.rej)
	}

	// Agent's own hallucinated role line in SessionDirectHuman is still rejected from Persona.
	rAgentRole := c.checkObservation(wDirect, uDirect, nil, triage.TierOwn, schema.Observation{
		Facet: string(entry.Persona), Type: "role", Text: "用户担任占位系统全权统筹主管",
		Domain: entry.Work, Confidence: "high",
		Evidence: []schema.Evidence{{N: 2, Quote: "担任占位系统的全权统筹主管"}},
		Impact:   schema.ObsImpact{Moment: "every_turn", Action: "以系统主管身份汇报"},
	})
	if rAgentRole.rej == "" {
		t.Error("Agent line in SessionDirectHuman must never write Persona")
	}

	// Observe() accepts SessionDirectHuman S3 entries cleanly.
	c.St.Lock()
	if id := c.Observe(rPersona.e, "test"); id == "" {
		t.Error("Observe must accept SessionDirectHuman S3 Persona entry")
	}
	if id := c.Observe(rWorkflow.e, "test"); id == "" {
		t.Error("Observe must accept SessionDirectHuman S3 Workflow entry")
	}
	if id := c.Observe(rJudge.e, "test"); id == "" {
		t.Error("Observe must accept SessionDirectHuman S3 Judgement entry")
	}
	c.St.Unlock()

	// 2. SessionDispatchedTask (ByPersona) 100% blocks supervisor hallucination into Persona/Workflow/Judgement.
	uDisp := &Unit{
		Ref:    "agents/m1/s-dispatched",
		Entity: srcs.KindAgents,
		Meta:   kbsrc.Meta{Kind: "agent", Name: "task-worker", Tags: []string{"by_persona"}},
		Day:    "2026-11-20",
		Lines: []norm.Line{
			{N: 1, Speaker: srcs.SpeakerPersona, Body: "执行派发任务并调用 report_to_supervisor 汇报"},
			{N: 2, Speaker: norm.Me, Body: "我负责平台架构与研发推进，别再跳过校验直接提交"},
		},
		Who: map[int]string{2: entry.WhoSelf},
	}
	if cls := ClassifyUnitSession(*uDisp, nil); cls != entry.SessionDispatchedTask {
		t.Fatalf("uDisp SessionClass = %q, want %q", cls, entry.SessionDispatchedTask)
	}
	wDisp := &verify.Window{Chat: uDisp.Ref, Day: uDisp.Day, Kind: "agent", All: map[int]norm.Line{1: uDisp.Lines[0], 2: uDisp.Lines[1]}, Shown: map[int]bool{1: true, 2: true}}
	for _, facet := range []string{string(entry.Persona), string(entry.Workflow), string(entry.Judgement)} {
		r := c.checkObservation(wDisp, uDisp, nil, triage.TierOwn, schema.Observation{
			Facet: facet, Type: "role", Text: "用户负责平台架构与研发推进", Situation: "开发", Choice: "先校验再提交",
			Domain: entry.Work, Confidence: "high",
			Evidence: []schema.Evidence{{N: 2, Quote: "我负责平台架构与研发推进"}},
			Impact:   schema.ObsImpact{Moment: "dispatch", Action: "提交前先做校验", Object: "平台研发"},
		})
		if r.rej != obsFacetNotAllowed {
			t.Errorf("SessionDispatchedTask facet %s: rej = %q, want %q", facet, r.rej, obsFacetNotAllowed)
		}
	}
	// Direct non-relayed user correction in SessionDispatchedTask is still allowed into Interaction.
	rDispInt := c.checkObservation(wDisp, uDisp, nil, triage.TierOwn, schema.Observation{
		Facet: string(entry.Interaction), Type: "correction", Text: "不要跳过校验直接提交代码",
		Situation: "准备提交改动", Choice: "先完成校验再提交", Rejected: "跳过校验直接提交",
		Domain: entry.Work, Confidence: "high",
		Evidence: []schema.Evidence{{N: 2, Quote: "别再跳过校验直接提交"}},
		Impact:   schema.ObsImpact{Moment: "dispatch", Action: "提交前必须完成校验", Object: "代码提交"},
	})
	if rDispInt.rej != "" {
		t.Errorf("SessionDispatchedTask direct correction into Interaction should pass, got %q", rDispInt.rej)
	}

	// 3. SessionMetaDev (editing prompts/SKILL.md with >=3 tool calls) blocks software-spec bleed.
	uMeta := &Unit{
		Ref:    "agents/m1/s-metadev",
		Entity: srcs.KindAgents,
		Meta:   kbsrc.Meta{Kind: "agent", Name: "extension-dev"},
		Day:    "2026-11-20",
		Lines: []norm.Line{
			{N: 1, Speaker: norm.Me, Body: "修改 prompts/daily.md 和 persona-extension.json，让 agent 用 send_message 汇报进度"},
			{N: 2, Speaker: srcs.SpeakerWork, Body: "5 次工具调用（Edit、Read），改了 prompts/daily.md、persona-extension.json [seq 2-8]"},
			{N: 3, Speaker: norm.Me, Body: "别再在 prompts/daily.md 里漏掉 schema 字段了"},
		},
		Who: map[int]string{1: entry.WhoSelf, 3: entry.WhoSelf},
	}
	if cls := ClassifyUnitSession(*uMeta, nil); cls != entry.SessionMetaDev {
		t.Fatalf("uMeta SessionClass = %q, want %q", cls, entry.SessionMetaDev)
	}
	wMeta := &verify.Window{Chat: uMeta.Ref, Day: uMeta.Day, Kind: "agent", All: map[int]norm.Line{1: uMeta.Lines[0], 2: uMeta.Lines[1], 3: uMeta.Lines[2]}, Shown: map[int]bool{1: true, 2: true, 3: true}}
	rMetaWf := c.checkObservation(wMeta, uMeta, nil, triage.TierOwn, schema.Observation{
		Facet: string(entry.Workflow), Type: "report", Text: "使用 send_message 汇报进度",
		Situation: "任务汇报", Choice: "调用 send_message 汇报", Domain: entry.Work, Confidence: "high",
		Evidence: []schema.Evidence{{N: 1, Quote: "用 send_message 汇报进度"}},
		Impact:   schema.ObsImpact{Moment: "report", Action: "调用 send_message 汇报进度"},
	})
	if rMetaWf.rej != obsFacetNotAllowed {
		t.Errorf("SessionMetaDev software spec to Workflow: rej = %q, want %q", rMetaWf.rej, obsFacetNotAllowed)
	}
	rMetaSpecInt := c.checkObservation(wMeta, uMeta, nil, triage.TierOwn, schema.Observation{
		Facet: string(entry.Interaction), Type: "correction", Text: "修改 prompts/daily.md 时不能漏掉 schema 字段",
		Situation: "修改 prompts/daily.md", Choice: "同步检查 schema 字段", Domain: entry.Work, Confidence: "high",
		Evidence: []schema.Evidence{{N: 3, Quote: "别再在 prompts/daily.md 里漏掉 schema 字段了"}},
		Impact:   schema.ObsImpact{Moment: "dispatch", Action: "同步检查 schema 字段", Object: "prompts"},
	})
	if rMetaSpecInt.rej != obsFacetNotAllowed {
		t.Errorf("SessionMetaDev software spec to Interaction: rej = %q, want %q", rMetaSpecInt.rej, obsFacetNotAllowed)
	}
	// Explicit daily/20 is_software_spec=true is dropped from non-Tools facets even in direct_human sessions.
	rSpecFlag := c.checkObservation(wDirect, uDirect, nil, triage.TierOwn, schema.Observation{
		Facet: string(entry.Workflow), Type: "spec", Text: "系统任务流按配置模板调度",
		Situation: "任务调度", Choice: "按模板调度", Domain: entry.Work, Confidence: "high",
		IsSoftwareSpec: true,
		Evidence:       []schema.Evidence{{N: 1, Quote: "把自己的角色从纯执行者往管理者方向补齐"}},
		Impact:         schema.ObsImpact{Moment: "dispatch", Action: "按模板执行", Object: "系统"},
	})
	if rSpecFlag.rej != obsFacetNotAllowed {
		t.Errorf("is_software_spec=true should be rejected with %q, got %q", obsFacetNotAllowed, rSpecFlag.rej)
	}

	// Observe() directly rejects SessionDispatchedTask and SessionMetaDev for Persona/Workflow/Judgement.
	c.St.Lock()
	defer c.St.Unlock()
	if id := c.Observe(&entry.Entry{
		Facet: entry.Persona, Text: "用户担任占位主管",
		Evidence: []entry.Evidence{{Source: entry.SrcAgent, SessionClass: entry.SessionDispatchedTask, Authority: entry.AuthDirectSelfStatement, Who: entry.WhoSelf, Role: "user", Quote: "占位主管"}},
	}, "test"); id != "" {
		t.Errorf("Observe must reject SessionDispatchedTask Persona, got %q", id)
	}
	if id := c.Observe(&entry.Entry{
		Facet: entry.Workflow, Text: "调用 send_message 同步规格",
		Evidence: []entry.Evidence{{Source: entry.SrcAgent, SessionClass: entry.SessionMetaDev, Authority: entry.AuthDirectSelfStatement, Who: entry.WhoSelf, Role: "user", Quote: "send_message"}},
	}, "test"); id != "" {
		t.Errorf("Observe must reject SessionMetaDev Workflow, got %q", id)
	}
}

// v0.5 §1.3 & audit P0-3: PrecleanUnits strips supervisor conversation_send forwarding templates and patrol prompts.
func TestPrecleanStripsSupervisorForwardTemplates(t *testing.T) {
	units := []Unit{
		{
			Ref: "chats/persona-sup-1", Entity: "chats", Day: "2026-11-29",
			Meta: kbsrc.Meta{Kind: "assistant", Name: "业务主管"},
			Lines: []norm.Line{
				{N: 1, Speaker: norm.Me, Body: "[conversation_send] 来自研发主管转发：请同步最新构建状态"},
				{N: 2, Speaker: norm.Me, Body: "【定时巡检】每小时检查服务连通性并汇总"},
				{N: 3, Speaker: norm.Me, Body: "这个方案先按两个阶段拆开推进，第一步只改接口层"},
			},
		},
	}
	got, stats := PrecleanUnits(units, nil)
	if stats.SupervisorForwardLines != 2 {
		t.Errorf("SupervisorForwardLines = %d, want 2", stats.SupervisorForwardLines)
	}
	if len(got) != 1 || len(got[0].Lines) != 1 || got[0].Lines[0].N != 3 {
		t.Fatalf("expected only direct human line to survive: %+v", got)
	}
}

// v0.5 §2.5: observe.go overrides false non-work modelCat labels (fiction relationships, wearable API health)
// and exempts pure GuardrailExempt entries from sensitive categorization.
func TestObserveV05SensitivityOverridesAndGuardrailExempt(t *testing.T) {
	if cats, ok := categoriesForFacet(entry.Persona, entry.SensFamily, "动漫角色设定：主角身高 178cm，设定中母亲早逝"); !ok || len(cats) != 0 {
		t.Errorf("fictional character modelCat=family should be cleared, got %v (ok=%v)", cats, ok)
	}
	if cats, ok := categoriesForFacet(entry.World, entry.CatHealth, "健康设备同步脚本拉取心率时触发 API 配额限流接口报错"); !ok || len(cats) != 0 {
		t.Errorf("health-device API quota modelCat=health should be cleared, got %v (ok=%v)", cats, ok)
	}
	if cats, ok := categoriesForFacet(entry.Persona, entry.CatHealth, "用户业余喜欢研究古籍排盘工具"); !ok || len(cats) != 0 {
		t.Errorf("non-medical cultural hobby modelCat=health should be cleared, got %v (ok=%v)", cats, ok)
	}
	if cats, ok := categoriesForFacet(entry.Persona, entry.CatHealth, "用户近期失眠且体检占位健康事项异常"); !ok || len(cats) != 1 || cats[0] != entry.CatHealth {
		t.Errorf("genuine health payload should stay health, got %v (ok=%v)", cats, ok)
	}

	c, _ := newCurator(t, nil, "shadow")
	u := &Unit{
		Ref: "chats/persona-1", Entity: "chats", Day: "2026-11-29",
		Meta: kbsrc.Meta{Kind: "assistant", Name: "主对话", Space: "health"},
		Lines: []norm.Line{
			{N: 1, Speaker: norm.Me, Body: "记住以后讨论工作分歧时不要把理性追问误读成焦虑或不满"},
		},
		Who: map[int]string{1: entry.WhoSelf},
	}
	w := &verify.Window{Chat: u.Ref, Day: u.Day, Kind: "assistant", All: map[int]norm.Line{1: u.Lines[0]}, Shown: map[int]bool{1: true}}
	r := c.checkObservation(w, u, nil, triage.TierOwn, schema.Observation{
		Facet: string(entry.Interaction), Type: entry.LedgerKindGuardrail,
		Text:      "讨论工作分歧时不要把用户的理性追问误读为焦虑或不满",
		Situation: "工作分歧讨论", Choice: "按事实回应，不臆测情绪",
		Domain: entry.Work, Sensitive: entry.SensEmotion, Confidence: "high", Durable: true,
		GuardrailExempt: true, LedgerRef: "lg-0123456789",
		Evidence: []schema.Evidence{{N: 1, Quote: "不要把理性追问误读成焦虑或不满"}},
		Impact:   schema.ObsImpact{Moment: "every_turn", Action: "面对追问直接给事实依据，不做情绪揣测"},
	})
	if r.rej != "" || r.e == nil {
		t.Fatalf("guardrail observation rejected: %q", r.rej)
	}
	if !r.e.GuardrailExempt || r.e.LedgerRef != "lg-0123456789" || r.e.IsSensitive() || r.e.OriginSpace != "" || r.e.Clock != entry.ClockGuardrail || r.e.MemoryClass != entry.ClassUniversalContract {
		t.Fatalf("guardrail entry should be exempt, general, linked to ledger_ref, ClockGuardrail, universal_contract: %+v", r.e)
	}

	// Script contamination check in wordingCheck rejects Cyrillic bleed in zh-Hans output.
	contaminated := "用户偏好按模块拆分不област并先验证核心路径"
	if rej := wordingCheck(map[string]*string{"text": &contaminated}, "zh-Hans", nil); rej != obsLanguage {
		t.Errorf("Cyrillic script contamination should fail wordingCheck with %q, got %q", obsLanguage, rej)
	}
}
