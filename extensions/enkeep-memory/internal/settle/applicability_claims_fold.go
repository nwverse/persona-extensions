package settle

import (
	"sort"
	"strconv"
	"strings"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

// precomputedGroup holds normalized place nodes and group metadata derived once
// per ClaimsReading so repeated session evaluations avoid re-normalizing
// coordinates, rebuilding mainRootSystemSet, or cloning citations.
type precomputedGroup struct {
	limitedTo       []placeNode
	notApplicableAt []placeNode
	widenedTo       []placeNode
	usedAt          []placeNode
	mainSpaceNames  map[string]bool
	direct          bool
	lastDay         string
	firstDay        string
	changeDay       string
	lastDirectDay   string
}

// claimsEvalCtx is a per-evaluation precomputed view over a ClaimsReading.
// It is never persisted on exported structs (preserving reflect.DeepEqual and
// JSON output) and eliminates repeated coordinate normalization and O(G^2)
// supersession scans across session loops.
type claimsEvalCtx struct {
	r                      ClaimsReading
	groups                 []precomputedGroup
	supersedeLimitedByCond map[string][]int
}

func newClaimsEvalCtx(r ClaimsReading) *claimsEvalCtx {
	ctx := &claimsEvalCtx{
		r:      r,
		groups: make([]precomputedGroup, len(r.Groups)),
	}
	checkSupersede := r.supersede && len(r.Groups) >= 2
	for i, g := range r.Groups {
		pa := g.App.Place
		pg := &ctx.groups[i]
		if len(pa.LimitedTo) > 0 {
			pg.limitedTo = make([]placeNode, len(pa.LimitedTo))
			for j, l := range pa.LimitedTo {
				pg.limitedTo[j] = explicitPlaceNode(l)
			}
		}
		if len(pa.NotApplicableAt) > 0 {
			pg.notApplicableAt = make([]placeNode, len(pa.NotApplicableAt))
			for j, x := range pa.NotApplicableAt {
				pg.notApplicableAt[j] = explicitPlaceNode(x)
			}
		}
		if len(pa.WidenedTo) > 0 {
			pg.widenedTo = make([]placeNode, len(pa.WidenedTo))
			for j, w := range pa.WidenedTo {
				pg.widenedTo[j] = explicitPlaceNode(w)
			}
		}
		if len(pa.UsedAt) > 0 {
			mainRoots := mainRootSystemSet(pa.MainRootSystems)
			pg.usedAt = make([]placeNode, len(pa.UsedAt))
			for j, u := range pa.UsedAt {
				pg.usedAt[j] = usedPlaceNode(u, mainRoots)
			}
		}
		if len(pa.NotApplicableAt) > 0 {
			mset, ok := g.Input.MainSpaceNameSet.Lookup(g.Input.MainSpaceNames)
			if !ok || len(mset) == 0 {
				mset = mainNameSet(g.Input.MainSpaceNames)
			}
			pg.mainSpaceNames = mset
		}
		pg.direct = claimGroupDirect(g.Group)
		pg.lastDay = g.Group.LastDay()
		pg.firstDay = g.Group.FirstDay()
		pg.changeDay = g.Group.ChangeDay()
		if pg.direct {
			pg.lastDirectDay = pg.lastDay
		}
		if checkSupersede && pa.Value == TriLimited && pg.direct && pg.changeDay != "" {
			if ctx.supersedeLimitedByCond == nil {
				ctx.supersedeLimitedByCond = make(map[string][]int)
			}
			ctx.supersedeLimitedByCond[g.Group.K.C] = append(ctx.supersedeLimitedByCond[g.Group.K.C], i)
		}
	}
	return ctx
}

func claimOnLimitedLineNodes(limitedTo []placeNode, sess placeNode) bool {
	for _, ln := range limitedTo {
		if placeSameLine(ln, sess) || placeIndeterminate(ln, sess) {
			return true
		}
	}
	return false
}

func claimGroupCoversSessionNodes(pg *precomputedGroup, sess placeNode) bool {
	for _, un := range pg.usedAt {
		if placeSameLine(un, sess) {
			return true
		}
	}
	for _, ln := range pg.limitedTo {
		if placeSameLine(ln, sess) {
			return true
		}
	}
	return false
}

func claimPlaceNodeMainDepth(n placeNode, f SessionFacts, sessSys string, mainNames map[string]bool) int {
	c := n.coords
	if c[0] == "" || sessSys == "" || c[0] != sessSys {
		return -1
	}
	switch {
	case c[3] != "":
		return mainNamedDepth(3, c[3], f, mainNames)
	case c[2] != "":
		return -1
	case c[1] != "":
		return mainNamedDepth(1, c[1], f, mainNames)
	}
	return -1
}

func claimMainNamedExcludedNodes(pg *precomputedGroup, f SessionFacts, sessSys string) bool {
	if !f.MainConversation || len(pg.notApplicableAt) == 0 {
		return false
	}
	maxExcl := -1
	for _, xn := range pg.notApplicableAt {
		maxExcl = max(maxExcl, claimPlaceNodeMainDepth(xn, f, sessSys, pg.mainSpaceNames))
	}
	if maxExcl < 0 {
		return false
	}
	maxReinc := -1
	for _, wn := range pg.widenedTo {
		maxReinc = max(maxReinc, claimPlaceNodeMainDepth(wn, f, sessSys, pg.mainSpaceNames))
	}
	return maxExcl >= maxReinc
}

func claimSupersededPrecomputed(ctx *claimsEvalCtx, sess placeNode, now string) []bool {
	if ctx.supersedeLimitedByCond == nil {
		return nil
	}
	var out []bool
	for i, ge := range ctx.r.Groups {
		if ge.App.Place.Value != TriUnlimited {
			continue
		}
		cands := ctx.supersedeLimitedByCond[ge.Group.K.C]
		if len(cands) == 0 {
			continue
		}
		last := ctx.groups[i].lastDirectDay
		for _, j := range cands {
			if i == j {
				continue
			}
			if ctx.groups[j].changeDay <= last {
				continue
			}
			if active, _ := timeDimensionActive(ctx.r.Groups[j].App.Time, now); !active {
				continue
			}
			if !claimOnLimitedLineNodes(ctx.groups[j].limitedTo, sess) {
				if out == nil {
					out = make([]bool, len(ctx.r.Groups))
				}
				out[i] = true
				break
			}
		}
	}
	return out
}

func normalizeSessionActor(raw ActorRole) ActorRole {
	actor := normalizeActorRole(raw)
	if actor != "" && !isKnownActorRole(actor) {
		return ""
	}
	return actor
}

func claimCountingPrecomputed(
	ctx *claimsEvalCtx,
	f SessionFacts,
	sessNode placeNode,
	actor ActorRole,
	evalCite bool,
	needCitations bool,
	counts []bool,
	res []MatchResult,
) ([]bool, []MatchResult) {
	if c := claimCountingCounter.Load(); c != nil {
		c.Add(1)
	}
	n := len(ctx.r.Groups)
	if len(counts) != n {
		counts = make([]bool, n)
	}
	if len(res) != n {
		res = make([]MatchResult, n)
	}
	superseded := claimSupersededPrecomputed(ctx, sessNode, f.Now)
	var sessSys string
	if f.MainConversation {
		sessSys = normCoord(f.Place.System)
	}
	for i, g := range ctx.r.Groups {
		noTime := g.App
		noTime.Time = TimeApplicability{Value: TriUnstated}
		r := matchApplicabilityPrecomputed(noTime, &ctx.groups[i], f, sessNode, actor, evalCite, needCitations, false)
		if r.Shown && f.MainConversation && len(ctx.groups[i].notApplicableAt) > 0 {
			if claimMainNamedExcludedNodes(&ctx.groups[i], f, sessSys) {
				r = hiddenResult(r, HidePlaceCorrected, "corrected as not applicable at the main space")
			}
		}
		res[i] = r
		counts[i] = r.Shown && (superseded == nil || !superseded[i])
	}
	return counts, res
}

func laterPrecomputed(ctx *claimsEvalCtx, a, b int) bool {
	pa, pb := &ctx.groups[a], &ctx.groups[b]
	if pa.lastDay != pb.lastDay {
		return pa.lastDay > pb.lastDay
	}
	if pa.firstDay != pb.firstDay {
		return pa.firstDay > pb.firstDay
	}
	return ctx.r.Groups[a].Group.ID > ctx.r.Groups[b].Group.ID
}

func claimTimeChoosePrecomputed(ctx *claimsEvalCtx, sessNode placeNode, counts []bool, coversBuf []bool) (int, int) {
	n := len(ctx.r.Groups)
	if len(coversBuf) != n {
		coversBuf = make([]bool, n)
	}
	anyCovering := false
	for i := 0; i < n; i++ {
		if !counts[i] {
			coversBuf[i] = false
			continue
		}
		if claimGroupCoversSessionNodes(&ctx.groups[i], sessNode) {
			coversBuf[i] = true
			anyCovering = true
		} else {
			coversBuf[i] = false
		}
	}
	anyDirect := false
	for i := 0; i < n; i++ {
		if !counts[i] || (anyCovering && !coversBuf[i]) {
			continue
		}
		if ctx.groups[i].direct {
			anyDirect = true
			break
		}
	}
	w := -1
	for i := 0; i < n; i++ {
		if !counts[i] || (anyCovering && !coversBuf[i]) || (anyDirect && !ctx.groups[i].direct) {
			continue
		}
		if ctx.r.Groups[i].App.Time.Value == TriUnstated {
			continue
		}
		if w < 0 || laterPrecomputed(ctx, i, w) {
			w = i
		}
	}
	if w < 0 {
		return -1, -1
	}
	wLast := ctx.groups[w].lastDay
	nIdx := -1
	for i := 0; i < n; i++ {
		if !counts[i] || (anyCovering && !coversBuf[i]) || (anyDirect && !ctx.groups[i].direct) {
			continue
		}
		if !ctx.groups[i].direct || ctx.r.Groups[i].App.Time.Value != TriUnstated || ctx.groups[i].lastDay <= wLast {
			continue
		}
		if nIdx < 0 || laterPrecomputed(ctx, i, nIdx) {
			nIdx = i
		}
	}
	return w, nIdx
}

func claimWindowAtPrecomputed(ctx *claimsEvalCtx, f SessionFacts, sessNode placeNode, counts []bool, coversBuf []bool) WireWhen {
	w, n := claimTimeChoosePrecomputed(ctx, sessNode, counts, coversBuf)
	if w < 0 {
		return WireWhen{Mode: WireModeUnstated}
	}
	if n >= 0 && Valid(&entry.ValidTime{F: ctx.groups[n].lastDay}, TimePoint(strings.TrimSpace(f.Now))) {
		return WireWhen{Mode: WireModeUnstated}
	}
	return wireWhenOf(ctx.r.Groups[w].App.Time)
}

func claimEffectiveWindowAtPrecomputed(ctx *claimsEvalCtx, f SessionFacts, sessNode placeNode, counts []bool, coversBuf []bool) WireWhen {
	w, n := claimTimeChoosePrecomputed(ctx, sessNode, counts, coversBuf)
	if w < 0 {
		return WireWhen{Mode: WireModeUnstated}
	}
	now := strings.TrimSpace(f.Now)
	if n >= 0 && (now == "" || Valid(&entry.ValidTime{F: ctx.groups[n].lastDay}, TimePoint(now))) {
		return WireWhen{Mode: WireModeUnstated}
	}
	return wireWhenOf(ctx.r.Groups[w].App.Time)
}

func claimTimeActivePrecomputed(ctx *claimsEvalCtx, sessNode placeNode, now string, counts []bool, coversBuf []bool) (bool, string) {
	w, n := claimTimeChoosePrecomputed(ctx, sessNode, counts, coversBuf)
	if w < 0 {
		return true, ""
	}
	active, why := timeDimensionActive(ctx.r.Groups[w].App.Time, now)
	if active {
		return true, ""
	}
	if n >= 0 && Valid(&entry.ValidTime{F: ctx.groups[n].lastDay}, TimePoint(strings.TrimSpace(now))) {
		return true, ""
	}
	return false, why
}

// matchClaimsPrecomputed evaluates MatchClaims against a precomputed context.
// When evalCite is false, only Shown/Reason/PlaceUnverified/ActorUnverified are
// guaranteed exact (Cite is left false, saving UsedAt citation checks).
func matchClaimsPrecomputed(
	ctx *claimsEvalCtx,
	f SessionFacts,
	sessNode placeNode,
	actor ActorRole,
	evalCite bool,
	countsBuf []bool,
	resBuf []MatchResult,
	coversBuf []bool,
) (MatchResult, []bool, []MatchResult) {
	switch ctx.r.NoGroupReason {
	case NoGroupUserRejected:
		return MatchResult{Shown: false, Reason: HideUserRejected, Detail: "supporting members were marked wrong or deleted by user"}, countsBuf, resBuf
	case NoGroupExpired:
		return MatchResult{Shown: false, Reason: HideExpired, Detail: "supporting members expired"}, countsBuf, resBuf
	}
	if len(ctx.r.Groups) == 0 {
		return MatchResult{Shown: false, Reason: HidePlaceMismatch, Detail: "the entry has no readable group"}, countsBuf, resBuf
	}
	countsBuf, resBuf = claimCountingPrecomputed(ctx, f, sessNode, actor, evalCite, false, countsBuf, resBuf)
	bestIdx := -1
	var best MatchResult
	var firstHidden *MatchResult
	for i := range ctx.r.Groups {
		res := resBuf[i]
		if !res.Shown {
			if firstHidden == nil {
				h := res
				firstHidden = &h
			}
			continue
		}
		if !countsBuf[i] {
			if firstHidden == nil {
				h := hiddenResult(res, HidePlaceMismatch, "superseded by a later direct change limited elsewhere")
				firstHidden = &h
			}
			continue
		}
		if bestIdx < 0 || (evalCite && claimResultBetter(res, best)) {
			bestIdx = i
			best = res
		}
	}
	if bestIdx < 0 {
		return *firstHidden, countsBuf, resBuf
	}
	if active, why := claimTimeActivePrecomputed(ctx, sessNode, f.Now, countsBuf, coversBuf); !active {
		return hiddenResult(best, HideExpired, why), countsBuf, resBuf
	}
	return best, countsBuf, resBuf
}

// CheckFoldNoSend is the O(G) pure predicate that reports whether FoldForWire
// would omit the entry (w.NoSend) and its exact FoldNoSend* / NoGroup* reason,
// without building wire blocks, running foldWhen, or running any session matrix.
//
// Semantic equivalence with FoldForWire(r, corrections, now, hubReincluded):
//   - NoGroupUserRejected / NoGroupExpired / empty groups match foldForWire
//     directly;
//   - all groups excluded everywhere -> FoldNoSendExcludedEverywhere;
//   - >32 user-grade exclusions (via foldExcluded) -> FoldNoSendUserExclusionsOver32;
//   - foldWho, foldWhen, claimsFoldSelfCheck, and the hubReincluded narrowing
//     fallback never flip NoSend (downgrading hubReincluded from true to false
//     can only drop exclusions, never push surviving user exclusions over 32).
func CheckFoldNoSend(r ClaimsReading, corrections []ClaimsCorrection, hubReincluded bool) (noSend bool, reason string) {
	switch r.NoGroupReason {
	case NoGroupUserRejected:
		return true, NoGroupUserRejected
	case NoGroupExpired:
		return true, NoGroupExpired
	case NoGroupUnstated:
		if len(r.Groups) == 0 {
			r.Groups = []ClaimGroupReading{syntheticUnstatedGroup(ClaimsContext{ID: r.ID, Corrections: corrections})}
		}
	}
	if len(r.Groups) == 0 {
		return true, FoldNoSendNoGroups
	}
	anyLive := false
	for _, g := range r.Groups {
		if claimGroupLive(g) {
			anyLive = true
			break
		}
	}
	if !anyLive {
		return true, FoldNoSendExcludedEverywhere
	}
	if len(corrections) == 0 {
		return false, ""
	}
	live := claimLiveGroups(r)
	var w WireApplicability
	foldExcluded(&w, live, corrections, hubReincluded)
	return w.NoSend, w.NoSendReason
}

// ---------------------------------------------------------------------------
// Distinguishing actor and place equivalence-class compression
// ---------------------------------------------------------------------------

// claimsDistinguishingActors returns the minimal set of session actors that
// exercises every distinct actor-matching behavior across r.Groups:
//   - when no group has any actor constraint or exclusion, a single known role
//     suffices (all 5 roles yield identical counting sets);
//   - otherwise, every explicitly referenced known role, plus at most one
//     representative unreferenced known role, plus the unknown empty role "".
func claimsDistinguishingActors(r ClaimsReading) []ActorRole {
	hasConstraint := false
	var explicit [4]bool // main, leader, worker, background
	mark := func(role ActorRole) {
		switch normalizeActorRole(role) {
		case ActorMain:
			explicit[0] = true
		case ActorLeader:
			explicit[1] = true
		case ActorWorker:
			explicit[2] = true
		case ActorBackground:
			explicit[3] = true
		}
	}
	for _, g := range r.Groups {
		aa := g.App.Actor
		if aa.ExcludeAll || len(aa.Excluded) > 0 || (aa.Value == TriLimited && len(aa.LimitedTo) > 0) {
			hasConstraint = true
		}
		for _, x := range aa.LimitedTo {
			mark(x)
		}
		for _, x := range aa.Excluded {
			mark(x)
		}
		for _, x := range aa.WidenedTo {
			mark(x)
		}
	}
	if !hasConstraint {
		return []ActorRole{ActorMain}
	}
	known := [4]ActorRole{ActorMain, ActorLeader, ActorWorker, ActorBackground}
	out := make([]ActorRole, 0, 5)
	addedOther := false
	for i, role := range known {
		if explicit[i] {
			out = append(out, role)
		} else if !addedOther {
			out = append(out, role)
			addedOther = true
		}
	}
	out = append(out, "")
	return out
}

type placeEquivClass struct {
	rep     Place
	members []Place
}

type distinguishingPlacePlan struct {
	anchors []Place
	classes []placeEquivClass
}

func placeCoordMask(c [4]string) byte {
	var m byte
	if c[1] != "" {
		m |= 1
	}
	if c[2] != "" {
		m |= 2
	}
	if c[3] != "" {
		m |= 4
	}
	return m
}

func addCoordSet(m map[string]map[string]bool, sys, val string) {
	if sys == "" || val == "" {
		return
	}
	sub := m[sys]
	if sub == nil {
		sub = make(map[string]bool)
		m[sys] = sub
	}
	sub[val] = true
}

func hasCoordSet(m map[string]map[string]bool, sys, val string) bool {
	if sys == "" || val == "" {
		return false
	}
	return m[sys][val]
}

func markOwnerCoord(m map[string]map[string]int, sys, val string, owner int) {
	if sys == "" || val == "" {
		return
	}
	sub := m[sys]
	if sub == nil {
		sub = make(map[string]int)
		m[sys] = sub
	}
	if cur, ok := sub[val]; !ok {
		sub[val] = owner
	} else if cur != owner {
		sub[val] = -1
	}
}

func ownerOfCoord(m map[string]map[string]int, sys, val string) int {
	if sys == "" || val == "" {
		return 0
	}
	return m[sys][val]
}

func groupPlaceConstraintSig(pa PlaceApplicability) string {
	if pa.Value == TriUnstated && !pa.ExcludeAll && !pa.SystemUnknown &&
		len(pa.LimitedTo) == 0 && len(pa.NotApplicableAt) == 0 && len(pa.WidenedTo) == 0 {
		return "U"
	}
	var b strings.Builder
	b.WriteString(string(pa.Value))
	if pa.ExcludeAll {
		b.WriteString("|EA")
	}
	if pa.SystemUnknown {
		b.WriteString("|SU")
	}
	if len(pa.LimitedTo) > 0 {
		b.WriteString("|L:")
		b.WriteString(placeSetKey(pa.LimitedTo))
	}
	if len(pa.NotApplicableAt) > 0 {
		b.WriteString("|N:")
		b.WriteString(placeSetKey(pa.NotApplicableAt))
	}
	if len(pa.WidenedTo) > 0 {
		b.WriteString("|W:")
		b.WriteString(placeSetKey(pa.WidenedTo))
	}
	return b.String()
}

func groupActorConstraintSig(aa ActorApplicability) string {
	if aa.Value == TriUnstated && !aa.ExcludeAll &&
		len(aa.LimitedTo) == 0 && len(aa.Excluded) == 0 && len(aa.WidenedTo) == 0 {
		return "U"
	}
	var b strings.Builder
	b.WriteString(string(aa.Value))
	if aa.ExcludeAll {
		b.WriteString("|EA")
	}
	if len(aa.LimitedTo) > 0 {
		b.WriteString("|L:")
		b.WriteString(roleSetKey(aa.LimitedTo))
	}
	if len(aa.Excluded) > 0 {
		b.WriteString("|X:")
		b.WriteString(roleSetKey(aa.Excluded))
	}
	if len(aa.WidenedTo) > 0 {
		b.WriteString("|W:")
		b.WriteString(roleSetKey(aa.WidenedTo))
	}
	return b.String()
}

func markCoordSig(m map[string]map[string]string, sys, val, sig string) {
	if sys == "" || val == "" {
		return
	}
	sub := m[sys]
	if sub == nil {
		sub = make(map[string]string)
		m[sys] = sub
	}
	if cur, ok := sub[val]; !ok {
		sub[val] = sig
	} else if cur != sig {
		sub[val] = "\x00mixed"
	}
}

func coordSigOf(m map[string]map[string]string, sys, val string) string {
	if sys == "" || val == "" {
		return ""
	}
	return m[sys][val]
}

// buildDistinguishingPlacePlan partitions claimCandidateSessions(ctx.r, corrections)
// into exact anchor places (always evaluated individually) and equivalence
// classes of non-anchor UsedAt places (where every member of a class is
// mathematically guaranteed to yield the identical counting set and winning
// time window for every actor).
func buildDistinguishingPlacePlan(
	ctx *claimsEvalCtx,
	corrections []ClaimsCorrection,
	now string,
	extraAnchors []Place,
) distinguishingPlacePlan {
	systems := map[string]bool{SystemPersona: true}
	anchorSpaces := map[string]map[string]bool{}
	anchorProjects := map[string]map[string]bool{}
	anchorTasks := map[string]map[string]bool{}

	usedSpaceOwner := map[string]map[string]int{}
	usedProjectOwner := map[string]map[string]int{}
	usedSpaceSig := map[string]map[string]string{}
	usedProjectSig := map[string]map[string]string{}
	usedTaskSig := map[string]map[string]string{}
	usedProjectEmptySpace := map[string]map[string]bool{}
	usedTaskEmptySpace := map[string]map[string]bool{}
	sysHasRootGroup := map[string]bool{}

	markAnchorCoords := func(p Place) {
		c := placeCoords(p)
		if c[0] == "" {
			return
		}
		systems[c[0]] = true
		addCoordSet(anchorSpaces, c[0], c[1])
		addCoordSet(anchorProjects, c[0], c[2])
		addCoordSet(anchorTasks, c[0], c[3])
	}

	tp := TimePoint(strings.TrimSpace(now))
	timeDaySet := map[string]bool{}
	timeDayCounts := map[string]int{}
	anyFutureDirectUnstated := false

	for i, g := range ctx.r.Groups {
		pa := g.App.Place
		pg := &ctx.groups[i]
		for _, set := range [][]Place{pa.LimitedTo, pa.NotApplicableAt, pa.WidenedTo} {
			for _, p := range set {
				markAnchorCoords(p)
			}
		}
		if g.App.Time.Value != TriUnstated {
			timeDaySet[pg.lastDay] = true
			timeDayCounts[pg.lastDay]++
		} else if pg.direct && strings.TrimSpace(now) != "" && !Valid(&entry.ValidTime{F: pg.lastDay}, tp) {
			anyFutureDirectUnstated = true
		}
	}
	for _, c := range corrections {
		if c.Event.Place != nil {
			markAnchorCoords(*c.Event.Place)
		}
	}
	for _, p := range extraAnchors {
		markAnchorCoords(p)
	}

	timeBearingDays := make([]string, 0, len(timeDaySet))
	for d := range timeDaySet {
		timeBearingDays = append(timeBearingDays, d)
	}
	sort.Strings(timeBearingDays)

	// Per-group equivalence signature (without mayCompete day suffix).
	groupBaseSig := make([]string, len(ctx.r.Groups))
	for gi, g := range ctx.r.Groups {
		pg := &ctx.groups[gi]
		var b strings.Builder
		b.WriteString(groupPlaceConstraintSig(g.App.Place))
		b.WriteByte('\x1e')
		b.WriteString(groupActorConstraintSig(g.App.Actor))
		b.WriteByte('\x1e')
		if pg.direct {
			b.WriteByte('1')
		} else {
			b.WriteByte('0')
		}
		b.WriteByte('\x1e')
		b.WriteString(string(g.App.Time.Value))
		b.WriteByte('\x1e')
		b.WriteString(strconv.Itoa(int(claimGroupRestrictionGrade(g.Group, claimDimWhen))))
		b.WriteByte('\x1e')
		if g.App.Time.Value != TriUnstated {
			b.WriteString(wireWhenKey(wireWhenOf(g.App.Time)))
		} else if pg.direct {
			validNow := strings.TrimSpace(now) == "" || Valid(&entry.ValidTime{F: pg.lastDay}, tp)
			if validNow {
				b.WriteByte('V')
			} else {
				b.WriteByte('F')
			}
			beats := sort.SearchStrings(timeBearingDays, pg.lastDay)
			b.WriteString(strconv.Itoa(beats))
			if anyFutureDirectUnstated {
				b.WriteByte(':')
				b.WriteString(pg.lastDay)
			}
		}
		if ctx.supersedeLimitedByCond != nil && g.App.Place.Value == TriUnlimited {
			b.WriteByte('\x1e')
			b.WriteString(g.Group.K.C)
			b.WriteByte(':')
			b.WriteString(pg.lastDirectDay)
		}
		groupBaseSig[gi] = b.String()

		for _, un := range pg.usedAt {
			c := un.coords
			if c[0] == "" {
				continue
			}
			systems[c[0]] = true
			if un.kind == placeKindSystemRoot {
				sysHasRootGroup[c[0]] = true
			}
			markOwnerCoord(usedSpaceOwner, c[0], c[1], gi+1)
			markOwnerCoord(usedProjectOwner, c[0], c[2], gi+1)
			sigForCoord := groupBaseSig[gi]
			if g.App.Time.Value != TriUnstated {
				sigForCoord = sigForCoord + "\x1eD:" + pg.lastDay
			}
			markCoordSig(usedSpaceSig, c[0], c[1], sigForCoord)
			markCoordSig(usedProjectSig, c[0], c[2], sigForCoord)
			markCoordSig(usedTaskSig, c[0], c[3], sigForCoord)
			if c[1] == "" {
				addCoordSet(usedProjectEmptySpace, c[0], c[2])
				addCoordSet(usedTaskEmptySpace, c[0], c[3])
			}
		}
	}

	anchorSeen := map[string]bool{}
	var anchors []Place
	addAnchor := func(p Place) {
		p = cleanPlace(p)
		if normCoord(p.System) == "" {
			return
		}
		k := placeKey(p)
		if !anchorSeen[k] {
			anchorSeen[k] = true
			anchors = append(anchors, p)
		}
	}
	addWithAncestors := func(p Place, sink func(Place)) {
		sink(Place{System: p.System})
		if strings.TrimSpace(p.Space) != "" {
			sink(Place{System: p.System, Space: p.Space})
		}
		if strings.TrimSpace(p.Project) != "" {
			sink(Place{System: p.System, Project: p.Project})
			sink(Place{System: p.System, Space: p.Space, Project: p.Project})
			sink(Place{System: p.System, Space: claimsOtherSpace, Project: p.Project})
		}
		if strings.TrimSpace(p.Task) != "" {
			sink(p)
			if strings.TrimSpace(p.Space) != "" {
				o := p
				o.Space = claimsOtherSpace
				sink(o)
			}
		}
	}

	// 1. Add all explicit anchors (LimitedTo, NotApplicableAt, WidenedTo,
	// corrections, extraAnchors) and system roots + unrelated places.
	for _, g := range ctx.r.Groups {
		pa := g.App.Place
		for _, set := range [][]Place{pa.LimitedTo, pa.NotApplicableAt, pa.WidenedTo} {
			for _, p := range set {
				addWithAncestors(p, addAnchor)
			}
		}
	}
	for _, c := range corrections {
		if c.Event.Place != nil {
			addWithAncestors(*c.Event.Place, addAnchor)
		}
	}
	for _, p := range extraAnchors {
		addAnchor(p)
	}
	for s := range systems {
		addAnchor(Place{System: s})
		addAnchor(Place{System: s, Project: claimsUnrelatedPlace})
	}

	classSeen := map[string]bool{}
	classIdxByKey := map[string]int{}
	var classes []placeEquivClass

	addToClass := func(ck string, p Place) {
		idx, ok := classIdxByKey[ck]
		if !ok {
			idx = len(classes)
			classIdxByKey[ck] = idx
			classes = append(classes, placeEquivClass{})
		}
		classes[idx].members = append(classes[idx].members, p)
	}

	// 2. Classify every UsedAt place (with its ancestors) into either an exact
	// anchor (when interacting with anchors or shared by groups with differing
	// signatures) or a compressed equivalence class.
	for gi, g := range ctx.r.Groups {
		owner := gi + 1
		pg := &ctx.groups[gi]
		for _, u := range g.App.Place.UsedAt {
			addWithAncestors(u, func(q Place) {
				q = cleanPlace(q)
				if normCoord(q.System) == "" {
					return
				}
				qk := placeKey(q)
				if anchorSeen[qk] || classSeen[qk] {
					return
				}
				if wirePlaceEmptyBelowSystem(q) {
					addAnchor(q)
					return
				}
				qc := placeCoords(q)
				sys := qc[0]
				if qc[1] == claimsOtherSpace {
					if (qc[2] != "" && (hasCoordSet(anchorProjects, sys, qc[2]) ||
						hasCoordSet(usedProjectEmptySpace, sys, qc[2]))) ||
						(qc[3] != "" && (hasCoordSet(anchorTasks, sys, qc[3]) ||
							hasCoordSet(usedTaskEmptySpace, sys, qc[3]))) {
						addAnchor(q)
						return
					}
					classSeen[qk] = true
					ck := "other\x1f" + sys + "\x1f" + strconv.Itoa(int(placeCoordMask(qc)))
					addToClass(ck, q)
					return
				}

				finest := finestLevel(qc)
				var finestAnchor bool
				var finestSig string
				switch finest {
				case 1:
					finestAnchor = hasCoordSet(anchorSpaces, sys, qc[1])
					finestSig = coordSigOf(usedSpaceSig, sys, qc[1])
				case 2:
					finestAnchor = hasCoordSet(anchorProjects, sys, qc[2])
					finestSig = coordSigOf(usedProjectSig, sys, qc[2])
				case 3:
					finestAnchor = hasCoordSet(anchorTasks, sys, qc[3])
					finestSig = coordSigOf(usedTaskSig, sys, qc[3])
				default:
					addAnchor(q)
					return
				}
				if finestAnchor || finestSig == "" || finestSig == "\x00mixed" {
					addAnchor(q)
					return
				}

				sharedSp := ""
				if qc[1] != "" && (hasCoordSet(anchorSpaces, sys, qc[1]) || ownerOfCoord(usedSpaceOwner, sys, qc[1]) != owner) {
					sharedSp = qc[1]
				}
				sharedPr := ""
				if qc[2] != "" && (hasCoordSet(anchorProjects, sys, qc[2]) || ownerOfCoord(usedProjectOwner, sys, qc[2]) != owner) {
					sharedPr = qc[2]
				}
				mayCompete := sysHasRootGroup[sys] || sharedSp != "" || sharedPr != ""
				if mayCompete && g.App.Time.Value != TriUnstated && timeDayCounts[pg.lastDay] > 1 {
					// Tie-breaking between equal LastDays depends on (FirstDay, ID).
					addAnchor(q)
					return
				}
				sig := groupBaseSig[gi]
				if mayCompete && g.App.Time.Value != TriUnstated {
					sig = sig + "\x1eD:" + pg.lastDay
				}
				classSeen[qk] = true
				ck := "used\x1f" + sys + "\x1f" + sharedSp + "\x1f" + sharedPr + "\x1f" +
					strconv.Itoa(int(placeCoordMask(qc))) + "\x1f" + sig
				addToClass(ck, q)
			})
		}
	}

	sort.SliceStable(anchors, func(i, j int) bool { return placeKey(anchors[i]) < placeKey(anchors[j]) })
	for i := range classes {
		sort.SliceStable(classes[i].members, func(a, b int) bool {
			return placeKey(classes[i].members[a]) < placeKey(classes[i].members[b])
		})
		classes[i].rep = classes[i].members[0]
	}
	return distinguishingPlacePlan{
		anchors: anchors,
		classes: classes,
	}
}

// ---------------------------------------------------------------------------
// Precomputed Hub wire matcher for narrowing & full self-checks
// ---------------------------------------------------------------------------

type precomputedWire struct {
	w          WireApplicability
	excluded   []hubNode
	reincluded []hubNode
	places     []hubNode
	exclIDs    []string
	reincIDs   []string
}

func newPrecomputedWire(w WireApplicability) precomputedWire {
	pw := precomputedWire{w: w}
	if len(w.Where.Excluded) > 0 {
		pw.excluded = make([]hubNode, len(w.Where.Excluded))
		pw.exclIDs = make([]string, len(w.Where.Excluded))
		for i, x := range w.Where.Excluded {
			pw.excluded[i] = hubReferenceNode(x, HubSystemPersona)
			pw.exclIDs[i] = hubCoord(x.ID)
		}
	}
	if len(w.Where.Reincluded) > 0 {
		pw.reincluded = make([]hubNode, len(w.Where.Reincluded))
		pw.reincIDs = make([]string, len(w.Where.Reincluded))
		for i, n := range w.Where.Reincluded {
			pw.reincluded[i] = hubReferenceNode(n, HubSystemPersona)
			pw.reincIDs[i] = hubCoord(n.ID)
		}
	}
	if len(w.Where.Places) > 0 {
		pw.places = make([]hubNode, len(w.Where.Places))
		for i, p := range w.Where.Places {
			pw.places[i] = hubReferenceNode(p, HubSystemPersona)
		}
	}
	return pw
}

func hubCoverDepthPrecomputed(n WirePlace, rn hubNode, id string, f SessionFacts, sess hubNode, mainNames map[string]bool) int {
	if f.MainConversation {
		if n.Kind == WirePlaceSystem {
			if sys := sess.coords[0]; sys != "" && id == sys {
				return 0
			}
			return -1
		}
		if sess.coords[0] != HubSystemPersona {
			return -1
		}
		switch n.Kind {
		case WirePlaceSpace:
			return mainNamedDepth(1, id, f, mainNames)
		case WirePlaceTask:
			return mainNamedDepth(3, id, f, mainNames)
		}
		return -1
	}
	switch hubCompare(rn, sess) {
	case hubPlaceEqual, hubPlaceAncestor:
		return hubFinest(rn.coords)
	}
	return -1
}

func wireMatchPrecomputed(pw *precomputedWire, f SessionFacts, sess hubNode, mainNames map[string]bool, ignoreExcl bool) bool {
	w := &pw.w
	if w.NoSend {
		return false
	}
	if !ignoreExcl {
		maxExcl, maxReinc := -1, -1
		for i, x := range w.Where.Excluded {
			maxExcl = max(maxExcl, hubCoverDepthPrecomputed(x, pw.excluded[i], pw.exclIDs[i], f, sess, mainNames))
		}
		for i, n := range w.Where.Reincluded {
			maxReinc = max(maxReinc, hubCoverDepthPrecomputed(n, pw.reincluded[i], pw.reincIDs[i], f, sess, mainNames))
		}
		if maxExcl >= 0 && maxExcl >= maxReinc {
			return false
		}
	}
	if w.Where.Mode == WireModeLimited && len(pw.places) > 0 {
		ok := false
		for _, rn := range pw.places {
			switch hubCompare(rn, sess) {
			case hubPlaceEqual, hubPlaceAncestor, hubPlaceDescendant, hubPlaceUnknown:
				ok = true
			}
			if ok {
				break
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
					break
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

func wireWhereCitePrecomputed(pw *precomputedWire, sess hubNode) bool {
	if pw.w.Where.Mode != WireModeUnstated || len(pw.places) == 0 {
		return false
	}
	for _, rn := range pw.places {
		switch hubCompare(rn, sess) {
		case hubPlaceEqual, hubPlaceAncestor:
			return false
		}
	}
	return true
}

// ---------------------------------------------------------------------------
// Online minimal narrowing check and analytical O(G) Inexact derivation
// ---------------------------------------------------------------------------

// claimsFoldNarrowCheck verifies only the narrowing invariant (and the
// same-name-project other-space exception) over the compressed distinguishing
// place set and explicit actor set. Called online only when hubReincluded is
// true and w.Where.Reincluded is non-empty, deciding whether FoldForWire must
// downgrade to hubReincluded=false.
func claimsFoldNarrowCheck(w *WireApplicability, ctx *claimsEvalCtx, corrections []ClaimsCorrection, now string) {
	mainNames := claimReadingMainNames(ctx.r)
	pw := newPrecomputedWire(*w)
	var extra []Place
	for _, n := range w.Where.Places {
		extra = append(extra, wireNodePlace(n))
	}
	for _, n := range w.Where.Excluded {
		extra = append(extra, wireNodePlace(n))
	}
	for _, n := range w.Where.Reincluded {
		extra = append(extra, wireNodePlace(n))
	}
	plan := buildDistinguishingPlacePlan(ctx, corrections, now, extra)
	actors := claimsDistinguishingActors(ctx.r)
	var countsBuf []bool
	var resBuf []MatchResult
	coversBuf := make([]bool, len(ctx.r.Groups))

	checkPlace := func(p Place) bool {
		otherSpace := normCoord(p.Space) == claimsOtherSpace
		for _, a := range actors {
			normActor := normalizeSessionActor(a)
			sbuf, sn := claimSessionsForBuf(p, a, now)
			for si := 0; si < sn; si++ {
				f := sbuf[si]
				hubSess := hubSessionNode(f)
				got := wireMatchPrecomputed(&pw, f, hubSess, mainNames, false)
				if got {
					continue
				}
				sessNode := sessionPlaceNode(f)
				var wantRes MatchResult
				wantRes, countsBuf, resBuf = matchClaimsPrecomputed(ctx, f, sessNode, normActor, false, countsBuf, resBuf, coversBuf)
				if !wantRes.Shown {
					continue
				}
				if otherSpace && wireMatchPrecomputed(&pw, f, hubSess, mainNames, true) {
					addInexact(w, FoldInexactSameNameProject)
					continue
				}
				addViolation(w, FoldViolationNarrower)
				return true
			}
		}
		return false
	}

	for _, p := range plan.anchors {
		if checkPlace(p) {
			return
		}
	}
	for i := range plan.classes {
		if checkPlace(plan.classes[i].rep) {
			return
		}
	}
}

func hasInexactReason(w *WireApplicability, reason string) bool {
	for _, r := range w.Inexact {
		if r == reason {
			return true
		}
	}
	return false
}

// claimsFoldAnalyticalInexact derives, in O(G) without a session matrix, the
// structural Inexact labels that claimsFoldSelfCheck would otherwise detect
// (preserving downstream audit/contract parity on the online FoldForWire path).
func claimsFoldAnalyticalInexact(w *WireApplicability, r, live ClaimsReading, corrections []ClaimsCorrection, now string) {
	// 1. Single-space limited or excluded project/task in SystemPersona drops
	// its space coordinate on the wire -> FoldInexactSameNameProject.
	if !hasInexactReason(w, FoldInexactSameNameProject) {
		if w.Where.Mode == WireModeLimited {
			hasRootLimit := false
			unspacedProj := map[string]bool{}
			unspacedTask := map[string]bool{}
			for _, g := range live.Groups {
				if g.App.Place.Value != TriLimited {
					continue
				}
				for _, l := range g.App.Place.LimitedTo {
					c := placeCoords(l)
					if c[0] != SystemPersona {
						continue
					}
					if c[1] == "" && c[2] == "" && c[3] == "" {
						hasRootLimit = true
					} else if c[1] == "" {
						if c[3] != "" {
							unspacedTask[c[3]] = true
						} else if c[2] != "" {
							unspacedProj[c[2]] = true
						}
					}
				}
			}
			if !hasRootLimit {
				for _, g := range live.Groups {
					if g.App.Place.Value != TriLimited {
						continue
					}
					for _, l := range g.App.Place.LimitedTo {
						c := placeCoords(l)
						if c[0] != SystemPersona || c[1] == "" {
							continue
						}
						if c[3] != "" && !unspacedTask[c[3]] && !unspacedProj[c[2]] {
							addInexact(w, FoldInexactSameNameProject)
							break
						}
						if c[3] == "" && c[2] != "" && !unspacedProj[c[2]] {
							addInexact(w, FoldInexactSameNameProject)
							break
						}
					}
					if hasInexactReason(w, FoldInexactSameNameProject) {
						break
					}
				}
			}
		}
		if !hasInexactReason(w, FoldInexactSameNameProject) && len(w.Where.Excluded) > 0 && len(corrections) > 0 {
			exclKeys := make(map[string]bool, len(w.Where.Excluded))
			for _, x := range w.Where.Excluded {
				exclKeys[wirePlaceKey(x)] = true
			}
			all := replayApplicabilityCorrections(allEvents(corrections))
			hasRootExcl := exclKeys[wirePlaceKey(WirePlace{Kind: WirePlaceSystem, ID: HubSystemPersona})]
			if !hasRootExcl {
				unspacedExcl := map[string]bool{}
				for _, p := range all.placeExcluded {
					c := placeCoords(p)
					if c[0] == SystemPersona && c[1] == "" && (c[2] != "" || c[3] != "") {
						if n, ok := wireFinest(p); ok {
							unspacedExcl[wirePlaceKey(n)] = true
						}
					}
				}
				for _, p := range all.placeExcluded {
					c := placeCoords(p)
					if c[0] != SystemPersona || c[1] == "" || (c[2] == "" && c[3] == "") {
						continue
					}
					if n, ok := wireFinest(p); ok && exclKeys[wirePlaceKey(n)] && !unspacedExcl[wirePlaceKey(n)] {
						addInexact(w, FoldInexactSameNameProject)
						break
					}
				}
			}
		}
	}

	// 2. Unstated provenance node for a space-qualified project/task omits its
	// space coordinate -> FoldInexactCiteNodeWithoutSpace.
	if !hasInexactReason(w, FoldInexactCiteNodeWithoutSpace) && w.Where.Mode == WireModeUnstated && len(w.Where.Places) > 0 {
		wireKeys := make(map[string]bool, len(w.Where.Places))
		for _, n := range w.Where.Places {
			if n.Kind == WirePlaceProject || n.Kind == WirePlaceTask {
				wireKeys[wirePlaceKey(n)] = true
			}
		}
		if len(wireKeys) > 0 {
			var candidates []Place
			seenCand := map[string]bool{}
			addCand := func(p Place) {
				c := placeCoords(p)
				if c[0] != SystemPersona || c[1] == "" || (c[2] == "" && c[3] == "") {
					return
				}
				n, ok := wireFinest(p)
				if !ok || !wireKeys[wirePlaceKey(n)] {
					return
				}
				o := Place{System: SystemPersona, Space: claimsOtherSpace, Project: p.Project, Task: p.Task}
				okKey := placeKey(o)
				if !seenCand[okKey] {
					seenCand[okKey] = true
					candidates = append(candidates, o)
				}
			}
			for _, g := range live.Groups {
				a := g.App
				if a.Place.Value == TriLimited && !claimGroupSystemUnknown(a) {
					for _, l := range a.Place.LimitedTo {
						addCand(l)
					}
				} else if a.Place.Value == TriUnstated || (a.Place.Value == TriLimited && claimGroupSystemUnknown(a)) {
					for _, u := range a.Place.UsedAt {
						addCand(u)
					}
				}
			}
			if len(candidates) > 0 {
				ctx := newClaimsEvalCtx(r)
				pw := newPrecomputedWire(*w)
				mainNames := claimReadingMainNames(r)
				actors := claimsDistinguishingActors(r)
				var countsBuf []bool
				var resBuf []MatchResult
				coversBuf := make([]bool, len(r.Groups))
			candLoop:
				for _, o := range candidates {
					for _, a := range actors {
						normActor := normalizeSessionActor(a)
						f := SessionFacts{Place: o, Actor: a, Now: now}
						hubSess := hubSessionNode(f)
						if !wireMatchPrecomputed(&pw, f, hubSess, mainNames, false) || wireWhereCitePrecomputed(&pw, hubSess) {
							continue
						}
						var res MatchResult
						res, countsBuf, resBuf = matchClaimsPrecomputed(ctx, f, sessionPlaceNode(f), normActor, true, countsBuf, resBuf, coversBuf)
						if !res.Shown || !res.Cite {
							continue
						}
						fNoSpace := f
						fNoSpace.Place.Space = ""
						var resNoSpace MatchResult
						resNoSpace, countsBuf, resBuf = matchClaimsPrecomputed(ctx, fNoSpace, sessionPlaceNode(fNoSpace), normActor, true, countsBuf, resBuf, coversBuf)
						if resNoSpace.Shown && !resNoSpace.Cite {
							addInexact(w, FoldInexactCiteNodeWithoutSpace)
							break candLoop
						}
					}
				}
			}
		}
	}

	// 3. Actor-coupled unstated provenance: multiple actor keys across live
	// groups where an actor-restricted group contributes a wire provenance node
	// not covered by an actor-unrestricted group -> FoldInexactActorPlace.
	if !hasInexactReason(w, FoldInexactActorPlace) && len(live.Groups) > 1 && w.Where.Mode == WireModeUnstated && len(w.Where.Places) > 0 {
		actorKeys := map[string]bool{}
		for _, g := range live.Groups {
			actorKeys[claimActorKey(g.App)] = true
		}
		if len(actorKeys) > 1 {
			unrestrictedPlaces := map[string]bool{}
			unrestrictedRoot := map[string]bool{}
			for _, g := range live.Groups {
				aa := g.App.Actor
				if aa.Value == TriLimited || aa.ExcludeAll || len(aa.Excluded) > 0 {
					continue
				}
				pa := g.App.Place
				mainRoots := mainRootSystemSet(pa.MainRootSystems)
				for _, u := range pa.UsedAt {
					if n, ok := wireUsedNodeFn(u, mainRoots); ok {
						unrestrictedPlaces[wirePlaceKey(n)] = true
						if n.Kind == WirePlaceSystem {
							unrestrictedRoot[n.ID] = true
						}
					}
				}
			}
			wireKeys := make(map[string]bool, len(w.Where.Places))
			for _, n := range w.Where.Places {
				wireKeys[wirePlaceKey(n)] = true
			}
		actorPlaceLoop:
			for _, g := range live.Groups {
				aa := g.App.Actor
				if aa.Value != TriLimited && !aa.ExcludeAll && len(aa.Excluded) == 0 {
					continue
				}
				pa := g.App.Place
				mainRoots := mainRootSystemSet(pa.MainRootSystems)
				for _, u := range pa.UsedAt {
					n, ok := wireUsedNodeFn(u, mainRoots)
					if !ok || !wireKeys[wirePlaceKey(n)] {
						continue
					}
					if unrestrictedPlaces[wirePlaceKey(n)] {
						continue
					}
					if n.Kind != WirePlaceSystem && unrestrictedRoot[HubSystemPersona] {
						continue
					}
					addInexact(w, FoldInexactActorPlace)
					break actorPlaceLoop
				}
			}
		}
	}

	// 4. Fallback inexact reasons (recorded only when no more specific reason
	// was already added, matching claimsFoldSelfCheck lines 3627-3632).
	if len(w.Inexact) == 0 {
		// 4a. Supersession widens the everywhere group on the wire.
		if r.supersede && len(r.Groups) >= 2 {
			ctx := newClaimsEvalCtx(r)
			if ctx.supersedeLimitedByCond != nil {
				unrelated := explicitPlaceNode(Place{System: SystemPersona, Project: claimsUnrelatedPlace})
				if sup := claimSupersededPrecomputed(ctx, unrelated, now); sup != nil {
					addInexact(w, FoldInexactWider)
				}
			}
		}
	}
	if len(w.Inexact) == 0 && w.Where.Mode == WireModeUnstated {
		// 4b. Bare seed / all unrepresentable origins: wire omits places so it
		// emits no tail while the per-group reading wants a citation tail.
		if len(w.Where.Places) == 0 && claimLiveOriginsAllUnrepresentable(live) {
			for _, g := range live.Groups {
				if g.App.Place.Value == TriUnstated && (len(g.App.Citations) > 0 || len(g.App.Place.UsedAt) > 0) {
					addInexact(w, FoldInexactCiteDiffers)
					break
				}
			}
		}
		// 4c. Mixed TriLimited + TriUnstated folded as unstated: at the system
		// root (main conversation), the limited group carries without a tail
		// while the wire adds a conservative tail.
		if len(w.Inexact) == 0 {
			for _, g := range live.Groups {
				if g.App.Place.Value != TriLimited || claimGroupSystemUnknown(g.App) {
					continue
				}
				for _, l := range g.App.Place.LimitedTo {
					sys := normCoord(l.System)
					if sys != "" && !wirePlaceEmptyBelowSystem(l) && !wirePlacesHasSystem(w.Where.Places, wireSystemID(sys)) {
						addInexact(w, FoldInexactCiteDiffers)
						break
					}
				}
				if len(w.Inexact) > 0 {
					break
				}
			}
		}
	}
}
