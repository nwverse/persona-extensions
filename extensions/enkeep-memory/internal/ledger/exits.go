package ledger

import (
	"slices"
	"sort"
	"strings"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// ExportResident projects all active and hard ledger rules into the Stage 0 frozen
// []entry.ResidentLedgerItem view for downstream memsrc compilation with zero circular imports.
// Proposed (including TrustLevel="hypothesis" seeds), demoted, retired, tombstoned, and merged rules are excluded.
// Legacy StatusActive rules failing strict standing eligibility remain StatusActive for recall/hot-slot with StandingDisqualified=true.
func ExportResident(s *State) []entry.ResidentLedgerItem {
	return s.ExportResident()
}

// ExportResident returns resident-eligible (active/hard, unmerged) rules as []entry.ResidentLedgerItem.
func (s *State) ExportResident() []entry.ResidentLedgerItem {
	return s.ExportResidentAsOf("")
}

// ExportResidentAsOf returns resident/recall-active (active/hard, unmerged, non-tombstoned) rules with
// RecentViol14d and v0.6 standing/hot-slot metadata computed as of asOfDay under DefaultPolicy().
func (s *State) ExportResidentAsOf(asOfDay string) []entry.ResidentLedgerItem {
	return s.ExportResidentWithPolicy(nil, asOfDay, DefaultPolicy())
}

// ExportResidentWithPolicy returns active/hard (and in active mode, 7-day Band 0 hot-slot) rules projected as
// []entry.ResidentLedgerItem under pol. Legacy StatusActive rules failing strict standing eligibility are exported with
// StandingDisqualified=true so they stay in recall while being excluded from permanent standing.
func (s *State) ExportResidentWithPolicy(st *store.State, asOfDay string, pol Policy) []entry.ResidentLedgerItem {
	pol = pol.Normalized()
	asOf := dayPrefix(asOfDay)
	if asOf == "" {
		asOf = latestStateDay(s)
	}
	return exportFilteredWith(s, st, asOf, pol, func(r *LedgerRule) bool {
		return s.keepResidentExportRule(r, st, asOf, pol, false)
	})
}

// keepResidentExportRule is the single inclusion predicate for resident/recall
// exports. With the rollout switch off it is exactly the legacy active/hard plus
// Band 0 hot-slot rule. When enabled it admits every tier accepted by the unified
// visibility classifier, including qualified non-global proposed rules.
func (s *State) keepResidentExportRule(r *LedgerRule, st *store.State, asOf string, pol Policy, preserveCoreProfile bool) bool {
	if r == nil || r.MergedInto != "" || strings.TrimSpace(r.EffectiveText()) == "" {
		return false
	}
	if s.IsRuleTombstoned(r) {
		return false
	}
	if !RecallTier1Enabled() {
		if r.Status.StandingEligible() {
			return true
		}
		// High-start corrections in active mode enter Band 0 hot slot (7d TTL)
		// with StandingDisqualified=true and HotSlotEligible=true (never permanent standing).
		return r.Status == StatusProposed && s.hotSlotEligible(r, st, asOf, pol, preserveCoreProfile)
	}
	vis := s.classifyVisibilityWithOptions(r, st, asOf, pol, preserveCoreProfile)
	return vis.RecallEligible
}

// ExportStandingAsOf returns ONLY rules qualified for permanent standing
// (user/seed-confirmed or passing multi-week/multi-scene eligibility; excluding legacy non-qualifying StatusActive rules,
// tombstoned rules, grant_or_relax rules, and shadow-held auto-promotions).
func (s *State) ExportStandingAsOf(st *store.State, asOfDay string, pol Policy) []entry.ResidentLedgerItem {
	pol = pol.Normalized()
	asOf := dayPrefix(asOfDay)
	if asOf == "" {
		asOf = latestStateDay(s)
	}
	return exportFilteredWith(s, st, asOf, pol, func(r *LedgerRule) bool {
		if r.MergedInto != "" || strings.TrimSpace(r.EffectiveText()) == "" {
			return false
		}
		return s.StandingQualified(r, st, asOf, pol)
	})
}

// ExportResident returns resident-eligible items from the holder's current read-only snapshot.
func (h *Holder) ExportResident() []entry.ResidentLedgerItem {
	return h.Snapshot().ExportResident()
}

// ExportResidentWithPolicy returns items from the holder's current read-only snapshot under pol.
func (h *Holder) ExportResidentWithPolicy(st *store.State, asOfDay string, pol Policy) []entry.ResidentLedgerItem {
	return h.Snapshot().ExportResidentWithPolicy(st, asOfDay, pol)
}

// ExportAll projects all unmerged live and demoted rules (including proposed and demoted) into
// []entry.ResidentLedgerItem so downstream ExitTrace accounting can report exact exclusion reasons.
func (s *State) ExportAll() []entry.ResidentLedgerItem {
	return s.ExportAllAsOf("")
}

// ExportAllAsOf projects all unmerged non-retired rules as of asOfDay.
func (s *State) ExportAllAsOf(asOfDay string) []entry.ResidentLedgerItem {
	return s.ExportAllWithPolicy(nil, asOfDay, DefaultPolicy())
}

// ExportAllWithPolicy projects all unmerged non-retired rules as of asOfDay under pol.
func (s *State) ExportAllWithPolicy(st *store.State, asOfDay string, pol Policy) []entry.ResidentLedgerItem {
	pol = pol.Normalized()
	asOf := dayPrefix(asOfDay)
	if asOf == "" {
		asOf = latestStateDay(s)
	}
	return exportFilteredWith(s, st, asOf, pol, func(r *LedgerRule) bool {
		return r.MergedInto == "" && r.Status != StatusRetired && strings.TrimSpace(r.EffectiveText()) != ""
	})
}

func exportFilteredWith(s *State, st *store.State, asOf string, pol Policy, keep func(*LedgerRule) bool) []entry.ResidentLedgerItem {
	return exportFilteredWithOptions(s, st, asOf, pol, false, keep)
}

func exportFilteredWithOptions(s *State, st *store.State, asOf string, pol Policy, preserveCoreProfile bool, keep func(*LedgerRule) bool) []entry.ResidentLedgerItem {
	if s == nil || len(s.Rules) == 0 {
		return nil
	}
	rules := s.Sorted(keep)
	if len(rules) == 0 {
		return nil
	}
	out := make([]entry.ResidentLedgerItem, 0, len(rules))
	for _, r := range rules {
		out = append(out, toResidentItemWithOptions(s, st, r, asOf, pol, preserveCoreProfile))
	}
	return out
}

func toResidentItemWith(s *State, st *store.State, r *LedgerRule, asOfDay string, pol Policy) entry.ResidentLedgerItem {
	return toResidentItemWithOptions(s, st, r, asOfDay, pol, false)
}

func toResidentItemWithOptions(s *State, st *store.State, r *LedgerRule, asOfDay string, pol Policy, preserveCoreProfile bool) entry.ResidentLedgerItem {
	compact := strings.TrimSpace(r.CompactText)
	if compact == "" {
		if poles := compactPolesText(r.Poles); poles != "" {
			compact = poles
		}
	}
	covered := r.BaseEvidenceIDs()

	var cats []string
	originSpace := strings.TrimSpace(r.OriginSpace)
	if r.GuardrailExempt && r.Kind == KindGuardrail {
		cats = nil
		originSpace = ""
	} else if len(r.Categories) > 0 {
		cats = slices.Clone(r.Categories)
		sort.Strings(cats)
	}

	recent14d := r.RecentViol14d
	if asOfDay != "" {
		recent14d = CountRecentViolations(r, asOfDay, RecentViolationDays)
	}

	standingDisqualified := false
	standingDisqualifiedReason := ""
	if r.Status.StandingEligible() {
		var qualified bool
		qualified, standingDisqualifiedReason = s.standingQualifiedWithReason(r, st, asOfDay, pol, preserveCoreProfile)
		standingDisqualified = !qualified
		if qualified {
			standingDisqualifiedReason = ""
		}
	} else {
		standingDisqualified = true
	}
	// Preserve the legacy projection byte-for-byte for ordinary active rules: detailed Scheme A
	// diagnostics stay internal. Automatic-hard failures carry their exact shared reason; tombstone
	// removals are reported separately by the carrier pre-filter as excluded/ledger_tombstoned.
	switch standingDisqualifiedReason {
	case entry.ExitReasonAutoHardSafetyBlocked, entry.ExitReasonAutoHardNoUserQuote:
	default:
		standingDisqualifiedReason = ""
	}
	hotEligible := s.hotSlotEligible(r, st, asOfDay, pol, preserveCoreProfile)

	item := entry.ResidentLedgerItem{
		ID:                         r.ID,
		Kind:                       string(r.Kind),
		Scope:                      normalizeScope(r.Scope),
		Polarity:                   r.Polarity,
		Text:                       strings.TrimSpace(r.Text),
		CompactText:                compact,
		Exception:                  strings.TrimSpace(r.Exception),
		Status:                     string(r.Status),
		Origin:                     r.Origin,
		ConfirmedBy:                r.ConfirmedBy,
		HardReason:                 r.HardReason,
		GuardrailExempt:            r.GuardrailExempt,
		EvidenceCount:              r.EvidenceCount,
		ViolationCount:             EffectiveViolationCount(r),
		RecentViol14d:              recent14d,
		CounterCount:               r.CounterCount,
		CoveredIDs:                 covered,
		Categories:                 cats,
		OriginSpace:                originSpace,
		Subjects:                   slices.Clone(r.Subjects),
		LastEvidenceAt:             r.LastEvidenceAt,
		LastViolationAt:            r.LastViolationAt,
		UserEdited:                 r.UserEdited,
		StandingDisqualified:       standingDisqualified,
		StandingDisqualifiedReason: standingDisqualifiedReason,
		HotSlotEligible:            hotEligible,
		RankScore:                  RankScore(s, r, st, asOfDay),
		PermissionPolarity:         EffectivePermissionPolarity(r),
		SupersedesRuleID:           r.SupersedesRuleID,
		DemotedByConflict:          IsSupersededByLiveRule(s, r.ID),
		MemoryClassV06:             string(ruleMemoryClassV06(r, st, preserveCoreProfile)),
	}
	if RecallTier1Enabled() {
		vis := s.classifyVisibilityWithOptions(r, st, asOfDay, pol, preserveCoreProfile)
		// Keep the permanent-standing projection byte-identical: tier 2/3 active
		// and hard rules gain no additive carrier fields. Proposed rules and
		// recall-active legacy rules are never standing winners and may carry
		// the full projection.
		if vis.Tier == VisibilityTier1RecallActive || r.Status == StatusProposed {
			item.VisibilityTier = int(vis.Tier)
			item.RecallQualified = vis.RecallQualified
			if !item.HotSlotEligible {
				// Band 0 winners keep their legacy carrier text metadata so the
				// standing compiler and byte budget see exactly the old input.
				item.ScenarioTags = entry.NormalizeScenarioTags(r.ScenarioTags)
				item.Situation = strings.TrimSpace(r.Situation)
			}
		}
		if vis.Tier == VisibilityTier1RecallActive && !item.HotSlotEligible {
			proj := projectLedgerBacking(r, st)
			item.BackingFacet = proj.Facet
			item.Subjects = proj.MergeSubjects(item.Subjects)
			if item.Situation == "" {
				item.Situation = proj.Situation
			}
			item.Action = proj.Action
			if item.Exception == "" {
				item.Exception = proj.Exception
			}
		}
	}
	return item
}

// TombstonedItemExitTrace is the text-free exit trace for a ledger carrier item removed by the
// consumer-side tombstone filter.
func TombstonedItemExitTrace(it entry.ResidentLedgerItem) entry.ExitTraceItem {
	kind := "ledger_rule"
	normalizedKind := strings.ToLower(strings.TrimSpace(it.Kind))
	if normalizedKind == entry.LedgerKindGuardrail || it.GuardrailExempt {
		kind = "guardrail"
	}
	return entry.ExitTraceItem{
		ID:            it.ID,
		Kind:          kind,
		Disposition:   entry.ExitDispExcluded,
		ExcludeReason: entry.ExitReasonLedgerTombstoned,
	}
}

func latestStateDay(s *State) string {
	best := ""
	for _, r := range s.Rules {
		if r == nil {
			continue
		}
		if r.LastEvidenceAt > best {
			best = r.LastEvidenceAt
		}
		if r.LastViolationAt > best {
			best = r.LastViolationAt
		}
	}
	return best
}
