package entry

import "strings"

// OwnerQuoteProfile selects the strictness tier of ClassifyOwnerQuote.
type OwnerQuoteProfile uint8

const (
	// ProfileDefault is the standard profile used by resident compilation, ledger,
	// recall, portrait, and overview provenance paths.
	ProfileDefault OwnerQuoteProfile = iota
	// ProfileStrict is the stricter profile used by hard-rule promotion bases;
	// it excludes legacy-unknown enkeep.ses_* sessions, weak path/marker signals,
	// and empty-authority/empty-session-class legacy ledger entries.
	ProfileStrict
)

// String returns the canonical snake_case name of p.
func (p OwnerQuoteProfile) String() string {
	switch p {
	case ProfileStrict:
		return "strict"
	default:
		return "default"
	}
}

// OwnerQuoteClass is the deterministic provenance classification returned by
// ClassifyOwnerQuote.
type OwnerQuoteClass uint8

const (
	OwnerQuoteNotOwner OwnerQuoteClass = iota
	OwnerQuoteDirect
	OwnerQuoteLegacyUnknown
	OwnerQuoteAutomated
)

// String returns the canonical snake_case bucket name of c.
func (c OwnerQuoteClass) String() string {
	switch c {
	case OwnerQuoteDirect:
		return "direct"
	case OwnerQuoteLegacyUnknown:
		return "legacy_unknown"
	case OwnerQuoteAutomated:
		return "automated"
	default:
		return "not_owner"
	}
}

// SessionQuoteHint carries read-only persisted/structural session provenance
// metadata resolved from store.State.SeenSessions (or live source metadata on
// the write path). Volatile write-time relay booleans are intentionally omitted;
// the write path records detected relays via Authority=AuthAutomatedDispatch.
type SessionQuoteHint struct {
	SessionClass   SessionClass
	ByPersona      bool
	StickyBy       string
	Cwd            string
	FirstMsgOrigin string
	FirstMsgRelay  string
}

// SessionHintLookup resolves a SessionQuoteHint for an evidence ref (for example
// "agents/<machine>/<session>"). A nil lookup behaves like ZeroSessionHintLookup.
type SessionHintLookup func(ref string) SessionQuoteHint

// ZeroSessionHintLookup returns a zero SessionQuoteHint for every ref.
// Used by pure evidence-local (Class B) helpers without store access.
func ZeroSessionHintLookup(string) SessionQuoteHint { return SessionQuoteHint{} }

// LookupSessionHint safely invokes lookup(ref), returning a zero hint when lookup is nil.
func LookupSessionHint(lookup SessionHintLookup, ref string) SessionQuoteHint {
	if lookup == nil {
		return SessionQuoteHint{}
	}
	return lookup(ref)
}

// ClassifyOwnerQuote classifies whether ev represents a genuine owner-authored
// direct quote under the supplied session hint and strictness profile.
//
// In this initial plumbing commit it preserves exact legacy
// IsNonS6UserQuoteEvidence semantics (zero behavior change) before the unified
// precedence switch.
func ClassifyOwnerQuote(ev Evidence, _ SessionQuoteHint, _ OwnerQuoteProfile) OwnerQuoteClass {
	if ev.Reported {
		return OwnerQuoteNotOwner
	}
	src := strings.TrimSpace(ev.Source)
	ref := strings.TrimSpace(ev.Ref)
	if src == SrcMemory || strings.EqualFold(src, "seed") || strings.HasPrefix(strings.ToLower(ref), "seed") {
		return OwnerQuoteNotOwner
	}
	if ev.Authority == AuthAutomatedDispatch || ev.SessionClass == SessionScheduled {
		return OwnerQuoteAutomated
	}
	if strings.EqualFold(strings.TrimSpace(ev.Role), "user") ||
		ev.Authority == AuthDirectSelfStatement ||
		ev.Authority == AuthDirectSelfCorrection {
		return OwnerQuoteDirect
	}
	return OwnerQuoteNotOwner
}

// IsOwnerQuote reports whether ClassifyOwnerQuote(ev, hint, prof) qualifies as
// an owner quote under prof. ProfileDefault admits both OwnerQuoteDirect and
// OwnerQuoteLegacyUnknown; ProfileStrict admits only OwnerQuoteDirect.
func IsOwnerQuote(ev Evidence, hint SessionQuoteHint, prof OwnerQuoteProfile) bool {
	cls := ClassifyOwnerQuote(ev, hint, prof)
	if prof == ProfileStrict {
		return cls == OwnerQuoteDirect
	}
	return cls == OwnerQuoteDirect || cls == OwnerQuoteLegacyUnknown
}

// IsOwnerQuoteWithLookup resolves the session hint for ev.Ref via lookup and
// evaluates IsOwnerQuote under prof.
func IsOwnerQuoteWithLookup(ev Evidence, lookup SessionHintLookup, prof OwnerQuoteProfile) bool {
	return IsOwnerQuote(ev, LookupSessionHint(lookup, ev.Ref), prof)
}
