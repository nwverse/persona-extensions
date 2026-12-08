package memsrc

import (
	"slices"
	"strings"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/recall"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// effectiveUnifiedLineOptions resolves exitline.Options from CompileOptions.
// When MaxBytes is unset (0), MaxText is used so condition clauses and
// exceptions are never clipped by legacy 240-360 byte caps.
func effectiveUnifiedLineOptions(opts CompileOptions, asOfDay string) exitline.Options {
	var out exitline.Options
	if opts.UnifiedLineOptions != nil {
		out = *opts.UnifiedLineOptions
	}
	if out.Now == "" {
		out.Now = asOfDay
	}
	if out.MaxBytes <= 0 {
		out.MaxBytes = MaxText
	}
	return out
}

// ResidentTextUnified formats an L0 entry through the shared exitline formatter
// using the legacy applicability adapter (settle.ReadEntryClaims with nil stored
// claims until persisted claims are wired).
func ResidentTextUnified(e *entry.Entry, prefix string, ctx settle.ClaimsContext, opts exitline.Options) exitline.LineResult {
	if e == nil {
		return exitline.LineResult{Dropped: true, DropReason: exitline.DropEmptyBody}
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = MaxText
	}
	return exitline.FormatLine(entryToExitItem(e, prefix, ctx), opts)
}

func entryToExitItem(e *entry.Entry, prefix string, ctx settle.ClaimsContext) exitline.Item {
	line := strings.TrimSpace(recall.Head(e))
	sit := strings.TrimSpace(e.Situation)
	if p := e.Principle(); p != "" && entry.KindOf(e) == entry.KindUnderstanding && e.User == nil && e.Facet != entry.Persona {
		ex := strings.TrimSpace(e.Choice)
		if sit != "" && ex != "" {
			ex = sit + "：" + ex
			sit = ""
		}
		if ex == "" {
			ex = line
		}
		line = "原则：" + strings.TrimRight(p, "。.") + "（如 " + strings.TrimRight(ex, "。.") + "）"
	}
	exc := strings.TrimSpace(e.Exception)
	if e.User != nil || (e.Export != nil && e.Export.User != "") {
		exc = ""
	}
	reading := exitline.ReadingFromEntry(e, ctx)
	return exitline.Item{
		ID:        e.ID,
		Prefix:    prefix,
		Body:      StripStandingTag(line),
		Situation: sit,
		Exception: exc,
		Reading:   &reading,
	}
}

func backingEntriesOf(st *store.State, ids []string) []*entry.Entry {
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

func ledgerItemToExitItem(st *store.State, id, prefix string, r entry.ResidentLedgerItem, coveredIDs []string, ctx settle.ClaimsContext) exitline.Item {
	body := strings.TrimSpace(r.Text)
	if body == "" {
		body = r.EffectiveText()
	}
	item := exitline.Item{
		ID:        id,
		Prefix:    prefix,
		Body:      StripStandingTag(body),
		Exception: strings.TrimSpace(r.Exception),
	}
	if backing := backingEntriesOf(st, coveredIDs); len(backing) > 0 {
		reading := exitline.ReadingFromEntries(id, backing, ctx)
		item.Reading = &reading
	}
	return item
}

func portraitClaimToExitItem(st *store.State, id, prefix, text string, evidenceIDs []string, ctx settle.ClaimsContext) exitline.Item {
	item := exitline.Item{
		ID:     id,
		Prefix: prefix,
		Body:   StripStandingTag(text),
	}
	if backing := backingEntriesOf(st, evidenceIDs); len(backing) > 0 {
		reading := exitline.ReadingFromEntries(id, backing, ctx)
		item.Reading = &reading
	}
	return item
}

func overviewExtraToExitItem(st *store.State, id, prefix string, x Extra, coveredIDs []string, ctx settle.ClaimsContext) exitline.Item {
	body := strings.TrimSpace(x.Body)
	if body == "" {
		body = strings.TrimSpace(x.Entry.Text)
	}
	exc, poles := splitLegacyOverviewSuffix(x.Suffix)
	item := exitline.Item{
		ID:        id,
		Prefix:    prefix,
		Body:      StripStandingTag(body),
		Exception: exc,
		Poles:     poles,
	}
	if backing := backingEntriesOf(st, coveredIDs); len(backing) > 0 {
		reading := exitline.ReadingFromEntries(id, backing, ctx)
		item.Reading = &reading
	}
	return item
}

// splitLegacyOverviewSuffix recovers an exception or pole pair from a legacy
// overview suffix ("（例外：...）" / "（两端：...）") so unified formatting never
// loses boundary clauses when given legacy Extra values.
func splitLegacyOverviewSuffix(suffix string) (string, []exitline.Pole) {
	s := strings.TrimSpace(suffix)
	if s == "" {
		return "", nil
	}
	if strings.HasPrefix(s, "（例外：") && strings.HasSuffix(s, "）") {
		inner := strings.TrimSuffix(strings.TrimPrefix(s, "（例外："), "）")
		return strings.TrimSpace(inner), nil
	}
	if strings.HasPrefix(s, "（两端：") && strings.HasSuffix(s, "）") {
		inner := strings.TrimSuffix(strings.TrimPrefix(s, "（两端："), "）")
		var poles []exitline.Pole
		for _, part := range strings.Split(inner, "；") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			for _, sep := range []string{"时→", "时，", "→"} {
				if idx := strings.Index(part, sep); idx > 0 {
					ctx := strings.TrimSpace(part[:idx])
					ch := strings.TrimSpace(part[idx+len(sep):])
					if ctx != "" && ch != "" {
						poles = append(poles, exitline.Pole{Context: ctx, Choice: ch})
					}
					break
				}
			}
		}
		if len(poles) > 0 {
			return "", poles
		}
	}
	return "", nil
}

// mergeUnifiedCandidates runs all collected standing candidates through the
// shared exitline.FormatLines pass (merging same-body items, keeping differing
// conditions side-by-side, enforcing tail-first budget checks, and recording
// AuditStats for exit audits).
func mergeUnifiedCandidates(
	cands []Candidate,
	itemsByID map[string]exitline.Item,
	effOpts CompileOptions,
	asOfDay string,
	recordPre func(entry.ExitTraceItem),
) []Candidate {
	if len(cands) == 0 {
		return cands
	}
	uOpts := effectiveUnifiedLineOptions(effOpts, asOfDay)

	// Collect one exitline.Item per distinct candidate ID in candidate priority order.
	// A ledger rule promoted to Band 0 can appear in both hotCands and l1Cands with
	// the same ID; deduplicating by ID here avoids double-counting AuditStats.
	uniqueItems := make([]exitline.Item, 0, len(cands))
	seenItem := make(map[string]bool, len(cands))
	for i := range cands {
		id := cands[i].ID
		if id == "" || seenItem[id] {
			continue
		}
		seenItem[id] = true
		if it, ok := itemsByID[id]; ok {
			uniqueItems = append(uniqueItems, it)
		} else {
			uniqueItems = append(uniqueItems, exitline.Item{
				ID:   id,
				Body: StripStandingTag(cands[i].Text),
			})
		}
	}

	results, stats := exitline.FormatLines(uniqueItems, uOpts)
	if effOpts.UnifiedLineAudit != nil {
		effOpts.UnifiedLineAudit.Merge(stats)
	}

	// Build primary text, absorbed-into map, and dropped-ID map.
	emittedText := make(map[string]string, len(results))
	emittedGroup := make(map[string][]string, len(results))
	absorbedInto := make(map[string]string)
	droppedReason := make(map[string]string)
	for _, r := range results {
		if r.Dropped {
			for _, id := range r.MergedIDs {
				droppedReason[id] = r.DropReason
			}
			if r.ID != "" {
				droppedReason[r.ID] = r.DropReason
			}
			continue
		}
		primaryID := r.ID
		emittedText[primaryID] = r.Text
		emittedGroup[primaryID] = r.MergedIDs
		for _, id := range r.MergedIDs {
			if id != "" && id != primaryID {
				absorbedInto[id] = primaryID
			}
		}
	}

	// Propagate metadata from absorbed same-body candidates onto their primary candidate.
	primaryUpdates := make(map[string]*Candidate)
	for i := range cands {
		c := &cands[i]
		if _, ok := emittedText[c.ID]; ok {
			if _, exists := primaryUpdates[c.ID]; !exists {
				cp := *c
				primaryUpdates[c.ID] = &cp
			}
		}
	}
	for i := range cands {
		c := &cands[i]
		primaryID, absorbed := absorbedInto[c.ID]
		if !absorbed {
			continue
		}
		if p, ok := primaryUpdates[primaryID]; ok {
			p.CoveredIDs = mergeUniqueStrings(p.CoveredIDs, c.CoveredIDs)
			p.EvidenceIDs = mergeUniqueStrings(p.EvidenceIDs, c.EvidenceIDs)
			p.Subjects = mergeUniqueStrings(p.Subjects, c.Subjects)
			p.Hard = p.Hard || c.Hard
			p.UserOwned = p.UserOwned || c.UserOwned
			p.SeedConfirmed = p.SeedConfirmed || c.SeedConfirmed
			p.GuardrailExempt = p.GuardrailExempt || c.GuardrailExempt
			if c.Score > p.Score {
				p.Score = c.Score
			}
			if c.Last > p.Last {
				p.Last = c.Last
			}
		}
	}

	tracedDrop := make(map[string]bool)
	out := make([]Candidate, 0, len(cands))
	for i := range cands {
		c := cands[i]
		if reason, dropped := droppedReason[c.ID]; dropped {
			if !tracedDrop[c.ID] {
				tracedDrop[c.ID] = true
				disp := entry.ExitDispRecallOnly
				exReason := entry.ExitReasonBudgetFull
				if reason == exitline.DropOverBudget {
					disp = entry.ExitDispExcluded
					exReason = entry.ExitReasonBudgetFull
				}
				recordPre(entry.ExitTraceItem{
					ID:            c.ID,
					Kind:          c.TraceKind,
					Text:          tracePreview(c.Text),
					Disposition:   disp,
					ExcludeReason: exReason,
				})
			}
			continue
		}
		if _, absorbed := absorbedInto[c.ID]; absorbed {
			continue
		}
		text, ok := emittedText[c.ID]
		if !ok || text == "" {
			continue
		}
		if up, exists := primaryUpdates[c.ID]; exists {
			c.CoveredIDs = slices.Clone(up.CoveredIDs)
			c.EvidenceIDs = slices.Clone(up.EvidenceIDs)
			c.Subjects = slices.Clone(up.Subjects)
			c.Hard = up.Hard
			c.UserOwned = up.UserOwned
			c.SeedConfirmed = up.SeedConfirmed
			c.GuardrailExempt = up.GuardrailExempt
			c.Score = up.Score
			c.Last = up.Last
		}
		c.Text = text
		// Preserve hardTagPrefix on Band 0 hot-slot promotion copies when Hard,
		// reformatting the whole merged group so merged conditions are kept intact.
		if c.Bucket == BucketHot && c.Hard && !strings.HasPrefix(c.Text, hardTagPrefix) {
			ids := emittedGroup[c.ID]
			if len(ids) == 0 {
				ids = []string{c.ID}
			}
			var grp []exitline.Item
			for _, gid := range ids {
				if it, exists := itemsByID[gid]; exists {
					it.Prefix = hardTagPrefix
					grp = append(grp, it)
				}
			}
			if len(grp) > 0 {
				if hotRes, _ := exitline.FormatLines(grp, uOpts); len(hotRes) == 1 && !hotRes[0].Dropped && hotRes[0].Text != "" {
					c.Text = hotRes[0].Text
				}
			}
		}
		out = append(out, c)
	}
	return out
}

func sessionCacheKey(f *settle.SessionFacts) string {
	if f == nil {
		return ""
	}
	mainFlag := "0"
	if f.MainConversation {
		mainFlag = "1"
	}
	return strings.Join([]string{
		f.Place.System,
		f.Place.Space,
		f.Place.Project,
		f.Place.Task,
		mainFlag,
		string(f.Actor),
		f.Now,
	}, "\x1f")
}
