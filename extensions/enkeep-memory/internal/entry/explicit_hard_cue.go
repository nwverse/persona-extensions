package entry

import (
	"regexp"
	"strings"
)

// explicitHardCue matches owner quotes that explicitly declare a rule as a
// hard rule / red line / non-negotiable boundary.
//
// It is intentionally separate from overview.contractHardCue and
// store.summaryContractHardCue so explicit red-line declarations never widen
// ordinary frustration-cue contract hardness checks (cueHits > 0 && userConfirmed).
var explicitHardCue = regexp.MustCompile(`(?i)` +
	`\b(?:red\s*line|hard\s+(?:rule|boundary|constraint|requirement)|non[- ]?negotiable|zero\s+tolerance|bottom\s+line|strict(?:ly)?\s+(?:forbidden|prohibited)|absolute(?:ly)?\s+(?:forbidden|prohibited|not\s+allowed)|mark\s+(?:this|it)\s+(?:as\s+)?(?:a\s+)?hard(?:\s+rule)?|treat\s+(?:this|it)\s+as\s+(?:a\s+)?(?:hard\s+rule|red\s*line))\b|` +
	`红线|底线|死线|铁律|硬规则|硬规矩|硬边界|硬性(?:要求|规定|规则|底线)|绝对不(?:许|能|允许|可以|行)|严禁|绝不允许|绝不可(?:以|能)?|不容(?:商量|妥协|打破|违背)|不可(?:逾越|突破|触碰)|标(?:记)?为?硬(?:规则|规矩)?`)

// MatchesExplicitHardCue reports whether quote contains an explicit hard-rule
// declaration matching the independent explicitHardCue vocabulary.
func MatchesExplicitHardCue(quote string) bool {
	q := strings.TrimSpace(quote)
	if q == "" {
		return false
	}
	return explicitHardCue.MatchString(q)
}

// ExplicitHardCueEvidenceHit reports whether ev satisfies the strict owner-quote
// gate (ClassifyOwnerQuote under ProfileStrict == OwnerQuoteDirect) and quote
// matches the independent explicitHardCue vocabulary.
func ExplicitHardCueEvidenceHit(ev Evidence, hint SessionQuoteHint, quote string) bool {
	if ClassifyOwnerQuote(ev, hint, ProfileStrict) != OwnerQuoteDirect {
		return false
	}
	return MatchesExplicitHardCue(quote)
}

// IsRootEntryForExplicitHardCue reports whether e is a live root entry eligible
// to emit an explicit hard-rule promotion proposal. Child members (Parent != "")
// and merged entries (MergedInto != "") are never eligible so child/cold
// confirmations cannot propagate upward.
func IsRootEntryForExplicitHardCue(e *Entry) bool {
	if e == nil || !e.Live() {
		return false
	}
	if strings.TrimSpace(e.Parent) != "" || strings.TrimSpace(e.MergedInto) != "" {
		return false
	}
	return true
}

// FindRootEntryExplicitHardCue checks ONLY e's direct inline Evidence (never
// e.Members, never e.MemberSummary / cold descendants, and never Pinned,
// Verdicts, or HasUserConfirmed) and returns the latest matching strict direct
// owner quote when all three conditions hold:
//  1. ClassifyOwnerQuote(ev, lookup(ev.Ref), ProfileStrict) == OwnerQuoteDirect;
//  2. e is a live root entry (Parent == "" and MergedInto == "");
//  3. the resolved quote matches the independent explicitHardCue vocabulary.
func FindRootEntryExplicitHardCue(e *Entry, lookup SessionHintLookup, quoteOf func(Evidence) string) (string, bool) {
	if !IsRootEntryForExplicitHardCue(e) {
		return "", false
	}
	for i := len(e.Evidence) - 1; i >= 0; i-- {
		ev := e.Evidence[i]
		q := ev.Quote
		if quoteOf != nil {
			q = quoteOf(ev)
		}
		if ExplicitHardCueEvidenceHit(ev, LookupSessionHint(lookup, ev.Ref), q) {
			return strings.TrimSpace(q), true
		}
	}
	return "", false
}
