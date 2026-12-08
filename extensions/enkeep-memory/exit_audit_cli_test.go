package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	exits "github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/export"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// buildExitAuditFixture writes a synthetic state directory with two
// main-conversation entries and one user correction whose group no entry
// maps to.
func buildExitAuditFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"synth-garden", "synth-library"} {
		st.S.Entries[id] = synthImportMainEntry(id)
	}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	ev := settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
		At: "2026-12-06T10:00:00Z", Type: settle.ApplicabilityNotHere, Group: "synth-gone",
		Dimension: settle.CorrectionDimensionActor, Actor: settle.ActorMain, By: settle.ApplicabilityByUser,
		Basis: settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: "S1", Ref: "chats/synth-said-gone", Day: "2026-12-06", N: 1},
	})
	if _, _, err := store.AppendApplicabilityCorrections(dir, []settle.ApplicabilityLogEvent{ev}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestExitAuditIsReadOnlyAndReports(t *testing.T) {
	dir := buildExitAuditFixture(t)
	before := snapshotTree(t, dir)
	rep, err := runExitAudit(exitAuditOpts{State: dir, Today: "2026-12-07"})
	if err != nil {
		t.Fatal(err)
	}
	if after := snapshotTree(t, dir); after != before {
		t.Fatalf("the audit changed the state directory:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if rep.Today != "2026-12-07" || len(rep.Exits) < 2 || rep.Exits[0].Name != exitAuditPerTurn || rep.Exits[0].Room != memsrc.ResidentBytes {
		t.Fatalf("report head: %+v", rep)
	}
	lines, instructions := 0, false
	for _, x := range rep.Exits {
		lines += x.Lines
		if x.Name == exits.InstructionsPath && x.Room == exits.InstructionsMax {
			instructions = true
		}
	}
	if !instructions {
		t.Fatalf("the instructions file is not audited: %+v", rep.Exits)
	}
	if rep.LinesChecked+rep.LinesUnchecked != lines {
		t.Fatalf("lines %d != checked %d + unchecked %d", lines, rep.LinesChecked, rep.LinesUnchecked)
	}
	if rep.Log.Events != 1 || len(rep.Log.MissingGroups) != 1 || len(rep.Regression.Unverifiable) != 1 || rep.Pass {
		t.Fatalf("log and regression: %+v %+v pass=%v", rep.Log, rep.Regression, rep.Pass)
	}
	if rep.LineStatsProvided {
		t.Fatal("line stats reported without input")
	}
	// The state file path reads the same as its directory.
	rep2, err := runExitAudit(exitAuditOpts{State: filepath.Join(dir, "state.json"), Today: "2026-12-07"})
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(rep)
	b, _ := json.Marshal(rep2)
	if string(a) != string(b) {
		t.Fatalf("file and directory differ:\n%s\n%s", a, b)
	}
}

func TestExitAuditListOption(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"", ""},
		{"legacy", ""},
		{" Legacy ", ""},
		{"core15", memsrc.StandingProfileCore15},
		{"CORE15", memsrc.StandingProfileCore15},
	} {
		got, err := exitAuditAllocMode(c.in)
		if err != nil || got != c.want {
			t.Errorf("%q: got %q, %v", c.in, got, err)
		}
	}
	if _, err := exitAuditAllocMode("top-ten"); err == nil {
		t.Fatal("an unknown list was accepted")
	}
	dir := buildExitAuditFixture(t)
	before := snapshotTree(t, dir)
	rep, err := runExitAudit(exitAuditOpts{State: dir, Today: "2026-12-07", List: memsrc.StandingProfileCore15})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Exits) < 1 || rep.Exits[0].Name != exitAuditPerTurn {
		t.Fatalf("core15 report: %+v", rep.Exits)
	}
	if after := snapshotTree(t, dir); after != before {
		t.Fatal("the core15 audit changed the state directory")
	}
	if _, err := runExitAudit(exitAuditOpts{State: dir, Today: "2026-12-07", List: "top-ten"}); err == nil {
		t.Fatal("runExitAudit accepted an unknown list")
	}
}

func TestExitAuditCmdArguments(t *testing.T) {
	dir := buildExitAuditFixture(t)
	if err := exitAuditCmd(nil); err == nil || !strings.Contains(err.Error(), "-state") {
		t.Fatalf("missing -state: %v", err)
	}
	if err := exitAuditCmd([]string{"-state", dir, "-today", "2026-12-07", "stray"}); err == nil || !strings.Contains(err.Error(), "unexpected argument") {
		t.Fatalf("stray argument: %v", err)
	}
	// The fixture's correction has no entry to hold on: the audit fails.
	if err := exitAuditCmd([]string{"-state", dir, "-today", "2026-12-07"}); !errors.Is(err, ErrExitAuditFailed) {
		t.Fatalf("failing audit: %v", err)
	}
}

func TestExitAuditLineStatsInput(t *testing.T) {
	dir := buildExitAuditFixture(t)
	write := func(body string) string {
		p := filepath.Join(t.TempDir(), "line-stats.json")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ok := write(`{"Total":3,"Emitted":2,"OverBudgetDropped":1,"TailTrimmed":1,"TailDropped":0,"DroppedIDs":["synth-kitchen"]}`)
	rep, err := runExitAudit(exitAuditOpts{State: dir, Today: "2026-12-07", LineStats: ok})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.LineStatsProvided || rep.LineStats.OverBudgetDropped != 1 || rep.LineStats.TailTrimmed != 1 || len(rep.LineStats.DroppedIDs) != 1 {
		t.Fatalf("line stats: %+v", rep.LineStats)
	}
	for _, bad := range []string{`{"Total":1,"Bogus":2}`, `{"Total":1} {"Total":2}`, `not json`} {
		if _, err := runExitAudit(exitAuditOpts{State: dir, Today: "2026-12-07", LineStats: write(bad)}); err == nil {
			t.Errorf("line stats %q accepted", bad)
		}
	}
}
