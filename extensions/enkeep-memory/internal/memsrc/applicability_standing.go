package memsrc

import (
	"sort"
	"strings"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// Evidence-based budget-yield tiers for StandingProfileApplicability:
//   - YieldTierPrimarilyElsewhere (evicted first): entries whose reading is
//     positively limited to subordinate places (projects, non-main spaces, or
//     tasks) or another system; those places' own sessions carry them every turn,
//     and yielding from the main standing list keeps them in entity recall.
//   - YieldTierNoEvidenceHere (evicted second): entries with unstated place
//     reach and no provenance at the current system root (within this tier,
//     external-system origins yield before same-system / unlocated origins).
//   - YieldTierEvidenceHere (evicted last): entries with evidence that they hold
//     here (unlimited reach, limited reach covering the current system root, or
//     unstated reach with main-conversation provenance), plus basic identity and
//     user-pinned guardrails without subordinate place confinement.
const (
	YieldTierPrimarilyElsewhere = "primarily_elsewhere"
	YieldTierNoEvidenceHere     = "no_evidence_here"
	YieldTierEvidenceHere       = "evidence_here"
)

// StandingYieldStats counts how many eligible candidates were yielded from the
// per-turn standing list to stay within the byte ceiling, broken down by
// evidence tier. Yielded entries remain in non-standing recall with their
// subjects intact.
type StandingYieldStats struct {
	PrimarilyElsewhere int `json:"primarily_elsewhere"`
	NoEvidenceHere     int `json:"no_evidence_here"`
	EvidenceHere       int `json:"evidence_here"`
}

// Total returns the total number of candidates yielded due to the byte budget.
func (s StandingYieldStats) Total() int {
	return s.PrimarilyElsewhere + s.NoEvidenceHere + s.EvidenceHere
}

// Clone returns a copy of s (nil when s is nil).
func (s *StandingYieldStats) Clone() *StandingYieldStats {
	if s == nil {
		return nil
	}
	cp := *s
	return &cp
}

func (s *StandingYieldStats) record(tierKey string) {
	if s == nil {
		return
	}
	switch tierKey {
	case YieldTierPrimarilyElsewhere:
		s.PrimarilyElsewhere++
	case YieldTierNoEvidenceHere:
		s.NoEvidenceHere++
	case YieldTierEvidenceHere:
		s.EvidenceHere++
	}
}

// StandingWireBytes measures the exact byte budget consumed by cands when the
// hub renders each standing line with its bullet prefix and newline overhead.
func StandingWireBytes(cands []Candidate) int {
	total := 0
	for _, c := range cands {
		total += len(c.Text) + residentOverhead
	}
	return total
}

// effectiveStandingProfile extracts the canonical standing profile requested by
// opts, accepting either StandingProfile or the legacy AllocMode carrier field.
func effectiveStandingProfile(opts ResidentOptions) string {
	if p := NormalizeStandingProfile(opts.StandingProfile); p != StandingProfileLegacy {
		return p
	}
	return NormalizeStandingProfile(opts.AllocMode)
}

type applicabilityRanked struct {
	cand    Candidate
	tier    int    // 3=evidence_here (keep longest), 2=no_evidence_here, 1=primarily_elsewhere (evict first)
	subtier int    // within tier 2: 1=same-system/unlocated (keep longer), 0=other-system (evict earlier)
	tierKey string // YieldTier*
	size    int
}

func applicabilityBucketRank(c Candidate) int {
	if c.Pinned {
		return 6
	}
	switch c.Bucket {
	case BucketHot:
		return 5
	case BucketGuardrail:
		return 4
	case BucketContract:
		if c.Hard {
			return 4
		}
		return 3
	case BucketProfile:
		if c.BasicIdentity {
			return 3
		}
		return 2
	case BucketPrinciple:
		return 2
	default:
		return 1
	}
}

func applicabilityRetentionLess(a, b applicabilityRanked) bool {
	if a.tier != b.tier {
		return a.tier > b.tier
	}
	if a.subtier != b.subtier {
		return a.subtier > b.subtier
	}
	ba, bb := applicabilityBucketRank(a.cand), applicabilityBucketRank(b.cand)
	if ba != bb {
		return ba > bb
	}
	if a.cand.Hard != b.cand.Hard {
		return a.cand.Hard
	}
	if a.cand.GuardrailExempt != b.cand.GuardrailExempt {
		return a.cand.GuardrailExempt
	}
	if a.cand.UserOwned != b.cand.UserOwned {
		return a.cand.UserOwned
	}
	if a.cand.SeedConfirmed != b.cand.SeedConfirmed {
		return a.cand.SeedConfirmed
	}
	if a.cand.Score != b.cand.Score {
		return a.cand.Score > b.cand.Score
	}
	if a.cand.Days != b.cand.Days {
		return a.cand.Days > b.cand.Days
	}
	if a.cand.Last != b.cand.Last {
		return a.cand.Last > b.cand.Last
	}
	return a.cand.ID < b.cand.ID
}

func isMainRootSpace(space string, mainNames []string) bool {
	sp := strings.ToLower(strings.TrimSpace(space))
	if sp == "" || sp == "main" {
		return true
	}
	for _, m := range mainNames {
		if strings.EqualFold(strings.TrimSpace(m), sp) {
			return true
		}
	}
	return false
}

func placeCoversCurrentRoot(p settle.Place, mainNames []string) bool {
	sys := strings.ToLower(strings.TrimSpace(p.System))
	if sys != "" && sys != settle.SystemPersona {
		return false
	}
	if strings.TrimSpace(p.Project) != "" || strings.TrimSpace(p.Task) != "" {
		return false
	}
	return isMainRootSpace(p.Space, mainNames)
}

func wirePlaceCoversCurrentRoot(p settle.WirePlace, mainNames []string) bool {
	switch strings.ToLower(strings.TrimSpace(p.Kind)) {
	case settle.WirePlaceSystem:
		return strings.EqualFold(strings.TrimSpace(p.ID), settle.HubSystemPersona)
	case settle.WirePlaceSpace:
		return isMainRootSpace(p.ID, mainNames)
	default:
		return false
	}
}

// applicabilityEvictionTier classifies c into the three-tier evidence eviction
// hierarchy (higher tier/subtier is retained longer; lower is yielded first):
//   - tier 3 (evidence_here): unlimited place reach, limited reach covering the
//     current system root, unstated reach with current-system root provenance,
//     or basic identity, pinned entries, or confirmed/exempt guardrails without
//     subordinate place confinement.
//   - tier 2 (no_evidence_here): unstated place reach with no root provenance
//     here (subtier 0 = external-system origin yields before subtier 1 =
//     same-system subordinate/unlocated origin).
//   - tier 1 (primarily_elsewhere): positively limited solely to subordinate
//     projects, non-main spaces, tasks, or another system.
func applicabilityEvictionTier(c Candidate, asOfDay string, mainNames []string) (tier int, subtier int, tierKey string) {
	if c.ApplicabilityReading == nil || len(c.ApplicabilityReading.Groups) == 0 {
		if sc := strings.TrimSpace(c.Scope); sc != "" && !strings.EqualFold(sc, "global") {
			return 1, 0, YieldTierPrimarilyElsewhere
		}
		return 3, 1, YieldTierEvidenceHere
	}
	r := *c.ApplicabilityReading
	w := settle.FoldForWire(r, c.ApplicabilityCorrections, asOfDay, false)

	switch w.Where.Mode {
	case settle.WireModeAny:
		return 3, 1, YieldTierEvidenceHere

	case settle.WireModeLimited:
		for _, wp := range w.Where.Places {
			if wirePlaceCoversCurrentRoot(wp, mainNames) {
				return 3, 1, YieldTierEvidenceHere
			}
		}
		for _, gr := range r.Groups {
			if gr.App.Place.Value == settle.TriUnlimited {
				return 3, 1, YieldTierEvidenceHere
			}
			for _, lp := range gr.App.Place.LimitedTo {
				if placeCoversCurrentRoot(lp, mainNames) {
					return 3, 1, YieldTierEvidenceHere
				}
			}
		}
		return 1, 0, YieldTierPrimarilyElsewhere

	default: // WireModeUnstated
		sawRootHere := false
		sawPersonaNonRoot := false
		sawOtherSystem := false
		for _, gr := range r.Groups {
			if gr.App.Place.Value == settle.TriUnlimited {
				return 3, 1, YieldTierEvidenceHere
			}
			for _, ms := range gr.App.Place.MainRootSystems {
				if strings.EqualFold(strings.TrimSpace(ms), settle.SystemPersona) {
					sawRootHere = true
				}
			}
			for _, up := range gr.App.Place.UsedAt {
				sys := strings.ToLower(strings.TrimSpace(up.System))
				if sys == "" {
					continue
				}
				if sys != settle.SystemPersona {
					sawOtherSystem = true
					continue
				}
				if strings.TrimSpace(up.Project) != "" || strings.TrimSpace(up.Task) != "" || !isMainRootSpace(up.Space, mainNames) {
					sawPersonaNonRoot = true
				}
			}
			for _, ct := range gr.App.Citations {
				sys := strings.ToLower(strings.TrimSpace(ct.System))
				if sys == "" {
					sys = strings.ToLower(strings.TrimSpace(ct.Place.System))
				}
				if sys == "" {
					continue
				}
				if sys != settle.SystemPersona {
					sawOtherSystem = true
					continue
				}
				if strings.TrimSpace(ct.Place.Project) != "" || strings.TrimSpace(ct.Place.Task) != "" || !isMainRootSpace(ct.Place.Space, mainNames) {
					sawPersonaNonRoot = true
				}
			}
		}
		if sawRootHere {
			return 3, 1, YieldTierEvidenceHere
		}
		if c.BasicIdentity || c.Pinned || (c.bucket() == BucketGuardrail && (c.UserOwned || c.SeedConfirmed || c.GuardrailExempt)) {
			return 3, 1, YieldTierEvidenceHere
		}
		// External-system-only unstated origins yield before same-system or unlocated unstated origins.
		if sawOtherSystem && !sawPersonaNonRoot {
			return 2, 0, YieldTierNoEvidenceHere
		}
		return 2, 1, YieldTierNoEvidenceHere
	}
}

// applicabilityResident selects the per-turn standing set under
// StandingProfileApplicability within budget bytes (up to 32768).
//
// Invariants:
//   - Hard safety gates (tombstones, Hub rulebook dedup, ephemeral/adhoc shells,
//     assistant reporting scripts, unconfirmed grant_or_relax polarity) remain
//     enforced, while category-based quiet decay is removed (expiry is strictly
//     governed by each entry's own valid-time reading).
//   - No 15-item cap and no legacy four-band percentage slicing.
//   - Lines are never truncated; condition clauses stay whole.
//   - Non-sensitive personal details remain standing while
//     !opts.NonMainEntityRecallVerified, and move to recall_only once verified.
//   - When total wire bytes exceed budget, candidates yield whole starting from
//     the weakest evidence tier (primarily_elsewhere -> no_evidence_here
//     [external system before same-system] -> evidence_here) until total wire
//     bytes fit within budget; yielded entries remain in entity-triggered recall
//     and are counted by tier on opts.YieldStats.
func applicabilityResident(cands []Candidate, total int, asOfDay string, wantTrace bool, opts ResidentOptions) ([]Candidate, []entry.ExitTraceItem) {
	budget := ClampResidentBytesForProfile(total, StandingProfileApplicability)
	mainNames := settle.NormalizeMainSpaceNames(opts.UnifiedLineContext.MainSpaceNames)
	if opts.ClaimsSource != nil && len(opts.ClaimsSource.MainSpaceNames) > 0 {
		mainNames = settle.NormalizeMainSpaceNames(append(mainNames, opts.ClaimsSource.MainSpaceNames...))
	}

	blockedByTombstone := map[string]bool{}
	blockedByRulebook := map[string]string{}
	blockedSafetyDisp := map[string]string{}
	blockedSafetyReason := map[string]string{}
	blockedForeignSystem := map[string]bool{}
	movedPersonalDetail := map[string]bool{}
	yieldedTierByID := map[string]string{}

	seenID := map[string]bool{}
	allInput := make([]Candidate, 0, len(cands))
	ranked := make([]applicabilityRanked, 0, len(cands))

	for _, c := range cands {
		if strings.TrimSpace(c.Text) == "" {
			continue
		}
		c.Bucket = c.bucket()
		if wantTrace {
			allInput = append(allInput, c)
		}
		if c.ID != "" {
			if seenID[c.ID] {
				continue
			}
			seenID[c.ID] = true
		}

		// Hard safety gates (preserved identically across all profiles).
		if len(opts.Tombstones) > 0 && matchesLineageTombstone(c, opts.Tombstones) {
			if c.ID != "" {
				blockedByTombstone[c.ID] = true
			}
			continue
		}
		if len(opts.HubRulebook) > 0 {
			if matched, ref := matchesHubRulebook(c, opts.HubRulebook); matched {
				if c.ID != "" {
					blockedByRulebook[c.ID] = ref
				}
				continue
			}
		}
		stripped := StripStandingTag(c.Text)
		if strings.EqualFold(strings.TrimSpace(c.MemoryClassV06), string(entry.ClassEphemeral)) ||
			entry.IsAdhocIncidentShellText(stripped) {
			if c.ID != "" {
				blockedSafetyDisp[c.ID] = entry.ExitDispExcluded
				blockedSafetyReason[c.ID] = entry.ExitReasonEphemeralExpired
			}
			continue
		}
		if entry.IsAssistantReportingScriptText(stripped) {
			if c.ID != "" {
				blockedSafetyDisp[c.ID] = entry.ExitDispExcluded
				blockedSafetyReason[c.ID] = entry.ExitReasonUntrustedAgentOnly
			}
			continue
		}
		if !(c.Pinned && c.UserOwned) && !(c.UserOwned || c.SeedConfirmed) {
			effPol := entry.ClassifyPermissionPolarity(stripped, c.PermissionPolarity)
			if effPol == entry.PermissionGrantOrRelax {
				if c.ID != "" {
					blockedSafetyDisp[c.ID] = entry.ExitDispRecallOnly
					blockedSafetyReason[c.ID] = entry.ExitReasonPendingUserConfirm
				}
				continue
			}
		}

		// Entries positively limited solely to a foreign system never belong
		// in this system's per-turn standing set.
		if isForeignSystemOnlyReading(c.ApplicabilityReading, c.ApplicabilityCorrections, asOfDay) {
			if c.ID != "" {
				blockedForeignSystem[c.ID] = true
			}
			continue
		}

		// Personal detail retention gate: keep confirmed non-sensitive personal
		// details in standing until non-main entity recall is verified; basic
		// identity always stays standing.
		if opts.NonMainEntityRecallVerified && c.PersonalDetail && !c.BasicIdentity {
			if c.ID != "" {
				movedPersonalDetail[c.ID] = true
			}
			continue
		}

		tier, subtier, tierKey := applicabilityEvictionTier(c, asOfDay, mainNames)
		ranked = append(ranked, applicabilityRanked{
			cand:    c,
			tier:    tier,
			subtier: subtier,
			tierKey: tierKey,
			size:    len(c.Text) + residentOverhead,
		})
	}

	sort.SliceStable(ranked, func(i, j int) bool {
		return applicabilityRetentionLess(ranked[i], ranked[j])
	})

	// Reverse-evict whole lines from the weakest retention tail until total wire
	// bytes fit within budget. This guarantees strict monotone tier ordering
	// (primarily_elsewhere -> no_evidence_here [other system -> same system] ->
	// evidence_here) and never truncates any line or condition clause.
	totalBytes := 0
	for _, r := range ranked {
		totalBytes += r.size
	}
	keepCount := len(ranked)
	for keepCount > 0 && totalBytes > budget {
		evicted := ranked[keepCount-1]
		totalBytes -= evicted.size
		keepCount--
		if opts.YieldStats != nil {
			opts.YieldStats.record(evicted.tierKey)
		}
		if evicted.cand.ID != "" {
			yieldedTierByID[evicted.cand.ID] = evicted.tierKey
		}
	}

	chosen := make([]Candidate, 0, keepCount)
	chosenIDs := make(map[string]bool, keepCount)
	for i := 0; i < keepCount; i++ {
		c := ranked[i].cand
		chosen = append(chosen, c)
		if c.ID != "" {
			chosenIDs[c.ID] = true
		}
	}

	if !wantTrace {
		return chosen, nil
	}

	traces := make([]entry.ExitTraceItem, 0, len(allInput))
	tracedID := map[string]bool{}
	for _, c := range allInput {
		if c.ID == "" || tracedID[c.ID] {
			continue
		}
		tracedID[c.ID] = true
		kind := c.TraceKind
		if kind == "" {
			switch {
			case c.Bucket == BucketGuardrail || c.GuardrailExempt:
				kind = TraceKindGuardrail
			case c.FromLedger:
				kind = TraceKindLedgerRule
			default:
				kind = TraceKindEntry
			}
		}
		tr := entry.ExitTraceItem{ID: c.ID, Kind: kind, Text: tracePreview(c.Text)}
		switch {
		case chosenIDs[c.ID]:
			tr.Disposition = entry.ExitDispStanding
			tr.Slot = ApplicabilitySlot
		case blockedByTombstone[c.ID]:
			tr.Disposition = entry.ExitDispExcluded
			tr.ExcludeReason = entry.ExitReasonDemotedByCounter
		case blockedByRulebook[c.ID] != "":
			tr.Disposition = entry.ExitDispCoveredByStanding
			tr.CoveredBy = blockedByRulebook[c.ID]
		case blockedSafetyDisp[c.ID] != "":
			tr.Disposition = blockedSafetyDisp[c.ID]
			tr.ExcludeReason = blockedSafetyReason[c.ID]
		case blockedForeignSystem[c.ID]:
			tr.Disposition = entry.ExitDispRecallOnly
			tr.ExcludeReason = entry.ExitReasonSensitiveSceneGated
		case movedPersonalDetail[c.ID]:
			tr.Disposition = entry.ExitDispRecallOnly
		case yieldedTierByID[c.ID] != "":
			tr.Disposition = entry.ExitDispRecallOnly
			tr.ExcludeReason = entry.ExitReasonBudgetFull
		default:
			tr.Disposition = entry.ExitDispRecallOnly
			tr.ExcludeReason = entry.ExitReasonBudgetFull
		}
		traces = append(traces, tr)
	}
	return chosen, traces
}

// isForeignSystemOnlyReading reports whether r is positively limited solely to
// external system(s) with no current-system (persona), unlimited, or unstated
// group, so it cannot apply in any session of the current system.
func isForeignSystemOnlyReading(r *settle.ClaimsReading, corrs []settle.ClaimsCorrection, asOfDay string) bool {
	if r == nil || len(r.Groups) == 0 {
		return false
	}
	w := settle.FoldForWire(*r, corrs, asOfDay, false)
	if w.Where.Mode != settle.WireModeLimited {
		return false
	}
	sawLiveGroup := false
	for _, gr := range r.Groups {
		if gr.App.Place.ExcludeAll && len(gr.App.Place.WidenedTo) == 0 {
			continue
		}
		if gr.App.Actor.ExcludeAll && len(gr.App.Actor.WidenedTo) == 0 {
			continue
		}
		sawLiveGroup = true
		if gr.App.Place.Value != settle.TriLimited {
			return false
		}
		for _, lp := range gr.App.Place.LimitedTo {
			sys := strings.ToLower(strings.TrimSpace(lp.System))
			if sys == "" || sys == settle.SystemPersona {
				return false
			}
		}
		for _, wp := range gr.App.Place.WidenedTo {
			sys := strings.ToLower(strings.TrimSpace(wp.System))
			if sys == "" || sys == settle.SystemPersona {
				return false
			}
		}
	}
	return sawLiveGroup
}

// ledgerBackedOnlyByCoreProfile reports whether coveredIDs resolve to at least
// one live backing entry and every resolved backing entry classifies as
// ClassCoreProfile (so StandingProfileApplicability keeps core-profile-backed
// ledger rules eligible instead of treating them as ClassEphemeral).
func ledgerBackedOnlyByCoreProfile(st *store.State, coveredIDs []string) bool {
	if st == nil || len(coveredIDs) == 0 {
		return false
	}
	lookup := store.EntryLookup(st)
	seen := make(map[string]bool, len(coveredIDs))
	found := false
	for _, raw := range coveredIDs {
		id := baseLineageID(raw)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		e := lookup(id)
		if e == nil || !e.Live() {
			continue
		}
		found = true
		if entry.ClassifyMemoryClassV06(e) != entry.ClassCoreProfile {
			return false
		}
	}
	return found
}

// basicIdentityEntryTypes identifies persona types representing basic user
// identity that always remain in the per-turn standing list even after
// non-main entity recall is verified.
var basicIdentityEntryTypes = map[string]bool{
	"role":           true,
	"responsibility": true,
	"situation":      true,
	"current_work":   true,
	"background":     true,
	"identity":       true,
	"角色":             true,
	"职位":             true,
	"职责":             true,
	"处境":             true,
	"在做的事":           true,
	"背景":             true,
	"身份":             true,
}

func isBasicIdentityEntry(e *entry.Entry) bool {
	if e == nil || e.Facet != entry.Persona || entry.IsUntrustedAgentOnly(e) {
		return false
	}
	if e.Leverage != nil && strings.EqualFold(strings.TrimSpace(e.Leverage.Dimension), entry.PortraitDimIdentityStage) {
		return true
	}
	return basicIdentityEntryTypes[strings.ToLower(strings.TrimSpace(e.Type))]
}

func isPersonalDetailEntry(e *entry.Entry) bool {
	if e == nil || e.Facet != entry.Persona || e.Inferred || entry.IsUntrustedAgentOnly(e) {
		return false
	}
	if entry.IsGuardrailExempt(e) || entry.IsOpsRunbookEntry(e) || entry.IsEphemeral(e) {
		return false
	}
	if isBasicIdentityEntry(e) || entry.SelfFact(e) {
		return true
	}
	return e.Status == entry.Stable || entry.IsTrueUserOwned(e) || isSeedConfirmedEntry(e)
}

// enrichRecallProjectSubjects ensures any project slugs present in reading's
// LimitedTo places are attached to ent.Subjects (both bare slug and
// scope:project:<slug>) so entries yielded from the main standing list remain
// reachable via entity-triggered recall when that project is named or dispatched.
func enrichRecallProjectSubjects(ent Entry, reading *settle.ClaimsReading) Entry {
	if reading == nil || len(reading.Groups) == 0 {
		return ent
	}
	var bare []string
	var scoped []string
	for _, gr := range reading.Groups {
		for _, lp := range gr.App.Place.LimitedTo {
			proj := strings.TrimSpace(lp.Project)
			if proj == "" {
				continue
			}
			bare = append(bare, proj)
			if ps := ProjectScopeSubject(proj); ps != "" {
				scoped = append(scoped, ps)
			}
		}
	}
	if len(bare) == 0 && len(scoped) == 0 {
		return ent
	}
	ent.Subjects = collectBoundedSubjects(ent.Subjects, bare, scoped)
	return ent
}
