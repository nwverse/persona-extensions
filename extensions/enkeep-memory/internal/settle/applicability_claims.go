package settle

import (
	"strings"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

// This file reads the three applicability readings from a claims store
// (entry.Claims, design 68 sections 4.1-4.4): every group is fed to the
// merged ComputeApplicability unchanged, then the groups are combined per
// session. It is pure and not wired anywhere yet.

// ClaimsSupersession is the 4.3 switch: a later, direct, change-marked,
// limited group with the same condition stops the everywhere group from
// counting outside its limited line. Off until the change mark is evaluated.
const ClaimsSupersession = false

// HubSystemPersona is the Hub's id for this system (H2
// memoryapp.SystemPersona). The fold maps SystemPersona to it; the wiring
// checks the Hub's current system id against it.
const HubSystemPersona = "persona"

// ClaimsCorrection is one correction event with its grade. The main-line
// correction type has no grade field yet; Reading marks a rule-booked
// (by=reading) event, false a user (by=user) event. The wiring fills it from
// the correction log's read function once that carries the grade.
type ClaimsCorrection struct {
	Event   ApplicabilityCorrection
	Reading bool
}

// ClaimsContext is what a reading needs besides the groups.
type ClaimsContext struct {
	ID             string
	PersonFact     bool
	KnownProjects  []string
	MainSpaceNames []string
	// Seed is the entry's seed record; it is given to seed-born groups only.
	Seed *entry.SeedInfo
	// TodoClosed maps a to-do id to its close day, for groups ending with a to-do.
	TodoClosed map[string]string
	// Corrections are the entry's correction events in log order.
	Corrections []ClaimsCorrection
}

// ClaimGroupReading is one group with its computed readings.
type ClaimGroupReading struct {
	Group entry.ClaimGroup
	Input ApplicabilityInput
	App   Applicability
}

// ClaimsReading is an entry's groups, read.
type ClaimsReading struct {
	ID     string
	Groups []ClaimGroupReading
	// Fallback is set when the stored groups could not be trusted and the
	// entry was read through the legacy freeze (an entry.ClaimsUnreadable* value).
	Fallback  string
	supersede bool
}

// ClaimsMember is one member of a class or abstract entry.
type ClaimsMember struct {
	Claims *entry.Claims
	// Dead marks a deleted, merged or wrong-marked member; it is skipped.
	Dead bool
	// Corrections are the member's own events. Only its user-grade exclusions
	// (and revocations) act, and only on its own groups.
	Corrections []ClaimsCorrection
	Members     []ClaimsMember
}

// claimsMemberDepth is how deep members are read (entryHasExplicitGlobalDepth).
const claimsMemberDepth = 2

func claimHasGlobal(k entry.ClaimKey) bool {
	for _, s := range k.Sc {
		if s.K == entry.ScopeGlobal {
			return true
		}
	}
	return false
}

func claimCoordRef(c entry.ClaimCoord) string {
	if c.T != "" {
		return c.T
	}
	if c.S == "" && c.RK != "" {
		return c.RK + "/"
	}
	return ""
}

// claimCoordSystem is the system key of a coordinate.
func claimCoordSystem(c entry.ClaimCoord) string {
	ref := claimCoordRef(c)
	if ref == "" && c.RK != "" {
		ref = c.RK + "/"
	}
	return SystemOfSource(c.S, ref)
}

// claimChannelHolds is the read-time birth channel test (design 68 4.1).
func claimChannelHolds(g entry.ClaimGroup) bool {
	if !claimHasGlobal(g.K) {
		return false
	}
	switch g.K.B {
	case entry.ClaimBornAboutMe, entry.ClaimBornOnboarding:
		return true
	case entry.ClaimBornSeedConfirmed:
		if g.K.Ss == entry.ClaimDefaulted || len(g.P) == 0 {
			return false
		}
		for _, p := range g.P {
			if claimCoordSystem(p) != SystemPersona {
				return false
			}
		}
		return true
	}
	return false
}

// ClaimGroupLegacyDefaultGlobal is the group's LegacyDefaultGlobal (8.2①):
// false (the global counts) when the birth channel holds, or, without a
// channel, when the user directly stated a written global; true otherwise. A
// degraded legacy group's global never counts; its concrete scopes still bind.
func ClaimGroupLegacyDefaultGlobal(g entry.ClaimGroup) bool {
	if !claimHasGlobal(g.K) {
		return false
	}
	if g.Dg {
		return true
	}
	if claimChannelHolds(g) {
		return false
	}
	if g.K.Ss == entry.ClaimLegacy {
		return true
	}
	return !(g.K.D && g.K.Ss == entry.ClaimStated)
}

// claimGroupCorrections picks the events a group receives: user-grade events
// all go through; a reading-grade exclusion reaches only groups the user did
// not state directly (69 section 3 item 7 note b).
func claimGroupCorrections(g entry.ClaimGroup, cs []ClaimsCorrection) []ApplicabilityCorrection {
	out := make([]ApplicabilityCorrection, 0, len(cs))
	for _, c := range cs {
		if c.Reading && g.K.D && normalizeCorrectionType(c.Event.Type) == ApplicabilityNotHere {
			continue
		}
		out = append(out, c.Event)
	}
	return out
}

// ClaimGroupInput builds the ComputeApplicability input of one group.
func ClaimGroupInput(g entry.ClaimGroup, ctx ClaimsContext) ApplicabilityInput {
	in := ApplicabilityInput{
		ID:                  ctx.ID + "#" + g.ID,
		LegacyDefaultGlobal: ClaimGroupLegacyDefaultGlobal(g),
		PersonFact:          ctx.PersonFact,
		KnownProjects:       ctx.KnownProjects,
		MainSpaceNames:      ctx.MainSpaceNames,
		Reach:               g.K.R,
		Corrections:         claimGroupCorrections(g, ctx.Corrections),
		Evidence:            make([]entry.Evidence, 0, len(g.P)),
	}
	for i, s := range g.K.Sc {
		name := s.N
		if i < len(g.SN) && strings.TrimSpace(g.SN[i]) != "" {
			name = g.SN[i]
		}
		if s.K == entry.ScopeGlobal {
			name = ""
		}
		in.Scopes = append(in.Scopes, entry.Scope{Kind: s.K, Name: name})
	}
	if t := g.K.T; t != nil {
		in.Horizon = t.H
		in.TimeUnlimitedStated = t.Lt && g.K.D
		if t.F != "" || t.U != "" {
			in.Vt = &entry.ValidTime{F: t.F, T: t.U}
		}
		if t.Todo != "" {
			in.TodoEnd = &TodoEndRef{TodoID: t.Todo, ResolvedAt: ctx.TodoClosed[t.Todo]}
		}
	}
	if g.K.B == entry.ClaimBornSeedConfirmed || g.K.B == entry.ClaimBornSeedOther {
		in.Seed = ctx.Seed
	}
	for _, r := range g.K.To {
		in.AddressedActors = append(in.AddressedActors, ActorRole(r))
	}
	for _, p := range g.P {
		in.Evidence = append(in.Evidence, entry.Evidence{
			Source:       p.S,
			Ref:          claimCoordRef(p),
			Day:          p.Z,
			Workspace:    p.Ws,
			Space:        p.Sp,
			SessionClass: entry.SessionClass(p.Cls),
			Authority:    entry.SpeakerAuthority(p.Au),
			Role:         p.Ro,
			Era:          p.Era,
		})
	}
	return in
}

// ReadClaims reads every group of a store.
func ReadClaims(c *entry.Claims, ctx ClaimsContext) ClaimsReading {
	return readClaims(c, ctx, ClaimsSupersession)
}

func readClaims(c *entry.Claims, ctx ClaimsContext, supersede bool) ClaimsReading {
	r := ClaimsReading{ID: ctx.ID, supersede: supersede}
	if c == nil {
		return r
	}
	for _, g := range c.G {
		in := ClaimGroupInput(g, ctx)
		r.Groups = append(r.Groups, ClaimGroupReading{Group: g, Input: in, App: ComputeApplicability(in)})
	}
	return r
}

// ReadEntryClaims reads an entry: its stored groups when they can be trusted
// for its evidence, otherwise the legacy freeze of its entry-level fields
// (born and fromBorn as for entry.LegacyClaims).
func ReadEntryClaims(e *entry.Entry, c *entry.Claims, born string, fromBorn func(entry.Evidence) bool, ctx ClaimsContext) ClaimsReading {
	var ev []entry.Evidence
	if e != nil {
		ev = e.Evidence
	}
	ok, why := c.ReadableFor(ev)
	if ok {
		return ReadClaims(c, ctx)
	}
	lc, err := entry.LegacyClaims(e, born, fromBorn)
	if err != nil {
		lc = nil
	}
	r := ReadClaims(lc, ctx)
	r.Fallback = why
	return r
}

// ReadClaimsMembers reads a class or abstract entry from its live members
// (design 68 4.2): the entry-level fields are not used; the entry's own
// corrections act on every member group; a member's own user-grade
// exclusions act on that member's groups only. Members are read two levels deep.
func ReadClaimsMembers(members []ClaimsMember, ctx ClaimsContext) ClaimsReading {
	r := ClaimsReading{ID: ctx.ID, supersede: ClaimsSupersession}
	collectMembers(&r, members, ctx, nil, 1)
	return r
}

func collectMembers(r *ClaimsReading, members []ClaimsMember, ctx ClaimsContext, inherited []ClaimsCorrection, depth int) {
	if depth > claimsMemberDepth {
		return
	}
	for _, m := range members {
		if m.Dead {
			continue
		}
		own := append(append([]ClaimsCorrection{}, inherited...), memberExclusions(m.Corrections)...)
		mctx := ctx
		mctx.Corrections = append(append([]ClaimsCorrection{}, ctx.Corrections...), own...)
		if m.Claims != nil {
			sub := readClaims(m.Claims, mctx, r.supersede)
			r.Groups = append(r.Groups, sub.Groups...)
		}
		collectMembers(r, m.Members, ctx, own, depth+1)
	}
}

// memberExclusions keeps a member's user-grade exclusions and revocations.
func memberExclusions(cs []ClaimsCorrection) []ClaimsCorrection {
	var out []ClaimsCorrection
	for _, c := range cs {
		if c.Reading {
			continue
		}
		switch normalizeCorrectionType(c.Event.Type) {
		case ApplicabilityNotHere, ApplicabilityRevoke:
			out = append(out, c)
		}
	}
	return out
}

// claimGroupCoversSession reports whether a group has a coordinate or a limit
// node on the session's place line (design 68 4.4).
func claimGroupCoversSession(a Applicability, sess placeNode) bool {
	for _, u := range a.Place.UsedAt {
		if placeSameLine(explicitPlaceNode(u), sess) {
			return true
		}
	}
	for _, l := range a.Place.LimitedTo {
		if placeSameLine(explicitPlaceNode(l), sess) {
			return true
		}
	}
	return false
}

// claimOnLimitedLine reports whether the session is on (or cannot be told
// apart from) the limited line of a group.
func claimOnLimitedLine(a Applicability, sess placeNode) bool {
	for _, l := range a.Place.LimitedTo {
		ln := explicitPlaceNode(l)
		if placeSameLine(ln, sess) || placeIndeterminate(ln, sess) {
			return true
		}
	}
	return false
}

// claimLastDirectDay is the last day the user directly said a group.
func claimLastDirectDay(g entry.ClaimGroup) string {
	if !g.K.D {
		return ""
	}
	return g.LastDay()
}

// claimSuperseded reports, for each group, whether 4.3 stops it from counting
// at this session.
func claimSuperseded(r ClaimsReading, sess placeNode, now string) []bool {
	out := make([]bool, len(r.Groups))
	if !r.supersede {
		return out
	}
	for i, ge := range r.Groups {
		if ge.App.Place.Value != TriUnlimited {
			continue
		}
		last := claimLastDirectDay(ge.Group)
		for j, gl := range r.Groups {
			if i == j {
				continue
			}
			k := gl.Group.K
			if !k.D || gl.Group.Cg == "" || gl.App.Place.Value != TriLimited {
				continue
			}
			if k.C != ge.Group.K.C || gl.Group.Cg <= last {
				continue
			}
			if active, _ := timeDimensionActive(gl.App.Time, now); !active {
				continue // the limited group expired: the everywhere group is back
			}
			if !claimOnLimitedLine(gl.App, sess) {
				out[i] = true
				break
			}
		}
	}
	return out
}

// claimTimeActive is the 4.4 time reading at one session.
func claimTimeActive(r ClaimsReading, sess placeNode, now string) (bool, string) {
	var cands []int
	for i, g := range r.Groups {
		if claimGroupCoversSession(g.App, sess) {
			cands = append(cands, i)
		}
	}
	if len(cands) == 0 {
		for i := range r.Groups {
			cands = append(cands, i)
		}
	}
	var direct []int
	for _, i := range cands {
		if r.Groups[i].Group.K.D {
			direct = append(direct, i)
		}
	}
	if len(direct) > 0 {
		cands = direct
	}
	later := func(a, b int) bool { // a said later than b
		ga, gb := &r.Groups[a].Group, &r.Groups[b].Group
		if la, lb := ga.LastDay(), gb.LastDay(); la != lb {
			return la > lb
		}
		if fa, fb := ga.FirstDay(), gb.FirstDay(); fa != fb {
			return fa > fb
		}
		return ga.ID > gb.ID
	}
	w := -1
	for _, i := range cands {
		if r.Groups[i].App.Time.Value == TriUnstated {
			continue
		}
		if w < 0 || later(i, w) {
			w = i
		}
	}
	if w < 0 {
		return true, ""
	}
	active, why := timeDimensionActive(r.Groups[w].App.Time, now)
	if active {
		return true, ""
	}
	// A later direct sighting without a time stance restarts the rule from its day.
	wLast := r.Groups[w].Group.LastDay()
	tp := TimePoint(strings.TrimSpace(now))
	for _, i := range cands {
		g := r.Groups[i]
		if !g.Group.K.D || g.App.Time.Value != TriUnstated {
			continue
		}
		if d := g.Group.LastDay(); d > wLast && Valid(&entry.ValidTime{F: d}, tp) {
			return true, ""
		}
	}
	return false, why
}

// MatchClaims combines the groups at one session (design 68 4.2-4.4): a group
// counts when its place and actor readings let it through here (the user's
// exclusions reach every group, so they win over everything) and 4.3 does
// not stop it; the time reading is chosen per place across the groups; the
// widest counting group decides the citation tail.
func MatchClaims(r ClaimsReading, f SessionFacts) MatchResult {
	if len(r.Groups) == 0 {
		return MatchResult{Shown: false, Reason: HidePlaceMismatch, Detail: "the entry has no readable group", Citations: []Citation{}}
	}
	sess := sessionPlaceNode(f)
	superseded := claimSuperseded(r, sess, f.Now)

	var best *MatchResult
	var firstHidden *MatchResult
	for i, g := range r.Groups {
		noTime := g.App
		noTime.Time = TimeApplicability{Value: TriUnstated, Basis: []string{}}
		res := Match(noTime, f)
		if !res.Shown {
			if firstHidden == nil {
				h := res
				firstHidden = &h
			}
			continue
		}
		if superseded[i] {
			if firstHidden == nil {
				h := hiddenResult(res, HidePlaceMismatch, "superseded by a later direct change limited elsewhere")
				firstHidden = &h
			}
			continue
		}
		if best == nil || claimResultBetter(res, *best) {
			b := res
			best = &b
		}
	}
	if best == nil {
		return *firstHidden
	}
	if active, why := claimTimeActive(r, sess, f.Now); !active {
		return hiddenResult(*best, HideExpired, why)
	}
	return *best
}

// claimResultBetter prefers a verified result, then one without a tail.
func claimResultBetter(a, b MatchResult) bool {
	ua := boolInt(a.PlaceUnverified) + boolInt(a.ActorUnverified)
	ub := boolInt(b.PlaceUnverified) + boolInt(b.ActorUnverified)
	if ua != ub {
		return ua < ub
	}
	return !a.Cite && b.Cite
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
