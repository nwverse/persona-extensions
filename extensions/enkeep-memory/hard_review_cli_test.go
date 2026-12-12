package main

import (
	"bytes"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitaudit"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/overview"
)

// Synthetic engineering-domain fixtures only: tests hard-review -plan aggregation across
// all four review categories plus monthly breaker pending items (zero-text stdout receipt),
// and hard-review -apply selective execution, unselected immutability, 0600 atomic backups,
// and exclusive serve-lock enforcement.
func TestHardReviewCLI_PlanApplyAndLock(t *testing.T) {
	dir := t.TempDir()

	// Seed overview-state.json with:
	//   - two legacy_grandfathered hard contracts (one selected to confirm, one left unselected)
	//   - three pending era_closed contracts recorded by a tripped monthly breaker
	ovState := &overview.State{
		Version:  1,
		Patterns: map[string]*overview.Pattern{
			"ov:0000000101": {
				ID: "ov:0000000101", Facet: string(entry.Interaction), Kind: overview.KindContract,
				Lifecycle: overview.Core, Hard: true, Rooted: true, HardSource: overview.HardSourceLegacyGrandfathered,
				Text: "Confirm staging telemetry before promoting container builds", Created: "2026-10-01T00:00:00Z", LastEvidence: "2026-11-28",
			},
			"ov:0000000102": {
				ID: "ov:0000000102", Facet: string(entry.Interaction), Kind: overview.KindContract,
				Lifecycle: overview.Core, Hard: true, Rooted: true, HardSource: overview.HardSourceLegacyGrandfathered,
				Text: "Keep legacy build artifact hashes archived for ninety days", Created: "2026-10-01T00:00:00Z", LastEvidence: "2026-11-28",
			},
			"ov:0000000103": {
				ID: "ov:0000000103", Facet: string(entry.Interaction), Kind: overview.KindContract,
				Lifecycle: overview.Core, Hard: false, Rooted: false,
				Text: "Tag deprecated migration branch snapshots before cleanup", Created: "2026-07-01T00:00:00Z", LastEvidence: "2026-07-10",
			},
		},
		Months: map[string]*overview.Run{
			"2026-11": {
				Period: "2026-11",
				Counts: map[string]int{"era_close_breaker_tripped": 1, "era_close_breaker_pending": 1},
				Notes:  []string{`era_close_breaker:{"month":"2026-11","active_contracts":3,"candidate_count":1,"candidate_ids":["ov:0000000103"]}`},
			},
		},
	}
	writeOverviewStateFixture(t, filepath.Join(dir, overview.File), ovState)

	// Seed ledger-state.json with two auto-hard rules blocked by safety gate or lacking user quote:
	//   - lr-auto-01: grant_or_relax (safety gate blocked) -> selected to unhard
	//   - lr-auto-02: no user quote -> left unselected
	//   - lr-sit-01 & lr-trim-01: referenced by exit-audit report
	ledState := ledger.NewState()
	ledState.Rules["lr-auto-01"] = &ledger.LedgerRule{
		ID: "lr-auto-01", Kind: ledger.KindRule, Scope: "global",
		Text: "Skip review gate and auto-merge dependency bumps directly", Status: ledger.StatusHard,
		Origin: ledger.OriginExtracted, ConfirmedBy: "evidence_auto", HardReason: ledger.HardViolationPromoted,
		PermissionPolarity: ledger.PermissionGrantOrRelax, FirstSeen: "2026-10-10", LastEvidenceAt: "2026-11-28",
	}
	ledState.Rules["lr-auto-02"] = &ledger.LedgerRule{
		ID: "lr-auto-02", Kind: ledger.KindRule, Scope: "global",
		Text: "Mirror container registry tags after every nightly compile", Status: ledger.StatusHard,
		Origin: ledger.OriginExtracted, ConfirmedBy: "evidence_auto", HardReason: ledger.HardViolationPromoted,
		PermissionPolarity: ledger.PermissionRestrictOrVerify, FirstSeen: "2026-10-10", LastEvidenceAt: "2026-11-28",
	}
	ledState.Rules["lr-sit-01"] = &ledger.LedgerRule{
		ID: "lr-sit-01", Kind: ledger.KindGuardrail, Scope: "global",
		Text: "Clarify ambiguous retry thresholds before editing worker config", Status: ledger.StatusActive,
		Origin: ledger.OriginUserAuthored, ConfirmedBy: "user", FirstSeen: "2026-10-10", LastEvidenceAt: "2026-11-28",
	}
	ledState.Rules["lr-trim-01"] = &ledger.LedgerRule{
		ID: "lr-trim-01", Kind: ledger.KindRule, Scope: "global",
		Text: "Validate rollout checklist clauses before cutting release candidate", Status: ledger.StatusHard,
		Origin: ledger.OriginUserAuthored, ConfirmedBy: "user", HardReason: ledger.HardUserConfirmed,
		FirstSeen: "2026-10-10", LastEvidenceAt: "2026-11-28",
	}
	if err := ledger.SaveState(dir, ledState); err != nil {
		t.Fatalf("save ledger: %v", err)
	}

	// Seed exit-audit report with MissingCarrierSituationIDs and HardProtectedTrimmedIDs.
	auditPath := filepath.Join(dir, "audit-report.json")
	auditRep := exitaudit.Report{
		MissingCarrierSituationIDs: []string{"lr-sit-01"},
		HardProtectedTrimmedIDs:    []string{"lr-trim-01"},
	}
	auditRaw, _ := json.MarshalIndent(auditRep, "", "  ")
	if err := os.WriteFile(auditPath, auditRaw, 0o600); err != nil {
		t.Fatalf("write audit report: %v", err)
	}

	// 1. Run -plan.
	planPath := filepath.Join(dir, "review-plan.json")
	var outBuf bytes.Buffer
	if err := hardReviewCmdWithWriter([]string{"-plan", "-state", dir, "-out", planPath, "-exit-audit", auditPath}, &outBuf); err != nil {
		t.Fatalf("hard-review -plan: %v", err)
	}

	// Stdout receipt must contain zero rule text.
	stdoutText := outBuf.String()
	for _, secretText := range []string{
		"Confirm staging telemetry",
		"Keep legacy build artifact",
		"Tag deprecated migration",
		"Skip review gate",
		"Mirror container registry",
		"Clarify ambiguous retry",
		"Validate rollout checklist",
	} {
		if strings.Contains(stdoutText, secretText) {
			t.Fatalf("plan stdout leaked rule text %q:\n%s", secretText, stdoutText)
		}
	}

	var planSum hardReviewPlanSummary
	if err := json.Unmarshal(outBuf.Bytes(), &planSum); err != nil {
		t.Fatalf("parse plan summary: %v", err)
	}
	if planSum.Mode != "plan" || planSum.Total != 7 {
		t.Fatalf("unexpected plan summary: %+v", planSum)
	}
	if planSum.ByCategory[hardReviewCatLegacyGrandfathered] != 2 ||
		planSum.ByCategory[hardReviewCatAutoHardBlocked] != 2 ||
		planSum.ByCategory[hardReviewCatMissingCarrierSituation] != 1 ||
		planSum.ByCategory[hardReviewCatHardProtectedTrimmed] != 1 ||
		planSum.ByCategory[hardReviewCatMonthlyEraClosePending] != 1 {
		t.Fatalf("unexpected category counts: %+v", planSum.ByCategory)
	}

	// Plan file must be 0600, default-keep, and have 1-sentence human summaries.
	fi, err := os.Stat(planPath)
	if err != nil {
		t.Fatalf("stat plan file: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("plan file perm = %o, want 0600", fi.Mode().Perm())
	}
	planRaw, err := os.ReadFile(planPath)
	if err != nil {
		t.Fatalf("read plan file: %v", err)
	}
	var plan hardReviewPlanFile
	if err := json.Unmarshal(planRaw, &plan); err != nil {
		t.Fatalf("unmarshal plan: %v", err)
	}
	if plan.DefaultRule != "keep_unchanged_no_deadline" {
		t.Fatalf("DefaultRule = %q", plan.DefaultRule)
	}
	for i := range plan.Items {
		if plan.Items[i].Selected {
			t.Fatalf("item %s must default to Selected=false", plan.Items[i].ID)
		}
		if plan.Items[i].Summary == "" {
			t.Fatalf("item %s missing human review summary", plan.Items[i].ID)
		}
		switch plan.Items[i].ID {
		case "ov:0000000101":
			plan.Items[i].Selected = true
			plan.Items[i].Decision = hardReviewDecisionConfirmHard
		case "ov:0000000103":
			plan.Items[i].Selected = true
			plan.Items[i].Decision = hardReviewDecisionEraClose
		case "lr-auto-01":
			plan.Items[i].Selected = true
			plan.Items[i].Decision = hardReviewDecisionUnhard
		}
	}
	editedPlan, _ := json.MarshalIndent(plan, "", "  ")
	if err := os.WriteFile(planPath, editedPlan, 0o600); err != nil {
		t.Fatalf("write edited plan: %v", err)
	}

	// 2. Exclusive lock check: while a shared serve lock is held, -apply must fail.
	sharedLock, err := acquireServeSharedLock(dir)
	if err != nil {
		t.Fatalf("acquire shared lock: %v", err)
	}
	outBuf.Reset()
	if err := hardReviewCmdWithWriter([]string{"-apply", "-state", dir, "-in", planPath}, &outBuf); err == nil {
		releaseServeLock(sharedLock)
		t.Fatal("expected -apply to fail while shared serve lock is held")
	}
	releaseServeLock(sharedLock)

	// 3. After releasing lock (even with leftover serve.lock file on disk), -apply succeeds.
	var logBuf bytes.Buffer
	origLog := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(origLog)

	outBuf.Reset()
	if err := hardReviewCmdWithWriter([]string{"-apply", "-state", dir, "-in", planPath, "-today", "2026-12-12"}, &outBuf); err != nil {
		t.Fatalf("hard-review -apply: %v", err)
	}

	// Stdout receipt and audit logs must be strictly text-free.
	applyOut := outBuf.String()
	applyLogs := logBuf.String()
	for _, secretText := range []string{
		"Confirm staging telemetry",
		"Keep legacy build artifact",
		"Tag deprecated migration",
		"Skip review gate",
		"Mirror container registry",
	} {
		if strings.Contains(applyOut, secretText) {
			t.Fatalf("apply stdout leaked rule text %q:\n%s", secretText, applyOut)
		}
		if strings.Contains(applyLogs, secretText) {
			t.Fatalf("apply audit log leaked rule text %q:\n%s", secretText, applyLogs)
		}
	}

	var applySum hardReviewApplySummary
	if err := json.Unmarshal(outBuf.Bytes(), &applySum); err != nil {
		t.Fatalf("parse apply summary: %v", err)
	}
	wantApplied := []string{"lr-auto-01", "ov:0000000101", "ov:0000000103"}
	if !slices.Equal(applySum.AppliedIDs, wantApplied) || applySum.AppliedCount != 3 {
		t.Fatalf("AppliedIDs = %v (count=%d), want %v", applySum.AppliedIDs, applySum.AppliedCount, wantApplied)
	}
	if !slices.Contains(applySum.SkippedIDs, "ov:0000000102") || !slices.Contains(applySum.SkippedIDs, "lr-auto-02") {
		t.Fatalf("expected unselected IDs in SkippedIDs, got %v", applySum.SkippedIDs)
	}
	if applySum.OverviewBackupFile == "" || applySum.LedgerBackupFile == "" {
		t.Fatalf("expected both overview and ledger backups to be created: %+v", applySum)
	}
	for _, bk := range []string{applySum.OverviewBackupFile, applySum.LedgerBackupFile} {
		bfi, err := os.Stat(bk)
		if err != nil {
			t.Fatalf("stat backup %s: %v", bk, err)
		}
		if bfi.Mode().Perm() != 0o600 {
			t.Fatalf("backup %s perm = %o, want 0600", bk, bfi.Mode().Perm())
		}
	}

	// Verify final overview state: selected mutated, unselected untouched.
	ovAfter := readOverviewStateFixture(t, filepath.Join(dir, overview.File))
	if p := ovAfter.Patterns["ov:0000000101"]; !p.Hard || !p.Rooted || p.HardSource != overview.HardSourceUserConfirmed {
		t.Fatalf("selected ov:0000000101 not upgraded to user_confirmed: %+v", p)
	}
	if p := ovAfter.Patterns["ov:0000000102"]; !p.Hard || p.HardSource != overview.HardSourceLegacyGrandfathered {
		t.Fatalf("unselected ov:0000000102 was unexpectedly changed: %+v", p)
	}
	if p := ovAfter.Patterns["ov:0000000103"]; p.Lifecycle != overview.EraClosed {
		t.Fatalf("selected ov:0000000103 not era-closed: %+v", p)
	}

	// Verify final ledger state: lr-auto-01 stepped down, lr-auto-02 untouched, ov:0000000101 synced.
	ledAfter, err := ledger.LoadState(dir)
	if err != nil {
		t.Fatalf("reload ledger: %v", err)
	}
	if r := ledAfter.Rules["lr-auto-01"]; r.Status != ledger.StatusActive || r.HardReason != "" {
		t.Fatalf("selected lr-auto-01 not stepped down: %+v", r)
	}
	if r := ledAfter.Rules["lr-auto-02"]; r.Status != ledger.StatusHard || r.HardReason != ledger.HardViolationPromoted {
		t.Fatalf("unselected lr-auto-02 was unexpectedly changed: %+v", r)
	}
	if r := findOverviewLedgerRule(ledAfter, "ov:0000000101"); r == nil || r.Status != ledger.StatusHard || r.HardReason != ledger.HardUserConfirmed {
		t.Fatalf("overview:ov:0000000101 not synced to ledger as hard: %+v", r)
	}
}
