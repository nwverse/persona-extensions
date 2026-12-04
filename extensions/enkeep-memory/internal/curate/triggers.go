package curate

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

//go:embed triggers.md
var triggerCompilePrompt string

//go:embed triggers.schema.json
var triggerCompileSchema []byte

// TriggerCompilePromptVersion identifies the trigger-compiler prompt revision.
const TriggerCompilePromptVersion = "triggers/2"

// TriggerCompilePrompt returns the embedded system prompt used by RuleTriggerCompiler.
func TriggerCompilePrompt() string { return triggerCompilePrompt }

// Budgeted DNF compiler hard bounds (Opus v0.8 final §2.3, §6.2, §7.2 P0-1/P0-2/P0-3).
const (
	DefaultTriggerMaxPopulation    = 400   // P0-1: N <= 400
	DefaultTriggerMaxFacetShare    = 0.40  // P0-1 & §6.2: absolute per-facet hard cap floor(0.40 * maxPop) = 160
	DefaultTriggerGuardrailReserve = 40    // §6.2: dedicated [界] quota (at least 1 reserved)
	DefaultTriggerMaxRuleRate      = 0.005 // P0-3: p̂_i <= 0.5%
	DefaultTriggerMaxTotalRate     = 2.5   // P0-3: Σ p̂_i <= 2.5 rules/turn
	DefaultTriggerBatchSize        = 25
	DefaultTriggerMaxTokens        = 8192

	TriggerBucketGuardrail = "guardrail"
	TriggerOwnerLedger     = "ledger"
	TriggerOwnerEntry      = "entry"

	// Candidate admission priority tiers:
	// explicit corrections/violations > hard/user-confirmed constraints > explicit behavioral rules.
	triggerAdmitNone         = 0
	triggerAdmitExplicitRule = 1
	triggerAdmitExplicitHard = 2
	triggerAdmitCorrection   = 3
)

var behavioralTriggerFacets = []string{
	string(entry.Interaction),
	string(entry.Tools),
	string(entry.Judgement),
	string(entry.Workflow),
}

// TriggerCompileOptions configures RuleTriggerCompiler (shared identically by incremental runs and backfill-triggers CLI).
type TriggerCompileOptions struct {
	Model            model.Model                  // nil or DetOnly=true -> 0 model calls (det_fallback only)
	Tier             model.Tier                   // defaults to model.Small
	DetOnly          bool                         // force 0 model calls; use det_fallback only
	DryRun           bool                         // compute & report without mutating st/ls
	AsOfDay          string                       // optional cutoff YYYY-MM-DD (strictly < AsOfDay); empty = live
	StandingIDs      map[string]bool              // optional precomputed standing IDs; if nil and ComputeStanding=true, derived via memsrc
	ComputeStanding  bool                         // when true and StandingIDs==nil, derive standing IDs from st+ls
	ResidentBytes    int                          // standing room when ComputeStanding=true (default 4096)
	LedgerPolicy     *ledger.Policy               // ledger policy when ComputeStanding=true (default ledger.DefaultPolicy())
	CorpusTurns      []string                     // optional pre-extracted historical turns; if nil, extracted from st (< AsOfDay)
	MaxPopulation    int                          // default 400
	MaxFacetShare    float64                      // default 0.40
	GuardrailReserve int                          // default 40 (at least 1 reserved whenever guardrails exist)
	MaxRuleRate      float64                      // default 0.005 (0.5%)
	MaxTotalRate     float64                      // default 2.5
	BatchSize        int                          // default 25
	ForceRecompile   bool                         // bypass Basis cache (still preserves Source=="user")
	MutateEntry      func(id string) *entry.Entry // optional CoW entry mutation hook
	Logf             func(format string, args ...any)
}

// CompiledTriggerRule carries one compiled rule's trigger result and privacy-safe metadata
// (zero raw quotes; directly consumable by hardeval trigger-boundary and backfill-triggers).
type CompiledTriggerRule struct {
	RuleID    string                 `json:"rule_id"`
	Owner     string                 `json:"owner"` // "ledger" | "entry"
	Bucket    string                 `json:"bucket"`
	Facet     string                 `json:"facet"`
	FirstSeen string                 `json:"first_seen,omitempty"`
	Rank      int                    `json:"rank,omitempty"`
	TextBytes int                    `json:"text_bytes,omitempty"`
	Spec      *entry.TriggerSpec     `json:"spec,omitempty"`
	Wire      *entry.WireTriggerSpec `json:"wire,omitempty"`
}

// TriggerCompileReport is the privacy-safe audit report returned by CompileRuleTriggers.
// It never emits raw user quotes, private project names, or rule bodies.
type TriggerCompileReport struct {
	AsOfDay                   string                `json:"as_of_day,omitempty"`
	DetOnly                   bool                  `json:"det_only"`
	DryRun                    bool                  `json:"dry_run"`
	CorpusTurnsCount          int                   `json:"corpus_turns_count"`
	StandingExcludedCount     int                   `json:"standing_excluded_count"`
	LedgerOwnedEntriesSkipped int                   `json:"ledger_owned_entries_skipped"`
	EligibleBeforeCap         int                   `json:"eligible_before_cap"`
	PerFacetCap               int                   `json:"per_facet_cap,omitempty"`
	AdmittedTotal             int                   `json:"admitted_total"`
	AdmittedBehavioralTotal   int                   `json:"admitted_behavioral_total"`
	AdmittedByFacet           map[string]int        `json:"admitted_by_facet"`
	AdmittedGuardrails        int                   `json:"admitted_guardrails"`
	AdmittedMaxFacetShare     float64               `json:"admitted_max_facet_share"`
	ActiveTotal               int                   `json:"active_total"`
	ActiveBehavioralTotal     int                   `json:"active_behavioral_total"`
	ActiveByFacet             map[string]int        `json:"active_by_facet"`
	ActiveGuardrails          int                   `json:"active_guardrails"`
	ActiveMaxFacetShare       float64               `json:"active_max_facet_share"`
	CacheHits                 int                   `json:"cache_hits"`
	CompiledModel             int                   `json:"compiled_model"`
	CompiledDetFallback       int                   `json:"compiled_det_fallback"`
	ModelUpgrades             int                   `json:"model_upgrades"`
	UserPreserved             int                   `json:"user_preserved"`
	TightenedCount            int                   `json:"tightened_count"`
	DemotedRateCount          int                   `json:"demoted_rate_count"`
	DemotedBudgetCount        int                   `json:"demoted_budget_count"`
	DemotedNoTermsCount       int                   `json:"demoted_no_terms_count"`
	DemotedFacetBalanceCount  int                   `json:"demoted_facet_balance_count"`
	DetFallbackMomentWordHits int                   `json:"det_fallback_moment_word_hits"`
	ModelCalls                int                   `json:"model_calls"`
	MaxRuleEstRate            float64               `json:"max_rule_est_rate"`
	MedianRuleEstRate         float64               `json:"median_rule_est_rate"`
	SumEstRate                float64               `json:"sum_est_rate"`
	PersistedUpdates          int                   `json:"persisted_updates"`
	StaleEntryTriggersCleared int                   `json:"stale_entry_triggers_cleared"`
	Compiled                  []CompiledTriggerRule `json:"-"`
}

// triggerContextIndex caches strictly pre-cutoff local user turns and corrections for O(1) lookup.
type triggerContextIndex struct {
	cutoffDay      string
	corrByEntry    map[string][]entry.Correction
	turnsBySession map[string][]sessionUserTurn
	corpusTurns    []string // lowercased deduplicated user turns strictly < cutoffDay
}

type sessionUserTurn struct {
	N     int
	Seq   int
	Quote string
}

func triggerDayPrefix(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= 10 && s[4] == '-' && s[7] == '-' {
		return s[:10]
	}
	return ""
}

func buildTriggerContextIndex(st *store.State, cutoffDay string) *triggerContextIndex {
	idx := &triggerContextIndex{
		cutoffDay:      triggerDayPrefix(cutoffDay),
		corrByEntry:    map[string][]entry.Correction{},
		turnsBySession: map[string][]sessionUserTurn{},
	}
	if st == nil {
		return idx
	}
	for _, c := range st.Corrections {
		if c.Source == entry.SrcMemory {
			continue
		}
		if len(c.Verdicts) > 0 && c.Verdicts[len(c.Verdicts)-1].Mark == "wrong" {
			continue
		}
		d := triggerDayPrefix(c.Day)
		if d == "" {
			d = triggerDayPrefix(c.At)
		}
		if idx.cutoffDay != "" && d != "" && d >= idx.cutoffDay {
			continue
		}
		if eid := strings.TrimSpace(c.Entry); eid != "" {
			idx.corrByEntry[eid] = append(idx.corrByEntry[eid], c)
		}
	}

	seenCorpus := map[string]bool{}
	seenSess := map[string]bool{}
	ids := make([]string, 0, len(st.Entries))
	for id := range st.Entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		e := st.Entries[id]
		if e == nil {
			continue
		}
		for _, ev := range e.Evidence {
			if ev.Reported || ev.Source == entry.SrcMemory {
				continue
			}
			if ev.Who != "" && ev.Who != entry.WhoSelf {
				continue
			}
			d := triggerDayPrefix(ev.Day)
			if idx.cutoffDay != "" && d != "" && d >= idx.cutoffDay {
				continue
			}
			q := strings.TrimSpace(st.QuoteOf(ev))
			if q == "" {
				continue
			}
			nq := norm.Q(q)
			if nq != "" {
				ck := d + "\x00" + nq
				if !seenCorpus[ck] {
					seenCorpus[ck] = true
					idx.corpusTurns = append(idx.corpusTurns, strings.ToLower(q))
				}
			}
			if ref := strings.TrimSpace(ev.Ref); ref != "" && d != "" {
				sk := ref + "\x00" + d
				dedup := fmt.Sprintf("%s\x00%d\x00%d\x00%s", sk, ev.N, ev.Seq, nq)
				if !seenSess[dedup] {
					seenSess[dedup] = true
					idx.turnsBySession[sk] = append(idx.turnsBySession[sk], sessionUserTurn{
						N:     ev.N,
						Seq:   ev.Seq,
						Quote: q,
					})
				}
			}
		}
	}
	for sk := range idx.turnsBySession {
		turns := idx.turnsBySession[sk]
		sort.Slice(turns, func(i, j int) bool {
			if turns[i].N != turns[j].N {
				return turns[i].N < turns[j].N
			}
			if turns[i].Seq != turns[j].Seq {
				return turns[i].Seq < turns[j].Seq
			}
			return turns[i].Quote < turns[j].Quote
		})
		idx.turnsBySession[sk] = turns
	}
	return idx
}

// findPrecedingUserTurn returns the immediately preceding distinct user turn in the same session/day
// before (n, seq), capturing "the user turn right before the correction happened" (Opus §2.3 #2).
func (idx *triggerContextIndex) findPrecedingUserTurn(ref, day string, n, seq int, currentQuote string) string {
	if idx == nil || ref == "" || day == "" {
		return ""
	}
	turns := idx.turnsBySession[ref+"\x00"+day]
	if len(turns) == 0 {
		return ""
	}
	curNorm := norm.Q(currentQuote)
	best := ""
	for _, t := range turns {
		before := false
		if n > 0 && t.N > 0 {
			before = t.N < n
		} else if seq > 0 && t.Seq > 0 {
			before = t.Seq < seq
		}
		if !before {
			continue
		}
		if curNorm != "" && norm.Q(t.Quote) == curNorm {
			continue
		}
		best = t.Quote
	}
	return best
}

// explicitExceptionRe detects user-stated explicit exception markers in verbatim user quotes (P0-2).
var (
	explicitExceptionZHRe = regexp.MustCompile(`(?:除非|例外|除了|除外|但如果|不过如果|仅当|只要不是|只有.{1,16}才)`)
	explicitExceptionENRe = regexp.MustCompile(`(?i)\b(?:unless|except\s+(?:when|for|if)|only\s+if|not\s+when|other\s+than|apart\s+from)\b`)
)

// extractExplicitExceptionClauses returns explicit exception clauses spoken directly in rawQuote.
// Returns nil when rawQuote contains no explicit exception phrasing.
func extractExplicitExceptionClauses(rawQuote string) []string {
	q := strings.TrimSpace(rawQuote)
	if q == "" {
		return nil
	}
	if !explicitExceptionZHRe.MatchString(q) && !explicitExceptionENRe.MatchString(q) {
		return nil
	}
	// Split on sentence boundaries while keeping the exception-bearing clause intact.
	parts := strings.FieldsFunc(q, func(r rune) bool {
		return r == '。' || r == '！' || r == '？' || r == '\n' || r == '!' || r == '?'
	})
	var out []string
	seen := map[string]bool{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if idx := explicitExceptionZHRe.FindStringIndex(p); idx != nil {
			cl := strings.TrimSpace(p[idx[0]:])
			if cl != "" && !seen[cl] {
				seen[cl] = true
				out = append(out, cl)
			}
			continue
		}
		if idx := explicitExceptionENRe.FindStringIndex(p); idx != nil {
			cl := strings.TrimSpace(p[idx[0]:])
			if cl != "" && !seen[cl] {
				seen[cl] = true
				out = append(out, cl)
			}
		}
	}
	return out
}

// exceptionCorroboratedByUserQuotes reports whether a curator-recorded exception string is directly
// corroborated by at least one user-stated explicit exception quote (preventing curator-inferred
// Exception strings from becoming Anti triggers under Opus P0-2).
func exceptionCorroboratedByUserQuotes(exc string, explicitQuoteClauses []string) bool {
	exc = strings.TrimSpace(exc)
	if exc == "" || len(explicitQuoteClauses) == 0 {
		return false
	}
	anchors := extractCandidatePhrasesFromText(exc, true)
	if len(anchors) == 0 {
		return false
	}
	for _, cl := range explicitQuoteClauses {
		clLow := strings.ToLower(cl)
		for _, a := range anchors {
			if entry.TriggerTermMatches(clLow, a) {
				return true
			}
		}
	}
	return false
}

// datedTriggerQuote represents one pre-cutoff trigger-context excerpt tagged with its chronological
// timestamp so Basis always anchors to the earliest MaxTriggerBasisAnchorQuotes (K=3) unique excerpts.
type datedTriggerQuote struct {
	Day   string
	N     int
	Seq   int
	Kind  int // 0=correction prior/violation, 1=preceding user turn, 2=correction quote, 3=general self quote
	Quote string
}

// selectBoundedAnchorQuotes sorts items chronologically ascending (empty days last), anchors to the
// earliest chronological day d0 (so rules born with 1-2 quotes before T do not falsely drift when later-day
// recurrences arrive), and returns at most limit (K=3) unique anchor quotes from d0 in chronological order.
func selectBoundedAnchorQuotes(items []datedTriggerQuote, limit int) []string {
	if len(items) == 0 {
		return nil
	}
	cp := slices.Clone(items)
	sortKeyDay := func(d string) string {
		if d == "" {
			return "9999-99-99"
		}
		return d
	}
	slices.SortStableFunc(cp, func(a, b datedTriggerQuote) int {
		if c := strings.Compare(sortKeyDay(a.Day), sortKeyDay(b.Day)); c != 0 {
			return c
		}
		if c := cmp.Compare(a.N, b.N); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Seq, b.Seq); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		return strings.Compare(a.Quote, b.Quote)
	})
	anchorDay := sortKeyDay(cp[0].Day)
	seen := map[string]bool{}
	var out []string
	for _, it := range cp {
		if sortKeyDay(it.Day) != anchorDay {
			break
		}
		q := strings.TrimSpace(it.Quote)
		if q == "" || seen[q] {
			continue
		}
		seen[q] = true
		out = append(out, q)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out
}

// selectPromptContextQuotes builds up to limit strictly pre-cutoff quotes for the model prompt,
// starting with the rule's Basis anchor quotes followed by the most recent distinct pre-cutoff quotes
// so the model sees maximal phrasing diversity without altering Basis stability.
func selectPromptContextQuotes(anchors []string, allDated []datedTriggerQuote, limit int) []string {
	if limit <= 0 {
		limit = 5
	}
	seen := map[string]bool{}
	out := make([]string, 0, limit)
	for _, q := range anchors {
		q = strings.TrimSpace(q)
		if q == "" || seen[q] {
			continue
		}
		seen[q] = true
		out = append(out, q)
		if len(out) >= limit {
			return out
		}
	}
	if len(allDated) == 0 {
		return out
	}
	cp := slices.Clone(allDated)
	slices.SortStableFunc(cp, func(a, b datedTriggerQuote) int {
		// Most recent pre-cutoff day first for extra diversity slots, deterministic tie-breaks.
		if c := strings.Compare(b.Day, a.Day); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Kind, b.Kind); c != 0 {
			return c
		}
		if c := cmp.Compare(b.N, a.N); c != 0 {
			return c
		}
		if c := cmp.Compare(b.Seq, a.Seq); c != 0 {
			return c
		}
		return strings.Compare(a.Quote, b.Quote)
	})
	for _, it := range cp {
		q := strings.TrimSpace(it.Quote)
		if q == "" || seen[q] {
			continue
		}
		seen[q] = true
		out = append(out, q)
		if len(out) >= limit {
			break
		}
	}
	return out
}

// collectEntryDatedQuotes gathers strictly pre-cutoff (< cutoffDay) non-S6 self quotes and preceding
// correction turns for e (including Members up to depth 2) with chronological ordering metadata.
func collectEntryDatedQuotes(
	st *store.State,
	idx *triggerContextIndex,
	e *entry.Entry,
	cutoffDay string,
) []datedTriggerQuote {
	if e == nil {
		return nil
	}
	cut := triggerDayPrefix(cutoffDay)
	var dated []datedTriggerQuote
	addQ := func(day string, n, seq, kind int, s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		dated = append(dated, datedTriggerQuote{
			Day:   day,
			N:     n,
			Seq:   seq,
			Kind:  kind,
			Quote: s,
		})
	}

	visited := map[string]bool{}
	var walk func(x *entry.Entry, depth int)
	walk = func(x *entry.Entry, depth int) {
		if x == nil || visited[x.ID] {
			return
		}
		visited[x.ID] = true
		if cut != "" {
			if f := triggerDayPrefix(x.First); f != "" && f >= cut {
				return
			}
		}
		if idx != nil {
			for _, c := range idx.corrByEntry[x.ID] {
				d := triggerDayPrefix(c.Day)
				if d == "" {
					d = triggerDayPrefix(c.At)
				}
				if p := strings.TrimSpace(c.Prior); p != "" {
					addQ(d, c.N, c.Seq, 0, p)
				}
				if prev := idx.findPrecedingUserTurn(c.Ref, d, c.N, c.Seq, c.Quote); prev != "" {
					addQ(d, c.N, c.Seq, 1, prev)
				}
				if q := strings.TrimSpace(c.Quote); q != "" {
					addQ(d, c.N, c.Seq, 2, q)
				}
			}
		}
		for _, ev := range x.Evidence {
			if ev.Reported || ev.Source == entry.SrcMemory {
				continue
			}
			if ev.Who != "" && ev.Who != entry.WhoSelf {
				continue
			}
			d := triggerDayPrefix(ev.Day)
			if cut != "" && d != "" && d >= cut {
				continue
			}
			var q string
			if st != nil {
				q = strings.TrimSpace(st.QuoteOf(ev))
			} else {
				q = strings.TrimSpace(ev.Quote)
			}
			isCorrEv := ev.Authority == entry.AuthDirectSelfCorrection || strings.EqualFold(x.Type, "correction")
			if idx != nil && isCorrEv {
				if prev := idx.findPrecedingUserTurn(ev.Ref, d, ev.N, ev.Seq, q); prev != "" {
					addQ(d, ev.N, ev.Seq, 1, prev)
				}
			}
			if q != "" {
				kind := 3
				if isCorrEv {
					kind = 2
				}
				addQ(d, ev.N, ev.Seq, kind, q)
			}
		}
		if depth < 2 && st != nil {
			for _, mid := range x.Members {
				walk(st.Entries[mid], depth+1)
			}
		}
	}
	walk(e, 0)
	return dated
}

// collectEntryQuotesAndExceptions gathers bounded earliest K=3 (< cutoffDay) non-S6 self anchor quotes
// and strictly user-explicit exception clauses grounded in stable user fields or those bounded anchors.
func collectEntryQuotesAndExceptions(
	st *store.State,
	idx *triggerContextIndex,
	e *entry.Entry,
	cutoffDay string,
) (triggerQuotes []string, explicitExceptions []string) {
	if e == nil {
		return nil, nil
	}
	triggerQuotes = selectBoundedAnchorQuotes(
		collectEntryDatedQuotes(st, idx, e, cutoffDay),
		entry.MaxTriggerBasisAnchorQuotes,
	)

	seenE := map[string]bool{}
	addExc := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seenE[s] {
			return
		}
		seenE[s] = true
		explicitExceptions = append(explicitExceptions, s)
	}
	for _, q := range triggerQuotes {
		for _, ec := range extractExplicitExceptionClauses(q) {
			addExc(ec)
		}
	}

	// User-explicit exceptions from Entry.User / T0 direct self-authored text ONLY (never curator-inferred Exception).
	if e.User != nil && strings.TrimSpace(e.User.Text) != "" {
		for _, ec := range extractExplicitExceptionClauses(e.User.Text) {
			addExc(ec)
		}
		if exc := strings.TrimSpace(e.Exception); exc != "" {
			addExc(exc)
		}
	} else if (e.Origin == entry.SelfReport || e.Origin == entry.FromOnboarding) && strings.TrimSpace(e.Exception) != "" {
		addExc(e.Exception)
	} else if exc := strings.TrimSpace(e.Exception); exc != "" && exceptionCorroboratedByUserQuotes(exc, explicitExceptions) {
		addExc(exc)
	}

	sort.Strings(explicitExceptions)
	return triggerQuotes, explicitExceptions
}

// buildLedgerBasisFields extracts canonical as-of TriggerBasisFields for a LedgerRule strictly < cutoffDay,
// along with non-global scopes and up to 5 strictly pre-cutoff promptQuotes (anchors first) for model compilation.
// Backing entries are ordered chronologically by (First, ID) ascending so Situation/Object remain stable as
// later recurrences arrive, and Basis TriggerQuotes are bounded to the earliest anchor day (<= K=3).
func buildLedgerBasisFields(
	st *store.State,
	idx *triggerContextIndex,
	r *ledger.LedgerRule,
	cutoffDay string,
) (entry.TriggerBasisFields, []string, []string) {
	cut := triggerDayPrefix(cutoffDay)
	fields := entry.TriggerBasisFields{
		Text: strings.TrimSpace(r.Text),
	}
	if fields.Text == "" {
		fields.Text = strings.TrimSpace(r.CompactText)
	}
	var scopes []string
	if sc := strings.TrimSpace(r.Scope); sc != "" && !strings.EqualFold(sc, "global") {
		scopes = append(scopes, sc)
	}

	var datedQuotes []datedTriggerQuote
	for _, ve := range r.ViolationEvents {
		d := triggerDayPrefix(ve.Day)
		if cut != "" && d != "" && d >= cut {
			continue
		}
		if q := strings.TrimSpace(ve.Quote); q != "" {
			datedQuotes = append(datedQuotes, datedTriggerQuote{
				Day:   d,
				Kind:  0,
				Quote: q,
			})
		}
	}

	type chronEntry struct {
		first string
		id    string
		e     *entry.Entry
	}
	var baseEntries []chronEntry
	if st != nil {
		for _, eid := range r.BaseEvidenceIDs() {
			e := st.Entries[eid]
			if e == nil {
				continue
			}
			f := triggerDayPrefix(e.First)
			if cut != "" && f != "" && f >= cut {
				continue
			}
			baseEntries = append(baseEntries, chronEntry{first: f, id: eid, e: e})
		}
	}
	slices.SortStableFunc(baseEntries, func(a, b chronEntry) int {
		af, bf := a.first, b.first
		if af == "" {
			af = "9999-99-99"
		}
		if bf == "" {
			bf = "9999-99-99"
		}
		if c := strings.Compare(af, bf); c != 0 {
			return c
		}
		return strings.Compare(a.id, b.id)
	})

	seenE := map[string]bool{}
	addExc := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !seenE[s] {
			seenE[s] = true
			fields.ExplicitExceptions = append(fields.ExplicitExceptions, s)
		}
	}

	var anchorBaseDay string
	if len(baseEntries) > 0 {
		anchorBaseDay = baseEntries[0].first
	}
	for i, ce := range baseEntries {
		e := ce.e
		if i < entry.MaxTriggerBasisAnchorQuotes && ce.first == anchorBaseDay {
			if fields.Situation == "" && strings.TrimSpace(e.Situation) != "" {
				fields.Situation = strings.TrimSpace(e.Situation)
			}
			if fields.Object == "" {
				if o := strings.TrimSpace(e.Object); o != "" {
					fields.Object = o
				} else if io := strings.TrimSpace(e.Impact.Object); io != "" && utf8.RuneCountInString(io) <= 24 {
					fields.Object = io
				}
			}
		}
		for _, sc := range e.Scopes {
			if sc.Kind != entry.ScopeGlobal && strings.TrimSpace(sc.Name) != "" {
				scopes = append(scopes, sc.Name)
			}
		}
		datedQuotes = append(datedQuotes, collectEntryDatedQuotes(st, idx, e, cut)...)
		if i < entry.MaxTriggerBasisAnchorQuotes && ce.first == anchorBaseDay {
			if e.User != nil && strings.TrimSpace(e.User.Text) != "" {
				for _, ec := range extractExplicitExceptionClauses(e.User.Text) {
					addExc(ec)
				}
				if exc := strings.TrimSpace(e.Exception); exc != "" {
					addExc(exc)
				}
			} else if (e.Origin == entry.SelfReport || e.Origin == entry.FromOnboarding) && strings.TrimSpace(e.Exception) != "" {
				addExc(e.Exception)
			}
		}
	}

	fields.TriggerQuotes = selectBoundedAnchorQuotes(datedQuotes, entry.MaxTriggerBasisAnchorQuotes)
	for _, q := range fields.TriggerQuotes {
		for _, ec := range extractExplicitExceptionClauses(q) {
			addExc(ec)
		}
	}

	// Only user-authored/user-edited LedgerRule.Exception or user-quote-corroborated Exception may enter Anti (P0-2).
	if r.UserEdited || r.Origin == ledger.OriginUserAuthored {
		if exc := strings.TrimSpace(r.Exception); exc != "" {
			addExc(exc)
		}
		for _, ec := range extractExplicitExceptionClauses(r.Text) {
			addExc(ec)
		}
	} else if exc := strings.TrimSpace(r.Exception); exc != "" && exceptionCorroboratedByUserQuotes(exc, fields.ExplicitExceptions) {
		addExc(exc)
	}

	sort.Strings(fields.ExplicitExceptions)
	promptQuotes := selectPromptContextQuotes(fields.TriggerQuotes, datedQuotes, 5)
	return fields, scopes, promptQuotes
}

// buildEntryBasisFields extracts canonical as-of TriggerBasisFields for an Entry strictly < cutoffDay,
// along with non-global scopes and up to 5 strictly pre-cutoff promptQuotes (anchors first) for model compilation.
func buildEntryBasisFields(
	st *store.State,
	idx *triggerContextIndex,
	e *entry.Entry,
	cutoffDay string,
) (entry.TriggerBasisFields, []string, []string) {
	obj := strings.TrimSpace(e.Object)
	if obj == "" {
		if io := strings.TrimSpace(e.Impact.Object); io != "" && utf8.RuneCountInString(io) <= 24 {
			obj = io
		}
	}
	allDated := collectEntryDatedQuotes(st, idx, e, cutoffDay)
	qs := selectBoundedAnchorQuotes(allDated, entry.MaxTriggerBasisAnchorQuotes)
	_, excs := collectEntryQuotesAndExceptions(st, idx, e, cutoffDay)
	var scopes []string
	for _, sc := range e.Scopes {
		if sc.Kind != entry.ScopeGlobal && strings.TrimSpace(sc.Name) != "" {
			scopes = append(scopes, sc.Name)
		}
	}
	promptQuotes := selectPromptContextQuotes(qs, allDated, 5)
	return entry.TriggerBasisFields{
		Text:               strings.TrimSpace(e.Shown()),
		Situation:          strings.TrimSpace(e.Situation),
		Object:             obj,
		ExplicitExceptions: excs,
		TriggerQuotes:      qs,
	}, scopes, promptQuotes
}

// ComputeAsOfTriggerBasis computes the canonical as-of Basis hash for ruleID strictly before cutoffDay (YYYY-MM-DD),
// shared by RuleTriggerCompiler, backfill-triggers CLI, and hardeval trigger-boundary (zero Basis drift).
func ComputeAsOfTriggerBasis(ruleID string, st *store.State, ls *ledger.State, cutoffDay string) (string, bool) {
	return computeAsOfTriggerBasisWithIndex(ruleID, st, ls, buildTriggerContextIndex(st, cutoffDay), cutoffDay)
}

// ComputeAsOfTriggerBasisBatch computes canonical as-of Basis hashes for multiple ruleIDs at cutoffDay
// while building the pre-cutoff context index only once (identical output to ComputeAsOfTriggerBasis).
func ComputeAsOfTriggerBasisBatch(ruleIDs []string, st *store.State, ls *ledger.State, cutoffDay string) map[string]string {
	out := make(map[string]string, len(ruleIDs))
	if len(ruleIDs) == 0 {
		return out
	}
	idx := buildTriggerContextIndex(st, cutoffDay)
	for _, id := range ruleIDs {
		if b, ok := computeAsOfTriggerBasisWithIndex(id, st, ls, idx, cutoffDay); ok {
			out[strings.TrimSpace(id)] = b
		}
	}
	return out
}

func computeAsOfTriggerBasisWithIndex(
	ruleID string,
	st *store.State,
	ls *ledger.State,
	idx *triggerContextIndex,
	cutoffDay string,
) (string, bool) {
	ruleID = strings.TrimSpace(ruleID)
	if ruleID == "" {
		return "", false
	}
	cut := triggerDayPrefix(cutoffDay)
	if ls != nil {
		if r := ls.Rules[ruleID]; r != nil {
			if cut == "" || triggerDayPrefix(r.FirstSeen) == "" || triggerDayPrefix(r.FirstSeen) < cut {
				fields, _, _ := buildLedgerBasisFields(st, idx, r, cut)
				return entry.ComputeTriggerBasis(fields), true
			}
		}
	}
	if st != nil {
		if e := st.Entries[ruleID]; e != nil {
			if cut == "" || triggerDayPrefix(e.First) == "" || triggerDayPrefix(e.First) < cut {
				fields, _, _ := buildEntryBasisFields(st, idx, e, cut)
				return entry.ComputeTriggerBasis(fields), true
			}
		}
	}
	return "", false
}

func isBehavioralRuleMemoryClass(e *entry.Entry) bool {
	if e == nil {
		return false
	}
	mc := e.MemoryClassV06
	if mc == "" {
		mc = e.MemoryClass
	}
	switch mc {
	case entry.ClassUniversalContract,
		entry.ClassWorkflowPolicy,
		entry.ClassEnvProcedure,
		entry.ClassOpsRunbook,
		entry.ClassPrinciple:
		return true
	}
	return false
}

// assessEntryTriggerEligibility classifies an Entry's trigger admission tier strictly < cutoffDay:
//   - triggerAdmitCorrection (3): >= 1 real non-S6 correction/violation evidence (highest priority).
//   - triggerAdmitExplicitHard (2): non-inferred, non-reported hard/user-owned/user-confirmed/seed-hard
//     or guardrail-clock behavioral rule grounded by direct user evidence.
//   - triggerAdmitExplicitRule (1): non-inferred, non-reported explicit behavioral rule class
//     (universal_contract/workflow_policy/env_procedure/ops_runbook/principle) grounded by direct non-S6
//     WhoSelf verbatim quote(s) (AuthDirectSelfStatement, consolidated Class/Abstract, or repeated >=2 self quotes).
//   - triggerAdmitNone (0): inferred guesses, reported/third-party-only items, pure S6 assistant notes without
//     non-S6 direct self corroboration, untyped bare preferences, or zero-evidence entries are rejected.
func assessEntryTriggerEligibility(
	st *store.State,
	idx *triggerContextIndex,
	e *entry.Entry,
	cutoffDay string,
) (admitTier int, violCount int) {
	if e == nil {
		return triggerAdmitNone, 0
	}
	cut := triggerDayPrefix(cutoffDay)
	visited := map[string]bool{}
	var (
		directSelfStmtCount    int
		userConfirmedSeedCount int
		strictSelfQuoteCount   int
	)

	var check func(x *entry.Entry, depth int)
	check = func(x *entry.Entry, depth int) {
		if x == nil || visited[x.ID] {
			return
		}
		visited[x.ID] = true
		if cut != "" {
			if f := triggerDayPrefix(x.First); f != "" && f >= cut {
				return
			}
		}
		hasNonS6Self := false
		for _, ev := range x.Evidence {
			if ev.Reported || ev.Source == entry.SrcMemory ||
				ev.Authority == entry.AuthAIInferred ||
				ev.Authority == entry.AuthAutomatedDispatch ||
				ev.Authority == entry.AuthReportedByOther {
				continue
			}
			d := triggerDayPrefix(ev.Day)
			if cut != "" && d != "" && d >= cut {
				continue
			}
			if ev.Who == "" || ev.Who == entry.WhoSelf {
				hasNonS6Self = true
			}
			if ev.Authority == entry.AuthDirectSelfCorrection {
				violCount++
			}
			if ev.Who == entry.WhoSelf || ev.Authority.IsDirectUser() {
				if ev.HasQuote() {
					strictSelfQuoteCount++
				}
				switch ev.Authority {
				case entry.AuthUserConfirmedSeed:
					userConfirmedSeedCount++
				case entry.AuthDirectSelfStatement:
					directSelfStmtCount++
				}
			}
		}
		if idx != nil {
			if cs := idx.corrByEntry[x.ID]; len(cs) > 0 {
				violCount += len(cs)
			}
		}
		if hasNonS6Self {
			typ := strings.ToLower(strings.TrimSpace(x.Type))
			if typ == "correction" || typ == "纠正" {
				violCount++
			}
			for _, fl := range x.Flags {
				if fl == "signal:correction" || strings.HasPrefix(fl, "fast_hot:") || fl == "ledger" {
					violCount++
					break
				}
			}
		}
		if depth < 2 && st != nil {
			for _, mid := range x.Members {
				check(st.Entries[mid], depth+1)
			}
		}
	}
	check(e, 0)

	isS6Origin := entry.IsAssistantNote(e.Origin)
	if violCount > 0 && !isS6Origin {
		return triggerAdmitCorrection, violCount
	}
	if e.Inferred || e.ReportedOnly {
		return triggerAdmitNone, 0
	}
	if isS6Origin {
		if isBehavioralRuleMemoryClass(e) && strictSelfQuoteCount > 0 &&
			(directSelfStmtCount > 0 || strictSelfQuoteCount >= 2 || violCount > 0) {
			return triggerAdmitExplicitRule, 0
		}
		return triggerAdmitNone, 0
	}
	isUserConfirmedSeed := e.TrustLevel == entry.SeedTrustUserConfirmed ||
		(e.Seed != nil && e.Seed.Hard) ||
		userConfirmedSeedCount > 0
	if entry.IsTrueUserOwned(e) || isUserConfirmedSeed {
		return triggerAdmitExplicitHard, 0
	}
	if isBehavioralRuleMemoryClass(e) && strictSelfQuoteCount > 0 &&
		(directSelfStmtCount > 0 || e.Grain == entry.Class || e.Grain == entry.Abstract || e.Count >= 2 || strictSelfQuoteCount >= 2) {
		return triggerAdmitExplicitRule, 0
	}
	return triggerAdmitNone, 0
}

// hasRealEntryCorrectionEvidence checks P0-1: >= 1 real non-S6 correction/violation evidence strictly < cutoffDay.
func hasRealEntryCorrectionEvidence(
	st *store.State,
	idx *triggerContextIndex,
	e *entry.Entry,
	cutoffDay string,
) (ok bool, violCount int) {
	tier, vc := assessEntryTriggerEligibility(st, idx, e, cutoffDay)
	return tier == triggerAdmitCorrection && vc > 0, vc
}

// assessLedgerTriggerEligibility classifies a LedgerRule's trigger admission tier strictly < cutoffDay:
//   - triggerAdmitCorrection (3): >= 1 real non-S6 correction/violation evidence strictly < cutoffDay.
//   - triggerAdmitExplicitHard (2): hard, user-authored, user-edited, or user/seed-confirmed ledger rule
//     with non-S6 backing (never pure uncorroborated S6 clues).
//   - triggerAdmitNone (0): uncorroborated clues or rules lacking explicit backing/violation evidence.
func assessLedgerTriggerEligibility(
	st *store.State,
	idx *triggerContextIndex,
	r *ledger.LedgerRule,
	cutoffDay string,
) (admitTier int, violCount int) {
	if r == nil {
		return triggerAdmitNone, 0
	}
	cut := triggerDayPrefix(cutoffDay)
	hasNonS6Backing := r.Origin != ledger.OriginCorroboratedClue

	for _, ve := range r.ViolationEvents {
		d := triggerDayPrefix(ve.Day)
		if cut != "" && d != "" && d >= cut {
			continue
		}
		baseID := ledger.BaseEntryID(ve.ID)
		if st != nil && baseID != "" {
			if e := st.Entries[baseID]; e != nil && entry.IsAssistantNote(e.Origin) {
				// Ignore pure S6-only notes without non-S6 corroboration.
				if eTier, _ := assessEntryTriggerEligibility(st, idx, e, cut); eTier == triggerAdmitNone {
					continue
				}
			}
		}
		violCount++
		hasNonS6Backing = true
	}

	if st != nil {
		for _, eid := range r.BaseEvidenceIDs() {
			e := st.Entries[eid]
			if e == nil {
				continue
			}
			if cut != "" {
				if f := triggerDayPrefix(e.First); f != "" && f >= cut {
					continue
				}
			}
			if !entry.IsAssistantNote(e.Origin) {
				hasNonS6Backing = true
			}
			if eOK, vc := hasRealEntryCorrectionEvidence(st, idx, e, cut); eOK {
				violCount += vc
				hasNonS6Backing = true
			}
		}
	}

	// Fall back to deterministic ledger ViolationCount/ViolationDays when events were compacted and rule is non-S6.
	if violCount == 0 && hasNonS6Backing {
		if cut == "" {
			if r.ViolationCount > 0 {
				violCount = r.ViolationCount
			} else if len(r.ViolationIDs) > 0 {
				violCount = len(r.ViolationIDs)
			}
		} else {
			for _, vd := range r.ViolationDays {
				if d := triggerDayPrefix(vd); d != "" && d < cut {
					violCount++
				}
			}
			if violCount == 0 && r.ViolationCount > 0 {
				if lv := triggerDayPrefix(r.LastViolationAt); lv != "" && lv < cut {
					violCount = r.ViolationCount
				} else if fs := triggerDayPrefix(r.FirstSeen); fs != "" && fs < cut && len(r.ViolationDays) == 0 && len(r.ViolationEvents) == 0 {
					violCount = r.ViolationCount
				}
			}
		}
	}

	if hasNonS6Backing && violCount > 0 {
		return triggerAdmitCorrection, violCount
	}
	if hasNonS6Backing && (r.Status == ledger.StatusHard ||
		r.UserEdited ||
		r.Origin == ledger.OriginUserAuthored ||
		r.Origin == ledger.OriginSeedConfirmed ||
		r.ConfirmedBy == "user" ||
		r.ConfirmedBy == "seed") {
		return triggerAdmitExplicitHard, 0
	}
	return triggerAdmitNone, 0
}

// hasRealLedgerCorrectionEvidence checks P0-1 for a LedgerRule: >= 1 real non-S6 correction/violation strictly < cutoffDay.
func hasRealLedgerCorrectionEvidence(
	st *store.State,
	idx *triggerContextIndex,
	r *ledger.LedgerRule,
	cutoffDay string,
) (ok bool, violCount int) {
	tier, vc := assessLedgerTriggerEligibility(st, idx, r, cutoffDay)
	return tier == triggerAdmitCorrection && vc > 0, vc
}

func ledgerRuleTriggerBucket(r *ledger.LedgerRule, st *store.State) (bucket string, facet string, ok bool) {
	if r == nil {
		return "", "", false
	}
	if r.Kind == ledger.KindGuardrail || r.GuardrailExempt {
		return TriggerBucketGuardrail, string(entry.Persona), true
	}
	if r.Kind != ledger.KindRule && r.Kind != ledger.KindPrinciple {
		return "", "", false
	}
	mc := ledger.RuleMemoryClassV06(r, st)
	if mc == entry.ClassEnvProcedure || mc == entry.ClassOpsRunbook {
		return string(entry.Tools), string(entry.Tools), true
	}
	if r.Kind == ledger.KindPrinciple {
		return string(entry.Judgement), string(entry.Judgement), true
	}
	// Infer primary behavioral facet from backing L0 entries when available.
	counts := map[string]int{}
	if st != nil {
		for _, eid := range r.BaseEvidenceIDs() {
			e := st.Entries[eid]
			if e == nil {
				continue
			}
			f := string(e.Facet)
			if slices.Contains(behavioralTriggerFacets, f) {
				counts[f]++
			}
		}
	}
	bestFacet := string(entry.Interaction)
	bestN := 0
	for _, f := range []string{string(entry.Interaction), string(entry.Workflow), string(entry.Judgement), string(entry.Tools)} {
		if counts[f] > bestN {
			bestN = counts[f]
			bestFacet = f
		}
	}
	return bestFacet, bestFacet, true
}

func entryTriggerBucket(e *entry.Entry) (bucket string, facet string, ok bool) {
	if e == nil {
		return "", "", false
	}
	if entry.IsGuardrailExempt(e) {
		return TriggerBucketGuardrail, string(entry.Persona), true
	}
	f := string(e.Facet)
	if slices.Contains(behavioralTriggerFacets, f) {
		return f, f, true
	}
	return "", "", false
}

type triggerCandidate struct {
	ruleID       string
	owner        string // TriggerOwnerLedger | TriggerOwnerEntry
	bucket       string // behavioral facet or TriggerBucketGuardrail
	facet        string
	admitTier    int // triggerAdmitCorrection (3) > triggerAdmitExplicitHard (2) > triggerAdmitExplicitRule (1)
	firstSeen    string
	lastSeen     string
	rank         int
	priority     int
	violCount    int
	evCount      int
	textBytes    int
	fields       entry.TriggerBasisFields
	promptQuotes []string // up to 5 strictly pre-cutoff quotes fed to the model (anchors first)
	scopes       []string
	basis        string
	existing     *entry.TriggerSpec
	ledgerRule   *ledger.LedgerRule
	entryObj     *entry.Entry
}

func computeLedgerPriority(r *ledger.LedgerRule, violCount int) int {
	base := 760
	switch {
	case r.Status == ledger.StatusHard:
		base = 900
	case r.Kind == ledger.KindGuardrail || r.GuardrailExempt:
		base = 860
	}
	boost := min(90, violCount*25+r.RecentViol14d*20+min(30, r.EvidenceCount*5))
	return entry.ClampTriggerPriority(base + boost)
}

func computeEntryPriority(e *entry.Entry, violCount int, asOfDay string) int {
	base := 480
	if entry.IsGuardrailExempt(e) {
		base = 840
	} else if entry.IsTrueUserOwned(e) || e.TrustLevel == entry.SeedTrustUserConfirmed || (e.Seed != nil && e.Seed.Hard) {
		base = 650
	} else if e.Grain == entry.Class || e.Grain == entry.Abstract {
		base = 560
	}
	rankBonus := memsrc.RankAsOf(e, asOfDay) / 10 // up to ~90
	boost := min(180, violCount*35+min(60, e.Count*10)+rankBonus)
	return entry.ClampTriggerPriority(base + boost)
}

func sortTriggerCandidates(cands []*triggerCandidate) {
	slices.SortStableFunc(cands, func(a, b *triggerCandidate) int {
		// Priority order: explicit correction/violation (3) > hard/user-confirmed (2) > explicit behavioral rule (1),
		// then ledger owners ahead of entries, then priority desc, violCount desc, evCount desc, recency desc, ID asc.
		if c := cmp.Compare(b.admitTier, a.admitTier); c != 0 {
			return c
		}
		aLed := a.owner == TriggerOwnerLedger
		bLed := b.owner == TriggerOwnerLedger
		if aLed != bLed {
			if aLed {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(b.priority, a.priority); c != 0 {
			return c
		}
		if c := cmp.Compare(b.violCount, a.violCount); c != 0 {
			return c
		}
		if c := cmp.Compare(b.evCount, a.evCount); c != 0 {
			return c
		}
		if c := strings.Compare(b.lastSeen, a.lastSeen); c != 0 {
			return c
		}
		return strings.Compare(a.ruleID, b.ruleID)
	})
}

// computeBehavioralPerFacetCap returns the absolute hard cap per behavioral facet:
// floor(maxFacetShare * maxPop) (e.g. 160 when maxPop=400 and maxFacetShare=0.40), bounded by behBudget.
// Using an absolute cap tied to maxPop prevents scarce facets from collapsing the overall population.
func computeBehavioralPerFacetCap(maxPop int, maxFacetShare float64, behBudget int) int {
	if behBudget <= 0 {
		return 0
	}
	if maxFacetShare <= 0 || maxFacetShare >= 1.0 || maxPop <= 0 {
		return behBudget
	}
	perFacetCap := int(math.Floor(maxFacetShare*float64(maxPop) + 1e-12))
	if perFacetCap < 1 {
		perFacetCap = 1
	}
	if perFacetCap > behBudget {
		perFacetCap = behBudget
	}
	return perFacetCap
}

// selectTriggerPopulation enforces Opus P0-1 & §6.2 without relative-share population collapse:
//   - Hard cap N <= maxPop (default 400).
//   - Dedicated [界] guardrail reserve (never crowded out by behavioral facets and excluded from 4-facet cap).
//   - Behavioral 4-facet absolute ceiling <= floor(maxFacetShare * maxPop) (160 when maxPop=400),
//     allocated via equal-share water-filling that fills scarce facets first and distributes remaining
//     slots equally across populated facets until each reaches the per-facet cap or total reaches maxPop.
func selectTriggerPopulation(
	all []*triggerCandidate,
	maxPop int,
	maxFacetShare float64,
	guardrailReserve int,
) ([]*triggerCandidate, map[string]int, int, float64, int) {
	byBucket := map[string][]*triggerCandidate{}
	for _, c := range all {
		byBucket[c.bucket] = append(byBucket[c.bucket], c)
	}
	for b := range byBucket {
		sortTriggerCandidates(byBucket[b])
	}

	// 1. Dedicated [界] guardrail quota (at least 1 reserved if any exist).
	guardrails := byBucket[TriggerBucketGuardrail]
	gCap := guardrailReserve
	if gCap < 1 {
		gCap = 1
	}
	if maxPop > 0 && gCap > maxPop {
		gCap = maxPop
	}
	selectedGuardrails := guardrails
	if len(selectedGuardrails) > gCap {
		selectedGuardrails = selectedGuardrails[:gCap]
	}

	behBudget := maxPop - len(selectedGuardrails)
	if behBudget < 0 {
		behBudget = 0
	}
	perFacetCap := computeBehavioralPerFacetCap(maxPop, maxFacetShare, behBudget)

	// 2. Scarce-first equal-share water-filling across the 4 behavioral facets bounded by effCap[f] = min(avail[f], perFacetCap).
	effCap := make(map[string]int, len(behavioralTriggerFacets))
	alloc := make(map[string]int, len(behavioralTriggerFacets))
	for _, f := range behavioralTriggerFacets {
		effCap[f] = min(len(byBucket[f]), perFacetCap)
	}

	rem := behBudget
	for rem > 0 {
		var active []string
		for _, f := range behavioralTriggerFacets {
			if alloc[f] < effCap[f] {
				active = append(active, f)
			}
		}
		if len(active) == 0 {
			break
		}
		// Prioritize scarce facets (smallest remaining capacity first, then deterministic facet order)
		// so scarce facets are filled first and receive tie-break remainders first.
		slices.SortStableFunc(active, func(a, b string) int {
			roomA := effCap[a] - alloc[a]
			roomB := effCap[b] - alloc[b]
			if c := cmp.Compare(roomA, roomB); c != 0 {
				return c
			}
			return strings.Compare(a, b)
		})
		share := rem / len(active)
		if share == 0 {
			for _, f := range active {
				if rem == 0 {
					break
				}
				alloc[f]++
				rem--
			}
			break
		}
		progressed := false
		for _, f := range active {
			room := effCap[f] - alloc[f]
			take := min(room, share)
			alloc[f] += take
			rem -= take
			if take > 0 {
				progressed = true
			}
		}
		if !progressed {
			break
		}
	}

	selected := make([]*triggerCandidate, 0, len(selectedGuardrails)+behBudget)
	selected = append(selected, selectedGuardrails...)
	admittedByFacet := map[string]int{}
	behTotal := 0
	for _, f := range behavioralTriggerFacets {
		n := alloc[f]
		admittedByFacet[f] = n
		behTotal += n
		selected = append(selected, byBucket[f][:n]...)
	}
	maxShare := computeMaxFacetShare(admittedByFacet, behTotal)
	return selected, admittedByFacet, len(selectedGuardrails), maxShare, perFacetCap
}

func computeMaxFacetShare(byFacet map[string]int, total int) float64 {
	if total <= 0 {
		return 0
	}
	best := 0.0
	for _, f := range behavioralTriggerFacets {
		if sh := float64(byFacet[f]) / float64(total); sh > best {
			best = sh
		}
	}
	return best
}

// --- P0-2 Deterministic Fallback Phrase Extraction (ZERO momentWords!) ---

var (
	detASCIIIdentRe = regexp.MustCompile(`[A-Za-z][A-Za-z0-9_.:/-]{2,23}`)
	detSplitRunes   = func(r rune) bool {
		switch r {
		case '，', '。', '、', '；', '：', '！', '？', '（', '）', '(', ')', '[', ']', '【', '】',
			'「', '」', '『', '』', '"', '\'', '“', '”', '‘', '’', ',', '.', ';', ':', '!', '?',
			'|', '\n', '\r', '\t', '—', '–', '→', '⇒', '+':
			return true
		}
		return false
	}
	detZHTrimPrefixes = []string{
		"当用户", "当需要", "当遇到", "当涉及", "当进行", "当处理", "在需要", "在遇到", "在涉及", "在进行", "在处理",
		"如果用户", "如果需要", "如果遇到", "需要", "遇到", "涉及", "进行", "处理", "准备", "开始", "执行", "对于",
		"关于", "针对", "每次", "凡是", "所有", "任何", "在", "当", "若", "对", "给", "向", "把", "将", "从", "与", "和", "或",
	}
	detZHTrimSuffixes = []string{
		"的时候", "的场景", "的情况", "时再", "之前", "之后", "过程中", "过程", "场景", "情况", "时候", "相关", "问题", "操作", "时", "前", "后", "中", "里", "内", "上", "下", "的", "了",
	}
	detENTrimPrefixes = []string{
		"when ", "if ", "before ", "after ", "during ", "while ", "for ", "about ", "on ", "in ", "to ", "the ", "a ", "an ",
	}
)

func stripScopePrefix(raw string) string {
	s := strings.TrimSpace(raw)
	for _, p := range []string{memsrc.ProjectScopePrefix, "project:", "runtime:", "object:", "system:", "person:"} {
		if len(s) >= len(p) && strings.EqualFold(s[:len(p)], p) {
			s = strings.TrimSpace(s[len(p):])
		}
	}
	return s
}

func cleanDetSegment(seg string) string {
	s := entry.NormalizeTriggerTerm(seg)
	for {
		before := s
		for _, p := range detZHTrimPrefixes {
			if strings.HasPrefix(s, p) && utf8.RuneCountInString(s)-utf8.RuneCountInString(p) >= 2 {
				s = strings.TrimSpace(s[len(p):])
			}
		}
		for _, suf := range detZHTrimSuffixes {
			if strings.HasSuffix(s, suf) && utf8.RuneCountInString(s)-utf8.RuneCountInString(suf) >= 2 {
				s = strings.TrimSpace(s[:len(s)-len(suf)])
			}
		}
		low := strings.ToLower(s)
		for _, p := range detENTrimPrefixes {
			if strings.HasPrefix(low, p) && len(s) > len(p)+2 {
				s = strings.TrimSpace(s[len(p):])
				low = strings.ToLower(s)
			}
		}
		s = strings.Trim(s, " -_/.,;:!?\"'()[]{}<>")
		if s == before {
			break
		}
	}
	return s
}

func isValidDetAnchor(raw string, allowCJK2 bool) (string, bool) {
	t := entry.NormalizeTriggerTerm(raw)
	if t == "" {
		return "", false
	}
	n := utf8.RuneCountInString(t)
	if n < entry.MinTriggerTermRunes || n > entry.MaxTriggerTermRunes {
		return "", false
	}
	if entry.IsMomentWord(t) || entry.IsGenericTriggerStopword(t) {
		return "", false
	}
	if entry.IsASCIIString(t) {
		if n < 3 {
			return "", false
		}
		hasLetter := false
		for i := 0; i < len(t); i++ {
			if (t[i] >= 'a' && t[i] <= 'z') || (t[i] >= 'A' && t[i] <= 'Z') {
				hasLetter = true
				break
			}
		}
		if !hasLetter {
			return "", false
		}
		return t, true
	}
	// Non-ASCII / CJK
	hasHanOrLetter := false
	for _, r := range t {
		if unicode.IsLetter(r) {
			hasHanOrLetter = true
			break
		}
	}
	if !hasHanOrLetter {
		return "", false
	}
	if n < entry.MinTriggerCJKRunes && !allowCJK2 {
		return "", false
	}
	return t, true
}

// extractCandidatePhrasesFromText extracts concrete non-momentWord, non-stopword anchors
// (ASCII identifiers >=3 chars and CJK phrases >=3 runes, up to 10 runes) from free text.
func extractCandidatePhrasesFromText(raw string, strictLen bool) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	add := func(t string) {
		clean, ok := isValidDetAnchor(t, false)
		if !ok {
			return
		}
		low := strings.ToLower(clean)
		if seen[low] {
			return
		}
		seen[low] = true
		out = append(out, clean)
	}

	// 1. Concrete ASCII technical identifiers / words (excluding stopwords & momentWords).
	for _, m := range detASCIIIdentRe.FindAllString(raw, -1) {
		m = strings.Trim(m, "._-:/")
		add(m)
	}

	// 2. Concrete >=3-rune CJK / mixed situational segments.
	maxSegRunes := 10
	if !strictLen {
		maxSegRunes = 12
	}
	for _, seg := range strings.FieldsFunc(raw, detSplitRunes) {
		cleaned := cleanDetSegment(seg)
		if cleaned == "" {
			continue
		}
		rc := utf8.RuneCountInString(cleaned)
		if rc >= entry.MinTriggerCJKRunes && rc <= maxSegRunes && !entry.IsASCIIString(cleaned) {
			add(cleaned)
			continue
		}
		// If segment is pure English with 2..3 words, keep short concrete phrase or individual specific words.
		if entry.IsASCIIString(cleaned) {
			words := strings.Fields(cleaned)
			if len(words) == 2 && len(cleaned) <= 24 {
				// Only keep 2-word English phrase if at least one word is non-generic.
				if !entry.IsGenericTriggerStopword(words[0]) || !entry.IsGenericTriggerStopword(words[1]) {
					add(cleaned)
				}
			}
			for _, w := range words {
				add(w)
			}
		}
	}
	return out
}

// buildDetFallbackClauses constructs a deterministic, 0-model trigger spec from concrete Object,
// entity/scope names, and >=3-rune situational phrases — STRICTLY FORBIDDING momentWords (P0-2 / D9).
// Returns nil when no specific clause can be safely constructed (rule stays recall-only).
func buildDetFallbackClauses(cand *triggerCandidate) []entry.TriggerClause {
	if cand == nil {
		return nil
	}
	var objStrong []string
	var objCJK2 []string
	seenObj := map[string]bool{}

	addObj := func(raw string) {
		s := stripScopePrefix(raw)
		if s == "" {
			return
		}
		parts := strings.FieldsFunc(s, func(r rune) bool {
			return detSplitRunes(r) || r == '/'
		})
		if len(parts) == 0 {
			parts = []string{s}
		}
		// Also try full stripped name if concise.
		if utf8.RuneCountInString(s) <= 20 {
			parts = append([]string{s}, parts...)
		}
		for _, p := range parts {
			p = cleanDetSegment(p)
			if p == "" {
				continue
			}
			if t, ok := isValidDetAnchor(p, false); ok {
				low := strings.ToLower(t)
				if !seenObj[low] {
					seenObj[low] = true
					objStrong = append(objStrong, t)
				}
			} else if t2, ok2 := isValidDetAnchor(p, true); ok2 && !entry.IsASCIIString(t2) && utf8.RuneCountInString(t2) == 2 {
				low := strings.ToLower(t2)
				if !seenObj[low] {
					seenObj[low] = true
					objCJK2 = append(objCJK2, t2)
				}
			}
		}
	}

	addObj(cand.fields.Object)
	for _, sc := range cand.scopes {
		addObj(sc)
	}

	var sitStrong []string
	seenSit := map[string]bool{}
	addSitList := func(phrases []string) {
		for _, p := range phrases {
			low := strings.ToLower(p)
			if seenObj[low] || seenSit[low] {
				continue
			}
			seenSit[low] = true
			sitStrong = append(sitStrong, p)
		}
	}
	// P0-2: det_fallback strictly extracts concrete >=3-rune situational phrases from Situation ONLY
	// (never raw quote sentences or momentWords). When Situation is empty (e.g. a LedgerRule without linked
	// Entry.Situation), extract only concrete compound ASCII identifiers (containing '-', '_', '.', ':', '/')
	// from Text so abstract prose rules cleanly demote to recall-only.
	addSitList(extractCandidatePhrasesFromText(cand.fields.Situation, true))
	if len(sitStrong) == 0 && len(objStrong) == 0 {
		for _, m := range detASCIIIdentRe.FindAllString(cand.fields.Text, -1) {
			m = strings.Trim(m, "._-:/")
			if strings.ContainsAny(m, "-_.:/") {
				if clean, ok := isValidDetAnchor(m, false); ok {
					addSitList([]string{clean})
				}
			}
		}
	}

	// Build Anti strictly from user-explicit exceptions (P0-2).
	var antiTerms []string
	if len(cand.fields.ExplicitExceptions) > 0 {
		seenAnti := map[string]bool{}
		for _, exc := range cand.fields.ExplicitExceptions {
			for _, p := range extractCandidatePhrasesFromText(exc, true) {
				low := strings.ToLower(p)
				if !seenAnti[low] {
					seenAnti[low] = true
					antiTerms = append(antiTerms, p)
					if len(antiTerms) >= entry.MaxTriggerAnti {
						break
					}
				}
			}
			if len(antiTerms) >= entry.MaxTriggerAnti {
				break
			}
		}
	}

	var rawClauses []entry.TriggerClause
	switch {
	case len(objStrong) > 0 && len(sitStrong) > 0:
		// High-precision conjunction of concrete object/entity + situational phrase.
		rawClauses = append(rawClauses, entry.TriggerClause{
			All:  []string{objStrong[0], sitStrong[0]},
			Anti: slices.Clone(antiTerms),
		})
		if len(sitStrong) > 1 {
			rawClauses = append(rawClauses, entry.TriggerClause{
				All:  []string{objStrong[0], sitStrong[1]},
				Anti: slices.Clone(antiTerms),
			})
		}
	case len(objStrong) >= 2:
		rawClauses = append(rawClauses, entry.TriggerClause{
			All:  []string{objStrong[0], objStrong[1]},
			Anti: slices.Clone(antiTerms),
		})
	case len(objStrong) == 1 && len(objCJK2) > 0:
		rawClauses = append(rawClauses, entry.TriggerClause{
			All:  []string{objStrong[0], objCJK2[0]},
			Anti: slices.Clone(antiTerms),
		})
	case len(objStrong) == 1:
		rawClauses = append(rawClauses, entry.TriggerClause{
			All:  []string{objStrong[0]},
			Anti: slices.Clone(antiTerms),
		})
	case len(sitStrong) >= 2:
		rawClauses = append(rawClauses, entry.TriggerClause{
			All:  []string{sitStrong[0], sitStrong[1]},
			Anti: slices.Clone(antiTerms),
		})
	case len(sitStrong) == 1 && len(objCJK2) > 0:
		rawClauses = append(rawClauses, entry.TriggerClause{
			All:  []string{sitStrong[0], objCJK2[0]},
			Anti: slices.Clone(antiTerms),
		})
	case len(sitStrong) == 1:
		rawClauses = append(rawClauses, entry.TriggerClause{
			All:  []string{sitStrong[0]},
			Anti: slices.Clone(antiTerms),
		})
	case len(objCJK2) >= 2:
		rawClauses = append(rawClauses, entry.TriggerClause{
			All:  []string{objCJK2[0], objCJK2[1]},
			Anti: slices.Clone(antiTerms),
		})
	default:
		return nil
	}

	return entry.SanitizeTriggerClauses(rawClauses, entry.TriggerSanitizeOptions{
		ForbidMomentWords:  true,
		AllowAnti:          len(cand.fields.ExplicitExceptions) > 0,
		AllowedAntiGrounds: cand.fields.ExplicitExceptions,
	})
}

// --- P0-3 Compile-Time Budgeted Replay & Automatic Tightening ---

func replayHitRate(loweredCorpus []string, clauses []entry.TriggerClause) float64 {
	if len(loweredCorpus) == 0 || len(clauses) == 0 {
		return 0
	}
	hits := 0
	for _, tl := range loweredCorpus {
		if entry.EvalTriggerClausesLower(tl, clauses) {
			hits++
		}
	}
	return float64(hits) / float64(len(loweredCorpus))
}

func collectTighteningAnchors(cand *triggerCandidate, forbidMomentWords bool, loweredCorpus []string) []string {
	var raw []string
	// Use ONLY concrete Object, non-global Scopes, and Situation anchors for tightening
	// (never random rule-body prose words that artificially zero out hit rate).
	raw = append(raw, extractCandidatePhrasesFromText(cand.fields.Object, true)...)
	for _, sc := range cand.scopes {
		raw = append(raw, extractCandidatePhrasesFromText(stripScopePrefix(sc), true)...)
	}
	raw = append(raw, extractCandidatePhrasesFromText(cand.fields.Situation, true)...)

	seen := map[string]bool{}
	type scoredAnchor struct {
		term string
		freq int
	}
	var anchors []scoredAnchor
	for _, r := range raw {
		t, ok := isValidDetAnchor(r, false)
		if !ok {
			continue
		}
		if forbidMomentWords && entry.IsMomentWord(t) {
			continue
		}
		low := strings.ToLower(t)
		if seen[low] {
			continue
		}
		seen[low] = true
		freq := 0
		for _, tl := range loweredCorpus {
			if entry.TriggerTermMatches(tl, t) {
				freq++
			}
		}
		// When replaying on a real corpus (>= 50 turns), skip anchors that never appear in any user turn
		// so tightening never turns a broad rule into a dead zero-match trigger.
		if len(loweredCorpus) >= 50 && freq == 0 {
			continue
		}
		anchors = append(anchors, scoredAnchor{term: t, freq: freq})
	}
	slices.SortStableFunc(anchors, func(a, b scoredAnchor) int {
		if c := cmp.Compare(a.freq, b.freq); c != 0 {
			return c
		}
		return strings.Compare(a.term, b.term)
	})
	out := make([]string, len(anchors))
	for i, a := range anchors {
		out[i] = a.term
	}
	return out
}

// enforcePerRuleRateBudget checks p̂_i <= maxRuleRate on loweredCorpus.
// When exceeded, automatically tightens by:
//  1. Dropping broad individual clauses whose rate exceeds maxRuleRate (or dropping widest clauses first);
//  2. Adding a discriminative All anchor from the rule's Object/Situation/TriggerQuotes to narrow clauses;
//  3. If still > maxRuleRate, demoting to recall-only (clearing Clauses).
func enforcePerRuleRateBudget(
	cand *triggerCandidate,
	clauses []entry.TriggerClause,
	source string,
	loweredCorpus []string,
	maxRuleRate float64,
) (outClauses []entry.TriggerClause, rate float64, tightened bool, demoted bool) {
	if len(clauses) == 0 {
		return nil, 0, false, true
	}
	if len(loweredCorpus) == 0 {
		return clauses, 0, false, false
	}
	rate = replayHitRate(loweredCorpus, clauses)
	if rate <= maxRuleRate {
		return clauses, rate, false, false
	}

	opts := entry.TriggerSanitizeOptions{
		ForbidMomentWords:  source == entry.TriggerSourceDetFallback,
		AllowAnti:          len(cand.fields.ExplicitExceptions) > 0,
		AllowedAntiGrounds: cand.fields.ExplicitExceptions,
	}

	// Step 1: Drop wide clauses (sort by individual clause rate ascending, keep narrowest prefix within budget).
	type ratedClause struct {
		cl   entry.TriggerClause
		rate float64
	}
	rated := make([]ratedClause, len(clauses))
	for i, cl := range clauses {
		rated[i] = ratedClause{cl: cl, rate: replayHitRate(loweredCorpus, []entry.TriggerClause{cl})}
	}
	slices.SortStableFunc(rated, func(a, b ratedClause) int {
		if c := cmp.Compare(a.rate, b.rate); c != 0 {
			return c
		}
		return cmp.Compare(len(b.cl.All), len(a.cl.All))
	})

	var kept []entry.TriggerClause
	for _, rc := range rated {
		if rc.rate > maxRuleRate {
			continue
		}
		trial := append(slices.Clone(kept), rc.cl)
		if replayHitRate(loweredCorpus, trial) <= maxRuleRate {
			kept = trial
		}
	}
	if len(kept) > 0 {
		r := replayHitRate(loweredCorpus, kept)
		if r <= maxRuleRate {
			return kept, r, true, false
		}
	}

	// Step 2: Try adding a discriminative All anchor term to narrow each clause.
	anchors := collectTighteningAnchors(cand, opts.ForbidMomentWords, loweredCorpus)
	var tightenedClauses []entry.TriggerClause
	for _, rc := range rated {
		cl := rc.cl.Clone()
		if len(cl.All) >= entry.MaxTriggerAll {
			continue
		}
		existingAll := map[string]bool{}
		for _, t := range cl.All {
			existingAll[strings.ToLower(t)] = true
		}
		for _, a := range anchors {
			if existingAll[strings.ToLower(a)] {
				continue
			}
			trialCl := cl.Clone()
			trialCl.All = append(trialCl.All, a)
			cleanCl, ok := entry.SanitizeTriggerClause(trialCl, opts)
			if !ok {
				continue
			}
			// Check wire fit before accepting.
			if entry.FitWireTriggerSpec(&entry.WireTriggerSpec{
				V:        entry.TriggerSpecVersion,
				Priority: cand.priority,
				Clauses:  append(slices.Clone(tightenedClauses), cleanCl),
			}) == nil {
				continue
			}
			r := replayHitRate(loweredCorpus, []entry.TriggerClause{cleanCl})
			if r <= maxRuleRate {
				union := append(slices.Clone(tightenedClauses), cleanCl)
				if replayHitRate(loweredCorpus, union) <= maxRuleRate {
					tightenedClauses = union
					break
				}
			}
		}
		if len(tightenedClauses) >= entry.MaxTriggerClauses {
			break
		}
	}
	if len(tightenedClauses) > 0 {
		r := replayHitRate(loweredCorpus, tightenedClauses)
		if r <= maxRuleRate {
			return tightenedClauses, r, true, false
		}
	}

	// Step 3: Cannot tighten within <= 0.5% -> demote to recall-only.
	return nil, rate, false, true
}

// --- Model Batch Compilation Path (tested with pure synthetic mocks; 0 real API calls in det-only) ---

type triggerModelRuleInput struct {
	RuleID             string   `json:"rule_id"`
	Facet              string   `json:"facet"`
	Text               string   `json:"text"`
	Situation          string   `json:"situation,omitempty"`
	Object             string   `json:"object,omitempty"`
	Scopes             []string `json:"scopes,omitempty"`
	TriggerQuotes      []string `json:"trigger_quotes,omitempty"`
	ExplicitExceptions []string `json:"explicit_exceptions,omitempty"`
}

type triggerModelRequestPayload struct {
	Rules []triggerModelRuleInput `json:"rules"`
}

type triggerModelOutputItem struct {
	RuleID  string                `json:"rule_id"`
	Clauses []entry.TriggerClause `json:"clauses"`
}

type triggerModelResponsePayload struct {
	Items []triggerModelOutputItem `json:"items"`
}

func compileTriggersWithModelBatch(
	ctx context.Context,
	m model.Model,
	tier model.Tier,
	batch []*triggerCandidate,
	calls *int,
) (map[string][]entry.TriggerClause, error) {
	if m == nil || len(batch) == 0 {
		return nil, nil
	}
	payload := triggerModelRequestPayload{
		Rules: make([]triggerModelRuleInput, 0, len(batch)),
	}
	for _, c := range batch {
		quotes := c.promptQuotes
		if len(quotes) == 0 {
			quotes = c.fields.TriggerQuotes
		}
		if len(quotes) > 5 {
			quotes = quotes[:5]
		}
		payload.Rules = append(payload.Rules, triggerModelRuleInput{
			RuleID:             c.ruleID,
			Facet:              c.bucket,
			Text:               c.fields.Text,
			Situation:          c.fields.Situation,
			Object:             c.fields.Object,
			Scopes:             c.scopes,
			TriggerQuotes:      quotes,
			ExplicitExceptions: c.fields.ExplicitExceptions,
		})
	}
	rawIn, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	if calls != nil {
		*calls++
	}
	resp, err := m.Complete(ctx, model.Request{
		Step:      "triggers",
		Tier:      tier,
		System:    triggerCompilePrompt,
		User:      string(rawIn),
		MaxTokens: DefaultTriggerMaxTokens,
		Schema:    triggerCompileSchema,
	})
	if err != nil {
		if errors.Is(err, model.ErrRefused) && len(batch) > 1 {
			mid := len(batch) / 2
			left, errL := compileTriggersWithModelBatch(ctx, m, tier, batch[:mid], calls)
			if errL != nil {
				return nil, errL
			}
			right, errR := compileTriggersWithModelBatch(ctx, m, tier, batch[mid:], calls)
			if errR != nil {
				return nil, errR
			}
			out := make(map[string][]entry.TriggerClause, len(left)+len(right))
			for k, v := range left {
				out[k] = v
			}
			for k, v := range right {
				out[k] = v
			}
			return out, nil
		}
		return nil, err
	}
	var parsed triggerModelResponsePayload
	if err := json.Unmarshal([]byte(strings.TrimSpace(resp.Text)), &parsed); err != nil {
		return nil, fmt.Errorf("triggers model json: %w", err)
	}
	out := make(map[string][]entry.TriggerClause, len(parsed.Items))
	for _, it := range parsed.Items {
		if id := strings.TrimSpace(it.RuleID); id != "" {
			out[id] = it.Clauses
		}
	}
	return out, nil
}

// RuleTriggerCompiler is the budgeted DNF situational-trigger compiler shared identically
// by incremental curation and the `backfill-triggers` CLI (Opus D8).
type RuleTriggerCompiler struct {
	Options TriggerCompileOptions
}

// NewRuleTriggerCompiler constructs a RuleTriggerCompiler with the given options.
func NewRuleTriggerCompiler(opts TriggerCompileOptions) *RuleTriggerCompiler {
	return &RuleTriggerCompiler{Options: opts}
}

// Compile executes the budgeted DNF trigger compilation pipeline over st and ls.
func (c *RuleTriggerCompiler) Compile(
	ctx context.Context,
	st *store.State,
	ls *ledger.State,
) (*TriggerCompileReport, error) {
	var opts TriggerCompileOptions
	if c != nil {
		opts = c.Options
	}
	return compileRuleTriggers(ctx, st, ls, opts)
}

// CompileRuleTriggers runs RuleTriggerCompiler over st and ls using opts.
// Shared identically by incremental curation and `backfill-triggers` CLI (Opus D8).
//
// Invariants enforced:
//   - P0-1: non-standing, stable/shifting (active/hard ledger), behavioral 4 facets or [界] guardrail, >=1 real non-S6
//     correction/violation evidence, hard cap N <= 400, 4-facet balanced <= 40% each, dedicated [界] reserve.
//   - P0-2: pre-cutoff local trigger-context quotes (never on wire), Anti strictly from user-explicit exceptions,
//     ASCII whole-word / CJK >=3 (2-char CJK only with >=2 All), det_fallback strictly 0 momentWords.
//   - P0-3: compile-time replay over pre-cutoff historical user turns enforcing p̂_i <= 0.5% (auto-tighten or demote)
//     and Σ p̂_i <= 2.5 rules/turn (demote highest p̂_i first).
//   - D5: single ownership (LedgerRule owns triggers; Entries only when LedgerRef=="" and not covered by live LedgerRule).
//   - D9: model compilation overwrites det_fallback (never coexist).
func CompileRuleTriggers(
	ctx context.Context,
	st *store.State,
	ls *ledger.State,
	opts TriggerCompileOptions,
) (*TriggerCompileReport, error) {
	return NewRuleTriggerCompiler(opts).Compile(ctx, st, ls)
}

type triggerSelectionResult struct {
	ctxIdx                    *triggerContextIndex
	standingIDs               map[string]bool
	standingExcludedCount     int
	ledgerOwnedEntriesSkipped int
	staleEntryTriggersCleared int
	eligible                  []*triggerCandidate
	admitted                  []*triggerCandidate
	admittedByFacet           map[string]int
	admittedGuardrails        int
	admittedMaxFacetShare     float64
	perFacetCap               int
}

func collectAndSelectTriggerCandidates(
	st *store.State,
	ls *ledger.State,
	opts TriggerCompileOptions,
	cut string,
	maxPop int,
	maxShare float64,
	gReserve int,
) triggerSelectionResult {
	res := triggerSelectionResult{
		admittedByFacet: map[string]int{},
	}

	// 1. Standing set (P0-1: standing rules are excluded from situational triggers).
	standingIDs := opts.StandingIDs
	if standingIDs == nil && opts.ComputeStanding && st != nil {
		room := opts.ResidentBytes
		if room <= 0 {
			room = memsrc.BudgetTier4K
		}
		pol := ledger.DefaultPolicy()
		if opts.LedgerPolicy != nil {
			pol = opts.LedgerPolicy.Normalized()
		}
		var extras []memsrc.Extra
		if ls != nil {
			extras = append(extras, memsrc.Extra{
				LedgerItems: ls.ExportResidentWithPolicy(st, cut, pol),
			})
		}
		standingIDs = memsrc.StandingIDs(st, extras, room, cut)
	}
	res.standingIDs = standingIDs

	// 2. Build pre-cutoff local context index and historical user-turn replay corpus.
	ctxIdx := buildTriggerContextIndex(st, cut)
	res.ctxIdx = ctxIdx

	// 3. Collect live ledger-covered entry IDs for D5 single ownership.
	ledgerCoveredIDs := map[string]bool{}
	if ls != nil {
		for _, r := range ls.Rules {
			if r == nil || r.MergedInto != "" || !r.Status.Live() {
				continue
			}
			ledgerCoveredIDs[r.ID] = true
			for _, bid := range r.BaseEvidenceIDs() {
				ledgerCoveredIDs[bid] = true
			}
		}
	}

	// 4. Gather P0-1 eligible candidates (LedgerRule first, then non-ledger-owned Entry).
	var eligible []*triggerCandidate

	if ls != nil {
		rules := ls.Sorted(func(r *ledger.LedgerRule) bool {
			if r == nil || r.MergedInto != "" || strings.TrimSpace(r.EffectiveText()) == "" {
				return false
			}
			if ls.IsLineageTombstoned(r.ID, r.BaseEvidenceIDs(), r.Text) {
				return false
			}
			// Only active/hard ledger rules correspond to wire "active" (stable/shifting); proposed is candidate.
			return r.Status == ledger.StatusActive || r.Status == ledger.StatusHard
		})
		for _, r := range rules {
			if cut != "" {
				if fs := triggerDayPrefix(r.FirstSeen); fs != "" && fs >= cut {
					continue
				}
			}
			if standingIDs[r.ID] {
				res.standingExcludedCount++
				continue
			}
			bucket, facet, ok := ledgerRuleTriggerBucket(r, st)
			if !ok {
				continue
			}
			admitTier, violCount := assessLedgerTriggerEligibility(st, ctxIdx, r, cut)
			if admitTier == triggerAdmitNone {
				continue
			}
			fields, scopes, promptQuotes := buildLedgerBasisFields(st, ctxIdx, r, cut)
			basis := entry.ComputeTriggerBasis(fields)
			lastSeen := triggerDayPrefix(r.LastEvidenceAt)
			if lv := triggerDayPrefix(r.LastViolationAt); lv > lastSeen {
				lastSeen = lv
			}
			rank := 910
			if r.Status == ledger.StatusHard {
				rank = 945
			} else if r.Kind == ledger.KindGuardrail {
				rank = 935
			}
			eligible = append(eligible, &triggerCandidate{
				ruleID:       r.ID,
				owner:        TriggerOwnerLedger,
				bucket:       bucket,
				facet:        facet,
				admitTier:    admitTier,
				firstSeen:    triggerDayPrefix(r.FirstSeen),
				lastSeen:     lastSeen,
				rank:         rank,
				priority:     computeLedgerPriority(r, violCount),
				violCount:    violCount,
				evCount:      r.EvidenceCount,
				textBytes:    len(strings.TrimSpace(r.EffectiveText())),
				fields:       fields,
				promptQuotes: promptQuotes,
				scopes:       scopes,
				basis:        basis,
				existing:     r.Triggers.Clone(),
				ledgerRule:   r,
			})
		}
	}

	if st != nil {
		entryIDs := make([]string, 0, len(st.Entries))
		for id := range st.Entries {
			entryIDs = append(entryIDs, id)
		}
		sort.Strings(entryIDs)
		for _, id := range entryIDs {
			e := st.Entries[id]
			if e == nil || !e.Live() {
				continue
			}
			// D5 single ownership: skip entries owned by a ledger rule.
			if strings.TrimSpace(e.LedgerRef) != "" || ledgerCoveredIDs[e.ID] {
				res.ledgerOwnedEntriesSkipped++
				if !opts.DryRun && e.Triggers != nil {
					target := e
					if opts.MutateEntry != nil {
						if mut := opts.MutateEntry(e.ID); mut != nil {
							target = mut
						}
					}
					target.Triggers = nil
					res.staleEntryTriggersCleared++
				}
				continue
			}
			if e.Status != entry.Stable && e.Status != entry.Shifting {
				continue
			}
			if entry.IsEphemeral(e) {
				continue
			}
			if cut != "" {
				if fs := triggerDayPrefix(e.First); fs != "" && fs >= cut {
					continue
				}
			}
			if standingIDs[e.ID] {
				res.standingExcludedCount++
				continue
			}
			bucket, facet, ok := entryTriggerBucket(e)
			if !ok {
				continue
			}
			admitTier, violCount := assessEntryTriggerEligibility(st, ctxIdx, e, cut)
			if admitTier == triggerAdmitNone {
				continue
			}
			fields, scopes, promptQuotes := buildEntryBasisFields(st, ctxIdx, e, cut)
			basis := entry.ComputeTriggerBasis(fields)
			eligible = append(eligible, &triggerCandidate{
				ruleID:       e.ID,
				owner:        TriggerOwnerEntry,
				bucket:       bucket,
				facet:        facet,
				admitTier:    admitTier,
				firstSeen:    triggerDayPrefix(e.First),
				lastSeen:     triggerDayPrefix(e.Last),
				rank:         memsrc.RankAsOf(e, cut),
				priority:     computeEntryPriority(e, violCount, cut),
				violCount:    violCount,
				evCount:      e.Count,
				textBytes:    len(strings.TrimSpace(e.Shown())),
				fields:       fields,
				promptQuotes: promptQuotes,
				scopes:       scopes,
				basis:        basis,
				existing:     e.Triggers.Clone(),
				entryObj:     e,
			})
		}
	}

	res.eligible = eligible
	// 5. Enforce population cap N <= maxPop, absolute per-facet cap <= floor(0.40 * maxPop)
	//    with scarce-first equal-share water-filling, and dedicated [界] reserve (P0-1 / §6.2).
	admitted, admByFacet, admGuardrails, admMaxShare, perFacetCap := selectTriggerPopulation(eligible, maxPop, maxShare, gReserve)
	res.admitted = admitted
	res.admittedByFacet = admByFacet
	res.admittedGuardrails = admGuardrails
	res.admittedMaxFacetShare = admMaxShare
	res.perFacetCap = perFacetCap
	return res
}

// TriggerCandidatePoolSummary returns read-only sets of pre-cutoff eligible rule IDs (before N<=400 cap)
// and admitted trigger candidate pool rule IDs (after water-filling & absolute per-facet cap), plus the
// standing ID set, using the exact same eligibility and selection logic as RuleTriggerCompiler (zero drift).
func TriggerCandidatePoolSummary(
	st *store.State,
	ls *ledger.State,
	opts TriggerCompileOptions,
) (eligibleIDs map[string]bool, admittedIDs map[string]bool, standingIDs map[string]bool) {
	opts.DryRun = true
	maxPop := opts.MaxPopulation
	if maxPop <= 0 {
		maxPop = DefaultTriggerMaxPopulation
	}
	maxShare := opts.MaxFacetShare
	if maxShare <= 0 {
		maxShare = DefaultTriggerMaxFacetShare
	}
	gReserve := opts.GuardrailReserve
	if gReserve <= 0 {
		gReserve = DefaultTriggerGuardrailReserve
	}
	cut := triggerDayPrefix(opts.AsOfDay)
	sel := collectAndSelectTriggerCandidates(st, ls, opts, cut, maxPop, maxShare, gReserve)

	eligibleIDs = make(map[string]bool, len(sel.eligible))
	for _, c := range sel.eligible {
		eligibleIDs[c.ruleID] = true
	}
	admittedIDs = make(map[string]bool, len(sel.admitted))
	for _, c := range sel.admitted {
		admittedIDs[c.ruleID] = true
	}
	return eligibleIDs, admittedIDs, sel.standingIDs
}

func compileRuleTriggers(
	ctx context.Context,
	st *store.State,
	ls *ledger.State,
	opts TriggerCompileOptions,
) (*TriggerCompileReport, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	maxPop := opts.MaxPopulation
	if maxPop <= 0 {
		maxPop = DefaultTriggerMaxPopulation
	}
	maxShare := opts.MaxFacetShare
	if maxShare <= 0 {
		maxShare = DefaultTriggerMaxFacetShare
	}
	gReserve := opts.GuardrailReserve
	if gReserve <= 0 {
		gReserve = DefaultTriggerGuardrailReserve
	}
	maxRuleRate := opts.MaxRuleRate
	if maxRuleRate <= 0 {
		maxRuleRate = DefaultTriggerMaxRuleRate
	}
	maxTotalRate := opts.MaxTotalRate
	if maxTotalRate <= 0 {
		maxTotalRate = DefaultTriggerMaxTotalRate
	}
	batchSize := opts.BatchSize
	if batchSize <= 0 {
		batchSize = DefaultTriggerBatchSize
	}
	tier := opts.Tier
	if tier == "" {
		tier = model.Small
	}
	detOnly := opts.DetOnly || opts.Model == nil
	cut := triggerDayPrefix(opts.AsOfDay)

	rep := &TriggerCompileReport{
		AsOfDay:         cut,
		DetOnly:         detOnly,
		DryRun:          opts.DryRun,
		AdmittedByFacet: map[string]int{},
		ActiveByFacet:   map[string]int{},
	}

	sel := collectAndSelectTriggerCandidates(st, ls, opts, cut, maxPop, maxShare, gReserve)
	rep.StandingExcludedCount = sel.standingExcludedCount
	rep.LedgerOwnedEntriesSkipped = sel.ledgerOwnedEntriesSkipped
	rep.StaleEntryTriggersCleared = sel.staleEntryTriggersCleared
	rep.EligibleBeforeCap = len(sel.eligible)
	rep.PerFacetCap = sel.perFacetCap

	var loweredCorpus []string
	if len(opts.CorpusTurns) > 0 {
		loweredCorpus = make([]string, 0, len(opts.CorpusTurns))
		for _, t := range opts.CorpusTurns {
			if tl := strings.ToLower(strings.TrimSpace(t)); tl != "" {
				loweredCorpus = append(loweredCorpus, tl)
			}
		}
	} else {
		loweredCorpus = sel.ctxIdx.corpusTurns
	}
	rep.CorpusTurnsCount = len(loweredCorpus)

	admitted := sel.admitted
	rep.AdmittedTotal = len(admitted)
	rep.AdmittedByFacet = sel.admittedByFacet
	rep.AdmittedGuardrails = sel.admittedGuardrails
	rep.AdmittedBehavioralTotal = len(admitted) - sel.admittedGuardrails
	rep.AdmittedMaxFacetShare = sel.admittedMaxFacetShare

	// 6. Partition admitted candidates into Basis cache hits vs. needing compilation (D8/D9).
	compiledSpecs := make([]*entry.TriggerSpec, len(admitted))
	var needModel []*triggerCandidate
	candIndex := make(map[string]int, len(admitted))
	for i, c := range admitted {
		candIndex[c.ruleID] = i
		ex := c.existing
		if ex != nil && ex.Source == entry.TriggerSourceUser {
			spec := ex.Clone()
			spec.V = entry.TriggerSpecVersion
			spec.Priority = entry.ClampTriggerPriority(spec.Priority)
			if spec.Priority == 0 {
				spec.Priority = c.priority
			}
			if len(loweredCorpus) > 0 && !spec.Demoted && len(spec.Clauses) > 0 {
				spec.EstRate = replayHitRate(loweredCorpus, spec.Clauses)
			}
			compiledSpecs[i] = spec
			rep.UserPreserved++
			continue
		}
		if !opts.ForceRecompile && ex != nil && ex.Basis == c.basis {
			if detOnly || ex.Source == entry.TriggerSourceModel {
				spec := ex.Clone()
				spec.V = entry.TriggerSpecVersion
				if len(loweredCorpus) > 0 && !spec.Demoted && len(spec.Clauses) > 0 {
					spec.EstRate = replayHitRate(loweredCorpus, spec.Clauses)
				}
				compiledSpecs[i] = spec
				rep.CacheHits++
				continue
			}
			// Model-enabled pass with cached det_fallback: eligible for model upgrade (D9).
		}
		if !detOnly {
			needModel = append(needModel, c)
		}
	}

	// 7. Model compilation path in bounded batches (0 calls when detOnly=true).
	modelRawByID := map[string][]entry.TriggerClause{}
	if !detOnly && len(needModel) > 0 {
		for start := 0; start < len(needModel); start += batchSize {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			end := min(len(needModel), start+batchSize)
			batch := needModel[start:end]
			resMap, err := compileTriggersWithModelBatch(ctx, opts.Model, tier, batch, &rep.ModelCalls)
			if err != nil {
				if errors.Is(err, model.ErrPaused) {
					return nil, err
				}
				if opts.Logf != nil {
					opts.Logf("trigger compile model batch failed (falling back to det_fallback): %v", err)
				}
				continue
			}
			for id, cls := range resMap {
				modelRawByID[id] = cls
			}
		}
	}

	// 8. Finalize each uncached candidate (model validation -> P0-3 per-rule replay -> det_fallback if needed).
	for i, c := range admitted {
		if compiledSpecs[i] != nil {
			continue
		}

		var (
			rawClauses []entry.TriggerClause
			source     string
			upgraded   bool
		)
		if !detOnly {
			if modelCls, ok := modelRawByID[c.ruleID]; ok {
				source = entry.TriggerSourceModel
				upgraded = c.existing != nil && c.existing.Source == entry.TriggerSourceDetFallback
				rawClauses = entry.SanitizeTriggerClauses(modelCls, entry.TriggerSanitizeOptions{
					ForbidMomentWords:  false,
					AllowAnti:          len(c.fields.ExplicitExceptions) > 0,
					AllowedAntiGrounds: c.fields.ExplicitExceptions,
				})
				// Bound wire size <= 280 B before replay.
				if w := entry.FitWireTriggerSpec(&entry.WireTriggerSpec{
					V:        entry.TriggerSpecVersion,
					Priority: c.priority,
					Clauses:  rawClauses,
				}); w != nil {
					rawClauses = w.Clauses
				} else {
					rawClauses = nil
				}
			}
		}
		if source == "" {
			source = entry.TriggerSourceDetFallback
			rawClauses = buildDetFallbackClauses(c)
			if w := entry.FitWireTriggerSpec(&entry.WireTriggerSpec{
				V:        entry.TriggerSpecVersion,
				Priority: c.priority,
				Clauses:  rawClauses,
			}); w != nil {
				rawClauses = w.Clauses
			} else {
				rawClauses = nil
			}
		}

		spec := &entry.TriggerSpec{
			V:        entry.TriggerSpecVersion,
			Priority: c.priority,
			Basis:    c.basis,
			Source:   source,
		}
		if len(rawClauses) == 0 {
			spec.Demoted = true
			spec.DemoteReason = entry.TriggerDemoteNoSpecific
			rep.DemotedNoTermsCount++
		} else {
			kept, rate, tightened, demoted := enforcePerRuleRateBudget(c, rawClauses, source, loweredCorpus, maxRuleRate)
			spec.EstRate = rate
			if tightened {
				rep.TightenedCount++
			}
			if demoted || len(kept) == 0 {
				spec.Clauses = nil
				spec.Demoted = true
				spec.DemoteReason = entry.TriggerDemoteRateExceeded
				rep.DemotedRateCount++
			} else {
				spec.Clauses = kept
			}
		}

		if source == entry.TriggerSourceModel {
			rep.CompiledModel++
			if upgraded {
				rep.ModelUpgrades++
			}
		} else {
			rep.CompiledDetFallback++
		}
		compiledSpecs[i] = spec
	}

	// 9. Enforce global total trigger rate budget Σ p̂_i <= 2.5 rules/turn (P0-3):
	//    When total exceeds maxTotalRate, demote active rules in descending EstRate order until within budget.
	for {
		sumRate := 0.0
		worstIdx := -1
		for i, sp := range compiledSpecs {
			if sp == nil || sp.Demoted || len(sp.Clauses) == 0 {
				continue
			}
			sumRate += sp.EstRate
			if worstIdx < 0 {
				worstIdx = i
				continue
			}
			ws := compiledSpecs[worstIdx]
			if sp.EstRate > ws.EstRate+1e-12 {
				worstIdx = i
			} else if math.Abs(sp.EstRate-ws.EstRate) <= 1e-12 {
				if sp.Priority < ws.Priority || (sp.Priority == ws.Priority && admitted[i].ruleID > admitted[worstIdx].ruleID) {
					worstIdx = i
				}
			}
		}
		if sumRate <= maxTotalRate+1e-12 || worstIdx < 0 {
			break
		}
		compiledSpecs[worstIdx].Clauses = nil
		compiledSpecs[worstIdx].Demoted = true
		compiledSpecs[worstIdx].DemoteReason = entry.TriggerDemoteBudgetCap
		rep.DemotedBudgetCount++
	}

	// 10. Post-budget behavioral facet ceiling check: enforce the same absolute per-facet hard cap
	//     <= floor(maxShare * maxPop) so active behavioral counts never exceed the per-facet cap
	//     and scarce facets never collapse the active population.
	activePerFacetCap := sel.perFacetCap
	for activePerFacetCap > 0 {
		activeFacetCounts := map[string]int{}
		maxFacet := ""
		maxCount := 0
		for i, sp := range compiledSpecs {
			if sp == nil || sp.Demoted || len(sp.Clauses) == 0 {
				continue
			}
			b := admitted[i].bucket
			if b == TriggerBucketGuardrail {
				continue
			}
			activeFacetCounts[b]++
		}
		for _, f := range behavioralTriggerFacets {
			if activeFacetCounts[f] > maxCount {
				maxCount = activeFacetCounts[f]
				maxFacet = f
			}
		}
		if maxCount <= activePerFacetCap || maxFacet == "" {
			break
		}
		// Demote the lowest-priority (highest EstRate tie-break) active rule in maxFacet.
		dropIdx := -1
		for i, sp := range compiledSpecs {
			if sp == nil || sp.Demoted || len(sp.Clauses) == 0 || admitted[i].bucket != maxFacet {
				continue
			}
			if dropIdx < 0 {
				dropIdx = i
				continue
			}
			ds := compiledSpecs[dropIdx]
			if sp.Priority < ds.Priority ||
				(sp.Priority == ds.Priority && sp.EstRate > ds.EstRate+1e-12) ||
				(sp.Priority == ds.Priority && math.Abs(sp.EstRate-ds.EstRate) <= 1e-12 && admitted[i].ruleID > admitted[dropIdx].ruleID) {
				dropIdx = i
			}
		}
		if dropIdx < 0 {
			break
		}
		compiledSpecs[dropIdx].Clauses = nil
		compiledSpecs[dropIdx].Demoted = true
		compiledSpecs[dropIdx].DemoteReason = entry.TriggerDemotePopulationCap
		rep.DemotedFacetBalanceCount++
	}

	// 11. Collect final statistics, validate det_fallback zero momentWords, and persist unless DryRun.
	var activeRates []float64
	rep.Compiled = make([]CompiledTriggerRule, 0, len(admitted))
	for i, c := range admitted {
		sp := compiledSpecs[i]
		wire := sp.ToWire()
		if sp.Source == entry.TriggerSourceDetFallback && wire != nil && entry.HasAnyMomentWord(wire.Clauses) {
			rep.DetFallbackMomentWordHits++
		}
		if wire != nil {
			rep.ActiveTotal++
			if c.bucket == TriggerBucketGuardrail {
				rep.ActiveGuardrails++
			} else {
				rep.ActiveByFacet[c.bucket]++
				rep.ActiveBehavioralTotal++
			}
			activeRates = append(activeRates, sp.EstRate)
			rep.SumEstRate += sp.EstRate
			if sp.EstRate > rep.MaxRuleEstRate {
				rep.MaxRuleEstRate = sp.EstRate
			}
		}
		rep.Compiled = append(rep.Compiled, CompiledTriggerRule{
			RuleID:    c.ruleID,
			Owner:     c.owner,
			Bucket:    c.bucket,
			Facet:     c.facet,
			FirstSeen: c.firstSeen,
			Rank:      c.rank,
			TextBytes: c.textBytes,
			Spec:      sp.Clone(),
			Wire:      wire,
		})

		if !opts.DryRun {
			if !triggerSpecEqual(c.existing, sp) {
				if c.owner == TriggerOwnerLedger && c.ledgerRule != nil {
					c.ledgerRule.Triggers = sp.Clone()
					rep.PersistedUpdates++
				} else if c.owner == TriggerOwnerEntry && c.entryObj != nil {
					target := c.entryObj
					if opts.MutateEntry != nil {
						if mut := opts.MutateEntry(c.entryObj.ID); mut != nil {
							target = mut
						}
					}
					target.Triggers = sp.Clone()
					rep.PersistedUpdates++
				}
			}
		}
	}
	rep.ActiveMaxFacetShare = computeMaxFacetShare(rep.ActiveByFacet, rep.ActiveBehavioralTotal)
	if len(activeRates) > 0 {
		sort.Float64s(activeRates)
		mid := len(activeRates) / 2
		if len(activeRates)%2 == 1 {
			rep.MedianRuleEstRate = activeRates[mid]
		} else {
			rep.MedianRuleEstRate = (activeRates[mid-1] + activeRates[mid]) / 2
		}
	}
	return rep, nil
}

func triggerSpecEqual(a, b *entry.TriggerSpec) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	ba, err1 := json.Marshal(a)
	bb, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && string(ba) == string(bb)
}

// CompileIncrementalTriggers runs the shared budgeted DNF trigger compiler incrementally over c.St and ls
// (Opus D8: exact same compilation function and Basis cache as `backfill-triggers`).
func (c *Curator) CompileIncrementalTriggers(
	ctx context.Context,
	ls *ledger.State,
	opts TriggerCompileOptions,
) (*TriggerCompileReport, error) {
	if c == nil || c.St == nil || c.St.S == nil {
		return nil, errors.New("compile triggers: nil curator or store")
	}
	if opts.Model == nil && !opts.DetOnly {
		opts.Model = c.Model
	}
	if opts.Tier == "" {
		opts.Tier = tier(c.Cfg.DailyTier)
	}
	if opts.MutateEntry == nil {
		opts.MutateEntry = c.St.MutateEntry
	}
	if opts.Logf == nil {
		opts.Logf = c.logf
	}
	if opts.ResidentBytes <= 0 {
		opts.ResidentBytes = memsrc.ClampResidentBytes(c.Cfg.ResidentBytes)
	}
	if opts.LedgerPolicy == nil {
		pol := c.Cfg.LedgerPolicy()
		opts.LedgerPolicy = &pol
	}
	return NewRuleTriggerCompiler(opts).Compile(ctx, c.St.S, ls)
}
