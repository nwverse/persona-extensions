package main

// exit-audit: a read-only audit of the exits against the three applicability
// readings and the user's past applicability corrections. It is separate
// from exit-gate: exit-gate checks the self-card surface and decides a
// deployment; exit-audit reports on the per-turn set the hub delivers now (or
// on a candidate list), on the exit files a compile would write, and on the
// applicability correction log. Nothing in the state directory is written.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitaudit"
	exits "github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/export"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/graph"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/overview"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/people"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/portrait"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// ErrExitAuditFailed is returned when one or more of the audit's hard checks
// is not at zero; main maps it to exit code 1.
var ErrExitAuditFailed = errors.New("exit audit checks failed")

// exitAuditPerTurn names the per-turn standing set in the report; the exit
// files are named by their path.
const exitAuditPerTurn = "per_turn"

// exitAuditGroupOf maps an entry id to its same-text group key: the one the
// applicability import uses, so the audit reads the log as it was written.
var exitAuditGroupOf = applicabilityImportGroupOf

// exitAuditOpts are the command's options.
type exitAuditOpts struct {
	State         string
	Today         string
	Lang          string
	ResidentBytes int
	List          string
	LineStats     string
}

// exitAuditCmd: enkeep-memory exit-audit -state <state dir|state.json> [-today YYYY-MM-DD] [-lang zh-Hans|en]
// [-resident-bytes N] [-list legacy|core15] [-line-stats <file>]
func exitAuditCmd(args []string) error {
	fs := flag.NewFlagSet("exit-audit", flag.ContinueOnError)
	var o exitAuditOpts
	fs.StringVar(&o.State, "state", "", "state directory containing state.json, or a state.json file (read only)")
	fs.StringVar(&o.Today, "today", "", "as-of day YYYY-MM-DD (default: latest active day)")
	fs.StringVar(&o.Lang, "lang", "zh-Hans", "language of the generated lines: zh-Hans or en")
	fs.IntVar(&o.ResidentBytes, "resident-bytes", 0, "per-turn budget in bytes as configured (0: the extension default)")
	fs.StringVar(&o.List, "list", memsrc.StandingProfileLegacy, "which per-turn list to audit: legacy (the live default) or core15")
	fs.StringVar(&o.LineStats, "line-stats", "", "optional JSON file with the unified line formatter's counts")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if strings.TrimSpace(o.State) == "" {
		return fmt.Errorf("-state is required")
	}
	rep, err := runExitAudit(o)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	fmt.Println(string(b))
	if !rep.Pass {
		return ErrExitAuditFailed
	}
	return nil
}

// exitAuditAllocMode maps the -list value onto the compile's selection mode.
func exitAuditAllocMode(list string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(list)) {
	case "", memsrc.StandingProfileLegacy:
		return "", nil
	case memsrc.StandingProfileCore15:
		return memsrc.StandingProfileCore15, nil
	}
	return "", fmt.Errorf("-list %q: want %s or %s", list, memsrc.StandingProfileLegacy, memsrc.StandingProfileCore15)
}

// runExitAudit loads the state read-only, compiles the per-turn standing set,
// reads the applicability correction log and runs the audit.
func runExitAudit(o exitAuditOpts) (*exitaudit.Report, error) {
	mode, err := exitAuditAllocMode(o.List)
	if err != nil {
		return nil, err
	}
	stPath, dir := o.State, o.State
	if info, err := os.Stat(o.State); err == nil && !info.IsDir() {
		dir = filepath.Dir(o.State)
	} else {
		stPath = filepath.Join(o.State, "state.json")
	}
	var stats *exitaudit.LineStats
	if strings.TrimSpace(o.LineStats) != "" {
		if stats, err = loadExitAuditLineStats(o.LineStats); err != nil {
			return nil, err
		}
	}
	st, err := readState(stPath)
	if err != nil {
		return nil, fmt.Errorf("read state: %w", err)
	}
	today := strings.TrimSpace(o.Today)
	if today == "" {
		if len(st.ActiveDays) > 0 {
			today = st.ActiveDays[len(st.ActiveDays)-1]
		} else {
			today = time.Now().Format("2006-01-02")
		}
	}
	lang := strings.TrimSpace(o.Lang)
	if lang == "" {
		lang = "zh-Hans"
	}
	extras, err := exitAuditExtras(st, dir, today, lang)
	if err != nil {
		return nil, err
	}
	room := memsrc.ClampResidentBytes(o.ResidentBytes)
	cands, _ := memsrc.CompileResidentWithOptions(st, extras, room, memsrc.CompileOptions{AsOfDay: today, AllocMode: mode})

	log, issues, err := store.LoadApplicabilityCorrections(dir)
	if err != nil {
		return nil, fmt.Errorf("read applicability corrections: %w", err)
	}
	entries := exitAuditEntries(st, cands, log)
	facts := settle.SessionFacts{
		Place:            settle.Place{System: settle.SystemPersona},
		MainConversation: true,
		Actor:            settle.ActorMain,
		Now:              today,
	}
	perTurn := exitaudit.Exit{Name: exitAuditPerTurn, Facts: facts, Room: room, Lines: exitAuditLines(cands, entries)}
	files, err := exitAuditFiles(st, today, lang)
	if err != nil {
		return nil, err
	}
	rep := exitaudit.Run(exitaudit.Input{
		Today:     today,
		Exits:     append([]exitaudit.Exit{perTurn}, files...),
		Entries:   entries,
		Log:       log,
		LogIssues: issues,
		GroupOf:   exitAuditGroupOf,
		LineStats: stats,
	})
	return &rep, nil
}

// exitAuditExtras assembles the per-turn compile's extras as exit-gate does
// (overview exits, ledger rules, the portrait and focus people). Temporary
// copy: to be shared with exit-gate.
func exitAuditExtras(st *store.State, dir, today, lang string) ([]memsrc.Extra, error) {
	ovHolder, err := overview.Open(dir)
	if err != nil {
		return nil, fmt.Errorf("open overview: %w", err)
	}
	ov := ovHolder.Snapshot()
	ledState, err := ledger.LoadState(dir)
	if err != nil {
		return nil, fmt.Errorf("load ledger: %w", err)
	}
	ptExisting, err := portrait.LoadExisting(dir)
	if err != nil {
		return nil, fmt.Errorf("load portrait: %w", err)
	}
	pol := ledger.DefaultPolicy()
	extras := overview.Exits(ov)
	var carrier memsrc.Extra
	if items := ledState.ExportResidentWithPolicy(st, today, pol); len(items) > 0 {
		carrier.LedgerItems = items
	}
	if ptExisting != nil {
		pv := ptExisting.ExportView()
		if pv.BioOverview != "" || len(pv.Claims) > 0 {
			carrier.Portrait = &pv
		}
	}
	if len(st.Contacts) > 0 && entry.On(st.Switches, entry.K14People) {
		peopleIn := people.Input{
			Entries:       st.Entries,
			Contacts:      st.Contacts,
			Merges:        st.PersonMerges,
			GraphMerges:   graph.PersonMergesFromGraph(st),
			Switches:      st.Switches,
			Rhythm:        st.Rhythm,
			QuoteOf:       st.QuoteOf,
			Today:         today,
			ColdForPerson: st.ColdEntriesForPerson,
			ColdEntryByID: st.ColdEntryByID,
		}
		carrier.PersonPortraits = exportPersonPortraitsWithIndex(people.NewCardIndex(peopleIn), people.DefaultFocusLimit, lang, true)
	}
	if len(carrier.LedgerItems) > 0 || carrier.Portrait != nil || len(carrier.PersonPortraits) > 0 {
		extras = append(extras, carrier)
	}
	return extras, nil
}

// exitAuditFiles are the exit files a compile would write now (Preview:
// nothing is written and no model is called), each with the session it
// serves: the assistant's instructions and context in the main conversation,
// a project's block in that project, the skills at no known place.
func exitAuditFiles(st *store.State, today, lang string) ([]exitaudit.Exit, error) {
	var projects []entry.KBProject
	if st.Exits != nil {
		projects = st.Exits.Projects
	}
	at, err := time.ParseInLocation("2006-01-02", today, time.Local)
	if err != nil {
		return nil, fmt.Errorf("-today %q: %w", today, err)
	}
	at = at.Add(12 * time.Hour)
	files, err := exits.Preview(context.Background(), st, exits.Options{Lang: lang, Loc: time.Local, Now: func() time.Time { return at }, Projects: projects})
	if err != nil {
		return nil, fmt.Errorf("preview exit files: %w", err)
	}
	out := make([]exitaudit.Exit, 0, len(files))
	for _, f := range files {
		x := exitaudit.Exit{Name: f.Path}
		switch {
		case f.Exit == "D":
			slug := strings.TrimSuffix(path.Base(f.Path), ".md")
			x.Facts = settle.SessionFacts{Place: settle.Place{System: settle.SystemPersona, Project: slug}, Now: today}
			x.Room = exits.ProjectMax
		case f.Exit == "B":
			x.Facts = settle.SessionFacts{Place: settle.Place{System: settle.SystemPersona}, Now: today}
		default:
			x.Facts = settle.SessionFacts{Place: settle.Place{System: settle.SystemPersona}, MainConversation: true, Actor: settle.ActorMain, Now: today}
			if f.Path == exits.InstructionsPath {
				x.Room = exits.InstructionsMax
			}
		}
		for _, l := range f.Lines {
			x.Lines = append(x.Lines, exitaudit.Line{ID: l.ID, Text: l.Text, Entries: []string{l.ID}})
		}
		out = append(out, x)
	}
	return out, nil
}

// exitAuditEntries are the live entries the audit may read: every hot entry,
// plus the cold entries the lines and the log name.
func exitAuditEntries(st *store.State, cands []memsrc.Candidate, log []settle.ApplicabilityLogEvent) map[string]*entry.Entry {
	out := make(map[string]*entry.Entry, len(st.Entries))
	for id, e := range st.Entries {
		if e != nil {
			out[id] = e
		}
	}
	want := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || out[id] != nil {
			return
		}
		if e := st.ColdEntryByID(id); e != nil {
			out[id] = e
		}
	}
	for _, c := range cands {
		want(c.ID)
		for _, id := range c.EvidenceIDs {
			want(id)
		}
		for _, id := range c.CoveredIDs {
			want(id)
		}
	}
	for _, ev := range log {
		want(ev.Group)
	}
	return out
}

// exitAuditLines turns the compiled candidates into exit lines: a candidate
// that is a curated entry rests on itself, any other on the entries it
// names as evidence or covers.
func exitAuditLines(cands []memsrc.Candidate, entries map[string]*entry.Entry) []exitaudit.Line {
	lines := make([]exitaudit.Line, 0, len(cands))
	for _, c := range cands {
		l := exitaudit.Line{ID: c.ID, Text: c.Text}
		if entries[strings.TrimSpace(c.ID)] != nil {
			l.Entries = []string{strings.TrimSpace(c.ID)}
		} else {
			l.Entries = append(append([]string{}, c.EvidenceIDs...), c.CoveredIDs...)
		}
		lines = append(lines, l)
	}
	return lines
}

// loadExitAuditLineStats reads the line formatter's counts. Unknown fields
// and trailing data are refused.
func loadExitAuditLineStats(path string) (*exitaudit.LineStats, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read line stats: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var s exitaudit.LineStats
	if err := dec.Decode(&s); err != nil {
		return nil, fmt.Errorf("decode line stats: %w", err)
	}
	if err := applicabilityDecodeEnd(dec); err != nil {
		return nil, fmt.Errorf("decode line stats: %w", err)
	}
	return &s, nil
}
