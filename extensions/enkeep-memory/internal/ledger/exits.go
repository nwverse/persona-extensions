package ledger

import (
	"slices"
	"sort"
	"strings"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

// ExportResident projects all active and hard ledger rules into the Stage 0 frozen
// []entry.ResidentLedgerItem view for downstream memsrc compilation with zero circular imports.
// Proposed (including TrustLevel="hypothesis" seeds), demoted, retired, and merged rules are excluded.
func ExportResident(s *State) []entry.ResidentLedgerItem {
	return s.ExportResident()
}

// ExportResident returns resident-eligible (active/hard, unmerged) rules as []entry.ResidentLedgerItem.
func (s *State) ExportResident() []entry.ResidentLedgerItem {
	return s.ExportResidentAsOf("")
}

// ExportResidentAsOf returns resident-eligible (active/hard, unmerged) rules with RecentViol14d
// computed as of asOfDay (empty defaults to each rule's latest activity date).
func (s *State) ExportResidentAsOf(asOfDay string) []entry.ResidentLedgerItem {
	return exportFiltered(s, asOfDay, func(r *LedgerRule) bool {
		return r.MergedInto == "" && r.Status.StandingEligible() && strings.TrimSpace(r.EffectiveText()) != ""
	})
}

// ExportResident returns resident-eligible items from the holder's current read-only snapshot.
func (h *Holder) ExportResident() []entry.ResidentLedgerItem {
	return h.Snapshot().ExportResident()
}

// ExportAll projects all unmerged live and demoted rules (including proposed and demoted) into
// []entry.ResidentLedgerItem so downstream ExitTrace accounting can report exact exclusion reasons.
func (s *State) ExportAll() []entry.ResidentLedgerItem {
	return s.ExportAllAsOf("")
}

// ExportAllAsOf projects all unmerged non-retired rules as of asOfDay.
func (s *State) ExportAllAsOf(asOfDay string) []entry.ResidentLedgerItem {
	return exportFiltered(s, asOfDay, func(r *LedgerRule) bool {
		return r.MergedInto == "" && r.Status != StatusRetired && strings.TrimSpace(r.EffectiveText()) != ""
	})
}

func exportFiltered(s *State, asOfDay string, keep func(*LedgerRule) bool) []entry.ResidentLedgerItem {
	if s == nil || len(s.Rules) == 0 {
		return nil
	}
	asOf := strings.TrimSpace(asOfDay)
	if asOf == "" {
		asOf = latestStateDay(s)
	}
	rules := s.Sorted(keep)
	if len(rules) == 0 {
		return nil
	}
	out := make([]entry.ResidentLedgerItem, 0, len(rules))
	for _, r := range rules {
		out = append(out, toResidentItem(r, asOf))
	}
	return out
}

func toResidentItem(r *LedgerRule, asOfDay string) entry.ResidentLedgerItem {
	compact := strings.TrimSpace(r.CompactText)
	if compact == "" {
		if poles := compactPolesText(r.Poles); poles != "" {
			compact = poles
		}
	}
	covered := slices.Clone(r.EvidenceIDs)
	sort.Strings(covered)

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

	return entry.ResidentLedgerItem{
		ID:              r.ID,
		Kind:            string(r.Kind),
		Scope:           normalizeScope(r.Scope),
		Polarity:        r.Polarity,
		Text:            strings.TrimSpace(r.Text),
		CompactText:     compact,
		Exception:       strings.TrimSpace(r.Exception),
		Status:          string(r.Status),
		Origin:          r.Origin,
		HardReason:      r.HardReason,
		GuardrailExempt: r.GuardrailExempt,
		EvidenceCount:   r.EvidenceCount,
		ViolationCount:  r.ViolationCount,
		RecentViol14d:   recent14d,
		CounterCount:    r.CounterCount,
		CoveredIDs:      covered,
		Categories:      cats,
		OriginSpace:     originSpace,
		Subjects:        slices.Clone(r.Subjects),
		LastEvidenceAt:  r.LastEvidenceAt,
		LastViolationAt: r.LastViolationAt,
		UserEdited:      r.UserEdited,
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
