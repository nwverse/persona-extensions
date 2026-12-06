package entry

import "strings"

// Channel is the WP-1.1 evidence channel (locked master plan §4.3): the deterministic,
// zero-model classification of how one evidence row's words reached the memory. The
// channel bounds what a single evidence row may do to a slot (fill, flip, challenge).
// ChannelOf derives it from the source code, the persisted authority and unit metadata;
// it is never taken from a model self-report (invariant I-1).
type Channel string

const (
	// ChannelConfirm is C0: structured strong credentials — calendar entries, contacts,
	// to-do decisions, ask-card answers, user phone-confirmed imports or marks.
	ChannelConfirm Channel = "confirm"
	// ChannelCorrect is C1: the user's own correction in a direct human, non-speech
	// session, at correction authority.
	ChannelCorrect Channel = "correct"
	// ChannelTyped is C2: the user's own typed line in a direct human, non-speech
	// session.
	ChannelTyped Channel = "typed"
	// ChannelASR is C3: a recording (source code S11) or an adapter-marked speech
	// transcription. Invariant I-9: a speech source can never become C1 correct, no
	// matter how explicit a "not A, but B" correction cue the transcript contains.
	ChannelASR Channel = "asr"
	// ChannelDerived is C4: someone else's relayed speech, assistant/agent lines, topic
	// pages, summaries, inference and every other low-tier source: a challenger only,
	// never closing a slot or writing authority back.
	ChannelDerived Channel = "derived"
)

// Channels lists all five channels in descending credential rank (C0 → C4).
var Channels = []Channel{ChannelConfirm, ChannelCorrect, ChannelTyped, ChannelASR, ChannelDerived}

// Valid reports whether c is one of the five locked channel values.
func (c Channel) Valid() bool {
	for _, x := range Channels {
		if c == x {
			return true
		}
	}
	return false
}

// ParseChannel normalizes s (trimmed, lower-cased) and returns the matching channel.
func ParseChannel(s string) (Channel, bool) {
	c := Channel(strings.ToLower(strings.TrimSpace(s)))
	return c, c.Valid()
}

// Weight is the deterministic credential rank used for sorting and conflict
// comparison (higher is stronger). It follows the §4.3 ordering C0 > C1 > C2 > C3 >
// C4; an unknown channel weighs 0. The numeric gaps leave room for future sub-ranks.
func (c Channel) Weight() int {
	switch c {
	case ChannelConfirm:
		return 50
	case ChannelCorrect:
		return 40
	case ChannelTyped:
		return 30
	case ChannelASR:
		return 20
	case ChannelDerived:
		return 10
	default:
		return 0
	}
}

// evidenceRoleUser is the wire value of voice.RoleUser ("user") on Evidence.Role.
// The entry package stays below the voice vocabulary package; the role is a persisted
// JSON string whose contract is the voice.Role* set.
const evidenceRoleUser = "user"

// UnitMeta is the minimal unit-level context ChannelOf needs beyond the per-line
// fields already carried on Evidence (Source, Ref, Authority, SessionClass, Who, Role,
// Reported). It is a pure data projection: the curator adapts curate.Unit into it at
// the call site (Ref prefix and kbsrc.Meta), and the settle package may pass the zero
// value because Ref already carries the unit-kind prefix for persisted rows.
type UnitMeta struct {
	// Kind is the unit's coarse kind, using the curator unit vocabulary
	// ("chats", "events", "meetings", "recordings", "todos", "asks", "agents",
	// "about", "memory", "ledger", "sent", "docs") or a chat transport kind
	// ("dm", "group", "bot", "mail"). Empty when unknown.
	Kind string
	// Transcribed marks the cited line/unit as adapter-produced speech-to-text,
	// for example a chat voice message whose archive carries a transcription marker
	// (master plan §7.2). Recording units are already identified by
	// Evidence.Source == SrcRecording and the "recordings/" Ref prefix and need no flag.
	Transcribed bool
}

// ChannelOf derives the channel of one evidence row. It is a pure function: no I/O,
// no model, no clock. The precedence is the locked §4.3 table plus invariant I-9:
//
//  1. Speech floor — S11 recordings, the "recordings/" Ref prefix or an adapter
//     transcription mark always yield ChannelASR. No explicit channel or authority can
//     lift a speech row to correct/typed/confirm (I-9, G15).
//  2. Explicit channel — a valid ev.Ch persisted by a source adapter with more exact
//     information is honored, subject to the speech floor above.
//  3. C0 confirm — AuthUserConfirmedSeed, the structured source codes S2 (ask-card
//     answers), S5 (to-do decisions), S9 (knowledge-base people/projects/relations),
//     and calendar event units ("events/" Ref prefix or UnitMeta.Kind == "events").
//  4. C1 correct — correction-level direct-self authority on a non-speech source.
//  5. C2 typed — the resolved user's own user-role line (Role "" is legacy evidence
//     written before roles were recorded; Who == WhoSelf is the resolved attribution).
//  6. C4 derived — every remaining source: reported speech, AI/agent/bot lines,
//     assistant notes, automated dispatch, ledger rows, summaries, unknown sources.
func ChannelOf(ev Evidence, meta UnitMeta) Channel {
	src := strings.TrimSpace(ev.Source)
	ref := strings.TrimSpace(ev.Ref)

	// 1. I-9 hard floor: speech-derived evidence is always C3.
	if src == SrcRecording || meta.Transcribed || strings.HasPrefix(ref, "recordings/") {
		return ChannelASR
	}

	// 2. An explicit adapter channel is the most exact per-line information.
	if ch := Channel(strings.TrimSpace(string(ev.Ch))); ch.Valid() {
		return ch
	}

	// 3. C0 structured strong credentials.
	if ev.Authority == AuthUserConfirmedSeed {
		return ChannelConfirm
	}
	switch src {
	case SrcAsk, SrcTodo, SrcKB:
		return ChannelConfirm
	}
	if meta.Kind == "events" || strings.HasPrefix(ref, "events/") {
		return ChannelConfirm
	}

	// 4. C1 direct self correction. The observe layer with the I-9 fix never assigns
	// AuthDirectSelfCorrection to S11 rows; the speech floor above is the second guard.
	if ev.Authority == AuthDirectSelfCorrection {
		return ChannelCorrect
	}

	// 5. C2 the user's own typed line in a direct human context.
	if ev.Who == WhoSelf && (ev.Role == "" || ev.Role == evidenceRoleUser) {
		return ChannelTyped
	}

	// 6. C4 everything else is a low-tier challenger source.
	return ChannelDerived
}
