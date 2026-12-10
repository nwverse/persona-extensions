package main

// applicability-import is the one-off offline command that records
// applicability corrections ("not applicable here", "applies here too", their
// revokes) and side-by-side pairs from a local input file into the state
// directory's append-only applicability-corrections.jsonl and
// applicability-pairs.jsonl:
//
//   - by default it only reads: it prints, for every entry of every touched
//     group and every entry in the -expect file, whether it is carried in the
//     main conversation before and after the batch, and the entries that
//     differ from the expectation. Nothing is written (-dry-run says the same
//     explicitly).
//   - -apply validates the whole batch first and writes nothing when any line
//     is invalid or any expectation does not hold; then appends the lines
//     whose content id is not yet in the log, so a second run of the same
//     input writes nothing.
//   - -revoke <id> -reason <why> (with -apply to write) appends one revoke line
//     for an earlier event or pair, a revoke included, so a mistaken revoke is
//     undone by revoking it. A target that is already revoked writes nothing.
//     Nothing is ever edited or removed.
//
// A place exclusion at a bare system root is refused unless the input line
// explicitly sets "whole_system": true (which records origin="import" on the
// written log line so offline audits can count imported whole-system
// exclusions). Without "whole_system": true, a bare system root cannot be told
// from a main-conversation exclusion and is refused; do not substitute
// dimension="place" with all=true.
//
// Side-by-side pairs are refused during import because no runtime path reads
// applicability-pairs.jsonl yet. Portrait carriers are refused during import;
// record user-grade corrections on their backing curated entry IDs instead.
// Ledger rules and exported overview exit IDs are resolved from their state
// sidecars; retired, merged, tombstoned, inactive, or unbacked targets are
// skipped and reported with their reason and merge target without rewriting to
// successors, while unknown targets missing from state, ledger, and overview
// refuse the whole batch.
//
// The input carries entry ids, labels, event fields and basis pointers only,
// never entry bodies or anyone's words; unknown fields are rejected. The
// command never opens corrections.jsonl and never writes state.json.
//
// When claims_read is "on" (via -claims-read on or ENKEEP_CLAIMS_READ=on),
// main-conversation verification uses per-group claims reading
// (settle.SelectClaimsCorrections, ReadEntryClaims/ReadClaimsMembers, and
// MatchClaims). Verifying main-space exclusions against the main conversation
// requires claims_read=on; when unset (default off), off, or shadow the legacy
// entry-level matcher runs unchanged.

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/overview"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/portrait"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// applicabilityImportNow is the clock for the at field and the default
// matching day; tests replace it.
var applicabilityImportNow = time.Now

type applicabilityImportInput struct {
	Events []applicabilityImportEventIn `json:"events"`
	Pairs  []applicabilityImportPairIn  `json:"pairs"`
}

type applicabilityImportEventIn struct {
	Label       string                             `json:"label,omitempty"`
	Entry       string                             `json:"entry"`
	Type        settle.ApplicabilityCorrectionType `json:"type"`
	Dimension   settle.CorrectionDimension         `json:"dimension,omitempty"`
	Place       *settle.Place                      `json:"place,omitempty"`
	Actor       settle.ActorRole                   `json:"actor,omitempty"`
	All         bool                               `json:"all,omitempty"`
	WholeSystem bool                               `json:"whole_system,omitempty"`
	Revokes     string                             `json:"revokes,omitempty"`
	By          settle.ApplicabilityLogBy          `json:"by"`
	Basis       settle.ApplicabilityBasis          `json:"basis"`
	Reason      string                             `json:"reason,omitempty"`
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
	ClaimsRead   string
	InputPath    string
	ExpectPath   string
	DryRun       bool
	Apply        bool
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
	ID         string `json:"id"`
	Label      string `json:"label,omitempty"`
	Entry      string `json:"entry,omitempty"`
	Group      string `json:"group"`
	Type       string `json:"type"`
	By         string `json:"by"`
	Status     string `json:"status"` // new | already_present | written | skipped_target
	SkipReason string `json:"skip_reason,omitempty"`
	MergedInto string `json:"merged_into,omitempty"`
	Scope      string `json:"scope,omitempty"`
	Warning    string `json:"warning,omitempty"`
}

const (
	applicabilityImportCarrierScopeNote    = "applies only to rows carrying this carrier ID (per-turn standing, hub memory.entries, and same-ID recall); does not affect backing entries, other rows sharing those backing entries, or portrait aggregation"
	applicabilityImportReadingWholeSysWarn = "reading-grade whole-system exclusion has no runtime effect until wire_applicability is enabled"
	applicabilityImportUserWholeSysWarn    = "while wire_applicability is off, user-grade whole-system exclusion omits this item conservatively across all surfaces"
	applicabilityImportExpectWireNote      = "-expect main-conversation verification reflects runtime behavior once wire_applicability is enabled"
)

type applicabilityImportSkippedTarget struct {
	Entry      string `json:"entry"`
	Label      string `json:"label,omitempty"`
	Reason     string `json:"reason"`
	MergedInto string `json:"merged_into,omitempty"`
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
	Command          string                        `json:"command"`
	Mode             string                        `json:"mode"`
	ClaimsRead       string                        `json:"claims_read,omitempty"`
	ClaimsReadSource string                        `json:"claims_read_source,omitempty"`
	Day              string                        `json:"day"`
	Events           []applicabilityImportEventRow `json:"events"`
	Pairs            []applicabilityImportPairRow  `json:"pairs"`
	Written          int                           `json:"written"`
	Skipped          int                           `json:"skipped"`
	Entries          []applicabilityImportEntryRow `json:"entries"`
	// ShownToHidden lists entries carried before and not after, so a reviewer
	// can check that nothing outside the intended set stopped showing.
	ShownToHidden  []string                           `json:"shown_to_hidden"`
	Mismatches     []applicabilityImportMismatch      `json:"mismatches"`
	SkippedTargets []applicabilityImportSkippedTarget `json:"skipped_targets,omitempty"`
	LogIssues      int                                `json:"log_issues"`
	PairIssues     int                                `json:"pair_issues"`
	Notes          []string                           `json:"notes,omitempty"`
}

func applicabilityImportCmd(args []string) error {
	fs := flag.NewFlagSet("applicability-import", flag.ContinueOnError)
	var o applicabilityImportOpts
	fs.StringVar(&o.StateDir, "state", "", "extension data directory (state.json and the applicability logs)")
	fs.StringVar(&o.ClaimsRead, "claims-read", "", "claims reading mode: off, shadow, or on (default: off; overrides ENKEEP_CLAIMS_READ)")
	fs.StringVar(&o.InputPath, "in", "", "local input file: {\"events\":[...],\"pairs\":[...]}")
	fs.StringVar(&o.ExpectPath, "expect", "", "optional expectation file: {\"entries\":[{\"entry\":...,\"main\":\"shown|hidden\",\"cite\":bool}]}")
	fs.BoolVar(&o.Apply, "apply", false, "write the batch or the revoke (without it the command only reports)")
	fs.BoolVar(&o.DryRun, "dry-run", false, "only report (the default; kept for compatibility, cannot be combined with -apply)")
	fs.StringVar(&o.Revoke, "revoke", "", "append a revoke for this event or pair id (instead of -in)")
	fs.StringVar(&o.Reason, "reason", "", "short reason for -revoke (required with -revoke, at most 120 characters)")
	fs.StringVar(&o.BasisKind, "basis-kind", "", "basis kind for -revoke (default: supervisor_relayed for user lines, draft_ruling for reading lines)")
	fs.StringVar(&o.BasisRef, "basis-ref", "", "basis reference for -revoke (default: revoke/<id>)")
	fs.StringVar(&o.BasisDay, "basis-day", "", "basis day YYYY-MM-DD for -revoke (default: today)")
	fs.StringVar(&o.Day, "day", "", "matching day YYYY-MM-DD for the before/after report (default: today)")
	fs.BoolVar(&o.LegacyGlobal, "legacy-global", true, "read a global scope as the old default fill (unstated, so its source note is kept) in the before/after report; an entry marked as default-filled is always read so")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments %q: every option starts with -", fs.Args())
	}
	rep, runErr := runApplicabilityImport(o)
	if rep != nil {
		enc := json.NewEncoder(os.Stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil && runErr == nil {
			runErr = err
		}
	}
	return runErr
}

func runApplicabilityImport(o applicabilityImportOpts) (*applicabilityImportReport, error) {
	claimsRead, claimsReadSource, err := resolveOfflineClaimsReadFlag(o.ClaimsRead, curate.ClaimsReadOff)
	if err != nil {
		return nil, err
	}
	dir := strings.TrimSpace(o.StateDir)
	if dir == "" {
		return nil, errors.New("-state is required (the extension data directory)")
	}
	if o.Apply && o.DryRun {
		return nil, errors.New("-apply and -dry-run cannot be combined")
	}
	write := o.Apply
	revoke := strings.TrimSpace(o.Revoke)
	in := strings.TrimSpace(o.InputPath)
	if (revoke == "") == (in == "") {
		return nil, errors.New("give exactly one of -in or -revoke")
	}
	now := applicabilityImportNow().UTC()
	at := now.Format(time.RFC3339)
	day := strings.TrimSpace(o.Day)
	if day == "" {
		day = now.Format("2006-01-02")
	}

	existing, logIssues, err := store.LoadApplicabilityCorrections(dir)
	if err != nil {
		return nil, err
	}
	existingPairs, pairIssues, err := store.LoadApplicabilityPairs(dir)
	if err != nil {
		return nil, err
	}

	st, err := loadApplicabilityImportState(dir)
	if err != nil {
		return nil, err
	}
	src, err := loadOfflineExitSources(dir)
	if err != nil {
		return nil, err
	}
	ovSt := overview.ExitStateFor(st, false)

	var newEvents []settle.ApplicabilityLogEvent
	var skippedEventRows []applicabilityImportEventRow
	var skippedTargets []applicabilityImportSkippedTarget
	var newPairs []store.ApplicabilityPairEvent
	labels := map[string]string{} // event/pair id -> label
	entryOf := map[string]string{}
	var notes []string
	touched := map[string]bool{}
	if revoke != "" {
		rv, err := buildApplicabilityRevoke(o, revoke, at, now.Format("2006-01-02"), existing, existingPairs)
		if err != nil {
			return nil, err
		}
		if rv.event != nil {
			newEvents = append(newEvents, *rv.event)
		}
		if rv.pair != nil {
			newPairs = append(newPairs, *rv.pair)
		}
		if rv.group != "" {
			touched[rv.group] = true
		}
		if rv.note != "" {
			notes = append(notes, rv.note)
		}
	} else {
		spec, err := loadApplicabilityImportInput(in)
		if err != nil {
			return nil, err
		}
		newEvents, skippedEventRows, skippedTargets, err = buildApplicabilityBatch(spec, at, existing, st, ovSt, src, labels, entryOf)
		if err != nil {
			return nil, err
		}
	}

	var expect applicabilityImportExpect
	if p := strings.TrimSpace(o.ExpectPath); p != "" {
		if expect, err = loadApplicabilityImportExpect(p); err != nil {
			return nil, err
		}
		var expectProblems []string
		for i, row := range expect.Entries {
			id := strings.TrimSpace(row.Entry)
			if tgt := resolveImportTarget(id, st, ovSt, src); tgt.refuse != "" {
				expectProblems = append(expectProblems, fmt.Sprintf("expect row %d: %s", i+1, tgt.refuse))
			}
		}
		if len(expectProblems) > 0 {
			return nil, fmt.Errorf("expect refused, nothing was written:\n  %s", strings.Join(expectProblems, "\n  "))
		}
	}

	rep := &applicabilityImportReport{
		Command:          "applicability-import",
		Mode:             applicabilityImportMode(write, revoke != ""),
		ClaimsRead:       claimsRead,
		ClaimsReadSource: claimsReadSource,
		Day:              day,
		Events:           []applicabilityImportEventRow{},
		Pairs:            []applicabilityImportPairRow{},
		Entries:          []applicabilityImportEntryRow{},
		ShownToHidden:    []string{},
		Mismatches:       []applicabilityImportMismatch{},
		SkippedTargets:   skippedTargets,
		LogIssues:        len(logIssues),
		PairIssues:       len(pairIssues),
		Notes:            notes,
	}
	if o.LegacyGlobal {
		rep.Notes = append(rep.Notes, "every global scope is read as the old default fill (unstated)")
	}

	present := map[string]bool{}
	for _, ev := range existing {
		present[ev.ID] = true
	}
	for _, pr := range existingPairs {
		present[pr.ID] = true
	}
	toAdd := make([]settle.ApplicabilityLogEvent, 0, len(newEvents))
	var hasCarrier, hasReadingWholeSys, hasUserWholeSys bool
	for _, ev := range newEvents {
		status := "new"
		if present[ev.ID] {
			status = "already_present"
		} else {
			present[ev.ID] = true
			toAdd = append(toAdd, ev)
		}
		row := applicabilityImportEventRow{
			ID: ev.ID, Label: labels[ev.ID], Entry: entryOf[ev.ID], Group: ev.Group,
			Type: string(ev.Type), By: string(ev.By), Status: status,
		}
		targetID := entryOf[ev.ID]
		if targetID == "" {
			targetID = ev.Group
		}
		if tgt := resolveImportTarget(targetID, st, ovSt, src); tgt.kind == importTargetLedger || tgt.kind == importTargetOverview {
			row.Scope = applicabilityImportCarrierScopeNote
			hasCarrier = true
		}
		if ev.Origin == settle.OriginImport && applicabilityBareSystemExclusion(ev) {
			switch ev.By {
			case settle.ApplicabilityByReading:
				row.Warning = applicabilityImportReadingWholeSysWarn
				hasReadingWholeSys = true
			case settle.ApplicabilityByUser:
				row.Warning = applicabilityImportUserWholeSysWarn
				hasUserWholeSys = true
			}
		}
		rep.Events = append(rep.Events, row)
	}
	if hasReadingWholeSys {
		rep.Notes = append(rep.Notes, applicabilityImportReadingWholeSysWarn)
	}
	if hasUserWholeSys {
		rep.Notes = append(rep.Notes, applicabilityImportUserWholeSysWarn)
	}
	if strings.TrimSpace(o.ExpectPath) != "" && (hasCarrier || hasReadingWholeSys || hasUserWholeSys) {
		rep.Notes = append(rep.Notes, applicabilityImportExpectWireNote)
	}
	rep.Events = append(rep.Events, skippedEventRows...)
	pairsToAdd := make([]store.ApplicabilityPairEvent, 0, len(newPairs))
	for _, pr := range newPairs {
		status := "new"
		if present[pr.ID] {
			status = "already_present"
		} else {
			present[pr.ID] = true
			pairsToAdd = append(pairsToAdd, pr)
		}
		rep.Pairs = append(rep.Pairs, applicabilityImportPairRow{
			ID: pr.ID, Label: labels[pr.ID], A: pr.A, B: pr.B, Type: pr.Type, Status: status,
		})
	}

	// Before/after in the main conversation for every entry or carrier of every
	// touched group and every expected entry.
	after := append(append([]settle.ApplicabilityLogEvent{}, existing...), toAdd...)
	for _, ev := range newEvents {
		touched[ev.Group] = true
	}
	expectLabel := map[string]string{}
	targets := map[string]bool{}
	for _, row := range expect.Entries {
		id := strings.TrimSpace(row.Entry)
		targets[id] = true
		if row.Label != "" {
			expectLabel[id] = row.Label
		}
	}
	for _, ev := range newEvents {
		if id := entryOf[ev.ID]; id != "" {
			targets[id] = true
		}
	}
	for g := range touched {
		if tgt := resolveImportTarget(g, st, ovSt, src); tgt.refuse == "" && tgt.skipReason == "" {
			targets[g] = true
		}
	}
	for id := range st.Entries {
		if touched[settle.ApplicabilityGroupOf(id, settle.DefaultCorrectionGroupID)] {
			targets[id] = true
		}
	}
	ids := make([]string, 0, len(targets))
	for id := range targets {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	results := map[string]applicabilityMainResult{}
	beforeClaims := buildSharedClaimsInputFromLog(st, claimsRead, existing, nil, nil)
	afterClaims := buildSharedClaimsInputFromLog(st, claimsRead, after, nil, nil)
	beforeIdx := settle.NewApplicabilityCorrectionIndex(existing)
	afterIdx := settle.NewApplicabilityCorrectionIndex(after)
	for _, id := range ids {
		tgt := resolveImportTarget(id, st, ovSt, src)
		if tgt.refuse != "" || tgt.skipReason != "" {
			continue
		}
		before := applicabilityMainMatchTarget(tgt, beforeClaims, beforeIdx, o.LegacyGlobal, day, claimsRead)
		aft := applicabilityMainMatchTarget(tgt, afterClaims, afterIdx, o.LegacyGlobal, day, claimsRead)
		results[id] = aft
		label := expectLabel[id]
		rep.Entries = append(rep.Entries, applicabilityImportEntryRow{
			Entry: id, Label: label, Group: settle.ApplicabilityGroupOf(id, settle.DefaultCorrectionGroupID),
			Before: before, After: aft, Changed: before != aft,
		})
		if before.Shown && !aft.Shown {
			rep.ShownToHidden = append(rep.ShownToHidden, id)
		}
	}
	for _, row := range expect.Entries {
		id := strings.TrimSpace(row.Entry)
		got, ok := results[id]
		if !ok {
			rep.Mismatches = append(rep.Mismatches, applicabilityImportMismatch{Entry: id, Label: row.Label, Want: row.Main, Got: "missing"})
			continue
		}
		want := strings.TrimSpace(row.Main)
		gotMain := "hidden"
		if got.Shown {
			gotMain = "shown"
		}
		if want != gotMain {
			rep.Mismatches = append(rep.Mismatches, applicabilityImportMismatch{Entry: id, Label: row.Label, Want: want, Got: gotMain})
			continue
		}
		if row.Cite != nil && got.Shown && *row.Cite != got.Cite {
			rep.Mismatches = append(rep.Mismatches, applicabilityImportMismatch{
				Entry: id, Label: row.Label,
				Want: fmt.Sprintf("shown cite=%t", *row.Cite), Got: fmt.Sprintf("shown cite=%t", got.Cite),
			})
		}
	}

	totalInputs := len(newEvents) + len(skippedEventRows) + len(newPairs)
	if !write {
		rep.Skipped = totalInputs - len(toAdd) - len(pairsToAdd)
		return rep, nil
	}
	if len(rep.Mismatches) > 0 {
		rep.Skipped = totalInputs
		return rep, fmt.Errorf("%d expectation(s) do not hold; nothing was written", len(rep.Mismatches))
	}
	written, _, err := store.AppendApplicabilityCorrections(dir, toAdd)
	if err != nil {
		return nil, err
	}
	pw, _, err := store.AppendApplicabilityPairs(dir, pairsToAdd)
	if err != nil {
		return nil, err
	}
	done := map[string]bool{}
	for _, id := range append(written, pw...) {
		done[id] = true
	}
	for i := range rep.Events {
		if rep.Events[i].Status == "new" && done[rep.Events[i].ID] {
			rep.Events[i].Status = "written"
		}
	}
	for i := range rep.Pairs {
		if done[rep.Pairs[i].ID] {
			rep.Pairs[i].Status = "written"
		}
	}
	rep.Written = len(written) + len(pw)
	rep.Skipped = totalInputs - rep.Written
	return rep, nil
}

func applicabilityImportMode(write, revoke bool) string {
	switch {
	case revoke && !write:
		return "revoke_dry_run"
	case revoke:
		return "revoke"
	case !write:
		return "dry_run"
	}
	return "write"
}

func applicabilityMainMatchTarget(tgt importTarget, claimsIn sharedClaimsInput, idx *settle.ApplicabilityCorrectionIndex, legacyGlobal bool, day, claimsRead string) applicabilityMainResult {
	if tgt.kind == importTargetEntry && tgt.entry != nil {
		return applicabilityMainMatchIndexed(tgt.entry, claimsIn, idx, legacyGlobal, day, claimsRead)
	}
	mainSess := settle.SessionFacts{
		Place:            settle.Place{System: settle.SystemPersona},
		MainConversation: true,
		Actor:            settle.ActorMain,
		Now:              day,
	}
	if curate.NormalizeClaimsRead(claimsRead) == curate.ClaimsReadOn {
		res := exitline.ReadingFromEntriesResolved(claimsIn.Source, tgt.id, tgt.backing, claimsIn.Base)
		m := settle.MatchClaims(res.Reading, mainSess)
		return applicabilityMainResult{Shown: m.Shown, Reason: string(m.Reason), Cite: m.Cite}
	}
	members := make([]settle.ClaimsMember, 0, len(tgt.backing))
	for _, e := range tgt.backing {
		members = append(members, settle.ClaimsMember{
			Entry: e,
			Born:  entry.ClaimBirthChannel(e),
		})
	}
	ctx := claimsIn.Base
	ctx.ID = tgt.id
	ctx.Corrections = idx.Select(tgt.id, settle.DefaultCorrectionGroupID)
	m := settle.MatchClaims(settle.ReadClaimsMembers(members, ctx), mainSess)
	return applicabilityMainResult{Shown: m.Shown, Reason: string(m.Reason), Cite: m.Cite}
}

type importTargetKind string

const (
	importTargetEntry    importTargetKind = "entry"
	importTargetLedger   importTargetKind = "ledger"
	importTargetOverview importTargetKind = "overview"
)

type importTarget struct {
	id         string
	kind       importTargetKind
	entry      *entry.Entry
	backing    []*entry.Entry
	skipReason string
	mergedInto string
	refuse     string
}

func resolveImportTarget(id string, st, ovSt *store.State, src offlineExitSources) importTarget {
	id = strings.TrimSpace(id)
	if id == "" {
		return importTarget{skipReason: "missing"}
	}
	lookup := store.EntryLookup(st)
	if lookup != nil {
		if e := lookup(id); e != nil {
			if e.Live() {
				return importTarget{id: id, kind: importTargetEntry, entry: e, backing: []*entry.Entry{e}}
			}
			if mi := resolveEntryMergedInto(st, e); mi != "" {
				return importTarget{id: id, kind: importTargetEntry, skipReason: "merged", mergedInto: mi}
			}
			return importTarget{id: id, kind: importTargetEntry, skipReason: inactiveEntryReason(e)}
		}
	}
	if isPortraitCarrierID(id, src.Portrait) {
		return importTarget{
			id:     id,
			refuse: fmt.Sprintf("portrait carrier %q is not supported by applicability-import; record user-grade corrections on the backing curated entry IDs instead", id),
		}
	}
	if strings.HasPrefix(id, "ov:") {
		baseID, hasExitClass, valid := parseOverviewCarrierID(id)
		if !valid || src.Overview == nil {
			return importTarget{id: id, kind: importTargetOverview, skipReason: "missing"}
		}
		p := src.Overview.Patterns[baseID]
		if p == nil {
			return importTarget{id: id, kind: importTargetOverview, skipReason: "missing"}
		}
		if p.Lifecycle == overview.Retired {
			if mi := resolveOverviewMergedInto(ovSt, src.Overview, p); mi != "" {
				return importTarget{id: id, kind: importTargetOverview, skipReason: "merged", mergedInto: mi}
			}
			return importTarget{id: id, kind: importTargetOverview, skipReason: "retired"}
		}
		if p.Lifecycle == overview.EraClosed {
			return importTarget{id: id, kind: importTargetOverview, skipReason: "era_closed"}
		}
		if !p.Used() {
			return importTarget{id: id, kind: importTargetOverview, skipReason: "inactive:" + strings.TrimSpace(p.Lifecycle)}
		}
		wantExitID := overview.ExitID(ovSt, p)
		if wantExitID == "" {
			return importTarget{id: id, kind: importTargetOverview, skipReason: "not_exported"}
		}
		if !hasExitClass || id != wantExitID {
			return importTarget{
				id:     id,
				kind:   importTargetOverview,
				refuse: fmt.Sprintf("overview carrier %q does not match its runtime exit ID %q (use the exported exit ID with its exit class)", id, wantExitID),
			}
		}
		backing := liveEntriesByIDs(st, p.EvidenceIDs, p.CoveredIDs)
		if len(backing) == 0 {
			return importTarget{id: id, kind: importTargetOverview, skipReason: "no_live_backing"}
		}
		return importTarget{id: id, kind: importTargetOverview, backing: backing}
	}
	if src.Ledger != nil {
		if r := src.Ledger.Rules[id]; r != nil {
			if mi := strings.TrimSpace(r.MergedInto); mi != "" {
				target := mi
				if resolved := src.Ledger.Resolve(id); resolved != nil && strings.TrimSpace(resolved.ID) != "" && resolved.ID != id {
					target = resolved.ID
				}
				return importTarget{id: id, kind: importTargetLedger, skipReason: "merged", mergedInto: target}
			}
			if r.Status == ledger.StatusRetired {
				return importTarget{id: id, kind: importTargetLedger, skipReason: "retired"}
			}
			if r.Status == ledger.StatusDemoted {
				return importTarget{id: id, kind: importTargetLedger, skipReason: "demoted"}
			}
			if !r.Status.Live() {
				return importTarget{id: id, kind: importTargetLedger, skipReason: "inactive:" + string(r.Status)}
			}
			baseIDs := r.BaseEvidenceIDs()
			if src.Ledger.IsLineageTombstoned(r.ID, baseIDs, r.Text) {
				return importTarget{id: id, kind: importTargetLedger, skipReason: "tombstoned"}
			}
			backing := liveEntriesByIDs(st, baseIDs)
			if len(backing) == 0 {
				return importTarget{id: id, kind: importTargetLedger, skipReason: "no_live_backing"}
			}
			return importTarget{id: id, kind: importTargetLedger, backing: backing}
		}
	}
	return importTarget{id: id, skipReason: "missing"}
}

func resolveEntryMergedInto(st *store.State, e *entry.Entry) string {
	if e == nil {
		return ""
	}
	cur := strings.TrimSpace(e.MergedInto)
	if cur == "" {
		return ""
	}
	lookup := store.EntryLookup(st)
	for hop := 0; hop < 5 && lookup != nil; hop++ {
		next := lookup(cur)
		if next == nil || strings.TrimSpace(next.MergedInto) == "" || next.MergedInto == cur {
			break
		}
		cur = strings.TrimSpace(next.MergedInto)
	}
	return cur
}

func inactiveEntryReason(e *entry.Entry) string {
	if e == nil {
		return "missing"
	}
	switch {
	case e.Deleted:
		return "deleted"
	case e.Status == entry.Retired:
		return "retired"
	case len(e.Verdicts) > 0 && e.Verdicts[len(e.Verdicts)-1].Mark == "wrong":
		return "marked_wrong"
	case e.ValidTo != "":
		return "expired_valid_to"
	default:
		return "inactive"
	}
}

func isPortraitCarrierID(id string, pt *portrait.Portrait) bool {
	if strings.HasPrefix(id, "pt-") || strings.HasPrefix(id, "portrait:") {
		return true
	}
	if pt == nil {
		return false
	}
	for _, sec := range pt.Sections {
		for _, cl := range sec.Claims {
			if strings.TrimSpace(cl.ID) == id {
				return true
			}
		}
	}
	return false
}

func parseOverviewCarrierID(id string) (baseID string, hasExitClass bool, valid bool) {
	if !strings.HasPrefix(id, "ov:") {
		return "", false, false
	}
	rest := strings.TrimPrefix(id, "ov:")
	if rest == "" {
		return "", false, false
	}
	parts := strings.Split(rest, ":")
	switch len(parts) {
	case 1:
		if parts[0] == "" {
			return "", false, false
		}
		return "ov:" + parts[0], false, true
	case 2:
		switch parts[0] {
		case "pattern", "guardrail", "profile", "runbook":
			if parts[1] == "" {
				return "", false, false
			}
			return "ov:" + parts[1], true, true
		default:
			return "", false, false
		}
	case 3:
		if parts[0] == "cat" && parts[1] != "" && parts[2] != "" {
			return "ov:" + parts[2], true, true
		}
		return "", false, false
	default:
		return "", false, false
	}
}

func resolveOverviewMergedInto(ovSt *store.State, s *overview.State, p *overview.Pattern) string {
	if p == nil {
		return ""
	}
	const prefix = "merged into "
	reason := strings.TrimSpace(p.Reason)
	if !strings.HasPrefix(reason, prefix) {
		return ""
	}
	cur := strings.TrimSpace(strings.TrimPrefix(reason, prefix))
	if cur == "" {
		return ""
	}
	for hop := 0; hop < 5 && s != nil; hop++ {
		next := s.Patterns[cur]
		if next == nil || next.Lifecycle != overview.Retired {
			break
		}
		nr := strings.TrimSpace(next.Reason)
		if !strings.HasPrefix(nr, prefix) {
			break
		}
		after := strings.TrimSpace(strings.TrimPrefix(nr, prefix))
		if after == "" || after == cur {
			break
		}
		cur = after
	}
	if s != nil {
		if target := s.Patterns[cur]; target != nil && target.Used() {
			if exitID := overview.ExitID(ovSt, target); exitID != "" {
				return exitID
			}
		}
	}
	return cur
}

func liveEntriesByIDs(st *store.State, idLists ...[]string) []*entry.Entry {
	lookup := store.EntryLookup(st)
	if lookup == nil {
		return nil
	}
	var out []*entry.Entry
	seen := map[string]bool{}
	for _, list := range idLists {
		for _, id := range list {
			id = strings.TrimSpace(id)
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			if e := lookup(id); e != nil && e.Live() {
				out = append(out, e)
			}
		}
	}
	return out
}

// applicabilityMainMatchIndexed is the reading an exit will make: take the
// entry's group corrections from the indexed log, compute the applicability,
// and match the main conversation. When claimsRead is "on", per-group claims
// reading (ReadEntryClaims / ReadClaimsMembers + MatchClaims) is used so
// main-space exclusions and two-grade corrections match the switched exits;
// when off or shadow, legacy entry-level matching runs byte-identically.
func applicabilityMainMatchIndexed(e *entry.Entry, claimsIn sharedClaimsInput, idx *settle.ApplicabilityCorrectionIndex, legacyGlobal bool, day, claimsRead string) applicabilityMainResult {
	mainSess := settle.SessionFacts{
		Place:            settle.Place{System: settle.SystemPersona},
		MainConversation: true,
		Actor:            settle.ActorMain,
		Now:              day,
	}
	if curate.NormalizeClaimsRead(claimsRead) == curate.ClaimsReadOn {
		res := exitline.ReadingFromEntriesResolved(claimsIn.Source, e.ID, []*entry.Entry{e}, claimsIn.Base)
		m := settle.MatchClaims(res.Reading, mainSess)
		return applicabilityMainResult{Shown: m.Shown, Reason: string(m.Reason), Cite: m.Cite}
	}
	sel := idx.Select(e.ID, settle.DefaultCorrectionGroupID)
	var corr []settle.ApplicabilityCorrection
	if len(sel) > 0 {
		corr = make([]settle.ApplicabilityCorrection, len(sel))
		for i, c := range sel {
			corr[i] = c.Event
		}
	}
	app := settle.ComputeApplicability(settle.ApplicabilityFromEntry(e, legacyGlobal || e.ScopeDefaulted, corr, nil))
	m := settle.Match(app, mainSess)
	return applicabilityMainResult{Shown: m.Shown, Reason: string(m.Reason), Cite: m.Cite}
}

func loadApplicabilityImportInput(path string) (applicabilityImportInput, error) {
	var spec applicabilityImportInput
	raw, err := os.ReadFile(path)
	if err != nil {
		return spec, fmt.Errorf("read input: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&spec); err != nil {
		return spec, fmt.Errorf("decode input: %w", err)
	}
	if err := applicabilityDecodeEnd(dec); err != nil {
		return spec, fmt.Errorf("decode input: %w", err)
	}
	if len(spec.Events) == 0 && len(spec.Pairs) == 0 {
		return spec, errors.New("input has no events and no pairs")
	}
	return spec, nil
}

func loadApplicabilityImportExpect(path string) (applicabilityImportExpect, error) {
	var ex applicabilityImportExpect
	raw, err := os.ReadFile(path)
	if err != nil {
		return ex, fmt.Errorf("read expect: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&ex); err != nil {
		return ex, fmt.Errorf("decode expect: %w", err)
	}
	if err := applicabilityDecodeEnd(dec); err != nil {
		return ex, fmt.Errorf("decode expect: %w", err)
	}
	for i, row := range ex.Entries {
		if strings.TrimSpace(row.Entry) == "" {
			return ex, fmt.Errorf("expect row %d has no entry", i)
		}
		if m := strings.TrimSpace(row.Main); m != "shown" && m != "hidden" {
			return ex, fmt.Errorf("expect row %d: main must be shown or hidden", i)
		}
	}
	return ex, nil
}

// applicabilityDecodeEnd refuses anything after the one JSON object a file
// holds.
func applicabilityDecodeEnd(dec *json.Decoder) error {
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return errors.New("unexpected content after the JSON object")
	}
	return nil
}

// loadApplicabilityImportState reads state.json without writing anything.
func loadApplicabilityImportState(dir string) (*store.State, error) {
	st, err := store.Load(filepath.Join(dir, "state.json"))
	if err != nil {
		return nil, fmt.Errorf("read state: %w", err)
	}
	if st.Entries == nil {
		st.Entries = map[string]*entry.Entry{}
	}
	return st, nil
}

// buildApplicabilityBatch turns the input into finalized log lines. Every line
// is validated before anything is returned; one invalid line or unknown target
// refuses the whole batch, so a user line without a main-conversation, phone or
// relayed basis never gets written next to valid ones. Events targeting
// retired, merged, tombstoned, inactive, or unbacked entries/carriers are
// skipped without rewriting to successors and reported individually.
func buildApplicabilityBatch(
	spec applicabilityImportInput,
	at string,
	existing []settle.ApplicabilityLogEvent,
	st, ovSt *store.State,
	src offlineExitSources,
	labels, entryOf map[string]string,
) ([]settle.ApplicabilityLogEvent, []applicabilityImportEventRow, []applicabilityImportSkippedTarget, error) {
	byOf := map[string]settle.ApplicabilityLogBy{}
	groupOf := map[string]string{}
	for _, ev := range existing {
		byOf[ev.ID] = ev.By
		groupOf[ev.ID] = ev.Group
	}
	events := make([]settle.ApplicabilityLogEvent, 0, len(spec.Events))
	var skippedRows []applicabilityImportEventRow
	var skippedTargets []applicabilityImportSkippedTarget
	var problems []string
	if len(spec.Pairs) > 0 {
		problems = append(problems, "pairs: side-by-side pairs cannot be imported yet because no runtime path reads applicability-pairs.jsonl")
	}
	for i, in := range spec.Events {
		entryID := strings.TrimSpace(in.Entry)
		name := applicabilityInputName(i, in.Label)
		if entryID == "" {
			problems = append(problems, name+": missing entry")
			continue
		}
		origin := ""
		if in.WholeSystem {
			origin = settle.OriginImport
		}
		ev := settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
			At:        at,
			Type:      in.Type,
			Group:     settle.ApplicabilityGroupOf(entryID, settle.DefaultCorrectionGroupID),
			Dimension: in.Dimension,
			Place:     in.Place,
			Actor:     in.Actor,
			All:       in.All,
			Revokes:   strings.TrimSpace(in.Revokes),
			By:        in.By,
			Basis:     in.Basis,
			Reason:    strings.TrimSpace(in.Reason),
			Origin:    origin,
		})
		if reason := settle.ValidateApplicabilityLogAppend(ev); reason != "" {
			problems = append(problems, name+": "+reason)
			continue
		}
		isBareSystem := applicabilityBareSystemExclusion(ev)
		if in.WholeSystem && !isBareSystem {
			problems = append(problems, name+": whole_system is only allowed on a bare system-root place not_applicable_here event")
			continue
		}
		if isBareSystem && !in.WholeSystem {
			problems = append(problems, name+": "+applicabilityMainPlaceExclusionRefusal)
			continue
		}
		tgt := resolveImportTarget(entryID, st, ovSt, src)
		if tgt.refuse != "" {
			problems = append(problems, name+": "+tgt.refuse)
			continue
		}
		if tgt.skipReason == "missing" {
			problems = append(problems, name+": target not found in state, ledger or overview")
			continue
		}
		if tgt.skipReason != "" {
			skippedRows = append(skippedRows, applicabilityImportEventRow{
				ID: ev.ID, Label: in.Label, Entry: entryID, Group: ev.Group,
				Type: string(ev.Type), By: string(ev.By), Status: "skipped_target",
				SkipReason: tgt.skipReason, MergedInto: tgt.mergedInto,
			})
			skippedTargets = append(skippedTargets, applicabilityImportSkippedTarget{
				Entry: entryID, Label: in.Label, Reason: tgt.skipReason, MergedInto: tgt.mergedInto,
			})
			continue
		}
		if ev.Type == settle.ApplicabilityRevoke {
			targetBy, ok := byOf[ev.Revokes]
			if !ok {
				problems = append(problems, name+": revokes an id that is not in the log or earlier in the input")
				continue
			}
			if ev.By == settle.ApplicabilityByReading && targetBy == settle.ApplicabilityByUser {
				problems = append(problems, name+": a reading cannot revoke a user line")
				continue
			}
			if groupOf[ev.Revokes] != ev.Group {
				problems = append(problems, name+": revokes a line of another entry group, which would never take effect")
				continue
			}
		}
		byOf[ev.ID] = ev.By
		groupOf[ev.ID] = ev.Group
		labels[ev.ID] = in.Label
		entryOf[ev.ID] = entryID
		events = append(events, ev)
	}
	if len(problems) > 0 {
		return nil, nil, nil, fmt.Errorf("input refused, nothing was written:\n  %s", strings.Join(problems, "\n  "))
	}
	return events, skippedRows, skippedTargets, nil
}

// applicabilityMainPlaceExclusionRefusal is the reason a place exclusion at a
// bare system root without whole_system=true is refused. A "not applicable
// here" said in the main conversation cannot be told from an explicit
// whole-system statement without the whole_system flag, and callers must never
// substitute dimension="place" with all=true (exclude everywhere).
const applicabilityMainPlaceExclusionRefusal = "main-conversation place exclusions are not supported yet " +
	"(a bare system-root exclusion requires whole_system: true for an explicit whole-system exclusion; " +
	"do not substitute dimension \"place\" with all: true)"

// applicabilityBareSystemExclusion reports whether ev is a place-dimension
// "not applicable here" whose place names only a system.
func applicabilityBareSystemExclusion(ev settle.ApplicabilityLogEvent) bool {
	if ev.Type != settle.ApplicabilityNotHere || ev.Dimension != settle.CorrectionDimensionPlace || ev.Place == nil {
		return false
	}
	p := ev.Place
	return strings.TrimSpace(p.System) != "" && strings.TrimSpace(p.Space) == "" && strings.TrimSpace(p.Project) == "" && strings.TrimSpace(p.Task) == ""
}

func applicabilityInputName(i int, label string) string {
	if l := strings.TrimSpace(label); l != "" {
		return fmt.Sprintf("line %d (%s)", i+1, l)
	}
	return fmt.Sprintf("line %d", i+1)
}

// applicabilityRevokeResult is what -revoke resolved to: one revoke line (or
// none when the target is already revoked), the group whose entries the
// report shows, and a note for the report.
type applicabilityRevokeResult struct {
	event *settle.ApplicabilityLogEvent
	pair  *store.ApplicabilityPairEvent
	group string
	note  string
}

// applicabilityRevokeLine is the part of a log line the revoke fold needs.
type applicabilityRevokeLine struct {
	id      string
	revokes string
	revoke  bool
	by      settle.ApplicabilityLogBy
}

// applicabilityRevokedIDs folds revokes from the end, like the replay: a
// revoke that is itself revoked by a later effective revoke cancels nothing,
// a revoke only reaches lines before it, and a reading revoke of a user line
// has no effect. It returns the ids whose lines are revoked.
func applicabilityRevokedIDs(lines []applicabilityRevokeLine) map[string]bool {
	indices := map[string][]int{}
	byOf := map[string]settle.ApplicabilityLogBy{}
	for i, l := range lines {
		indices[l.id] = append(indices[l.id], i)
		if _, ok := byOf[l.id]; !ok {
			byOf[l.id] = l.by
		}
	}
	revoked := map[int]bool{}
	for i := len(lines) - 1; i >= 0; i-- {
		l := lines[i]
		if !l.revoke || revoked[i] {
			continue
		}
		if l.by == settle.ApplicabilityByReading && byOf[l.revokes] == settle.ApplicabilityByUser {
			continue
		}
		for _, ti := range indices[l.revokes] {
			if ti < i {
				revoked[ti] = true
			}
		}
	}
	out := map[string]bool{}
	for i, l := range lines {
		if revoked[i] {
			out[l.id] = true
		}
	}
	return out
}

// buildApplicabilityRevoke builds the single revoke line for -revoke: a
// revoke_applicability for a correction id, or a revoke_pair for a pair id.
// The target may itself be a revoke, which undoes it. The revoke keeps the
// grade of the line it revokes. A target that is already revoked yields no
// line, so repeating the command on any later day writes nothing. When the
// default basis reference would repeat an earlier line's content (the same
// revoke written before and since undone), a counter is added to it so the
// new line is not taken for the old one.
func buildApplicabilityRevoke(o applicabilityImportOpts, id, at, today string, existing []settle.ApplicabilityLogEvent, pairs []store.ApplicabilityPairEvent) (applicabilityRevokeResult, error) {
	var res applicabilityRevokeResult
	reason := strings.TrimSpace(o.Reason)
	if reason == "" {
		return res, errors.New("-revoke needs -reason")
	}
	present := map[string]bool{}
	for _, ev := range existing {
		present[ev.ID] = true
	}
	for _, pr := range pairs {
		present[pr.ID] = true
	}
	explicitRef := strings.TrimSpace(o.BasisRef)
	basisFor := func(by settle.ApplicabilityLogBy, attempt int) settle.ApplicabilityBasis {
		kind := strings.TrimSpace(o.BasisKind)
		if kind == "" {
			kind = settle.BasisSupervisorRelayed
			if by == settle.ApplicabilityByReading {
				kind = settle.BasisDraftRuling
			}
		}
		ref := explicitRef
		if ref == "" {
			ref = "revoke/" + id
			if attempt > 1 {
				ref = fmt.Sprintf("%s/%d", ref, attempt)
			}
		}
		day := strings.TrimSpace(o.BasisDay)
		if day == "" {
			day = today
		}
		return settle.ApplicabilityBasis{Kind: kind, Ref: ref, Day: day}
	}
	const maxAttempts = 100
	for _, target := range existing {
		if target.ID != id {
			continue
		}
		res.group = target.Group
		var lines []applicabilityRevokeLine
		for _, ev := range existing {
			if ev.Group != target.Group || ev.By == settle.ApplicabilityByPeriodic {
				continue
			}
			lines = append(lines, applicabilityRevokeLine{id: ev.ID, revokes: ev.Revokes, revoke: ev.Type == settle.ApplicabilityRevoke, by: ev.By})
		}
		if applicabilityRevokedIDs(lines)[id] {
			res.note = id + " is already revoked; nothing to write"
			return res, nil
		}
		for attempt := 1; attempt <= maxAttempts; attempt++ {
			rv := settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
				At:      at,
				Type:    settle.ApplicabilityRevoke,
				Group:   target.Group,
				Revokes: id,
				By:      target.By,
				Basis:   basisFor(target.By, attempt),
				Reason:  reason,
			})
			if r := settle.ValidateApplicabilityLogAppend(rv); r != "" {
				return res, fmt.Errorf("revoke refused, nothing was written: %s", r)
			}
			if !present[rv.ID] {
				res.event = &rv
				return res, nil
			}
			if explicitRef != "" {
				break
			}
		}
		return res, fmt.Errorf("a revoke of %s with this basis is already in the log; give a different -basis-ref", id)
	}
	for _, target := range pairs {
		if target.ID != id {
			continue
		}
		lines := make([]applicabilityRevokeLine, 0, len(pairs))
		for _, pr := range pairs {
			lines = append(lines, applicabilityRevokeLine{id: pr.ID, revokes: pr.Revokes, revoke: pr.Type == store.ApplicabilityPairRevokeType, by: pr.By})
		}
		if applicabilityRevokedIDs(lines)[id] {
			res.note = id + " is already revoked; nothing to write"
			return res, nil
		}
		for attempt := 1; attempt <= maxAttempts; attempt++ {
			rv := store.FinalizeApplicabilityPairEvent(store.ApplicabilityPairEvent{
				At:      at,
				Type:    store.ApplicabilityPairRevokeType,
				Revokes: id,
				By:      target.By,
				Basis:   basisFor(target.By, attempt),
				Reason:  reason,
			})
			if r := store.ValidateApplicabilityPairEvent(rv); r != "" {
				return res, fmt.Errorf("revoke refused, nothing was written: %s", r)
			}
			if !present[rv.ID] {
				res.pair = &rv
				return res, nil
			}
			if explicitRef != "" {
				break
			}
		}
		return res, fmt.Errorf("a revoke of %s with this basis is already in the log; give a different -basis-ref", id)
	}
	return res, fmt.Errorf("%s is not an event or pair in the applicability logs", id)
}
