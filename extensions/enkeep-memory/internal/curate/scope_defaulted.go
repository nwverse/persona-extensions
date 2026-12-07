package curate

import (
	"slices"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/schema"
)

// scopeDefaultedTimeWords holds only the generic time/frequency tokens that
// globalScope maps to ScopeGlobal even though they state time rather than
// place. Only "always" currently overlaps with globalScope; other time words do
// not produce ScopeGlobal under scopesOf and therefore never set the marker
// (RE2-10).
var scopeDefaultedTimeWords = []string{"always"}

// scopeDefaultedAtBirth reports whether a freshly built entry's global scope is
// the deterministic code default because a daily/21+ answer did not state a
// place. It checks the computed scopes first so the marker is never true when
// the entry carries no ScopeGlobal (e.g. Tools+Object anchoring ScopeObject or
// a non-globalScope word landing in ScopeProject). Older prompt versions never
// set the marker, keeping daily/20 replays byte-identical.
func scopeDefaultedAtBirth(promptVer, modelScope string, scopes []entry.Scope) bool {
	if !hasGlobalScope(scopes) || !schema.DailyAtLeast(promptVer, 21) {
		return false
	}
	q := norm.Q(modelScope)
	if q == "" {
		return true
	}
	for _, w := range scopeDefaultedTimeWords {
		if q == norm.Q(w) {
			return true
		}
	}
	return false
}

// ScopeParty is one contributor to an entry's scopes: its pre-merge scope list
// and whether its global was default-filled.
type ScopeParty struct {
	Scopes    []entry.Scope
	Defaulted bool
}

func scopePartyOf(e *entry.Entry) ScopeParty {
	if e == nil {
		return ScopeParty{}
	}
	return ScopeParty{Scopes: e.Scopes, Defaulted: e.ScopeDefaulted}
}

func hasGlobalScope(scopes []entry.Scope) bool {
	return slices.ContainsFunc(scopes, func(s entry.Scope) bool { return s.Kind == entry.ScopeGlobal })
}

// resolveScopeDefaulted computes the transition marker under the single RE2-10
// invariant: the marker is true iff merged contains ScopeGlobal AND every party
// whose pre-merge scopes contain ScopeGlobal had Defaulted == true (with at
// least one such party). Any explicit global contributor (Defaulted == false,
// including every pre-E2 entry) makes the marker false, and once false it never
// becomes true again.
func resolveScopeDefaulted(merged []entry.Scope, parties ...ScopeParty) bool {
	if !hasGlobalScope(merged) {
		return false
	}
	globalContributors := 0
	for _, p := range parties {
		if hasGlobalScope(p.Scopes) {
			globalContributors++
			if !p.Defaulted {
				return false // an explicit global contributor (incl. pre-E2 entries)
			}
		}
	}
	return globalContributors > 0
}

// accumulateScopesWithDefaulted is the single place that accumulates scopes and
// resolves ScopeDefaulted together over the exact same contributors (RE2-10).
// It starts from base.Scopes (leaving its slice representation unchanged when
// others is empty), folds each party in others through unionScopes without
// changing any byte of the scope union, and resolves the marker over
// [base, others...].
//
// Callers accumulating onto an entry's own pre-merge scopes (mergeSightingDelta,
// Merge, recount, cardDerive, classNeedsRecount) pass scopePartyOf(host) as
// base; callers building scopes from scratch (new Abstract, Observe
// normalization) pass ScopeParty{} as base.
func accumulateScopesWithDefaulted(base ScopeParty, others ...ScopeParty) ([]entry.Scope, bool) {
	merged := base.Scopes
	for _, p := range others {
		merged = unionScopes(merged, p.Scopes)
	}
	all := make([]ScopeParty, 0, 1+len(others))
	all = append(all, base)
	all = append(all, others...)
	return merged, resolveScopeDefaulted(merged, all...)
}
