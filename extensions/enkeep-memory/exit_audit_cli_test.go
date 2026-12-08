package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitaudit"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	exits "github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/export"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/overview"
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
	rep, err := runExitAudit(exitAuditOpts{State: dir, Today: "2026-12-07", ResidentBytes: memsrc.ResidentBytes})
	if err != nil {
		t.Fatal(err)
	}
	if after := snapshotTree(t, dir); after != before {
		t.Fatalf("the audit changed the state directory:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if rep.Today != "2026-12-07" || len(rep.Exits) < 2 || rep.Exits[0].Name != exitAuditPerTurn || rep.Exits[0].Room != memsrc.ResidentBytes {
		t.Fatalf("report head: %+v", rep)
	}
	instructions := false
	for _, x := range rep.Exits {
		if x.Name == exits.InstructionsPath && x.Room == exits.InstructionsMax {
			instructions = true
		}
		if x.Name == exits.NeverQuotePath {
			continue
		}
		// Every carried line is read, unchecked, or listed as resting on no entry.
		if x.Lines != x.Checked+len(x.Unchecked)+len(x.NoEntry) {
			t.Errorf("%s: lines %d != checked %d + unchecked %d + no entry %d", x.Name, x.Lines, x.Checked, len(x.Unchecked), len(x.NoEntry))
		}
	}
	if !instructions {
		t.Fatalf("the instructions file is not audited: %+v", rep.Exits)
	}
	if rep.PerTurn.List != memsrc.StandingProfileLegacy || rep.PerTurn.Room != memsrc.ResidentBytes || len(rep.NotSeen) == 0 || len(rep.Skipped) != 0 {
		t.Fatalf("per turn %+v not seen %v skipped %v", rep.PerTurn, rep.NotSeen, rep.Skipped)
	}
	if rep.Log.Events != 1 || len(rep.Log.MissingGroups) != 1 || len(rep.Regression.Unverifiable) != 1 || rep.Pass {
		t.Fatalf("log and regression: %+v %+v pass=%v", rep.Log, rep.Regression, rep.Pass)
	}
	if rep.LineStatsProvided {
		t.Fatal("line stats reported without input")
	}
	// The state file path reads the same as its directory.
	rep2, err := runExitAudit(exitAuditOpts{State: filepath.Join(dir, "state.json"), Today: "2026-12-07", ResidentBytes: memsrc.ResidentBytes})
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
	// core15 is compiled at its own total budget when none is given.
	if len(rep.Exits) < 1 || rep.Exits[0].Name != exitAuditPerTurn || rep.Exits[0].Room != memsrc.Core15TotalBudgetBytes ||
		rep.PerTurn.List != memsrc.StandingProfileCore15 || rep.PerTurn.Room != memsrc.Core15TotalBudgetBytes {
		t.Fatalf("core15 report: %+v %+v", rep.PerTurn, rep.Exits)
	}
	rep, err = runExitAudit(exitAuditOpts{State: dir, Today: "2026-12-07", List: memsrc.StandingProfileCore15, ResidentBytes: 4096})
	if err != nil || rep.PerTurn.Room != 4096 {
		t.Fatalf("core15 at a given budget: %+v %v", rep, err)
	}
	// The legacy list's budget is the hub's and must be given; a negative
	// one is refused for either list.
	for _, o := range []exitAuditOpts{
		{State: dir, Today: "2026-12-07"},
		{State: dir, Today: "2026-12-07", List: memsrc.StandingProfileLegacy},
		{State: dir, Today: "2026-12-07", ResidentBytes: -1},
		{State: dir, Today: "2026-12-07", List: memsrc.StandingProfileCore15, ResidentBytes: -1},
	} {
		if _, err := runExitAudit(o); err == nil || !strings.Contains(err.Error(), "-resident-bytes") {
			t.Errorf("%+v: %v", o, err)
		}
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
	if err := exitAuditCmd([]string{"-state", dir, "-today", "2026-12-07"}); err == nil || !strings.Contains(err.Error(), "-resident-bytes") {
		t.Fatalf("missing -resident-bytes: %v", err)
	}
	// The fixture's correction has no entry to hold on: the audit fails.
	if err := exitAuditCmd([]string{"-state", dir, "-today", "2026-12-07", "-resident-bytes", "1400"}); !errors.Is(err, ErrExitAuditFailed) {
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
	rep, err := runExitAudit(exitAuditOpts{State: dir, Today: "2026-12-07", ResidentBytes: memsrc.ResidentBytes, LineStats: ok})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.LineStatsProvided || rep.LineStats.OverBudgetDropped != 1 || rep.LineStats.TailTrimmed != 1 || len(rep.LineStats.DroppedIDs) != 1 {
		t.Fatalf("line stats: %+v", rep.LineStats)
	}
	if slices.Contains(rep.NotSeen, exitAuditNotSeenLineStats) {
		t.Fatalf("counts passed, still listed as not seen: %v", rep.NotSeen)
	}
	rep, err = runExitAudit(exitAuditOpts{State: dir, Today: "2026-12-07", ResidentBytes: memsrc.ResidentBytes})
	if err != nil {
		t.Fatal(err)
	}
	if rep.LineStatsProvided || !slices.Contains(rep.NotSeen, exitAuditNotSeenLineStats) {
		t.Fatalf("no counts: provided %v, not seen %v", rep.LineStatsProvided, rep.NotSeen)
	}
	for _, bad := range []string{`{"Total":1,"Bogus":2}`, `{"Total":1} {"Total":2}`, `not json`, `null`, ` null `, `{"Total":1,"TailDropped":-1}`} {
		if _, err := runExitAudit(exitAuditOpts{State: dir, Today: "2026-12-07", ResidentBytes: memsrc.ResidentBytes, LineStats: write(bad)}); err == nil {
			t.Errorf("line stats %q accepted", bad)
		}
	}
}

func TestExitAuditKnownProjects(t *testing.T) {
	st := &store.State{Exits: &entry.Exits{Projects: []entry.KBProject{
		{ID: "kb-synth-1", Name: "Garden Beds", Aliases: []string{"beds", " "}},
		{ID: "kb-synth-2", Name: " Library Shelves "},
	}}}
	got := strings.Join(exitAuditKnownProjects(st), "|")
	if got != "kb-synth-1|Garden Beds|beds|kb-synth-2|Library Shelves" {
		t.Fatalf("known projects: %q", got)
	}
	if exitAuditKnownProjects(&store.State{}) != nil {
		t.Fatal("no exits state")
	}
}

// Whole lines left out over budget are listed as not seen only when the
// formatter's counts were not passed and the unified line switch was off.
func TestExitAuditNotSeenLineStats(t *testing.T) {
	const note = "over_budget_lines: whole lines left out over budget are not counted with the unified line switch off; pass -line-stats to report them"
	for _, c := range []struct {
		stats       *exitline.AuditStats
		unifiedLine bool
		want        bool
	}{
		{nil, false, true},
		{&exitline.AuditStats{OverBudgetDropped: 1}, false, false},
		{nil, true, false},
		{&exitline.AuditStats{}, true, false},
	} {
		got := exitAuditNotSeenFor(c.stats, c.unifiedLine)
		if slices.Contains(got, note) != c.want || len(got) != len(exitAuditNotSeen)+map[bool]int{true: 1}[c.want] {
			t.Errorf("stats %v unified %v: %v", c.stats != nil, c.unifiedLine, got)
		}
	}
}

func candidateLines(cands []memsrc.Candidate) []string {
	out := make([]string, 0, len(cands))
	for _, c := range cands {
		out = append(out, c.ID+" | "+c.Text)
	}
	return out
}

// The audit's per-turn list reads the overview exits by the
// applicability_merge rule, as the hub does: on, the restricted-space
// guardrail stays a guardrail and the agent-only profile is left out. The
// list also carries the hard ledger guardrail from the ledger sidecar.
func TestExitAuditPerTurnApplicabilityMergeOffAndOn(t *testing.T) {
	dir := writeOfflineExitFixture(t)
	st, src := loadOfflineExitFixture(t, dir)

	setApplicabilityMerge(t, overview.ApplicabilityMergeOff)
	off := candidateLines(exitAuditCandidates(st, src, offlineExitToday, "en", memsrc.ResidentBytes, ""))
	wantOff := []string{
		"lg-synth-frost | [界]Frost on the garden leaves is weather, not pests.",
		"ov:guardrail:synthgh | [界]Do not mistake dormant greenhouse cuttings for dead twigs.",
		"ov:profile:synthlib | [画]Library shelves on the north wall are sorted by spine colour.",
		"ov:pattern:synthkitchen | [原]Check the kitchen thermometer before proofing the dough.",
	}
	if !slices.Equal(off, wantOff) {
		t.Fatalf("merge off:\ngot  %q\nwant %q", off, wantOff)
	}
	rep, err := runExitAudit(exitAuditOpts{State: dir, Today: offlineExitToday, ResidentBytes: memsrc.ResidentBytes})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Exits[0].Lines != 4 || rep.Exits[0].Checked != 3 || !slices.Equal(rep.Exits[0].Unchecked, []string{"lg-synth-frost"}) {
		t.Fatalf("merge off, per turn: %+v", rep.Exits[0])
	}

	setApplicabilityMerge(t, overview.ApplicabilityMergeOn)
	on := candidateLines(exitAuditCandidates(st, src, offlineExitToday, "en", memsrc.ResidentBytes, ""))
	wantOn := []string{
		"lg-synth-frost | [界]Frost on the garden leaves is weather, not pests.",
		"ov:guardrail:synthgh | [界]Do not mistake dormant greenhouse cuttings for dead twigs.",
		"ov:pattern:synthkitchen | [原]Check the kitchen thermometer before proofing the dough.",
	}
	if !slices.Equal(on, wantOn) {
		t.Fatalf("merge on:\ngot  %q\nwant %q", on, wantOn)
	}
	rep, err = runExitAudit(exitAuditOpts{State: dir, Today: offlineExitToday, ResidentBytes: memsrc.ResidentBytes})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Exits[0].Lines != 3 || rep.Exits[0].Checked != 2 || !slices.Equal(rep.Exits[0].Unchecked, []string{"lg-synth-frost"}) {
		t.Fatalf("merge on, per turn: %+v", rep.Exits[0])
	}
}

// TestExitAuditWireApplicabilitySharedBoundaryAndHardCheck verifies that
// exit-audit recomputes wire applicability through the shared memsrc wire
// boundary (reusing offline exit sources and correction logs), surfaces
// omission/degradation/violation counts without entry text, and fails the
// wire_fold_violation hard check when fold violations are non-zero.
func TestExitAuditWireApplicabilitySharedBoundaryAndHardCheck(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	eOver := synthImportMainEntry("synth-garden")
	eOver.Origin = entry.SelfReport
	eOver.Scopes = []entry.Scope{{Kind: entry.ScopeGlobal}}
	eOver.Text = "Water the sunlit terracotta herbs before breakfast."
	st.S.Entries[eOver.ID] = eOver
	st.S.Entries["synth-library"] = synthImportMainEntry("synth-library")
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}

	// Clean run: WireAudit populated via shared wire boundary with zero violations.
	repClean, err := runExitAudit(exitAuditOpts{State: dir, Today: "2026-12-07", ResidentBytes: memsrc.ResidentBytes})
	if err != nil {
		t.Fatal(err)
	}
	if repClean.WireAudit == nil || repClean.WireAudit.Evaluated < 2 || repClean.WireAudit.TotalViolations() != 0 {
		t.Fatalf("clean wire audit = %+v, want Evaluated>=2 Violations=0", repClean.WireAudit)
	}

	// Append 33 user-grade place exclusions for synth-garden: shared wire boundary
	// records FoldViolationUserExclusions + NoSendIDs, failing wire_fold_violation.
	var evs []settle.ApplicabilityLogEvent
	for i := 0; i < 33; i++ {
		evs = append(evs, settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
			At:        "2026-12-06T10:00:00Z",
			Type:      settle.ApplicabilityNotHere,
			Group:     "synth-garden",
			Dimension: settle.CorrectionDimensionPlace,
			Place:     &settle.Place{System: settle.SystemPersona, Project: fmt.Sprintf("plot-%02d", i)},
			By:        settle.ApplicabilityByUser,
			Basis:     settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: entry.SrcAssistant, Ref: fmt.Sprintf("chats/synth-said-%02d", i), Day: "2026-12-06", N: 1},
		}))
	}
	if _, _, err := store.AppendApplicabilityCorrections(dir, evs); err != nil {
		t.Fatal(err)
	}

	before := snapshotTree(t, dir)
	repFail, err := runExitAudit(exitAuditOpts{State: dir, Today: "2026-12-07", ResidentBytes: memsrc.ResidentBytes})
	if err != nil {
		t.Fatal(err)
	}
	if after := snapshotTree(t, dir); after != before {
		t.Fatal("wire audit modified state directory")
	}
	if repFail.WireAudit == nil {
		t.Fatal("expected WireAudit on report")
	}
	if repFail.WireAudit.NoSend < 1 || repFail.WireAudit.UserExclusionsOver32 != 1 ||
		repFail.WireAudit.Violations[settle.FoldViolationUserExclusions] != 1 ||
		!slices.Contains(repFail.WireAudit.NoSendIDs, "synth-garden") {
		t.Fatalf("unexpected WireAudit counts: %+v", repFail.WireAudit)
	}
	wireJSON, _ := json.Marshal(repFail.WireAudit)
	if strings.Contains(string(wireJSON), "terracotta herbs") {
		t.Fatalf("WireAudit JSON must never carry entry text: %s", string(wireJSON))
	}
	if repFail.Pass {
		t.Fatalf("report must fail on non-zero wire_fold_violation: %+v", repFail.Failures)
	}
	foundHard := false
	for _, f := range repFail.Failures {
		if f.Check == exitaudit.CheckWireFoldViolation && f.Count == 1 {
			foundHard = true
		}
	}
	if !foundHard {
		t.Fatalf("missing %s=1 hard check failure: %+v", exitaudit.CheckWireFoldViolation, repFail.Failures)
	}
	if err := exitAuditCmd([]string{"-state", dir, "-today", "2026-12-07", "-resident-bytes", "1400"}); !errors.Is(err, ErrExitAuditFailed) {
		t.Fatalf("exitAuditCmd must return ErrExitAuditFailed on wire fold violation, got %v", err)
	}
}

// TestExitAuditWireHubCapsAssumptionFlag verifies -wire-hub-caps parsing,
// reporting of wire_assumptions in the audit JSON, and switching HubReincluded
// behavior (triggering exclusion_not_expressible omission when reincluded is absent).
func TestExitAuditWireHubCapsAssumptionFlag(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	e := synthImportMainEntry("synth-garden")
	e.Origin = entry.SelfReport
	e.Scopes = []entry.Scope{{Kind: entry.ScopeGlobal}}
	e.Text = "Water the sunlit terracotta herbs before breakfast."
	st.S.Entries[e.ID] = e
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	evs := []settle.ApplicabilityLogEvent{
		settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
			At:        "2026-12-05T10:00:00Z",
			Type:      settle.ApplicabilityNotHere,
			Group:     "synth-garden",
			Dimension: settle.CorrectionDimensionPlace,
			Place:     &settle.Place{System: settle.SystemPersona, Space: "botanical"},
			By:        settle.ApplicabilityByUser,
			Basis:     settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: entry.SrcAssistant, Ref: "chats/synth-excl", Day: "2026-12-05", N: 1},
		}),
		settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
			At:        "2026-12-06T10:00:00Z",
			Type:      settle.ApplicabilityHereToo,
			Group:     "synth-garden",
			Dimension: settle.CorrectionDimensionPlace,
			Place:     &settle.Place{System: settle.SystemPersona, Space: "botanical", Project: "orchard-alpha"},
			By:        settle.ApplicabilityByUser,
			Basis:     settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: entry.SrcAssistant, Ref: "chats/synth-reinc", Day: "2026-12-06", N: 1},
		}),
	}
	if _, _, err := store.AppendApplicabilityCorrections(dir, evs); err != nil {
		t.Fatal(err)
	}

	// 1. Default assumes both capabilities (HubReincluded=true): entry attaches.
	repBoth, err := runExitAudit(exitAuditOpts{State: dir, Today: "2026-12-07", ResidentBytes: memsrc.ResidentBytes})
	if err != nil {
		t.Fatal(err)
	}
	if repBoth.WireAssumptions == nil || !repBoth.WireAssumptions.HubReincluded ||
		!slices.Equal(repBoth.WireAssumptions.HubCapabilities, []string{memsrc.HubCapMemoryApplicability, memsrc.HubCapMemoryApplicabilityReincluded}) {
		t.Fatalf("default WireAssumptions = %+v, want both caps + HubReincluded=true", repBoth.WireAssumptions)
	}
	if repBoth.WireAudit == nil || repBoth.WireAudit.NoSend != 0 || repBoth.WireAudit.Attached != 1 {
		t.Fatalf("both caps WireAudit = %+v, want Attached=1 NoSend=0", repBoth.WireAudit)
	}

	// 2. memory_applicability ONLY (HubReincluded=false): exclusion_not_expressible omits whole entry.
	repAppOnly, err := runExitAudit(exitAuditOpts{
		State: dir, Today: "2026-12-07", ResidentBytes: memsrc.ResidentBytes,
		WireHubCaps: memsrc.HubCapMemoryApplicability,
	})
	if err != nil {
		t.Fatal(err)
	}
	if repAppOnly.WireAssumptions == nil || repAppOnly.WireAssumptions.HubReincluded ||
		!slices.Equal(repAppOnly.WireAssumptions.HubCapabilities, []string{memsrc.HubCapMemoryApplicability}) {
		t.Fatalf("app-only WireAssumptions = %+v", repAppOnly.WireAssumptions)
	}
	if repAppOnly.WireAudit == nil || repAppOnly.WireAudit.NoSend != 1 ||
		repAppOnly.WireAudit.NoSendReasons[memsrc.WireNoSendExclusionNotExpressible] != 1 {
		t.Fatalf("app-only WireAudit = %+v, want NoSend=1 exclusion_not_expressible=1", repAppOnly.WireAudit)
	}

	// 3. none: assumes no wire applicability capability -> WireAudit is nil, assumptions record [].
	repNone, err := runExitAudit(exitAuditOpts{
		State: dir, Today: "2026-12-07", ResidentBytes: memsrc.ResidentBytes,
		WireHubCaps: "none",
	})
	if err != nil {
		t.Fatal(err)
	}
	if repNone.WireAssumptions == nil || repNone.WireAssumptions.HubReincluded || len(repNone.WireAssumptions.HubCapabilities) != 0 {
		t.Fatalf("none WireAssumptions = %+v, want empty caps", repNone.WireAssumptions)
	}
	if repNone.WireAudit != nil {
		t.Fatalf("none WireAudit must be nil, got %+v", repNone.WireAudit)
	}

	// 4. Unknown capability token fails loudly.
	if _, err := runExitAudit(exitAuditOpts{
		State: dir, Today: "2026-12-07", ResidentBytes: memsrc.ResidentBytes,
		WireHubCaps: "bogus_cap",
	}); err == nil || !strings.Contains(err.Error(), "-wire-hub-caps") {
		t.Fatalf("expected -wire-hub-caps error for unknown cap, got %v", err)
	}
}
