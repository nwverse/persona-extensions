package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/graph"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/people"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona/sdk/go/ext"
)

// memorySourceID is the memory_sources contribution's id (persona-extension.json).
const memorySourceID = "memory"

// memory answers the hub's memory_sources calls (memory.entries, 0.2.0-beta.42): one page of the curated entries,
// read from the last published snapshot, never from the live state (a run holds the store's lock for its whole pass,
// and the call has 5 seconds). Read-only. Before the first snapshot it answers not_ready.
func (a *app) memory(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	if method != "entries" {
		return nil, ext.UnknownMethod("memory." + method)
	}
	var p memsrc.Params
	if err := strictDecode(raw, &p); err != nil {
		return nil, &ext.Error{Code: "invalid", Message: "invalid memory.entries parameters: " + err.Error()}
	}
	if p.Contribution != memorySourceID {
		return nil, ext.NoContribution(p.Contribution)
	}
	if p.Limit < 1 || p.Limit > memsrc.MaxLimit || len(p.After) > memsrc.MaxAfter {
		return nil, &ext.Error{Code: "invalid", Message: fmt.Sprintf("limit is 1 to %d, after at most %d bytes", memsrc.MaxLimit, memsrc.MaxAfter)}
	}
	res, _, err := a.memoryPage(p)
	if errors.Is(err, memsrc.ErrBadAfter) {
		return nil, &ext.Error{Code: "invalid", Message: err.Error()}
	}
	return res, err
}

// exportPersonPortraitsFromState builds Focus Roster dual-channel exports purely from a read-only state snapshot.
// When dualChannel is false, private Channel 2 fields (PortraitSummary, Inferred, UserEvals, ReportedMentions)
// are stripped so memsrc emits only objective Channel 1 (person:fact:<id>) items.
func exportPersonPortraitsFromState(st *store.State, today string, focusLimit int, lang string, dualChannel bool) []entry.PersonPortraitExport {
	if st == nil || len(st.Contacts) == 0 || !entry.On(st.Switches, entry.K14People) {
		return nil
	}
	in := people.Input{
		Entries:     st.Entries,
		Contacts:    st.Contacts,
		Merges:      st.PersonMerges,
		GraphMerges: graph.PersonMergesFromGraph(st),
		Switches:    st.Switches,
		Rhythm:      st.Rhythm,
		Today:       today,
	}
	items := people.ExportPersonPortraits(in, focusLimit, lang)
	if !dualChannel {
		for i := range items {
			items[i].PortraitSummary = ""
			items[i].Inferred = nil
			items[i].UserEvals = nil
			items[i].ReportedMentions = nil
		}
	}
	return items
}

// buildExtras assembles the overview L1 extras plus the v0.5 carrier Extra (ledger rules, 10-dim portrait,
// and Focus people dual-channel exports). When includeAllLedger is true, proposed/demoted ledger rules are
// included so ExitTrace can report their exclusion reasons.
func (a *app) buildExtras(st *store.State, includeAllLedger bool) []memsrc.Extra {
	extras := a.overviewExtras()
	var carrier memsrc.Extra
	if includeAllLedger {
		carrier.LedgerItems = a.ledgerAllItems()
	} else {
		carrier.LedgerItems = a.ledgerResidentItems()
	}
	if pt := a.portraitLoadedSnapshot(); pt != nil {
		pv := pt.ExportView()
		if pv.BioOverview != "" || len(pv.Claims) > 0 {
			carrier.Portrait = &pv
		}
	}
	if st != nil && len(st.Contacts) > 0 {
		today := latestActiveDay(st)
		if today == "" && a.c != nil {
			today = a.localDay()
		}
		focusLimit := people.DefaultFocusLimit
		dualChannel := true
		if a.c != nil {
			focusLimit = a.c.Cfg.FocusLimit()
			dualChannel = a.c.Cfg.PeoplePortraitDualChannel
		}
		carrier.PersonPortraits = exportPersonPortraitsFromState(st, today, focusLimit, a.prefLang(), dualChannel)
	}
	if len(carrier.LedgerItems) > 0 || carrier.Portrait != nil || len(carrier.PersonPortraits) > 0 {
		extras = append(extras, carrier)
	}
	return extras
}

// memoryExtras returns the extras passed into memsrc.HubPageWith for live memory.entries RPCs.
func (a *app) memoryExtras(st *store.State) []memsrc.Extra {
	return a.buildExtras(st, false)
}

// traceExtras returns the extras passed into memsrc.CompileResident / memsrc.TraceExits for ExitTrace audits.
func (a *app) traceExtras(st *store.State) []memsrc.Extra {
	return a.buildExtras(st, true)
}

// exitTraces compiles the current standing set and deterministic ExitTrace without taking the store lock.
func (a *app) exitTraces(st *store.State) ([]memsrc.Candidate, []entry.ExitTraceItem) {
	if st == nil {
		return nil, nil
	}
	room := memsrc.ResidentBytes
	if a.c != nil && a.c.Cfg.ResidentBytes > 0 {
		room = a.c.Cfg.ResidentBytes
	}
	return memsrc.CompileResident(st, a.traceExtras(st), room)
}

// memoryPage is one page from the snapshot, with the pool's counts; not_ready before the first snapshot. It is the hub's
// read (memsrc.HubPageWith, 0.4.3 / 0.5.0): only the entries the hub uses, at most memsrc.HubPoolMost, so a complete read
// never passes the hub's page bound.
func (a *app) memoryPage(p memsrc.Params) (memsrc.Result, memsrc.Counts, error) {
	snap := a.c.Live.Snapshot()
	if snap == nil || snap.State == nil {
		return memsrc.Result{}, memsrc.Counts{}, &ext.Error{Code: "not_ready", Message: "enkeep memory has not loaded its entries yet"}
	}
	if p.ResidentBytes == 0 && a.c != nil {
		p.ResidentBytes = a.c.Cfg.ResidentBytes
	}
	return memsrc.HubPageWith(snap.State, snap.Profile, a.memoryExtras(snap.State), p)
}

// warmMemoryPoolAsync pre-builds the sorted memory.entries pool for the current snapshot in a background goroutine
// so the first memory.entries RPC after startup or a curation pass hits the warm cache instead of paying cold-build CPU.
func (a *app) warmMemoryPoolAsync() {
	if a == nil || a.c == nil || a.c.Live == nil {
		return
	}
	snap := a.c.Live.Snapshot()
	if snap == nil || snap.State == nil {
		return
	}
	residentBytes := a.c.Cfg.ResidentBytes
	extras := a.memoryExtras(snap.State)
	go func() {
		if a.c.Live.Snapshot() != snap {
			return
		}
		_, _, _ = memsrc.HubPageWith(snap.State, snap.Profile, extras, memsrc.Params{
			Contribution:  memorySourceID,
			Limit:         1,
			ResidentBytes: residentBytes,
		})
	}()
}

// memoryReading reads every page as the hub would (200 a page, at most 5 pages) and says what came back, for
// enkeep_rerun_status: entries, active, standing, tagged, and how long it took.
func (a *app) memoryReading() string {
	t0 := time.Now()
	p := memsrc.Params{Contribution: memorySourceID, Limit: 200}
	var got, active, standing, pages int
	tagged := true
	var n memsrc.Counts
	for pages < 5 {
		res, c, err := a.memoryPage(p)
		if err != nil {
			return "memory.entries: " + err.Error()
		}
		n = c
		pages++
		tagged = tagged && res.Tagged
		for _, e := range res.Entries {
			got++
			if e.Status == "active" {
				active++
			}
			if e.Standing {
				standing++
			}
		}
		if !res.HasMore || res.After == "" {
			break
		}
		p.After = res.After
	}
	return fmt.Sprintf("memory.entries: %d entr(ies) in %d page(s) of %d in the pool (%d active, %d standing), tagged %t "+
		"(%d of the pool read before the 0.2.0-beta.40 tagging rules, tagged by them on reading), in %d ms; "+
		"left out for the hub: %d candidate or dormant (the hub takes active entries only), %d past the %d-entry bound",
		got, pages, n.Entries, active, standing, tagged, n.Backfilled, time.Since(t0).Milliseconds(),
		n.Withheld, n.Capped, memsrc.HubPoolMost)
}
