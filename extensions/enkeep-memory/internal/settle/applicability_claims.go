package settle

import (
	"sort"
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
		// A legacy seed group cannot tell an imported global from the old
		// code fill of an empty seed scope: it reads as unknown.
		if g.K.Ss == entry.ClaimDefaulted || g.K.Ss == entry.ClaimLegacy || len(g.P) == 0 {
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
// (born as for entry.LegacyClaims).
func ReadEntryClaims(e *entry.Entry, c *entry.Claims, born string, ctx ClaimsContext) ClaimsReading {
	var ev []entry.Evidence
	if e != nil {
		ev = e.Evidence
	}
	ok, why := c.ReadableFor(ev)
	if ok {
		return ReadClaims(c, ctx)
	}
	lc, err := entry.LegacyClaims(e, born)
	if err != nil {
		// The entry's own fields hold a value the key cannot (a date outside
		// the domain): read those fields as before, with the global unknown.
		in := ApplicabilityFromEntry(e, true, allEvents(ctx.Corrections), ctx.KnownProjects)
		in.ID = ctx.ID
		in.MainSpaceNames = ctx.MainSpaceNames
		r := ClaimsReading{ID: ctx.ID, supersede: ClaimsSupersession, Fallback: ClaimsFallbackEntryFields}
		r.Groups = []ClaimGroupReading{{Input: in, App: ComputeApplicability(in)}}
		return r
	}
	r := ReadClaims(lc, ctx)
	r.Fallback = why
	return r
}

// ClaimsFallbackEntryFields is the Fallback of an entry whose legacy freeze was
// refused (a key value out of the domain): it is read from its own fields.
const ClaimsFallbackEntryFields = "legacy_freeze_refused"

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
		mctx.Corrections = mergeCorrectionsByAt(own, ctx.Corrections)
		if m.Claims != nil {
			sub := readClaims(m.Claims, mctx, r.supersede)
			r.Groups = append(r.Groups, sub.Groups...)
		}
		collectMembers(r, m.Members, ctx, own, depth+1)
	}
}

// mergeCorrectionsByAt merges a member's events with the entry's own events,
// each list in log order, by their At time. When the order cannot be told (a
// missing At or the same At) the entry's own event goes after the member's.
func mergeCorrectionsByAt(member, own []ClaimsCorrection) []ClaimsCorrection {
	out := make([]ClaimsCorrection, 0, len(member)+len(own))
	i, j := 0, 0
	for i < len(member) && j < len(own) {
		ma, oa := strings.TrimSpace(member[i].Event.At), strings.TrimSpace(own[j].Event.At)
		if ma != "" && oa != "" && oa < ma {
			out = append(out, own[j])
			j++
			continue
		}
		out = append(out, member[i])
		i++
	}
	out = append(out, member[i:]...)
	return append(out, own[j:]...)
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

// claimTimeChoose picks, for one session, the group whose time stance
// governs (4.4) and the latest later direct group without a time stance (the
// one that restarts the rule), as indexes or -1.
func claimTimeChoose(r ClaimsReading, sess placeNode) (int, int) {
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
		return -1, -1
	}
	wLast := r.Groups[w].Group.LastDay()
	n := -1
	for _, i := range cands {
		g := r.Groups[i]
		if !g.Group.K.D || g.App.Time.Value != TriUnstated || g.Group.LastDay() <= wLast {
			continue
		}
		if n < 0 || later(i, n) {
			n = i
		}
	}
	return w, n
}

// claimTimeActive is the 4.4 time reading at one session: the governing
// window, unless a later direct sighting without a time stance restarted the
// rule on or before now.
func claimTimeActive(r ClaimsReading, sess placeNode, now string) (bool, string) {
	w, n := claimTimeChoose(r, sess)
	if w < 0 {
		return true, ""
	}
	active, why := timeDimensionActive(r.Groups[w].App.Time, now)
	if active {
		return true, ""
	}
	if n >= 0 && Valid(&entry.ValidTime{F: r.Groups[n].Group.LastDay()}, TimePoint(strings.TrimSpace(now))) {
		return true, ""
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

// ---------------------------------------------------------------------------
// Fold for the Hub (design 68 section 5): one where/who/when block per entry.
// ---------------------------------------------------------------------------

// Wire modes of one applicability dimension (#25427).
const (
	WireModeLimited  = "limited"
	WireModeAny      = "any"
	WireModeUnstated = "unstated"
)

// Wire place kinds.
const (
	WirePlaceSystem  = "system"
	WirePlaceSpace   = "space"
	WirePlaceProject = "project"
	WirePlaceTask    = "task"
)

// Wire limits (#25427).
const (
	wireMaxPlaces    = 32
	wireMaxExecutors = 4
)

// Reasons the fold is not exact (counted by the exit audit, design 68 5.4).
const (
	FoldInexactActorPlace      = "actor_place_coupled"
	FoldInexactDeadlines       = "deadlines_differ"
	FoldInexactTooManyPlaces   = "places_over_32"
	FoldInexactSystemUnknown   = "system_unknown_sent_unstated"
	FoldInexactExternalInner   = "external_system_widened_inside"
	FoldInexactSameNameProject = "same_name_project_in_two_spaces"
	FoldInexactReadingBelow    = "reading_exclusion_direct_below"
	FoldInexactExclusionDrop   = "exclusion_not_expressible"
	FoldInexactActorExclusion  = "actor_exclusion_not_expressible"
	FoldInexactWider           = "fold_wider_at_some_session"
)

// Hard self-check violations: the fold must never produce these.
const (
	FoldViolationOffLine       = "limited_place_off_every_limited_line"
	FoldViolationReadingDirect = "reading_exclusion_where_direct_group_carries"
	FoldViolationNarrower      = "fold_narrower_at_some_session"
)

// WirePlace is one node of the Hub place line.
type WirePlace struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// WireWhere is the where block.
type WireWhere struct {
	Mode     string      `json:"mode"`
	Places   []WirePlace `json:"places,omitempty"`
	Excluded []WirePlace `json:"excluded,omitempty"`
	// Reincluded are the nodes below an exclusion where the user said "this
	// applies here too" later: at one of them or below it, the Hub skips the
	// excluded check. At most 32; sent only when the Hub supports the field.
	Reincluded []WirePlace `json:"reincluded,omitempty"`
}

// WireWho is the who block.
type WireWho struct {
	Mode      string   `json:"mode"`
	Executors []string `json:"executors,omitempty"`
}

// WireWhenEnd is the end of a validity window.
type WireWhenEnd struct {
	Date  string `json:"date,omitempty"`
	Event string `json:"event,omitempty"`
	Ref   string `json:"ref,omitempty"`
	Label string `json:"label,omitempty"`
}

// WireWhen is the when block.
type WireWhen struct {
	Mode  string       `json:"mode"`
	Start string       `json:"start,omitempty"`
	End   *WireWhenEnd `json:"end,omitempty"`
}

// WireDeadline is one place's own window when the places disagree; the
// condition sentence lists them (design 68 5.2).
type WireDeadline struct {
	Place Place
	When  WireWhen
}

// WireApplicability is the folded block plus the fold's own audit.
type WireApplicability struct {
	Where WireWhere `json:"where"`
	Who   WireWho   `json:"who"`
	When  WireWhen  `json:"when"`
	// Deadlines is set when the candidate places have different windows.
	Deadlines []WireDeadline `json:"-"`
	// Inexact lists why the fold differs from the per-group reading somewhere.
	Inexact []string `json:"-"`
	// Violations lists hard self-check failures (always empty when correct).
	Violations []string `json:"-"`
	// readingExcluded are the excluded nodes that came from reading-grade events.
	readingExcluded []WirePlace
}

func wireSystemID(sys string) string {
	if normCoord(sys) == SystemPersona {
		return HubSystemPersona
	}
	return normCoord(sys)
}

// wireFinest projects a current-system place onto its finest Hub node.
func wireFinest(p Place) (WirePlace, bool) {
	switch {
	case strings.TrimSpace(p.Task) != "":
		return WirePlace{Kind: WirePlaceTask, ID: normCoord(p.Task), Name: strings.TrimSpace(p.Task)}, true
	case strings.TrimSpace(p.Project) != "":
		return WirePlace{Kind: WirePlaceProject, ID: normCoord(p.Project), Name: strings.TrimSpace(p.Project)}, true
	case strings.TrimSpace(p.Space) != "":
		return WirePlace{Kind: WirePlaceSpace, ID: normCoord(p.Space), Name: strings.TrimSpace(p.Space)}, true
	case normCoord(p.System) != "":
		return WirePlace{Kind: WirePlaceSystem, ID: wireSystemID(p.System)}, true
	}
	return WirePlace{}, false
}

func wirePlaceEmptyBelowSystem(p Place) bool {
	return strings.TrimSpace(p.Space) == "" && strings.TrimSpace(p.Project) == "" && strings.TrimSpace(p.Task) == ""
}

// wireLimitNode projects a limit node: current system to its finest node,
// another known system to its system node only (5.1), an unknown system to
// nothing.
func wireLimitNode(p Place) (node WirePlace, external, ok bool) {
	sys := normCoord(p.System)
	switch {
	case sys == "":
		return WirePlace{}, false, false
	case sys == SystemPersona:
		n, ok := wireFinest(p)
		return n, false, ok
	default:
		return WirePlace{Kind: WirePlaceSystem, ID: wireSystemID(sys)}, true, true
	}
}

// wireUsedNode projects a said/used place for the citation rule (5.1): a main
// origin to its system node, a located origin to its finest node (an external
// one to its system node), an unlocated current-system origin to its task
// node, an unlocated external origin to its system node. A bare current-system
// origin that is not main (a seed origin) suppresses no tail and is dropped.
func wireUsedNode(p Place, mainRoots map[string]bool) (WirePlace, bool) {
	sys := normCoord(p.System)
	if sys == "" {
		return WirePlace{}, false
	}
	if sys != SystemPersona {
		return WirePlace{Kind: WirePlaceSystem, ID: wireSystemID(sys)}, true
	}
	if wirePlaceEmptyBelowSystem(p) {
		if mainRoots[sys] {
			return WirePlace{Kind: WirePlaceSystem, ID: wireSystemID(sys)}, true
		}
		return WirePlace{}, false
	}
	if strings.TrimSpace(p.Space) == "" && strings.TrimSpace(p.Project) == "" {
		return WirePlace{Kind: WirePlaceTask, ID: normCoord(p.Task), Name: strings.TrimSpace(p.Task)}, true
	}
	return wireFinest(Place{System: p.System, Space: p.Space, Project: p.Project})
}

func wireKindRank(kind string) int {
	switch kind {
	case WirePlaceSystem:
		return 0
	case WirePlaceSpace:
		return 1
	case WirePlaceProject:
		return 2
	}
	return 3
}

func wirePlaceKey(p WirePlace) string { return p.Kind + "\x1f" + p.ID }

// wireNodePlace turns a wire node back into a place, as the Hub reads it: a
// non-system node is in the current system.
func wireNodePlace(n WirePlace) Place {
	switch n.Kind {
	case WirePlaceSystem:
		if n.ID == HubSystemPersona {
			return Place{System: SystemPersona}
		}
		return Place{System: n.ID}
	case WirePlaceSpace:
		return Place{System: SystemPersona, Space: n.ID}
	case WirePlaceProject:
		return Place{System: SystemPersona, Project: n.ID}
	default:
		return Place{System: SystemPersona, Task: n.ID}
	}
}

type wireNodeSet struct {
	order []WirePlace
	last  map[string]string
	seen  map[string]bool
}

func newWireNodeSet() *wireNodeSet {
	return &wireNodeSet{seen: map[string]bool{}, last: map[string]string{}}
}

func (s *wireNodeSet) add(n WirePlace, day string) {
	k := wirePlaceKey(n)
	if !s.seen[k] {
		s.seen[k] = true
		s.order = append(s.order, n)
	}
	if day > s.last[k] {
		s.last[k] = day
	}
}

// sorted returns the nodes, system nodes first, then newest last day first,
// then by kind and id; and whether it had to drop nodes beyond the limit.
func (s *wireNodeSet) sorted(limit int) ([]WirePlace, bool) {
	out := append([]WirePlace{}, s.order...)
	sort.SliceStable(out, func(i, j int) bool {
		si, sj := out[i].Kind == WirePlaceSystem, out[j].Kind == WirePlaceSystem
		if si != sj {
			return si
		}
		li, lj := s.last[wirePlaceKey(out[i])], s.last[wirePlaceKey(out[j])]
		if li != lj {
			return li > lj
		}
		if out[i].Kind != out[j].Kind {
			return wireKindRank(out[i].Kind) < wireKindRank(out[j].Kind)
		}
		return out[i].ID < out[j].ID
	})
	if limit > 0 && len(out) > limit {
		return out[:limit], true
	}
	return out, false
}

func sortWirePlaces(ps []WirePlace) []WirePlace {
	sort.SliceStable(ps, func(i, j int) bool {
		if ps[i].Kind != ps[j].Kind {
			return wireKindRank(ps[i].Kind) < wireKindRank(ps[j].Kind)
		}
		return ps[i].ID < ps[j].ID
	})
	return ps
}

// claimGroupSystemUnknown: a limited group whose limit or origin system is
// unknown is sent as unstated (8.2④).
func claimGroupSystemUnknown(a Applicability) bool {
	if a.Place.SystemUnknown {
		return true
	}
	for _, l := range a.Place.LimitedTo {
		if normCoord(l.System) == "" {
			return true
		}
	}
	return false
}

func addInexact(w *WireApplicability, reason string) {
	for _, r := range w.Inexact {
		if r == reason {
			return
		}
	}
	w.Inexact = append(w.Inexact, reason)
}

func addViolation(w *WireApplicability, reason string) {
	for _, r := range w.Violations {
		if r == reason {
			return
		}
	}
	w.Violations = append(w.Violations, reason)
}

// FoldForWire folds a reading into the Hub's single block (design 68 5.1-5.4)
// at the moment now, with the entry's correction log split by grade.
// hubReincluded tells whether the Hub reads where.reincluded; without it an
// exclusion with a later "applies here too" below it is not sent (inexact).
func FoldForWire(r ClaimsReading, corrections []ClaimsCorrection, now string, hubReincluded bool) WireApplicability {
	var w WireApplicability
	foldWhere(&w, r, corrections, hubReincluded)
	foldWho(&w, r, corrections)
	foldWhen(&w, r, now)
	claimsFoldSelfCheck(&w, r, now)
	sort.Strings(w.Inexact)
	sort.Strings(w.Violations)
	return w
}

func foldWhere(w *WireApplicability, r ClaimsReading, corrections []ClaimsCorrection, hubReincluded bool) {
	anyUnlimited, anyUnstated := false, false
	limitNodes := newWireNodeSet()
	usedNodes := newWireNodeSet()
	projectSpaces := map[string]map[string]bool{}
	notePlace := func(p Place) {
		if normCoord(p.System) != SystemPersona || strings.TrimSpace(p.Project) == "" {
			return
		}
		k := normCoord(p.Project)
		if projectSpaces[k] == nil {
			projectSpaces[k] = map[string]bool{}
		}
		projectSpaces[k][normCoord(p.Space)] = true
	}
	for _, g := range r.Groups {
		a := g.App
		day := g.Group.LastDay()
		switch {
		case a.Place.Value == TriUnlimited:
			anyUnlimited = true
		case a.Place.Value == TriLimited && claimGroupSystemUnknown(a):
			anyUnstated = true
			addInexact(w, FoldInexactSystemUnknown)
		case a.Place.Value == TriLimited:
			for _, l := range a.Place.LimitedTo {
				n, external, ok := wireLimitNode(l)
				if !ok {
					continue
				}
				if external && !wirePlaceEmptyBelowSystem(l) {
					addInexact(w, FoldInexactExternalInner)
				}
				notePlace(l)
				limitNodes.add(n, day)
			}
		default:
			anyUnstated = true
		}
		// Only groups the wire reads as unstated lend their provenance to the
		// citation places: a limited group carries without a tail only on its
		// own line, which its limit nodes already cover.
		if a.Place.Value == TriUnstated || (a.Place.Value == TriLimited && claimGroupSystemUnknown(a)) {
			mainRoots := mainRootSystemSet(a.Place.MainRootSystems)
			for _, u := range a.Place.UsedAt {
				if n, ok := wireUsedNode(u, mainRoots); ok {
					notePlace(u)
					usedNodes.add(n, day)
				}
			}
		}
	}
	for _, spaces := range projectSpaces {
		if len(spaces) > 1 {
			addInexact(w, FoldInexactSameNameProject)
		}
	}

	switch {
	case anyUnlimited:
		w.Where.Mode = WireModeAny
	case anyUnstated:
		w.Where.Mode = WireModeUnstated
		// The limited groups' nodes join the citation places: those groups
		// carry there without a tail.
		for _, n := range limitNodes.order {
			usedNodes.add(n, limitNodes.last[wirePlaceKey(n)])
		}
		places, dropped := usedNodes.sorted(wireMaxPlaces)
		if dropped {
			addInexact(w, FoldInexactTooManyPlaces)
		}
		w.Where.Places = places
	default:
		places, dropped := limitNodes.sorted(0)
		if dropped || len(places) > wireMaxPlaces {
			// Dropping a limit node would narrow the entry: send it unstated,
			// with the limit nodes as citation places like any unstated fold.
			addInexact(w, FoldInexactTooManyPlaces)
			w.Where.Mode = WireModeUnstated
			for _, n := range limitNodes.order {
				usedNodes.add(n, limitNodes.last[wirePlaceKey(n)])
			}
			ps, _ := usedNodes.sorted(wireMaxPlaces)
			w.Where.Places = ps
		} else {
			w.Where.Mode = WireModeLimited
			w.Where.Places = sortWirePlaces(places)
		}
	}
	w.Where.Excluded, w.Where.Reincluded = foldExcluded(w, r, corrections, hubReincluded)
}

func gradeEvents(cs []ClaimsCorrection, reading bool) []ApplicabilityCorrection {
	var out []ApplicabilityCorrection
	for _, c := range cs {
		if c.Reading == reading || normalizeCorrectionType(c.Event.Type) == ApplicabilityRevoke {
			out = append(out, c.Event)
		}
	}
	return out
}

func allEvents(cs []ClaimsCorrection) []ApplicabilityCorrection {
	out := make([]ApplicabilityCorrection, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.Event)
	}
	return out
}

// foldExcluded sends user-grade exclusions as they are and reading-grade ones
// only where no directly stated group would carry (design 68 5.1). An
// exclusion with a later "applies here too" below it goes out with those
// nodes in reincluded when the Hub reads that field (at most 32 nodes);
// otherwise it is not sent and the fold is marked inexact.
func foldExcluded(w *WireApplicability, r ClaimsReading, corrections []ClaimsCorrection, hubReincluded bool) ([]WirePlace, []WirePlace) {
	user := replayApplicabilityCorrections(gradeEvents(corrections, false))
	all := replayApplicabilityCorrections(allEvents(corrections))
	out := newWireNodeSet()
	re := newWireNodeSet()
	var lifted []WirePlace // exclusions sent only because of reincluded
	if user.placeExcludeAll && len(user.placeWidened) == 0 {
		out.add(WirePlace{Kind: WirePlaceSystem, ID: HubSystemPersona}, "")
	}
	widened := make([]Place, 0, len(all.placeWidened))
	for _, rec := range all.placeWidened {
		widened = append(widened, rec.place)
	}
	addExcl := func(p Place) (WirePlace, bool) {
		sys := normCoord(p.System)
		switch {
		case sys == "":
			addInexact(w, FoldInexactExclusionDrop)
			return WirePlace{}, false
		case sys != SystemPersona && !wirePlaceEmptyBelowSystem(p):
			addInexact(w, FoldInexactExclusionDrop)
			return WirePlace{}, false
		}
		xn := explicitPlaceNode(p)
		var below []WirePlace
		for _, y := range widened {
			if placeCompare(xn, explicitPlaceNode(y)) != placeRelAncestor {
				continue
			}
			yn, ok := wireFinest(y)
			if !ok || (normCoord(y.System) != SystemPersona && !wirePlaceEmptyBelowSystem(y)) {
				// A reopened node the wire cannot name: the exclusion cannot go.
				addInexact(w, FoldInexactExclusionDrop)
				return WirePlace{}, false
			}
			below = append(below, yn)
		}
		if len(below) > 0 && !hubReincluded {
			addInexact(w, FoldInexactExclusionDrop)
			return WirePlace{}, false
		}
		n, _ := wireFinest(p)
		out.add(n, "")
		for _, y := range below {
			re.add(y, "")
		}
		if len(below) > 0 {
			lifted = append(lifted, n)
		}
		return n, true
	}
	for _, k := range sortedPlaceKeys(user.placeExcluded) {
		addExcl(user.placeExcluded[k])
	}
	for _, k := range sortedPlaceKeys(all.placeExcluded) {
		if _, isUser := user.placeExcluded[k]; isUser {
			continue
		}
		p := all.placeExcluded[k]
		switch claimDirectCarryAt(r, p) {
		case directCarryNone:
			if n, ok := addExcl(p); ok {
				w.readingExcluded = append(w.readingExcluded, n)
			}
		case directCarryBelow:
			addInexact(w, FoldInexactReadingBelow)
		}
	}
	reincluded, _ := re.sorted(0)
	if len(reincluded) > wireMaxPlaces {
		// Never cut the list: drop the exclusions that needed it instead.
		addInexact(w, FoldInexactExclusionDrop)
		drop := map[string]bool{}
		for _, n := range lifted {
			drop[wirePlaceKey(n)] = true
		}
		kept := w.readingExcluded[:0]
		for _, n := range w.readingExcluded {
			if !drop[wirePlaceKey(n)] {
				kept = append(kept, n)
			}
		}
		w.readingExcluded = kept
		ps, _ := out.sorted(0)
		var excl []WirePlace
		for _, n := range ps {
			if !drop[wirePlaceKey(n)] {
				excl = append(excl, n)
			}
		}
		return sortWirePlaces(excl), nil
	}
	ps, _ := out.sorted(0)
	return sortWirePlaces(ps), sortWirePlaces(reincluded)
}

func sortedPlaceKeys(m map[string]Place) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

type directCarry int

const (
	directCarryNone directCarry = iota
	directCarryAt
	directCarryBelow
)

// claimDirectCarryAt tells whether a directly stated group would carry at x
// (or something above x covers it), only below x, or nowhere on x's line.
func claimDirectCarryAt(r ClaimsReading, x Place) directCarry {
	xn := explicitPlaceNode(x)
	res := directCarryNone
	for _, g := range r.Groups {
		if !g.Group.K.D {
			continue
		}
		switch g.App.Place.Value {
		case TriUnlimited, TriUnstated:
			return directCarryAt
		case TriLimited:
			for _, l := range g.App.Place.LimitedTo {
				ln := explicitPlaceNode(l)
				if placeCovers(ln, xn) || placeIndeterminate(ln, xn) {
					return directCarryAt
				}
				if placeCompare(xn, ln) == placeRelAncestor {
					res = directCarryBelow
				}
			}
		}
	}
	return res
}

func foldWho(w *WireApplicability, r ClaimsReading, corrections []ClaimsCorrection) {
	anyUnlimited, anyUnstated := false, false
	roles := map[ActorRole]bool{}
	for _, g := range r.Groups {
		a := g.App.Actor
		switch a.Value {
		case TriUnlimited:
			anyUnlimited = true
		case TriLimited:
			for _, x := range a.LimitedTo {
				roles[x] = true
			}
		default:
			anyUnstated = true
		}
	}
	switch {
	case anyUnlimited:
		w.Who.Mode = WireModeAny
	case anyUnstated:
		w.Who.Mode = WireModeUnstated
	default:
		w.Who.Mode = WireModeLimited
		for x := range roles {
			w.Who.Executors = append(w.Who.Executors, string(x))
		}
		sort.Strings(w.Who.Executors)
		if len(w.Who.Executors) > wireMaxExecutors {
			w.Who.Mode, w.Who.Executors = WireModeUnstated, nil
		}
	}
	user := replayApplicabilityCorrections(gradeEvents(corrections, false))
	if len(user.actorExcluded) > 0 || user.actorExcludeAll {
		addInexact(w, FoldInexactActorExclusion)
	}
	// Place and actor are folded separately: when groups differ in both, the
	// union may carry a (place, actor) pair no single group carries.
	type pa struct{ place, actor string }
	seen := map[pa]bool{}
	places, actors := map[string]bool{}, map[string]bool{}
	for _, g := range r.Groups {
		p := string(g.App.Place.Value) + placeSetKey(g.App.Place.LimitedTo)
		x := string(g.App.Actor.Value) + roleSetKey(g.App.Actor.LimitedTo)
		seen[pa{p, x}] = true
		places[p], actors[x] = true, true
	}
	if len(places) > 1 && len(actors) > 1 && len(seen) < len(places)*len(actors) {
		addInexact(w, FoldInexactActorPlace)
	}
}

func placeSetKey(ps []Place) string {
	ks := make([]string, 0, len(ps))
	for _, p := range ps {
		ks = append(ks, placeKey(p))
	}
	sort.Strings(ks)
	return strings.Join(ks, "|")
}

func roleSetKey(rs []ActorRole) string {
	ks := make([]string, 0, len(rs))
	for _, r := range rs {
		ks = append(ks, string(r))
	}
	sort.Strings(ks)
	return strings.Join(ks, "|")
}

// wireWhenOf turns one group's time reading into a wire window.
func wireWhenOf(t TimeApplicability) WireWhen {
	switch t.Value {
	case TriUnlimited:
		return WireWhen{Mode: WireModeAny}
	case TriLimited:
		w := WireWhen{Mode: WireModeLimited}
		if t.Vt != nil {
			w.Start = t.Vt.F
			if t.Vt.T != "" {
				w.End = &WireWhenEnd{Date: t.Vt.T}
			}
		}
		if w.End == nil && t.TodoEnd != nil {
			if t.TodoEnd.ResolvedAt != "" {
				w.End = &WireWhenEnd{Date: t.TodoEnd.ResolvedAt}
			} else {
				w.End = &WireWhenEnd{Event: "todo_closed", Ref: t.TodoEnd.TodoID}
			}
		}
		return w
	}
	return WireWhen{Mode: WireModeUnstated}
}

func wireWhenKey(w WireWhen) string {
	k := w.Mode + "\x1f" + w.Start
	if w.End != nil {
		k += "\x1f" + w.End.Date + "\x1f" + w.End.Event + "\x1f" + w.End.Ref
	}
	return k
}

// claimWindowAt is the wire window the 4.4 reading gives at one session.
func claimWindowAt(r ClaimsReading, sess placeNode, now string) WireWhen {
	w, n := claimTimeChoose(r, sess)
	if w < 0 {
		return WireWhen{Mode: WireModeUnstated}
	}
	if n >= 0 && Valid(&entry.ValidTime{F: r.Groups[n].Group.LastDay()}, TimePoint(strings.TrimSpace(now))) {
		return WireWhen{Mode: WireModeUnstated}
	}
	return wireWhenOf(r.Groups[w].App.Time)
}

// wireWidest is the widest of several windows.
func wireWidest(ws []WireWhen) WireWhen {
	out := WireWhen{Mode: WireModeLimited}
	noStart, noEnd := false, false
	var endDate string
	for _, w := range ws {
		switch w.Mode {
		case WireModeAny:
			return WireWhen{Mode: WireModeAny}
		case WireModeUnstated:
			return WireWhen{Mode: WireModeUnstated}
		}
		if w.Start == "" {
			noStart = true
		} else if out.Start == "" || w.Start < out.Start {
			out.Start = w.Start
		}
		switch {
		case w.End == nil || w.End.Date == "":
			noEnd = true
		case w.End.Date > endDate:
			endDate = w.End.Date
		}
	}
	if noStart {
		out.Start = ""
	}
	if !noEnd && endDate != "" {
		out.End = &WireWhenEnd{Date: endDate}
	}
	if out.Start == "" && out.End == nil {
		return WireWhen{Mode: WireModeUnstated}
	}
	return out
}

const claimsUnrelatedPlace = "\x00unrelated"

// claimCandidateSessions lists the places the fold is checked at (5.4):
// every said/used place, limit, exclusion and widening, their ancestors, one
// unrelated place and the main conversation per system.
func claimCandidateSessions(r ClaimsReading, corrections []ClaimsCorrection) []Place {
	seen := map[string]bool{}
	var out []Place
	add := func(p Place) {
		p = cleanPlace(p)
		if normCoord(p.System) == "" {
			return
		}
		k := placeKey(p)
		if !seen[k] {
			seen[k] = true
			out = append(out, p)
		}
	}
	withAncestors := func(p Place) {
		add(Place{System: p.System})
		if strings.TrimSpace(p.Space) != "" {
			add(Place{System: p.System, Space: p.Space})
		}
		if strings.TrimSpace(p.Project) != "" {
			add(Place{System: p.System, Project: p.Project})
			add(Place{System: p.System, Space: p.Space, Project: p.Project})
		}
		if strings.TrimSpace(p.Task) != "" {
			add(p)
		}
	}
	systems := map[string]bool{SystemPersona: true}
	for _, g := range r.Groups {
		pa := g.App.Place
		for _, set := range [][]Place{pa.UsedAt, pa.LimitedTo, pa.NotApplicableAt, pa.WidenedTo} {
			for _, p := range set {
				withAncestors(p)
				if s := normCoord(p.System); s != "" {
					systems[s] = true
				}
			}
		}
	}
	for _, c := range corrections {
		if c.Event.Place != nil {
			withAncestors(*c.Event.Place)
		}
	}
	for s := range systems {
		add(Place{System: s, Project: claimsUnrelatedPlace})
	}
	sort.SliceStable(out, func(i, j int) bool { return placeKey(out[i]) < placeKey(out[j]) })
	return out
}

func claimSessionsFor(p Place, actor ActorRole, now string) []SessionFacts {
	f := SessionFacts{Place: p, Actor: actor, Now: now}
	if wirePlaceEmptyBelowSystem(p) {
		m := f
		m.MainConversation = true
		return []SessionFacts{m, f}
	}
	return []SessionFacts{f}
}

func claimCheckActors() [5]ActorRole {
	return [5]ActorRole{ActorMain, ActorLeader, ActorWorker, ActorBackground, ""}
}

// foldWhen computes the window at every candidate place the entry is carried
// at (ignoring time) and sends the common one, or the widest with the
// per-place deadlines for the condition sentence (5.2).
func foldWhen(w *WireApplicability, r ClaimsReading, now string) {
	type at struct {
		place Place
		when  WireWhen
	}
	var all []at
	keys := map[string]bool{}
	for _, p := range claimCandidateSessions(r, nil) {
		for _, f := range claimSessionsFor(p, "", now) {
			if !claimsShownIgnoringTime(r, f) {
				continue
			}
			ww := claimWindowAt(r, sessionPlaceNode(f), now)
			all = append(all, at{p, ww})
			keys[wireWhenKey(ww)] = true
		}
	}
	if len(all) == 0 {
		w.When = WireWhen{Mode: WireModeUnstated}
		return
	}
	if len(keys) == 1 {
		w.When = all[0].when
		return
	}
	ws := make([]WireWhen, 0, len(all))
	for _, a := range all {
		ws = append(ws, a.when)
	}
	w.When = wireWidest(ws)
	addInexact(w, FoldInexactDeadlines)
	wk := wireWhenKey(w.When)
	seen := map[string]bool{}
	for _, a := range all {
		k := placeKey(a.place) + "\x1e" + wireWhenKey(a.when)
		if wireWhenKey(a.when) == wk || seen[k] {
			continue
		}
		seen[k] = true
		w.Deadlines = append(w.Deadlines, WireDeadline{Place: a.place, When: a.when})
	}
}

// claimsShownIgnoringTime: some group counts here before the time reading.
func claimsShownIgnoringTime(r ClaimsReading, f SessionFacts) bool {
	sess := sessionPlaceNode(f)
	superseded := claimSuperseded(r, sess, f.Now)
	for i, g := range r.Groups {
		if superseded[i] {
			continue
		}
		noTime := g.App
		noTime.Time = TimeApplicability{Value: TriUnstated, Basis: []string{}}
		if Match(noTime, f).Shown {
			return true
		}
	}
	return false
}

// WireMatch is the Hub's reading of a folded block at one session, ported
// from the Hub matcher for the self-check: coordinates compared after
// trimming, lower-casing and collapsing inner white space; exclusions first
// (skipped at or below a reincluded node), then a limited place set,
// executors and the date window. A non-system node is read in the session's
// system; an uncomparable coordinate carries.
func WireMatch(w WireApplicability, f SessionFacts) bool {
	sess := hubSessionNode(f)
	reincluded := false
	for _, n := range w.Where.Reincluded {
		switch hubCompare(hubReferenceNode(n, sess.coords[0]), sess) {
		case hubPlaceEqual, hubPlaceAncestor:
			reincluded = true
		}
	}
	if !reincluded {
		for _, x := range w.Where.Excluded {
			if hubMainExplicitlyExcludes(x, f) {
				return false
			}
			switch hubCompare(hubReferenceNode(x, sess.coords[0]), sess) {
			case hubPlaceEqual, hubPlaceAncestor:
				return false
			}
		}
	}
	if w.Where.Mode == WireModeLimited && len(w.Where.Places) > 0 {
		ok := false
		for _, p := range w.Where.Places {
			switch hubCompare(hubReferenceNode(p, sess.coords[0]), sess) {
			case hubPlaceEqual, hubPlaceAncestor, hubPlaceDescendant, hubPlaceUnknown:
				ok = true
			}
		}
		if !ok {
			return false
		}
	}
	if w.Who.Mode == WireModeLimited && len(w.Who.Executors) > 0 {
		role := hubCoord(string(f.Actor))
		switch role {
		case "main", "leader", "worker", "background":
			in := false
			for _, e := range w.Who.Executors {
				if e == role {
					in = true
				}
			}
			if !in {
				return false
			}
		}
	}
	if w.When.Mode == WireModeLimited {
		vt := &entry.ValidTime{F: w.When.Start}
		if w.When.End != nil {
			vt.T = w.When.End.Date
		}
		if !Valid(vt, TimePoint(strings.TrimSpace(f.Now))) {
			return false
		}
	}
	return true
}

// Place geometry of the Hub matcher (ported for WireMatch only).
const (
	hubPlaceUnknown = iota
	hubPlaceConflict
	hubPlaceEqual
	hubPlaceAncestor
	hubPlaceDescendant
)

type hubNode struct {
	coords        [4]string
	root          bool
	unlocated     bool
	systemUnknown bool
}

func hubCoord(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(s))), " ")
}

func hubSessionNode(f SessionFacts) hubNode {
	sys := hubCoord(f.Place.System)
	if sys == SystemPersona {
		sys = HubSystemPersona
	}
	n := hubNode{coords: [4]string{sys, hubCoord(f.Place.Space), hubCoord(f.Place.Project), hubCoord(f.Place.Task)}}
	if sys == "" {
		n.systemUnknown = true
		return n
	}
	if f.MainConversation {
		n.root = true
		n.coords = [4]string{sys, "", "", ""}
		return n
	}
	if n.coords[1] == "" && n.coords[2] == "" && n.coords[3] == "" {
		n.unlocated = true
	}
	return n
}

func hubReferenceNode(p WirePlace, currentSystem string) hubNode {
	n := hubNode{}
	id := hubCoord(p.ID)
	switch p.Kind {
	case WirePlaceSystem:
		n.coords[0] = id
		n.root = true
	case WirePlaceSpace:
		n.coords = [4]string{currentSystem, id, "", ""}
	case WirePlaceProject:
		n.coords = [4]string{currentSystem, "", id, ""}
	case WirePlaceTask:
		n.coords = [4]string{currentSystem, "", "", id}
	default:
		n.systemUnknown = true
	}
	if n.coords[0] == "" {
		n.systemUnknown = true
	}
	return n
}

func hubMainExplicitlyExcludes(x WirePlace, f SessionFacts) bool {
	if !f.MainConversation {
		return false
	}
	id := hubCoord(x.ID)
	switch x.Kind {
	case WirePlaceSpace:
		space := hubCoord(f.Place.Space)
		return id == "main" || (space != "" && id == space)
	case WirePlaceTask:
		task := hubCoord(f.Place.Task)
		return task != "" && id == task
	}
	return false
}

func hubCompare(a, b hubNode) int {
	if a.systemUnknown || b.systemUnknown {
		return hubPlaceUnknown
	}
	if a.coords[0] != b.coords[0] {
		return hubPlaceConflict
	}
	switch {
	case a.root && b.root:
		return hubPlaceEqual
	case a.root:
		return hubPlaceAncestor
	case b.root:
		return hubPlaceDescendant
	case a.unlocated || b.unlocated:
		return hubPlaceUnknown
	}
	for i := 1; i <= 3; i++ {
		if a.coords[i] != "" && b.coords[i] != "" && a.coords[i] != b.coords[i] {
			return hubPlaceConflict
		}
	}
	la, lb := hubFinest(a.coords), hubFinest(b.coords)
	if la == 0 || lb == 0 {
		return hubPlaceUnknown
	}
	aCoversB := la <= lb && b.coords[la] == a.coords[la]
	bCoversA := lb <= la && a.coords[lb] == b.coords[lb]
	switch {
	case aCoversB && bCoversA:
		return hubPlaceEqual
	case aCoversB:
		return hubPlaceAncestor
	case bCoversA:
		return hubPlaceDescendant
	}
	return hubPlaceUnknown
}

func hubFinest(c [4]string) int {
	for i := 3; i >= 1; i-- {
		if c[i] != "" {
			return i
		}
	}
	return 0
}

// claimsFoldSelfCheck compares the fold with the per-group reading at every
// candidate session and runs the two hard checks (5.4).
func claimsFoldSelfCheck(w *WireApplicability, r ClaimsReading, now string) {
	if w.Where.Mode == WireModeLimited {
		for _, n := range w.Where.Places {
			nn := explicitPlaceNode(wireNodePlace(n))
			on := false
			for _, g := range r.Groups {
				if g.App.Place.Value != TriLimited {
					continue
				}
				for _, l := range g.App.Place.LimitedTo {
					if placeSameLine(explicitPlaceNode(l), nn) {
						on = true
					}
				}
			}
			if !on {
				addViolation(w, FoldViolationOffLine)
			}
		}
	}
	for _, n := range w.readingExcluded {
		if claimDirectCarryAt(r, wireNodePlace(n)) != directCarryNone {
			addViolation(w, FoldViolationReadingDirect)
		}
	}
	wider := false
	for _, p := range claimCandidateSessions(r, nil) {
		for _, a := range claimCheckActors() {
			for _, f := range claimSessionsFor(p, a, now) {
				got, want := WireMatch(*w, f), MatchClaims(r, f).Shown
				switch {
				case want && !got:
					addViolation(w, FoldViolationNarrower)
				case got && !want:
					wider = true
				}
			}
		}
	}
	if wider && len(w.Inexact) == 0 {
		addInexact(w, FoldInexactWider)
	}
}
