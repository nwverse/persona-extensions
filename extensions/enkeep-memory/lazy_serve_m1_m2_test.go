package main

import (
	"context"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func TestServeLazyMode_ZeroEvidenceDiskReadsOnPagingAndGraphHotIndex(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Lock()
	e1 := &entry.Entry{
		ID:      "e-rule-1",
		Facet:   entry.Workflow,
		Grain:   entry.Action,
		Status:  entry.Stable,
		Pinned:  true,
		Origin:  entry.SelfReport,
		Text:    "Verify tests on every pull request in Beacon",
		Object:  "Beacon",
		First:   "2026-10-01",
		Last:    "2026-12-10",
		Count:   3,
		Updated: "2026-12-10T09:00:00Z",
		Evidence: []entry.Evidence{
			{Source: entry.SrcChat, Ref: "chats/dev-1", Day: "2026-10-01", N: 1, Who: entry.WhoSelf, Role: "user", Quote: "Run verification before review"},
			{Source: entry.SrcChat, Ref: "chats/dev-2", Day: "2026-11-05", N: 3, Who: entry.WhoSelf, Role: "user", Quote: "Keep Beacon tests green"},
			{Source: entry.SrcChat, Ref: "chats/dev-3", Day: "2026-12-10", N: 7, Who: entry.WhoSelf, Role: "user", Quote: "Always check CI before merge"},
		},
	}
	cl := &entry.Claims{
		V: entry.ClaimsVersion,
		G: []entry.ClaimGroup{{
			K: entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "Beacon"}}},
			U: []entry.ClaimUnit{{R: "chats/dev-1", X: []entry.ClaimUnitCoord{{I: 0, D: "2026-10-01"}}}},
		}},
	}
	cl.SetSeen(e1.Evidence)
	e1.Claims = cl
	st.S.Entries[e1.ID] = e1
	st.S.Exits = &entry.Exits{Projects: []entry.KBProject{{ID: "proj-beacon", Name: "Beacon", Aliases: []string{"beacon-app"}}}}
	st.S.Graph = &store.Graph{
		Nodes: map[string]*store.Node{
			"n-beacon": {ID: "n-beacon", Type: entry.ScopeProject, Name: "Beacon", Status: "active", Aliases: []store.Alias{{Name: "beacon-core"}}},
			"n-team":   {ID: "n-team", Type: "org", Name: "Platform Team", Status: "active"},
		},
		Assertions: map[string]*store.Assertion{
			"a-1": {ID: "a-1", S: "n-beacon", P: "owned_by", O: "n-team", Status: "active"},
		},
	}
	st.S.Proposals = []*store.Proposal{{ID: "P-0100", Kind: "graph_merge", Status: "pending", Title: "Synthetic proposal"}}
	st.S.Rejections = []store.Rejection{{Day: "2026-12-10", Key: "chats/dev-1@2026-12-10", Class: store.Fact, Code: "noise", Claim: "Synthetic"}}
	st.S.Runs = []*store.Run{{ID: "daily-2026-12-10-1", Kind: "daily", Period: "2026-12-10", Started: "2026-12-10T01:00:00Z", Finished: "2026-12-10T01:05:00Z", Report: "# Daily Summary\nClean run.\n"}}
	if err := st.Save(); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	if _, err := st.MigrateToSplit(store.SplitMigrateOptions{}); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	st.Unlock()

	a := newApp()
	if _, err := a.init(context.Background(), testSplitInitParams(dir), nil); err != nil {
		t.Fatalf("app.init: %v", err)
	}
	defer a.Close()

	// Serve mode must open with LazyEvidence and LazyLedgers active.
	if !a.c.St.LazyLedgersActive() {
		t.Fatalf("expected LazyLedgersActive=true in serve mode")
	}
	if a.c.St.S.Graph != nil {
		t.Fatalf("expected raw Graph unloaded after GraphHotIndex build in serve mode")
	}
	if a.c.St.S.GraphHotIndex() == nil || !a.c.St.S.HasGraphSkeleton() {
		t.Fatalf("expected GraphHotIndex with detached skeleton in serve mode")
	}
	if len(a.c.St.S.Proposals) != 0 || len(a.c.St.S.Rejections) != 0 {
		t.Fatalf("expected Proposals/Rejections unloaded at idle startup")
	}
	if len(a.c.St.S.Runs) != 1 || a.c.St.S.Runs[0].Report != "" {
		t.Fatalf("expected header-only Runs in serve mode")
	}

	// Regular memory.entries paging must execute with ZERO evidence sidecar disk lookups.
	beforeLookups := a.c.St.S.EvidenceDiskReads()
	page, _, err := a.memoryPage(memsrc.Params{
		Contribution:  memorySourceID,
		Limit:         20,
		ResidentBytes: 8192,
		AsOfDay:       "2026-12-10",
	})
	if err != nil {
		t.Fatalf("memoryPage: %v", err)
	}
	if len(page.Entries) == 0 {
		t.Fatalf("expected non-empty memoryPage entries")
	}
	if got := a.c.St.S.EvidenceDiskReads() - beforeLookups; got != 0 {
		t.Fatalf("regular memory.entries paging performed %d evidence disk lookups, want 0", got)
	}

	// On-demand UI snapshot for review loads Proposals without leaving them pinned in Store.S.
	revSt, done := a.readWithLedgers(store.LedgerDomainProposals)
	done()
	if len(revSt.Proposals) != 1 || revSt.Proposals[0].ID != "P-0100" {
		t.Fatalf("readWithLedgers(Proposals) returned %+v, want P-0100", revSt.Proposals)
	}
	if len(a.c.St.S.Proposals) != 0 || a.c.St.LedgerLoaded(store.LedgerDomainProposals) {
		t.Fatalf("expected Proposals unloaded again after readWithLedgers")
	}
}
