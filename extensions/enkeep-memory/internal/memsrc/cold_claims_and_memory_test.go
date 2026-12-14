package memsrc

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"unsafe"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func buildSyntheticTieredClaimsState(t *testing.T) (dir string, asOf string, corrLog []settle.ApplicabilityLogEvent) {
	t.Helper()
	dir = t.TempDir()
	asOf = "2026-12-14"
	const oldDay = "2026-08-05"

	makeLeaf := func(id string, status entry.Status, day, project, text string, withClaims bool) *entry.Entry {
		ev := []entry.Evidence{{
			Source:       entry.SrcAssistant,
			Ref:          "chats/" + id,
			Day:          day,
			N:            1,
			Workspace:    project,
			Who:          entry.WhoSelf,
			Role:         "user",
			SessionClass: entry.SessionDirectHuman,
			Authority:    entry.AuthDirectSelfStatement,
		}}
		e := &entry.Entry{
			ID: id, Facet: entry.Workflow, Kind: entry.KindRule, Grain: entry.Action,
			Status: status, Origin: entry.Behavior, Text: text,
			First: day, Last: day, Count: 2, Evidence: ev,
		}
		if project != "" {
			e.Scopes = []entry.Scope{{Kind: entry.ScopeProject, Name: project}}
		}
		if withClaims {
			c := entry.NewClaims()
			var sc []entry.ClaimScope
			ss := entry.ClaimDefaulted
			if project != "" {
				sc = []entry.ClaimScope{{K: entry.ScopeProject, N: project}}
				ss = entry.ClaimStated
			}
			obs, err := entry.NewClaimObs(
				entry.ClaimKey{Sc: sc, Ss: ss, D: project != ""},
				"", "", "chats/"+id, day, false,
				[]entry.ClaimCoord{{S: entry.SrcAssistant, Ws: project, Cls: string(entry.SessionDirectHuman), Au: string(entry.AuthDirectSelfStatement), Ro: "user"}},
			)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := c.Observe(obs); err != nil {
				t.Fatal(err)
			}
			c.SetSeen(ev)
			e.Claims = c
		}
		return e
	}

	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Lock()
	st.S.ActiveDays = []string{oldDay, asOf}
	st.S.Exits = &entry.Exits{
		Projects: []entry.KBProject{
			{ID: "proj-maple", Name: "project-maple"},
			{ID: "proj-cedar", Name: "project-cedar"},
			{ID: "proj-birch", Name: "project-birch"},
		},
	}

	// Cold leaves covering persisted claims, legacy freeze, fallback refused date,
	// time-bounded window, merge chain, nested cold container, dead causes, and hot pointer.
	leafClaims := makeLeaf("synth-cc-leaf-claims", entry.Dormant, oldDay, "project-maple", "Synthetic maple cold claim leaf", true)
	leafLegacy := makeLeaf("synth-cc-leaf-legacy", entry.Dormant, oldDay, "project-cedar", "Synthetic cedar legacy cold leaf", false)
	leafLegacy.MemoryClass = entry.ClassCoreProfile
	leafFallback := makeLeaf("synth-cc-leaf-fb", entry.Dormant, oldDay, "project-birch", "Synthetic birch fallback leaf", false)
	leafFallback.Vt = &entry.ValidTime{F: "1998-05-01", T: "2026-12-31"}
	leafTime := makeLeaf("synth-cc-leaf-time", entry.Dormant, oldDay, "project-maple", "Synthetic time bounded leaf", false)
	leafTime.Vt = &entry.ValidTime{F: "2026-08-01", T: "2026-12-20"}

	hotNestedLeaf := makeLeaf("synth-cc-hot-nested", entry.Stable, asOf, "project-cedar", "Synthetic hot leaf inside cold container", true)
	coldNested := &entry.Entry{
		ID: "synth-cc-cold-nested", Facet: entry.Workflow, Kind: entry.KindRule, Grain: entry.Class,
		Status: entry.Dormant, Origin: entry.Behavior, Text: "Synthetic nested cold container",
		Members: []string{leafLegacy.ID, hotNestedLeaf.ID}, First: oldDay, Last: oldDay, Count: 2,
	}
	coldMerged := &entry.Entry{
		ID: "synth-cc-cold-merged", Facet: entry.Workflow, Kind: entry.KindRule, Grain: entry.Action,
		Status: entry.Retired, MergedInto: leafClaims.ID, Text: "Synthetic merged cold leaf",
		First: oldDay, Last: oldDay, Count: 1,
	}
	coldDeadRejected := &entry.Entry{
		ID: "synth-cc-cold-dead", Facet: entry.Workflow, Kind: entry.KindRule, Grain: entry.Action,
		Status: entry.Retired, Deleted: true,
		Verdicts: []entry.Verdict{{Mark: "wrong", By: "user", At: oldDay}},
		Text:     "Synthetic rejected cold leaf", First: oldDay, Last: oldDay, Count: 1,
	}

	// Hot containers.
	cRich := &entry.Entry{
		ID: "synth-cc-container-rich", Facet: entry.Workflow, Kind: entry.KindRule, Grain: entry.Class,
		Status: entry.Stable, Origin: entry.Behavior, Text: "Synthetic rich container rule",
		Members: []string{leafClaims.ID, coldNested.ID, leafFallback.ID, coldMerged.ID, "synth-cc-dangling"},
		First:   oldDay, Last: asOf, Count: 4, Pinned: true,
	}
	cTime := &entry.Entry{
		ID: "synth-cc-container-time", Facet: entry.Workflow, Kind: entry.KindRule, Grain: entry.Class,
		Status: entry.Stable, Origin: entry.Behavior, Text: "Synthetic time bounded container rule",
		Members: []string{leafTime.ID}, First: oldDay, Last: asOf, Count: 2,
	}
	cDeadOnly := &entry.Entry{
		ID: "synth-cc-container-dead", Facet: entry.Workflow, Kind: entry.KindRule, Grain: entry.Class,
		Status: entry.Stable, Origin: entry.Behavior, Text: "Synthetic container with rejected member",
		Members: []string{coldDeadRejected.ID}, First: oldDay, Last: asOf, Count: 2,
	}
	cEmptyDangling := &entry.Entry{
		ID: "synth-cc-container-empty", Facet: entry.Workflow, Kind: entry.KindRule, Grain: entry.Class,
		Status: entry.Stable, Origin: entry.Behavior, Text: "Synthetic container with only dangling ref",
		Members: []string{"synth-cc-nonexistent"}, First: asOf, Last: asOf, Count: 2,
	}

	for _, e := range []*entry.Entry{
		leafClaims, leafLegacy, leafFallback, leafTime,
		hotNestedLeaf, coldNested, coldMerged, coldDeadRejected,
		cRich, cTime, cDeadOnly, cEmptyDangling,
	} {
		st.S.Entries[e.ID] = e
	}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	if err := st.Retier(asOf); err != nil {
		t.Fatal(err)
	}
	st.Unlock()
	_ = st.Close()

	// Read-time applicability correction added AFTER retiering targeting a cold leaf.
	corrLog = []settle.ApplicabilityLogEvent{
		settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
			At:        "2026-12-10T00:00:00Z",
			Type:      settle.ApplicabilityNotHere,
			Group:     leafClaims.ID,
			Dimension: settle.CorrectionDimensionPlace,
			Place:     &settle.Place{System: settle.SystemPersona, Project: "project-birch"},
			By:        settle.ApplicabilityByUser,
			Basis:     settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: entry.SrcAssistant, Ref: "chats/synth-corr-1", Day: "2026-12-10", N: 1},
		}),
	}
	return dir, asOf, corrLog
}

func TestColdClaimsOnlineZeroColdIOAndByteForByteParity(t *testing.T) {
	t.Cleanup(ClearPagePoolCache)
	dir, asOf, corrLog := buildSyntheticTieredClaimsState(t)

	// Open two independent hot-only handles:
	// - readyStore has MemberSummary.ColdClaimsVersion == 1 (zero cold I/O path);
	// - legacyStore strips ColdClaimsVersion to 0 (reads cold/*.seg directly).
	readyStore, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = readyStore.Close() }()

	legacyStore, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = legacyStore.Close() }()
	for _, e := range legacyStore.S.Entries {
		if e != nil {
			e.InvalidateColdClaimsSummary()
		}
	}

	var readyScans, readyLookups atomic.Int64
	readyStore.S.ColdScanHook = func() { readyScans.Add(1) }
	readyStore.S.ColdLookupHook = func(string) { readyLookups.Add(1) }

	var legacyScans, legacyLookups atomic.Int64
	legacyStore.S.ColdScanHook = func() { legacyScans.Add(1) }
	legacyStore.S.ColdLookupHook = func(string) { legacyLookups.Add(1) }

	corrIdx := settle.NewApplicabilityCorrectionIndex(corrLog)
	known := settle.KnownProjectsFromKB(readyStore.S.Exits.Projects)
	knownSet := settle.BindKnownProjectSet(known)
	placeIdx := BuildWirePlaceIndex(readyStore.S.Exits.Projects, nil, nil, nil)

	makeSrc := func(st *store.State) *exitline.ClaimsSource {
		return &exitline.ClaimsSource{
			Mode:              exitline.ClaimsReadOn,
			Lookup:            store.EntryLookup(st),
			HotLookup:         store.HotEntryLookup(st),
			LookupUncached:    true,
			Corrections:       corrLog,
			CorrectionIndex:   corrIdx,
			CorrectionsLoaded: true,
			GroupOf:           settle.DefaultCorrectionGroupID,
			KnownProjects:     known,
			KnownProjectSet:   knownSet,
		}
	}
	readySrc := makeSrc(readyStore.S)
	legacySrc := makeSrc(legacyStore.S)

	// 1. Compare ResolvedReading, FoldForWire, ClaimsEffectiveValidTime (SettleV2),
	// and unified FormatLine for every hot container.
	containerIDs := []string{
		"synth-cc-container-rich",
		"synth-cc-container-time",
		"synth-cc-container-dead",
		"synth-cc-container-empty",
	}
	uOpts := recallUnifiedLineOptions(asOf, nil)
	for _, cid := range containerIDs {
		re := readyStore.S.Entries[cid]
		le := legacyStore.S.Entries[cid]
		if re == nil || le == nil {
			t.Fatalf("missing container %s", cid)
		}
		rrReady := exitline.ReadingFromEntriesResolved(readySrc, cid, []*entry.Entry{re}, settle.ClaimsContext{})
		rrLegacy := exitline.ReadingFromEntriesResolved(legacySrc, cid, []*entry.Entry{le}, settle.ClaimsContext{})

		rb, _ := json.Marshal(rrReady)
		lb, _ := json.Marshal(rrLegacy)
		if !bytes.Equal(rb, lb) {
			t.Fatalf("ResolvedReading mismatch for %s:\nready:  %s\nlegacy: %s", cid, rb, lb)
		}

		fwReady := settle.FoldForWire(rrReady.Reading, rrReady.Corrections, asOf, true)
		fwLegacy := settle.FoldForWire(rrLegacy.Reading, rrLegacy.Corrections, asOf, true)
		fwbReady, _ := json.Marshal(fwReady)
		fwbLegacy, _ := json.Marshal(fwLegacy)
		if !bytes.Equal(fwbReady, fwbLegacy) {
			t.Fatalf("FoldForWire mismatch for %s:\nready:  %s\nlegacy: %s", cid, fwbReady, fwbLegacy)
		}

		vtR, expR, nyR := settle.ClaimsEffectiveValidTime(rrReady.Reading, rrReady.Corrections, asOf)
		vtL, expL, nyL := settle.ClaimsEffectiveValidTime(rrLegacy.Reading, rrLegacy.Corrections, asOf)
		if !reflect.DeepEqual(vtR, vtL) || expR != expL || nyR != nyL {
			t.Fatalf("ClaimsEffectiveValidTime mismatch for %s: ready=(%+v,%v,%v) legacy=(%+v,%v,%v)", cid, vtR, expR, nyR, vtL, expL, nyL)
		}

		lineReady := exitline.FormatLine(entryToExitItemWithResolvedReading(re, "", "", exitline.Identity{}, rrReady), uOpts)
		lineLegacy := exitline.FormatLine(entryToExitItemWithResolvedReading(le, "", "", exitline.Identity{}, rrLegacy), uOpts)
		if lineReady.Text != lineLegacy.Text || lineReady.Dropped != lineLegacy.Dropped || lineReady.DropReason != lineLegacy.DropReason {
			t.Fatalf("unifiedLine mismatch for %s:\nready:  %+v\nlegacy: %+v", cid, lineReady, lineLegacy)
		}
	}

	// 2. ContractTopEntriesWithHotLookup must prune cold-descendant hot leaf with 0 cold I/O.
	richEnt := readyStore.S.Entries["synth-cc-container-rich"]
	nestedHotEnt := readyStore.S.Entries["synth-cc-hot-nested"]
	contractedReady := settle.ContractTopEntriesWithHotLookup([]*entry.Entry{richEnt, nestedHotEnt}, readySrc.Lookup, readySrc.HotLookup)
	contractedLegacy := settle.ContractTopEntriesWithHotLookup([]*entry.Entry{legacyStore.S.Entries["synth-cc-container-rich"], legacyStore.S.Entries["synth-cc-hot-nested"]}, legacySrc.Lookup, legacySrc.HotLookup)
	if len(contractedReady) != 1 || len(contractedLegacy) != 1 || contractedReady[0].ID != contractedLegacy[0].ID {
		t.Fatalf("ContractTopEntries mismatch: ready=%d legacy=%d", len(contractedReady), len(contractedLegacy))
	}

	// 3. Full HubPageWith parity + strict zero-cold-IO assertion on readyStore!
	runFullPage := func(st *store.State, src *exitline.ClaimsSource) []byte {
		ClearPagePoolCache()
		res, counts, err := HubPageWith(st, nil, nil, Params{
			Limit:             100,
			ResidentBytes:     30720,
			AsOfDay:           asOf,
			StandingProfile:   StandingProfileApplicability,
			UnifiedLine:       true,
			ClaimsSource:      src,
			WireApplicability: true,
			WireHubReincluded: true,
			WirePlaceIndex:    placeIdx,
			WireBase:          WireReadingBase{KnownProjects: known, KnownProjectSet: knownSet},
			WireSource:        src,
		})
		if err != nil {
			t.Fatalf("HubPageWith: %v", err)
		}
		if len(res.Entries) == 0 || counts.Entries == 0 {
			t.Fatalf("expected non-empty HubPageWith result, got entries=%d counts=%+v", len(res.Entries), counts)
		}
		b, err := json.Marshal(res)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	readyJSON := runFullPage(readyStore.S, readySrc)
	legacyJSON := runFullPage(legacyStore.S, legacySrc)

	if !bytes.Equal(readyJSON, legacyJSON) {
		t.Fatalf("HubPageWith JSON mismatch between ColdClaims summary and cold-segment read:\nready:  %s\nlegacy: %s", readyJSON, legacyJSON)
	}
	if readyScans.Load() != 0 || readyLookups.Load() != 0 {
		t.Fatalf("pre-aggregated online cold build must perform 0 cold segment I/O, got ColdScanHook=%d ColdLookupHook=%d", readyScans.Load(), readyLookups.Load())
	}
	if legacyScans.Load() == 0 || legacyLookups.Load() == 0 {
		t.Fatalf("expected legacy ColdClaimsVersion==0 fallback to read cold segments, got scans=%d lookups=%d", legacyScans.Load(), legacyLookups.Load())
	}
}

func TestWireOffShadowTrimsResolvedInputAndSingleItemFormatParity(t *testing.T) {
	t.Cleanup(ClearPagePoolCache)
	const asOf = "2026-12-14"

	ev := []entry.Evidence{{
		Source:       entry.SrcAssistant,
		Ref:          "chats/synth-shadow-trim",
		Day:          "2026-12-01",
		Workspace:    "project-maple",
		Who:          entry.WhoSelf,
		Role:         "user",
		SessionClass: entry.SessionDirectHuman,
		Authority:    entry.AuthDirectSelfStatement,
		Quote:        "Synthetic long quote kept on evidence",
	}}
	e := &entry.Entry{
		ID: "synth-shadow-trim-1", Facet: entry.Workflow, Kind: entry.KindRule, Grain: entry.Action,
		Status: entry.Stable, Origin: entry.Behavior,
		Text:   "Always validate synthetic teapot pressure gauges",
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "project-maple"}},
		First:  "2026-12-01", Last: asOf, Count: 2, Evidence: ev,
	}

	// 1. Verify ReadingFromEntriesResolved trims heavy Input fields under shadow AND off modes.
	for _, mode := range []string{exitline.ClaimsReadShadow, exitline.ClaimsReadOff} {
		src := &exitline.ClaimsSource{
			Mode:           mode,
			KnownProjects:  []string{"project-maple"},
			MainSpaceNames: []string{"main"},
		}
		rr := exitline.ReadingFromEntriesResolved(src, e.ID, []*entry.Entry{e}, settle.ClaimsContext{
			KnownProjects:  []string{"project-maple"},
			MainSpaceNames: []string{"main"},
		})
		if len(rr.Reading.Groups) == 0 {
			t.Fatalf("mode %s: expected at least one group", mode)
		}
		for i, g := range rr.Reading.Groups {
			if g.Input.Evidence != nil || g.Input.Scopes != nil || g.Input.KnownProjects != nil || g.Input.Corrections != nil {
				t.Fatalf("mode %s group %d retained untrimmed Input fields: %+v", mode, i, g.Input)
			}
		}
	}

	// 2. Verify single-item FormatLine fast path is 100% identical to FormatLines([]Item{it}, opts)[0].
	opts := recallUnifiedLineOptions(asOf, nil)
	rrRich := exitline.ReadingFromEntriesResolved(&exitline.ClaimsSource{Mode: exitline.ClaimsReadShadow}, e.ID, []*entry.Entry{e}, settle.ClaimsContext{})
	cases := []exitline.Item{
		{ID: "synth-empty", Body: "   "},
		{
			ID: "synth-rich-item", Lane: "rule", Prefix: "[契]",
			Body:           "Always close synthetic valves before reboot",
			Situation:      "during nightly maintenance",
			Exception:      "unless emergency bypass is active",
			SideBySideNote: "prefer reversible path when uncertain",
			Poles:          []exitline.Pole{{Context: "draft mode", Choice: "log only"}, {Context: "draft mode", Choice: "log only"}, {Context: "release mode", Choice: "block"}},
			Reading:        &rrRich.Reading,
		},
	}
	for _, it := range cases {
		got := exitline.FormatLine(it, opts)
		wantSlice, _ := exitline.FormatLines([]exitline.Item{it}, opts)
		if len(wantSlice) != 1 || !reflect.DeepEqual(got, wantSlice[0]) {
			t.Fatalf("FormatLine fast-path mismatch for %s:\ngot:  %+v\nwant: %+v", it.ID, got, wantSlice)
		}
	}

	// 3. Verify extractRecallProjectSubjects deduplicates repeated projects across groups preserving order.
	dupReading := &settle.ClaimsReading{
		Groups: []settle.ClaimGroupReading{
			{App: settle.Applicability{Place: settle.PlaceApplicability{Value: settle.TriLimited, LimitedTo: []settle.Place{{Project: "project-maple"}, {Project: "project-cedar"}}}}},
			{App: settle.Applicability{Place: settle.PlaceApplicability{Value: settle.TriLimited, LimitedTo: []settle.Place{{Project: "project-maple"}, {Project: "project-birch"}, {Project: "project-cedar"}}}}},
		},
	}
	bare, scoped := extractRecallProjectSubjects(dupReading)
	wantBare := []string{"project-maple", "project-cedar", "project-birch"}
	if !slices.Equal(bare, wantBare) {
		t.Fatalf("extractRecallProjectSubjects bare = %v, want %v", bare, wantBare)
	}
	if len(scoped) != 3 {
		t.Fatalf("extractRecallProjectSubjects scoped = %v, want 3 unique scoped entries", scoped)
	}

	// 4. Verify applicability / shadow / wire=off (wireOpts == nil) produces compact interned unifiedRecallMeta
	// and byte-identical JSON to uncached per-entry formatting.
	st := &store.State{
		Entries: map[string]*entry.Entry{},
		Exits:   &entry.Exits{Projects: []entry.KBProject{{ID: "proj-maple", Name: "project-maple"}}},
	}
	e2 := *e
	e2.ID = "synth-shadow-trim-2"
	e2.Text = "Always log synthetic pressure readings"
	st.Entries[e.ID] = e
	st.Entries[e2.ID] = &e2

	shadowSrc := &exitline.ClaimsSource{
		Mode:           exitline.ClaimsReadShadow,
		Lookup:         store.EntryLookup(st),
		HotLookup:      store.HotEntryLookup(st),
		KnownProjects:  []string{"project-maple"},
		MainSpaceNames: []string{"main"},
	}
	items := []compactItem{
		{e: e, flags: compactActive},
		{e: &e2, flags: compactActive},
	}
	gotWire, gotMeta := buildWireAndUnifiedRecallState(st, nil, items, len(items), nil, nil, true, opts, shadowSrc, true)
	if gotWire != nil || gotMeta == nil {
		t.Fatalf("wire=off expected nil wireState and non-nil unifiedMeta, got wire=%v meta=%v", gotWire, gotMeta)
	}
	if len(gotMeta.projSets) != 1 {
		t.Fatalf("expected repeated project sets to intern to 1 shared slice, got %d", len(gotMeta.projSets))
	}
	if len(gotMeta.suffixes) > 1 {
		t.Fatalf("expected identical citation/condition suffixes to intern to <=1 string, got %d (%v)", len(gotMeta.suffixes), gotMeta.suffixes)
	}
	for i, ci := range items {
		entCached, okCached := entryOfCompactUnifiedFromMetaAt(st, ci, i, gotMeta)
		entDirect, okDirect := entryOfCompactUnifiedWithProfile(st, ci, opts, shadowSrc, true)
		if okCached != okDirect {
			t.Fatalf("item %d ok mismatch: cached=%v direct=%v", i, okCached, okDirect)
		}
		bc, _ := json.Marshal(entCached)
		bd, _ := json.Marshal(entDirect)
		if !bytes.Equal(bc, bd) {
			t.Fatalf("wire=off shadow JSON mismatch for %s:\ncached: %s\ndirect: %s", ci.id(), bc, bd)
		}
	}
}

func TestCompactWirePoolStatePaletteAndStringInterning(t *testing.T) {
	intern := newWirePoolInterner()
	w1 := &settle.WireWhere{
		Mode:   settle.WireModeLimited,
		Places: []settle.WirePlace{{Kind: settle.WirePlaceProject, ID: string([]byte("proj-maple")), Name: string([]byte("Maple Lab"))}},
	}
	w2 := &settle.WireWhere{
		Mode:   settle.WireModeLimited,
		Places: []settle.WirePlace{{Kind: settle.WirePlaceProject, ID: string([]byte("proj-maple")), Name: string([]byte("Maple Lab"))}},
	}
	w3 := &settle.WireWhere{
		Mode:   settle.WireModeLimited,
		Places: []settle.WirePlace{{Kind: settle.WirePlaceProject, ID: string([]byte("proj-maple")), Name: string([]byte("Maple Lab"))}, {Kind: settle.WirePlaceProject, ID: string([]byte("proj-cedar")), Name: string([]byte("Cedar Lab"))}},
	}
	iw1 := intern.internWhere(w1)
	iw2 := intern.internWhere(w2)
	iw3 := intern.internWhere(w3)
	if iw1 != iw2 {
		t.Fatalf("expected identical WireWhere to share pointer: %p vs %p", iw1, iw2)
	}
	if unsafe.StringData(iw1.Places[0].ID) != unsafe.StringData(iw3.Places[0].ID) {
		t.Fatal("expected repeated WirePlace.ID strings across distinct WireWhere blocks to share backing bytes")
	}

	ws := newWirePoolState([]compactItem{{e: &entry.Entry{ID: "synth-base-1"}}, {e: &entry.Entry{ID: "synth-base-2"}}}, 2)
	t1 := intern.internTriple(ws, wirePoolAttached{where: iw1, who: wireWhoUnstated, when: wireWhenUnstated})
	t2 := intern.internTriple(ws, wirePoolAttached{where: iw2, who: wireWhoUnstated, when: wireWhenUnstated})
	if t1 != t2 || len(ws.palette) != 1 {
		t.Fatalf("expected identical triples to share palette index 1, got t1=%d t2=%d palette=%d", t1, t2, len(ws.palette))
	}
	ws.setCode(0, "synth-base-1", t1)
	ws.setCode(1, "synth-base-2", wireTripleNoSend)
	ws.setCode(-1, "synth-stand-1", t1)
	ws.finish()

	ent0, keep0 := applyWirePoolStateAt(Entry{ID: "synth-base-1", Text: "x", Status: "active"}, ws, 0, true)
	ent0ByID, keep0ByID := applyWirePoolState(Entry{ID: "synth-base-1", Text: "x", Status: "active"}, ws, true)
	if !keep0 || !keep0ByID || !reflect.DeepEqual(ent0, ent0ByID) {
		t.Fatalf("indexed vs by-ID apply mismatch: %+v vs %+v", ent0, ent0ByID)
	}
	if _, keep1 := applyWirePoolStateAt(Entry{ID: "synth-base-2", Text: "y", Status: "active"}, ws, 1, true); keep1 {
		t.Fatal("expected wireTripleNoSend base slot to be suppressed")
	}
	if !ws.isNoSend("synth-base-2") || !ws.isNoSendAt(1, "synth-base-2") {
		t.Fatal("expected isNoSend / isNoSendAt to report true for wireTripleNoSend slot")
	}
	if _, keepS := applyWirePoolState(Entry{ID: "synth-stand-1", Text: "s", Status: "active"}, ws, true); !keepS {
		t.Fatal("expected standing item to remain attached")
	}
}
