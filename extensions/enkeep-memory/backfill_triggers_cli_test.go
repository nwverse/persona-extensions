package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func setupSyntheticBackfillStateDir(t *testing.T, numRules int) string {
	t.Helper()
	dir := t.TempDir()
	st := &store.State{
		Version: store.Version,
		Entries: map[string]*entry.Entry{},
	}
	facets := []entry.Facet{entry.Interaction, entry.Tools, entry.Judgement, entry.Workflow}
	for i := 0; i < numRules; i++ {
		id := fmt.Sprintf("syn-rule-%03d", i)
		f := facets[i%len(facets)]
		st.Entries[id] = makeSyntheticCorrectionEntry(
			id, f, "2026-06-01",
			fmt.Sprintf("Verify synthetic-gate-%03d before rollout.", i),
			fmt.Sprintf("preparing rollout-%03d", i),
			fmt.Sprintf("module-alpha-%03d", i),
			fmt.Sprintf("Never skip synthetic-gate-%03d during rollout.", i),
		)
	}
	rawSt, err := json.Marshal(st)
	if err != nil {
		t.Fatalf("marshal state: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), rawSt, 0o600); err != nil {
		t.Fatalf("write state.json: %v", err)
	}
	ls := ledger.NewState()
	if err := ledger.SaveState(dir, ls); err != nil {
		t.Fatalf("save ledger-state.json: %v", err)
	}
	return dir
}

// TestBackfillTriggersCLI_DefaultZeroModelCompat verifies that omitting -model and -det-only
// still defaults to nil model (zero model calls, backward-compatible error).
func TestBackfillTriggersCLI_DefaultZeroModelCompat(t *testing.T) {
	dir := setupSyntheticBackfillStateDir(t, 4)
	err := backfillTriggersCmd([]string{"-state", dir, "-dry-run"})
	if err == nil || !strings.Contains(err.Error(), "no model configured") {
		t.Fatalf("expected no-model error without -det-only/-model, got: %v", err)
	}
}

// TestBackfillTriggersCLI_PiModelAndAuditLog verifies the -model path via internal/model/pi.go
// (without -pi-extension), including cache reuse, 0600 metadata-only audit logging, and persistence.
func TestBackfillTriggersCLI_PiModelAndAuditLog(t *testing.T) {
	dir := setupSyntheticBackfillStateDir(t, 4)
	tmp := t.TempDir()
	callLog := filepath.Join(tmp, "pi_calls")
	argsLog := filepath.Join(tmp, "pi_args")
	fakePi := filepath.Join(tmp, "fake-pi")

	script := fmt.Sprintf(`#!/bin/sh
echo call >> %q
for a in "$@"; do echo "$a" >> %q; done
cat <<'EOF'
{"items":[
  {"rule_id":"syn-rule-000","clauses":[{"all":["module-alpha-000","rollout"]}]},
  {"rule_id":"syn-rule-001","clauses":[{"all":["module-alpha-001","rollout"]}]},
  {"rule_id":"syn-rule-002","clauses":[{"all":["module-alpha-002","rollout"]}]},
  {"rule_id":"syn-rule-003","clauses":[{"all":["module-alpha-003","rollout"]}]}
]}
EOF
`, callLog, argsLog)
	if err := os.WriteFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake pi: %v", err)
	}

	auditPath := filepath.Join(tmp, "audit.jsonl")
	cacheDir := filepath.Join(tmp, "cache")
	outPath := filepath.Join(tmp, "report.json")

	rep, err := runBackfillTriggers(context.Background(), backfillTriggersConfig{
		StateArg:     dir,
		DryRun:       false,
		AsOfDay:      "2026-06-10",
		ModelName:    "synthetic-haiku-test",
		PiProvider:   "synthetic-gateway",
		PiCommand:    fakePi,
		PiThinking:   "off",
		CacheDir:     cacheDir,
		MaxCalls:     5,
		Concurrency:  4,
		RPM:          20,
		AuditLogPath: auditPath,
		OutPath:      outPath,
		Quiet:        true,
	})
	if err != nil {
		t.Fatalf("runBackfillTriggers with fake pi: %v", err)
	}
	if rep.ModelCalls != 1 || rep.AdmittedTotal == 0 || rep.CompiledModel != rep.AdmittedTotal || rep.ActiveTotal != rep.AdmittedTotal {
		t.Fatalf("unexpected compile report: calls=%d admitted=%d model=%d active=%d",
			rep.ModelCalls, rep.AdmittedTotal, rep.CompiledModel, rep.ActiveTotal)
	}

	// Verify pi invocation flags match internal/model/pi.go isolation invariants.
	argsRaw, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatalf("read args log: %v", err)
	}
	argsStr := string(argsRaw)
	for _, want := range []string{"--no-tools", "--no-session", "--no-extensions", "--no-mcp", "synthetic-gateway", "synthetic-haiku-test"} {
		if !strings.Contains(argsStr, want) {
			t.Fatalf("expected flag/value %q in pi args, got:\n%s", want, argsStr)
		}
	}

	// Verify 0600 metadata-only audit log contains zero raw rule/quote text.
	fi, err := os.Stat(auditPath)
	if err != nil {
		t.Fatalf("stat audit log: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("expected audit log mode 0600, got %o", fi.Mode().Perm())
	}
	auditRaw, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatalf("read audit log: %v", err)
	}
	if strings.Contains(string(auditRaw), "module-alpha-000") || strings.Contains(string(auditRaw), "synthetic-gate-000") || strings.Contains(string(auditRaw), "Never skip") {
		t.Fatalf("audit log must be metadata-only and never leak rule/quote text: %s", string(auditRaw))
	}
	var ae backfillAuditEntry
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(auditRaw))), &ae); err != nil {
		t.Fatalf("parse audit entry: %v", err)
	}
	if ae.Status != "ok" || ae.ReqModel != "synthetic-haiku-test" || ae.ActualModel != "synthetic-haiku-test" || ae.Provider != "synthetic-gateway" {
		t.Fatalf("unexpected audit entry: %+v", ae)
	}

	// Re-run without -force: Basis cache must produce 0 additional model calls.
	rep2, err := runBackfillTriggers(context.Background(), backfillTriggersConfig{
		StateArg:   dir,
		DryRun:     true,
		AsOfDay:    "2026-06-10",
		ModelName:  "synthetic-haiku-test",
		PiProvider: "synthetic-gateway",
		PiCommand:  fakePi,
		Quiet:      true,
	})
	if err != nil {
		t.Fatalf("second runBackfillTriggers: %v", err)
	}
	if rep2.ModelCalls != 0 || rep2.CacheHits != rep.AdmittedTotal {
		t.Fatalf("expected Basis cache hit on rerun, got calls=%d hits=%d want=%d", rep2.ModelCalls, rep2.CacheHits, rep.AdmittedTotal)
	}
}

// TestBackfillTriggersCLI_PiExtensionJSONModeAndGuards verifies:
//   - Explicit -pi-extension passes -e alongside --no-extensions and parses --mode json events + token usage.
//   - Actual model mismatch immediately halts via model.ErrPaused.
//   - Safety/ToS/403 refusal immediately halts with ZERO retries.
//   - -max-calls hard cap halts via model.ErrPaused before exceeding budget.
func TestBackfillTriggersCLI_PiExtensionJSONModeAndGuards(t *testing.T) {
	t.Run("ext_json_ok_and_tokens", func(t *testing.T) {
		dir := setupSyntheticBackfillStateDir(t, 4)
		tmp := t.TempDir()
		argsLog := filepath.Join(tmp, "args")
		fakePi := filepath.Join(tmp, "fake-pi-json")
		script := fmt.Sprintf(`#!/bin/sh
for a in "$@"; do echo "$a" >> %q; done
cat <<'EOF'
{"type":"session","id":"syn-1"}
{"type":"message_end","message":{"role":"assistant","model":"synthetic-haiku-5-5","provider":"synthetic-gw","stopReason":"stop","usage":{"input":120,"output":45,"cacheRead":10,"cacheWrite":0},"content":[{"type":"text","text":"{\"items\":[{\"rule_id\":\"syn-rule-000\",\"clauses\":[{\"all\":[\"module-alpha-000\",\"rollout\"]}]},{\"rule_id\":\"syn-rule-001\",\"clauses\":[{\"all\":[\"module-alpha-001\",\"rollout\"]}]},{\"rule_id\":\"syn-rule-002\",\"clauses\":[{\"all\":[\"module-alpha-002\",\"rollout\"]}]},{\"rule_id\":\"syn-rule-003\",\"clauses\":[{\"all\":[\"module-alpha-003\",\"rollout\"]}]}]}"}]}}
EOF
`, argsLog)
		if err := os.WriteFile(fakePi, []byte(script), 0o755); err != nil {
			t.Fatalf("write fake pi: %v", err)
		}
		auditPath := filepath.Join(tmp, "audit.jsonl")
		rep, err := runBackfillTriggers(context.Background(), backfillTriggersConfig{
			StateArg:     dir,
			DryRun:       true,
			AsOfDay:      "2026-06-10",
			ModelName:    "synthetic-haiku-5-5",
			PiProvider:   "synthetic-gw",
			PiCommand:    fakePi,
			PiExtensions: []string{"/tmp/synthetic-pi-ext"},
			MaxCalls:     5,
			AuditLogPath: auditPath,
			Quiet:        true,
		})
		if err != nil {
			t.Fatalf("runBackfillTriggers ext json mode: %v", err)
		}
		if rep.ModelCalls != 1 || rep.AdmittedTotal == 0 || rep.CompiledModel != rep.AdmittedTotal {
			t.Fatalf("expected 1 call / all admitted compiled, got calls=%d admitted=%d model=%d", rep.ModelCalls, rep.AdmittedTotal, rep.CompiledModel)
		}
		argsRaw, _ := os.ReadFile(argsLog)
		for _, want := range []string{"--mode", "json", "--no-extensions", "-e", "/tmp/synthetic-pi-ext"} {
			if !strings.Contains(string(argsRaw), want) {
				t.Fatalf("missing %q in args:\n%s", want, string(argsRaw))
			}
		}
		auditRaw, _ := os.ReadFile(auditPath)
		var ae backfillAuditEntry
		if err := json.Unmarshal([]byte(strings.TrimSpace(string(auditRaw))), &ae); err != nil {
			t.Fatalf("parse audit: %v", err)
		}
		if ae.InTokens != 120 || ae.OutTokens != 45 || ae.CacheReadTok != 10 || ae.ActualModel != "synthetic-haiku-5-5" || ae.StopReason != "stop" {
			t.Fatalf("unexpected token/model audit: %+v", ae)
		}
	})

	t.Run("tos_refusal_immediate_halt_zero_retries", func(t *testing.T) {
		// 30 rules -> 2 batches (25 + 5), so without immediate halt a 2nd batch would fire!
		dir := setupSyntheticBackfillStateDir(t, 30)
		tmp := t.TempDir()
		callLog := filepath.Join(tmp, "calls")
		fakePi := filepath.Join(tmp, "fake-pi-refuse")
		script := fmt.Sprintf(`#!/bin/sh
echo call >> %q
printf '{"type":"message_end","message":{"role":"assistant","model":"synthetic-haiku-5-5","stopReason":"error","errorMessage":"HTTP 403 Forbidden: usage policy violation","content":[]}}\n'
`, callLog)
		if err := os.WriteFile(fakePi, []byte(script), 0o755); err != nil {
			t.Fatalf("write fake pi: %v", err)
		}
		auditPath := filepath.Join(tmp, "audit.jsonl")
		_, err := runBackfillTriggers(context.Background(), backfillTriggersConfig{
			StateArg:     dir,
			DryRun:       true,
			AsOfDay:      "2026-06-10",
			ModelName:    "synthetic-haiku-5-5",
			PiProvider:   "synthetic-gw",
			PiCommand:    fakePi,
			PiExtensions: []string{"/tmp/synthetic-pi-ext"},
			MaxCalls:     10,
			AuditLogPath: auditPath,
			Quiet:        true,
		})
		if err == nil || !errors.Is(err, model.ErrPaused) {
			t.Fatalf("expected immediate model.ErrPaused on 403/policy refusal, got: %v", err)
		}
		callsRaw, _ := os.ReadFile(callLog)
		if n := strings.Count(string(callsRaw), "call"); n != 1 {
			t.Fatalf("expected strictly 1 call (zero retries, zero subsequent batches), got %d", n)
		}
		auditRaw, _ := os.ReadFile(auditPath)
		if !strings.Contains(string(auditRaw), `"status":"refusal_halt"`) {
			t.Fatalf("expected refusal_halt status in audit log, got: %s", string(auditRaw))
		}
	})

	t.Run("actual_model_mismatch_halt", func(t *testing.T) {
		dir := setupSyntheticBackfillStateDir(t, 4)
		tmp := t.TempDir()
		fakePi := filepath.Join(tmp, "fake-pi-wrong-model")
		script := `#!/bin/sh
printf '{"type":"message_end","message":{"role":"assistant","model":"wrong-other-model","stopReason":"stop","usage":{"input":10,"output":10},"content":[{"type":"text","text":"{\"items\":[]}"}]}}\n'
`
		if err := os.WriteFile(fakePi, []byte(script), 0o755); err != nil {
			t.Fatalf("write fake pi: %v", err)
		}
		_, err := runBackfillTriggers(context.Background(), backfillTriggersConfig{
			StateArg:     dir,
			DryRun:       true,
			AsOfDay:      "2026-06-10",
			ModelName:    "synthetic-haiku-5-5",
			PiProvider:   "synthetic-gw",
			PiCommand:    fakePi,
			PiExtensions: []string{"/tmp/synthetic-pi-ext"},
			MaxCalls:     5,
			Quiet:        true,
		})
		if err == nil || !errors.Is(err, model.ErrPaused) || !strings.Contains(err.Error(), "mismatch") {
			t.Fatalf("expected model mismatch halt, got: %v", err)
		}
	})

	t.Run("max_calls_hard_budget", func(t *testing.T) {
		// 30 rules = 2 batches; with MaxCalls=1 the second batch MUST halt before invoking pi.
		dir := setupSyntheticBackfillStateDir(t, 30)
		tmp := t.TempDir()
		callLog := filepath.Join(tmp, "calls")
		fakePi := filepath.Join(tmp, "fake-pi-budget")
		script := fmt.Sprintf(`#!/bin/sh
echo call >> %q
echo '{"items":[]}'
`, callLog)
		if err := os.WriteFile(fakePi, []byte(script), 0o755); err != nil {
			t.Fatalf("write fake pi: %v", err)
		}
		_, err := runBackfillTriggers(context.Background(), backfillTriggersConfig{
			StateArg:   dir,
			DryRun:     true,
			AsOfDay:    "2026-06-10",
			ModelName:  "synthetic-haiku-5-5",
			PiProvider: "synthetic-gw",
			PiCommand:  fakePi,
			MaxCalls:   1,
			Quiet:      true,
		})
		if err == nil || !errors.Is(err, model.ErrPaused) || !strings.Contains(err.Error(), "budget") {
			t.Fatalf("expected max-calls budget halt, got: %v", err)
		}
		callsRaw, _ := os.ReadFile(callLog)
		if n := strings.Count(string(callsRaw), "call"); n != 1 {
			t.Fatalf("expected strictly 1 call under MaxCalls=1, got %d", n)
		}
	})
}

// TestTriggerBoundary_CheckBasisPerIncidentDay verifies -check-basis-per-day computes canonical as-of Basis
// across every unique post-split incident cutoff day and detects post-split rule evidence drift.
func TestTriggerBoundary_CheckBasisPerIncidentDay(t *testing.T) {
	st := &store.State{
		Version: store.Version,
		Entries: map[string]*entry.Entry{
			"r-stable": {
				ID: "r-stable", Facet: entry.Workflow, Grain: entry.Class, Type: "correction",
				Text: "Verify canary-probe before flipping traffic.", Situation: "canary rollout", Object: "canary-probe",
				Status: entry.Stable, Origin: entry.Behavior, First: "2026-06-01", Last: "2026-06-01", Count: 2, Tagged: true,
				Evidence: []entry.Evidence{{
					Source: entry.SrcAssistant, Ref: "chats/s1", Day: "2026-06-01", N: 1,
					Who: entry.WhoSelf, Authority: entry.AuthDirectSelfCorrection,
					Quote: "Wait for canary-probe green before flipping traffic.",
				}},
			},
			"r-drifted": {
				ID: "r-drifted", Facet: entry.Tools, Grain: entry.Class, Type: "correction",
				Text: "Run schema-lint before migration.", Situation: "database migration", Object: "schema-lint",
				Status: entry.Stable, Origin: entry.Behavior, First: "2026-06-01", Last: "2026-06-15", Count: 2, Tagged: true,
				Evidence: []entry.Evidence{
					{
						// First verbatim anchor quote arrives post-split on 2026-06-15, genuinely mutating Basis on 2026-06-16.
						Source: entry.SrcAssistant, Ref: "chats/s3", Day: "2026-06-15", N: 1,
						Who: entry.WhoSelf, Authority: entry.AuthDirectSelfCorrection,
						Quote: "Also check schema-lint warnings on migration.",
					},
				},
			},
		},
	}
	ls := ledger.NewState()
	basisStable, ok1 := ComputeAsOfTriggerBasis("r-stable", st, ls, "2026-06-10")
	basisDrift, ok2 := ComputeAsOfTriggerBasis("r-drifted", st, ls, "2026-06-10")
	if !ok1 || !ok2 {
		t.Fatalf("failed to compute baseline as-of basis")
	}
	rules := []TriggerRuleSpec{
		{
			RuleID: "r-stable", FirstSeen: "2026-06-01", Basis: basisStable,
			Triggers: entry.TriggerSpec{V: 1, Priority: 700, Basis: basisStable, Clauses: []entry.TriggerClause{{All: []string{"canary-probe"}}}},
		},
		{
			RuleID: "r-drifted", FirstSeen: "2026-06-01", Basis: basisDrift,
			Triggers: entry.TriggerSpec{V: 1, Priority: 700, Basis: basisDrift, Clauses: []entry.TriggerClause{{All: []string{"schema-lint"}}}},
		},
	}
	incidents := []TriggerIncidentCase{
		{ID: "i1", Day: "2026-06-12", Text: "Ready for canary-probe rollout.", TargetRuleIDs: []string{"r-stable"}},
		{ID: "i2", Day: "2026-06-16", Text: "Running schema-lint migration now.", TargetRuleIDs: []string{"r-drifted"}},
	}

	// Default (splitDay only): 0/2 mismatches.
	repSplit, err := evaluateTriggerBoundary(TriggerBoundaryInput{
		SplitDay: "2026-06-10", Rules: rules, Incidents: incidents, State: st, Ledger: ls,
		Turns: []TriggerUserTurn{{ID: "t1", Day: "2026-06-12", Text: "Neutral weather update."}},
	})
	if err != nil {
		t.Fatalf("evaluateTriggerBoundary split: %v", err)
	}
	if repSplit.BasisCheckedCount != 2 || repSplit.BasisMismatchCount != 0 {
		t.Fatalf("expected 0/2 mismatch at splitDay, got %d/%d", repSplit.BasisMismatchCount, repSplit.BasisCheckedCount)
	}

	// Per-incident-day (2026-06-12 and 2026-06-16 -> 4 checks): r-drifted mutates on 2026-06-15 so 2026-06-16 mismatches (1/4 = 25%).
	repPerDay, err := evaluateTriggerBoundary(TriggerBoundaryInput{
		SplitDay: "2026-06-10", Rules: rules, Incidents: incidents, State: st, Ledger: ls,
		CheckBasisPerIncidentDay: true,
		Turns:                    []TriggerUserTurn{{ID: "t1", Day: "2026-06-12", Text: "Neutral weather update."}},
	})
	if err != nil {
		t.Fatalf("evaluateTriggerBoundary per-day: %v", err)
	}
	if repPerDay.BasisCheckedCount != 4 || repPerDay.BasisMismatchCount != 1 {
		t.Fatalf("expected 1/4 mismatch across incident days, got %d/%d (ids=%v)",
			repPerDay.BasisMismatchCount, repPerDay.BasisCheckedCount, repPerDay.BasisMismatchRuleIDs)
	}
	if repPerDay.GateChecks["basis_mismatch_le_20pct"] {
		t.Fatalf("expected 25%% Basis mismatch rate to fail <=20%% gate")
	}
}

func TestBackfillTriggersCLI_BatchSizeFlag(t *testing.T) {
	dir := setupSyntheticBackfillStateDir(t, 30)
	tmp := t.TempDir()
	callLog := filepath.Join(tmp, "calls")
	fakePi := filepath.Join(tmp, "fake-pi-batch")
	script := fmt.Sprintf(`#!/bin/sh
echo call >> %q
echo '{"items":[]}'
`, callLog)
	if err := os.WriteFile(fakePi, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake pi: %v", err)
	}

	// Default batch size 25: 30 rules -> 2 calls.
	repDefault, err := runBackfillTriggers(context.Background(), backfillTriggersConfig{
		StateArg:   dir,
		DryRun:     true,
		AsOfDay:    "2026-06-10",
		ModelName:  "synthetic-haiku-5-5",
		PiProvider: "synthetic-gw",
		PiCommand:  fakePi,
		MaxCalls:   10,
		Quiet:      true,
	})
	if err != nil {
		t.Fatalf("default batch size run: %v", err)
	}
	if repDefault.ModelCalls != 2 {
		t.Fatalf("expected 2 batches for 30 rules at default batch size 25, got %d", repDefault.ModelCalls)
	}

	// Explicit -batch-size 10 via CLI command: 30 rules -> 3 calls.
	if err := os.Remove(callLog); err != nil {
		t.Fatalf("reset call log: %v", err)
	}
	outPath := filepath.Join(tmp, "batch10-report.json")
	if err := backfillTriggersCmd([]string{
		"-state", dir,
		"-dry-run",
		"-as-of", "2026-06-10",
		"-model", "synthetic-haiku-5-5",
		"-pi-provider", "synthetic-gw",
		"-pi-cmd", fakePi,
		"-batch-size", "10",
		"-max-calls", "10",
		"-out", outPath,
	}); err != nil {
		t.Fatalf("backfillTriggersCmd -batch-size 10: %v", err)
	}
	callsRaw, _ := os.ReadFile(callLog)
	if n := strings.Count(string(callsRaw), "call"); n != 3 {
		t.Fatalf("expected 3 calls for 30 rules with -batch-size 10, got %d", n)
	}
}
