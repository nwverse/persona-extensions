package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func TestBackfillColdClaimsCLIReadOnlyApplyAndIdempotent(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	const asOf = "2026-12-14"
	const oldDay = "2026-08-05"
	const secretMarker = "SYNTHETIC_PROSE_NEVER_IN_CLI_OUTPUT"

	ev := []entry.Evidence{{
		Source:       entry.SrcAssistant,
		Ref:          "chats/synth-cli-1",
		Day:          oldDay,
		N:            1,
		Workspace:    "project-maple",
		Who:          entry.WhoSelf,
		Role:         "user",
		SessionClass: entry.SessionDirectHuman,
		Authority:    entry.AuthDirectSelfStatement,
		Quote:        secretMarker,
	}}
	cl := entry.NewClaims()
	obs, err := entry.NewClaimObs(
		entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "project-maple"}}, Ss: entry.ClaimStated, D: true},
		"", "", "chats/synth-cli-1", oldDay, false,
		[]entry.ClaimCoord{{S: entry.SrcAssistant, Ws: "project-maple", Cls: string(entry.SessionDirectHuman), Au: string(entry.AuthDirectSelfStatement), Ro: "user"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cl.Observe(obs); err != nil {
		t.Fatal(err)
	}
	cl.SetSeen(ev)

	st.Lock()
	st.S.ActiveDays = []string{oldDay, asOf}
	st.S.Entries["synth-cli-cold"] = &entry.Entry{
		ID: "synth-cli-cold", Facet: entry.Workflow, Kind: entry.KindRule, Grain: entry.Action,
		Status: entry.Dormant, Origin: entry.Behavior, Text: secretMarker,
		First: oldDay, Last: oldDay, Count: 2, Evidence: ev, Claims: cl,
	}
	st.S.Entries["synth-cli-parent"] = &entry.Entry{
		ID: "synth-cli-parent", Facet: entry.Workflow, Kind: entry.KindRule, Grain: entry.Class,
		Status: entry.Stable, Origin: entry.Behavior, Text: "Synthetic parent container",
		Members: []string{"synth-cli-cold"}, First: oldDay, Last: asOf, Count: 2,
	}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	if err := st.Retier(asOf); err != nil {
		t.Fatal(err)
	}
	// Reset ColdClaimsVersion to 0 to simulate pre-upgrade state.json.
	st.MutateEntry("synth-cli-parent").InvalidateColdClaimsSummary()
	if _, err := st.SaveHotStateOnly(); err != nil {
		t.Fatal(err)
	}
	st.Unlock()
	_ = st.Close()

	// Remove raw/ so dry-run proves zero directory creation.
	_ = os.RemoveAll(filepath.Join(dir, "raw"))

	// 1. Dry-run JSON report: read-only, zero directory creation, zero writes, content-free.
	var dryBuf bytes.Buffer
	dryRep, err := RunBackfillColdClaimsCLI(BackfillColdClaimsCLIOptions{
		StateDir: dir,
		DryRun:   true,
		JSON:     true,
		Out:      &dryBuf,
	})
	if err != nil {
		t.Fatalf("dry-run CLI: %v", err)
	}
	if !dryRep.DryRun || !dryRep.HasColdStore || dryRep.ContainersUpdated != 1 || dryRep.StateWritten {
		t.Fatalf("unexpected dry-run report: %+v", dryRep)
	}
	if _, err := os.Stat(filepath.Join(dir, "raw")); !os.IsNotExist(err) {
		t.Fatal("dry-run must not create raw/ directory")
	}
	if strings.Contains(dryBuf.String(), secretMarker) || strings.Contains(dryBuf.String(), "synth-cli-") {
		t.Fatalf("CLI JSON output must be strictly content-free, got: %s", dryBuf.String())
	}
	var decoded store.BackfillColdClaimsReport
	if err := json.Unmarshal(dryBuf.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid JSON output: %v", err)
	}

	// 2. Apply run: atomically writes state.json.
	var applyBuf bytes.Buffer
	applyRep, err := RunBackfillColdClaimsCLI(BackfillColdClaimsCLIOptions{
		StateDir: dir,
		Out:      &applyBuf,
	})
	if err != nil {
		t.Fatalf("apply CLI: %v", err)
	}
	if applyRep.ContainersUpdated != 1 || !applyRep.StateWritten {
		t.Fatalf("unexpected apply report: %+v", applyRep)
	}

	// 3. Re-run: strictly idempotent (0 updates, 0 writes).
	var rerunBuf bytes.Buffer
	rerunRep, err := RunBackfillColdClaimsCLI(BackfillColdClaimsCLIOptions{
		StateDir: dir,
		JSON:     true,
		Out:      &rerunBuf,
	})
	if err != nil {
		t.Fatalf("rerun CLI: %v", err)
	}
	if rerunRep.ContainersAlreadyReady != 1 || rerunRep.ContainersUpdated != 0 || rerunRep.StateWritten {
		t.Fatalf("expected 0-change idempotent CLI re-run, got %+v", rerunRep)
	}
}
