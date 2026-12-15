package store

import (
	"strings"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

// SeenSessionKeyFromRef extracts the State.SeenSessions map key ("<machine>/<session>")
// from an agent evidence ref ("agents/<machine>/<session>"), returning "" for
// non-agent refs.
func SeenSessionKeyFromRef(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	id, ok := strings.CutPrefix(ref, "agents/")
	if !ok {
		return ""
	}
	if i := strings.IndexAny(id, "@#"); i >= 0 {
		id = id[:i]
	}
	return strings.TrimSpace(id)
}

// QuoteHint resolves read-only session-level provenance metadata for ref from
// s.SeenSessions. Returns a zero SessionQuoteHint when s is nil, ref does not
// refer to an agent session, or the session is absent from SeenSessions.
func (s *State) QuoteHint(ref string) entry.SessionQuoteHint {
	if s == nil || len(s.SeenSessions) == 0 {
		return entry.SessionQuoteHint{}
	}
	key := SeenSessionKeyFromRef(ref)
	if key == "" {
		return entry.SessionQuoteHint{}
	}
	ss := s.SeenSessions[key]
	if ss == nil {
		return entry.SessionQuoteHint{}
	}
	return entry.SessionQuoteHint{
		SessionClass:   ss.SessionClass,
		ByPersona:      ss.ByPersona,
		StickyBy:       ss.SessionClassReason,
		Cwd:            ss.Cwd,
		FirstMsgOrigin: ss.FirstMsgOrigin,
		FirstMsgRelay:  ss.FirstMsgRelay,
	}
}

// QuoteHintLookup returns a nil-safe entry.SessionHintLookup backed by s.
func (s *State) QuoteHintLookup() entry.SessionHintLookup {
	if s == nil {
		return nil
	}
	return s.QuoteHint
}
