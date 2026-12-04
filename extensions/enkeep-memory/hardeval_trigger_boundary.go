package main

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// --- v0.8 P0-4 Counterfactual Trigger Boundary Measurement (Opus §2.4, 0-model, read-only) ---

const (
	triggerBoundarySchema = "v08-trigger-boundary-v1"

	defaultTriggerCapItems = 5
	defaultTriggerMaxBytes = 1536
	defaultTriggerSeed     = int64(20261203)

	// Pre-registered V8-P4 gate thresholds (Opus §2.4 #5 / §7.2 P0-4).
	gateMinRTrig              = 0.50
	gateMaxFalseTriggerMedian = 0.003 // 0.3%
	gateMaxFalseTriggerP95    = 0.01  // 1.0%
	gateMaxOverCapTurnRate    = 0.05  // 5.0%
	gateMaxBasisMismatchRate  = 0.20  // 20.0%
)

// TriggerClauseSpec aliases the canonical entry.TriggerClause (HC-1 / X3).
type TriggerClauseSpec = entry.TriggerClause

// TriggerSpec aliases the canonical entry.TriggerSpec (HC-1 / X3).
type TriggerSpec = entry.TriggerSpec

// TriggerRuleSpec binds one compiled rule's trigger spec to its rule metadata for offline boundary measurement.
type TriggerRuleSpec struct {
	RuleID    string      `json:"rule_id"`
	FirstSeen string      `json:"first_seen,omitempty"` // YYYY-MM-DD; must be strictly < split_day
	Rank      int         `json:"rank,omitempty"`
	Order     int         `json:"order,omitempty"`
	Facet     string      `json:"facet,omitempty"`
	Text      string      `json:"text,omitempty"`
	TextBytes int         `json:"text_bytes,omitempty"`
	Triggers  TriggerSpec `json:"triggers"`
	Basis     string      `json:"basis,omitempty"` // optional top-level alias if triggers.basis is empty
}

func (r TriggerRuleSpec) effectiveBasis() string {
	if b := strings.TrimSpace(r.Triggers.Basis); b != "" {
		return b
	}
	return strings.TrimSpace(r.Basis)
}

func (r TriggerRuleSpec) effectiveTextBytes() int {
	if r.TextBytes > 0 {
		return r.TextBytes
	}
	return len(strings.TrimSpace(r.Text))
}

// TriggerBasisFields aliases the canonical entry.TriggerBasisFields (Opus §2.4 as-of leak guard).
type TriggerBasisFields = entry.TriggerBasisFields

// ComputeTriggerBasis computes the canonical SHA-256 hex digest of a rule's as-of trigger basis fields.
func ComputeTriggerBasis(f TriggerBasisFields) string {
	return entry.ComputeTriggerBasis(f)
}

// ComputeAsOfTriggerBasis delegates to curate.ComputeAsOfTriggerBasis so trigger-boundary checks
// the exact same as-of Basis hash produced by RuleTriggerCompiler and backfill-triggers (zero drift).
func ComputeAsOfTriggerBasis(ruleID string, st *store.State, ls *ledger.State, cutoffDay string) (string, bool) {
	return curate.ComputeAsOfTriggerBasis(ruleID, st, ls, cutoffDay)
}

func normalizeBasisDigest(raw string) string {
	if h, ok := normalizeHashToken(raw); ok {
		return h
	}
	return strings.ToLower(strings.TrimSpace(raw))
}

// triggerTermMatches delegates to the canonical entry.TriggerTermMatches (Opus §2.3 #4 / HC-2).
func triggerTermMatches(textLower, rawTerm string) bool {
	return entry.TriggerTermMatches(textLower, rawTerm)
}

// evalTriggerClause delegates to the canonical entry.EvalTriggerClause.
func evalTriggerClause(textLower string, c TriggerClauseSpec) bool {
	return entry.EvalTriggerClause(textLower, c)
}

// evalTriggerSpec delegates to the canonical entry.EvalTriggerSpec.
func evalTriggerSpec(text string, spec TriggerSpec) bool {
	return entry.EvalTriggerSpec(text, spec)
}

// extractTriggerRuleSpecsFromState directly reads real persisted X3 TriggerSpec & Basis from ledger-state.json
// and state.json (enforcing D5 single ownership: LedgerRule owns triggers; Entry only when LedgerRef=="" and
// not covered by a live LedgerRule). Requires no manually constructed triggers file.
func extractTriggerRuleSpecsFromState(st *store.State, ls *ledger.State, splitDay string) []TriggerRuleSpec {
	cut := heDay(splitDay)
	var out []TriggerRuleSpec
	order := 0
	ledgerCovered := map[string]bool{}

	if ls != nil {
		for _, r := range ls.Rules {
			if r == nil || r.MergedInto != "" || !r.Status.Live() {
				continue
			}
			ledgerCovered[r.ID] = true
			for _, bid := range r.BaseEvidenceIDs() {
				ledgerCovered[bid] = true
			}
		}
		for _, r := range ls.Sorted(func(r *ledger.LedgerRule) bool {
			return r != nil && r.MergedInto == "" && (r.Status == ledger.StatusActive || r.Status == ledger.StatusHard)
		}) {
			if r.Triggers == nil {
				continue
			}
			w := r.Triggers.ToWire()
			if w == nil || len(w.Clauses) == 0 {
				continue
			}
			order++
			rank := 910
			if r.Status == ledger.StatusHard {
				rank = 945
			} else if r.Kind == ledger.KindGuardrail {
				rank = 935
			}
			facet := string(entry.Interaction)
			if r.Kind == ledger.KindGuardrail || r.GuardrailExempt {
				facet = string(entry.Persona)
			} else if r.Kind == ledger.KindPrinciple {
				facet = string(entry.Judgement)
			}
			out = append(out, TriggerRuleSpec{
				RuleID:    r.ID,
				FirstSeen: heDay(r.FirstSeen),
				Rank:      rank,
				Order:     order,
				Facet:     facet,
				TextBytes: len(strings.TrimSpace(r.EffectiveText())),
				Basis:     r.Triggers.Basis,
				Triggers: entry.TriggerSpec{
					V:            w.V,
					Priority:     w.Priority,
					Clauses:      w.Clauses,
					Basis:        r.Triggers.Basis,
					Source:       r.Triggers.Source,
					EstRate:      r.Triggers.EstRate,
					Demoted:      r.Triggers.Demoted,
					DemoteReason: r.Triggers.DemoteReason,
				},
			})
		}
	}

	if st != nil {
		ids := make([]string, 0, len(st.Entries))
		for id := range st.Entries {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			e := st.Entries[id]
			if e == nil || !e.Live() || e.Triggers == nil {
				continue
			}
			// D5 single ownership: ledger-owned entries never emit triggers.
			if strings.TrimSpace(e.LedgerRef) != "" || ledgerCovered[e.ID] {
				continue
			}
			w := e.Triggers.ToWire()
			if w == nil || len(w.Clauses) == 0 {
				continue
			}
			order++
			out = append(out, TriggerRuleSpec{
				RuleID:    e.ID,
				FirstSeen: heDay(e.First),
				Rank:      memsrc.RankAsOf(e, cut),
				Order:     order,
				Facet:     string(e.Facet),
				TextBytes: len(strings.TrimSpace(e.Shown())),
				Basis:     e.Triggers.Basis,
				Triggers: entry.TriggerSpec{
					V:            w.V,
					Priority:     w.Priority,
					Clauses:      w.Clauses,
					Basis:        e.Triggers.Basis,
					Source:       e.Triggers.Source,
					EstRate:      e.Triggers.EstRate,
					Demoted:      e.Triggers.Demoted,
					DemoteReason: e.Triggers.DemoteReason,
				},
			})
		}
	}
	return out
}

// select2ASection evaluates rules on text, sorts hits by HC-2 order (priority desc, rank desc, order asc, id asc),
// and applies the 2A hard cap (capItems and maxBytes).
func select2ASection(text string, rules []TriggerRuleSpec, capItems, maxBytes int) (rawMatched []TriggerRuleSpec, selected []TriggerRuleSpec, overCap bool) {
	if len(rules) == 0 {
		return nil, nil, false
	}
	textLower := strings.ToLower(strings.TrimSpace(text))
	if textLower == "" {
		return nil, nil, false
	}
	for _, r := range rules {
		if r.Triggers.Demoted || len(r.Triggers.Clauses) == 0 {
			continue
		}
		hit := false
		for _, cl := range r.Triggers.Clauses {
			if evalTriggerClause(textLower, cl) {
				hit = true
				break
			}
		}
		if hit {
			rawMatched = append(rawMatched, r)
		}
	}
	if len(rawMatched) == 0 {
		return nil, nil, false
	}
	slices.SortStableFunc(rawMatched, func(a, b TriggerRuleSpec) int {
		if c := cmp.Compare(b.Triggers.Priority, a.Triggers.Priority); c != 0 {
			return c
		}
		if c := cmp.Compare(b.Rank, a.Rank); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Order, b.Order); c != 0 {
			return c
		}
		return strings.Compare(a.RuleID, b.RuleID)
	})
	if capItems <= 0 {
		capItems = defaultTriggerCapItems
	}
	usedBytes := 0
	for _, r := range rawMatched {
		if len(selected) >= capItems {
			overCap = true
			break
		}
		tb := r.effectiveTextBytes()
		if maxBytes > 0 && tb > 0 && usedBytes+tb > maxBytes {
			overCap = true
			continue
		}
		selected = append(selected, r)
		usedBytes += tb
	}
	if len(rawMatched) > capItems {
		overCap = true
	}
	return rawMatched, selected, overCap
}

// TriggerUserTurn is one dated user turn fed to counterfactual false-trigger and 2A section length evaluation.
type TriggerUserTurn struct {
	ID              string   `json:"id,omitempty"`
	Day             string   `json:"day"`
	Text            string   `json:"text"`
	IncidentRuleIDs []string `json:"incident_rule_ids,omitempty"`
}

// TriggerIncidentCase is one post-split rule-violation/correction incident for R_trig measurement.
type TriggerIncidentCase struct {
	ID            string   `json:"id"`
	Day           string   `json:"day"`
	Text          string   `json:"text"`
	TargetRuleIDs []string `json:"target_rule_ids"`
}

// TriggerBoundaryInput configures an offline counterfactual boundary evaluation (0-model, read-only).
type TriggerBoundaryInput struct {
	SplitDay                 string
	RollingEarliestDay       string
	Rules                    []TriggerRuleSpec
	Turns                    []TriggerUserTurn
	Incidents                []TriggerIncidentCase
	ExpectedAsOfBasis        map[string]string
	ExpectedAsOfBasisByDay   map[string]map[string]string
	CheckBasisPerIncidentDay bool
	State                    *store.State
	Ledger                   *ledger.State
	StandingIDs              map[string]bool
	EligibleRuleIDs          map[string]bool
	CandidateRuleIDs         map[string]bool
	SampleNonIncident        int
	Seed                     int64
	CapItems                 int
	MaxBytes                 int
}

// TriggerBoundaryReport is the privacy-safe JSON output of `hardeval trigger-boundary` (zero raw quotes emitted).
type TriggerBoundaryReport struct {
	Schema                         string          `json:"schema"`
	SplitDay                       string          `json:"split_day"`
	RollingEarliestDay             string          `json:"rolling_earliest_day,omitempty"`
	BaselineZeroTriggerMode        bool            `json:"baseline_zero_trigger_mode"`
	CapItems                       int             `json:"cap_items"`
	MaxBytes                       int             `json:"max_bytes"`
	SampleSeed                     int64           `json:"sample_seed"`
	RulesInputCount                int             `json:"rules_input_count"`
	RulesDroppedPostSplit          int             `json:"rules_dropped_post_split"`
	RulesWithoutClauses            int             `json:"rules_without_clauses"`
	RulesActiveCount               int             `json:"rules_active_count"`
	TurnsInputCount                int             `json:"turns_input_count"`
	TurnsSkippedPreSplit           int             `json:"turns_skipped_pre_split"`
	PostSplitTurns                 int             `json:"post_split_turns"`
	NonIncidentTurnsTotal          int             `json:"non_incident_turns_total"`
	NonIncidentTurnsSampled        int             `json:"non_incident_turns_sampled"`
	IncidentsInputCount            int             `json:"incidents_input_count"`
	IncidentsSkippedPre            int             `json:"incidents_skipped_pre_split"`
	IncidentsEvaluated             int             `json:"incidents_evaluated"`
	IncidentsTargetBornPreSplit    int             `json:"incidents_target_born_pre_split"`
	IncidentsTarget2AFacet         int             `json:"incidents_target_2a_facet"`
	IncidentsTargetStanding        int             `json:"incidents_target_standing"`
	IncidentsTargetEligiblePool    int             `json:"incidents_target_eligible_pool"`
	IncidentsTargetInCandidatePool int             `json:"incidents_target_in_candidate_pool"`
	IncidentsWithTargetRule        int             `json:"incidents_with_compiled_target"`
	TriggerRecallHits              int             `json:"trigger_recall_hits"`
	TriggerRecallInCapHits         int             `json:"trigger_recall_in_cap_hits"`
	TriggerRecallEligibleHits      int             `json:"trigger_recall_eligible_hits"`
	TriggerRecallEligibleInCapHits int             `json:"trigger_recall_eligible_in_cap_hits"`
	RTrig                          float64         `json:"r_trig"`
	RTrigInCap                     float64         `json:"r_trig_in_cap"`
	RTrigEligible                  float64         `json:"r_trig_eligible"`
	RTrigEligibleInCap             float64         `json:"r_trig_eligible_in_cap"`
	RTrigAll                       float64         `json:"r_trig_all"`
	RTrigAllInCap                  float64         `json:"r_trig_all_in_cap"`
	RTrigCompiledOnly              float64         `json:"r_trig_compiled_only"`
	FalseTriggerMedian             float64         `json:"false_trigger_rate_median"`
	FalseTriggerP95                float64         `json:"false_trigger_rate_p95"`
	FalseTriggerMax                float64         `json:"false_trigger_rate_max"`
	FalseTriggerMean               float64         `json:"false_trigger_rate_mean"`
	ExpectedHitsPerTurnSum         float64         `json:"expected_hits_per_turn_sum"`
	SectionLenP50                  float64         `json:"section_len_p50"`
	SectionLenP95                  float64         `json:"section_len_p95"`
	SectionLenMean                 float64         `json:"section_len_mean"`
	SectionLenMax                  int             `json:"section_len_max"`
	SelectedLenP50                 float64         `json:"selected_len_p50"`
	SelectedLenP95                 float64         `json:"selected_len_p95"`
	OverCapTurns                   int             `json:"over_cap_turns"`
	OverCapTurnRate                float64         `json:"over_cap_turn_rate"`
	BasisCheckedCount              int             `json:"basis_checked_count"`
	BasisMismatchCount             int             `json:"basis_mismatch_count"`
	BasisMismatchRate              float64         `json:"basis_mismatch_rate"`
	BasisMismatchRuleIDs           []string        `json:"basis_mismatch_rule_ids,omitempty"`
	GateChecks                     map[string]bool `json:"gate_checks"`
	GatePass                       bool            `json:"gate_pass"`
}

func isTrigger2ACoveredFacet(facet string) bool {
	switch strings.ToLower(strings.TrimSpace(facet)) {
	case string(entry.Interaction),
		string(entry.Tools),
		string(entry.Judgement),
		string(entry.Workflow),
		curate.TriggerBucketGuardrail:
		return true
	}
	return false
}

// classifyTargetRulePreSplit2A reports whether ruleID was born strictly < splitDay and whether it belongs
// to a 2A covered facet (behavioral 4 facets or [界] guardrail) under strict temporal slicing (zero leakage).
func classifyTargetRulePreSplit2A(
	ruleID string,
	st *store.State,
	ls *ledger.State,
	inputRulesByID map[string]TriggerRuleSpec,
	splitDay string,
) (bornPreSplit bool, is2ACovered bool) {
	ruleID = strings.TrimSpace(ruleID)
	if ruleID == "" {
		return false, false
	}
	if ls != nil {
		if r := ls.Rules[ruleID]; r != nil {
			fs := heDay(r.FirstSeen)
			bornPreSplit = fs == "" || fs < splitDay
			if bornPreSplit {
				is2ACovered = r.Kind == ledger.KindRule ||
					r.Kind == ledger.KindPrinciple ||
					r.Kind == ledger.KindGuardrail ||
					r.GuardrailExempt
			}
			return bornPreSplit, is2ACovered
		}
	}
	if st != nil {
		if e := st.Entries[ruleID]; e != nil {
			fs := heDay(e.First)
			bornPreSplit = fs == "" || fs < splitDay
			if bornPreSplit {
				is2ACovered = entry.IsGuardrailExempt(e) || isTrigger2ACoveredFacet(string(e.Facet))
			}
			return bornPreSplit, is2ACovered
		}
	}
	if r, ok := inputRulesByID[ruleID]; ok {
		fs := heDay(r.FirstSeen)
		bornPreSplit = fs == "" || fs < splitDay
		if bornPreSplit {
			f := strings.TrimSpace(r.Facet)
			is2ACovered = f == "" || isTrigger2ACoveredFacet(f)
		}
		return bornPreSplit, is2ACovered
	}
	return false, false
}

func resolveRuleFirstSeen(r TriggerRuleSpec, st *store.State, ls *ledger.State) string {
	if d := heDay(r.FirstSeen); d != "" {
		return d
	}
	if ls != nil {
		if lr := ls.Rules[r.RuleID]; lr != nil {
			if d := heDay(lr.FirstSeen); d != "" {
				return d
			}
		}
	}
	if st != nil {
		if e := st.Entries[r.RuleID]; e != nil {
			if d := heDay(e.First); d != "" {
				return d
			}
		}
	}
	return ""
}

// evaluateTriggerBoundary runs the full Opus §2.4 counterfactual boundary protocol strictly split at T.
func evaluateTriggerBoundary(in TriggerBoundaryInput) (TriggerBoundaryReport, error) {
	splitDay := heDay(in.SplitDay)
	if splitDay == "" {
		return TriggerBoundaryReport{}, errors.New("valid -split-day YYYY-MM-DD is required")
	}
	rollDay := heDay(in.RollingEarliestDay)
	if in.RollingEarliestDay != "" && rollDay == "" {
		return TriggerBoundaryReport{}, fmt.Errorf("invalid -rolling-earliest-day %q (want YYYY-MM-DD)", in.RollingEarliestDay)
	}
	if rollDay != "" && splitDay >= rollDay {
		return TriggerBoundaryReport{}, fmt.Errorf("temporal split violation: split_day %s must be strictly before rolling_earliest_day %s", splitDay, rollDay)
	}

	capItems := in.CapItems
	if capItems <= 0 {
		capItems = defaultTriggerCapItems
	}
	maxBytes := in.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultTriggerMaxBytes
	}
	seed := in.Seed
	if seed == 0 {
		seed = defaultTriggerSeed
	}

	rep := TriggerBoundaryReport{
		Schema:              triggerBoundarySchema,
		SplitDay:            splitDay,
		RollingEarliestDay:  rollDay,
		CapItems:            capItems,
		MaxBytes:            maxBytes,
		SampleSeed:          seed,
		RulesInputCount:     len(in.Rules),
		TurnsInputCount:     len(in.Turns),
		IncidentsInputCount: len(in.Incidents),
		GateChecks:          map[string]bool{},
	}

	// 1. Compile-side strict temporal filter: only rules with first_seen < T are admitted.
	activeRules := make([]TriggerRuleSpec, 0, len(in.Rules))
	activeByID := make(map[string]TriggerRuleSpec, len(in.Rules))
	inputRulesByID := make(map[string]TriggerRuleSpec, len(in.Rules))
	preSplitInputRuleIDs := make(map[string]bool, len(in.Rules))
	for _, r := range in.Rules {
		r.RuleID = strings.TrimSpace(r.RuleID)
		if r.RuleID == "" {
			continue
		}
		inputRulesByID[r.RuleID] = r
		if fs := resolveRuleFirstSeen(r, in.State, in.Ledger); fs != "" && fs >= splitDay {
			rep.RulesDroppedPostSplit++
			continue
		}
		preSplitInputRuleIDs[r.RuleID] = true
		if r.Triggers.Demoted || len(r.Triggers.Clauses) == 0 {
			rep.RulesWithoutClauses++
			continue
		}
		activeRules = append(activeRules, r)
		activeByID[r.RuleID] = r
	}
	rep.RulesActiveCount = len(activeRules)
	rep.BaselineZeroTriggerMode = len(activeRules) == 0

	// Resolve strict pre-split (< T) eligible/candidate/standing rule sets via shared compiler selection logic.
	eligiblePoolIDs := in.EligibleRuleIDs
	candidatePoolIDs := in.CandidateRuleIDs
	standingPoolIDs := in.StandingIDs
	if (eligiblePoolIDs == nil || candidatePoolIDs == nil) && (in.State != nil || in.Ledger != nil) {
		elig, adm, stand := curate.TriggerCandidatePoolSummary(in.State, in.Ledger, curate.TriggerCompileOptions{
			AsOfDay:         splitDay,
			StandingIDs:     in.StandingIDs,
			ComputeStanding: in.StandingIDs == nil,
		})
		if eligiblePoolIDs == nil {
			eligiblePoolIDs = elig
		}
		if candidatePoolIDs == nil {
			candidatePoolIDs = adm
		}
		if standingPoolIDs == nil {
			standingPoolIDs = stand
		}
	} else {
		if eligiblePoolIDs == nil {
			eligiblePoolIDs = preSplitInputRuleIDs
		}
		if candidatePoolIDs == nil {
			candidatePoolIDs = preSplitInputRuleIDs
		}
	}

	// 2. Post-split incidents (day >= T) & dual-denominator R_trig calculation (R_trig_eligible & R_trig_all).
	postIncidents := make([]TriggerIncidentCase, 0, len(in.Incidents))
	incIDSet := map[string]bool{}
	incNormSet := map[string]bool{}
	for _, inc := range in.Incidents {
		d := heDay(inc.Day)
		if d == "" || d < splitDay {
			rep.IncidentsSkippedPre++
			continue
		}
		postIncidents = append(postIncidents, inc)
		if id := strings.TrimSpace(inc.ID); id != "" {
			incIDSet[id] = true
		}
		if nq := norm.Q(inc.Text); nq != "" {
			incNormSet[nq] = true
		}
	}

	for _, inc := range postIncidents {
		if len(inc.TargetRuleIDs) == 0 {
			continue
		}
		rep.IncidentsEvaluated++
		lineage := expandTargetLineageIDs(inc.TargetRuleIDs, in.State, nil, in.Ledger, nil)
		targetSet := make(map[string]bool, len(lineage))
		var (
			hasBornPreSplit   bool
			has2AFacetPre     bool
			hasStandingTarget bool
			hasEligibleTarget bool
			hasCandTarget     bool
			hasCompiledTarget bool
		)
		for _, id := range lineage {
			targetSet[id] = true
			bornPre, is2A := classifyTargetRulePreSplit2A(id, in.State, in.Ledger, inputRulesByID, splitDay)
			if bornPre {
				hasBornPreSplit = true
			}
			if bornPre && is2A {
				has2AFacetPre = true
			}
			if standingPoolIDs[id] {
				hasStandingTarget = true
			}
			if eligiblePoolIDs[id] {
				hasEligibleTarget = true
			}
			if candidatePoolIDs[id] {
				hasCandTarget = true
			}
			if _, ok := activeByID[id]; ok {
				hasCompiledTarget = true
			}
		}
		if hasBornPreSplit {
			rep.IncidentsTargetBornPreSplit++
		}
		if has2AFacetPre {
			rep.IncidentsTarget2AFacet++
		}
		if hasStandingTarget {
			rep.IncidentsTargetStanding++
		}
		if hasEligibleTarget {
			rep.IncidentsTargetEligiblePool++
		}
		if hasCandTarget {
			rep.IncidentsTargetInCandidatePool++
		}
		if hasCompiledTarget {
			rep.IncidentsWithTargetRule++
		}
		rawHits, selHits, _ := select2ASection(inc.Text, activeRules, capItems, maxBytes)
		hitRaw := false
		for _, h := range rawHits {
			if targetSet[h.RuleID] {
				hitRaw = true
				break
			}
		}
		hitCap := false
		for _, h := range selHits {
			if targetSet[h.RuleID] {
				hitCap = true
				break
			}
		}
		if hitRaw {
			rep.TriggerRecallHits++
			if has2AFacetPre {
				rep.TriggerRecallEligibleHits++
			}
		}
		if hitCap {
			rep.TriggerRecallInCapHits++
			if has2AFacetPre {
				rep.TriggerRecallEligibleInCapHits++
			}
		}
	}
	if rep.IncidentsEvaluated > 0 {
		rep.RTrigAll = float64(rep.TriggerRecallHits) / float64(rep.IncidentsEvaluated)
		rep.RTrigAllInCap = float64(rep.TriggerRecallInCapHits) / float64(rep.IncidentsEvaluated)
		rep.RTrig = rep.RTrigAll
		rep.RTrigInCap = rep.RTrigAllInCap
	}
	if rep.IncidentsTarget2AFacet > 0 {
		rep.RTrigEligible = float64(rep.TriggerRecallEligibleHits) / float64(rep.IncidentsTarget2AFacet)
		rep.RTrigEligibleInCap = float64(rep.TriggerRecallEligibleInCapHits) / float64(rep.IncidentsTarget2AFacet)
	}
	if rep.IncidentsWithTargetRule > 0 {
		rep.RTrigCompiledOnly = float64(rep.TriggerRecallHits) / float64(rep.IncidentsWithTargetRule)
	}

	// 3. Post-split turns (day >= T): section length distribution + non-incident false trigger pool.
	postTurns := make([]TriggerUserTurn, 0, len(in.Turns))
	nonIncTurns := make([]TriggerUserTurn, 0, len(in.Turns))
	for _, t := range in.Turns {
		d := heDay(t.Day)
		if d == "" || d < splitDay {
			rep.TurnsSkippedPreSplit++
			continue
		}
		if strings.TrimSpace(t.Text) == "" {
			continue
		}
		postTurns = append(postTurns, t)
		isIncidentTurn := (t.ID != "" && incIDSet[t.ID]) ||
			incNormSet[norm.Q(t.Text)] ||
			len(t.IncidentRuleIDs) > 0
		if !isIncidentTurn {
			nonIncTurns = append(nonIncTurns, t)
		}
	}
	rep.PostSplitTurns = len(postTurns)
	rep.NonIncidentTurnsTotal = len(nonIncTurns)

	if len(postTurns) > 0 {
		rawLens := make([]float64, len(postTurns))
		selLens := make([]float64, len(postTurns))
		rawSum := 0
		for i, t := range postTurns {
			rawHits, selHits, overCap := select2ASection(t.Text, activeRules, capItems, maxBytes)
			rawLens[i] = float64(len(rawHits))
			selLens[i] = float64(len(selHits))
			rawSum += len(rawHits)
			if len(rawHits) > rep.SectionLenMax {
				rep.SectionLenMax = len(rawHits)
			}
			if overCap {
				rep.OverCapTurns++
			}
		}
		sort.Float64s(rawLens)
		sort.Float64s(selLens)
		rep.SectionLenP50 = sortedPercentile(rawLens, 0.50)
		rep.SectionLenP95 = sortedPercentile(rawLens, 0.95)
		rep.SectionLenMean = float64(rawSum) / float64(len(postTurns))
		rep.SelectedLenP50 = sortedPercentile(selLens, 0.50)
		rep.SelectedLenP95 = sortedPercentile(selLens, 0.95)
		rep.OverCapTurnRate = float64(rep.OverCapTurns) / float64(len(postTurns))
	}

	// Deterministic random subsample of non-incident turns when requested.
	sampledNonInc := nonIncTurns
	if in.SampleNonIncident > 0 && in.SampleNonIncident < len(nonIncTurns) {
		sampledNonInc = slices.Clone(nonIncTurns)
		rng := rand.New(rand.NewSource(seed))
		rng.Shuffle(len(sampledNonInc), func(i, j int) {
			sampledNonInc[i], sampledNonInc[j] = sampledNonInc[j], sampledNonInc[i]
		})
		sampledNonInc = sampledNonInc[:in.SampleNonIncident]
	}
	rep.NonIncidentTurnsSampled = len(sampledNonInc)

	if len(activeRules) > 0 && len(sampledNonInc) > 0 {
		loweredTurns := make([]string, len(sampledNonInc))
		for i, t := range sampledNonInc {
			loweredTurns[i] = strings.ToLower(strings.TrimSpace(t.Text))
		}
		rates := make([]float64, len(activeRules))
		rateSum := 0.0
		denom := float64(len(sampledNonInc))
		for ri, r := range activeRules {
			hits := 0
			for _, tl := range loweredTurns {
				for _, cl := range r.Triggers.Clauses {
					if evalTriggerClause(tl, cl) {
						hits++
						break
					}
				}
			}
			rate := float64(hits) / denom
			rates[ri] = rate
			rateSum += rate
		}
		sort.Float64s(rates)
		rep.FalseTriggerMedian = sortedPercentile(rates, 0.50)
		rep.FalseTriggerP95 = sortedPercentile(rates, 0.95)
		rep.FalseTriggerMax = rates[len(rates)-1]
		rep.FalseTriggerMean = rateSum / float64(len(rates))
		rep.ExpectedHitsPerTurnSum = rateSum
	}

	// 4. Basis mismatch rate check (as-of leak / staleness guard, threshold <= 20%).
	mismatchSeen := map[string]bool{}
	checkBasisPair := func(rule TriggerRuleSpec, expected string) {
		expectedNorm := normalizeBasisDigest(expected)
		if expectedNorm == "" {
			return
		}
		rep.BasisCheckedCount++
		gotNorm := normalizeBasisDigest(rule.effectiveBasis())
		if gotNorm == "" || gotNorm != expectedNorm {
			rep.BasisMismatchCount++
			if !mismatchSeen[rule.RuleID] {
				mismatchSeen[rule.RuleID] = true
				rep.BasisMismatchRuleIDs = append(rep.BasisMismatchRuleIDs, rule.RuleID)
			}
		}
	}

	if len(in.ExpectedAsOfBasisByDay) > 0 && len(postIncidents) > 0 {
		seenDays := map[string]bool{}
		var incDays []string
		for _, inc := range postIncidents {
			d := heDay(inc.Day)
			if d != "" && !seenDays[d] {
				seenDays[d] = true
				incDays = append(incDays, d)
			}
		}
		sort.Strings(incDays)
		for _, d := range incDays {
			dayMap := in.ExpectedAsOfBasisByDay[d]
			for _, r := range activeRules {
				if exp, ok := dayMap[r.RuleID]; ok {
					checkBasisPair(r, exp)
				}
			}
		}
	} else if in.CheckBasisPerIncidentDay && len(postIncidents) > 0 && (in.State != nil || in.Ledger != nil) {
		seenDays := map[string]bool{}
		var incDays []string
		for _, inc := range postIncidents {
			d := heDay(inc.Day)
			if d != "" && !seenDays[d] {
				seenDays[d] = true
				incDays = append(incDays, d)
			}
		}
		sort.Strings(incDays)
		activeIDs := make([]string, len(activeRules))
		for i, r := range activeRules {
			activeIDs[i] = r.RuleID
		}
		for _, d := range incDays {
			computedByID := curate.ComputeAsOfTriggerBasisBatch(activeIDs, in.State, in.Ledger, d)
			for _, r := range activeRules {
				if computed, ok := computedByID[r.RuleID]; ok {
					checkBasisPair(r, computed)
				}
			}
		}
	}
	if rep.BasisCheckedCount == 0 {
		var needCompute []string
		for _, r := range activeRules {
			exp := ""
			if in.ExpectedAsOfBasis != nil {
				exp = in.ExpectedAsOfBasis[r.RuleID]
			}
			if exp == "" && in.ExpectedAsOfBasisByDay != nil {
				if m := in.ExpectedAsOfBasisByDay[splitDay]; m != nil {
					exp = m[r.RuleID]
				}
			}
			if exp == "" && (in.State != nil || in.Ledger != nil) {
				needCompute = append(needCompute, r.RuleID)
			}
		}
		var splitBasisByID map[string]string
		if len(needCompute) > 0 {
			splitBasisByID = curate.ComputeAsOfTriggerBasisBatch(needCompute, in.State, in.Ledger, splitDay)
		}
		for _, r := range activeRules {
			exp := ""
			if in.ExpectedAsOfBasis != nil {
				exp = in.ExpectedAsOfBasis[r.RuleID]
			}
			if exp == "" && in.ExpectedAsOfBasisByDay != nil {
				if m := in.ExpectedAsOfBasisByDay[splitDay]; m != nil {
					exp = m[r.RuleID]
				}
			}
			if exp == "" && splitBasisByID != nil {
				exp = splitBasisByID[r.RuleID]
			}
			if exp != "" {
				checkBasisPair(r, exp)
			}
		}
	}
	sort.Strings(rep.BasisMismatchRuleIDs)
	if rep.BasisCheckedCount > 0 {
		rep.BasisMismatchRate = float64(rep.BasisMismatchCount) / float64(rep.BasisCheckedCount)
	}

	// 5. Evaluate pre-registered V8-P4 gate checks (Opus §2.4 #5 / §7.2 P0-4).
	// Primary recall metric is R_trig_eligible (targets born < T in 2A behavioral/[界] facets);
	// R_trig_all is reported alongside as an end-to-end reference over all >= T incidents with targets.
	rep.GateChecks["r_trig_eligible_ge_50pct"] = rep.IncidentsTarget2AFacet > 0 && rep.RTrigEligible >= gateMinRTrig
	rep.GateChecks["r_trig_all_ge_50pct"] = rep.IncidentsEvaluated > 0 && rep.RTrigAll >= gateMinRTrig
	rep.GateChecks["r_trig_ge_50pct"] = rep.GateChecks["r_trig_eligible_ge_50pct"]
	rep.GateChecks["false_trigger_median_le_0_3pct"] = rep.FalseTriggerMedian <= gateMaxFalseTriggerMedian
	rep.GateChecks["false_trigger_p95_le_1pct"] = rep.FalseTriggerP95 <= gateMaxFalseTriggerP95
	rep.GateChecks["section_p95_le_cap"] = rep.SectionLenP95 <= float64(capItems)
	rep.GateChecks["over_cap_rate_le_5pct"] = rep.OverCapTurnRate <= gateMaxOverCapTurnRate
	rep.GateChecks["basis_mismatch_le_20pct"] = rep.BasisMismatchRate <= gateMaxBasisMismatchRate
	rep.GatePass = !rep.BaselineZeroTriggerMode &&
		rep.PostSplitTurns > 0 &&
		rep.GateChecks["r_trig_ge_50pct"] &&
		rep.GateChecks["false_trigger_median_le_0_3pct"] &&
		rep.GateChecks["false_trigger_p95_le_1pct"] &&
		rep.GateChecks["section_p95_le_cap"] &&
		rep.GateChecks["over_cap_rate_le_5pct"] &&
		rep.GateChecks["basis_mismatch_le_20pct"]

	return rep, nil
}

// extractUserTurnsFromState extracts deduplicated dated self/user turns from state.json + quotes-v3.jsonl
// via st.QuoteOf(ev) so trigger-boundary can run read-only directly over a snapshot copy.
func extractUserTurnsFromState(st *store.State) []TriggerUserTurn {
	if st == nil {
		return nil
	}
	seen := map[string]bool{}
	var turns []TriggerUserTurn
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
		for idx, ev := range e.Evidence {
			d := heDay(ev.Day)
			if d == "" {
				continue
			}
			if ev.Who != "" && ev.Who != entry.WhoSelf {
				continue
			}
			if ev.Reported {
				continue
			}
			q := strings.TrimSpace(st.QuoteOf(ev))
			if q == "" {
				continue
			}
			nq := norm.Q(q)
			if nq == "" {
				continue
			}
			dedupKey := d + "\x00" + nq
			if seen[dedupKey] {
				continue
			}
			seen[dedupKey] = true
			turns = append(turns, TriggerUserTurn{
				ID:   fmt.Sprintf("%s#%d", id, idx),
				Day:  d,
				Text: q,
			})
		}
	}
	slices.SortStableFunc(turns, func(a, b TriggerUserTurn) int {
		if c := strings.Compare(a.Day, b.Day); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return turns
}

func loadTriggerRuleSpecsFile(path string) ([]TriggerRuleSpec, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read -triggers %s: %w", path, err)
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var list []TriggerRuleSpec
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, fmt.Errorf("parse -triggers array: %w", err)
		}
		return list, nil
	}
	var wrap struct {
		Rules []TriggerRuleSpec `json:"rules"`
	}
	if err := json.Unmarshal(raw, &wrap); err != nil {
		return nil, fmt.Errorf("parse -triggers object: %w", err)
	}
	return wrap.Rules, nil
}

func loadTriggerUserTurnsFile(path string) ([]TriggerUserTurn, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read -turns %s: %w", path, err)
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, nil
	}
	if strings.HasPrefix(trimmed, "[") {
		var list []TriggerUserTurn
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, fmt.Errorf("parse -turns array: %w", err)
		}
		return list, nil
	}
	if strings.HasPrefix(trimmed, "{") {
		var wrap struct {
			Turns []TriggerUserTurn `json:"turns"`
		}
		if json.Unmarshal(raw, &wrap) == nil && len(wrap.Turns) > 0 {
			return wrap.Turns, nil
		}
	}
	// Fallback: JSONL (one TriggerUserTurn per line).
	var out []TriggerUserTurn
	br := bufio.NewReader(strings.NewReader(trimmed))
	lineNo := 0
	for {
		line, err := br.ReadString('\n')
		lineNo++
		s := strings.TrimSpace(line)
		if s != "" {
			var t TriggerUserTurn
			if jerr := json.Unmarshal([]byte(s), &t); jerr != nil {
				return nil, fmt.Errorf("parse -turns jsonl line %d: %w", lineNo, jerr)
			}
			out = append(out, t)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func loadAsOfBasisFile(path string) (map[string]string, map[string]map[string]string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("read -asof-basis %s: %w", path, err)
	}
	var flat map[string]string
	if json.Unmarshal(raw, &flat) == nil && len(flat) > 0 {
		return flat, nil, nil
	}
	var byDay map[string]map[string]string
	if err := json.Unmarshal(raw, &byDay); err != nil {
		return nil, nil, fmt.Errorf("parse -asof-basis %s: %w", path, err)
	}
	return nil, byDay, nil
}

// hardevalTriggerBoundary implements the P0-4 counterfactual trigger boundary measurement CLI (Opus §2.4).
// Strictly read-only and 0 model calls; works both with compiled X3 trigger specs and in baseline zero-trigger mode.
func hardevalTriggerBoundary(args []string) error {
	fs := flag.NewFlagSet("hardeval trigger-boundary", flag.ContinueOnError)
	splitDay := fs.String("split-day", "", "required temporal split day T (YYYY-MM-DD): compile < T, measure >= T")
	rollingEarliest := fs.String("rolling-earliest-day", "", "optional earliest rolling dev day (YYYY-MM-DD); enforces split-day < rolling-earliest-day")
	triggersPath := fs.String("triggers", "", "optional compiled trigger rules JSON (when omitted, reads persisted X3 TriggerSpec from -state/-ledger, or compiles in-memory with -compile-det)")
	compileDet := fs.Bool("compile-det", false, "when -triggers is omitted and no persisted triggers exist in -state/-ledger, compile in-memory with 0-model det-only RuleTriggerCompiler strictly < split-day")
	promoteMode := addPromoteModeFlag(fs)
	turnsPath := fs.String("turns", "", "optional user turns JSON/JSONL (if omitted, extracts dated self turns from -state)")
	statePath := fs.String("state", "", "optional read-only copy of state.json (for self-turn extraction, lineage, and as-of Basis)")
	ledgerPath := fs.String("ledger", "", "optional read-only copy of ledger-state.json (for FirstSeen, lineage, and as-of Basis)")
	incidentsSpec := fs.String("incidents", "", "optional comma-separated collab case JSON paths for R_trig measurement")
	attrPath := fs.String("attribution", "", "optional dev58_attribution.json path supplying per-incident target_ids")
	asOfBasisPath := fs.String("asof-basis", "", "optional JSON mapping rule_id->basis or day->rule_id->basis")
	checkBasisPerDay := fs.Bool("check-basis-per-day", false, "when -asof-basis is omitted, compute canonical as-of Basis across every unique post-split incident cutoff day")
	sampleNonInc := fs.Int("sample-non-incident", 0, "optional random sample size for non-incident turns (0 = use all)")
	seed := fs.Int64("seed", defaultTriggerSeed, "deterministic RNG seed for non-incident turn sampling")
	capItems := fs.Int("cap", defaultTriggerCapItems, "2A section max rules hard cap")
	maxBytes := fs.Int("max-bytes", defaultTriggerMaxBytes, "2A section max bytes hard cap")
	outPath := fs.String("out", "", "optional output path (0600) to write the JSON report")
	enforceGate := fs.Bool("enforce-gate", false, "return non-zero exit status if any V8-P4 gate check fails")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*splitDay) == "" {
		return errors.New("-split-day YYYY-MM-DD is required")
	}

	var st *store.State
	if p := strings.TrimSpace(*statePath); p != "" {
		var err error
		st, err = readState(p)
		if err != nil {
			return err
		}
	}
	ls, err := loadLedgerFile(*ledgerPath)
	if err != nil {
		return err
	}
	rules, err := loadTriggerRuleSpecsFile(*triggersPath)
	if err != nil {
		return err
	}
	pol := ledger.DefaultPolicy()
	if mode, perr := resolvePromoteMode(*promoteMode); perr == nil {
		pol.StandingAutoPromoteMode = mode
	}
	stateDir := ""
	if p := strings.TrimSpace(*statePath); p != "" {
		stateDir = filepath.Dir(p)
	}
	var standingIDs map[string]bool
	if st != nil {
		standingIDs = buildStandingIDsForTriggerCompile(stateDir, st, ls, *splitDay, memsrc.BudgetTier4K, pol)
	}
	if len(rules) == 0 && strings.TrimSpace(*triggersPath) == "" && (st != nil || ls != nil) {
		rules = extractTriggerRuleSpecsFromState(st, ls, *splitDay)
		if len(rules) == 0 && *compileDet {
			creport, cerr := curate.CompileRuleTriggers(context.Background(), st, ls, curate.TriggerCompileOptions{
				DetOnly:       true,
				DryRun:        true,
				AsOfDay:       *splitDay,
				StandingIDs:   standingIDs,
				ResidentBytes: memsrc.BudgetTier4K,
				LedgerPolicy:  &pol,
			})
			if cerr != nil {
				return fmt.Errorf("in-memory det-only trigger compile: %w", cerr)
			}
			rules = compiledRulesToBoundarySpecs(creport.Compiled)
		}
	}
	var turns []TriggerUserTurn
	if strings.TrimSpace(*turnsPath) != "" {
		turns, err = loadTriggerUserTurnsFile(*turnsPath)
		if err != nil {
			return err
		}
	} else if st != nil {
		turns = extractUserTurnsFromState(st)
	}

	var attrFile *dev58AttributionFile
	if p := strings.TrimSpace(*attrPath); p != "" {
		raw, err := os.ReadFile(p)
		if err != nil {
			return fmt.Errorf("read -attribution: %w", err)
		}
		var af dev58AttributionFile
		if err := json.Unmarshal(raw, &af); err != nil {
			return fmt.Errorf("parse -attribution: %w", err)
		}
		attrFile = &af
	}

	var incidents []TriggerIncidentCase
	seenInc := map[string]bool{}
	for _, p := range splitCSVFlag(*incidentsSpec) {
		rawInc, err := os.ReadFile(p)
		if err != nil {
			return fmt.Errorf("read -incidents %s: %w", p, err)
		}
		var explicit []TriggerIncidentCase
		if strings.HasPrefix(strings.TrimSpace(string(rawInc)), "[") && json.Unmarshal(rawInc, &explicit) == nil && len(explicit) > 0 && explicit[0].Text != "" {
			for _, inc := range explicit {
				if inc.ID == "" || seenInc[inc.ID] {
					continue
				}
				seenInc[inc.ID] = true
				if len(inc.TargetRuleIDs) == 0 && attrFile != nil {
					if row, ok := attrFile.Cases[inc.ID]; ok && len(row.TargetIDs) > 0 {
						inc.TargetRuleIDs = slices.Clone(row.TargetIDs)
					}
				}
				incidents = append(incidents, inc)
			}
			continue
		}
		set, err := readCollabSetFile(p)
		if err != nil {
			return fmt.Errorf("read -incidents %s: %w", p, err)
		}
		for _, inc := range set.Incidents {
			if inc.ID == "" || seenInc[inc.ID] {
				continue
			}
			seenInc[inc.ID] = true
			var targets []string
			if attrFile != nil {
				if row, ok := attrFile.Cases[inc.ID]; ok && len(row.TargetIDs) > 0 {
					targets = slices.Clone(row.TargetIDs)
				}
			}
			incidents = append(incidents, TriggerIncidentCase{
				ID:            inc.ID,
				Day:           inc.Day,
				Text:          inc.Situation,
				TargetRuleIDs: targets,
			})
		}
	}

	basisFlat, basisByDay, err := loadAsOfBasisFile(*asOfBasisPath)
	if err != nil {
		return err
	}

	rep, err := evaluateTriggerBoundary(TriggerBoundaryInput{
		SplitDay:                 *splitDay,
		RollingEarliestDay:       *rollingEarliest,
		Rules:                    rules,
		Turns:                    turns,
		Incidents:                incidents,
		ExpectedAsOfBasis:        basisFlat,
		ExpectedAsOfBasisByDay:   basisByDay,
		CheckBasisPerIncidentDay: *checkBasisPerDay,
		State:                    st,
		Ledger:                   ls,
		StandingIDs:              standingIDs,
		SampleNonIncident:        *sampleNonInc,
		Seed:                     *seed,
		CapItems:                 *capItems,
		MaxBytes:                 *maxBytes,
	})
	if err != nil {
		return err
	}

	rawOut, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(rawOut))

	if p := strings.TrimSpace(*outPath); p != "" {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(p, rawOut, 0o600); err != nil {
			return fmt.Errorf("write -out: %w", err)
		}
	}
	if *enforceGate && !rep.GatePass {
		return fmt.Errorf("trigger-boundary V8-P4 gate failed (baseline=%v r_trig_eligible=%.3f r_trig_all=%.3f fp_med=%.5f fp_p95=%.5f sec_p95=%.2f over_cap=%.4f basis_mismatch=%.4f)",
			rep.BaselineZeroTriggerMode, rep.RTrigEligible, rep.RTrigAll, rep.FalseTriggerMedian, rep.FalseTriggerP95, rep.SectionLenP95, rep.OverCapTurnRate, rep.BasisMismatchRate)
	}
	return nil
}
