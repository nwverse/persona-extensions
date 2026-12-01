package ledger

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

//go:embed map.md
var mapPrompt string

//go:embed map.schema.json
var mapSchema []byte

// MapPromptVersion identifies the ledger mapping prompt version.
const MapPromptVersion = "ledger_map/1"

const (
	defaultMapMaxCandidates = 120
	defaultMapBatchSize     = 15
	defaultMapMaxTokens     = 12000
	defaultMapExistingCap   = 80
	compactMaxRunes         = 65
)

// errUnreadableMapAnswer marks a model reply whose JSON cannot be parsed (for example,
// truncated output on an oversized batch), distinct from transport, refusal, or
// cancellation errors so Map can split batches or fall back deterministically.
var errUnreadableMapAnswer = errors.New("ledger_map: answer not readable")

// MapOptions configures a weekly or initial bootstrap ledger.Map pass.
type MapOptions struct {
	Model           model.Model // nil runs deterministic offline mapping and compaction
	Tier            model.Tier  // defaults to model.Medium
	Lang            string      // defaults to "zh-Hans"
	Now             func() time.Time
	AsOfDay         string // YYYY-MM-DD; defaults to now UTC date
	MaxCandidates   int    // defaults to 120
	BatchSize       int    // defaults to 15
	MaxTokens       int    // defaults to 12000
	Force           bool   // ignore MappedSig unchanged check
	ReadOnlyEntries bool   // when true, never mutate st.Entries[*].LedgerRef; return updates in MapResult.LinkedRefs only
	Logf            func(format string, args ...any)
}

// MapResult summarizes one ledger.Map pass.
type MapResult struct {
	Candidates         int
	Attached           int
	Created            int
	Merged             int
	Compacted          int
	Skipped            int
	ScriptContaminated int
	Calls              int
	SkippedUnchanged   bool
	Proposals          []RuleProposal
	LinkedRefs         map[string]string // entry ID -> LedgerRule ID to sync back under store lock
}

type (
	mapExistingRule struct {
		ID          string `json:"id"`
		Kind        string `json:"kind"`
		Scope       string `json:"scope"`
		Polarity    string `json:"polarity,omitempty"`
		Text        string `json:"text"`
		CompactText string `json:"compact_text,omitempty"`
		Exception   string `json:"exception,omitempty"`
		UserEdited  bool   `json:"user_edited,omitempty"`
	}
	mapCandidateEntry struct {
		ID          string   `json:"id"`
		Facet       string   `json:"facet"`
		Type        string   `json:"type,omitempty"`
		Text        string   `json:"text"`
		Situation   string   `json:"situation,omitempty"`
		Choice      string   `json:"choice,omitempty"`
		Rejected    string   `json:"rejected,omitempty"`
		Exception   string   `json:"exception,omitempty"`
		IsViolation bool     `json:"is_violation,omitempty"`
		Origin      string   `json:"origin,omitempty"`
		Quotes      []string `json:"quotes,omitempty"`
	}
	mapInput struct {
		Language   string              `json:"language"`
		Existing   []mapExistingRule   `json:"existing"`
		Candidates []mapCandidateEntry `json:"candidates"`
	}
	mapAssignment struct {
		EntryID     string `json:"entry_id"`
		Action      string `json:"action"` // attach | new | skip
		RuleID      string `json:"rule_id,omitempty"`
		Rel         string `json:"rel,omitempty"`
		Kind        string `json:"kind,omitempty"`
		Scope       string `json:"scope,omitempty"`
		Polarity    string `json:"polarity,omitempty"`
		Text        string `json:"text,omitempty"`
		CompactText string `json:"compact_text,omitempty"`
		Exception   string `json:"exception,omitempty"`
		Poles       []Pole `json:"poles,omitempty"`
	}
	mapMerge struct {
		KeepID      string   `json:"keep_id"`
		DropIDs     []string `json:"drop_ids"`
		Text        string   `json:"text,omitempty"`
		CompactText string   `json:"compact_text,omitempty"`
		Exception   string   `json:"exception,omitempty"`
		Poles       []Pole   `json:"poles,omitempty"`
		Reason      string   `json:"reason"`
	}
	mapCompact struct {
		RuleID      string `json:"rule_id"`
		CompactText string `json:"compact_text"`
	}
	mapOutput struct {
		Mappings []mapAssignment `json:"mappings"`
		Merges   []mapMerge      `json:"merges"`
		Compacts []mapCompact    `json:"compacts"`
	}
)

// Map builds or refreshes the stateful rule ledger from unmapped high-stability L0 entries
// (interaction rules, guardrails, cognitive patterns, and corroborated S6 clues), merges
// semantically overlapping rules, and generates curated CompactText for resident compilation.
// When opt.Model is nil, Map runs a deterministic offline pass with zero LLM calls.
func Map(ctx context.Context, st *store.State, s *State, opt MapOptions) (*MapResult, error) {
	res := &MapResult{}
	if s == nil {
		return res, errors.New("ledger map: nil state")
	}
	s.init()
	now := time.Now
	if opt.Now != nil {
		now = opt.Now
	}
	asOf := strings.TrimSpace(opt.AsOfDay)
	if asOf == "" {
		asOf = now().UTC().Format("2006-01-02")
	}
	lang := strings.TrimSpace(opt.Lang)
	if lang == "" {
		lang = "zh-Hans"
	}
	maxCands := opt.MaxCandidates
	if maxCands <= 0 {
		maxCands = defaultMapMaxCandidates
	}
	batchSize := opt.BatchSize
	if batchSize <= 0 {
		batchSize = defaultMapBatchSize
	}
	maxTok := opt.MaxTokens
	if maxTok <= 0 {
		maxTok = defaultMapMaxTokens
	}
	tier := opt.Tier
	if tier == "" {
		tier = model.Medium
	}

	cands := mapCandidates(st, s, maxCands)
	res.Candidates = len(cands)
	needsCompact := hasRulesNeedingCompact(s)
	sig := mapSignature(cands, s)
	if !opt.Force && len(cands) == 0 && !needsCompact {
		res.SkippedUnchanged = true
		return res, nil
	}
	if !opt.Force && s.MappedSig != "" && s.MappedSig == sig && !needsCompact {
		res.SkippedUnchanged = true
		return res, nil
	}

	recordLink := func(e *entry.Entry, ruleID string) {
		if e == nil || ruleID == "" {
			return
		}
		if res.LinkedRefs == nil {
			res.LinkedRefs = map[string]string{}
		}
		res.LinkedRefs[e.ID] = ruleID
		if !opt.ReadOnlyEntries {
			e.LedgerRef = ruleID
		}
	}

	accountDeterministic := func(e *entry.Entry) {
		if e == nil {
			return
		}
		ar := AccountFromEntryWith(s, st, e, "", asOf)
		if ar.RuleID != "" {
			recordLink(e, ar.RuleID)
		}
		if ar.Created {
			res.Created++
		} else if ar.Matched {
			res.Attached++
		}
		res.Proposals = append(res.Proposals, ar.Proposals...)
	}

	// Deterministic offline fallback when no model is supplied.
	if opt.Model == nil {
		for _, e := range cands {
			accountDeterministic(e)
		}
		res.Compacted += ensureDeterministicCompacts(s)
		finalizeMapState(st, s, sig, asOf, res)
		return res, nil
	}

	// Model-assisted mapping & curation in bounded batches with adaptive halving
	// and deterministic single-entry fallback when a reply is truncated or unreadable.
	var processBatch func(batch []*entry.Entry) error
	processBatch = func(batch []*entry.Entry) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		byID := map[string]*entry.Entry{}
		in := mapInput{Language: lang}
		for _, r := range s.Sorted(func(r *LedgerRule) bool {
			return r.MergedInto == "" && r.Status.Live()
		}) {
			if len(in.Existing) >= defaultMapExistingCap {
				break
			}
			in.Existing = append(in.Existing, mapExistingRule{
				ID:          r.ID,
				Kind:        string(r.Kind),
				Scope:       r.Scope,
				Polarity:    r.Polarity,
				Text:        clipRunes(r.Text, 180),
				CompactText: clipRunes(r.CompactText, 100),
				Exception:   clipRunes(r.Exception, 100),
				UserEdited:  r.UserEdited,
			})
		}
		for _, e := range batch {
			byID[e.ID] = e
			isViol := e.Facet == entry.Interaction && (strings.EqualFold(e.Type, "correction") || strings.TrimSpace(e.Rejected) != "")
			in.Candidates = append(in.Candidates, mapCandidateEntry{
				ID:          e.ID,
				Facet:       string(e.Facet),
				Type:        e.Type,
				Text:        clipRunes(e.Shown(), 180),
				Situation:   clipRunes(e.Situation, 80),
				Choice:      clipRunes(e.Choice, 80),
				Rejected:    clipRunes(e.Rejected, 60),
				Exception:   clipRunes(e.Exception, 80),
				IsViolation: isViol,
				Origin:      string(e.Origin),
				Quotes:      entryQuotes(st, e, 2),
			})
		}

		out, contaminated, err := callMapWithPurityGuard(ctx, opt.Model, tier, lang, in, maxTok, res)
		res.ScriptContaminated += contaminated
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				if errors.Is(err, ctxErr) {
					return err
				}
				return ctxErr
			}
			if errors.Is(err, model.ErrRefused) {
				if opt.Logf != nil {
					opt.Logf("ledger map: model declined batch of %d candidates", len(batch))
				}
				return nil
			}
			if errors.Is(err, errUnreadableMapAnswer) {
				if len(batch) > 1 {
					mid := len(batch) / 2
					if opt.Logf != nil {
						opt.Logf("ledger map: unreadable JSON for batch of %d, splitting into %d + %d (%v)", len(batch), mid, len(batch)-mid, err)
					}
					if err := processBatch(batch[:mid]); err != nil {
						return err
					}
					return processBatch(batch[mid:])
				}
				if len(batch) == 1 {
					if opt.Logf != nil {
						opt.Logf("ledger map: unreadable JSON for single candidate %s, falling back to deterministic accounting (%v)", batch[0].ID, err)
					}
					accountDeterministic(batch[0])
					return nil
				}
				if opt.Logf != nil {
					opt.Logf("ledger map: unreadable JSON for compact-only batch, falling back to deterministic compacts (%v)", err)
				}
				return nil
			}
			return err
		}

		// Apply mappings (never trusting LLM counts; all counts come from Record()).
		handled := map[string]bool{}
		for _, m := range out.Mappings {
			e := byID[m.EntryID]
			if e == nil || handled[e.ID] {
				continue
			}
			handled[e.ID] = true
			switch m.Action {
			case "skip":
				res.Skipped++
			case "attach":
				rel := NormalizeRel(m.Rel)
				if r := s.Resolve(m.RuleID); r != nil && r.Status != StatusRetired {
					probe := *e
					probe.LedgerRef = r.ID
					ar := AccountFromEntryWith(s, st, &probe, rel, asOf)
					targetID := r.ID
					if ar.RuleID != "" {
						targetID = ar.RuleID
					}
					recordLink(e, targetID)
					res.Attached++
					res.Proposals = append(res.Proposals, ar.Proposals...)
				} else {
					res.Skipped++
				}
			case "new":
				text := cleanModelText(m.Text, e.Shown(), lang, &res.ScriptContaminated)
				compact := cleanModelText(m.CompactText, "", lang, &res.ScriptContaminated)
				kind, ok := ParseRuleKind(m.Kind)
				if !ok {
					kind = RuleKindOfEntry(e)
				}
				scope := normalizeScope(m.Scope)
				if m.Scope == "" {
					scope = entryScopeString(e)
				}
				ev := buildEventFromEntry(st, e, kind, scope, NormalizePolarity(m.Polarity), text, compact, m.Exception, NormalizeRel(m.Rel))
				ar := Record(s, ev, asOf)
				if ar.RuleID != "" {
					recordLink(e, ar.RuleID)
					if r := s.Rules[ar.RuleID]; r != nil && len(m.Poles) == 2 && !r.UserEdited {
						r.Poles = cleanPoles(m.Poles)
					}
				}
				if ar.Created {
					res.Created++
				} else if ar.Matched {
					res.Attached++
				}
				res.Proposals = append(res.Proposals, ar.Proposals...)
			}
		}

		// Apply semantic merges (preserving all EvidenceIDs, violations, and T0 UserEdited locks).
		for _, mg := range out.Merges {
			if mg.KeepID == "" || len(mg.DropIDs) == 0 {
				continue
			}
			keep := s.Resolve(mg.KeepID)
			if keep == nil || keep.Status == StatusRetired {
				continue
			}
			mergedText := cleanModelText(mg.Text, "", lang, &res.ScriptContaminated)
			compactText := cleanModelText(mg.CompactText, "", lang, &res.ScriptContaminated)
			before := countRetired(s)
			if err := s.MergeRules(keep.ID, mg.DropIDs, mergedText, compactText, mg.Exception, mg.Poles, asOf); err == nil {
				res.Merged += countRetired(s) - before
			}
		}

		// Apply curated compact text updates (never overwriting T0 UserEdited rules).
		for _, cp := range out.Compacts {
			r := s.Resolve(cp.RuleID)
			if r == nil || r.Status == StatusRetired || r.UserEdited {
				continue
			}
			ct := cleanModelText(cp.CompactText, "", lang, &res.ScriptContaminated)
			if ct == "" {
				continue
			}
			r.CompactText = clipRunes(ct, compactMaxRunes+15)
			res.Compacted++
		}
		return nil
	}

	batches := chunkEntries(cands, batchSize)
	if len(batches) == 0 && needsCompact {
		// One compact/merge-only pass over existing rules.
		batches = [][]*entry.Entry{nil}
	}
	for _, batch := range batches {
		if err := processBatch(batch); err != nil {
			return res, err
		}
	}

	// Deterministic fallback compact text for any active/hard non-UserEdited rule still missing CompactText.
	res.Compacted += ensureDeterministicCompacts(s)
	finalizeMapState(st, s, sig, asOf, res)
	return res, nil
}

func finalizeMapState(st *store.State, s *State, sig, asOf string, res *MapResult) {
	RecomputeRecentViolations(s, asOf)
	var activeDays []string
	if st != nil {
		activeDays = st.ActiveDays
	}
	for _, r := range s.Sorted(func(r *LedgerRule) bool { return r.MergedInto == "" && r.Active() }) {
		if _, prop := EvaluateCounters(r, activeDays, asOf); prop != nil {
			res.Proposals = append(res.Proposals, *prop)
		}
	}
	s.MappedSig = sig
	s.MappedAt = asOf
	s.UpdatedAt = asOf
}

func mapCandidates(st *store.State, s *State, maxCands int) []*entry.Entry {
	if st == nil {
		return nil
	}
	alreadyMapped := map[string]bool{}
	for _, r := range s.Rules {
		if r == nil || r.Status == StatusRetired {
			continue
		}
		for _, eid := range r.EvidenceIDs {
			alreadyMapped[eid] = true
		}
		for _, vid := range r.ViolationIDs {
			alreadyMapped[vid] = true
		}
		for _, cid := range r.CounterIDs {
			alreadyMapped[cid] = true
		}
	}
	s6Eligible := map[string]bool{}
	for _, e := range CorroboratedS6Candidates(st) {
		s6Eligible[e.ID] = true
	}

	var out []*entry.Entry
	for _, e := range st.Entries {
		if e == nil || !e.Live() || alreadyMapped[e.ID] {
			continue
		}
		if entry.IsEphemeral(e) {
			continue
		}
		if entry.IsAssistantNote(e.Origin) && !s6Eligible[e.ID] {
			continue
		}
		if !isLedgerEligibleEntry(e) {
			continue
		}
		if !entry.IsGuardrailExempt(e) && (entry.IsOpsRunbookEntry(e) || entry.ClassifyOpsRunbook(e)) {
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		ao, bo := entry.IsTrueUserOwned(a), entry.IsTrueUserOwned(b)
		if ao != bo {
			return ao
		}
		if sa, sb := entry.Score(a), entry.Score(b); sa != sb {
			return sa > sb
		}
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		return a.ID < b.ID
	})
	if len(out) > maxCands {
		out = out[:maxCands]
	}
	return out
}

func isLedgerEligibleEntry(e *entry.Entry) bool {
	if e == nil {
		return false
	}
	if entry.IsGuardrailExempt(e) {
		return true
	}
	if e.Facet == entry.Interaction && e.Predicate == "" {
		return true
	}
	t := strings.ToLower(strings.TrimSpace(e.Type))
	switch t {
	case "guardrail", "boundary", "anti_misread", "cognitive_pattern", "communication_pattern":
		return true
	}
	return false
}

func hasRulesNeedingCompact(s *State) bool {
	for _, r := range s.Rules {
		if r == nil || r.MergedInto != "" || !r.Status.StandingEligible() || r.UserEdited {
			continue
		}
		if strings.TrimSpace(r.CompactText) == "" {
			return true
		}
	}
	return false
}

func mapSignature(cands []*entry.Entry, s *State) string {
	h := sha256.New()
	for _, e := range cands {
		fmt.Fprintf(h, "c:%s@%s\n", e.ID, e.Updated)
	}
	for _, r := range s.Sorted(func(r *LedgerRule) bool { return r.MergedInto == "" && r.Status.Live() }) {
		fmt.Fprintf(h, "r:%s|%s|%s|%d|%d\n", r.ID, r.Status, r.CompactText, r.EvidenceCount, r.ViolationCount)
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func callMapWithPurityGuard(ctx context.Context, m model.Model, tier model.Tier, lang string, in mapInput, maxTok int, res *MapResult) (mapOutput, int, error) {
	body, _ := json.Marshal(in)
	var out mapOutput
	contaminated := 0
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return mapOutput{}, contaminated, err
		}
		sys := mapPrompt
		if attempt == 1 {
			sys += "\n\nCRITICAL RETRY: Your previous answer contained foreign script contamination. Write strictly in " + lang + " with zero stray Cyrillic, Arabic, Thai, Hangul, or other unexpected scripts."
		}
		resp, err := m.Complete(ctx, model.Request{
			Step:      "ledger_map",
			Tier:      tier,
			System:    sys,
			User:      string(body),
			MaxTokens: maxTok,
			Schema:    mapSchema,
		})
		res.Calls++
		if err != nil {
			return mapOutput{}, contaminated, err
		}
		out = mapOutput{}
		if err := json.Unmarshal([]byte(extractJSON(resp.Text)), &out); err != nil {
			return mapOutput{}, contaminated, fmt.Errorf("%w: %w", errUnreadableMapAnswer, err)
		}
		if !outputHasScriptContamination(out, lang) {
			return out, contaminated, nil
		}
		contaminated++
	}
	return out, contaminated, nil
}

func outputHasScriptContamination(out mapOutput, lang string) bool {
	for _, m := range out.Mappings {
		if norm.HasScriptContamination(m.Text, lang) || norm.HasScriptContamination(m.CompactText, lang) {
			return true
		}
	}
	for _, mg := range out.Merges {
		if norm.HasScriptContamination(mg.Text, lang) || norm.HasScriptContamination(mg.CompactText, lang) {
			return true
		}
	}
	for _, cp := range out.Compacts {
		if norm.HasScriptContamination(cp.CompactText, lang) {
			return true
		}
	}
	return false
}

func cleanModelText(candidate, fallback, lang string, contaminated *int) string {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return strings.TrimSpace(fallback)
	}
	if norm.HasScriptContamination(candidate, lang) {
		if contaminated != nil {
			*contaminated++
		}
		return strings.TrimSpace(fallback)
	}
	return candidate
}

func ensureDeterministicCompacts(s *State) int {
	n := 0
	for _, r := range s.Sorted(func(r *LedgerRule) bool {
		return r.MergedInto == "" && r.Status.StandingEligible() && !r.UserEdited && strings.TrimSpace(r.CompactText) == ""
	}) {
		if poles := compactPolesText(r.Poles); poles != "" {
			r.CompactText = poles
		} else {
			r.CompactText = clipRunes(strings.TrimSpace(r.Text), compactMaxRunes)
		}
		if r.CompactText != "" {
			n++
		}
	}
	return n
}

func buildEventFromEntry(st *store.State, e *entry.Entry, kind RuleKind, scope, polarity, text, compact, exception, rel string) ObservationEvent {
	origin := OriginExtracted
	userConfirmed := entry.IsTrueUserOwned(e)
	switch {
	case e.Origin == entry.SelfReport || e.Origin == entry.FromOnboarding:
		origin = OriginUserAuthored
		userConfirmed = true
	case e.Origin == entry.Seed:
		if strings.EqualFold(strings.TrimSpace(e.TrustLevel), entry.SeedTrustHypothesis) {
			origin = OriginSeedHypothesis
			userConfirmed = false
		} else {
			origin = OriginSeedConfirmed
			userConfirmed = true
		}
	case entry.IsAssistantNote(e.Origin):
		origin = OriginCorroboratedClue
		userConfirmed = false
	}
	day := e.Last
	scene := ""
	quote := ""
	for i := len(e.Evidence) - 1; i >= 0; i-- {
		ev := e.Evidence[i]
		if day == "" && ev.Day != "" {
			day = ev.Day
		}
		if quote == "" {
			if q := st.QuoteOf(ev); strings.TrimSpace(q) != "" {
				quote = q
			}
		}
		if scene == "" && ev.Ref != "" {
			scene = ev.Ref
		}
	}
	if exception == "" {
		exception = e.Exception
	}
	isViolation := e.Facet == entry.Interaction &&
		(strings.EqualFold(e.Type, "correction") || strings.TrimSpace(e.Rejected) != "")
	return ObservationEvent{
		EntryID:         e.ID,
		LedgerRef:       e.LedgerRef,
		Rel:             rel,
		Kind:            kind,
		Scope:           scope,
		Polarity:        polarity,
		Text:            text,
		CompactText:     compact,
		Exception:       exception,
		Day:             day,
		Scene:           scene,
		Quote:           quote,
		Origin:          origin,
		Hard:            (e.Seed != nil && e.Seed.Hard && origin == OriginSeedConfirmed) || e.Pinned,
		GuardrailExempt: entry.IsGuardrailExempt(e) || kind == KindGuardrail,
		Categories:      e.Cats(),
		OriginSpace:     e.OriginSpace,
		IsViolation:     isViolation,
		UserConfirmed:   userConfirmed,
	}
}

func entryQuotes(st *store.State, e *entry.Entry, limit int) []string {
	var out []string
	for _, ev := range e.Evidence {
		q := strings.TrimSpace(st.QuoteOf(ev))
		if q != "" && !ev.Reported && !slices.Contains(out, q) {
			out = append(out, clipRunes(q, 100))
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}

func chunkEntries(es []*entry.Entry, size int) [][]*entry.Entry {
	if len(es) == 0 {
		return nil
	}
	var out [][]*entry.Entry
	for i := 0; i < len(es); i += size {
		out = append(out, es[i:min(i+size, len(es))])
	}
	return out
}

func countRetired(s *State) int {
	n := 0
	for _, r := range s.Rules {
		if r != nil && r.Status == StatusRetired {
			n++
		}
	}
	return n
}

func extractJSON(t string) string {
	i, j := strings.Index(t, "{"), strings.LastIndex(t, "}")
	if i < 0 || j < i {
		return t
	}
	return t[i : j+1]
}
