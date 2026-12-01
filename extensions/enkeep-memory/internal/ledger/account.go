package ledger

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// Accounting thresholds (v0.5 §2.3 & §2.4).
const (
	PromoteActiveMinDays     = 2    // extracted rules auto-promote proposed -> active at >= 2 distinct days
	RecentViolationDays      = 14   // rolling window (inclusive) for RecentViol14d
	PromoteHardRecentViol    = 2    // RecentViol14d >= 2 triggers rule_promote_hard / rule_sharpen
	PromoteHardTotalViol     = 3    // ViolationCount >= 3 across >= 2 days also triggers rule_promote_hard
	PromoteHardTotalViolDays = 2    // distinct violation days paired with PromoteHardTotalViol
	CounterDemoteWindowDays  = 20   // recent active days window for counter-example evaluation
	CounterDemoteMinCount    = 3    // Clock A requires >= 3 real counters
	CounterDemoteMinShare    = 0.25 // ... AND >= 25% share to demote active (or propose demote on hard)
	SameRuleTextJaccard      = 0.72 // deterministic fallback match threshold when ledger_ref is omitted
	MaxStoredSightings       = 40   // bound stored violation/counter event history per rule
)

// ObservationEvent is one normalized observation, correction, counter-example, or seed entering the ledger.
type ObservationEvent struct {
	EntryID         string   // L0 entry ID or seed identifier (deduplicated per rule)
	LedgerRef       string   // existing LedgerRule ID when matched by daily extraction or mapping
	Rel             string   // reinforce | violation | counter (empty infers from IsViolation)
	Kind            RuleKind // rule | guardrail | cognitive_pattern (default KindRule)
	Scope           string   // "global" | "project:<name>" | "runtime:<name>"
	Polarity        string   // act | check | communicate | route
	Text            string   // canonical rule wording
	CompactText     string   // optional compact wording
	Exception       string   // explicit exception clause, when stated
	Day             string   // YYYY-MM-DD local date of the sighting
	Scene           string   // distinct scene token (e.g. "p:<project>", "s:<source>", or unit ref)
	Quote           string   // user's verbatim quote (used in proposals, never translated)
	Origin          string   // extracted | seed_confirmed | seed_hypothesis | user_authored | corroborated_clue
	Hard            bool     // explicit hard flag (seed_hard or user-confirmed hard)
	GuardrailExempt bool     // true for pure anti-misread interaction guardrails
	Categories      []string // sensitive categories when payload discloses private facts
	OriginSpace     string   // restricted space slug when applicable
	Subjects        []string // retrieval subjects for memory.entries
	IsViolation     bool     // true when sighting is a user correction / rule violation
	UserConfirmed   bool     // true when directly authored or confirmed by the user
	Provenance      string   // external provenance label (e.g. seed:<source>/<id>)
}

// AccountResult reports what Record changed and any high-leverage confirmation proposals generated.
type AccountResult struct {
	RuleID    string
	Created   bool
	Matched   bool
	Promoted  bool
	Demoted   bool
	Proposals []RuleProposal
}

// Record deterministically accounts ev into s as of asOfDay (YYYY-MM-DD; defaults to ev.Day or UTC today).
// Matching follows LedgerRef (including MergedInto chains) first, then exact/high-similarity text match of the
// same Kind and Scope, creating a new LedgerRule only when no live match exists.
func Record(s *State, ev ObservationEvent, asOfDay string) AccountResult {
	var res AccountResult
	if s == nil {
		return res
	}
	s.init()
	ev.Text = strings.TrimSpace(ev.Text)
	if ev.Text == "" && strings.TrimSpace(ev.LedgerRef) == "" {
		return res
	}
	day := strings.TrimSpace(ev.Day)
	asOf := strings.TrimSpace(asOfDay)
	if asOf == "" {
		asOf = day
	}
	if asOf == "" {
		asOf = time.Now().UTC().Format("2006-01-02")
	}
	if day == "" {
		day = asOf
	}
	kind := ev.Kind
	if !kind.Valid() {
		kind = KindRule
	}
	scope := normalizeScope(ev.Scope)
	pol := NormalizePolarity(ev.Polarity)
	rel := NormalizeRel(ev.Rel)
	if rel == "" {
		if ev.IsViolation {
			rel = RelViolation
		} else {
			rel = RelReinforce
		}
	}
	origin := strings.TrimSpace(ev.Origin)
	if origin == "" {
		origin = OriginExtracted
	}

	// 1. Resolve target rule: explicit LedgerRef (following MergedInto) > provenance > text match.
	r := findTargetRule(s, ev, kind, scope)
	if r != nil {
		res.Matched = true
	} else {
		if ev.Text == "" {
			return res
		}
		id := RuleID(kind, scope, ev.Text)
		if existing := s.Resolve(id); existing != nil && existing.Status != StatusRetired {
			r = existing
			res.Matched = true
		} else {
			r = &LedgerRule{
				ID:             id,
				Kind:           kind,
				Scope:          scope,
				Polarity:       pol,
				Text:           ev.Text,
				CompactText:    strings.TrimSpace(ev.CompactText),
				Exception:      strings.TrimSpace(ev.Exception),
				Status:         initialStatus(kind, origin, ev.Hard, ev.UserConfirmed),
				Origin:         origin,
				FirstSeen:      day,
				LastEvidenceAt: day,
				Provenance:     strings.TrimSpace(ev.Provenance),
			}
			applyAuthorityMetadata(r, origin, ev.Hard, ev.UserConfirmed, day)
			applyGuardrailAndSensitivity(r, ev.GuardrailExempt, ev.Categories, ev.OriginSpace)
			s.Rules[r.ID] = r
			res.Created = true
		}
	}
	res.RuleID = r.ID

	// Upgrade metadata on matched rule without violating T0 UserEdited lock.
	if res.Matched {
		if r.Polarity == "" && pol != "" {
			r.Polarity = pol
		}
		if r.Exception == "" && strings.TrimSpace(ev.Exception) != "" {
			r.Exception = strings.TrimSpace(ev.Exception)
		}
		if !r.UserEdited && r.CompactText == "" && strings.TrimSpace(ev.CompactText) != "" {
			r.CompactText = strings.TrimSpace(ev.CompactText)
		}
		if r.Provenance == "" && strings.TrimSpace(ev.Provenance) != "" {
			r.Provenance = strings.TrimSpace(ev.Provenance)
		}
		// A user-confirmed seed or direct user confirmation upgrades a matched proposed/active rule.
		if origin == OriginSeedConfirmed || origin == OriginUserAuthored || ev.UserConfirmed {
			if r.Status == StatusProposed || r.Status == StatusDemoted {
				r.Status = StatusActive
				res.Promoted = true
			}
			if ev.Hard && r.Status != StatusHard {
				r.Status = StatusHard
				res.Promoted = true
			}
			applyAuthorityMetadata(r, origin, ev.Hard, ev.UserConfirmed, day)
		}
		if ev.GuardrailExempt && r.Kind == KindGuardrail {
			applyGuardrailAndSensitivity(r, true, ev.Categories, ev.OriginSpace)
		} else if !r.GuardrailExempt {
			r.Categories = addSortedUnique(r.Categories, ev.Categories...)
			if r.OriginSpace == "" && strings.TrimSpace(ev.OriginSpace) != "" {
				r.OriginSpace = strings.TrimSpace(ev.OriginSpace)
			}
		}
	}
	r.Subjects = addUnique(r.Subjects, ev.Subjects...)

	// 2. Deterministic accumulator updates (Go-computed, deduplicated by sighting ID).
	evID := strings.TrimSpace(ev.EntryID)
	if evID == "" {
		evID = syntheticSightingID(r.ID, rel, day, ev.Scene, ev.Quote, ev.Text)
	}
	scene := strings.TrimSpace(ev.Scene)

	switch rel {
	case RelCounter:
		r.CounterIDs = addUnique(r.CounterIDs, evID)
		r.CounterCount = max(r.CounterCount, len(r.CounterIDs))
		if day != "" {
			r.CounterDays = addSortedUnique(r.CounterDays, day)
		}
		r.CounterEvents = appendSighting(r.CounterEvents, SightingEvent{ID: evID, Day: day, Quote: clipRunes(ev.Quote, 140)})
	case RelViolation:
		// A violation is both an evidence sighting showing the rule still applies and a recorded violation.
		r.EvidenceIDs = addUnique(r.EvidenceIDs, evID)
		r.EvidenceCount = max(r.EvidenceCount, len(r.EvidenceIDs))
		r.ViolationIDs = addUnique(r.ViolationIDs, evID)
		r.ViolationCount = max(r.ViolationCount, len(r.ViolationIDs))
		if day != "" {
			r.DistinctDays = addSortedUnique(r.DistinctDays, day)
			r.ViolationDays = addSortedUnique(r.ViolationDays, day)
			if r.FirstSeen == "" || day < r.FirstSeen {
				r.FirstSeen = day
			}
			if day > r.LastEvidenceAt {
				r.LastEvidenceAt = day
			}
			if day > r.LastViolationAt {
				r.LastViolationAt = day
			}
		}
		if scene != "" {
			r.DistinctScenes = addSortedUnique(r.DistinctScenes, scene)
		}
		r.ViolationEvents = appendSighting(r.ViolationEvents, SightingEvent{ID: evID, Day: day, Quote: clipRunes(ev.Quote, 140)})
	default: // RelReinforce
		r.EvidenceIDs = addUnique(r.EvidenceIDs, evID)
		r.EvidenceCount = max(r.EvidenceCount, len(r.EvidenceIDs))
		if day != "" {
			r.DistinctDays = addSortedUnique(r.DistinctDays, day)
			if r.FirstSeen == "" || day < r.FirstSeen {
				r.FirstSeen = day
			}
			if day > r.LastEvidenceAt {
				r.LastEvidenceAt = day
			}
		}
		if scene != "" {
			r.DistinctScenes = addSortedUnique(r.DistinctScenes, scene)
		}
	}

	// 3. Recompute rolling 14-day violation count.
	r.RecentViol14d = CountRecentViolations(r, asOf, RecentViolationDays)

	// 4. Auto-promote extracted/corroborated proposed rules once backed by >= 2 distinct active days.
	// Seed hypotheses (OriginSeedHypothesis) stay StatusProposed until explicitly confirmed by the user.
	if r.Status == StatusProposed && r.Origin != OriginSeedHypothesis && len(r.DistinctDays) >= PromoteActiveMinDays {
		if r.Kind != KindGuardrail {
			r.Status = StatusActive
			if r.ConfirmedBy == "" {
				r.ConfirmedBy = "evidence_auto"
				r.ConfirmedAt = asOf
			}
			res.Promoted = true
		}
	}

	// 5. Generate high-leverage confirmation proposals.
	if res.Created && r.Kind == KindGuardrail && r.Status == StatusProposed {
		res.Proposals = append(res.Proposals, RuleProposal{
			Kind:   PropGuardrailNew,
			RuleID: r.ID,
			Title:  "确认新的防误读边界：" + clipRunes(r.EffectiveText(), 48),
			Detail: fmt.Sprintf("提炼到新的防误读边界（%s），确认后将进入常驻 [界] 保底槽。", r.ID),
			Quotes: nonEmptySlice(clipRunes(ev.Quote, 140)),
			Day:    asOf,
		})
	}
	if rel == RelViolation {
		if r.Status != StatusHard && r.Status != StatusRetired {
			if r.RecentViol14d >= PromoteHardRecentViol ||
				(len(r.ViolationDays) >= PromoteHardTotalViolDays && r.ViolationCount >= PromoteHardTotalViol) {
				res.Proposals = append(res.Proposals, RuleProposal{
					Kind:   PropRulePromoteHard,
					RuleID: r.ID,
					Title:  "升级为硬红线规则：" + clipRunes(r.EffectiveText(), 48),
					Detail: fmt.Sprintf("近 14 天违规 %d 次（累计 %d 次 / %d 天），建议升级为【硬】规则并优先进入常驻。",
						r.RecentViol14d, r.ViolationCount, len(r.ViolationDays)),
					Quotes: recentViolationQuotes(r, 3),
					Day:    asOf,
				})
			}
		} else if r.Status == StatusHard && r.RecentViol14d >= PromoteHardRecentViol {
			res.Proposals = append(res.Proposals, RuleProposal{
				Kind:   PropRuleSharpen,
				RuleID: r.ID,
				Title:  "强化硬红线规则措辞：" + clipRunes(r.EffectiveText(), 48),
				Detail: fmt.Sprintf("已是【硬】规则但近 14 天仍违规 %d 次，建议结合最新纠错原话强化措辞。", r.RecentViol14d),
				Quotes: recentViolationQuotes(r, 3),
				Day:    asOf,
			})
		}
	}

	s.UpdatedAt = asOf
	return res
}

func initialStatus(kind RuleKind, origin string, hard, userConfirmed bool) RuleStatus {
	if origin == OriginSeedHypothesis {
		return StatusProposed
	}
	if origin == OriginSeedConfirmed || origin == OriginUserAuthored || userConfirmed {
		if hard {
			return StatusHard
		}
		return StatusActive
	}
	if kind == KindGuardrail {
		return StatusProposed
	}
	return StatusProposed
}

func applyAuthorityMetadata(r *LedgerRule, origin string, hard, userConfirmed bool, day string) {
	switch {
	case origin == OriginSeedConfirmed:
		if r.ConfirmedBy == "" {
			r.ConfirmedBy = "seed"
		}
		if r.ConfirmedAt == "" {
			r.ConfirmedAt = day
		}
		if hard && r.HardReason == "" {
			r.HardReason = HardSeedHard
		}
	case origin == OriginUserAuthored || userConfirmed:
		r.ConfirmedBy = "user"
		if r.ConfirmedAt == "" {
			r.ConfirmedAt = day
		}
		if hard {
			r.HardReason = HardUserConfirmed
		}
	}
}

func applyGuardrailAndSensitivity(r *LedgerRule, wantExempt bool, cats []string, originSpace string) {
	if r.Kind == KindGuardrail && wantExempt && len(cats) == 0 && len(entry.PayloadCategories(entry.Persona, r.Text)) == 0 {
		r.GuardrailExempt = true
		r.Categories = nil
		r.OriginSpace = ""
		return
	}
	r.Categories = addSortedUnique(r.Categories, cats...)
	if r.OriginSpace == "" {
		r.OriginSpace = strings.TrimSpace(originSpace)
	}
}

func findTargetRule(s *State, ev ObservationEvent, kind RuleKind, scope string) *LedgerRule {
	if ref := strings.TrimSpace(ev.LedgerRef); ref != "" {
		if r := s.Resolve(ref); r != nil && r.Status != StatusRetired {
			return r
		}
	}
	if prov := strings.TrimSpace(ev.Provenance); prov != "" {
		for _, r := range s.Sorted(nil) {
			if r.MergedInto == "" && r.Status != StatusRetired && r.Provenance == prov {
				return r
			}
		}
	}
	if ev.Text == "" {
		return nil
	}
	q := norm.Q(ev.Text)
	var best *LedgerRule
	bestSim := SameRuleTextJaccard
	for _, r := range s.Sorted(nil) {
		if r.MergedInto != "" || r.Status == StatusRetired || r.Kind != kind {
			continue
		}
		if normalizeScope(r.Scope) != scope {
			continue
		}
		if q != "" && (norm.Q(r.Text) == q || (r.CompactText != "" && norm.Q(r.CompactText) == q)) {
			return r
		}
		sim := norm.Jaccard(r.Text, ev.Text)
		if r.CompactText != "" {
			if cs := norm.Jaccard(r.CompactText, ev.Text); cs > sim {
				sim = cs
			}
		}
		if sim >= bestSim {
			best, bestSim = r, sim
		}
	}
	return best
}

func syntheticSightingID(ruleID, rel, day, scene, quote, text string) string {
	return fmt.Sprintf("syn:%s:%s:%s:%s", rel, day, RuleID(KindRule, scene, quote+"|"+text), ruleID)
}

func appendSighting(events []SightingEvent, ev SightingEvent) []SightingEvent {
	for i := range events {
		if events[i].ID == ev.ID {
			if events[i].Quote == "" && ev.Quote != "" {
				events[i].Quote = ev.Quote
			}
			return events
		}
	}
	events = append(events, ev)
	if len(events) > MaxStoredSightings {
		events = slices.Clone(events[len(events)-MaxStoredSightings:])
	}
	return events
}

// CountRecentViolations deterministically counts violation sightings within the inclusive rolling window
// [asOfDay-(windowDays-1), asOfDay]. Uses ViolationEvents when recorded and falls back to ViolationDays.
func CountRecentViolations(r *LedgerRule, asOfDay string, windowDays int) int {
	if r == nil {
		return 0
	}
	if windowDays <= 0 {
		windowDays = RecentViolationDays
	}
	asOf := strings.TrimSpace(asOfDay)
	if asOf == "" {
		asOf = r.LastViolationAt
	}
	if asOf == "" {
		asOf = r.LastEvidenceAt
	}
	if asOf == "" {
		return 0
	}
	from := dayAdd(asOf, -(windowDays - 1))
	if len(r.ViolationEvents) > 0 {
		n := 0
		for _, ev := range r.ViolationEvents {
			if ev.Day != "" && ev.Day >= from && ev.Day <= asOf {
				n++
			}
		}
		return n
	}
	n := 0
	for _, d := range r.ViolationDays {
		if d >= from && d <= asOf {
			n++
		}
	}
	return n
}

// RecomputeRecentViolations refreshes RecentViol14d across all rules in s as of asOfDay.
func RecomputeRecentViolations(s *State, asOfDay string) {
	if s == nil {
		return
	}
	for _, r := range s.Rules {
		if r == nil {
			continue
		}
		r.RecentViol14d = CountRecentViolations(r, asOfDay, RecentViolationDays)
	}
}

func recentViolationQuotes(r *LedgerRule, limit int) []string {
	var out []string
	for i := len(r.ViolationEvents) - 1; i >= 0 && len(out) < limit; i-- {
		q := strings.TrimSpace(r.ViolationEvents[i].Quote)
		if q != "" && !slices.Contains(out, q) {
			out = append(out, q)
		}
	}
	return out
}

func nonEmptySlice(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return []string{strings.TrimSpace(s)}
}

// EvaluateCounters enforces Clock A counter-example demotion (v0.5 §2.4):
//   - Ledger rules NEVER transition to dormant from quiet days alone;
//   - When recent 20 active days have >= 3 real counter-examples representing >= 25% of sightings:
//   - StatusActive transitions to StatusDemoted;
//   - StatusHard is NOT auto-demoted; instead a rule_reconcile confirmation proposal is emitted.
func EvaluateCounters(r *LedgerRule, activeDays []string, asOfDay string) (demoted bool, prop *RuleProposal) {
	if r == nil || r.MergedInto != "" || r.Status == StatusRetired || r.Status == StatusDemoted {
		return false, nil
	}
	if r.CounterCount < CounterDemoteMinCount {
		return false, nil
	}
	cutoff := recentActiveCutoff(activeDays, asOfDay, CounterDemoteWindowDays)
	recentCounters := countSightingsSince(r.CounterEvents, r.CounterDays, cutoff, asOfDay)
	if recentCounters < CounterDemoteMinCount {
		return false, nil
	}
	recentEv := countDaysSince(r.DistinctDays, cutoff, asOfDay)
	if recentEv == 0 && len(r.ViolationEvents) > 0 {
		recentEv = countSightingsSince(r.ViolationEvents, r.ViolationDays, cutoff, asOfDay)
	}
	total := recentEv + recentCounters
	if total == 0 || float64(recentCounters) < CounterDemoteMinShare*float64(total) {
		return false, nil
	}
	if r.Status == StatusHard {
		return false, &RuleProposal{
			Kind:   PropRuleReconcile,
			RuleID: r.ID,
			Title:  "硬红线规则出现多条反例，是否降级：" + clipRunes(r.EffectiveText(), 42),
			Detail: fmt.Sprintf("近 %d 活跃日内出现 %d 条反例（占比 %.0f%%），硬规则不会自动退场；过期默认维持生效。",
				CounterDemoteWindowDays, recentCounters, float64(recentCounters)*100/float64(total)),
			Day: asOfDay,
		}
	}
	if r.Status == StatusActive {
		r.Status = StatusDemoted
		return true, nil
	}
	return false, nil
}

func recentActiveCutoff(activeDays []string, asOfDay string, n int) string {
	if len(activeDays) == 0 || n <= 0 {
		return ""
	}
	i := sort.SearchStrings(activeDays, asOfDay)
	if i < len(activeDays) && activeDays[i] == asOfDay {
		i++
	}
	if i == 0 {
		return ""
	}
	start := i - n
	if start < 0 {
		start = 0
	}
	return activeDays[start]
}

func countSightingsSince(events []SightingEvent, days []string, cutoff, asOf string) int {
	inWin := func(d string) bool {
		if d == "" {
			return false
		}
		if cutoff != "" && d < cutoff {
			return false
		}
		if asOf != "" && d > asOf {
			return false
		}
		return true
	}
	if len(events) > 0 {
		n := 0
		for _, ev := range events {
			if inWin(ev.Day) {
				n++
			}
		}
		return n
	}
	n := 0
	for _, d := range days {
		if inWin(d) {
			n++
		}
	}
	return n
}

func countDaysSince(days []string, cutoff, asOf string) int {
	n := 0
	for _, d := range days {
		if d == "" {
			continue
		}
		if cutoff != "" && d < cutoff {
			continue
		}
		if asOf != "" && d > asOf {
			continue
		}
		n++
	}
	return n
}

// AccountFromEntry translates an L0 entry into an ObservationEvent and records it in s.
func AccountFromEntry(s *State, e *entry.Entry, rel, asOfDay string) AccountResult {
	return AccountFromEntryWith(s, nil, e, rel, asOfDay)
}

// AccountFromEntryWith is like AccountFromEntry, resolving externalized Evidence quotes via st when provided.
func AccountFromEntryWith(s *State, st *store.State, e *entry.Entry, rel, asOfDay string) AccountResult {
	if s == nil || e == nil || !e.Live() {
		return AccountResult{}
	}
	kind := RuleKindOfEntry(e)
	scope := entryScopeString(e)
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
	if scope != "global" && scene == "" {
		scene = scope
	}
	isViolation := e.Facet == entry.Interaction &&
		(strings.EqualFold(e.Type, "correction") || strings.TrimSpace(e.Rejected) != "")
	hard := (e.Seed != nil && e.Seed.Hard && origin == OriginSeedConfirmed) || e.Pinned

	return Record(s, ObservationEvent{
		EntryID:         e.ID,
		LedgerRef:       e.LedgerRef,
		Rel:             rel,
		Kind:            kind,
		Scope:           scope,
		Text:            e.Shown(),
		Exception:       e.Exception,
		Day:             day,
		Scene:           scene,
		Quote:           quote,
		Origin:          origin,
		Hard:            hard,
		GuardrailExempt: entry.IsGuardrailExempt(e),
		Categories:      e.Cats(),
		OriginSpace:     e.OriginSpace,
		IsViolation:     isViolation,
		UserConfirmed:   userConfirmed,
	}, asOfDay)
}

// AbsorbSeed absorbs a seed rule or guardrail into the ledger under the v0.5 two-tier seed protocol (§3.1):
//   - user_confirmed: guardrail -> StatusActive (GuardrailExempt when non-sensitive); rule -> StatusHard (if hard) or StatusActive;
//   - hypothesis: ALWAYS StatusProposed (0 resident injection until user confirmation).
func AbsorbSeed(s *State, seedEntryID, seedKind, text, scope, polarity, confirmed, provenance string, hard, isHypothesis bool, cats []string, nowDay string) AccountResult {
	kind := KindRule
	guardrailExempt := false
	switch strings.ToLower(strings.TrimSpace(seedKind)) {
	case "guardrail":
		kind = KindGuardrail
		guardrailExempt = len(cats) == 0 && len(entry.PayloadCategories(entry.Persona, text)) == 0
	case "cognitive_pattern":
		kind = KindCognitivePattern
	}
	origin := OriginSeedConfirmed
	userConfirmed := true
	if isHypothesis {
		origin = OriginSeedHypothesis
		userConfirmed = false
		hard = false
	}
	day := strings.TrimSpace(confirmed)
	if day == "" {
		day = strings.TrimSpace(nowDay)
	}
	return Record(s, ObservationEvent{
		EntryID:         seedEntryID,
		Rel:             RelReinforce,
		Kind:            kind,
		Scope:           scope,
		Polarity:        polarity,
		Text:            text,
		Day:             day,
		Scene:           "seed",
		Origin:          origin,
		Hard:            hard,
		GuardrailExempt: guardrailExempt,
		Categories:      cats,
		UserConfirmed:   userConfirmed,
		Provenance:      provenance,
	}, nowDay)
}

// RuleKindOfEntry infers the LedgerRule kind for an L0 entry.
func RuleKindOfEntry(e *entry.Entry) RuleKind {
	if e == nil {
		return KindRule
	}
	if entry.IsGuardrailExempt(e) {
		return KindGuardrail
	}
	t := strings.ToLower(strings.TrimSpace(e.Type))
	switch t {
	case "guardrail", "boundary", "anti_misread":
		return KindGuardrail
	case "cognitive_pattern", "communication_pattern":
		return KindCognitivePattern
	}
	if e.Seed != nil && strings.EqualFold(e.Seed.Kind, "guardrail") {
		return KindGuardrail
	}
	return KindRule
}

func entryScopeString(e *entry.Entry) string {
	if e == nil || len(e.Scopes) == 0 {
		return "global"
	}
	for _, sc := range e.Scopes {
		if sc.Kind == entry.ScopeGlobal {
			return "global"
		}
	}
	sc := e.Scopes[0]
	if sc.Kind != "" && strings.TrimSpace(sc.Name) != "" {
		return sc.Kind + ":" + strings.TrimSpace(sc.Name)
	}
	return "global"
}

// ConfirmRule promotes a proposed or demoted rule to active (or hard when hard==true).
func (s *State) ConfirmRule(id, by, at string, hard bool) bool {
	r := s.Resolve(id)
	if r == nil || r.Status == StatusRetired {
		return false
	}
	if hard {
		r.Status = StatusHard
		if r.HardReason == "" {
			r.HardReason = HardUserConfirmed
		}
	} else if r.Status != StatusHard {
		r.Status = StatusActive
	}
	if by != "" {
		r.ConfirmedBy = by
	}
	if at != "" {
		r.ConfirmedAt = at
		s.UpdatedAt = at
	}
	return true
}

// PromoteHard promotes a live rule to StatusHard with reason and updates timestamps.
func (s *State) PromoteHard(id, reason, at string) bool {
	r := s.Resolve(id)
	if r == nil || r.Status == StatusRetired {
		return false
	}
	r.Status = StatusHard
	if reason != "" {
		r.HardReason = reason
	}
	if at != "" {
		r.ConfirmedAt = at
		s.UpdatedAt = at
	}
	return true
}

// DemoteRule steps a live rule down to StatusDemoted.
func (s *State) DemoteRule(id, at string) bool {
	r := s.Resolve(id)
	if r == nil || r.Status == StatusRetired {
		return false
	}
	r.Status = StatusDemoted
	if at != "" {
		s.UpdatedAt = at
	}
	return true
}

// RetireRule retires a rule (e.g. user rejected it).
func (s *State) RetireRule(id, at string) bool {
	r := s.Resolve(id)
	if r == nil {
		return false
	}
	r.Status = StatusRetired
	if at != "" {
		s.UpdatedAt = at
	}
	return true
}

// EditRuleText locks the rule wording as user-edited (T0); curation compression will not overwrite it.
func (s *State) EditRuleText(id, newText, at string) bool {
	r := s.Resolve(id)
	newText = strings.TrimSpace(newText)
	if r == nil || newText == "" {
		return false
	}
	r.Text = newText
	r.CompactText = newText
	r.UserEdited = true
	if at != "" {
		s.UpdatedAt = at
	}
	return true
}

// MergeRules folds dropIDs into keepID, preserving the union of evidence, days, scenes, violations,
// and counters without overwriting a T0 UserEdited rule's wording or merging away UserEdited rules.
func (s *State) MergeRules(keepID string, dropIDs []string, mergedText, compactText, exception string, poles []Pole, asOfDay string) error {
	keep := s.Resolve(keepID)
	if keep == nil || keep.Status == StatusRetired {
		return fmt.Errorf("ledger merge: keep rule %q not found", keepID)
	}
	mergedCount := 0
	for _, did := range dropIDs {
		d := s.Resolve(did)
		if d == nil || d.ID == keep.ID || d.Status == StatusRetired || d.UserEdited {
			continue
		}
		keep.EvidenceIDs = addUnique(keep.EvidenceIDs, d.EvidenceIDs...)
		keep.DistinctDays = addSortedUnique(keep.DistinctDays, d.DistinctDays...)
		keep.DistinctScenes = addSortedUnique(keep.DistinctScenes, d.DistinctScenes...)
		keep.ViolationIDs = addUnique(keep.ViolationIDs, d.ViolationIDs...)
		keep.ViolationDays = addSortedUnique(keep.ViolationDays, d.ViolationDays...)
		for _, ve := range d.ViolationEvents {
			keep.ViolationEvents = appendSighting(keep.ViolationEvents, ve)
		}
		keep.CounterIDs = addUnique(keep.CounterIDs, d.CounterIDs...)
		keep.CounterDays = addSortedUnique(keep.CounterDays, d.CounterDays...)
		for _, ce := range d.CounterEvents {
			keep.CounterEvents = appendSighting(keep.CounterEvents, ce)
		}
		keep.Subjects = addUnique(keep.Subjects, d.Subjects...)
		if d.FirstSeen != "" && (keep.FirstSeen == "" || d.FirstSeen < keep.FirstSeen) {
			keep.FirstSeen = d.FirstSeen
		}
		if d.LastEvidenceAt > keep.LastEvidenceAt {
			keep.LastEvidenceAt = d.LastEvidenceAt
		}
		if d.LastViolationAt > keep.LastViolationAt {
			keep.LastViolationAt = d.LastViolationAt
		}
		if d.Status == StatusHard && keep.Status != StatusHard {
			keep.Status = StatusHard
			if keep.HardReason == "" {
				keep.HardReason = d.HardReason
			}
		} else if d.Status == StatusActive && keep.Status == StatusProposed {
			keep.Status = StatusActive
		}
		if keep.Polarity == "" && d.Polarity != "" {
			keep.Polarity = d.Polarity
		}
		if keep.Exception == "" && d.Exception != "" {
			keep.Exception = d.Exception
		}
		if len(keep.Poles) == 0 && len(d.Poles) > 0 {
			keep.Poles = cleanPoles(d.Poles)
		}
		d.Status = StatusRetired
		d.MergedInto = keep.ID
		mergedCount++
	}
	if mergedCount == 0 {
		return nil
	}
	keep.EvidenceCount = max(keep.EvidenceCount, len(keep.EvidenceIDs))
	keep.ViolationCount = max(keep.ViolationCount, len(keep.ViolationIDs))
	keep.CounterCount = max(keep.CounterCount, len(keep.CounterIDs))
	keep.RecentViol14d = CountRecentViolations(keep, asOfDay, RecentViolationDays)
	if !keep.UserEdited {
		if t := strings.TrimSpace(mergedText); t != "" {
			keep.Text = t
		}
		if ct := strings.TrimSpace(compactText); ct != "" {
			keep.CompactText = ct
		}
	}
	if ex := strings.TrimSpace(exception); ex != "" && keep.Exception == "" {
		keep.Exception = ex
	}
	if ps := cleanPoles(poles); len(ps) == 2 {
		keep.Poles = ps
	}
	if asOfDay != "" {
		s.UpdatedAt = asOfDay
	}
	return nil
}

// CorroboratedS6Candidates returns stable, non-ops S6 assistant_note universal collaboration rules
// that have earned safe ledger backflow (v0.5 §2.3): count >= 5 across >= 3 active days, or backed by
// at least one T1 direct user evidence / user "right" verdict. S6 never receives UserOwned privilege.
func CorroboratedS6Candidates(st *store.State) []*entry.Entry {
	if st == nil {
		return nil
	}
	var out []*entry.Entry
	for _, e := range st.Entries {
		if e == nil || !e.Live() || !entry.IsAssistantNote(e.Origin) {
			continue
		}
		if e.Facet != entry.Interaction || entry.IsOpsRunbookEntry(e) || entry.ClassifyOpsRunbook(e) || entry.IsEphemeral(e) {
			continue
		}
		if len(e.Cats()) > 0 && !entry.IsGuardrailExempt(e) {
			continue
		}
		highStability := e.Count >= 5 && len(e.ActiveDays) >= 3
		corroborated := hasDirectT1OrUserVerdict(e)
		if highStability || corroborated {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func hasDirectT1OrUserVerdict(e *entry.Entry) bool {
	for i := len(e.Verdicts) - 1; i >= 0; i-- {
		if e.Verdicts[i].By == "user" {
			return e.Verdicts[i].Mark == "right"
		}
	}
	for _, ev := range e.Evidence {
		if ev.Authority.IsDirectUser() {
			return true
		}
		if ev.Source != entry.SrcMemory && ev.Source != "" && ev.Who == entry.WhoSelf && !ev.Reported {
			return true
		}
	}
	return false
}
