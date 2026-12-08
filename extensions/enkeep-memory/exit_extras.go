package main

import (
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/graph"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/overview"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/people"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/portrait"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// offlineExitSources are the sidecars an offline command reads beside the
// state to assemble the per-turn extras: the overview, the rule ledger and
// the portrait. A missing sidecar reads as empty.
type offlineExitSources struct {
	Overview *overview.State
	Ledger   *ledger.State
	Portrait *portrait.Portrait
}

// loadOfflineExitSources reads the sidecars of one state directory.
func loadOfflineExitSources(dir string) (offlineExitSources, error) {
	ovHolder, err := overview.Open(dir)
	if err != nil {
		return offlineExitSources{}, fmt.Errorf("open overview: %w", err)
	}
	ls, err := ledger.LoadState(dir)
	if err != nil {
		return offlineExitSources{}, fmt.Errorf("load ledger: %w", err)
	}
	pt, err := portrait.LoadExisting(dir)
	if err != nil {
		return offlineExitSources{}, fmt.Errorf("load portrait: %w", err)
	}
	return offlineExitSources{Overview: ovHolder.Snapshot(), Ledger: ls, Portrait: pt}, nil
}

// offlinePeopleInput is the people card input an offline command builds
// from the state.
func offlinePeopleInput(st *store.State, today string) people.Input {
	return people.Input{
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
}

// offlinePersonPortraits are the Focus people exports an offline compile
// carries: none unless the state has contacts and the people switch is on.
// idx is the caller's card index, or nil to build one only when needed.
func offlinePersonPortraits(st *store.State, idx *people.CardIndex, today, lang string) []entry.PersonPortraitExport {
	if len(st.Contacts) == 0 || !entry.On(st.Switches, entry.K14People) {
		return nil
	}
	if idx == nil {
		idx = people.NewCardIndex(offlinePeopleInput(st, today))
	}
	return exportPersonPortraitsWithIndex(idx, people.DefaultFocusLimit, lang, true)
}

// offlineExitExtras assembles the per-turn compile's extras from the
// extension's own state, for every offline command that compiles the
// per-turn set (exit-gate, exit-audit, the review bundle): the overview
// exits, then one carrier with the resident ledger items, the portrait view
// and the person portraits when any of them is set. The service path also
// merges the hub's rulebook cache and shared tombstones, which an offline
// read does not see.
func offlineExitExtras(st *store.State, src offlineExitSources, persons []entry.PersonPortraitExport, today string, pol ledger.Policy) []memsrc.Extra {
	extras := overview.ExitsWithState(overview.ExitStateFor(st, false), src.Overview)
	var carrier memsrc.Extra
	if src.Ledger != nil {
		if items := src.Ledger.ExportResidentWithPolicy(st, today, pol); len(items) > 0 {
			carrier.LedgerItems = items
		}
	}
	if src.Portrait != nil {
		pv := src.Portrait.ExportView()
		if pv.BioOverview != "" || len(pv.Claims) > 0 {
			carrier.Portrait = &pv
		}
	}
	if len(persons) > 0 {
		carrier.PersonPortraits = persons
	}
	if len(carrier.LedgerItems) > 0 || carrier.Portrait != nil || len(carrier.PersonPortraits) > 0 {
		extras = append(extras, carrier)
	}
	return extras
}

// sharedClaimsInput bundles the single authoritative set of applicability
// reading inputs constructed identically for both live production paths
// (memory.entries, exitTraces, W2 surface, recall) and offline commands
// (exit-audit, exit-gate, applicability-import).
type sharedClaimsInput struct {
	Mode               string
	Base               settle.ClaimsContext
	Source             *exitline.ClaimsSource
	Corrections        []settle.ApplicabilityLogEvent
	CorrectionsIssues  []settle.ApplicabilityLogIssue
	CorrectionsLoaded  bool
	CorrectionsVersion string
	CorrectionsErr     error
}

// stateKnownProjects extracts KnownProjects from st.Exits.Projects through the
// shared settle.KnownProjectsFromKB projection so live production paths and
// offline audits never diverge.
func stateKnownProjects(st *store.State) []string {
	if st == nil || st.Exits == nil {
		return nil
	}
	return settle.KnownProjectsFromKB(st.Exits.Projects)
}

func stateEntryLookup(st *store.State) func(string) *entry.Entry {
	if st == nil {
		return nil
	}
	return func(id string) *entry.Entry {
		id = strings.TrimSpace(id)
		if id == "" {
			return nil
		}
		if e := st.Entries[id]; e != nil {
			return e
		}
		return st.ColdEntryByID(id)
	}
}

func correctionsDigest(evs []settle.ApplicabilityLogEvent) string {
	h := fnv.New64a()
	for _, ev := range evs {
		_, _ = h.Write([]byte(ev.ID))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(ev.At))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(ev.Type))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(ev.Group))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(ev.Dimension))
		_, _ = h.Write([]byte{0})
		if ev.Place != nil {
			_, _ = h.Write([]byte(ev.Place.System))
			_, _ = h.Write([]byte{0})
			_, _ = h.Write([]byte(ev.Place.Space))
			_, _ = h.Write([]byte{0})
			_, _ = h.Write([]byte(ev.Place.Project))
			_, _ = h.Write([]byte{0})
			_, _ = h.Write([]byte(ev.Place.Task))
		}
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(ev.Actor))
		_, _ = h.Write([]byte{0})
		if ev.All {
			_, _ = h.Write([]byte{'1'})
		}
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(ev.Revokes))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(ev.By))
		_, _ = h.Write([]byte{0})
	}
	return strconv.FormatUint(h.Sum64(), 16)
}

func correctionsLogVersion(dir string, evs []settle.ApplicabilityLogEvent, loaded bool) string {
	if !loaded {
		return ""
	}
	var sz, mt int64
	if strings.TrimSpace(dir) != "" {
		if info, err := os.Stat(filepath.Join(dir, store.ApplicabilityCorrectionsFile)); err == nil {
			sz = info.Size()
			mt = info.ModTime().UnixNano()
		}
	}
	return fmt.Sprintf("v1:%d:%d:%d:%s", sz, mt, len(evs), correctionsDigest(evs))
}

// buildSharedClaimsInput is the single constructor shared by production
// (memory_source.go) and offline commands (exit-audit, exit-gate) to derive
// KnownProjects, MainSpaceNames, Lookup, GroupOf, Corrections, and
// CorrectionsVersion from the same source. When alwaysLoadLog is false and
// claimsRead != "on", the correction log is not read from disk so the
// off/shadow hot path performs zero extra I/O.
func buildSharedClaimsInput(
	st *store.State,
	dir, claimsRead string,
	mainSpaceNames []string,
	todoClosed map[string]string,
	alwaysLoadLog bool,
) sharedClaimsInput {
	mode := curate.NormalizeClaimsRead(claimsRead)
	known := stateKnownProjects(st)
	mains := settle.NormalizeMainSpaceNames(mainSpaceNames)
	base := settle.ClaimsContext{
		KnownProjects:  known,
		MainSpaceNames: mains,
		TodoClosed:     todoClosed,
	}
	out := sharedClaimsInput{
		Mode: mode,
		Base: base,
	}
	if (mode == curate.ClaimsReadOn || alwaysLoadLog) && strings.TrimSpace(dir) != "" {
		evs, issues, err := store.LoadApplicabilityCorrections(dir)
		out.CorrectionsIssues = issues
		out.CorrectionsErr = err
		if err == nil {
			out.Corrections = evs
			out.CorrectionsLoaded = true
			out.CorrectionsVersion = correctionsLogVersion(dir, evs, true)
		}
	}
	if mode != curate.ClaimsReadOn {
		out.Source = &exitline.ClaimsSource{
			Mode:           mode,
			Lookup:         stateEntryLookup(st),
			GroupOf:        applicabilityImportGroupOf,
			KnownProjects:  known,
			MainSpaceNames: mains,
			TodoClosed:     todoClosed,
		}
		return out
	}
	out.Source = &exitline.ClaimsSource{
		Mode:               exitline.ClaimsReadOn,
		Lookup:             stateEntryLookup(st),
		Corrections:        out.Corrections,
		CorrectionsLoaded:  out.CorrectionsLoaded,
		CorrectionsVersion: out.CorrectionsVersion,
		GroupOf:            applicabilityImportGroupOf,
		KnownProjects:      known,
		MainSpaceNames:     mains,
		TodoClosed:         todoClosed,
	}
	return out
}

// buildSharedClaimsInputFromLog constructs the same sharedClaimsInput from an
// already-loaded correction event slice (used by applicability-import to compare
// before/after in-memory logs through the identical ReadingFromEntriesResolved
// pipeline).
func buildSharedClaimsInputFromLog(
	st *store.State,
	claimsRead string,
	log []settle.ApplicabilityLogEvent,
	mainSpaceNames []string,
	todoClosed map[string]string,
) sharedClaimsInput {
	mode := curate.NormalizeClaimsRead(claimsRead)
	known := stateKnownProjects(st)
	mains := settle.NormalizeMainSpaceNames(mainSpaceNames)
	base := settle.ClaimsContext{
		KnownProjects:  known,
		MainSpaceNames: mains,
		TodoClosed:     todoClosed,
	}
	ver := correctionsLogVersion("", log, true)
	out := sharedClaimsInput{
		Mode:               mode,
		Base:               base,
		Corrections:        log,
		CorrectionsLoaded:  true,
		CorrectionsVersion: ver,
	}
	if mode != curate.ClaimsReadOn {
		out.Source = &exitline.ClaimsSource{
			Mode:           mode,
			Lookup:         stateEntryLookup(st),
			GroupOf:        applicabilityImportGroupOf,
			KnownProjects:  known,
			MainSpaceNames: mains,
			TodoClosed:     todoClosed,
		}
		return out
	}
	out.Source = &exitline.ClaimsSource{
		Mode:               exitline.ClaimsReadOn,
		Lookup:             stateEntryLookup(st),
		Corrections:        log,
		CorrectionsLoaded:  true,
		CorrectionsVersion: ver,
		GroupOf:            applicabilityImportGroupOf,
		KnownProjects:      known,
		MainSpaceNames:     mains,
		TodoClosed:         todoClosed,
	}
	return out
}

// newResidentCompileOptions constructs memsrc.CompileOptions from the shared
// claims input so live service paths (exitTraces, W2 surface) and offline
// commands (exit-audit, exit-gate) pass identical UnifiedLineContext and
// ClaimsSource into memsrc.CompileResidentWithOptions.
func newResidentCompileOptions(asOfDay, allocMode string, claimsIn sharedClaimsInput) memsrc.CompileOptions {
	return memsrc.CompileOptions{
		AsOfDay:            asOfDay,
		AllocMode:          allocMode,
		UnifiedLineContext: claimsIn.Base,
		ClaimsSource:       claimsIn.Source,
	}
}
