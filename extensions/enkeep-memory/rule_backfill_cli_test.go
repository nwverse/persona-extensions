package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
)

func TestRuleBackfillCommandDefaultsToPreview(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	if err := runRuleBackfillCommand([]string{"-state", dir, "-json"}, &out); err != nil {
		t.Fatalf("runRuleBackfillCommand: %v", err)
	}
	var rep struct {
		Mode string `json:"mode"`
	}
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("JSON output is invalid: %v\n%s", err, out.String())
	}
	if rep.Mode != "dry-run" {
		t.Fatalf("mode = %q, want dry-run without -apply", rep.Mode)
	}
	if _, err := os.Stat(filepath.Join(dir, "state.json")); !os.IsNotExist(err) {
		t.Fatalf("preview created state.json: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "backfill-rule-meta-cache.json")); !os.IsNotExist(err) {
		t.Fatalf("preview created cache: %v", err)
	}
}

func TestRuleBackfillCommandRequiresState(t *testing.T) {
	var out bytes.Buffer
	if err := runRuleBackfillCommand(nil, &out); err == nil || !strings.Contains(err.Error(), "-state is required") {
		t.Fatalf("err = %v, want -state required", err)
	}
}

func TestRuleBackfillCommandOutputHasNoRuleContent(t *testing.T) {
	dir := t.TempDir()
	const (
		ruleID = "lr-synthetic-cli"
		text   = "Synthetic private-looking rule wording that must not be printed"
	)
	ls := ledger.NewState()
	ls.Rules[ruleID] = &ledger.LedgerRule{
		ID: ruleID, Kind: ledger.KindRule, Scope: "global", Text: text,
		Status: ledger.StatusProposed, CompactText: "short",
	}
	if err := ledger.SaveState(dir, ls); err != nil {
		t.Fatalf("SaveState: %v", err)
	}
	var out bytes.Buffer
	if err := runRuleBackfillCommand([]string{"-state", dir, "-dry-run"}, &out); err != nil {
		t.Fatalf("runRuleBackfillCommand: %v", err)
	}
	if strings.Contains(out.String(), text) || strings.Contains(out.String(), ruleID) {
		t.Fatalf("CLI output leaked rule content or ID: %s", out.String())
	}
	if !strings.Contains(out.String(), "selected=1") {
		t.Fatalf("output lacks count summary: %s", out.String())
	}
}
