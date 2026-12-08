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

// ExitReasonLineOverBudget marks a standing line omitted whole because its
// protected body, conditions, or exceptions exceeded the single-line byte cap.
// It is distinct from entry.ExitReasonBudgetFull (band/room quota full) so exit
// audits can distinguish oversized lines from band-budget eviction and from
// reading-based exclusions (expired, no_send, place_mismatch, etc.).
const ExitReasonLineOverBudget = "line_over_budget"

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

func recallUnifiedLineOptions(asOfDay string, session *settle.SessionFacts) exitline.Options {
	return exitline.Options{
		Session:  session,
		Now:      asOfDay,
		MaxBytes: MaxText,
	}
}

func itemLaneKey(id, lane string) string {
	return lane + "\x1f" + id
}

func candidateBucketPriority(bucket string) int {
	switch bucket {
	case BucketHot:
		return 5
	case BucketGuardrail:
		return 4
	case BucketContract:
		return 3
	case BucketPrinciple:
		return 2
	case BucketProfile:
		return 1
	default:
		return 0
	}
}

// candidateIdentity projects a standing Candidate onto the shared
// exitline.Identity ranking (Hard > Guardrail > Normal; Active > Proposed;
// bucket priority tie-breaker).
func candidateIdentity(c Candidate) exitline.Identity {
	id := exitline.Identity{
		Tier:   exitline.IdentityNormal,
		Status: exitline.StatusActive,
		Bucket: candidateBucketPriority(c.Bucket),
	}
	switch {
	case c.Hard:
		id.Tier = exitline.IdentityHard
	case c.GuardrailExempt || c.Bucket == BucketGuardrail:
		id.Tier = exitline.IdentityGuardrail
	}
	return id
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
	return exitline.FormatLine(entryToExitItem(e, "", prefix, exitline.Identity{}, ctx), opts)
}

func entryToExitItem(e *entry.Entry, lane, prefix string, identity exitline.Identity, ctx settle.ClaimsContext) exitline.Item {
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
		Lane:      lane,
		Identity:  identity,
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

func ledgerItemIdentity(r entry.ResidentLedgerItem, bucket string) exitline.Identity {
	id := exitline.Identity{
		Tier:   exitline.IdentityNormal,
		Status: exitline.StatusOther,
		Bucket: candidateBucketPriority(bucket),
	}
	status := strings.ToLower(strings.TrimSpace(r.Status))
	kind := strings.ToLower(strings.TrimSpace(r.Kind))
	switch {
	case status == entry.LedgerStatusHard:
		id.Tier = exitline.IdentityHard
	case r.GuardrailExempt || kind == entry.LedgerKindGuardrail || bucket == BucketGuardrail:
		id.Tier = exitline.IdentityGuardrail
	}
	switch status {
	case entry.LedgerStatusHard, entry.LedgerStatusActive:
		id.Status = exitline.StatusActive
	case entry.LedgerStatusProposed:
		id.Status = exitline.StatusProposed
	}
	return id
}

func ledgerItemToExitItem(st *store.State, id, lane, prefix string, r entry.ResidentLedgerItem, coveredIDs []string, ctx settle.ClaimsContext) exitline.Item {
	body := strings.TrimSpace(r.Text)
	if body == "" {
		body = r.EffectiveText()
	}
	item := exitline.Item{
		ID:        id,
		Lane:      lane,
		Identity:  ledgerItemIdentity(r, lane),
		Prefix:    prefix,
		Body:      StripStandingTag(body),
		Exception: strings.TrimSpace(r.Exception),
		Poles:     parseCompactPoles(r.CompactText),
	}
	if backing := backingEntriesOf(st, coveredIDs); len(backing) > 0 {
		reading := exitline.ReadingFromEntries(id, backing, ctx)
		item.Reading = &reading
	} else if sc := strings.TrimSpace(r.Scope); sc != "" && !strings.EqualFold(sc, "global") {
		item.Situation = sc
	}
	return item
}

func portraitClaimToExitItem(st *store.State, id, lane, prefix string, cl entry.PortraitExportClaim, evidenceIDs []string, ctx settle.ClaimsContext) exitline.Item {
	ident := exitline.Identity{
		Tier:   exitline.IdentityNormal,
		Status: exitline.StatusActive,
		Bucket: candidateBucketPriority(lane),
	}
	if cl.GuardrailExempt || lane == BucketGuardrail {
		ident.Tier = exitline.IdentityGuardrail
	}
	if strings.EqualFold(strings.TrimSpace(cl.Status), entry.PortraitStatusProposed) {
		ident.Status = exitline.StatusProposed
	}
	item := exitline.Item{
		ID:       id,
		Lane:     lane,
		Identity: ident,
		Prefix:   prefix,
		Body:     StripStandingTag(strings.TrimSpace(cl.Text)),
	}
	if backing := backingEntriesOf(st, evidenceIDs); len(backing) > 0 {
		reading := exitline.ReadingFromEntries(id, backing, ctx)
		item.Reading = &reading
	}
	return item
}

func overviewExtraToExitItem(st *store.State, id, lane, prefix string, x Extra, coveredIDs []string, ctx settle.ClaimsContext) exitline.Item {
	ident := exitline.Identity{
		Tier:   exitline.IdentityNormal,
		Status: exitline.StatusActive,
		Bucket: candidateBucketPriority(lane),
	}
	switch {
	case x.Hard:
		ident.Tier = exitline.IdentityHard
	case x.GuardrailExempt || lane == BucketGuardrail:
		ident.Tier = exitline.IdentityGuardrail
	}
	body := strings.TrimSpace(x.Body)
	if body == "" {
		body = strings.TrimSpace(x.Entry.Text)
	}
	sit := strings.TrimSpace(x.Situation)
	exc := strings.TrimSpace(x.Exception)
	poles := slices.Clone(x.Poles)
	if exc == "" && len(poles) == 0 && strings.TrimSpace(x.Suffix) != "" {
		exc, poles = splitLegacyOverviewSuffix(x.Suffix)
	}
	item := exitline.Item{
		ID:        id,
		Lane:      lane,
		Identity:  ident,
		Prefix:    prefix,
		Body:      StripStandingTag(body),
		Situation: sit,
		Exception: exc,
		Poles:     poles,
	}
	if backing := backingEntriesOf(st, coveredIDs); len(backing) > 0 {
		reading := exitline.ReadingFromEntries(id, backing, ctx)
		item.Reading = &reading
	}
	return item
}

// parseCompactPoles parses raw "A时→X；B时→Y" pole strings carried on
// ResidentLedgerItem.CompactText when upstream ledger emits raw fields.
func parseCompactPoles(raw string) []exitline.Pole {
	s := strings.TrimSpace(raw)
	if s == "" || !strings.Contains(s, "时→") {
		return nil
	}
	var out []exitline.Pole
	for _, part := range strings.Split(s, "；") {
		part = strings.TrimSpace(part)
		if idx := strings.Index(part, "时→"); idx > 0 {
			ctx := strings.TrimSpace(part[:idx])
			ch := strings.TrimSpace(part[idx+len("时→"):])
			if ctx != "" && ch != "" {
				out = append(out, exitline.Pole{Context: ctx, Choice: ch})
			}
		}
	}
	if len(out) < 2 {
		return nil
	}
	return out
}

// splitLegacyOverviewSuffix recovers an exception or pole pair from a legacy
// overview suffix ("（例外：...）" / "（两端：...）") when raw fields are absent.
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

var overviewFacetLabel = map[string]string{
	string(entry.Interaction): "和 AI 打交道",
	string(entry.Tools):       "AI 和工具",
	string(entry.Judgement):   "默认判断",
	string(entry.Workflow):    "做事方式",
	string(entry.World):       "人、项目和事实",
	string(entry.Persona):     "关于用户",
}

func formatOverviewRecallUnified(st *store.State, x Extra, opts exitline.Options) (string, bool) {
	if strings.TrimSpace(x.Body) == "" && strings.TrimSpace(x.Entry.Text) == "" {
		return "", false
	}
	prefix := ""
	if lbl, ok := overviewFacetLabel[x.Entry.Facet]; ok {
		prefix = "跨事模式（" + lbl + "）："
	}
	covIDs := expandLineageIDs(st, mergeUniqueStrings(x.CoveredIDs, x.Evidence))
	it := overviewExtraToExitItem(st, x.Entry.ID, "", prefix, x, covIDs, settle.ClaimsContext{})
	res := exitline.FormatLine(it, opts)
	if res.Dropped || res.Text == "" {
		return "", false
	}
	return res.Text, true
}

func formatLedgerRecallUnified(st *store.State, id string, r entry.ResidentLedgerItem, opts exitline.Options) (string, bool) {
	covIDs := expandLineageIDs(st, r.CoveredIDs)
	it := ledgerItemToExitItem(st, id, "", "", r, covIDs, settle.ClaimsContext{})
	res := exitline.FormatLine(it, opts)
	if res.Dropped || res.Text == "" {
		return "", false
	}
	return res.Text, true
}

func formatPortraitClaimRecallUnified(st *store.State, cl entry.PortraitExportClaim, opts exitline.Options) (string, bool) {
	evIDs := expandLineageIDs(st, cl.EvidenceIDs)
	it := portraitClaimToExitItem(st, cl.ID, "", "", cl, evIDs, settle.ClaimsContext{})
	res := exitline.FormatLine(it, opts)
	if res.Dropped || res.Text == "" {
		return "", false
	}
	return res.Text, true
}

func entryOfCompactUnified(st *store.State, ci compactItem, opts exitline.Options) (Entry, bool) {
	if ci.cx != nil {
		return ci.cx.x, true
	}
	res := ResidentTextUnified(ci.e, "", settle.ClaimsContext{}, opts)
	if res.Dropped || res.Text == "" {
		return Entry{}, false
	}
	return entryOf(st, item{
		e:    ci.e,
		rank: int(ci.rank),
		text: res.Text,
	}), true
}

// mergeUnifiedCandidates runs all collected standing candidates through the
// shared exitline.FormatLines pass:
//   - same-body merging happens strictly within the same Bucket (Lane);
//   - primary selection uses exitline.IdentityStronger (Hard > Guardrail > Normal,
//     Active > Proposed, then bucket priority);
//   - dropped lines record distinct trace exclude reasons (ExitReasonLineOverBudget
//     for oversized lines, or the exact reading HideReason/DropNoSend for hidden
//     lines, never collapsing them into budget_full or recall_only).
func mergeUnifiedCandidates(
	cands []Candidate,
	itemsByKey map[string]exitline.Item,
	effOpts CompileOptions,
	asOfDay string,
	recordPre func(entry.ExitTraceItem),
) []Candidate {
	if len(cands) == 0 {
		return cands
	}
	uOpts := effectiveUnifiedLineOptions(effOpts, asOfDay)

	uniqueItems := make([]exitline.Item, 0, len(cands))
	seenKey := make(map[string]bool, len(cands))
	for i := range cands {
		c := cands[i]
		if c.ID == "" {
			continue
		}
		k := itemLaneKey(c.ID, c.Bucket)
		if seenKey[k] {
			continue
		}
		seenKey[k] = true
		if it, ok := itemsByKey[k]; ok {
			it.Lane = c.Bucket
			if exitline.IdentityStronger(candidateIdentity(c), it.Identity) {
				it.Identity = candidateIdentity(c)
			}
			uniqueItems = append(uniqueItems, it)
		} else {
			uniqueItems = append(uniqueItems, exitline.Item{
				ID:       c.ID,
				Lane:     c.Bucket,
				Identity: candidateIdentity(c),
				Body:     StripStandingTag(c.Text),
			})
		}
	}

	results, stats := exitline.FormatLines(uniqueItems, uOpts)
	if effOpts.UnifiedLineAudit != nil {
		effOpts.UnifiedLineAudit.Merge(stats)
	}

	emittedText := make(map[string]string, len(results))
	emittedIdentity := make(map[string]exitline.Identity, len(results))
	absorbedInto := make(map[string]string)
	droppedReason := make(map[string]string)
	for _, r := range results {
		if r.Dropped {
			for _, id := range r.MergedIDs {
				droppedReason[itemLaneKey(id, r.Lane)] = r.DropReason
			}
			if r.ID != "" {
				droppedReason[itemLaneKey(r.ID, r.Lane)] = r.DropReason
			}
			continue
		}
		pk := itemLaneKey(r.ID, r.Lane)
		emittedText[pk] = r.Text
		emittedIdentity[pk] = r.Identity
		for _, id := range r.MergedIDs {
			if id != "" && id != r.ID {
				absorbedInto[itemLaneKey(id, r.Lane)] = pk
			}
		}
	}

	primaryUpdates := make(map[string]*Candidate)
	for i := range cands {
		c := &cands[i]
		k := itemLaneKey(c.ID, c.Bucket)
		if _, ok := emittedText[k]; ok {
			if _, exists := primaryUpdates[k]; !exists {
				cp := *c
				primaryUpdates[k] = &cp
			}
		}
	}
	for i := range cands {
		c := &cands[i]
		k := itemLaneKey(c.ID, c.Bucket)
		pk, absorbed := absorbedInto[k]
		if !absorbed {
			continue
		}
		if p, ok := primaryUpdates[pk]; ok {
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
		k := itemLaneKey(c.ID, c.Bucket)
		if reason, dropped := droppedReason[k]; dropped {
			if !tracedDrop[c.ID] {
				tracedDrop[c.ID] = true
				exReason := reason
				if reason == exitline.DropOverBudget {
					exReason = ExitReasonLineOverBudget
				}
				recordPre(entry.ExitTraceItem{
					ID:            c.ID,
					Kind:          c.TraceKind,
					Text:          tracePreview(c.Text),
					Disposition:   entry.ExitDispExcluded,
					ExcludeReason: exReason,
				})
			}
			continue
		}
		if _, absorbed := absorbedInto[k]; absorbed {
			continue
		}
		text, ok := emittedText[k]
		if !ok || text == "" {
			continue
		}
		if up, exists := primaryUpdates[k]; exists {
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
		if ident, exists := emittedIdentity[k]; exists {
			if ident.Tier == exitline.IdentityHard {
				c.Hard = true
			} else if ident.Tier == exitline.IdentityGuardrail {
				c.GuardrailExempt = true
			}
		}
		c.Text = text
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
