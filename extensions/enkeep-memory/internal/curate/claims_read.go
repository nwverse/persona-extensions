package curate

import (
	"slices"
	"sort"
	"strings"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// claimsMaxAuditGroups is the group-count threshold tracked by exit audits.
const claimsMaxAuditGroups = 16

// ReadStateEntryClaims reads e using persisted per-group claims when trusted
// (or the legacy freeze fallback otherwise), expanding live members up to two
// levels deep for class/abstract entries via settle.BuildContractMembers and
// selecting two-grade corrections from corrLog via SameTextGroupID. Main space
// names come from settle.NormalizeMainSpaceNames so every reader uses the same
// source.
func ReadStateEntryClaims(
	st *store.State,
	e *entry.Entry,
	corrLog []settle.ApplicabilityLogEvent,
	mainSpaceNames []string,
	todoClosed map[string]string,
) (settle.ClaimsReading, []settle.ClaimsCorrection) {
	return readStateEntryClaims(st, e, corrLog, SameTextGroupID, mainSpaceNames, todoClosed)
}

func stateKnownProjects(st *store.State) []string {
	if st == nil || st.Exits == nil {
		return nil
	}
	return settle.KnownProjectsFromKB(st.Exits.Projects)
}

func readStateEntryClaims(
	st *store.State,
	e *entry.Entry,
	corrLog []settle.ApplicabilityLogEvent,
	groupOf func(string) string,
	mainSpaceNames []string,
	todoClosed map[string]string,
) (settle.ClaimsReading, []settle.ClaimsCorrection) {
	if e == nil {
		return settle.ClaimsReading{}, nil
	}
	if groupOf == nil {
		groupOf = SameTextGroupID
	}
	mainNames := settle.NormalizeMainSpaceNames(mainSpaceNames)
	ownCorr, _ := settle.SelectClaimsCorrections(corrLog, e.ID, groupOf)
	ctx := settle.ClaimsContext{
		ID:             e.ID,
		KnownProjects:  stateKnownProjects(st),
		MainSpaceNames: mainNames,
		Seed:           e.Seed,
		TodoClosed:     todoClosed,
		Corrections:    ownCorr,
	}
	if settle.EntryIsMemberContainer(e) && st != nil {
		liveFn := func(id string) *entry.Entry {
			m := st.Entries[strings.TrimSpace(id)]
			if m == nil || !m.Live() {
				return nil
			}
			return m
		}
		corrFn := func(id string) []settle.ClaimsCorrection {
			mc, _ := settle.SelectClaimsCorrections(corrLog, id, groupOf)
			return mc
		}
		// Class/abstract containers read exclusively from their live members
		// (matching exitline and exitaudit even when all members are gone).
		tops := liveMemberEntries(st, e.Members)
		members := settle.BuildContractMembers(tops, liveFn, corrFn, entry.ClaimBirthChannel, true)
		return settle.ReadClaimsMembers(members, ctx), ownCorr
	}
	return settle.ReadEntryClaims(e, e.Claims, entry.ClaimBirthChannel(e), ctx), ownCorr
}

func liveMemberEntries(st *store.State, ids []string) []*entry.Entry {
	if st == nil || len(ids) == 0 {
		return nil
	}
	out := make([]*entry.Entry, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, rawID := range ids {
		id := strings.TrimSpace(rawID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if m := st.Entries[id]; m != nil && m.Live() {
			out = append(out, m)
		}
	}
	return out
}

// ClaimsAuditOptions configures AuditClaimsState. All outputs carry counts and
// entry/event IDs only (never raw entry text or quotes).
type ClaimsAuditOptions struct {
	Now            string
	MainSpaceNames []string
	TodoClosed     map[string]string
	HubReincluded  bool
	HubSystemID    string
	GroupOf        func(string) string
}

// ClaimsAuditSummary summarizes per-group claims health, fold audit counters,
// and legacy-vs-claims shadow differences across a store snapshot.
type ClaimsAuditSummary struct {
	TotalLiveEntries int `json:"total_live_entries"`

	HubSystemMismatch bool `json:"hub_system_mismatch,omitempty"`

	FoldInexactCount          int            `json:"fold_inexact_count"`
	FoldInexactByReason       map[string]int `json:"fold_inexact_by_reason,omitempty"`
	UserExclusionsOver32Count int            `json:"user_exclusions_over_32_count"`
	UserExclusionsOver32IDs   []string       `json:"user_exclusions_over_32_ids,omitempty"`
	NoSendCount               int            `json:"no_send_count"`
	NoSendIDs                 []string       `json:"no_send_ids,omitempty"`

	GroupsOver16Count          int            `json:"groups_over_16_count"`
	GroupsOver16IDs            []string       `json:"groups_over_16_ids,omitempty"`
	VersionOrSeenMismatchCount int            `json:"version_or_seen_mismatch_count"`
	VersionOrSeenMismatchIDs   []string       `json:"version_or_seen_mismatch_ids,omitempty"`
	RejectedClaimsCount        int            `json:"rejected_claims_count"`
	RejectedClaimsIDs          []string       `json:"rejected_claims_ids,omitempty"`
	MalformedGroupsCount       int            `json:"malformed_groups_count"`
	MalformedGroupsIDs         []string       `json:"malformed_groups_ids,omitempty"`
	FallbackByReason           map[string]int `json:"fallback_by_reason,omitempty"`

	MemberExclusionFoldDiffCount        int                 `json:"member_exclusion_fold_diff_count"`
	MemberExclusionFoldDiffIDs          []string            `json:"member_exclusion_fold_diff_ids,omitempty"`
	MemberWidensDropped                 map[string][]string `json:"member_widens_dropped,omitempty"`
	LegacyMainSpaceExclusionMissedCount int                 `json:"legacy_main_space_exclusion_missed_count"`
	LegacyMainSpaceExclusionMissedIDs   []string            `json:"legacy_main_space_exclusion_missed_ids,omitempty"`

	ShownDiffCount int      `json:"shown_diff_count"`
	ShownDiffIDs   []string `json:"shown_diff_ids,omitempty"`
	CiteDiffCount  int      `json:"cite_diff_count"`
	CiteDiffIDs    []string `json:"cite_diff_ids,omitempty"`

	SettleV2VtMismatchCount int      `json:"settle_v2_vt_mismatch_count,omitempty"`
	SettleV2VtMismatchIDs   []string `json:"settle_v2_vt_mismatch_ids,omitempty"`
}

// ClaimsShadowEntryDiff is the single-entry legacy-vs-claims comparison result
// used by shadow comparison hooks alongside DecideApplicabilityMerge.
type ClaimsShadowEntryDiff struct {
	EntryID                        string
	ShownDiff                      bool
	CiteDiff                       bool
	MemberExclusionFoldDiff        bool
	LegacyMainSpaceExclusionMissed bool
	MemberWidensDropped            []string
	Wire                           settle.WireApplicability
}

// CompareEntryClaimsShadow compares legacy entry-level applicability reading
// against per-group claims reading and wire folding for one entry.
func CompareEntryClaimsShadow(
	st *store.State,
	e *entry.Entry,
	corrLog []settle.ApplicabilityLogEvent,
	opts ClaimsAuditOptions,
) ClaimsShadowEntryDiff {
	if e == nil {
		return ClaimsShadowEntryDiff{}
	}
	mainNames := settle.NormalizeMainSpaceNames(opts.MainSpaceNames)
	groupOf := opts.GroupOf
	if groupOf == nil {
		groupOf = SameTextGroupID
	}
	reading, ownCorr := readStateEntryClaims(st, e, corrLog, groupOf, mainNames, opts.TodoClosed)
	return compareEntryClaimsShadowWithReading(st, e, reading, ownCorr, corrLog, groupOf, mainNames, opts)
}

func compareEntryClaimsShadowWithReading(
	st *store.State,
	e *entry.Entry,
	reading settle.ClaimsReading,
	ownCorr []settle.ClaimsCorrection,
	corrLog []settle.ApplicabilityLogEvent,
	groupOf func(string) string,
	mainNames []string,
	opts ClaimsAuditOptions,
) ClaimsShadowEntryDiff {
	diff := ClaimsShadowEntryDiff{EntryID: e.ID}
	if len(reading.MemberWidensDropped) > 0 {
		diff.MemberWidensDropped = slices.Clone(reading.MemberWidensDropped)
	}
	diff.Wire = settle.FoldForWire(reading, ownCorr, opts.Now, opts.HubReincluded)

	legacyCorr, _ := settle.SelectApplicabilityCorrections(corrLog, e.ID, groupOf)
	legacyIn := settle.ApplicabilityFromEntry(e, EntryLegacyDefaultGlobalInState(st, e), legacyCorr, stateKnownProjects(st))
	legacyIn.MainSpaceNames = mainNames
	legacyApp := settle.ComputeApplicability(legacyIn)

	sessions := shadowProbeSessions(st, e, corrLog, groupOf, opts.Now)
	mainSess := settle.SessionFacts{
		Place:            settle.Place{System: settle.SystemPersona},
		MainConversation: true,
		Actor:            settle.ActorMain,
		Now:              opts.Now,
	}
	legacyMain := settle.Match(legacyApp, mainSess)
	claimsMain := settle.MatchClaims(reading, mainSess)
	if legacyMain.Shown && !claimsMain.Shown && legacyExcludesMainSpace(legacyApp.Place, mainNames) {
		diff.LegacyMainSpaceExclusionMissed = true
	}

	hasMemberExcl := entryHasMemberUserExclusions(st, e, corrLog, groupOf)
	for _, f := range sessions {
		leg := settle.Match(legacyApp, f)
		cl := settle.MatchClaims(reading, f)
		if leg.Shown != cl.Shown {
			diff.ShownDiff = true
		} else if leg.Shown && leg.Cite != cl.Cite {
			diff.CiteDiff = true
		}
		if hasMemberExcl {
			wShown := settle.WireMatch(diff.Wire, f)
			if cl.Shown != wShown || (cl.Shown && wShown && cl.Cite != settle.WireCite(diff.Wire, f)) {
				diff.MemberExclusionFoldDiff = true
			}
		}
	}
	return diff
}

// AuditClaimsState runs a deterministic, read-only claims health and
// legacy-vs-claims shadow audit across every live entry in st.
func AuditClaimsState(st *store.State, corrLog []settle.ApplicabilityLogEvent, opts ClaimsAuditOptions) ClaimsAuditSummary {
	sum := ClaimsAuditSummary{
		HubSystemMismatch:   settle.CheckHubSystemMapping(opts.HubSystemID) != nil,
		FoldInexactByReason: map[string]int{},
		FallbackByReason:    map[string]int{},
		MemberWidensDropped: map[string][]string{},
	}
	if st == nil {
		return sum
	}
	groupOf := opts.GroupOf
	if groupOf == nil {
		groupOf = SameTextGroupID
	}
	mainNames := settle.NormalizeMainSpaceNames(opts.MainSpaceNames)
	ids := sortedKeys(st.Entries)
	for _, id := range ids {
		e := st.Entries[id]
		if e == nil || !e.Live() {
			continue
		}
		sum.TotalLiveEntries++

		reading, ownCorr := readStateEntryClaims(st, e, corrLog, groupOf, mainNames, opts.TodoClosed)
		if e.Claims != nil && len(e.Claims.G) > claimsMaxAuditGroups {
			sum.GroupsOver16Count++
			sum.GroupsOver16IDs = append(sum.GroupsOver16IDs, id)
		} else if len(reading.Groups) > claimsMaxAuditGroups {
			sum.GroupsOver16Count++
			sum.GroupsOver16IDs = append(sum.GroupsOver16IDs, id)
		}

		// Record persisted claims readability status directly from e.Claims
		// while counting each fallback entry at most once in FallbackByReason.
		if len(e.Members) == 0 {
			ok, why := e.Claims.ReadableFor(e.Evidence)
			if !ok {
				switch why {
				case entry.ClaimsUnreadableVersion, entry.ClaimsUnreadableSeen:
					sum.VersionOrSeenMismatchCount++
					sum.VersionOrSeenMismatchIDs = append(sum.VersionOrSeenMismatchIDs, id)
				case entry.ClaimsUnreadableRejected:
					sum.RejectedClaimsCount++
					sum.RejectedClaimsIDs = append(sum.RejectedClaimsIDs, id)
				case entry.ClaimsUnreadableGroups:
					sum.MalformedGroupsCount++
					sum.MalformedGroupsIDs = append(sum.MalformedGroupsIDs, id)
				}
			}
			if reading.Fallback != "" {
				sum.FallbackByReason[reading.Fallback]++
			} else if !ok && why != "" {
				sum.FallbackByReason[why]++
			}
		}

		d := compareEntryClaimsShadowWithReading(st, e, reading, ownCorr, corrLog, groupOf, mainNames, opts)
		if len(d.MemberWidensDropped) > 0 {
			sum.MemberWidensDropped[id] = d.MemberWidensDropped
		}
		if d.Wire.NoSend {
			sum.NoSendCount++
			sum.NoSendIDs = append(sum.NoSendIDs, id)
		}
		if d.Wire.NoSendReason == settle.FoldNoSendUserExclusionsOver32 {
			sum.UserExclusionsOver32Count++
			sum.UserExclusionsOver32IDs = append(sum.UserExclusionsOver32IDs, id)
		}
		if len(d.Wire.Inexact) > 0 {
			sum.FoldInexactCount++
			for _, r := range d.Wire.Inexact {
				sum.FoldInexactByReason[r]++
			}
		}
		if d.MemberExclusionFoldDiff {
			sum.MemberExclusionFoldDiffCount++
			sum.MemberExclusionFoldDiffIDs = append(sum.MemberExclusionFoldDiffIDs, id)
		}
		if d.LegacyMainSpaceExclusionMissed {
			sum.LegacyMainSpaceExclusionMissedCount++
			sum.LegacyMainSpaceExclusionMissedIDs = append(sum.LegacyMainSpaceExclusionMissedIDs, id)
		}
		if d.ShownDiff {
			sum.ShownDiffCount++
			sum.ShownDiffIDs = append(sum.ShownDiffIDs, id)
		}
		if d.CiteDiff {
			sum.CiteDiffCount++
			sum.CiteDiffIDs = append(sum.CiteDiffIDs, id)
		}
		if e.Kind != entry.KindRule && e.Kind != entry.KindTrait {
			if res, ok := ResolveEntrySlot(e); ok && (res.Core || e.Kind == entry.KindState || e.Kind == entry.KindEvent || e.Kind == entry.KindPlan) {
				claimsVt, _, _ := settle.ClaimsEffectiveValidTime(reading, ownCorr, opts.Now)
				if !validTimeBoundsEqual(e.Vt, claimsVt) {
					sum.SettleV2VtMismatchCount++
					sum.SettleV2VtMismatchIDs = append(sum.SettleV2VtMismatchIDs, id)
				}
			}
		}
	}
	if len(sum.FoldInexactByReason) == 0 {
		sum.FoldInexactByReason = nil
	}
	if len(sum.FallbackByReason) == 0 {
		sum.FallbackByReason = nil
	}
	if len(sum.MemberWidensDropped) == 0 {
		sum.MemberWidensDropped = nil
	}
	return sum
}

func legacyExcludesMainSpace(pa settle.PlaceApplicability, mainNames []string) bool {
	if len(pa.NotApplicableAt) == 0 {
		return false
	}
	mains := make(map[string]bool, len(mainNames))
	for _, n := range mainNames {
		mains[strings.ToLower(strings.TrimSpace(n))] = true
	}
	for _, x := range pa.NotApplicableAt {
		if strings.ToLower(strings.TrimSpace(x.System)) != settle.SystemPersona {
			continue
		}
		if strings.TrimSpace(x.Project) != "" || strings.TrimSpace(x.Task) != "" {
			continue
		}
		if mains[strings.ToLower(strings.TrimSpace(x.Space))] {
			return true
		}
	}
	return false
}

func entryHasMemberUserExclusions(st *store.State, e *entry.Entry, corrLog []settle.ApplicabilityLogEvent, groupOf func(string) string) bool {
	if st == nil || e == nil || len(e.Members) == 0 || len(corrLog) == 0 {
		return false
	}
	visited := map[string]bool{e.ID: true}
	var walk func(ids []string, depth int) bool
	walk = func(ids []string, depth int) bool {
		if depth > 2 {
			return false
		}
		for _, id := range ids {
			id = strings.TrimSpace(id)
			if id == "" || visited[id] {
				continue
			}
			visited[id] = true
			m := st.Entries[id]
			if m == nil || !m.Live() {
				continue
			}
			mc, _ := settle.SelectClaimsCorrections(corrLog, m.ID, groupOf)
			for _, c := range mc {
				if !c.Reading && c.Event.Type == settle.ApplicabilityNotHere {
					return true
				}
			}
			if len(m.Members) > 0 && walk(m.Members, depth+1) {
				return true
			}
		}
		return false
	}
	return walk(e.Members, 1)
}

func shadowProbeSessions(st *store.State, e *entry.Entry, corrLog []settle.ApplicabilityLogEvent, groupOf func(string) string, now string) []settle.SessionFacts {
	seen := map[string]bool{}
	var places []settle.Place
	addPlace := func(p settle.Place) {
		if strings.TrimSpace(p.System) == "" {
			p.System = settle.SystemPersona
		}
		k := strings.Join([]string{strings.ToLower(p.System), strings.ToLower(p.Space), strings.ToLower(p.Project), strings.ToLower(p.Task)}, "\x1f")
		if !seen[k] {
			seen[k] = true
			places = append(places, p)
		}
	}
	addPlace(settle.Place{System: settle.SystemPersona, Project: "\x00probe-unrelated"})
	for _, ev := range entryEffectiveEvidence(st, e) {
		sys := settle.SystemOfSource(ev.Source, ev.Ref)
		if sys == "" {
			sys = settle.SystemPersona
		}
		if strings.TrimSpace(ev.Workspace) != "" || strings.TrimSpace(ev.Space) != "" {
			addPlace(settle.Place{System: sys, Space: strings.TrimSpace(ev.Space), Project: strings.TrimSpace(ev.Workspace)})
		}
	}
	for _, sc := range e.Scopes {
		if sc.Kind == entry.ScopeProject && strings.TrimSpace(sc.Name) != "" {
			addPlace(settle.Place{System: settle.SystemPersona, Project: strings.TrimSpace(sc.Name)})
		}
	}
	addCorrPlaces := func(id string) {
		cs, _ := settle.SelectClaimsCorrections(corrLog, id, groupOf)
		for _, c := range cs {
			if c.Event.Place != nil {
				addPlace(*c.Event.Place)
			}
		}
	}
	addCorrPlaces(e.ID)
	if st != nil && len(e.Members) > 0 {
		visited := map[string]bool{e.ID: true}
		var walk func(ids []string, depth int)
		walk = func(ids []string, depth int) {
			if depth > 2 {
				return
			}
			for _, mid := range ids {
				mid = strings.TrimSpace(mid)
				if mid == "" || visited[mid] {
					continue
				}
				visited[mid] = true
				m := st.Entries[mid]
				if m == nil || !m.Live() {
					continue
				}
				addCorrPlaces(m.ID)
				if len(m.Members) > 0 {
					walk(m.Members, depth+1)
				}
			}
		}
		walk(e.Members, 1)
	}
	sort.Slice(places, func(i, j int) bool {
		ki := places[i].System + "\x1f" + places[i].Space + "\x1f" + places[i].Project + "\x1f" + places[i].Task
		kj := places[j].System + "\x1f" + places[j].Space + "\x1f" + places[j].Project + "\x1f" + places[j].Task
		return ki < kj
	})
	out := []settle.SessionFacts{
		{Place: settle.Place{System: settle.SystemPersona}, MainConversation: true, Actor: settle.ActorMain, Now: now},
	}
	for _, p := range places {
		out = append(out, settle.SessionFacts{Place: p, Actor: settle.ActorWorker, Now: now})
	}
	return out
}
