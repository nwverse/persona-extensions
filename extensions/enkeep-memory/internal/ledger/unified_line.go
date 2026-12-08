package ledger

import (
	"strings"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// ExportOptions configures optional unified exit-line formatting for ledger
// exports. Its zero value (UnifiedLine == false) runs the legacy export path
// byte-identically.
type ExportOptions struct {
	UnifiedLine bool
	LineOptions exitline.Options
	ClaimsCtx   settle.ClaimsContext
	Audit       *exitline.AuditStats
}

// FormatRuleLine formats one LedgerRule through the shared exitline formatter
// using the legacy applicability adapter over its backing entries in st.
func FormatRuleLine(st *store.State, r *LedgerRule, ctx settle.ClaimsContext, opts exitline.Options) exitline.LineResult {
	if r == nil {
		return exitline.LineResult{Dropped: true, DropReason: exitline.DropEmptyBody}
	}
	return exitline.FormatLine(ruleToExitItem(st, r, ctx), opts)
}

// ExportResidentWithOptions exports resident-eligible ledger rules. When
// opts.UnifiedLine is false it delegates to ExportResidentWithPolicy unchanged.
func (s *State) ExportResidentWithOptions(st *store.State, asOfDay string, pol Policy, opts ExportOptions) []entry.ResidentLedgerItem {
	if !opts.UnifiedLine {
		return s.ExportResidentWithPolicy(st, asOfDay, pol)
	}
	pol = pol.Normalized()
	asOf := dayPrefix(asOfDay)
	if asOf == "" {
		asOf = latestStateDay(s)
	}
	return exportFilteredUnified(s, st, asOf, pol, opts, func(r *LedgerRule) bool {
		if r.MergedInto != "" || strings.TrimSpace(r.EffectiveText()) == "" {
			return false
		}
		if s.IsLineageTombstoned(r.ID, r.BaseEvidenceIDs(), r.Text) {
			return false
		}
		if r.Status.StandingEligible() {
			return true
		}
		if r.Status == StatusProposed && s.HotSlotEligible(r, st, asOf, pol) {
			return true
		}
		return false
	})
}

// ExportAllWithOptions exports all unmerged non-retired ledger rules. When
// opts.UnifiedLine is false it delegates to ExportAllWithPolicy unchanged.
func (s *State) ExportAllWithOptions(st *store.State, asOfDay string, pol Policy, opts ExportOptions) []entry.ResidentLedgerItem {
	if !opts.UnifiedLine {
		return s.ExportAllWithPolicy(st, asOfDay, pol)
	}
	pol = pol.Normalized()
	asOf := dayPrefix(asOfDay)
	if asOf == "" {
		asOf = latestStateDay(s)
	}
	return exportFilteredUnified(s, st, asOf, pol, opts, func(r *LedgerRule) bool {
		return r.MergedInto == "" && r.Status != StatusRetired && strings.TrimSpace(r.EffectiveText()) != ""
	})
}

// ExportResidentWithOptions returns resident-eligible items from the holder's
// current read-only snapshot under pol and opts.
func (h *Holder) ExportResidentWithOptions(st *store.State, asOfDay string, pol Policy, opts ExportOptions) []entry.ResidentLedgerItem {
	return h.Snapshot().ExportResidentWithOptions(st, asOfDay, pol, opts)
}

func ruleToExitItem(st *store.State, r *LedgerRule, ctx settle.ClaimsContext) exitline.Item {
	body := strings.TrimSpace(r.Text)
	if body == "" {
		body = strings.TrimSpace(r.EffectiveText())
	}
	var poles []exitline.Pole
	for _, p := range r.Poles {
		if strings.TrimSpace(p.When) != "" && strings.TrimSpace(p.Choice) != "" {
			poles = append(poles, exitline.Pole{Context: p.When, Choice: p.Choice})
		}
	}
	item := exitline.Item{
		ID:        r.ID,
		Body:      body,
		Exception: strings.TrimSpace(r.Exception),
		Poles:     poles,
	}
	backing := ledgerBackingEntries(st, r.BaseEvidenceIDs())
	if len(backing) > 0 {
		reading := exitline.ReadingFromEntries(r.ID, backing, ctx)
		item.Reading = &reading
	} else if sc := normalizeScope(r.Scope); sc != "" && sc != "global" {
		item.Situation = sc
	}
	return item
}

func ledgerBackingEntries(st *store.State, ids []string) []*entry.Entry {
	if st == nil || len(ids) == 0 {
		return nil
	}
	out := make([]*entry.Entry, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if e := st.Entries[id]; e != nil && e.Live() {
			out = append(out, e)
		}
	}
	return out
}

func exportFilteredUnified(s *State, st *store.State, asOf string, pol Policy, opts ExportOptions, keep func(*LedgerRule) bool) []entry.ResidentLedgerItem {
	if s == nil || len(s.Rules) == 0 {
		return nil
	}
	rules := s.Sorted(keep)
	if len(rules) == 0 {
		return nil
	}
	lineOpts := opts.LineOptions
	if lineOpts.Now == "" {
		lineOpts.Now = asOf
	}
	items := make([]exitline.Item, 0, len(rules))
	byID := make(map[string]*LedgerRule, len(rules))
	for _, r := range rules {
		byID[r.ID] = r
		items = append(items, ruleToExitItem(st, r, opts.ClaimsCtx))
	}
	results, stats := exitline.FormatLines(items, lineOpts)
	if opts.Audit != nil {
		opts.Audit.Merge(stats)
	}
	out := make([]entry.ResidentLedgerItem, 0, len(results))
	for _, res := range results {
		if res.Dropped || res.Text == "" {
			continue
		}
		primary := byID[res.ID]
		if primary == nil {
			continue
		}
		exported := toResidentItemWith(s, st, primary, asOf, pol)
		exported.Text = res.Text
		exported.CompactText = ""
		exported.Exception = ""
		if len(res.MergedIDs) > 1 {
			covSeen := make(map[string]bool, len(exported.CoveredIDs))
			for _, id := range exported.CoveredIDs {
				covSeen[id] = true
			}
			for _, mid := range res.MergedIDs {
				if mid == primary.ID {
					continue
				}
				if mr := byID[mid]; mr != nil {
					for _, cid := range mr.BaseEvidenceIDs() {
						if cid != "" && !covSeen[cid] {
							covSeen[cid] = true
							exported.CoveredIDs = append(exported.CoveredIDs, cid)
						}
					}
				}
			}
		}
		out = append(out, exported)
	}
	return out
}
