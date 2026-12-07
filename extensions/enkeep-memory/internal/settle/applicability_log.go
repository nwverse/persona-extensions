package settle

// RED-PHASE STUB: behavior not implemented yet.

import (
	"io"
)

// This file is the E6 persisted form of the applicability corrections that the
// E1 replay (applicability_corrections.go) computes over: the JSONL line
// format of applicability-corrections.jsonl, its validation, a tolerant
// decoder, and the per-group selection that turns the log into the ordered
// []ApplicabilityCorrection E1 takes. It is a separate family member of the
// fact correction log (corrections.go) with its own file: the fact log
// requires a slot on every line and its readers count unreadable lines, so
// the two never share a file. Durable I/O and locking live in internal/store.
//
// The log is append-only. Nothing here edits or removes a line: a change of
// mind is a later revoke_applicability event.

// ApplicabilityLogVersion is the only line format version this reader knows.
// Lines with a larger version are skipped and reported, never guessed at.
const ApplicabilityLogVersion = 1

// ApplicabilityLogIDPrefix prefixes every content-derived event id.
const ApplicabilityLogIDPrefix = "ac-"

// MaxApplicabilityReasonRunes bounds the optional reason line. The reason is
// a short why, never a copy of anyone's words.
const MaxApplicabilityReasonRunes = 120

// ApplicabilityLogBy is the grade of who recorded an event.
type ApplicabilityLogBy string

const (
	// ApplicabilityByUser is the user's own statement: their words in the
	// main conversation, or a confirmation they gave on the phone. Only this
	// grade may widen a whole dimension, and it always overrides reading.
	ApplicabilityByUser ApplicabilityLogBy = "user"
	// ApplicabilityByReading is one reading of what a sentence itself says,
	// the same grade as the extraction model's reading. It may narrow and
	// name an addressee, never widen a whole dimension, and never revoke a
	// user event.
	ApplicabilityByReading ApplicabilityLogBy = "reading"
	// ApplicabilityByPeriodic is the output of a periodic (daily, weekly,
	// monthly) process. Periodic processes only produce suggestions; such a
	// line has no effect here: it is rejected on append and skipped (and
	// counted) on selection.
	ApplicabilityByPeriodic ApplicabilityLogBy = "periodic"
)

// Basis kinds. Each grade accepts only its own kinds, so a "user" line can
// only point at the main conversation, a phone confirmation, or a supervisor
// relaying the user's words; a coding-session speaker labelled "user" has no
// kind and is rejected.
const (
	BasisUserSaid           = "user_said"
	BasisPhoneConfirmed     = "phone_confirmed"
	BasisSupervisorRelayed  = "supervisor_relayed"
	BasisDraftRuling        = "draft_ruling"
	BasisPeriodicSuggestion = "periodic_suggestion"
)

// ApplicabilityBasis points at where the evidence for an event lives. It never
// carries the words themselves.
type ApplicabilityBasis struct {
	Kind   string `json:"kind"`
	Source string `json:"source,omitempty"`
	Ref    string `json:"ref"`
	Day    string `json:"day"`
	N      int    `json:"n,omitempty"`
}

// ApplicabilityLogEvent is one append-only line of
// applicability-corrections.jsonl. The struct field order is the line's field
// order, so encoding the same event twice yields identical bytes.
type ApplicabilityLogEvent struct {
	V    int                         `json:"v"`
	ID   string                      `json:"id"`
	At   string                      `json:"at"`
	Type ApplicabilityCorrectionType `json:"type"`
	// Group is the same-text group the correction applies to: every sibling
	// entry of one body text shares it, so a correction recorded before or
	// after a split reaches all of them.
	Group     string              `json:"group"`
	Dimension CorrectionDimension `json:"dimension,omitempty"`
	Place     *Place              `json:"place,omitempty"`
	Actor     ActorRole           `json:"actor,omitempty"`
	All       bool                `json:"all,omitempty"`
	Revokes   string              `json:"revokes,omitempty"`
	By        ApplicabilityLogBy  `json:"by"`
	Basis     ApplicabilityBasis  `json:"basis"`
	Reason    string              `json:"reason,omitempty"`
}

// ApplicabilityLogIssue reports one unreadable or invalid line with its
// 1-based line number. The decoder skips the line and reads on.
type ApplicabilityLogIssue struct {
	Line   int    `json:"line"`
	Reason string `json:"reason"`
}

// Error implements error.
func (e ApplicabilityLogIssue) Error() string {
	return ""
}

// ApplicabilityLogEventID derives the content id of an event from every
// field except id and at: the same fact recorded twice gets the same id,
// which is how re-runs deduplicate.
func ApplicabilityLogEventID(ev ApplicabilityLogEvent) string {
	return ""
}

// FinalizeApplicabilityLogEvent fills the format version (when unset) and the
// content id. Callers build an event, finalize it, then append it.
func FinalizeApplicabilityLogEvent(ev ApplicabilityLogEvent) ApplicabilityLogEvent {
	return ev
}

// ApplicabilityBasisKindAllowed reports whether a basis kind may back a line
// of the given grade.
func ApplicabilityBasisKindAllowed(by ApplicabilityLogBy, kind string) bool {
	return false
}

// ValidApplicabilityLogBy reports whether by is one of the three grades.
func ValidApplicabilityLogBy(by ApplicabilityLogBy) bool {
	return false
}

// ValidateApplicabilityBasis checks a basis against its grade. It returns a
// reason, or "" when valid.
func ValidateApplicabilityBasis(by ApplicabilityLogBy, b ApplicabilityBasis) string {
	return ""
}

// ValidateApplicabilityLogEvent checks the line format of one event (what the
// tolerant reader enforces). It returns a reason, or "" when valid. Periodic
// lines are well-formed here; they are refused on append and skipped on
// selection.
func ValidateApplicabilityLogEvent(ev ApplicabilityLogEvent) string {
	return ""
}

// ValidateApplicabilityLogAppend is the stricter check for a new line: the
// line format, a writable grade (periodic is refused), and an id that matches
// the content.
func ValidateApplicabilityLogAppend(ev ApplicabilityLogEvent) string {
	return ""
}

// EncodeApplicabilityLogEvent writes one event as a single compact JSON line
// followed by '\n'. Encoding the same event twice yields identical bytes.
func EncodeApplicabilityLogEvent(w io.Writer, ev ApplicabilityLogEvent) error {
	return nil
}

// DecodeApplicabilityLog parses an applicability-corrections.jsonl stream. It
// returns the valid events in file order and one issue per malformed or
// invalid line (bad JSON, unknown version, unknown type or grade, missing
// fields). Blank lines are skipped. It never panics.
func DecodeApplicabilityLog(r io.Reader) ([]ApplicabilityLogEvent, []ApplicabilityLogIssue) {
	return nil, nil
}

// ApplicabilityGroupOf maps an entry id to its same-text group with the
// caller's group function. The function is supplied by the caller because the
// suffix rule belongs to the merge package; a nil function means an entry is
// its own group.
func ApplicabilityGroupOf(entryID string, groupOf func(string) string) string {
	return ""
}

// ApplicabilitySelectStats counts what the selection left out for one group.
type ApplicabilitySelectStats struct {
	Group string `json:"group"`
	// Selected is the number of events handed to E1.
	Selected int `json:"selected"`
	// Periodic counts periodic-grade lines skipped.
	Periodic int `json:"periodic"`
	// ReadingRevokesUser counts reading revokes that pointed at a user event
	// and were skipped.
	ReadingRevokesUser int `json:"reading_revokes_user"`
}

// SelectApplicabilityCorrections returns the corrections of the group of
// entryID, ready to pass as the corrections argument of
// ApplicabilityFromEntry. Events are filtered to the group, periodic lines
// and reading revokes of user events are dropped (and counted), then ordered
// reading first and user last, each keeping its file order. Because E1 lets a
// later event override an earlier one, this order makes every user event win
// over every reading without changing E1. User lines are passed with
// DirectUser=true.
func SelectApplicabilityCorrections(events []ApplicabilityLogEvent, entryID string, groupOf func(string) string) ([]ApplicabilityCorrection, ApplicabilitySelectStats) {
	return nil, ApplicabilitySelectStats{}
}

