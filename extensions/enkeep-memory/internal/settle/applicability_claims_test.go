package settle

import (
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
	// A legacy about-me group (channel written at freeze) is unlimited.
	about := &entry.Entry{
		ID: "synth-l1", Count: 1, Origin: entry.SelfReport, Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{Source: "S1", Ref: "chats/synth-about", Day: "2026-11-01", SessionClass: entry.SessionDirectHuman, Role: "user"}},
	}
	c, err := entry.LegacyClaims(about, entry.ClaimBornAboutMe, func(entry.Evidence) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	r := readOne(t, c, ClaimsContext{ID: about.ID})
	if v := r.Groups[0].App.Place.Value; v != TriUnlimited {
		t.Fatalf("legacy about-me: %s", v)
	}
	// A legacy behaviour global (no channel) is unknown: carried with the tail
	// outside the place it was said, without it inside.
	beh := &entry.Entry{
		ID: "synth-l2", Count: 1, Origin: entry.Behavior, Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{Source: "S1", Ref: "chats/synth-w", Day: "2026-11-01", Workspace: "project-alpha", SessionClass: entry.SessionDirectHuman, Role: "user"}},
	}
	c2, _ := entry.LegacyClaims(beh, "", nil)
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
		c, err := entry.LegacyClaims(e, born, func(entry.Evidence) bool { return born != "" })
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
}

func TestReadEntryClaimsFallsBackToLegacy(t *testing.T) {
	e := &entry.Entry{
		ID: "synth-fb", Count: 1, Origin: entry.Behavior, Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "project-alpha"}},
		Evidence: []entry.Evidence{{Source: "S1", Ref: "chats/synth-f1", Day: "2026-12-01", Workspace: "project-alpha", SessionClass: entry.SessionDirectHuman, Role: "user"}},
	}
	// No stored groups: read through the legacy freeze.
	r := ReadEntryClaims(e, nil, "", nil, ClaimsContext{ID: e.ID})
	if r.Fallback != entry.ClaimsUnreadableAbsent || len(r.Groups) != 1 || r.Groups[0].Group.K.Ss != entry.ClaimLegacy {
		t.Fatalf("fallback: %q %d", r.Fallback, len(r.Groups))
	}
	// Stored groups whose digest no longer matches the evidence: legacy too.
	stale := buildClaims(t, obsSpec{key: entry.ClaimKey{Sc: scGlobal(), Ss: entry.ClaimStated, D: true}, unit: "chats/synth-f1", day: "2026-12-01", rows: []entry.ClaimCoord{mainRow()}})
	stale.Seen = "e1-0000000000000000"
	r2 := ReadEntryClaims(e, stale, "", nil, ClaimsContext{ID: e.ID})
	if r2.Fallback != entry.ClaimsUnreadableSeen || r2.Groups[0].Group.K.Ss != entry.ClaimLegacy {
		t.Fatalf("stale fallback: %q", r2.Fallback)
	}
	// Matching digest: the stored groups are read.
	stale.Seen = entry.ClaimsSeenDigest(e.Evidence)
	r3 := ReadEntryClaims(e, stale, "", nil, ClaimsContext{ID: e.ID})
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
