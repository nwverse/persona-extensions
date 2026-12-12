package memsrc

import (
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func TestApplicabilityStanding_SingleFoldPerCandidate(t *testing.T) {
	ClearPagePoolCache()
	const asOf = "2026-12-12"
	const backingDay = "2026-11-15"

	st := &store.State{
		Entries:    map[string]*entry.Entry{},
		ActiveDays: []string{"2026-12-10", "2026-12-11", asOf},
		Exits: &entry.Exits{
			Projects: []entry.KBProject{
				{ID: "proj-alpha", Name: "Alpha"},
				{ID: "proj-beta", Name: "Beta"},
			},
		},
	}

	mainCoord := entry.ClaimCoord{S: entry.SrcAssistant, RK: "chats", Cls: string(entry.SessionDirectHuman), Ro: "user"}
	projAlphaCoord := entry.ClaimCoord{S: entry.SrcAssistant, RK: "chats", Ws: "proj-alpha", Cls: string(entry.SessionCodingAgent), Ro: "user"}
	projBetaCoord := entry.ClaimCoord{S: entry.SrcAssistant, RK: "chats", Ws: "proj-beta", Cls: string(entry.SessionCodingAgent), Ro: "user"}
	extCoord := entry.ClaimCoord{S: "external-cli", RK: "chats", Ws: "proj-ext", Cls: string(entry.SessionCodingAgent), Ro: "user"}

	var ledgerItems []entry.ResidentLedgerItem
	var portraitClaims []entry.PortraitExportClaim
	const totalCandidates = 50

	// 10 confirmed-hard ledger rules (global unlimited + project-limited).
	for i := 0; i < 10; i++ {
		eid := fmt.Sprintf("e-hard-%02d", i)
		lid := fmt.Sprintf("lr-hard-%02d", i)
		text := fmt.Sprintf("Verify manifest digest batch %02d before artifact upload", i)
		key := entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeGlobal}}, Ss: entry.ClaimStated, D: true}
		coord := mainCoord
		if i%3 == 0 {
			key = entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "proj-alpha"}}, Ss: entry.ClaimStated, D: true}
			coord = projAlphaCoord
		}
		e := synthAppRuleEntry(t, eid, text, "", "", backingDay, key, coord)
		e.Origin = entry.Behavior
		st.Entries[eid] = e
		ledgerItems = append(ledgerItems, entry.ResidentLedgerItem{
			ID:             lid,
			Kind:           entry.LedgerKindRule,
			Scope:          "global",
			Polarity:       "act",
			Text:           text,
			CompactText:    text,
			Status:         entry.LedgerStatusHard,
			Origin:         "user_authored",
			ConfirmedBy:    "user",
			HardReason:     "user_confirmed",
			EvidenceCount:  3,
			CoveredIDs:     []string{eid},
			LastEvidenceAt: asOf,
			UserEdited:     true,
		})
	}

	// 10 guardrail ledger items (global + unstated).
	for i := 0; i < 10; i++ {
		eid := fmt.Sprintf("e-guard-%02d", i)
		lid := fmt.Sprintf("lg-guard-%02d", i)
		text := fmt.Sprintf("Never skip checksum validation on pipeline stage %02d", i)
		key := entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeGlobal}}, Ss: entry.ClaimStated, D: true}
		if i%2 == 1 {
			key = entry.ClaimKey{Ss: entry.ClaimStated, D: true}
		}
		e := synthAppRuleEntry(t, eid, text, "", "", backingDay, key, mainCoord)
		e.Origin = entry.Behavior
		st.Entries[eid] = e
		ledgerItems = append(ledgerItems, entry.ResidentLedgerItem{
			ID:              lid,
			Kind:            entry.LedgerKindGuardrail,
			Scope:           "global",
			Polarity:        "forbid",
			Text:            text,
			CompactText:     text,
			Status:          entry.LedgerStatusActive,
			Origin:          "seed_confirmed",
			GuardrailExempt: true,
			EvidenceCount:   2,
			CoveredIDs:      []string{eid},
			LastEvidenceAt:  asOf,
		})
	}

	// 10 profile portrait claims (identity_stage + communication_cognition).
	for i := 0; i < 10; i++ {
		eid := fmt.Sprintf("e-prof-%02d", i)
		cid := fmt.Sprintf("pc-prof-%02d", i)
		text := fmt.Sprintf("Maintains build telemetry service module %02d", i)
		key := entry.ClaimKey{Ss: entry.ClaimStated, D: true}
		if i%2 == 0 {
			key = entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeGlobal}}, Ss: entry.ClaimStated, D: true}
		}
		e := synthAppRuleEntry(t, eid, text, "", "", backingDay, key, mainCoord)
		e.Origin = entry.Behavior
		e.Facet = entry.Persona
		e.Type = "role"
		st.Entries[eid] = e
		dim := entry.PortraitDimIdentityStage
		if i >= 5 {
			dim = entry.PortraitDimCommunicationCognition
		}
		portraitClaims = append(portraitClaims, entry.PortraitExportClaim{
			ID:          cid,
			Dimension:   dim,
			Status:      entry.PortraitStatusConfirmed,
			SourceKind:  "seed_confirmed",
			Text:        text,
			EvidenceIDs: []string{eid},
			UpdatedAt:   asOf,
		})
	}

	// 10 principle ledger items (project-limited + unstated + 2 external-system-only).
	for i := 0; i < 10; i++ {
		eid := fmt.Sprintf("e-prin-%02d", i)
		lid := fmt.Sprintf("lp-prin-%02d", i)
		text := fmt.Sprintf("Prefer deterministic replay fixtures for module %02d", i)
		key := entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "proj-beta"}}, Ss: entry.ClaimStated, D: true}
		coord := projBetaCoord
		switch {
		case i >= 8:
			// External system only -> exercises foreign-system fold path.
			key = entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "proj-ext"}}, Ss: entry.ClaimStated, D: true}
			coord = extCoord
		case i%2 == 0:
			key = entry.ClaimKey{Ss: entry.ClaimStated, D: true}
			coord = mainCoord
		}
		e := synthAppRuleEntry(t, eid, text, "", "", backingDay, key, coord)
		e.Origin = entry.Behavior
		e.Facet = entry.Judgement
		st.Entries[eid] = e
		ledgerItems = append(ledgerItems, entry.ResidentLedgerItem{
			ID:             lid,
			Kind:           entry.LedgerKindPrinciple,
			Scope:          "global",
			Polarity:       "act",
			Text:           text,
			CompactText:    text,
			Status:         entry.LedgerStatusActive,
			Origin:         "user_authored",
			EvidenceCount:  2,
			CoveredIDs:     []string{eid},
			LastEvidenceAt: asOf,
		})
	}

	// 10 contract ledger items (mix of unlimited, project-limited, unstated with exception).
	for i := 0; i < 10; i++ {
		eid := fmt.Sprintf("e-cont-%02d", i)
		lid := fmt.Sprintf("lr-cont-%02d", i)
		text := fmt.Sprintf("Run schema diff check before migrating shard %02d", i)
		exc := ""
		if i%3 == 0 {
			exc = "unless running an emergency read-only rollback"
		}
		key := entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "proj-alpha"}}, Ss: entry.ClaimStated, D: true}
		coord := projAlphaCoord
		if i%2 == 0 {
			key = entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeGlobal}}, Ss: entry.ClaimStated, D: true}
			coord = mainCoord
		}
		e := synthAppRuleEntry(t, eid, text, "", exc, backingDay, key, coord)
		e.Origin = entry.Behavior
		st.Entries[eid] = e
		ledgerItems = append(ledgerItems, entry.ResidentLedgerItem{
			ID:             lid,
			Kind:           entry.LedgerKindRule,
			Scope:          "global",
			Polarity:       "act",
			Text:           text,
			CompactText:    text,
			Exception:      exc,
			Status:         entry.LedgerStatusActive,
			Origin:         "user_authored",
			EvidenceCount:  2,
			CoveredIDs:     []string{eid},
			LastEvidenceAt: asOf,
		})
	}

	extras := []Extra{{
		LedgerItems: ledgerItems,
		Portrait: &entry.PortraitExportView{
			GeneratedAt: asOf + "T00:00:00Z",
			DataThrough: asOf,
			Claims:      portraitClaims,
		},
	}}
	src := synthAppClaimsSource(st, []string{"proj-alpha", "proj-beta"}, nil, nil)

	var foldCount atomic.Int64
	restoreHook := setTestFoldForWireHook(func() { foldCount.Add(1) })
	defer restoreHook()

	var ys StandingYieldStats
	opts := CompileOptions{
		AsOfDay:                 asOf,
		StandingProfile:         StandingProfileApplicability,
		UnifiedLine:             true,
		WireApplicabilityActive: true,
		ClaimsSource:            src,
		UnifiedLineContext: settle.ClaimsContext{
			KnownProjects:  []string{"proj-alpha", "proj-beta"},
			MainSpaceNames: []string{"main"},
		},
		YieldStats: &ys,
	}

	// Use a 2048 B budget (< 3271 B total candidates) so yielding across tiers is actively exercised.
	chosen, traces := CompileResidentWithOptions(st, extras, 2048, opts)
	folds := foldCount.Load()
	avg := float64(folds) / float64(totalCandidates)
	if avg > 1.2 {
		t.Fatalf("average FoldForWire calls per candidate = %.3f (%d / %d), want <= 1.2", avg, folds, totalCandidates)
	}
	if len(chosen) == 0 || len(traces) == 0 {
		t.Fatalf("expected non-empty chosen (%d) and traces (%d)", len(chosen), len(traces))
	}
	if ys.Total() == 0 {
		t.Fatalf("expected yielding under 2048B budget to exercise eviction tiers, got ys=%+v", ys)
	}

	// Independent direct-FoldForWire parity verification on every compiled candidate:
	// verify isExcludedEverywhere, isForeignSystemOnly, and applicabilityEvictionTier
	// match raw settle.FoldForWire results identically.
	mainNames := []string{"main"}
	for _, c := range chosen {
		if c.ApplicabilityReading == nil || len(c.ApplicabilityReading.Groups) == 0 {
			continue
		}
		rawW := settle.FoldForWire(*c.ApplicabilityReading, c.ApplicabilityCorrections, asOf, false)
		wantExcl := rawW.NoSend && rawW.NoSendReason == settle.FoldNoSendExcludedEverywhere
		if gotExcl := isExcludedEverywhereReading(c.ApplicabilityReading, c.ApplicabilityCorrections, asOf); gotExcl != wantExcl {
			t.Fatalf("id=%s isExcludedEverywhereReading=%t, want %t", c.ID, gotExcl, wantExcl)
		}
		gotTier, gotSub, gotKey := applicabilityEvictionTier(c, asOf, mainNames)
		wantTier, wantSub, wantKey := applicabilityEvictionTierWithFold(c, asOf, mainNames, &rawW, nil)
		if gotTier != wantTier || gotSub != wantSub || gotKey != wantKey {
			t.Fatalf("id=%s eviction tier fast-path mismatch: got=(%d,%d,%s) want=(%d,%d,%s)",
				c.ID, gotTier, gotSub, gotKey, wantTier, wantSub, wantKey)
		}
	}

	// Verify foreign-system-only candidates were excluded to recall_only.
	traceByID := map[string]entry.ExitTraceItem{}
	for _, tr := range traces {
		traceByID[tr.ID] = tr
	}
	for _, fid := range []string{"lp-prin-08", "lp-prin-09"} {
		tr, ok := traceByID[fid]
		if !ok || tr.Disposition != entry.ExitDispRecallOnly || tr.ExcludeReason != entry.ExitReasonSensitiveSceneGated {
			t.Fatalf("foreign-system candidate %s trace = %+v (ok=%t), want recall_only/%s", fid, tr, ok, entry.ExitReasonSensitiveSceneGated)
		}
	}

	// Re-compile deterministically and verify byte-identical chosen output, YieldStats, and ExitTrace.
	var ys2 StandingYieldStats
	opts2 := opts
	opts2.YieldStats = &ys2
	chosen2, traces2 := CompileResidentWithOptions(st, extras, 2048, opts2)
	if len(chosen) != len(chosen2) {
		t.Fatalf("non-deterministic chosen len: %d vs %d", len(chosen), len(chosen2))
	}
	for i := range chosen {
		if chosen[i].ID != chosen2[i].ID || chosen[i].Text != chosen2[i].Text || chosen[i].Bucket != chosen2[i].Bucket {
			t.Fatalf("chosen[%d] mismatch: %+v vs %+v", i, chosen[i], chosen2[i])
		}
	}
	if ys.PrimarilyElsewhere != ys2.PrimarilyElsewhere || ys.NoEvidenceHere != ys2.NoEvidenceHere || ys.EvidenceHere != ys2.EvidenceHere || ys.UsedBytes != ys2.UsedBytes {
		t.Fatalf("YieldStats mismatch: %+v vs %+v", ys, ys2)
	}
	if len(traces) != len(traces2) {
		t.Fatalf("traces len mismatch: %d vs %d", len(traces), len(traces2))
	}
	for i := range traces {
		if traces[i] != traces2[i] {
			t.Fatalf("traces[%d] mismatch: %+v vs %+v", i, traces[i], traces2[i])
		}
	}
}

func TestMemoryEntries_ApplicabilityWarmPageZeroFold(t *testing.T) {
	t.Setenv("ENKEEP_COLD_TIER", "on")
	ClearPagePoolCache()
	const asOf = "2026-12-12"

	dir := t.TempDir()
	stFile, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	stFile.Lock()
	stFile.S.ActiveDays = []string{"2026-08-01", "2026-12-10", asOf}
	stFile.S.Exits = &entry.Exits{
		Projects: []entry.KBProject{
			{ID: "proj-alpha", Name: "Alpha"},
			{ID: "proj-beta", Name: "Beta"},
		},
	}

	mainCoord := entry.ClaimCoord{S: entry.SrcAssistant, RK: "chats", Cls: string(entry.SessionDirectHuman), Ro: "user"}
	projCoord := entry.ClaimCoord{S: entry.SrcAssistant, RK: "chats", Ws: "proj-alpha", Cls: string(entry.SessionCodingAgent), Ro: "user"}

	// Seed cold dormant member entries that Retier moves into the cold tier.
	for i := 0; i < 20; i++ {
		cid := fmt.Sprintf("cold-mem-%03d", i)
		ce := &entry.Entry{
			ID:     cid,
			Facet:  entry.Workflow,
			Kind:   entry.KindRule,
			Grain:  entry.Action,
			Status: entry.Dormant,
			Origin: entry.Behavior,
			Text:   fmt.Sprintf("Cold backing observation %03d for shard compaction", i),
			First:  "2026-08-01",
			Last:   "2026-08-05",
			Count:  1,
		}
		ce.Claims = buildMemsrcClaims(t, ce, struct {
			key  entry.ClaimKey
			unit string
			day  string
			rows []entry.ClaimCoord
		}{
			key:  entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "proj-alpha"}}, Ss: entry.ClaimStated, D: true},
			unit: "chats/" + cid,
			day:  "2026-08-05",
			rows: []entry.ClaimCoord{projCoord},
		})
		stFile.S.Entries[cid] = ce
	}

	// Seed 5 standing rule entries + 45 non-standing world/tools entries (enough
	// for >= 4 pages at Limit=10 so pages 2 and 3 consist entirely of non-standing
	// base.items). Include Class entries whose Members point to cold-tier entries
	// and project-limited claims + exceptions so unified-line formatting exercises
	// both sparse plain-body omission and non-empty delta suffixes/subjects.
	for i := 0; i < 5; i++ {
		id := fmt.Sprintf("hot-stand-%03d", i)
		e := synthAppRuleEntry(t, id,
			fmt.Sprintf("Verify standing release gate %03d before publishing bundle", i),
			"", "", asOf,
			entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeGlobal}}, Ss: entry.ClaimStated, D: true},
			mainCoord)
		e.Pinned = true
		stFile.S.Entries[id] = e
	}
	for i := 0; i < 45; i++ {
		id := fmt.Sprintf("hot-item-%03d", i)
		key := entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeGlobal}}, Ss: entry.ClaimStated, D: true}
		coord := mainCoord
		exc := ""
		if i%3 == 0 {
			key = entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "proj-alpha"}}, Ss: entry.ClaimStated, D: true}
			coord = projCoord
			exc = "unless running read-only audit"
		}
		e := synthAppRuleEntry(t, id,
			fmt.Sprintf("Shard checkpoint %03d stores replication cursor metadata", i),
			"", exc, asOf, key, coord)
		e.Facet = entry.World
		e.Kind = entry.KindState
		e.Origin = entry.Behavior
		if i < 20 {
			e.Grain = entry.Class
			e.Members = []string{fmt.Sprintf("cold-mem-%03d", i)}
		}
		stFile.S.Entries[id] = e
	}

	if err := stFile.Save(); err != nil {
		stFile.Unlock()
		t.Fatal(err)
	}
	if err := stFile.Retier(asOf); err != nil {
		stFile.Unlock()
		t.Fatal(err)
	}
	stFile.Unlock()
	if err := stFile.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if !reopened.S.HasColdStore() {
		t.Fatal("expected cold store to be present after Retier")
	}

	var coldScans atomic.Int64
	var coldLookups atomic.Int64
	reopened.S.ColdScanHook = func() { coldScans.Add(1) }
	reopened.S.ColdLookupHook = func(string) { coldLookups.Add(1) }

	var foldCount atomic.Int64
	restoreHook := setTestFoldForWireHook(func() { foldCount.Add(1) })
	defer restoreHook()

	src := synthAppClaimsSource(reopened.S, []string{"proj-alpha", "proj-beta"}, nil, nil)
	placeIdx := BuildWirePlaceIndex(reopened.S.Exits.Projects, nil, nil, nil)
	baseParams := Params{
		Contribution:      "enkeep",
		Limit:             10,
		ResidentBytes:     ApplicabilityMaxResidentBytes,
		AsOfDay:           asOf,
		StandingProfile:   StandingProfileApplicability,
		UnifiedLine:       true,
		ClaimsSource:      src,
		WireApplicability: true,
		WireSource:        src,
		WirePlaceIndex:    placeIdx,
		WireBase: WireReadingBase{
			KnownProjects:  []string{"proj-alpha", "proj-beta"},
			MainSpaceNames: []string{"main"},
		},
	}

	// Page 1 warms the pool cache.
	p1, _, err := HubPageWith(reopened.S, nil, nil, baseParams)
	if err != nil {
		t.Fatalf("page 1 error: %v", err)
	}
	if len(p1.Entries) == 0 || !p1.HasMore || p1.After == "" {
		t.Fatalf("expected multi-page result on page 1, got entries=%d hasMore=%t after=%q", len(p1.Entries), p1.HasMore, p1.After)
	}

	// Reset counters after warmup and paginate pages 2 and 3.
	foldCount.Store(0)
	coldScans.Store(0)
	coldLookups.Store(0)

	p2Params := baseParams
	p2Params.After = p1.After
	p2, _, err := HubPageWith(reopened.S, nil, nil, p2Params)
	if err != nil {
		t.Fatalf("page 2 error: %v", err)
	}
	if len(p2.Entries) == 0 || !p2.HasMore || p2.After == "" {
		t.Fatalf("expected page 2 to have entries and HasMore, got entries=%d hasMore=%t", len(p2.Entries), p2.HasMore)
	}

	p3Params := baseParams
	p3Params.After = p2.After
	p3, _, err := HubPageWith(reopened.S, nil, nil, p3Params)
	if err != nil {
		t.Fatalf("page 3 error: %v", err)
	}
	if len(p3.Entries) == 0 {
		t.Fatalf("expected page 3 to have entries")
	}

	if gotFolds := foldCount.Load(); gotFolds != 0 {
		t.Fatalf("warm pages 2 & 3 triggered %d FoldForWire calls, want 0", gotFolds)
	}
	if gotScans := coldScans.Load(); gotScans != 0 {
		t.Fatalf("warm pages 2 & 3 triggered %d ColdScanHook calls, want 0", gotScans)
	}
	if gotLookups := coldLookups.Load(); gotLookups != 0 {
		t.Fatalf("warm pages 2 & 3 triggered %d ColdLookupHook calls, want 0", gotLookups)
	}

	// Verify warm pagination matches direct entryOfCompactUnifiedWithProfile output
	// byte-for-byte on every non-standing entry of pages 2 and 3.
	recallUOpts := recallUnifiedLineOptions(asOf, nil)
	recallUOpts.SuppressUnstatedTail = true
	nonStandingChecked := 0
	for _, ent := range append(slices.Clone(p2.Entries), p3.Entries...) {
		if ent.Standing {
			continue
		}
		raw := reopened.S.Entries[ent.ID]
		if raw == nil {
			continue
		}
		nonStandingChecked++
		direct, ok := entryOfCompactUnifiedWithProfile(reopened.S, compactItem{e: raw, rank: int32(ent.Rank)}, recallUOpts, src, true)
		if !ok {
			t.Fatalf("direct unified formatting dropped warm entry %s", ent.ID)
		}
		if ent.Text != direct.Text {
			t.Fatalf("entry %s warm text mismatch:\nwarm:   %q\ndirect: %q", ent.ID, ent.Text, direct.Text)
		}
		if !slices.Equal(ent.Subjects, direct.Subjects) {
			t.Fatalf("entry %s warm subjects mismatch: warm=%v direct=%v", ent.ID, ent.Subjects, direct.Subjects)
		}
	}
	if nonStandingChecked < 15 {
		t.Fatalf("expected warm pages 2 & 3 to exercise >=15 non-standing entries, got %d", nonStandingChecked)
	}

	// Verify concurrent warm pagination and cache clearing is race-free.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for step := 0; step < 5; step++ {
				if worker == 0 && step == 2 {
					ClearPagePoolCache()
				}
				pr, _, err := HubPageWith(reopened.S, nil, nil, p2Params)
				if err != nil {
					t.Errorf("concurrent HubPageWith error: %v", err)
					return
				}
				if len(pr.Entries) != len(p2.Entries) {
					t.Errorf("concurrent page 2 len=%d, want %d", len(pr.Entries), len(p2.Entries))
					return
				}
				for i := range pr.Entries {
					if pr.Entries[i].ID != p2.Entries[i].ID || pr.Entries[i].Text != p2.Entries[i].Text {
						t.Errorf("concurrent page 2 entry[%d] mismatch", i)
						return
					}
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestStandingEntriesWith_ParityAndNoFullPoolBuild(t *testing.T) {
	ClearPagePoolCache()
	const asOf = "2026-12-12"

	st := &store.State{
		Entries:    map[string]*entry.Entry{},
		ActiveDays: []string{"2026-12-10", asOf},
		Exits: &entry.Exits{
			Projects: []entry.KBProject{{ID: "proj-alpha", Name: "Alpha"}},
		},
	}
	mainCoord := entry.ClaimCoord{S: entry.SrcAssistant, RK: "chats", Cls: string(entry.SessionDirectHuman), Ro: "user"}
	for i := 0; i < 80; i++ {
		id := fmt.Sprintf("se-entry-%03d", i)
		e := synthAppRuleEntry(t, id,
			fmt.Sprintf("Inspect replication offset %03d before failover", i),
			"", "", asOf,
			entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeGlobal}}, Ss: entry.ClaimStated, D: true},
			mainCoord)
		if i < 4 {
			e.Pinned = true
		}
		st.Entries[id] = e
	}
	extras := []Extra{{
		LedgerItems: []entry.ResidentLedgerItem{{
			ID:             "lr-stand-1",
			Kind:           entry.LedgerKindRule,
			Scope:          "global",
			Polarity:       "act",
			Text:           "Always verify release digest before promotion",
			CompactText:    "Always verify release digest before promotion",
			Status:         entry.LedgerStatusHard,
			Origin:         "user_authored",
			ConfirmedBy:    "user",
			HardReason:     "user_confirmed",
			EvidenceCount:  3,
			CoveredIDs:     []string{"se-entry-000"},
			LastEvidenceAt: asOf,
			UserEdited:     true,
		}},
	}}
	src := synthAppClaimsSource(st, []string{"proj-alpha"}, nil, nil)
	params := Params{
		Contribution:      "enkeep",
		Limit:             MaxLimit,
		ResidentBytes:     ApplicabilityMaxResidentBytes,
		AsOfDay:           asOf,
		StandingProfile:   StandingProfileApplicability,
		UnifiedLine:       true,
		ClaimsSource:      src,
		WireApplicability: true,
		WireSource:        src,
		WireBase: WireReadingBase{
			KnownProjects:  []string{"proj-alpha"},
			MainSpaceNames: []string{"main"},
		},
	}

	beforeBaseBuilds := poolBaseBuilds.Load()
	gotStanding, err := StandingEntriesWith(st, nil, extras, params)
	if err != nil {
		t.Fatalf("StandingEntriesWith error: %v", err)
	}
	afterBaseBuilds := poolBaseBuilds.Load()
	if afterBaseBuilds != beforeBaseBuilds {
		t.Fatalf("StandingEntriesWith triggered poolBaseBuilds delta=%d, want 0", afterBaseBuilds-beforeBaseBuilds)
	}

	pageRes, _, err := PageWith(st, nil, extras, params)
	if err != nil {
		t.Fatalf("PageWith error: %v", err)
	}
	var wantStanding []Entry
	for _, e := range pageRes.Entries {
		if e.Standing {
			wantStanding = append(wantStanding, e)
		}
	}
	if len(gotStanding) == 0 || len(gotStanding) != len(wantStanding) {
		t.Fatalf("standing count mismatch: got=%d want=%d", len(gotStanding), len(wantStanding))
	}
	for i := range wantStanding {
		if gotStanding[i].ID != wantStanding[i].ID ||
			gotStanding[i].Text != wantStanding[i].Text ||
			gotStanding[i].Rank != wantStanding[i].Rank ||
			gotStanding[i].Standing != wantStanding[i].Standing ||
			!slices.Equal(gotStanding[i].Subjects, wantStanding[i].Subjects) {
			t.Fatalf("standing[%d] mismatch:\ngot:  %+v\nwant: %+v", i, gotStanding[i], wantStanding[i])
		}
	}
}
