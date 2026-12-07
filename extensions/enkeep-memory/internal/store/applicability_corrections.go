package store

// RED-PHASE STUB: behavior not implemented yet.

// applicability-corrections.jsonl is the E6 append-only log of the two
// applicability correction kinds ("not applicable here", "applies here too")
// and their revokes; applicability-pairs.jsonl is the append-only record of
// side-by-side pairs. Both are separate from corrections.jsonl: this file never
// opens the fact correction log, so its bytes and every reader of it stay as
// they are. The event format and validation of the correction log live in
// internal/settle; this file owns durable I/O, locking, deduplication by id,
// and the small pair record.

import (
	"io"
	"path/filepath"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
)

// ApplicabilityCorrectionsFile is the applicability correction log inside the
// state directory.
const ApplicabilityCorrectionsFile = "applicability-corrections.jsonl"

// ApplicabilityPairsFile is the side-by-side pair record inside the state
// directory.
const ApplicabilityPairsFile = "applicability-pairs.jsonl"

// ApplicabilityCorrectionsPath returns the applicability correction log path.
func ApplicabilityCorrectionsPath(dir string) string {
	return filepath.Join(dir, ApplicabilityCorrectionsFile)
}

// ApplicabilityPairsPath returns the pair record path.
func ApplicabilityPairsPath(dir string) string {
	return filepath.Join(dir, ApplicabilityPairsFile)
}

// AppendApplicabilityCorrections validates every event first (nothing is
// written when any event is invalid), drops events whose id is already in the
// batch or in the file, and appends the rest under one lock. The file is
// created 0600 and an existing file is tightened to 0600. It returns the ids
// written and the ids skipped as already present, in input order.
func AppendApplicabilityCorrections(dir string, evs []settle.ApplicabilityLogEvent) (written, skipped []string, err error) {
	return nil, nil, nil
}

// LoadApplicabilityCorrections reads the log in append order. A missing file
// returns empty slices without error; unreadable lines are skipped and
// reported.
func LoadApplicabilityCorrections(dir string) ([]settle.ApplicabilityLogEvent, []settle.ApplicabilityLogIssue, error) {
	return nil, nil, nil
}

// Pair record types.
const (
	ApplicabilityPairType       = "pair"
	ApplicabilityPairRevokeType = "revoke_pair"
	// ApplicabilityPairIDPrefix prefixes every content-derived pair id.
	ApplicabilityPairIDPrefix = "ap-"
)

// ApplicabilityPairEvent is one append-only line of applicability-pairs.jsonl:
// two same-text groups that are shown side by side, or the revoke of such a
// pair. A pair references the two groups only; neither entry nor its evidence
// is touched. A and B are kept in sorted order so the id does not depend on
// input order.
type ApplicabilityPairEvent struct {
	V       int                       `json:"v"`
	ID      string                    `json:"id"`
	At      string                    `json:"at"`
	Type    string                    `json:"type"`
	A       string                    `json:"a,omitempty"`
	B       string                    `json:"b,omitempty"`
	Revokes string                    `json:"revokes,omitempty"`
	By      settle.ApplicabilityLogBy `json:"by"`
	Basis   settle.ApplicabilityBasis `json:"basis"`
	Reason  string                    `json:"reason,omitempty"`
}

// ApplicabilityPairEventID derives the content id from every field except id
// and at.
func ApplicabilityPairEventID(ev ApplicabilityPairEvent) string {
	return ""
}

// FinalizeApplicabilityPairEvent sorts the pair, fills the version and the
// content id.
func FinalizeApplicabilityPairEvent(ev ApplicabilityPairEvent) ApplicabilityPairEvent {
	return ev
}

// ValidateApplicabilityPairEvent checks the line format of a pair line. It
// returns a reason, or "" when valid.
func ValidateApplicabilityPairEvent(ev ApplicabilityPairEvent) string {
	return ""
}

// DecodeApplicabilityPairs parses applicability-pairs.jsonl tolerantly: valid
// lines in file order plus one issue per unreadable line.
func DecodeApplicabilityPairs(r io.Reader) ([]ApplicabilityPairEvent, []settle.ApplicabilityLogIssue) {
	return nil, nil
}

// AppendApplicabilityPairs validates every pair line first, then appends the
// ones whose id is not yet present, like AppendApplicabilityCorrections.
func AppendApplicabilityPairs(dir string, evs []ApplicabilityPairEvent) (written, skipped []string, err error) {
	return nil, nil, nil
}

// LoadApplicabilityPairs reads the pair record in append order. A missing file
// returns empty slices without error.
func LoadApplicabilityPairs(dir string) ([]ApplicabilityPairEvent, []settle.ApplicabilityLogIssue, error) {
	return nil, nil, nil
}

// ActiveApplicabilityPairs folds the pair record: pair lines minus the ones a
// later revoke_pair names, deduplicated by id, in first-appearance order.
func ActiveApplicabilityPairs(evs []ApplicabilityPairEvent) []ApplicabilityPairEvent {
	return nil
}
