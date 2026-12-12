package main

import (
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/portrait"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// All fixtures in this file are synthetic, neutral examples with invented identifiers.

func a1cPortraitWithClaim(t *testing.T, claimID, ruleID, text string) *portrait.Portrait {
	t.Helper()
	pt := portrait.New("en")
	pt.GeneratedAt = "2026-12-11T08:00:00Z"
	pt.DataThrough = "2026-12-11"
	sec, ok := pt.Section(entry.PortraitDimGuardrails)
	if !ok {
		t.Fatal("guardrail portrait section not found")
	}
	sec.Claims = append(sec.Claims, portrait.PortraitClaim{
		ID:              claimID,
		Dimension:       entry.PortraitDimGuardrails,
		Text:            text,
		Status:          entry.PortraitStatusConfirmed,
		SourceKind:      portrait.SourceLedgerSynced,
		Confidence:      portrait.ConfidenceHigh,
		GuardrailExempt: true,
		LedgerRef:       ruleID,
		EvidenceIDs:     []string{ruleID, "ev-aaaaaaaaaa"},
		UpdatedAt:       "2026-12-11",
	})
	pt.Normalize()
	return pt
}

func TestA1COnlineTombstoneFilterKeepsConfirmedHardStanding(t *testing.T) {
	const (
		ruleID  = "lr-aaaaaaaaaa"
		claimID = "pt-aaaaaaaaaa"
		text    = "Return library books before the listed due date"
	)
	pt := a1cPortraitWithClaim(t, claimID, ruleID, text)
	if !pt.RejectClaim(claimID, "2026-12-11T09:00:00Z") {
		t.Fatal("portrait claim rejection failed")
	}
	if len(pt.RejectedLineages) == 0 {
		t.Fatal("fixture produced no portrait lineage tombstone")
	}

	s := ledger.NewState()
	s.Rules[ruleID] = &ledger.LedgerRule{
		ID: ruleID, Kind: ledger.KindRule, Scope: "global", Text: text,
		Status: ledger.StatusHard, Origin: ledger.OriginSeedConfirmed, ConfirmedBy: "seed", HardReason: ledger.HardSeedHard,
		EvidenceIDs: []string{"ev-aaaaaaaaaa"}, FirstSeen: "2026-12-01", LastEvidenceAt: "2026-12-10",
	}
	items := s.ExportResidentWithPolicy(nil, "2026-12-11", ledger.DefaultPolicy())
	if len(items) != 1 {
		t.Fatalf("exported %d ledger items, want 1", len(items))
	}

	kept, removed := filterLedgerItemsByTombstonesWithTraces(items, pt.RejectedLineages)
	if len(kept) != 1 || len(removed) != 0 {
		t.Fatalf("portrait tombstone filtered confirmed hard: kept=%d removed=%+v", len(kept), removed)
	}

	st := &store.State{Entries: map[string]*entry.Entry{}}
	extras := []memsrc.Extra{{LedgerItems: kept}}
	cands, traces := memsrc.CompileResidentWithOptions(st, extras, 16384, memsrc.CompileOptions{})
	found := false
	for _, c := range cands {
		if c.ID == ruleID {
			found = true
			break
		}
	}
	if !found {
		for _, tr := range traces {
			if tr.ID == ruleID {
				t.Fatalf("confirmed hard missing from standing; trace=%+v", tr)
			}
		}
		t.Fatalf("confirmed hard %s missing from standing candidates", ruleID)
	}

	explicit := entry.LineageTombstone{
		LedgerRef: ruleID, EvidenceIDs: []string{"ev-aaaaaaaaaa"},
		MarkedBy: "ledger_retire", MarkedAt: "2026-12-11", Reason: "retired",
	}
	kept, removed = filterLedgerItemsByTombstonesWithTraces(items, []entry.LineageTombstone{explicit})
	if len(kept) != 0 || len(removed) != 1 {
		t.Fatalf("explicit rule-page retirement: kept=%d removed=%+v", len(kept), removed)
	}
	if removed[0].ID != ruleID || removed[0].Disposition != entry.ExitDispExcluded || removed[0].ExcludeReason != entry.ExitReasonLedgerTombstoned {
		t.Fatalf("tombstone exit trace = %+v", removed[0])
	}
}

func TestA1CMergeLedgerTombstoneExitTracesPreservesStanding(t *testing.T) {
	traces := []entry.ExitTraceItem{
		{ID: "lr-aaaaaaaaaa", Disposition: entry.ExitDispStanding},
		{ID: "lr-bbbbbbbbbb", Disposition: entry.ExitDispRecallOnly, ExcludeReason: entry.ExitReasonPendingUserConfirm},
	}
	removed := []entry.ExitTraceItem{
		{ID: "lr-aaaaaaaaaa", Disposition: entry.ExitDispExcluded, ExcludeReason: entry.ExitReasonLedgerTombstoned},
		{ID: "lr-bbbbbbbbbb", Disposition: entry.ExitDispExcluded, ExcludeReason: entry.ExitReasonLedgerTombstoned},
		{ID: "lr-cccccccccc", Disposition: entry.ExitDispExcluded, ExcludeReason: entry.ExitReasonLedgerTombstoned},
	}
	got := mergeLedgerTombstoneExitTraces(traces, removed)
	byID := map[string]entry.ExitTraceItem{}
	for _, tr := range got {
		byID[tr.ID] = tr
	}
	if byID["lr-aaaaaaaaaa"].Disposition != entry.ExitDispStanding {
		t.Fatalf("standing trace downgraded: %+v", byID["lr-aaaaaaaaaa"])
	}
	if byID["lr-bbbbbbbbbb"].ExcludeReason != entry.ExitReasonLedgerTombstoned {
		t.Fatalf("existing non-standing trace not upgraded: %+v", byID["lr-bbbbbbbbbb"])
	}
	if tr, ok := byID["lr-cccccccccc"]; !ok || tr.Disposition != entry.ExitDispExcluded {
		t.Fatalf("removed-only trace missing: %+v", got)
	}
}

func TestA1CPortraitRejectDoesNotRetireConfirmedHardRule(t *testing.T) {
	a := newV06PR2App(t)
	const (
		ruleID  = "lr-bbbbbbbbbb"
		claimID = "pt-bbbbbbbbbb"
		text    = "Keep kitchen knives in the locked drawer"
	)

	if err := a.led.Update(func(ls *ledger.State) (bool, error) {
		ls.Rules[ruleID] = &ledger.LedgerRule{
			ID: ruleID, Kind: ledger.KindRule, Scope: "global", Text: text,
			Status: ledger.StatusHard, Origin: ledger.OriginSeedConfirmed, ConfirmedBy: "seed", HardReason: ledger.HardSeedHard,
			EvidenceIDs: []string{"ev-bbbbbbbbbb"}, FirstSeen: "2026-12-01", LastEvidenceAt: "2026-12-10",
		}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}
	pt := a1cPortraitWithClaim(t, claimID, ruleID, text)
	if err := portrait.Save(a.c.St.Dir, pt); err != nil {
		t.Fatal(err)
	}
	a.setPortrait(pt)

	res, _ := act(t, a, page{Tab: tabStart, Open: "pt:" + claimID}, "portrait:reject:"+claimID, nil, "en")
	if !strings.Contains(res.Toast, "confirmed hard rule") {
		t.Fatalf("toast = %q, want confirmed-hard isolation notice", res.Toast)
	}

	lsAfter := a.ledgerSnapshot()
	r := lsAfter.Resolve(ruleID)
	if r == nil || r.Status != ledger.StatusHard {
		t.Fatalf("confirmed hard changed after portrait rejection: %+v", r)
	}
	if r.MergedInto != "" || len(r.CounterIDs) != 0 || r.CounterCount != 0 {
		t.Fatalf("confirmed hard was merged or counter-marked: %+v", r)
	}
	for _, ts := range lsAfter.RejectedLineages {
		if ts.MarkedBy == "portrait_reject" {
			t.Fatalf("portrait rejection wrote a ledger-side tombstone: %+v", ts)
		}
	}

	ptAfter := a.portraitLoadedSnapshot()
	if cl, ok := ptAfter.FindClaim(claimID); !ok || cl.Status != entry.PortraitStatusRejected {
		t.Fatalf("portrait claim was not rejected: ok=%v claim=%+v", ok, cl)
	}
	waitWarmMemoryPool(t, a)
}
