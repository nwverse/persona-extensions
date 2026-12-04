package main

import (
	"slices"
	"strings"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/graph"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/overview"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/people"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/portrait"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// coldKeepIDs names the tight set of entries the exits' sidecars and Focus Roster person portraits rest on,
// which the cold tier must leave hot (v0.8 B″-min tightened set):
//   - Ledger: EvidenceIDs + ViolationIDs of live unmerged rules (CounterIDs, RejectedLineages, retired/merged rules omitted).
//   - Overview: EvidenceIDs + CounterIDs of non-retired patterns (+ CoveredIDs of used patterns); for retired patterns
//     only currently usable entries (preserving overview.Refresh's dead set without keeping retired evidence hot).
//   - Portrait: non-rejected existing claim EvidenceIDs + exact surviving/merged entries from portrait.KeepEntryIDs
//     across configured languages and ledger promote modes (replacing the unbounded EntryMayClaim full-state scan).
//   - Focus Roster people: live card-visible entries (folded lines, pending non-standalone actions, advice, summary,
//     commitments, and live conflict targets) so ExportPersonPortraits executes with zero cold I/O while long-tail
//     people entries move to cold and resolve on demand via the v2 person_index.
func coldKeepIDs(st *store.State, ls *ledger.State, ov *overview.State, pt *portrait.Portrait, langs []string) map[string]bool {
	keep := map[string]bool{}
	add := func(ids []string) {
		for _, id := range ids {
			if b := ledger.BaseEntryID(id); b != "" {
				keep[b] = true
			}
		}
	}
	if ls != nil {
		for _, r := range ls.Rules {
			if r == nil || r.MergedInto != "" || r.Status == ledger.StatusRetired {
				continue
			}
			add(r.EvidenceIDs)
			add(r.ViolationIDs)
		}
	}
	if ov != nil {
		for _, p := range ov.Patterns {
			if p == nil {
				continue
			}
			if p.Lifecycle == overview.Retired {
				if st != nil {
					for _, id := range p.EvidenceIDs {
						if e := st.Entries[id]; e != nil && memsrc.Pool(st, e) && !e.Inferred {
							keep[id] = true
						}
					}
					for _, id := range p.CounterIDs {
						if e := st.Entries[id]; e != nil && memsrc.Pool(st, e) && !e.Inferred {
							keep[id] = true
						}
					}
				}
				continue
			}
			add(p.EvidenceIDs)
			add(p.CounterIDs)
			if p.Used() {
				add(p.CoveredIDs)
			}
		}
	}
	if pt != nil {
		for _, cl := range pt.AllClaims() {
			if cl.Status == entry.PortraitStatusRejected {
				continue
			}
			add(cl.EvidenceIDs)
		}
	}
	if st != nil {
		day := latestActiveDay(st)
		var rej []entry.LineageTombstone
		if ls != nil {
			rej = ls.RejectedLineages
		}
		var ledgerSets [][]entry.ResidentLedgerItem
		if ls != nil {
			ledgerSets = [][]entry.ResidentLedgerItem{
				ls.ExportResidentWithPolicy(st, day, ledgerPolicyFor(ledger.StandingAutoPromoteShadow)),
				ls.ExportResidentWithPolicy(st, day, ledgerPolicyFor(ledger.StandingAutoPromoteActive)),
			}
		} else {
			ledgerSets = [][]entry.ResidentLedgerItem{nil}
		}
		for _, lang := range langs {
			for _, litems := range ledgerSets {
				for id := range portrait.KeepEntryIDs(st, portrait.BuildOptions{
					Lang:             lang,
					LedgerItems:      litems,
					Existing:         pt,
					RejectedLineages: rej,
				}) {
					keep[id] = true
				}
			}
		}
		addFocusPeopleKeep(st, day, keep)
	}
	return keep
}

// addFocusPeopleKeep retains live card-visible entries of the Focus Roster hot so ExportPersonPortraits runs
// strictly from the hot tier while non-Focus long-tail people entries move to cold (resolved via person_index).
func addFocusPeopleKeep(st *store.State, day string, keep map[string]bool) {
	if st == nil || len(st.Contacts) == 0 {
		return
	}
	roster := people.FocusRoster(st.Contacts, people.DefaultFocusLimit, day)
	if len(roster) == 0 {
		return
	}
	in := people.Input{
		Entries:     st.Entries,
		Contacts:    st.Contacts,
		Merges:      st.PersonMerges,
		GraphMerges: graph.PersonMergesFromGraph(st),
		Switches:    st.Switches,
		Rhythm:      st.Rhythm,
		QuoteOf:     st.QuoteOf,
		Today:       day,
	}
	idx := people.NewCardIndex(in)
	type focusGroup struct {
		persons     []string
		aliasTokens map[string]bool
		name        string
	}
	var groups []focusGroup
	seenKey := map[string]bool{}
	for _, ct := range roster {
		if ct == nil {
			continue
		}
		key := idx.Key(ct.Person)
		if seenKey[key] {
			continue
		}
		seenKey[key] = true
		persons, _, aliasTokens, _ := idx.ExpandGroup(ct.Person)
		groups = append(groups, focusGroup{
			persons:     persons,
			aliasTokens: aliasTokens,
			name:        idx.DisplayName(ct.Person),
		})
	}
	if len(groups) == 0 {
		return
	}
	for id, e := range st.Entries {
		if e == nil || !e.Live() {
			continue
		}
		if e.Facet != entry.People && e.Commitment == nil {
			continue
		}
		for _, g := range groups {
			if !people.OfWithAliases(e, g.persons, g.aliasTokens) {
				continue
			}
			if e.Commitment == nil && !e.Pinned && e.User == nil {
				if entry.IsEphemeral(e) || entry.IsGenericPeopleNoise(e, g.name) {
					continue
				}
			}
			folded := e.Grain != entry.Action || e.Commitment != nil || e.Part == people.PartAdvice || e.Part == people.PartPortraitSummary
			if !folded && (e.Parent != "" || slices.Contains(e.Flags, people.Standalone)) {
				continue
			}
			keep[id] = true
			for _, f := range e.Flags {
				if cid, ok := strings.CutPrefix(f, people.FlagConflict); ok {
					if x := st.Entries[cid]; x != nil && x.Live() {
						keep[cid] = true
					}
				}
			}
			break
		}
	}
}

// installColdKeep hooks coldKeepIDs into the store's re-tiering, reading the sidecars as they are at that moment.
func (a *app) installColdKeep() {
	if a == nil || a.c == nil || a.c.St == nil {
		return
	}
	a.c.St.SetColdKeep(func(st *store.State) map[string]bool {
		var ov *overview.State
		if a.ov != nil {
			ov = a.ov.Snapshot()
		}
		pt := a.portraitLoadedSnapshot()
		if pt == nil && a.c.St.Dir != "" {
			if loaded, err := portrait.LoadExisting(a.c.St.Dir); err == nil {
				pt = loaded
			}
		}
		return coldKeepIDs(st, a.ledgerSnapshot(), ov, pt, coldKeepLangs(a.prefLang()))
	})
}

// coldKeepLangs is the portrait languages a claim is checked in: the user's and both built-in ones, so a language
// switch never finds a claim's entry cold.
func coldKeepLangs(pref string) []string {
	out := []string{pref}
	for _, l := range []string{"zh", "en"} {
		if l != pref {
			out = append(out, l)
		}
	}
	return out
}
