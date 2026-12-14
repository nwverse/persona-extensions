package entry

import (
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/opsterms"
)

func TestClassifyOpsRunbookPrefilterDifferentialEquivalence(t *testing.T) {
	facets := []Facet{Interaction, Judgement, Workflow, Tools, Persona, World, People}

	textSamples := []struct {
		name string
		text string
	}{
		// Negatives (should take zero-regex fast path when mask == 0).
		{"empty", ""},
		{"plain_zh_collab", "汇报进度时先给结论，再给关键风险与下一步"},
		{"plain_en_collab", "Prefer clear concise explanations before proposing architectural changes."},
		{"plain_time_no_dot", "Daily standup starts at 09:30 and review wraps at 17:45."},
		{"word_boundary_neg_git", "Digital logistics remain straightforward without special tooling."},
		{"word_boundary_neg_api", "Rapid adaptation keeps orchard schedules predictable."},
		{"word_boundary_neg_ssh", "Freshly brushed linen stays crisp overnight."},

		// opsRunbookCommandRe branches.
		{"cmd_git", "Run git status before rebasing the topic branch."},
		{"cmd_docker_compose", "Restart services with docker   compose up -d."},
		{"cmd_go_test", "Execute go\ttest ./... before opening a pull request."},
		{"cmd_go_vet", "Run go vet on the module."},
		{"cmd_go_build", "Compile using go build -trimpath."},
		{"cmd_go_run", "Invoke go run ./cmd/tool."},
		{"cmd_go_mod", "Tidy deps via go mod tidy."},
		{"cmd_go_fmt", "Format files with go fmt ./..."},
		{"cmd_python3", "Launch python3 check_manifest.py locally."},
		{"cmd_apt_get", "Install packages with apt-get install jq."},
		{"cmd_xcodebuild", "Archive the iOS target via xcodebuild."},
		{"cmd_xcrun_simctl", "Boot simulator with xcrun simctl boot."},
		{"cmd_cmake_make", "Build native bindings with cmake and make."},
		{"cmd_tilde_path", "Keep custom profiles under ~/synth-config/local.cfg."},
		{"cmd_abs_paths", "Write temporary lockfiles under /tmp/synth-lock-1."},
		{"cmd_etc_path", "Back up /etc/synth/service.conf before editing."},
		{"cmd_users_path", "Read fixtures from /Users/example/workspace/data."},
		{"cmd_cli_flag_start", "--dry-run verifies without modifying disk."},
		{"cmd_cli_flag_paren", "Enable verbose mode (--verbose-output) when debugging."},
		{"cmd_ext_sh", "Run deploy_helper.sh from the repository root."},
		{"cmd_ext_yaml", "Validate pipeline.yaml and schema.yml before merge."},
		{"cmd_ext_xcstrings", "Update Localizable.xcstrings after adding labels."},
		{"cmd_env_key", "Set SYNTH_APP_API_KEY and SYNTH_DB_SECRET in environment."},
		{"cmd_env_path", "Configure SYNTH_CACHE_PATH and SYNTH_LOG_DIR."},
		{"cmd_origin_main", "Rebase onto origin/main or origin/master first."},
		{"cmd_worktree", "Isolate experiments in a separate worktree."},
		{"cmd_squash_merge", "Use squash-merge or squash merge when landing commits."},
		{"cmd_cherry_pick", "Backport fixes with cherry-pick."},
		{"cmd_dockerfile", "Pin base image digests inside Dockerfile."},
		{"cmd_makefile", "Keep lint targets inside Makefile."},

		// opsRunbookInfraRe branches.
		{"infra_localhost", "Connect to localhost:8080 during local verification."},
		{"infra_loopback", "Bind the diagnostic socket to 127.0.0.1 only."},
		{"infra_ipv4_port", "Forward traffic to 192.0.2.15:9443 on the staging subnet."},
		{"infra_wsl2", "Run Linux integration suites inside WSL2."},
		{"infra_k8s_nginx", "Terminate TLS at nginx in front of k8s pods."},
		{"infra_postgres", "Vacuum postgresql tables after bulk imports."},
		{"infra_os_host", "Run the nightly lint job on ubuntu and macos runners."},
		{"infra_jump_host", "Reach isolated nodes through the jump-host bastion."},
		{"infra_node_prefix", "Pin worker jobs to node-alpha_01 and db_primary-2."},
		{"infra_gateway_prefix", "Inspect gateway-edge.internal metrics."},
		{"infra_claude_code", "Compare Claude Code and Codex session transcripts."},
		{"infra_password_manager", "Retrieve credentials via Password Manager or Keychain."},
		{"infra_http_429", "Back off exponentially on HTTP 429 and HTTP 503 responses."},
		{"infra_rate_limit", "Respect upstream rate limit headers."},
		{"infra_api_quota", "Monitor API quota and API endpoint latency."},
		{"infra_rest_graphql", "Prefer REST API over GraphQL for bulk export."},
		{"infra_cron_launchd", "Schedule cleanup via cron or launchd."},
		{"infra_testflight", "Upload beta builds to TestFlight and App Store Connect."},
		{"infra_deriveddata", "Prune stale DerivedData directories weekly."},

		// opsRunbookZHRe branches.
		{"zh_deploy", "先在测试环境验证再部署到正式节点"},
		{"zh_vps", "轻量服务可以放 VPS 上运行"},
		{"zh_ci_gate", "提交前确认 CI 门禁全部通过"},
		{"zh_port_forward", "通过端口转发访问内部管理界面"},
		{"zh_container_img", "容器镜像更新后检查健康探针"},
		{"zh_rotate_key", "每季度按流程轮换密钥"},
		{"zh_api_ratelimit", "触发 API 限流时自动降级"},
		{"zh_quota_split", "按任务优先级做额度动态分流"},
		{"zh_backup_before_cfg", "改配置前务必先备份原文件"},
		{"zh_worktree_branch", "在独立工作树里推分支并拉取仓库"},
		{"zh_env_var", "通过环境变量注入开关配置"},
		{"zh_merge_script", "合并脚本执行 squash merge 校验"},

		// Unicode (?i) ASCII-folding edge cases: U+017F (ſ -> s) and U+212A (K -> k).
		{"unicode_long_s_ssh", "Connect over \u017fsh to inspect logs."},
		{"unicode_long_s_postgres", "Check po\u017ftgres connection pool."},
		{"unicode_long_s_squash", "Land via \u017fquash merge."},
		{"unicode_kelvin_kubectl", "Inspect pods with \u212aubectl."},
		{"unicode_kelvin_docker", "Build image with doc\u212aer."},
		{"unicode_kelvin_env", "Export SYNTH_AUTH_\u212aEY before starting."},
		{"unicode_kelvin_keychain", "Store token in \u212aeychain."},
	}

	// Verify per-regex prefilter soundness (bit == 0 implies regex.MatchString == false).
	for _, tc := range textSamples {
		mask := opsPrefilter.scan(tc.text)
		if mask&opsBitCommand == 0 && opsRunbookCommandRe.MatchString(tc.text) {
			t.Fatalf("case=%s: opsBitCommand false negative for %q", tc.name, tc.text)
		}
		if mask&opsBitInfra == 0 && opsRunbookInfraRe.MatchString(tc.text) {
			t.Fatalf("case=%s: opsBitInfra false negative for %q", tc.name, tc.text)
		}
		if mask&opsBitZH == 0 && opsRunbookZHRe.MatchString(tc.text) {
			t.Fatalf("case=%s: opsBitZH false negative for %q", tc.name, tc.text)
		}
		if mask&opsBitScopeInfra == 0 && opsScopeInfraRe.MatchString(tc.text) {
			t.Fatalf("case=%s: opsBitScopeInfra false negative for %q", tc.name, tc.text)
		}
	}

	// Verify full ClassifyOpsRunbook differential equivalence across facets and scopes.
	scopeCases := []struct {
		name   string
		scopes []Scope
	}{
		{"no_scope", nil},
		{"global_scope", []Scope{{Kind: ScopeGlobal, Name: "global"}}},
		{"abstract_obj", []Scope{{Kind: ScopeObject, Name: "progress reporting"}}},
		{"infra_obj_zh", []Scope{{Kind: ScopeObject, Name: "构建机"}}},
		{"infra_obj_en", []Scope{{Kind: ScopeObject, Name: "pg-replica"}}},
		{"infra_obj_bot", []Scope{{Kind: ScopeObject, Name: "bot_relay"}}},
		{"infra_obj_unicode_k", []Scope{{Kind: ScopeObject, Name: "doc\u212aer"}}},
		{"infra_obj_unicode_s", []Scope{{Kind: ScopeObject, Name: "\u017ferver-edge"}}},
		{"infra_plus_global", []Scope{{Kind: ScopeGlobal, Name: "global"}, {Kind: ScopeObject, Name: "容器"}}},
	}

	for _, facet := range facets {
		for _, sc := range scopeCases {
			for _, tc := range textSamples {
				e := &Entry{
					Facet:  facet,
					Text:   tc.text,
					Scopes: sc.scopes,
				}
				got := ClassifyOpsRunbook(e)
				want := classifyOpsRunbookRegexOnly(e)
				if got != want {
					t.Fatalf("facet=%s scope=%s case=%s: ClassifyOpsRunbook=%v, regexOnly=%v (text=%q)",
						facet, sc.name, tc.name, got, want, tc.text)
				}
			}
		}
	}

	// Verify opsterms runtime matches are never bypassed by the prefilter.
	prev := opsterms.Active()
	opsterms.Install([]string{"orchard-telemetry-daemon"})
	defer func() {
		if prev == nil {
			opsterms.Install(nil)
		}
	}()
	eCustom := &Entry{Facet: Workflow, Text: "Restart orchard-telemetry-daemon after config reload."}
	if !ClassifyOpsRunbook(eCustom) || !classifyOpsRunbookRegexOnly(eCustom) {
		t.Fatal("ClassifyOpsRunbook failed to honor installed opsterms")
	}
	eCustomScope := &Entry{
		Facet:  Workflow,
		Text:   "Keep response concise.",
		Scopes: []Scope{{Kind: ScopeObject, Name: "orchard-telemetry-daemon"}},
	}
	if !ClassifyOpsRunbook(eCustomScope) || !classifyOpsRunbookRegexOnly(eCustomScope) {
		t.Fatal("ClassifyOpsRunbook failed to honor installed opsterms on object scope")
	}
}

func BenchmarkClassifyOpsRunbookNonOps(b *testing.B) {
	e := &Entry{
		Facet: Workflow,
		Text:  "Prefer small focused commits with deterministic verification before merging.",
		Why:   "Keeps review diffs readable and isolates regressions cleanly.",
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if ClassifyOpsRunbook(e) {
			b.Fatal("unexpected true for plain workflow entry")
		}
	}
}
