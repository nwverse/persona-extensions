package entry

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTriggerDNF_EvalASCIIAndCJK(t *testing.T) {
	spec := TriggerSpec{
		V:        1,
		Priority: 820,
		Clauses: []TriggerClause{
			{All: []string{"Canary", "Rollout"}, Any: []string{"Cluster", "Staging"}, Anti: []string{"DryRun"}},
			{All: []string{"灰度验证", "回滚方案"}, Anti: []string{"演练模式"}},
			{All: []string{"派活", "验收"}}, // 2-char CJK allowed with >=2 All terms
		},
	}

	// ASCII case-insensitive whole-word match.
	if !EvalTriggerSpec("Please start canary rollout on staging now.", spec) {
		t.Fatal("expected ASCII All+Any clause to match case-insensitively")
	}
	// ASCII whole-word must reject partial-word matches ("recanary", "rollouts").
	if EvalTriggerSpec("Please start recanary rollouts on staging now.", spec) {
		t.Fatal("ASCII whole-word match must reject partial word substring")
	}
	// Anti suppresses match.
	if EvalTriggerSpec("Please start canary rollout on staging as a dryrun.", spec) {
		t.Fatal("Anti term must block trigger match")
	}
	// CJK >=3 substring match.
	if !EvalTriggerSpec("本次变更先做灰度验证并准备回滚方案。", spec) {
		t.Fatal("expected CJK >=3 clause to match")
	}
	// CJK Anti suppresses match.
	if EvalTriggerSpec("本次演练模式先做灰度验证并准备回滚方案。", spec) {
		t.Fatal("expected CJK Anti term to block match")
	}
	// 2-char CJK double-All clause matches only when both All terms appear.
	if !EvalTriggerSpec("这次派活前必须写清楚验收标准。", spec) {
		t.Fatal("expected 2-char CJK double-All clause to match")
	}
	if EvalTriggerSpec("这次派活先发给队列。", spec) {
		t.Fatal("2-char CJK double-All clause must require both All terms")
	}
	// Demoted spec never matches.
	demoted := spec
	demoted.Demoted = true
	if EvalTriggerSpec("Please start canary rollout on staging now.", demoted) {
		t.Fatal("demoted TriggerSpec must never match")
	}
}

func TestTriggerSanitize_P02Guards(t *testing.T) {
	// 1. Standalone 2-char CJK word MUST be rejected; 2-char CJK with >=2 All terms is accepted.
	if _, ok := SanitizeTriggerClause(TriggerClause{All: []string{"灰度"}}, TriggerSanitizeOptions{}); ok {
		t.Fatal("standalone 2-char CJK term must be rejected")
	}
	if _, ok := SanitizeTriggerClause(TriggerClause{Any: []string{"灰度", "回滚"}}, TriggerSanitizeOptions{}); ok {
		t.Fatal("2-char CJK terms in Any with <2 All terms must be rejected")
	}
	if cl, ok := SanitizeTriggerClause(TriggerClause{All: []string{"灰度", "回滚"}}, TriggerSanitizeOptions{}); !ok || len(cl.All) != 2 {
		t.Fatalf("expected 2-char CJK double-All clause to pass, got ok=%v cl=%+v", ok, cl)
	}
	// Duplicate 2-char CJK collapses to len(All)==1 and MUST be rejected.
	if _, ok := SanitizeTriggerClause(TriggerClause{All: []string{"灰度", "灰度"}}, TriggerSanitizeOptions{}); ok {
		t.Fatal("duplicate 2-char CJK must collapse to 1 All and be rejected")
	}
	// Standalone 3-char CJK passes when non-generic.
	if cl, ok := SanitizeTriggerClause(TriggerClause{All: []string{"灰度验证"}}, TriggerSanitizeOptions{}); !ok || len(cl.All) != 1 {
		t.Fatalf("expected >=3-char specific CJK term to pass, got ok=%v cl=%+v", ok, cl)
	}

	// 2. Standalone broad words and momentWords MUST be rejected.
	for _, broad := range []string{"review", "task", "tool", "report", "dispatch", "ask", "reply", "工具", "汇报", "派活", "问用户"} {
		if _, ok := SanitizeTriggerClause(TriggerClause{All: []string{broad}}, TriggerSanitizeOptions{}); ok {
			t.Fatalf("standalone broad/momentWord %q must be rejected", broad)
		}
		if _, ok := SanitizeTriggerClause(TriggerClause{Any: []string{broad}}, TriggerSanitizeOptions{}); ok {
			t.Fatalf("standalone Any broad/momentWord %q must be rejected", broad)
		}
	}

	// 3. det_fallback (ForbidMomentWords=true) rejects momentWords even in multi-All clauses.
	if _, ok := SanitizeTriggerClause(
		TriggerClause{All: []string{"派活", "灰度验证"}},
		TriggerSanitizeOptions{ForbidMomentWords: true},
	); ok {
		// Note: "派活" is stripped leaving only "灰度验证" (3 runes); verify "派活" is NOT present.
	}
	clNoMoment, ok := SanitizeTriggerClause(
		TriggerClause{All: []string{"派活", "灰度验证"}},
		TriggerSanitizeOptions{ForbidMomentWords: true},
	)
	if !ok || HasAnyMomentWord([]TriggerClause{clNoMoment}) {
		t.Fatalf("det_fallback must strip momentWord completely: ok=%v cl=%+v", ok, clNoMoment)
	}
	if _, ok := SanitizeTriggerClause(
		TriggerClause{All: []string{"派活", "汇报"}},
		TriggerSanitizeOptions{ForbidMomentWords: true},
	); ok {
		t.Fatal("det_fallback clause containing only momentWords must be rejected")
	}

	// 4. Anti stripped when AllowAnti=false or not grounded in AllowedAntiGrounds.
	clNoAnti, ok := SanitizeTriggerClause(
		TriggerClause{All: []string{"灰度验证"}, Anti: []string{"演练模式"}},
		TriggerSanitizeOptions{AllowAnti: false},
	)
	if !ok || len(clNoAnti.Anti) != 0 {
		t.Fatalf("expected Anti stripped when AllowAnti=false, got %+v", clNoAnti)
	}
	clGrounded, ok := SanitizeTriggerClause(
		TriggerClause{All: []string{"灰度验证"}, Anti: []string{"演练模式", "未提及例外"}},
		TriggerSanitizeOptions{AllowAnti: true, AllowedAntiGrounds: []string{"除非是在演练模式下测试"}},
	)
	if !ok || len(clGrounded.Anti) != 1 || clGrounded.Anti[0] != "演练模式" {
		t.Fatalf("expected only grounded Anti kept, got %+v", clGrounded)
	}
}

func TestTriggerToWire_SizeCapAndLocalFieldStripping(t *testing.T) {
	spec := &TriggerSpec{
		V:        1,
		Priority: 1500, // should clamp to 1000
		Basis:    "abc123localonly",
		Source:   TriggerSourceModel,
		EstRate:  0.0021,
		Clauses: []TriggerClause{
			{All: []string{"database-migration-alpha", "schema-lock-check", "production-cluster"}, Any: []string{"postgres-primary", "replica-promotion", "failover-window", "cutover-plan"}, Anti: []string{"sandbox-replay"}},
			{All: []string{"snapshot-consistency", "checksum-verification", "storage-compaction"}, Any: []string{"cold-archive", "hot-rehydrate", "index-rebuild"}},
			{All: []string{"canary-deployment-gate", "metric-regression"}, Any: []string{"latency-budget", "error-budget"}},
			{All: []string{"release-train-freeze", "hotfix-approval"}},
		},
	}

	wire := spec.ToWire()
	if wire == nil {
		t.Fatal("expected non-nil WireTriggerSpec")
	}
	if wire.V != 1 || wire.Priority != MaxTriggerPriority {
		t.Fatalf("unexpected wire version/priority: %+v", wire)
	}
	raw, err := json.Marshal(wire)
	if err != nil {
		t.Fatalf("marshal wire: %v", err)
	}
	if len(raw) > MaxTriggerWireBytes {
		t.Fatalf("wire trigger JSON exceeded %d bytes: got %d (%s)", MaxTriggerWireBytes, len(raw), string(raw))
	}
	for _, forbidden := range []string{`"basis"`, `"source"`, `"est_rate"`, `"demoted"`, `"demote_reason"`} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("local-only field %s leaked onto wire JSON: %s", forbidden, string(raw))
		}
	}

	// Demoted or empty spec produces nil wire.
	spec.Demoted = true
	if spec.ToWire() != nil {
		t.Fatal("demoted TriggerSpec must produce nil WireTriggerSpec")
	}
}
