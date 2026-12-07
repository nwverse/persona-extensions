package main

// RED-PHASE STUB: behavior not implemented yet.

// applicability-import is the one-off offline command that records
// applicability corrections ("not applicable here", "applies here too", their
// revokes) and side-by-side pairs from a local input file into the state
// directory's append-only applicability-corrections.jsonl and
// applicability-pairs.jsonl. It has three modes:
//
//   - -dry-run: read only. Prints, for every entry of every touched group and
//     every entry in the -expect file, whether it is carried in the main
//     conversation before and after the batch, and the entries that differ
//     from the expectation. Nothing is written.
//   - write (no -dry-run): validates the whole batch first and writes nothing
//     when any line is invalid; then appends the lines whose content id is not
//     yet in the log, so a second run of the same input writes nothing.
//   - -revoke <id> -reason <why>: appends one revoke line for an earlier event
//     or pair. Nothing is ever edited or removed.
//
// The input carries entry ids, labels, event fields and basis pointers only,
// never entry bodies or anyone's words; unknown fields are rejected. The
// command never opens corrections.jsonl and never writes state.json.

import (
	"errors"
	"strings"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
)

// applicabilityImportGroupOf maps an entry id to its same-text group. The
// group rule belongs to the merge package that splits one body into sibling
// entries; until it is wired here an entry is its own group, which is exact
// for state with no split siblings. Wiring replaces this function; the log
// format does not change.
var applicabilityImportGroupOf = func(id string) string { return strings.TrimSpace(id) }

// applicabilityImportNow is the clock for the at field and the default
// matching day; tests replace it.
var applicabilityImportNow = time.Now

type applicabilityImportInput struct {
	Events []applicabilityImportEventIn `json:"events"`
	Pairs  []applicabilityImportPairIn  `json:"pairs"`
}

type applicabilityImportEventIn struct {
	Label     string                             `json:"label,omitempty"`
	Entry     string                             `json:"entry"`
	Type      settle.ApplicabilityCorrectionType `json:"type"`
	Dimension settle.CorrectionDimension         `json:"dimension,omitempty"`
	Place     *settle.Place                      `json:"place,omitempty"`
	Actor     settle.ActorRole                   `json:"actor,omitempty"`
	All       bool                               `json:"all,omitempty"`
	Revokes   string                             `json:"revokes,omitempty"`
	By        settle.ApplicabilityLogBy          `json:"by"`
	Basis     settle.ApplicabilityBasis          `json:"basis"`
	Reason    string                             `json:"reason,omitempty"`
}

type applicabilityImportPairIn struct {
	Label  string                    `json:"label,omitempty"`
	A      string                    `json:"a"`
	B      string                    `json:"b"`
	By     settle.ApplicabilityLogBy `json:"by"`
	Basis  settle.ApplicabilityBasis `json:"basis"`
	Reason string                    `json:"reason,omitempty"`
}

type applicabilityImportExpect struct {
	Entries []applicabilityImportExpectRow `json:"entries"`
}

type applicabilityImportExpectRow struct {
	Label string `json:"label,omitempty"`
	Entry string `json:"entry"`
	// Main is "shown" or "hidden": whether the entry is carried in the main
	// conversation after the batch.
	Main string `json:"main"`
	// Cite, when set, is whether the carried line has a source note.
	Cite *bool `json:"cite,omitempty"`
}

type applicabilityImportOpts struct {
	StateDir     string
	InputPath    string
	ExpectPath   string
	DryRun       bool
	Revoke       string
	Reason       string
	BasisKind    string
	BasisRef     string
	BasisDay     string
	Day          string
	LegacyGlobal bool
}

type applicabilityMainResult struct {
	Shown  bool   `json:"shown"`
	Reason string `json:"reason,omitempty"`
	Cite   bool   `json:"cite"`
}

type applicabilityImportEventRow struct {
	ID     string `json:"id"`
	Label  string `json:"label,omitempty"`
	Entry  string `json:"entry,omitempty"`
	Group  string `json:"group"`
	Type   string `json:"type"`
	By     string `json:"by"`
	Status string `json:"status"` // new | already_present | written
}

type applicabilityImportPairRow struct {
	ID     string `json:"id"`
	Label  string `json:"label,omitempty"`
	A      string `json:"a,omitempty"`
	B      string `json:"b,omitempty"`
	Type   string `json:"type"`
	Status string `json:"status"`
}

type applicabilityImportEntryRow struct {
	Entry   string                  `json:"entry"`
	Label   string                  `json:"label,omitempty"`
	Group   string                  `json:"group"`
	Before  applicabilityMainResult `json:"before"`
	After   applicabilityMainResult `json:"after"`
	Changed bool                    `json:"changed"`
}

type applicabilityImportMismatch struct {
	Entry string `json:"entry"`
	Label string `json:"label,omitempty"`
	Want  string `json:"want"`
	Got   string `json:"got"`
}

type applicabilityImportReport struct {
	Command string                        `json:"command"`
	Mode    string                        `json:"mode"`
	Day     string                        `json:"day"`
	Events  []applicabilityImportEventRow `json:"events"`
	Pairs   []applicabilityImportPairRow  `json:"pairs"`
	Written int                           `json:"written"`
	Skipped int                           `json:"skipped"`
	Entries []applicabilityImportEntryRow `json:"entries"`
	// ShownToHidden lists entries carried before and not after, so a reviewer
	// can check that nothing outside the intended set stopped showing.
	ShownToHidden []string                      `json:"shown_to_hidden"`
	Mismatches    []applicabilityImportMismatch `json:"mismatches"`
	LogIssues     int                           `json:"log_issues"`
	PairIssues    int                           `json:"pair_issues"`
	Notes         []string                      `json:"notes,omitempty"`
}

func applicabilityImportCmd(args []string) error {
	return errors.New("applicability-import: not implemented")
}

func runApplicabilityImport(o applicabilityImportOpts) (*applicabilityImportReport, error) {
	return nil, errors.New("applicability-import: not implemented")
}
