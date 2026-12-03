package main

import (
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/overview"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/portrait"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// coldKeepIDs names the entries the exits' sidecars rest on, which the cold tier must leave hot: the ledger rules'
// evidence, violations and counters, the overview patterns' evidence, covered entries and counters, the portrait
// claims' evidence, and every entry a portrait build would take a claim from. With them hot, the resident compile,
// the hub page, the ledger export and the portrait read the same entries from the hot tier as from the full state.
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
			if r == nil {
				continue
			}
			add(r.EvidenceIDs)
			add(r.ViolationIDs)
			add(r.CounterIDs)
		}
		for _, t := range ls.RejectedLineages {
			add(t.EvidenceIDs)
		}
	}
	if ov != nil {
		for _, p := range ov.Patterns {
			if p == nil {
				continue
			}
			add(p.EvidenceIDs)
			add(p.CoveredIDs)
			add(p.CounterIDs)
		}
	}
	if pt != nil {
		for _, cl := range pt.AllClaims() {
			add(cl.EvidenceIDs)
		}
		for _, t := range pt.RejectedLineages {
			add(t.EvidenceIDs)
		}
	}
	if st != nil {
		for id, e := range st.Entries {
			if e == nil || keep[id] || !e.Live() {
				continue
			}
			for _, lang := range langs {
				if portrait.EntryMayClaim(st, e, lang) {
					keep[id] = true
					break
				}
			}
		}
	}
	return keep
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
