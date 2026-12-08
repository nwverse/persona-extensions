package main

import (
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// The shared offline extras add one carrier only when it carries something,
// and no person exports without contacts.
func TestOfflineExitExtrasCarrier(t *testing.T) {
	st := &store.State{Entries: map[string]*entry.Entry{}}
	src := offlineExitSources{Ledger: ledger.NewState()}
	if got := offlineExitExtras(st, src, nil, "2026-12-07", ledger.DefaultPolicy()); len(got) != 0 {
		t.Fatalf("empty sources: %+v", got)
	}
	if got := offlinePersonPortraits(st, nil, "2026-12-07", "en"); got != nil {
		t.Fatalf("no contacts, person exports: %+v", got)
	}
	persons := []entry.PersonPortraitExport{{Person: "person:synth-gardener", Name: "Synth Gardener"}}
	got := offlineExitExtras(st, src, persons, "2026-12-07", ledger.DefaultPolicy())
	if len(got) != 1 || len(got[0].PersonPortraits) != 1 || got[0].Portrait != nil || len(got[0].LedgerItems) != 0 {
		t.Fatalf("person carrier: %+v", got)
	}
}
