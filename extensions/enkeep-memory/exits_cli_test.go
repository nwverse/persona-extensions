package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/opsterms"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/overview"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// clearAuditOpsEnv leaves no ops terms in the environment for the test.
func clearAuditOpsEnv(t *testing.T) {
	t.Helper()
	t.Setenv(opsterms.EnvTerms, "")
	t.Setenv(opsterms.EnvTermsFile, "")
}

func TestAuditOpsResidentDefaultMatchesNothing(t *testing.T) {
	clearAuditOpsEnv(t)
	re, err := activeAuditOpsResidentRe(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if re != nil {
		t.Fatalf("no configured terms must give a nil matcher, got %v", re)
	}
	for _, text := range []string{"deploy to host-a", "check service-alpha queue", "sync node-b cache", "prod-server"} {
		if isResidentOpsEntry(re, text) {
			t.Errorf("unconfigured audit must not flag %q", text)
		}
	}
}

func TestAuditOpsResidentConfiguredTerms(t *testing.T) {
	t.Run("env_and_flag", func(t *testing.T) {
		clearAuditOpsEnv(t)
		t.Setenv(opsterms.EnvTerms, "host-a, service-alpha")
		re, err := activeAuditOpsResidentRe("", "box+1[0]")
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{"deploy to host-a", "check SERVICE-ALPHA queue", "restart box+1[0] first"} {
			if !isResidentOpsEntry(re, text) {
				t.Errorf("configured audit should flag %q", text)
			}
		}
		for _, text := range []string{"deploy to host-ab", "sync node-b cache", "restart boxx1[0] first", "summarize before details"} {
			if isResidentOpsEntry(re, text) {
				t.Errorf("configured audit must not flag %q", text)
			}
		}
	})

	t.Run("term_files", func(t *testing.T) {
		clearAuditOpsEnv(t)
		dataDir := t.TempDir()
		listPath := filepath.Join(t.TempDir(), "terms.txt")
		if err := os.WriteFile(listPath, []byte("# ops terms\nnode-b  # build node\n\ncache.v2, \n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dataDir, opsterms.LocalFileName), []byte("service-alpha\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(opsterms.EnvTermsFile, listPath)
		re, err := activeAuditOpsResidentRe(dataDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{"sync node-b cache", "bump cache.v2", "check service-alpha queue"} {
			if !isResidentOpsEntry(re, text) {
				t.Errorf("file-configured audit should flag %q", text)
			}
		}
		for _, text := range []string{"sync node-b2 cache", "bump cacheXv2", "ops terms", "build node"} {
			if isResidentOpsEntry(re, text) {
				t.Errorf("file-configured audit must not flag %q", text)
			}
		}
	})

	t.Run("missing_file_is_skipped", func(t *testing.T) {
		clearAuditOpsEnv(t)
		t.Setenv(opsterms.EnvTermsFile, filepath.Join(t.TempDir(), "absent.txt"))
		re, err := activeAuditOpsResidentRe(t.TempDir())
		if err != nil || re != nil {
			t.Fatalf("missing files must be skipped silently, got re=%v err=%v", re, err)
		}
	})
}

func TestGenerateReviewBundleAuditOpsTerms(t *testing.T) {
	clearAuditOpsEnv(t)
	dir := t.TempDir()
	today := "2026-11-30"
	st := &store.State{
		ActiveDays: []string{today},
		Entries: map[string]*entry.Entry{
			"i-base": {
				ID: "i-base", Facet: entry.Interaction, Grain: entry.Action,
				Text: "Check the source record before stating a fact", Origin: entry.SelfReport,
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
		// A profile core line is never diverted as a runbook, so a configured term in it reaches the audit.
		s.Patterns["ov:pc-a"] = &overview.Pattern{
			ID: "ov:pc-a", Facet: string(entry.Persona), Kind: overview.KindProfileCore,
			Lifecycle: overview.Core, Rooted: true,
			Text:        "Usually deploys to host-a after review",
			EvidenceIDs: []string{"i-base"}, ScenesCount: 3, SourcesCount: 4, UniqueQuotes: 4,
			ActiveWeeks: []string{"2026-W46", "2026-W47"},
		}
		s.Patterns["ov:c-b"] = &overview.Pattern{
			ID: "ov:c-b", Facet: string(entry.Interaction), Kind: overview.KindContract,
			Lifecycle: overview.Core, Hard: true, Polarity: overview.PolarityCheck,
			Text:        "Check service-alpha queue before a release",
			EvidenceIDs: []string{"i-base"}, ScenesCount: 3, SourcesCount: 5, UniqueQuotes: 4,
			ActiveWeeks: []string{"2026-W46", "2026-W47"},
		}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	opsHits := func(t *testing.T, args ...string) int {
		t.Helper()
		out := filepath.Join(t.TempDir(), "out")
		if err := reviewBundleCmd(append([]string{"-state", dir, "-out", out, "-today", today}, args...)); err != nil {
			t.Fatalf("review-bundle: %v", err)
		}
		raw, err := os.ReadFile(filepath.Join(out, "summary-v04.json"))
		if err != nil {
			t.Fatal(err)
		}
		var sum ReviewBundleSummary
		if err := json.Unmarshal(raw, &sum); err != nil {
			t.Fatal(err)
		}
		return sum.ResidentOpsHits
	}

	if n := opsHits(t); n != 0 {
		t.Fatalf("unconfigured ResidentOpsHits = %d, want 0", n)
	}
	t.Setenv(opsterms.EnvTerms, "host-a")
	if n := opsHits(t); n != 1 {
		t.Fatalf("env-configured ResidentOpsHits = %d, want 1", n)
	}
	if n := opsHits(t, "-audit-ops-terms", "service-alpha"); n != 2 {
		t.Fatalf("env+flag ResidentOpsHits = %d, want 2", n)
	}
	t.Setenv(opsterms.EnvTerms, "")
	if err := os.WriteFile(filepath.Join(dir, opsterms.LocalFileName), []byte("service-alpha\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if n := opsHits(t); n != 1 {
		t.Fatalf("local-file ResidentOpsHits = %d, want 1", n)
	}
}
