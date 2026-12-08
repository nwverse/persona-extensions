package overview

import (
	"slices"
	"strings"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	settlepkg "github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// ExitStateFor is the single shared rule for passing live store state to
// overview exits: st is supplied if and only if applicability_merge is on or
// unifiedLine is enabled; otherwise nil is returned so the default path stays
// byte-identical across live and offline/evaluation entry points.
func ExitStateFor(st *store.State, unifiedLine bool) *store.State {
	if unifiedLine || exitApplicabilityMerge() == ApplicabilityMergeOn {
		return st
	}
	return nil
}

// ExitOptions configures optional unified exit-line formatting for overview
// exits. Its zero value (UnifiedLine == false) runs the legacy path unchanged.
type ExitOptions struct {
	UnifiedLine bool
	RecallOnly  bool
	LineOptions exitline.Options
	ClaimsCtx   settlepkg.ClaimsContext
	Audit       *exitline.AuditStats
}

// FormatPatternLine formats one overview Pattern through the shared exitline
// formatter using the legacy applicability adapter over its backing entries in st.
func FormatPatternLine(st *store.State, p *Pattern, ctx settlepkg.ClaimsContext, opts exitline.Options) exitline.LineResult {
	if p == nil {
		return exitline.LineResult{Dropped: true, DropReason: exitline.DropEmptyBody}
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = memsrc.MaxText
	}
	return exitline.FormatLine(patternToExitItem(st, p, patternPrefix(p, opts.Lang), ctx), opts)
}

// ExitsWithOptions exports overview patterns using ExitStateFor and optional
// unified exit-line formatting. When opts.UnifiedLine is false it delegates to
// ExitsRecallOnly or ExitsWithState unchanged.
func ExitsWithOptions(st *store.State, s *State, opts ExitOptions) []memsrc.Extra {
	effSt := ExitStateFor(st, opts.UnifiedLine)
	if !opts.UnifiedLine {
		if opts.RecallOnly {
			return ExitsRecallOnly(effSt, s)
		}
		return ExitsWithState(effSt, s)
	}
	if s == nil {
		return nil
	}
	patterns := s.Sorted(func(p *Pattern) bool { return p.Used() })
	var kept []*Pattern
	for _, p := range patterns {
		if patternIsUntrustedAgentOnly(effSt, p) {
			continue
		}
		kept = append(kept, p)
	}
	if len(kept) == 0 {
		return nil
	}

	lineOpts := opts.LineOptions
	if lineOpts.MaxBytes <= 0 {
		lineOpts.MaxBytes = memsrc.MaxText
	}
	standOpts := lineOpts

	fullItems := make([]exitline.Item, 0, len(kept))
	standItems := make([]exitline.Item, 0, len(kept))
	byID := make(map[string]*Pattern, len(kept))
	for _, p := range kept {
		byID[p.ID] = p
		fullItems = append(fullItems, patternToExitItem(effSt, p, patternPrefix(p, lineOpts.Lang), opts.ClaimsCtx))
		standItems = append(standItems, patternToExitItem(effSt, p, "", opts.ClaimsCtx))
	}

	fullRes, stats := exitline.FormatLines(fullItems, lineOpts)
	if opts.Audit != nil {
		opts.Audit.Merge(stats)
	}
	standRes, _ := exitline.FormatLines(standItems, standOpts)
	standByID := make(map[string]string, len(standRes))
	for _, sr := range standRes {
		if !sr.Dropped && sr.Text != "" {
			standByID[sr.ID] = sr.Text
		}
	}

	out := make([]memsrc.Extra, 0, len(fullRes))
	for _, fr := range fullRes {
		if fr.Dropped || fr.Text == "" {
			continue
		}
		p := byID[fr.ID]
		if p == nil {
			continue
		}
		extra := buildUnifiedOverviewExtra(effSt, p, fr.Text, standByID[fr.ID], fr.MergedIDs, byID)
		if opts.RecallOnly {
			extra.Kind = ""
			extra.L1Kind = ""
			extra.Hard = false
		}
		out = append(out, extra)
	}
	return out
}

func patternPrefix(p *Pattern, lang string) string {
	if strings.EqualFold(strings.TrimSpace(lang), "en") {
		return "Pattern (" + p.Facet + "): "
	}
	return "跨事模式（" + facetLabel[p.Facet] + "）："
}

func patternToExitItem(st *store.State, p *Pattern, prefix string, ctx settlepkg.ClaimsContext) exitline.Item {
	var poles []exitline.Pole
	for _, po := range p.Poles {
		if strings.TrimSpace(po.When) != "" && strings.TrimSpace(po.Choice) != "" {
			poles = append(poles, exitline.Pole{Context: po.When, Choice: po.Choice})
		}
	}
	item := exitline.Item{
		ID:        p.ID,
		Prefix:    prefix,
		Body:      strings.TrimSpace(p.Text),
		Situation: strings.TrimSpace(p.Situation),
		Exception: strings.TrimSpace(p.Exception),
		Poles:     poles,
	}
	if backing := overviewBackingEntries(st, expandedCoveredIDs(st, p)); len(backing) > 0 {
		reading := exitline.ReadingFromEntries(p.ID, backing, ctx)
		item.Reading = &reading
	}
	return item
}

func overviewBackingEntries(st *store.State, ids []string) []*entry.Entry {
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

func buildUnifiedOverviewExtra(
	st *store.State,
	p *Pattern,
	fullText string,
	standingText string,
	mergedIDs []string,
	byID map[string]*Pattern,
) memsrc.Extra {
	hex := strings.TrimPrefix(p.ID, "ov:")
	x := memsrc.Entry{Text: fullText, Facet: p.Facet, Status: "active", Subjects: EnrichSubjects(p)}
	kind := ""
	l1Kind := ""
	guardExempt, boundaryProfileExempt := exitExemptions(st, p)
	if guardExempt {
		x.ID = "ov:guardrail:" + hex
		x.Rank = rankTop
		kind = entry.KindRules
		l1Kind = memsrc.BucketGuardrail
	} else if !boundaryProfileExempt && (len(p.Categories) > 0 || p.OriginSpace != "") {
		cat := "space"
		if len(p.Categories) > 0 {
			cat = p.Categories[0]
		}
		x.ID = "ov:cat:" + cat + ":" + hex
		x.Categories = p.Categories[:min(len(p.Categories), memsrc.MaxCats)]
		x.OriginSpace = p.OriginSpace
		x.Rank = rankCat
	} else if p.IsOpsRunbook() || patternIsOpsRunbook(p) {
		x.ID = "ov:runbook:" + hex
		x.Rank = min(rankRunbookTop, rankRunbookBottom+p.ScenesCount*p.SourcesCount*4)
	} else if p.IsProfileCore() {
		x.ID = "ov:profile:" + hex
		x.Rank = rankTop
		kind = entry.KindUnderstanding
		l1Kind = memsrc.BucketProfile
	} else {
		x.ID = "ov:pattern:" + hex
		x.Rank = min(rankTop, rankBottom+p.ScenesCount*p.SourcesCount/2)
		kind = entry.KindOfFacet(p.Facet)
		if p.IsContract() {
			l1Kind = memsrc.BucketContract
		} else {
			l1Kind = memsrc.BucketPrinciple
		}
	}
	evidence := slices.Clone(p.EvidenceIDs)
	covered := expandedCoveredIDs(st, p)
	if len(mergedIDs) > 1 {
		evSeen := make(map[string]bool, len(evidence))
		for _, id := range evidence {
			evSeen[id] = true
		}
		covSeen := make(map[string]bool, len(covered))
		for _, id := range covered {
			covSeen[id] = true
		}
		for _, mid := range mergedIDs {
			if mid == p.ID {
				continue
			}
			if mp := byID[mid]; mp != nil {
				for _, id := range mp.EvidenceIDs {
					if id != "" && !evSeen[id] {
						evSeen[id] = true
						evidence = append(evidence, id)
					}
				}
				for _, id := range expandedCoveredIDs(st, mp) {
					if id != "" && !covSeen[id] {
						covSeen[id] = true
						covered = append(covered, id)
					}
				}
			}
		}
	}
	if standingText == "" {
		standingText = fullText
	}
	return memsrc.Extra{
		Entry:           x,
		Last:            p.LastEvidence,
		Score:           Score(p),
		Kind:            kind,
		Evidence:        evidence,
		L1Kind:          l1Kind,
		Hard:            p.Hard,
		Polarity:        p.Polarity,
		Dimension:       p.Dimension,
		Group:           contractGroup(p),
		Quotes:          independentQuotes(p),
		Body:            standingText,
		Suffix:          "",
		CoveredIDs:      covered,
		ViolationCount:  p.ViolationCount,
		GuardrailExempt: guardExempt || boundaryProfileExempt,
	}
}
