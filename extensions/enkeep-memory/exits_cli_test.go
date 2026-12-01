package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/overview"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func TestAuditOpsResidentReDefaultBehavior(t *testing.T) {
	t.Setenv(EnvAuditOpsTerms, "")
	re := activeAuditOpsResidentRe()
	if re != auditOpsResidentRe {
		t.Fatalf("expected default matcher to reuse base auditOpsResidentRe")
	}

	wantMatch := []string{
		"在 ci-host 上跑全量测试",
		"在 build-host 上执行编译与打包",
		"先到 dev-wsl 上验证 Linux 行为",
		"修改 prod-server 配置前先备份",
		"将任务派发到 runner-ci 节点",
		"检查 edge-node 日志",
		"先在 ops-box 上复现",
		"通过 staging-vm 验证迁移",
		"用 task_plan 分发并行任务",
		"排查 Cloudflare 路由配置",
		"检查 email-relay 投递队列",
		"herdr 会话异常时检查日志",
	}
	for _, text := range wantMatch {
		if !re.MatchString(text) {
			t.Errorf("default auditOpsResidentRe should match %q", text)
		}
	}

	wantNoMatch := []string{
		"事实断言先查原始记录，不凭记忆猜测",
		"执行语境直接推进到底，设计语境先对齐方案",
		"发布前先在 zephyr9 上核对摘要",
		"在内部构建机上核对交付物",
		"沟通汇报时先给核心结论再补充依据",
	}
	for _, text := range wantNoMatch {
		if re.MatchString(text) {
			t.Errorf("default auditOpsResidentRe must not match %q", text)
		}
	}
}

func TestAuditOpsResidentReCustomTermsExtension(t *testing.T) {
	t.Run("empty_and_blank_env_falls_back_to_base", func(t *testing.T) {
		t.Setenv(EnvAuditOpsTerms, " ,  , ")
		if got := activeAuditOpsResidentRe(" , "); got != auditOpsResidentRe {
			t.Fatalf("expected blank custom terms to fall back to base auditOpsResidentRe")
		}
	})

	t.Run("env_and_cli_terms_escape_and_preserve_defaults", func(t *testing.T) {
		t.Setenv(EnvAuditOpsTerms, "zephyr9, build.custom, 内部构建机, ZEPHYR9")
		re := activeAuditOpsResidentRe("box+1[0], custom-gate")

		wantMatch := []string{
			// Default generic ops patterns must continue working.
			"在 ci-host 上运行检查",
			"用 task_plan 派发任务",
			"检查 Cloudflare 证书",
			// Custom ASCII, dotted, regex-metacharacter, and CJK terms.
			"发布前先在 zephyr9 上核对摘要",
			"在 ZEPHYR9 上复跑一次",
			"同步制品到 build.custom 后通知",
			"在内部构建机上跑回归测试",
			"排查 box+1[0] 的内存占用",
			"通过 custom-gate 放行",
		}
		for _, text := range wantMatch {
			if !re.MatchString(text) {
				t.Errorf("extended auditOpsResidentRe should match %q", text)
			}
		}

		wantNoMatch := []string{
			// ASCII whole-word boundaries must prevent partial-token false positives.
			"检查 myzephyr9 的状态",
			"检查 zephyr90 的状态",
			// Regex metacharacters in custom terms must be escaped literally.
			"同步制品到 buildXcustom 后通知",
			// Ordinary collaboration principles stay clean.
			"沟通汇报时先给核心结论再补充依据",
		}
		for _, text := range wantNoMatch {
			if re.MatchString(text) {
				t.Errorf("extended auditOpsResidentRe must not match %q", text)
			}
		}
	})
}

func TestGenerateReviewBundleAuditOpsTermsIntegration(t *testing.T) {
	dir := t.TempDir()
	today := "2026-11-30"
	st := &store.State{
		ActiveDays: []string{today},
		Entries: map[string]*entry.Entry{
			"i-base": {
				ID: "i-base", Facet: entry.Interaction, Grain: entry.Action,
				Text: "事实断言先查原始记录，不凭记忆猜测", Origin: entry.SelfReport,
				Status: entry.Stable, Last: today, Count: 4,
			},
		},
	}
	rawState, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), rawState, 0o600); err != nil {
		t.Fatal(err)
	}

	ovH, err := overview.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := ovH.Update(func(s *overview.State) (bool, error) {
		// ProfileCore bypasses patternIsOpsRunbook diversion, so a leaked generic ops term stays in standing
		// and exercises the default auditOpsResidentRe detector.
		s.Patterns["ov:pc-default-ops"] = &overview.Pattern{
			ID: "ov:pc-default-ops", Facet: string(entry.Persona), Kind: overview.KindProfileCore,
			Lifecycle: overview.Core, Rooted: true,
			Text:        "默认习惯在 ci-host 上核对构建日志",
			EvidenceIDs: []string{"i-base"}, ScenesCount: 3, SourcesCount: 4, UniqueQuotes: 4,
			ActiveWeeks: []string{"2026-W46", "2026-W47"},
		}
		// Custom host name not in default ops patterns; only flagged when configured via env or CLI flag.
		s.Patterns["ov:c-custom-host"] = &overview.Pattern{
			ID: "ov:c-custom-host", Facet: string(entry.Interaction), Kind: overview.KindContract,
			Lifecycle: overview.Core, Hard: true, Polarity: overview.PolarityCheck,
			Text:        "发布前先在 zephyr9 上确认变更摘要",
			EvidenceIDs: []string{"i-base"}, ScenesCount: 3, SourcesCount: 5, UniqueQuotes: 4,
			ActiveWeeks: []string{"2026-W46", "2026-W47"},
		}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}

	// 1. Default run (empty env): only the generic ci-host pattern hits.
	t.Setenv(EnvAuditOpsTerms, "")
	sumDefault, err := GenerateReviewBundle(dir, filepath.Join(t.TempDir(), "default"), "zh-Hans", 4096, today)
	if err != nil {
		t.Fatalf("GenerateReviewBundle default: %v", err)
	}
	if sumDefault.ResidentOpsHits != 1 {
		t.Fatalf("default ResidentOpsHits = %d, want 1 (only generic ci-host)", sumDefault.ResidentOpsHits)
	}

	// 2. Env var extension: both generic ci-host and custom zephyr9 hit.
	t.Setenv(EnvAuditOpsTerms, "zephyr9, 内部构建机")
	sumEnv, err := GenerateReviewBundle(dir, filepath.Join(t.TempDir(), "env"), "zh-Hans", 4096, today)
	if err != nil {
		t.Fatalf("GenerateReviewBundle env: %v", err)
	}
	if sumEnv.ResidentOpsHits != 2 {
		t.Fatalf("env-extended ResidentOpsHits = %d, want 2 (generic ci-host + custom zephyr9)", sumEnv.ResidentOpsHits)
	}

	// 3. CLI flag extension (-audit-ops-terms) with empty env var: both hit in summary-v04.json.
	t.Setenv(EnvAuditOpsTerms, "")
	cliOut := filepath.Join(t.TempDir(), "cli")
	if err := reviewBundleCmd([]string{
		"-state", dir,
		"-out", cliOut,
		"-today", today,
		"-audit-ops-terms", "zephyr9",
	}); err != nil {
		t.Fatalf("reviewBundleCmd with -audit-ops-terms: %v", err)
	}
	rawSum, err := os.ReadFile(filepath.Join(cliOut, "summary-v04.json"))
	if err != nil {
		t.Fatalf("read summary-v04.json: %v", err)
	}
	var sumCLI ReviewBundleSummary
	if err := json.Unmarshal(rawSum, &sumCLI); err != nil {
		t.Fatalf("unmarshal summary-v04.json: %v", err)
	}
	if sumCLI.ResidentOpsHits != 2 {
		t.Fatalf("cli-extended ResidentOpsHits = %d, want 2", sumCLI.ResidentOpsHits)
	}
}
