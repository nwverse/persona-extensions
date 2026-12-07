package settle

import (
	"errors"
	"reflect"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

// Read-path cases for the claims store (design 68 sections 4.1-4.4). Every
// expectation is written by hand from the design; the data is synthetic.

type obsSpec struct {
	key  entry.ClaimKey
	sit  string
	exc  string
	unit string
	day  string
	chg  bool
	rows []entry.ClaimCoord
}

func buildClaims(t *testing.T, specs ...obsSpec) *entry.Claims {
	t.Helper()
	c := entry.NewClaims()
	for _, s := range specs {
		o, err := entry.NewClaimObs(s.key, s.sit, s.exc, s.unit, s.day, s.chg, s.rows)
		if err != nil {
			t.Fatalf("NewClaimObs: %v", err)
		}
		if _, err := c.Observe(o); err != nil {
			t.Fatalf("Observe: %v", err)
		}
	}
	return c
}

func mainRow() entry.ClaimCoord {
	return entry.ClaimCoord{S: "S1", Cls: string(entry.SessionDirectHuman), Ro: "user"}
}

func wsRow(ws string) entry.ClaimCoord {
	return entry.ClaimCoord{S: "S1", Ws: ws, Cls: string(entry.SessionDirectHuman), Ro: "user"}
}

func agentRow(ws string) entry.ClaimCoord {
	return entry.ClaimCoord{S: "S3", Ws: ws, Cls: string(entry.SessionCodingAgent), Ro: "user"}
}

func scGlobal() []entry.ClaimScope { return []entry.ClaimScope{{K: entry.ScopeGlobal}} }

func scProject(n string) []entry.ClaimScope {
	return []entry.ClaimScope{{K: entry.ScopeProject, N: n}}
}

func sessMain(now string) SessionFacts {
	return SessionFacts{Place: Place{System: SystemPersona}, MainConversation: true, Actor: ActorMain, Now: now}
}

func sessProject(p, now string) SessionFacts {
	return SessionFacts{Place: Place{System: SystemPersona, Project: p}, Actor: ActorWorker, Now: now}
}

func readOne(t *testing.T, c *entry.Claims, ctx ClaimsContext) ClaimsReading {
	t.Helper()
	return ReadClaims(c, ctx)
}

type want struct {
	shown bool
	cite  bool
}

func expectMatch(t *testing.T, label string, r ClaimsReading, f SessionFacts, w want) MatchResult {
	t.Helper()
	got := MatchClaims(r, f)
	if got.Shown != w.shown || (got.Shown && got.Cite != w.cite) {
		t.Fatalf("%s: shown=%v cite=%v (reason %q %q), want shown=%v cite=%v",
			label, got.Shown, got.Cite, got.Reason, got.Detail, w.shown, w.cite)
	}
	return got
}

const now15 = "2026-12-15"

// --- 4.1 LegacyDefaultGlobal per group ---

func TestClaims41ChannelAboutMeDefaultGlobalIsUnlimited(t *testing.T) {
	c := buildClaims(t, obsSpec{
		key:  entry.ClaimKey{Sc: scGlobal(), Ss: entry.ClaimDefaulted, B: entry.ClaimBornAboutMe},
		unit: "chats/synth-main", day: "2026-12-01", rows: []entry.ClaimCoord{mainRow()},
	})
	r := readOne(t, c, ClaimsContext{ID: "synth-e1"})
	if v := r.Groups[0].App.Place.Value; v != TriUnlimited {
		t.Fatalf("about-me default global: place %s, want unlimited", v)
	}
	expectMatch(t, "beta", r, sessProject("project-beta", now15), want{shown: true, cite: false})
}

func TestClaims41DirectStatedGlobalOnlyWhenStated(t *testing.T) {
	cases := []struct {
		ss   string
		d    bool
		want TriState
	}{
		{entry.ClaimStated, true, TriUnlimited},
		{entry.ClaimStated, false, TriUnstated},
		{entry.ClaimPre21, true, TriUnstated},
		{entry.ClaimDefaulted, true, TriUnstated},
		{entry.ClaimLegacy, true, TriUnstated},
	}
	for _, tc := range cases {
		c := buildClaims(t, obsSpec{
			key:  entry.ClaimKey{Sc: scGlobal(), Ss: tc.ss, D: tc.d},
			unit: "chats/synth-main", day: "2026-12-01", rows: []entry.ClaimCoord{mainRow()},
		})
		r := readOne(t, c, ClaimsContext{ID: "synth-e2"})
		if v := r.Groups[0].App.Place.Value; v != tc.want {
			t.Fatalf("ss=%s d=%v: place %s want %s", tc.ss, tc.d, v, tc.want)
		}
	}
}

func TestClaims41LegacyGroups(t *testing.T) {
	// A legacy about-me group whose rows all come from the channel (written
	// at freeze) is unlimited.
	about := &entry.Entry{
		ID: "synth-l1", Count: 1, Origin: entry.SelfReport, Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{Source: entry.SrcAbout, Ref: "about/me", Day: "2026-11-01", Role: "user"}},
	}
	c, err := entry.LegacyClaims(about, entry.ClaimBornAboutMe)
	if err != nil {
		t.Fatal(err)
	}
	r := readOne(t, c, ClaimsContext{ID: about.ID})
	if v := r.Groups[0].App.Place.Value; v != TriUnlimited {
		t.Fatalf("legacy about-me: %s", v)
	}
	// Counter-example: an about-me host merged with a behaviour row whose
	// entry scope became global. The global may have come from either side,
	// so the group reads as unknown: carried, with the tail outside W.
	merged := &entry.Entry{
		ID: "synth-l3", Count: 2, Origin: entry.SelfReport, Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{
			{Source: entry.SrcAbout, Ref: "about/me", Day: "2026-11-01", Role: "user"},
			{Source: "S1", Ref: "chats/synth-w", Day: "2026-11-02", Workspace: "project-w", SessionClass: entry.SessionDirectHuman, Role: "user"},
		},
	}
	cm, err := entry.LegacyClaims(merged, entry.ClaimBornAboutMe)
	if err != nil {
		t.Fatal(err)
	}
	rm := readOne(t, cm, ClaimsContext{ID: merged.ID})
	if v := rm.Groups[0].App.Place.Value; v != TriUnstated || rm.Groups[0].Group.K.B != "" {
		t.Fatalf("merged about-me host: %s born %q, want unstated without born", v, rm.Groups[0].Group.K.B)
	}
	expectMatch(t, "merged beta", rm, sessProject("project-beta", now15), want{shown: true, cite: true})
	expectMatch(t, "merged w", rm, sessProject("project-w", now15), want{shown: true, cite: false})
	// A legacy behaviour global (no channel) is unknown: carried with the tail
	// outside the place it was said, without it inside.
	beh := &entry.Entry{
		ID: "synth-l2", Count: 1, Origin: entry.Behavior, Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{Source: "S1", Ref: "chats/synth-w", Day: "2026-11-01", Workspace: "project-alpha", SessionClass: entry.SessionDirectHuman, Role: "user"}},
	}
	c2, _ := entry.LegacyClaims(beh, "")
	r2 := readOne(t, c2, ClaimsContext{ID: beh.ID})
	if v := r2.Groups[0].App.Place.Value; v != TriUnstated {
		t.Fatalf("legacy behaviour global: %s", v)
	}
	expectMatch(t, "beta", r2, sessProject("project-beta", now15), want{shown: true, cite: true})
	expectMatch(t, "alpha", r2, sessProject("project-alpha", now15), want{shown: true, cite: false})
}

func TestClaims41SeedChannelNeedsCurrentSystem(t *testing.T) {
	seedRow := entry.ClaimCoord{S: "seed"}
	key := entry.ClaimKey{Sc: scGlobal(), Ss: entry.ClaimStated, B: entry.ClaimBornSeedConfirmed}
	own := buildClaims(t, obsSpec{key: key, unit: "seed/persona/synth-s1", day: "2026-12-01", rows: []entry.ClaimCoord{seedRow}})
	if v := readOne(t, own, ClaimsContext{}).Groups[0].App.Place.Value; v != TriUnlimited {
		t.Fatalf("current-system confirmed seed global: %s", v)
	}
	ext := buildClaims(t, obsSpec{key: key, unit: "seed/legacy-platform/synth-s2", day: "2026-12-01", rows: []entry.ClaimCoord{seedRow}})
	if v := readOne(t, ext, ClaimsContext{}).Groups[0].App.Place.Value; v != TriUnstated {
		t.Fatalf("external confirmed seed global must be unknown: %s", v)
	}
	other := entry.ClaimKey{Sc: scGlobal(), Ss: entry.ClaimStated, B: entry.ClaimBornSeedOther}
	hyp := buildClaims(t, obsSpec{key: other, unit: "seed/persona/synth-s3", day: "2026-12-01", rows: []entry.ClaimCoord{seedRow}})
	if v := readOne(t, hyp, ClaimsContext{}).Groups[0].App.Place.Value; v != TriUnstated {
		t.Fatalf("unconfirmed seed global must be unknown: %s", v)
	}
}

func TestClaims41DegradedGroupKeepsConcreteScope(t *testing.T) {
	// Forgetting a unit of a legacy group only drops the global's basis; a
	// concrete project limit stays bound (review 12, point 5).
	mk := func(scopes []entry.Scope, origin entry.Origin, born string) *entry.Claims {
		e := &entry.Entry{
			ID: "synth-dg", Count: 2, Origin: origin, Scopes: scopes,
			Evidence: []entry.Evidence{
				{Source: "S1", Ref: "chats/synth-d1", Day: "2026-11-01", Workspace: "project-alpha", SessionClass: entry.SessionDirectHuman, Role: "user"},
				{Source: "S1", Ref: "chats/synth-d2", Day: "2026-11-02", Workspace: "project-alpha", SessionClass: entry.SessionDirectHuman, Role: "user"},
			},
		}
		c, err := entry.LegacyClaims(e, born)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.ForgetUnit("chats/synth-d1"); err != nil {
			t.Fatal(err)
		}
		if !c.G[0].Dg {
			t.Fatalf("legacy group must be degraded after forgetting")
		}
		return c
	}
	limited := readOne(t, mk([]entry.Scope{{Kind: entry.ScopeProject, Name: "project-alpha"}}, entry.Behavior, ""), ClaimsContext{})
	if v := limited.Groups[0].App.Place.Value; v != TriLimited {
		t.Fatalf("degraded project group: %s, want limited", v)
	}
	expectMatch(t, "beta", limited, sessProject("project-beta", now15), want{shown: false})
	global := readOne(t, mk([]entry.Scope{{Kind: entry.ScopeGlobal}}, entry.SelfReport, entry.ClaimBornAboutMe), ClaimsContext{})
	if v := global.Groups[0].App.Place.Value; v != TriUnstated {
		t.Fatalf("degraded about-me global: %s, want unknown", v)
	}
}

func TestClaims41EvidenceRebuiltWithoutQuoteOrSpeaker(t *testing.T) {
	c := buildClaims(t, obsSpec{
		key:  entry.ClaimKey{Sc: scProject("project-alpha"), Ss: entry.ClaimStated},
		unit: "chats/synth-c1", day: "2026-12-01", rows: []entry.ClaimCoord{wsRow("project-alpha"), mainRow()},
	})
	in := ClaimGroupInput(c.G[0], ClaimsContext{ID: "synth-e3"})
	want := []entry.Evidence{
		{Source: "S1", Day: "2026-12-01", Workspace: "project-alpha", SessionClass: entry.SessionDirectHuman, Role: "user"},
		{Source: "S1", Ref: "chats/synth-c1", Day: "2026-12-01", SessionClass: entry.SessionDirectHuman, Role: "user"},
	}
	if !reflect.DeepEqual(in.Evidence, want) {
		t.Fatalf("rebuilt evidence\n got %+v\nwant %+v", in.Evidence, want)
	}
	// The three readings never use the quote, the speaker or the line number:
	// the same rows with those filled give the same result.
	full := in
	full.Evidence = append([]entry.Evidence{}, in.Evidence...)
	for i := range full.Evidence {
		full.Evidence[i].Quote = "synthetic quote"
		full.Evidence[i].Speaker = "synth-speaker"
		full.Evidence[i].N = 7
		full.Evidence[i].Seq = 3
	}
	a, b := ComputeApplicability(in), ComputeApplicability(full)
	b.Citations, a.Citations = nil, nil // citations carry the line number for display only
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("quote/speaker/line changed the readings:\n%+v\n%+v", a, b)
	}
}

// --- 4.2 exclusions in two grades, OR across groups, members ---

func notHere(id, project string) ApplicabilityCorrection {
	return ApplicabilityCorrection{ID: id, Type: ApplicabilityNotHere, Place: &Place{System: SystemPersona, Project: project}}
}

func TestClaims42UserExclusionBeatsDirectStatement(t *testing.T) {
	c := buildClaims(t,
		obsSpec{key: entry.ClaimKey{Sc: scGlobal(), Ss: entry.ClaimStated, D: true}, unit: "chats/synth-main", day: "2026-12-01", rows: []entry.ClaimCoord{mainRow()}},
		obsSpec{key: entry.ClaimKey{Sc: scProject("project-beta"), Ss: entry.ClaimStated, D: true}, unit: "chats/synth-b2", day: "2026-12-10", rows: []entry.ClaimCoord{wsRow("project-beta")}},
	)
	r := readOne(t, c, ClaimsContext{ID: "synth-e4", Corrections: []ClaimsCorrection{{Event: notHere("x1", "project-beta")}}})
	got := expectMatch(t, "beta", r, sessProject("project-beta", now15), want{shown: false})
	if got.Reason != HidePlaceCorrected {
		t.Fatalf("reason %q", got.Reason)
	}
	expectMatch(t, "alpha", r, sessProject("project-alpha", now15), want{shown: true, cite: false})
}

func TestClaims42ReadingExclusionYieldsToDirectStatement(t *testing.T) {
	indirect := obsSpec{key: entry.ClaimKey{Ss: entry.ClaimStated}, unit: "chats/synth-a1", day: "2026-12-01", rows: []entry.ClaimCoord{wsRow("project-alpha")}}
	direct := obsSpec{key: entry.ClaimKey{Sc: scProject("project-beta"), Ss: entry.ClaimStated, D: true}, unit: "chats/synth-b1", day: "2026-12-10", rows: []entry.ClaimCoord{wsRow("project-beta")}}
	corr := []ClaimsCorrection{{Event: notHere("r1", "project-beta"), Reading: true}}

	// Reading-grade "not at beta" plus a later direct statement at beta: carried at beta.
	r := readOne(t, buildClaims(t, indirect, direct), ClaimsContext{ID: "synth-e5", Corrections: corr})
	expectMatch(t, "beta with direct group", r, sessProject("project-beta", now15), want{shown: true, cite: false})
	// Without the direct group the reading-grade exclusion holds.
	r2 := readOne(t, buildClaims(t, indirect), ClaimsContext{ID: "synth-e5", Corrections: corr})
	expectMatch(t, "beta without direct group", r2, sessProject("project-beta", now15), want{shown: false})
	// The same exclusion as user grade holds even after the direct statement.
	userCorr := []ClaimsCorrection{{Event: notHere("u1", "project-beta")}}
	r3 := readOne(t, buildClaims(t, indirect, direct), ClaimsContext{ID: "synth-e5", Corrections: userCorr})
	expectMatch(t, "beta user grade", r3, sessProject("project-beta", now15), want{shown: false})
	// ...unless the user revokes it.
	revoked := append(userCorr, ClaimsCorrection{Event: ApplicabilityCorrection{ID: "u2", Type: ApplicabilityRevoke, Revokes: "u1"}})
	r4 := readOne(t, buildClaims(t, indirect, direct), ClaimsContext{ID: "synth-e5", Corrections: revoked})
	expectMatch(t, "beta revoked", r4, sessProject("project-beta", now15), want{shown: true, cite: false})
}

func TestClaims42OrAcrossGroups(t *testing.T) {
	c := buildClaims(t,
		obsSpec{key: entry.ClaimKey{Sc: scProject("project-alpha"), Ss: entry.ClaimStated}, unit: "chats/synth-a1", day: "2026-12-01", rows: []entry.ClaimCoord{wsRow("project-alpha")}},
		obsSpec{key: entry.ClaimKey{Sc: scProject("project-beta"), Ss: entry.ClaimStated}, unit: "chats/synth-b1", day: "2026-12-02", rows: []entry.ClaimCoord{wsRow("project-beta")}},
	)
	r := readOne(t, c, ClaimsContext{ID: "synth-e6"})
	expectMatch(t, "alpha", r, sessProject("project-alpha", now15), want{shown: true, cite: false})
	expectMatch(t, "beta", r, sessProject("project-beta", now15), want{shown: true, cite: false})
	expectMatch(t, "gamma", r, sessProject("project-gamma", now15), want{shown: false})
	expectMatch(t, "main", r, sessMain(now15), want{shown: true, cite: false})
}

func TestClaims42Members(t *testing.T) {
	m1 := buildClaims(t, obsSpec{key: entry.ClaimKey{Sc: scProject("project-alpha"), Ss: entry.ClaimStated}, unit: "chats/synth-m1", day: "2026-12-01", rows: []entry.ClaimCoord{wsRow("project-alpha")}})
	m2 := buildClaims(t, obsSpec{key: entry.ClaimKey{Sc: scProject("project-beta"), Ss: entry.ClaimStated, D: true}, unit: "chats/synth-m2", day: "2026-12-02", rows: []entry.ClaimCoord{wsRow("project-beta")}})
	dead := buildClaims(t, obsSpec{key: entry.ClaimKey{Sc: scGlobal(), Ss: entry.ClaimStated, D: true}, unit: "chats/synth-m3", day: "2026-12-03", rows: []entry.ClaimCoord{mainRow()}})
	members := []ClaimsMember{
		{Claims: m1},
		{Claims: m2},
		{Claims: dead, Dead: true},
	}
	r := ReadClaimsMembers(members, ClaimsContext{ID: "synth-class"})
	expectMatch(t, "alpha", r, sessProject("project-alpha", now15), want{shown: true, cite: false})
	expectMatch(t, "beta", r, sessProject("project-beta", now15), want{shown: true, cite: false})
	// The dead member's global does not count.
	expectMatch(t, "gamma", r, sessProject("project-gamma", now15), want{shown: false})

	// A member excluded by the user at beta does not count at beta.
	members[1].Corrections = []ClaimsCorrection{{Event: notHere("m2x", "project-beta")}}
	r2 := ReadClaimsMembers(members, ClaimsContext{ID: "synth-class"})
	expectMatch(t, "beta member excluded", r2, sessProject("project-beta", now15), want{shown: false})
	expectMatch(t, "alpha unaffected", r2, sessProject("project-alpha", now15), want{shown: true, cite: false})
	// A member's own "applies here too" does not travel up.
	members[1].Corrections = []ClaimsCorrection{{Event: ApplicabilityCorrection{ID: "m2w", Type: ApplicabilityHereToo, Place: &Place{System: SystemPersona, Project: "project-gamma"}}}}
	r3 := ReadClaimsMembers(members, ClaimsContext{ID: "synth-class"})
	expectMatch(t, "gamma member widen ignored", r3, sessProject("project-gamma", now15), want{shown: false})
	// The class entry's own correction applies to the whole entry.
	members[1].Corrections = nil
	r4 := ReadClaimsMembers(members, ClaimsContext{ID: "synth-class", Corrections: []ClaimsCorrection{{Event: notHere("cx", "project-alpha")}}})
	expectMatch(t, "alpha entry excluded", r4, sessProject("project-alpha", now15), want{shown: false})

	// Members deeper than two levels are not read.
	deep := []ClaimsMember{{Members: []ClaimsMember{{Members: []ClaimsMember{{Claims: dead}}}}}}
	r5 := ReadClaimsMembers(deep, ClaimsContext{ID: "synth-deep"})
	if len(r5.Groups) != 0 {
		t.Fatalf("third-level member read: %d groups", len(r5.Groups))
	}
	two := []ClaimsMember{{Members: []ClaimsMember{{Claims: dead}}}}
	if r6 := ReadClaimsMembers(two, ClaimsContext{ID: "synth-two"}); len(r6.Groups) != 1 {
		t.Fatalf("second-level member not read: %d groups", len(r6.Groups))
	}
}

// --- 4.3 supersession (constant switch, default off) ---

func supersessionClaims(t *testing.T, chg bool, reaffirm string, limitedUntil string, sameCond bool) *entry.Claims {
	t.Helper()
	everywhere := obsSpec{key: entry.ClaimKey{Sc: scGlobal(), Ss: entry.ClaimStated, D: true}, sit: "when replying", unit: "chats/synth-main", day: "2026-12-01", rows: []entry.ClaimCoord{mainRow()}}
	lkey := entry.ClaimKey{Sc: scProject("project-alpha"), Ss: entry.ClaimStated, D: true}
	if limitedUntil != "" {
		lkey.T = &entry.ClaimTime{U: limitedUntil}
	}
	lsit := "when replying"
	if !sameCond {
		lsit = "when reviewing"
	}
	limited := obsSpec{key: lkey, sit: lsit, unit: "chats/synth-a1", day: "2026-12-05", chg: chg, rows: []entry.ClaimCoord{wsRow("project-alpha")}}
	specs := []obsSpec{everywhere, limited}
	if reaffirm != "" {
		again := everywhere
		again.day = reaffirm
		specs = append(specs, again)
	}
	return buildClaims(t, specs...)
}

func TestClaims43SupersessionDefaultOff(t *testing.T) {
	if ClaimsSupersession {
		t.Fatalf("supersession must default to off")
	}
	r := ReadClaims(supersessionClaims(t, true, "", "", true), ClaimsContext{ID: "synth-s"})
	expectMatch(t, "beta, switch off", r, sessProject("project-beta", now15), want{shown: true, cite: false})
}

func TestClaims43SupersessionOn(t *testing.T) {
	on := func(c *entry.Claims) ClaimsReading { return readClaims(c, ClaimsContext{ID: "synth-s"}, true) }

	r := on(supersessionClaims(t, true, "", "", true))
	expectMatch(t, "beta superseded", r, sessProject("project-beta", now15), want{shown: false})
	expectMatch(t, "alpha on the limited line", r, sessProject("project-alpha", now15), want{shown: true, cite: false})

	// Counter-example A: said again at alpha without the change mark.
	expectMatch(t, "no change mark", on(supersessionClaims(t, false, "", "", true)), sessProject("project-beta", now15), want{shown: true, cite: false})
	// Counter-example B: the everywhere group was reaffirmed on 12-20, after the 12-05 change.
	expectMatch(t, "reaffirmed later", on(supersessionClaims(t, true, "2026-12-20", "", true)), sessProject("project-beta", "2026-12-21"), want{shown: true, cite: false})
	// Different conditions never supersede.
	expectMatch(t, "different condition", on(supersessionClaims(t, true, "", "", false)), sessProject("project-beta", now15), want{shown: true, cite: false})
	// Once the limited group expires the everywhere group is back.
	exp := on(supersessionClaims(t, true, "", "2026-12-10", true))
	expectMatch(t, "limited expired", exp, sessProject("project-beta", now15), want{shown: true, cite: false})
	expectMatch(t, "limited still running", exp, sessProject("project-beta", "2026-12-08"), want{shown: false})
}

// --- 4.4 time per place ---

func TestClaims44TimeTable(t *testing.T) {
	plain := func(ws, unit, day string, d bool) obsSpec {
		return obsSpec{key: entry.ClaimKey{Ss: entry.ClaimStated, D: d}, unit: unit, day: day, rows: []entry.ClaimCoord{wsRow(ws)}}
	}
	until := func(ws, unit, day, end string, d bool) obsSpec {
		s := plain(ws, unit, day, d)
		s.key.T = &entry.ClaimTime{U: end}
		return s
	}
	from := func(ws, unit, day, start string, d bool) obsSpec {
		s := plain(ws, unit, day, d)
		s.key.T = &entry.ClaimTime{F: start}
		return s
	}

	// Row 1: W1 said without an end, W2 later "until 12-20".
	r := ReadClaims(buildClaims(t,
		plain("project-w1", "chats/synth-w1", "2026-12-01", true),
		until("project-w2", "chats/synth-w2", "2026-12-05", "2026-12-20", true),
	), ClaimsContext{ID: "synth-t1"})
	expectMatch(t, "row1 W1 after", r, sessProject("project-w1", "2026-12-25"), want{shown: true, cite: false})
	expectMatch(t, "row1 W2 before", r, sessProject("project-w2", "2026-12-15"), want{shown: true, cite: false})
	expectMatch(t, "row1 W2 after", r, sessProject("project-w2", "2026-12-25"), want{shown: false})
	expectMatch(t, "row1 elsewhere before", r, sessProject("project-w3", "2026-12-15"), want{shown: true, cite: true})
	expectMatch(t, "row1 elsewhere after (accepted trade-off)", r, sessProject("project-w3", "2026-12-25"), want{shown: false})

	// Row 2: user "until 12-20" on 12-10; an assistant summary repeats it on 12-25.
	r2 := ReadClaims(buildClaims(t,
		until("project-w1", "chats/synth-r2a", "2026-12-10", "2026-12-20", true),
		plain("project-w1", "chats/synth-r2b", "2026-12-25", false),
	), ClaimsContext{ID: "synth-t2"})
	expectMatch(t, "row2", r2, sessProject("project-w1", "2026-12-26"), want{shown: false})

	// Row 3: user "until 12-20" on 12-10, user again without an end on 12-25.
	r3 := ReadClaims(buildClaims(t,
		until("project-w1", "chats/synth-r3a", "2026-12-10", "2026-12-20", true),
		plain("project-w1", "chats/synth-r3b", "2026-12-25", true),
	), ClaimsContext{ID: "synth-t3"})
	expectMatch(t, "row3 gap", r3, sessProject("project-w1", "2026-12-22"), want{shown: false})
	expectMatch(t, "row3 restarted", r3, sessProject("project-w1", "2026-12-26"), want{shown: true, cite: false})

	// Row 4: user "from 12-20" (said 12-10), user plainly again on 12-15.
	r4 := ReadClaims(buildClaims(t,
		from("project-w1", "chats/synth-r4a", "2026-12-10", "2026-12-20", true),
		plain("project-w1", "chats/synth-r4b", "2026-12-15", true),
	), ClaimsContext{ID: "synth-t4"})
	expectMatch(t, "row4 before restatement", r4, sessProject("project-w1", "2026-12-14"), want{shown: false})
	expectMatch(t, "row4 after restatement", r4, sessProject("project-w1", "2026-12-16"), want{shown: true, cite: false})

	// Row 5: user "from now on" on 12-01; an assistant summary says "until 12-20" on 12-10.
	long := obsSpec{key: entry.ClaimKey{Ss: entry.ClaimStated, D: true, T: &entry.ClaimTime{Lt: true}}, unit: "chats/synth-r5a", day: "2026-12-01", rows: []entry.ClaimCoord{wsRow("project-w1")}}
	r5 := ReadClaims(buildClaims(t, long, until("project-w1", "chats/synth-r5b", "2026-12-10", "2026-12-20", false)), ClaimsContext{ID: "synth-t5"})
	expectMatch(t, "row5", r5, sessProject("project-w1", "2026-12-25"), want{shown: true, cite: false})

	// Row 6: user "until 12-20" on 12-10, the user plainly again on 12-15,
	// inside the window. A plain restatement restarts: carried after 12-20.
	r6 := ReadClaims(buildClaims(t,
		until("project-w1", "chats/synth-r6a", "2026-12-10", "2026-12-20", true),
		plain("project-w1", "chats/synth-r6b", "2026-12-15", true),
	), ClaimsContext{ID: "synth-t6"})
	expectMatch(t, "row6 inside the window", r6, sessProject("project-w1", "2026-12-18"), want{shown: true, cite: false})
	expectMatch(t, "row6 after the end", r6, sessProject("project-w1", "2026-12-25"), want{shown: true, cite: false})
}

func TestReadEntryClaimsFallsBackToLegacy(t *testing.T) {
	e := &entry.Entry{
		ID: "synth-fb", Count: 1, Origin: entry.Behavior, Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "project-alpha"}},
		Evidence: []entry.Evidence{{Source: "S1", Ref: "chats/synth-f1", Day: "2026-12-01", Workspace: "project-alpha", SessionClass: entry.SessionDirectHuman, Role: "user"}},
	}
	// No stored groups: read through the legacy freeze.
	r := ReadEntryClaims(e, nil, "", ClaimsContext{ID: e.ID})
	if r.Fallback != entry.ClaimsUnreadableAbsent || len(r.Groups) != 1 || r.Groups[0].Group.K.Ss != entry.ClaimLegacy {
		t.Fatalf("fallback: %q %d", r.Fallback, len(r.Groups))
	}
	// Stored groups whose digest no longer matches the evidence: legacy too.
	stale := buildClaims(t, obsSpec{key: entry.ClaimKey{Sc: scGlobal(), Ss: entry.ClaimStated, D: true}, unit: "chats/synth-f1", day: "2026-12-01", rows: []entry.ClaimCoord{mainRow()}})
	stale.Seen = "e1-0000000000000000"
	r2 := ReadEntryClaims(e, stale, "", ClaimsContext{ID: e.ID})
	if r2.Fallback != entry.ClaimsUnreadableSeen || r2.Groups[0].Group.K.Ss != entry.ClaimLegacy {
		t.Fatalf("stale fallback: %q", r2.Fallback)
	}
	// Matching digest: the stored groups are read.
	stale.Seen = entry.ClaimsSeenDigest(e.Evidence)
	r3 := ReadEntryClaims(e, stale, "", ClaimsContext{ID: e.ID})
	if r3.Fallback != "" || r3.Groups[0].Group.K.Ss != entry.ClaimStated {
		t.Fatalf("stored read: %q", r3.Fallback)
	}
}

func TestClaimGroupInputCarriesKeyFields(t *testing.T) {
	c := buildClaims(t, obsSpec{
		key: entry.ClaimKey{
			Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "Project-Alpha"}}, Ss: entry.ClaimStated, D: true, R: entry.ReachProject,
			To: []string{"worker"}, T: &entry.ClaimTime{F: "2027-01-01", U: "2027-02-01", Todo: "synth-todo-1", Lt: true, H: "weeks"},
		},
		unit: "agents/synth-a1", day: "2026-12-01", rows: []entry.ClaimCoord{agentRow("project-alpha")},
	})
	in := ClaimGroupInput(c.G[0], ClaimsContext{ID: "synth-in", TodoClosed: map[string]string{"synth-todo-1": "2027-01-20"}})
	if in.ID != "synth-in#"+c.G[0].ID {
		t.Fatalf("id %q", in.ID)
	}
	if len(in.Scopes) != 1 || in.Scopes[0] != (entry.Scope{Kind: entry.ScopeProject, Name: "Project-Alpha"}) {
		t.Fatalf("scopes %+v", in.Scopes)
	}
	if in.Reach != entry.ReachProject || in.Horizon != "weeks" || !in.TimeUnlimitedStated {
		t.Fatalf("reach/horizon/long-term: %+v", in)
	}
	if in.Vt == nil || in.Vt.F != "2027-01-01" || in.Vt.T != "2027-02-01" {
		t.Fatalf("vt %+v", in.Vt)
	}
	if in.TodoEnd == nil || in.TodoEnd.TodoID != "synth-todo-1" || in.TodoEnd.ResolvedAt != "2027-01-20" {
		t.Fatalf("todo %+v", in.TodoEnd)
	}
	if !reflect.DeepEqual(in.AddressedActors, []ActorRole{ActorWorker}) {
		t.Fatalf("actors %+v", in.AddressedActors)
	}
	// Long-term without a direct statement is not a stated unlimited time.
	c.G[0].K.D = false
	if ClaimGroupInput(c.G[0], ClaimsContext{}).TimeUnlimitedStated {
		t.Fatalf("lt without d must not state unlimited time")
	}
}

// --- 5 fold for the Hub ---

func foldNoViolation(t *testing.T, label string, w WireApplicability) {
	t.Helper()
	if len(w.Violations) != 0 {
		t.Fatalf("%s: self-check violations %v (fold %+v)", label, w.Violations, w)
	}
}

func hasReason(rs []string, r string) bool {
	for _, x := range rs {
		if x == r {
			return true
		}
	}
	return false
}

func indirectAt(ws, unit, day string) obsSpec {
	return obsSpec{key: entry.ClaimKey{Ss: entry.ClaimStated}, unit: unit, day: day, rows: []entry.ClaimCoord{wsRow(ws)}}
}

func TestFold55Provenance(t *testing.T) {
	c := buildClaims(t, indirectAt("project-alpha", "chats/synth-a1", "2026-12-01"))
	r := ReadClaims(c, ClaimsContext{ID: "synth-f1"})
	w := FoldForWire(r, nil, now15, false)
	foldNoViolation(t, "provenance", w)
	if w.Where.Mode != WireModeUnstated || !reflect.DeepEqual(w.Where.Places, []WirePlace{{Kind: WirePlaceProject, ID: "project-alpha", Name: "project-alpha"}}) {
		t.Fatalf("where %+v", w.Where)
	}
	// Adding a direct global group makes it any, with no places.
	c2 := buildClaims(t,
		indirectAt("project-alpha", "chats/synth-a1", "2026-12-01"),
		obsSpec{key: entry.ClaimKey{Sc: scGlobal(), Ss: entry.ClaimStated, D: true}, unit: "chats/synth-main", day: "2026-12-02", rows: []entry.ClaimCoord{mainRow()}},
	)
	w2 := FoldForWire(ReadClaims(c2, ClaimsContext{ID: "synth-f1"}), nil, now15, false)
	foldNoViolation(t, "provenance+global", w2)
	if w2.Where.Mode != WireModeAny || len(w2.Where.Places) != 0 {
		t.Fatalf("where %+v", w2.Where)
	}
}

func TestFold55CurrentSystemProjectLimit(t *testing.T) {
	c := buildClaims(t, obsSpec{key: entry.ClaimKey{Sc: scProject("Project-Alpha"), Ss: entry.ClaimStated}, unit: "chats/synth-a1", day: "2026-12-01", rows: []entry.ClaimCoord{wsRow("project-alpha")}})
	w := FoldForWire(ReadClaims(c, ClaimsContext{ID: "synth-f2"}), nil, now15, false)
	foldNoViolation(t, "project limit", w)
	want := []WirePlace{{Kind: WirePlaceProject, ID: "project-alpha", Name: "Project-Alpha"}}
	if w.Where.Mode != WireModeLimited || !reflect.DeepEqual(w.Where.Places, want) || len(w.Inexact) != 0 {
		t.Fatalf("fold %+v", w)
	}
	task := SessionFacts{Place: Place{System: SystemPersona, Project: "project-alpha", Task: "agents/synth-t1"}, Actor: ActorWorker, Now: now15}
	if !WireMatch(w, task) || WireMatch(w, sessProject("project-beta", now15)) || !WireMatch(w, sessMain(now15)) {
		t.Fatalf("wire match: task %v beta %v main %v", WireMatch(w, task), WireMatch(w, sessProject("project-beta", now15)), WireMatch(w, sessMain(now15)))
	}
}

func TestFold55ExternalSystemLimitSendsSystemNodeOnly(t *testing.T) {
	ext := entry.ClaimCoord{S: "legacy-platform", Ws: "some-workspace"}
	c := buildClaims(t, obsSpec{key: entry.ClaimKey{Sc: scProject("some-workspace"), Ss: entry.ClaimStated}, unit: "threads/synth-x1", day: "2026-12-01", rows: []entry.ClaimCoord{ext}})
	w := FoldForWire(ReadClaims(c, ClaimsContext{ID: "synth-f3"}), nil, now15, false)
	foldNoViolation(t, "external", w)
	if w.Where.Mode != WireModeLimited || !reflect.DeepEqual(w.Where.Places, []WirePlace{{Kind: WirePlaceSystem, ID: "legacy-platform"}}) {
		t.Fatalf("where %+v", w.Where)
	}
	for _, p := range w.Where.Places {
		if p.Kind == WirePlaceProject {
			t.Fatalf("an external project node would be read as a current-system project: %+v", p)
		}
	}
	if !hasReason(w.Inexact, FoldInexactExternalInner) {
		t.Fatalf("inexact %v", w.Inexact)
	}
	if WireMatch(w, sessMain(now15)) || WireMatch(w, sessProject("some-workspace", now15)) {
		t.Fatalf("current-system sessions must not carry an external limit")
	}
}

func TestFold55SystemUnknownLimitIsUnstated(t *testing.T) {
	c := buildClaims(t, obsSpec{
		key:  entry.ClaimKey{Sc: scProject("project-x"), Ss: entry.ClaimStated},
		unit: "chats/synth-u1",
		day:  "2026-12-01",
		rows: []entry.ClaimCoord{wsRow("project-x"), {S: "legacy-platform", Ws: "project-x"}},
	})
	w := FoldForWire(ReadClaims(c, ClaimsContext{ID: "synth-f4"}), nil, now15, false)
	foldNoViolation(t, "system unknown", w)
	if w.Where.Mode != WireModeUnstated || !hasReason(w.Inexact, FoldInexactSystemUnknown) {
		t.Fatalf("fold %+v", w)
	}
}

func TestFoldProjectionC12C16C28(t *testing.T) {
	cases := []struct {
		name string
		row  entry.ClaimCoord
		unit string
		want []WirePlace
	}{
		{"C12 main origin -> system node", mainRow(), "chats/synth-main", []WirePlace{{Kind: WirePlaceSystem, ID: HubSystemPersona}}},
		{"C16 located origin -> finest level only", entry.ClaimCoord{S: "S1", Sp: "space-one", Ws: "project-alpha", Cls: string(entry.SessionDirectHuman), Ro: "user"}, "chats/synth-c16", []WirePlace{{Kind: WirePlaceProject, ID: "project-alpha", Name: "project-alpha"}}},
		{"C28 unlocated origin -> task node", entry.ClaimCoord{S: "S3", Cls: string(entry.SessionCodingAgent), Ro: "user"}, "agents/synth-c28", []WirePlace{{Kind: WirePlaceTask, ID: "agents/synth-c28", Name: "agents/synth-c28"}}},
		{"external unlocated origin -> system node", entry.ClaimCoord{S: "legacy-platform"}, "threads/synth-x9", []WirePlace{{Kind: WirePlaceSystem, ID: "legacy-platform"}}},
	}
	for _, tc := range cases {
		c := buildClaims(t, obsSpec{key: entry.ClaimKey{Ss: entry.ClaimStated}, unit: tc.unit, day: "2026-12-01", rows: []entry.ClaimCoord{tc.row}})
		w := FoldForWire(ReadClaims(c, ClaimsContext{ID: "synth-proj"}), nil, now15, false)
		foldNoViolation(t, tc.name, w)
		if w.Where.Mode != WireModeUnstated || !reflect.DeepEqual(w.Where.Places, tc.want) {
			t.Fatalf("%s: %+v", tc.name, w.Where)
		}
	}
}

func TestFoldUnstatedIncludesLimitNodes(t *testing.T) {
	c := buildClaims(t,
		indirectAt("project-alpha", "chats/synth-a1", "2026-12-01"),
		obsSpec{key: entry.ClaimKey{Sc: scProject("project-beta"), Ss: entry.ClaimStated}, unit: "chats/synth-b1", day: "2026-12-02", rows: []entry.ClaimCoord{wsRow("project-beta")}},
	)
	w := FoldForWire(ReadClaims(c, ClaimsContext{ID: "synth-f5"}), nil, now15, false)
	foldNoViolation(t, "unstated+limited", w)
	want := []WirePlace{
		{Kind: WirePlaceProject, ID: "project-beta", Name: "project-beta"},
		{Kind: WirePlaceProject, ID: "project-alpha", Name: "project-alpha"},
	}
	if w.Where.Mode != WireModeUnstated || !reflect.DeepEqual(w.Where.Places, want) {
		t.Fatalf("where %+v", w.Where)
	}
}

func TestFoldTooManyLimitNodes(t *testing.T) {
	var specs []obsSpec
	for i := 0; i < 33; i++ {
		p := "project-" + string(rune('a'+i/26)) + string(rune('a'+i%26))
		specs = append(specs, obsSpec{key: entry.ClaimKey{Sc: scProject(p), Ss: entry.ClaimStated}, unit: "chats/synth-" + p, day: "2026-12-01", rows: []entry.ClaimCoord{wsRow(p)}})
	}
	w := FoldForWire(ReadClaims(buildClaims(t, specs...), ClaimsContext{ID: "synth-f6"}), nil, now15, false)
	foldNoViolation(t, "33 limits", w)
	if w.Where.Mode != WireModeUnstated || len(w.Where.Places) != 32 || !hasReason(w.Inexact, FoldInexactTooManyPlaces) {
		t.Fatalf("mode %s places %d inexact %v", w.Where.Mode, len(w.Where.Places), w.Inexact)
	}
}

func TestFoldReadingExclusionThreeCases(t *testing.T) {
	read := []ClaimsCorrection{{Event: notHere("r1", "project-beta"), Reading: true}}
	beta := WirePlace{Kind: WirePlaceProject, ID: "project-beta", Name: "project-beta"}

	// 1. No direct group carries at beta or below: the exclusion is sent.
	c1 := buildClaims(t, indirectAt("project-alpha", "chats/synth-a1", "2026-12-01"))
	w1 := FoldForWire(ReadClaims(c1, ClaimsContext{ID: "synth-x", Corrections: read}), read, now15, false)
	foldNoViolation(t, "case 1", w1)
	if !reflect.DeepEqual(w1.Where.Excluded, []WirePlace{beta}) {
		t.Fatalf("case 1 excluded %+v", w1.Where.Excluded)
	}
	if WireMatch(w1, sessProject("project-beta", now15)) {
		t.Fatalf("case 1: wire must not carry at beta")
	}

	// 2. A direct group carries at beta: not sent.
	c2 := buildClaims(t,
		indirectAt("project-alpha", "chats/synth-a1", "2026-12-01"),
		obsSpec{key: entry.ClaimKey{Sc: scProject("project-beta"), Ss: entry.ClaimStated, D: true}, unit: "chats/synth-b1", day: "2026-12-10", rows: []entry.ClaimCoord{wsRow("project-beta")}},
	)
	w2 := FoldForWire(ReadClaims(c2, ClaimsContext{ID: "synth-x", Corrections: read}), read, now15, false)
	foldNoViolation(t, "case 2", w2)
	if len(w2.Where.Excluded) != 0 || !WireMatch(w2, sessProject("project-beta", now15)) {
		t.Fatalf("case 2 excluded %+v", w2.Where.Excluded)
	}

	// 3. A direct group carries only below the excluded node: not sent, inexact.
	spaceRead := []ClaimsCorrection{{Event: ApplicabilityCorrection{ID: "r2", Type: ApplicabilityNotHere, Place: &Place{System: SystemPersona, Space: "space-one"}}, Reading: true}}
	c3 := buildClaims(t,
		indirectAt("project-alpha", "chats/synth-a1", "2026-12-01"),
		obsSpec{
			key:  entry.ClaimKey{Ss: entry.ClaimStated, D: true, R: entry.ReachProject},
			unit: "chats/synth-s1",
			day:  "2026-12-10",
			rows: []entry.ClaimCoord{{S: "S1", Sp: "space-one", Ws: "project-gamma", Cls: string(entry.SessionDirectHuman), Ro: "user"}},
		},
	)
	w3 := FoldForWire(ReadClaims(c3, ClaimsContext{ID: "synth-x", Corrections: spaceRead}), spaceRead, now15, false)
	foldNoViolation(t, "case 3", w3)
	if len(w3.Where.Excluded) != 0 || !hasReason(w3.Inexact, FoldInexactReadingBelow) {
		t.Fatalf("case 3: excluded %+v inexact %v", w3.Where.Excluded, w3.Inexact)
	}
}

func TestFoldUserExclusions(t *testing.T) {
	c := buildClaims(t,
		obsSpec{key: entry.ClaimKey{Sc: scGlobal(), Ss: entry.ClaimStated, D: true}, unit: "chats/synth-main", day: "2026-12-01", rows: []entry.ClaimCoord{mainRow()}},
	)
	user := []ClaimsCorrection{
		{Event: notHere("u1", "project-beta")},
		{Event: ApplicabilityCorrection{ID: "u2", Type: ApplicabilityNotHere, Place: &Place{System: "legacy-platform", Project: "some-workspace"}}},
		{Event: ApplicabilityCorrection{ID: "u3", Type: ApplicabilityNotHere, Place: &Place{System: "other-platform"}}},
	}
	w := FoldForWire(ReadClaims(c, ClaimsContext{ID: "synth-ux", Corrections: user}), user, now15, false)
	foldNoViolation(t, "user exclusions", w)
	want := []WirePlace{{Kind: WirePlaceSystem, ID: "other-platform"}, {Kind: WirePlaceProject, ID: "project-beta", Name: "project-beta"}}
	if w.Where.Mode != WireModeAny || !reflect.DeepEqual(w.Where.Excluded, want) || !hasReason(w.Inexact, FoldInexactExclusionDrop) {
		t.Fatalf("fold %+v", w)
	}
}

func TestFoldWhoAndWhen(t *testing.T) {
	c := buildClaims(t,
		obsSpec{key: entry.ClaimKey{Sc: scProject("project-alpha"), Ss: entry.ClaimStated, To: []string{"worker"}, T: &entry.ClaimTime{U: "2026-12-20"}}, unit: "chats/synth-a1", day: "2026-12-01", rows: []entry.ClaimCoord{wsRow("project-alpha")}},
		obsSpec{key: entry.ClaimKey{Sc: scProject("project-alpha"), Ss: entry.ClaimStated, To: []string{"main"}, T: &entry.ClaimTime{U: "2026-12-20"}}, unit: "chats/synth-a2", day: "2026-12-02", rows: []entry.ClaimCoord{wsRow("project-alpha")}},
	)
	w := FoldForWire(ReadClaims(c, ClaimsContext{ID: "synth-ww"}), nil, now15, false)
	foldNoViolation(t, "who/when", w)
	if w.Who.Mode != WireModeLimited || !reflect.DeepEqual(w.Who.Executors, []string{"main", "worker"}) {
		t.Fatalf("who %+v", w.Who)
	}
	if w.When.Mode != WireModeLimited || w.When.End == nil || w.When.End.Date != "2026-12-20" || len(w.Deadlines) != 0 {
		t.Fatalf("when %+v deadlines %+v", w.When, w.Deadlines)
	}
}

func TestFoldWhenDiffersByPlace(t *testing.T) {
	// Table row 1: W1 without an end, W2 later "until 12-20". The places
	// disagree, so the widest window goes out and the ends are listed.
	plain := obsSpec{key: entry.ClaimKey{Ss: entry.ClaimStated, D: true}, unit: "chats/synth-w1", day: "2026-12-01", rows: []entry.ClaimCoord{wsRow("project-w1")}}
	until := obsSpec{key: entry.ClaimKey{Ss: entry.ClaimStated, D: true, T: &entry.ClaimTime{U: "2026-12-20"}}, unit: "chats/synth-w2", day: "2026-12-05", rows: []entry.ClaimCoord{wsRow("project-w2")}}
	w := FoldForWire(ReadClaims(buildClaims(t, plain, until), ClaimsContext{ID: "synth-wd"}), nil, now15, false)
	foldNoViolation(t, "deadlines", w)
	if w.When.Mode != WireModeUnstated || !hasReason(w.Inexact, FoldInexactDeadlines) || len(w.Deadlines) == 0 {
		t.Fatalf("when %+v inexact %v deadlines %+v", w.When, w.Inexact, w.Deadlines)
	}
	for _, d := range w.Deadlines {
		if d.When.End == nil || d.When.End.Date != "2026-12-20" {
			t.Fatalf("deadline %+v", d)
		}
	}
}

func TestFoldSupersessionIsRecordedAsWider(t *testing.T) {
	// The wire has no supersession: the everywhere group goes out as any, and
	// the self-check records that the fold is wider where it is suppressed.
	off := FoldForWire(ReadClaims(supersessionClaims(t, true, "", "", true), ClaimsContext{ID: "synth-s"}), nil, now15, false)
	foldNoViolation(t, "switch off", off)
	if off.Where.Mode != WireModeAny || len(off.Inexact) != 0 {
		t.Fatalf("switch off: %+v", off)
	}
	on := FoldForWire(readClaims(supersessionClaims(t, true, "", "", true), ClaimsContext{ID: "synth-s"}, true), nil, now15, false)
	foldNoViolation(t, "switch on", on)
	if on.Where.Mode != WireModeAny || !hasReason(on.Inexact, FoldInexactWider) {
		t.Fatalf("switch on: %+v", on)
	}
}

func TestClaims42MemberCorrectionsMergedByTime(t *testing.T) {
	m := buildClaims(t, obsSpec{key: entry.ClaimKey{Sc: scProject("project-alpha"), Ss: entry.ClaimStated, D: true}, unit: "chats/synth-mt1", day: "2026-12-01", rows: []entry.ClaimCoord{wsRow("project-alpha")}})
	memberX := ApplicabilityCorrection{ID: "mx", At: "2026-12-01T10:00:00Z", Type: ApplicabilityNotHere, Place: &Place{System: SystemPersona, Project: "project-alpha"}}
	entryW := ApplicabilityCorrection{ID: "ew", At: "2026-12-10T10:00:00Z", Type: ApplicabilityHereToo, Place: &Place{System: SystemPersona, Project: "project-alpha"}}
	members := []ClaimsMember{{Claims: m, Corrections: []ClaimsCorrection{{Event: memberX}}}}
	// The member was excluded at alpha on 12-01; the class entry said "applies
	// here too" at alpha on 12-10. In log order the later widening wins.
	r := ReadClaimsMembers(members, ClaimsContext{ID: "synth-mt", Corrections: []ClaimsCorrection{{Event: entryW}}})
	expectMatch(t, "later entry widening", r, sessProject("project-alpha", now15), want{shown: true, cite: false})
	// The other way round: the entry widened first, the member was excluded later.
	memberX.At, entryW.At = "2026-12-10T10:00:00Z", "2026-12-01T10:00:00Z"
	members[0].Corrections = []ClaimsCorrection{{Event: memberX}}
	r2 := ReadClaimsMembers(members, ClaimsContext{ID: "synth-mt", Corrections: []ClaimsCorrection{{Event: entryW}}})
	expectMatch(t, "later member exclusion", r2, sessProject("project-alpha", now15), want{shown: false})
	// No times: the entry's own event goes after the member's.
	memberX.At, entryW.At = "", ""
	members[0].Corrections = []ClaimsCorrection{{Event: memberX}}
	r3 := ReadClaimsMembers(members, ClaimsContext{ID: "synth-mt", Corrections: []ClaimsCorrection{{Event: entryW}}})
	expectMatch(t, "untimed: entry after member", r3, sessProject("project-alpha", now15), want{shown: true, cite: false})
}

func TestClaims41LegacySeedGroupIsUnknown(t *testing.T) {
	e := &entry.Entry{
		ID: "synth-ls", Count: 1, Origin: entry.Seed, Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{Source: "seed", Ref: "seed/persona/synth-s1", Day: "2026-11-01"}},
	}
	c, err := entry.LegacyClaims(e, entry.ClaimBornSeedConfirmed)
	if err != nil {
		t.Fatal(err)
	}
	r := readOne(t, c, ClaimsContext{ID: e.ID})
	if r.Groups[0].Group.K.B != entry.ClaimBornSeedConfirmed {
		t.Fatalf("the raw channel is still recorded: %+v", r.Groups[0].Group.K)
	}
	if v := r.Groups[0].App.Place.Value; v != TriUnstated {
		t.Fatalf("legacy confirmed seed global: %s, want unknown", v)
	}
}

func TestReadEntryClaimsLegacyFreezeRefused(t *testing.T) {
	e := &entry.Entry{
		ID: "synth-lr", Count: 1, Origin: entry.Behavior, Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}},
		ValidTo:  "when the release ships",
		Evidence: []entry.Evidence{{Source: "S1", Ref: "chats/synth-lr1", Day: "2026-12-01", Workspace: "project-alpha", SessionClass: entry.SessionDirectHuman, Role: "user"}},
	}
	if _, err := entry.LegacyClaims(e, ""); !errors.Is(err, entry.ErrClaimKeyDomain) {
		t.Fatalf("a legacy date outside the domain must be refused: %v", err)
	}
	r := ReadEntryClaims(e, nil, "", ClaimsContext{ID: e.ID})
	if r.Fallback != ClaimsFallbackEntryFields || len(r.Groups) != 1 {
		t.Fatalf("fallback %q groups %d", r.Fallback, len(r.Groups))
	}
	if v := r.Groups[0].App.Place.Value; v != TriUnstated {
		t.Fatalf("entry-field reading of a behaviour global: %s", v)
	}
	expectMatch(t, "alpha", r, sessProject("project-alpha", now15), want{shown: true, cite: false})
}

func reincludedClaims(t *testing.T, widens int) (ClaimsReading, []ClaimsCorrection) {
	t.Helper()
	c := buildClaims(t, obsSpec{key: entry.ClaimKey{Sc: scGlobal(), Ss: entry.ClaimStated, D: true}, unit: "chats/synth-main", day: "2026-12-01", rows: []entry.ClaimCoord{mainRow()}})
	cs := []ClaimsCorrection{{Event: ApplicabilityCorrection{ID: "x1", At: "2026-12-02T00:00:00Z", Type: ApplicabilityNotHere, Place: &Place{System: SystemPersona, Project: "project-beta"}}}}
	for i := 0; i < widens; i++ {
		task := "agents/synth-t" + string(rune('a'+i/26)) + string(rune('a'+i%26))
		cs = append(cs, ClaimsCorrection{Event: ApplicabilityCorrection{ID: "w-" + task, At: "2026-12-03T00:00:00Z", Type: ApplicabilityHereToo, Place: &Place{System: SystemPersona, Project: "project-beta", Task: task}}})
	}
	return ReadClaims(c, ClaimsContext{ID: "synth-re", Corrections: cs}), cs
}

func TestFoldReincludedBelowExclusion(t *testing.T) {
	r, cs := reincludedClaims(t, 1)
	beta := WirePlace{Kind: WirePlaceProject, ID: "project-beta", Name: "project-beta"}
	task := WirePlace{Kind: WirePlaceTask, ID: "agents/synth-taa", Name: "agents/synth-taa"}
	atTask := SessionFacts{Place: Place{System: SystemPersona, Project: "project-beta", Task: "agents/synth-taa"}, Actor: ActorWorker, Now: now15}
	atOther := SessionFacts{Place: Place{System: SystemPersona, Project: "project-beta", Task: "agents/synth-tzz"}, Actor: ActorWorker, Now: now15}
	expectMatch(t, "per group at the reopened task", r, atTask, want{shown: true, cite: false})

	// The Hub reads reincluded: the exclusion goes out with the reopened node.
	w := FoldForWire(r, cs, now15, true)
	foldNoViolation(t, "reincluded", w)
	if !reflect.DeepEqual(w.Where.Excluded, []WirePlace{beta}) || !reflect.DeepEqual(w.Where.Reincluded, []WirePlace{task}) {
		t.Fatalf("excluded %+v reincluded %+v", w.Where.Excluded, w.Where.Reincluded)
	}
	if !WireMatch(w, atTask) || WireMatch(w, atOther) || WireMatch(w, sessProject("project-beta", now15)) {
		t.Fatalf("wire: task %v other %v beta %v", WireMatch(w, atTask), WireMatch(w, atOther), WireMatch(w, sessProject("project-beta", now15)))
	}

	// The Hub does not read it yet: the exclusion is not sent, inexact.
	w2 := FoldForWire(r, cs, now15, false)
	foldNoViolation(t, "no reincluded", w2)
	if len(w2.Where.Excluded) != 0 || len(w2.Where.Reincluded) != 0 || !hasReason(w2.Inexact, FoldInexactExclusionDrop) {
		t.Fatalf("fallback: %+v", w2)
	}
	if !WireMatch(w2, atTask) {
		t.Fatalf("fallback must carry at the reopened task")
	}
}

func TestFoldReincludedOverLimitIsNotCut(t *testing.T) {
	r, cs := reincludedClaims(t, 33)
	w := FoldForWire(r, cs, now15, true)
	foldNoViolation(t, "33 reopened nodes", w)
	if len(w.Where.Excluded) != 0 || len(w.Where.Reincluded) != 0 || !hasReason(w.Inexact, FoldInexactExclusionDrop) {
		t.Fatalf("over the limit: excluded %d reincluded %d inexact %v", len(w.Where.Excluded), len(w.Where.Reincluded), w.Inexact)
	}
}

func TestWireMatchCollapsesInnerWhiteSpace(t *testing.T) {
	c := buildClaims(t, obsSpec{key: entry.ClaimKey{Sc: scProject("Project  Alpha"), Ss: entry.ClaimStated}, unit: "chats/synth-ws1", day: "2026-12-01", rows: []entry.ClaimCoord{wsRow("project  alpha")}})
	w := FoldForWire(ReadClaims(c, ClaimsContext{ID: "synth-ws"}), nil, now15, false)
	foldNoViolation(t, "double space", w)
	if w.Where.Mode != WireModeLimited || len(w.Where.Places) != 1 || w.Where.Places[0].ID != "project alpha" {
		t.Fatalf("where %+v", w.Where)
	}
	if !WireMatch(w, sessProject("Project  Alpha", now15)) || !WireMatch(w, sessProject("project alpha", now15)) {
		t.Fatalf("the Hub compares names with inner white space collapsed")
	}
	if WireMatch(w, sessProject("project-alpha", now15)) {
		t.Fatalf("a different name must not match")
	}
}
