package main

import (
	"fmt"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/graph"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/overview"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/people"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/portrait"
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
