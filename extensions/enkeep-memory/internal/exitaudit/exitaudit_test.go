package exitaudit

import (
	"encoding/json"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
)

// Every value here is synthetic: synth-* ids and garden, library and kitchen
// sentences.

const auditToday = "2026-12-07"

func synthEntry(id, text string) *entry.Entry {
	return &entry.Entry{
		ID: id, Facet: entry.Interaction, Kind: entry.KindRule, Status: entry.Stable, Origin: entry.Behavior,
		Text: text, First: "2026-12-01", Last: "2026-12-01",
		Evidence: []entry.Evidence{{Source: entry.SrcAssistant, Ref: "chats/synth-said-" + id, Day: "2026-12-01",
			Who: entry.WhoSelf, Role: "user", SessionClass: entry.SessionDirectHuman}},
	}
}

func entriesOf(es ...*entry.Entry) map[string]*entry.Entry {
	m := map[string]*entry.Entry{}
	for _, e := range es {
		m[e.ID] = e
	}
	return m
}

func perTurn(lines ...Line) Exit {
	return Exit{
		Name:  "per_turn",
		Facts: settle.SessionFacts{Place: settle.Place{System: settle.SystemPersona}, MainConversation: true, Actor: settle.ActorMain, Now: auditToday},
		Room:  1400,
		Lines: lines,
	}
}

func line(id, text string, entries ...string) Line {
	return Line{ID: id, Text: text, Entries: entries}
}

func synthEvent(id, group string, by settle.ApplicabilityLogBy, typ settle.ApplicabilityCorrectionType) settle.ApplicabilityLogEvent {
	ev := settle.ApplicabilityLogEvent{
		V: settle.ApplicabilityLogVersion, ID: id, At: "2026-12-06T10:00:00Z", Type: typ, Group: group, By: by,
		Basis: settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: entry.SrcAssistant, Ref: "chats/synth-said-" + id, Day: "2026-12-06"},
	}
	if by == settle.ApplicabilityByReading {
		ev.Basis = settle.ApplicabilityBasis{Kind: settle.BasisDraftRuling, Ref: "notes/synth-row-" + id, Day: "2026-12-06"}
	}
	return ev
}

func actorMainNarrowing(id, group string, by settle.ApplicabilityLogBy) settle.ApplicabilityLogEvent {
	ev := synthEvent(id, group, by, settle.ApplicabilityNotHere)
	ev.Dimension = settle.CorrectionDimensionActor
	ev.Actor = settle.ActorMain
	return ev
}

func placeEvent(id, group string, typ settle.ApplicabilityCorrectionType, p settle.Place) settle.ApplicabilityLogEvent {
	ev := synthEvent(id, group, settle.ApplicabilityByUser, typ)
	ev.Dimension = settle.CorrectionDimensionPlace
	ev.Place = &p
	return ev
}

func hasFailure(r Report, check string, n int) bool {
	for _, f := range r.Failures {
		if f.Check == check {
			return f.Count == n
		}
	}
	return n == 0
}

func TestRunPerTurnReadings(t *testing.T) {
	garden := synthEntry("synth-garden", "Water the garden beds before noon.")
	library := synthEntry("synth-library", "Return library books on Fridays.")
	kitchen := synthEntry("synth-kitchen", "Wipe the kitchen counter after baking.")
	lines := []Line{
		line("synth-garden", "Water the garden beds before noon.", "synth-garden"),
		line("synth-library", "Return library books on Fridays.", "synth-library"),
		line("lr-synth-1", "Tidy the garden shed and the kitchen.", "synth-garden", "synth-kitchen"),
		line("pc-synth-1", "Likes quiet library mornings."),
	}
	rep := Run(Input{
		Today:   auditToday,
		Exits:   []Exit{perTurn(lines...)},
		Entries: entriesOf(garden, library, kitchen),
		Log:     []settle.ApplicabilityLogEvent{actorMainNarrowing("ac-synth-1", "synth-library", settle.ApplicabilityByUser)},
	})
	x := rep.Exits[0]
	wantBytes := 0
	for _, l := range lines {
		wantBytes += len(l.Text) + 1
	}
	if x.Lines != 4 || x.Bytes != wantBytes || x.Room != 1400 {
		t.Fatalf("measure: lines %d bytes %d (want %d) room %d", x.Lines, x.Bytes, wantBytes, x.Room)
	}
	if len(x.Mismatch) != 1 || x.Mismatch[0].Line != "synth-library" || x.Mismatch[0].Reason != string(settle.HideActorCorrected) {
		t.Fatalf("mismatch: %+v", x.Mismatch)
	}
	if len(x.Unchecked) != 1 || x.Unchecked[0] != "pc-synth-1" || x.Checked != 3 {
		t.Fatalf("checked %d unchecked %v", x.Checked, x.Unchecked)
	}
	if rep.LinesChecked != 3 || rep.LinesUnchecked != 1 || rep.ReadingsFit || rep.Pass {
		t.Fatalf("summary: %d/%d fit=%v pass=%v", rep.LinesChecked, rep.LinesUnchecked, rep.ReadingsFit, rep.Pass)
	}
	if !hasFailure(rep, CheckMismatch, 1) || len(x.MemberDetail) != 0 {
		t.Fatalf("failures %+v detail %+v", rep.Failures, x.MemberDetail)
	}
	// The user's narrowing still holds: no regression.
	if rep.Regression.Answers != 1 || len(rep.Regression.Violations) != 0 || rep.Regression.Probes != 1 {
		t.Fatalf("regression: %+v", rep.Regression)
	}
	if rep.LineStatsProvided || rep.LineStats != nil {
		t.Fatalf("line stats reported without input")
	}
}

func TestRunUncheckedLineKeepsReadingsFromFitting(t *testing.T) {
	garden := synthEntry("synth-garden", "Water the garden beds before noon.")
	in := Input{Today: auditToday, Entries: entriesOf(garden)}
	in.Exits = []Exit{perTurn(line("synth-garden", "Water the garden beds before noon.", "synth-garden"))}
	rep := Run(in)
	if !rep.Pass || !rep.ReadingsFit || rep.LinesChecked != 1 || rep.LinesUnchecked != 0 || len(rep.Failures) != 0 {
		t.Fatalf("clean run: %+v", rep)
	}
	// One line with nothing under it: not a failure, but the readings can
	// no longer be said to fit.
	in.Exits = []Exit{perTurn(line("synth-garden", "Water the garden beds before noon.", "synth-garden"), line("pc-synth-2", "Enjoys the kitchen radio."))}
	rep = Run(in)
	if !rep.Pass || rep.ReadingsFit || rep.LinesUnchecked != 1 {
		t.Fatalf("unchecked run: pass=%v fit=%v unchecked=%d", rep.Pass, rep.ReadingsFit, rep.LinesUnchecked)
	}
}

func TestRunConditionDropped(t *testing.T) {
	garden := synthEntry("synth-garden", "Water the garden beds before noon.")
	garden.Exception = "unless it rained overnight"
	library := synthEntry("synth-library", "Return library books on Fridays.")
	library.Situation = "when the reading room is closed"
	kitchen := synthEntry("synth-kitchen", "Wipe the kitchen counter after baking.")
	kitchen.Exception = "unless the oven is still on"
	rep := Run(Input{Today: auditToday, Entries: entriesOf(garden, library, kitchen), Exits: []Exit{perTurn(
		line("synth-garden", "Water the garden beds before noon.", "synth-garden"),
		line("synth-library", "Return library books on Fridays.", "synth-library"),
		line("synth-kitchen", "Wipe the kitchen counter after baking.（例外：unless the oven is still on）", "synth-kitchen"),
	)}})
	got := map[string]string{}
	for _, f := range rep.Exits[0].ConditionDropped {
		got[f.Line] = f.Detail
	}
	if len(got) != 2 || got["synth-garden"] != "exception" || got["synth-library"] != "situation" {
		t.Fatalf("condition dropped: %+v", rep.Exits[0].ConditionDropped)
	}
	if !hasFailure(rep, CheckConditionDropped, 2) {
		t.Fatalf("failures: %+v", rep.Failures)
	}
}

func TestRunExpiredLine(t *testing.T) {
	garden := synthEntry("synth-garden", "Cover the garden beds this autumn.")
	garden.Vt = &entry.ValidTime{F: "2026-09-01", T: "2026-11-20", P: entry.VTPrecDay, B: entry.VTBasisStated}
	rep := Run(Input{Today: auditToday, Entries: entriesOf(garden), Exits: []Exit{perTurn(
		line("synth-garden", "Cover the garden beds this autumn.", "synth-garden"),
	)}})
	x := rep.Exits[0]
	if len(x.Expired) != 1 || x.Expired[0].Line != "synth-garden" || len(x.Mismatch) != 0 {
		t.Fatalf("expired %+v mismatch %+v", x.Expired, x.Mismatch)
	}
	if !hasFailure(rep, CheckExpired, 1) || rep.Pass {
		t.Fatalf("failures: %+v", rep.Failures)
	}
}

func TestDanglingPhrases(t *testing.T) {
	for _, c := range []struct {
		text   string
		phrase string
		marked bool
	}{
		{"Keep the kitchen tidy in this workspace.", "this workspace", false},
		{"在本系统（出处不明）里给花园浇水。", "本系统", true},
		{"Water the beds in this system (source place unspecified).", "this system", true},
		{"The garden gate is here.", "here", false},
		{"图书馆的书放在这里。", "这里", false},
		{"Adhere to the library quiet hours.", "", false},
		{"Somewhere in the kitchen there is a timer.", "", false},
		{"Sweep the garden path.", "", false},
	} {
		p, marked := danglingPhrase(c.text)
		if p != c.phrase || marked != c.marked {
			t.Errorf("%q: got %q/%v want %q/%v", c.text, p, marked, c.phrase, c.marked)
		}
	}
}

func TestRunDanglingCountsMarkedLines(t *testing.T) {
	garden := synthEntry("synth-garden", "Keep the kitchen tidy in this workspace.")
	library := synthEntry("synth-library", "在本系统（出处不明）里给花园浇水。")
	rep := Run(Input{Today: auditToday, Entries: entriesOf(garden, library), Exits: []Exit{perTurn(
		line("synth-garden", "Keep the kitchen tidy in this workspace.", "synth-garden"),
		line("synth-library", "在本系统（出处不明）里给花园浇水。", "synth-library"),
	)}})
	x := rep.Exits[0]
	if len(x.Dangling) != 1 || len(x.DanglingMarked) != 1 || x.DanglingMarked[0].Line != "synth-library" {
		t.Fatalf("dangling %+v marked %+v", x.Dangling, x.DanglingMarked)
	}
	// A line with the unresolved-place note still counts as dangling.
	if !hasFailure(rep, CheckDangling, 2) || rep.Pass {
		t.Fatalf("failures: %+v", rep.Failures)
	}
}

// The birth-channel mapping is pinned here and keeps this test when it moves
// to the shared function.
func TestBornOfTable(t *testing.T) {
	for _, c := range []struct {
		origin entry.Origin
		trust  string
		want   string
	}{
		{entry.SelfReport, "", entry.ClaimBornAboutMe},
		{entry.FromOnboarding, "", entry.ClaimBornOnboarding},
		{entry.Seed, entry.SeedTrustUserConfirmed, entry.ClaimBornSeedConfirmed},
		{entry.Seed, " USER_CONFIRMED ", entry.ClaimBornSeedConfirmed},
		{entry.Seed, "hypothesis", entry.ClaimBornSeedOther},
		{entry.Seed, "", entry.ClaimBornSeedOther},
		{entry.Behavior, "", ""},
	} {
		if got := bornOf(&entry.Entry{Origin: c.origin, TrustLevel: c.trust}); got != c.want {
			t.Errorf("%s/%q: got %q want %q", c.origin, c.trust, got, c.want)
		}
	}
	if bornOf(nil) != "" {
		t.Fatal("nil entry")
	}
}

func TestLogReportGradesAndBases(t *testing.T) {
	garden := synthEntry("synth-garden", "Water the garden beds before noon.")
	phone := actorMainNarrowing("ac-synth-p", "synth-garden", settle.ApplicabilityByUser)
	phone.Basis = settle.ApplicabilityBasis{Kind: settle.BasisPhoneConfirmed, Ref: "phone/synth-confirm-1", Day: "2026-12-06"}
	chat := actorMainNarrowing("ac-synth-c", "synth-garden", settle.ApplicabilityByUser)
	chat.Basis.Source = entry.SrcChat
	relayed := actorMainNarrowing("ac-synth-r", "synth-garden", settle.ApplicabilityByUser)
	relayed.Basis.Kind = settle.BasisSupervisorRelayed
	said := actorMainNarrowing("ac-synth-s", "synth-garden", settle.ApplicabilityByUser)
	reading := actorMainNarrowing("ac-synth-d", "synth-gone", settle.ApplicabilityByReading)
	readingRevoke := synthEvent("ac-synth-x", "synth-garden", settle.ApplicabilityByReading, settle.ApplicabilityRevoke)
	readingRevoke.Revokes = "ac-synth-s"
	periodic := actorMainNarrowing("ac-synth-w", "synth-garden", settle.ApplicabilityByPeriodic)
	rep := Run(Input{
		Today:     auditToday,
		Entries:   entriesOf(garden),
		Log:       []settle.ApplicabilityLogEvent{phone, chat, relayed, said, reading, readingRevoke, periodic},
		LogIssues: []settle.ApplicabilityLogIssue{{Line: 3, Reason: "bad json"}, {Line: 9, Reason: "line too long", Stopped: true}},
	})
	l := rep.Log
	if l.Events != 7 || l.User != 4 || l.Reading != 2 || l.Periodic != 1 || l.ReadingRevokesOfUser != 1 {
		t.Fatalf("grades: %+v", l)
	}
	if len(l.UserNotMain) != 1 || l.UserNotMain[0].Event != "ac-synth-c" {
		t.Fatalf("user not main: %+v", l.UserNotMain)
	}
	if len(l.SupervisorRelayed) != 1 || l.SupervisorRelayed[0].Event != "ac-synth-r" {
		t.Fatalf("relayed: %+v", l.SupervisorRelayed)
	}
	if len(l.MissingGroups) != 1 || l.MissingGroups[0].Group != "synth-gone" {
		t.Fatalf("missing groups: %+v", l.MissingGroups)
	}
	if len(l.Unreadable) != 2 || !l.Stopped {
		t.Fatalf("unreadable: %+v stopped=%v", l.Unreadable, l.Stopped)
	}
	if !hasFailure(rep, CheckLogUnreadable, 2) || !hasFailure(rep, CheckGroupMissing, 1) {
		t.Fatalf("failures: %+v", rep.Failures)
	}
	// The reading revoke of a user event does not retire it; the reading
	// event is never a standard answer.
	if rep.Regression.Answers != 4 {
		t.Fatalf("answers: %d", rep.Regression.Answers)
	}
}

func TestRegressionRevokedAnswerIsDropped(t *testing.T) {
	garden := synthEntry("synth-garden", "Water the garden beds before noon.")
	n := actorMainNarrowing("ac-synth-1", "synth-garden", settle.ApplicabilityByUser)
	rv := synthEvent("ac-synth-2", "synth-garden", settle.ApplicabilityByUser, settle.ApplicabilityRevoke)
	rv.Revokes = "ac-synth-1"
	rep := Run(Input{Today: auditToday, Entries: entriesOf(garden), Log: []settle.ApplicabilityLogEvent{n, rv}})
	if rep.Regression.Answers != 0 || rep.Regression.Probes != 0 {
		t.Fatalf("revoked answer still checked: %+v", rep.Regression)
	}
	// Revoking the revoke brings the answer back.
	rv2 := synthEvent("ac-synth-3", "synth-garden", settle.ApplicabilityByUser, settle.ApplicabilityRevoke)
	rv2.Revokes = "ac-synth-2"
	rep = Run(Input{Today: auditToday, Entries: entriesOf(garden), Log: []settle.ApplicabilityLogEvent{n, rv, rv2}})
	if rep.Regression.Answers != 1 || len(rep.Regression.Violations) != 0 {
		t.Fatalf("restored answer: %+v", rep.Regression)
	}
}

func TestRegressionLaterAnswerSupersedes(t *testing.T) {
	garden := synthEntry("synth-garden", "Water the garden beds before noon.")
	alpha := settle.Place{System: settle.SystemPersona, Project: "project-alpha"}
	root := settle.Place{System: settle.SystemPersona}
	rep := Run(Input{Today: auditToday, Entries: entriesOf(garden), Log: []settle.ApplicabilityLogEvent{
		placeEvent("ac-synth-1", "synth-garden", settle.ApplicabilityNotHere, alpha),
		placeEvent("ac-synth-2", "synth-garden", settle.ApplicabilityHereToo, root),
	}})
	if rep.Regression.Answers != 2 || rep.Regression.Superseded != 1 || len(rep.Regression.Violations) != 0 {
		t.Fatalf("superseded: %+v", rep.Regression)
	}
	if !placeReaches(root, alpha) || placeReaches(alpha, root) || placeReaches(settle.Place{System: settle.SystemPersona, Task: "t"}, alpha) {
		t.Fatal("place reach")
	}
}

// A later change that rewrites an entry into a new one (the old one merged
// away) leaves the user's past correction with nothing to hold on: it is
// caught and reported with its session, and the run fails.
func TestRegressionCatchesRewrittenEntry(t *testing.T) {
	old := synthEntry("synth-library", "Return library books on Fridays.")
	old.MergedInto = "synth-library-rw"
	rewritten := synthEntry("synth-library-rw", "Return library books every Friday.")
	rep := Run(Input{
		Today:   auditToday,
		Entries: entriesOf(old, rewritten),
		Exits:   []Exit{perTurn(line("synth-library-rw", "Return library books every Friday.", "synth-library-rw"))},
		Log:     []settle.ApplicabilityLogEvent{actorMainNarrowing("ac-synth-1", "synth-library", settle.ApplicabilityByUser)},
	})
	u := rep.Regression.Unverifiable
	if len(u) != 1 || u[0].Event != "ac-synth-1" || u[0].Group != "synth-library" || u[0].Session == nil || u[0].Session.Actor != settle.ActorMain || u[0].Expect != "hidden" {
		t.Fatalf("unverifiable: %+v", u)
	}
	if rep.Pass || !hasFailure(rep, CheckUnverifiable, 1) || !hasFailure(rep, CheckGroupMissing, 1) {
		t.Fatalf("failures: %+v", rep.Failures)
	}
}

func TestVerdictReadsOnlyTheAnswersDimension(t *testing.T) {
	shown := settle.MatchResult{Shown: true}
	hid := func(r settle.HideReason) settle.MatchResult { return settle.MatchResult{Reason: r} }
	place := settle.CorrectionDimensionPlace
	actor := settle.CorrectionDimensionActor
	ans := func(dim settle.CorrectionDimension, typ settle.ApplicabilityCorrectionType) answer {
		return answer{ev: settle.ApplicabilityLogEvent{Type: typ}, dim: dim}
	}
	for _, c := range []struct {
		dim  settle.CorrectionDimension
		typ  settle.ApplicabilityCorrectionType
		m    settle.MatchResult
		want string
	}{
		{place, settle.ApplicabilityNotHere, shown, verdictViolation},
		{place, settle.ApplicabilityNotHere, hid(settle.HidePlaceCorrected), verdictHolds},
		{place, settle.ApplicabilityNotHere, hid(settle.HidePlaceMismatch), verdictHolds},
		{place, settle.ApplicabilityNotHere, hid(settle.HideActorCorrected), verdictUndetermined},
		{place, settle.ApplicabilityNotHere, hid(settle.HideExpired), verdictExpired},
		{place, settle.ApplicabilityHereToo, shown, verdictHolds},
		{place, settle.ApplicabilityHereToo, hid(settle.HidePlaceMismatch), verdictViolation},
		{place, settle.ApplicabilityHereToo, hid(settle.HideActorMismatch), verdictUndetermined},
		{place, settle.ApplicabilityHereToo, hid(settle.HideExpired), verdictExpired},
		{actor, settle.ApplicabilityNotHere, hid(settle.HideActorCorrected), verdictHolds},
		{actor, settle.ApplicabilityNotHere, hid(settle.HidePlaceCorrected), verdictUndetermined},
		{actor, settle.ApplicabilityNotHere, shown, verdictViolation},
		{actor, settle.ApplicabilityHereToo, hid(settle.HideActorMismatch), verdictViolation},
		{actor, settle.ApplicabilityHereToo, hid(settle.HidePlaceMismatch), verdictUndetermined},
	} {
		if got := verdict(ans(c.dim, c.typ), c.m); got != c.want {
			t.Errorf("%s %s %+v: got %s want %s", c.dim, c.typ, c.m, got, c.want)
		}
	}
}

func TestRunIsDeterministicAndPassesLineStats(t *testing.T) {
	garden := synthEntry("synth-garden", "Water the garden beds before noon.")
	library := synthEntry("synth-library", "Return library books on Fridays.")
	stats := &LineStats{Total: 3, Emitted: 2, OverBudgetDropped: 1, TailTrimmed: 1, DroppedIDs: []string{"synth-kitchen"}}
	in := Input{
		Today:     auditToday,
		Entries:   entriesOf(garden, library),
		Exits:     []Exit{perTurn(line("synth-garden", "Water the garden beds before noon.", "synth-garden"), line("synth-library", "Return library books on Fridays.", "synth-library"))},
		Log:       []settle.ApplicabilityLogEvent{actorMainNarrowing("ac-synth-1", "synth-library", settle.ApplicabilityByUser)},
		LineStats: stats,
	}
	a, err := json.Marshal(Run(in))
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(Run(in))
	if err != nil {
		t.Fatal(err)
	}
	if string(a) != string(b) {
		t.Fatalf("two runs differ:\n%s\n%s", a, b)
	}
	rep := Run(in)
	if !rep.LineStatsProvided || rep.LineStats.OverBudgetDropped != 1 || rep.LineStats.DroppedIDs[0] != "synth-kitchen" {
		t.Fatalf("line stats: %+v", rep.LineStats)
	}
}
