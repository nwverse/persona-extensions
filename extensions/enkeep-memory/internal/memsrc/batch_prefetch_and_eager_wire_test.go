package memsrc

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"runtime"
	"sync"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func TestPrefetchPageWindowBatchCommit_ParityRaceAndDupPropagation(t *testing.T) {
	// Intentionally does not call t.Parallel() because it ensures GOMAXPROCS >= 2.
	prevProcs := runtime.GOMAXPROCS(max(4, runtime.GOMAXPROCS(0)))
	defer runtime.GOMAXPROCS(prevProcs)

	const asOf = "2026-12-14"
	st, src, placeIdx, known, kpSet := makeSynthStandingState(t, 24)

	buildItems := func() []compactItem {
		out := make([]compactItem, 0, 28)
		for i := 0; i < 24; i++ {
			id := fmt.Sprintf("synth-stand-%02d", i)
			out = append(out, compactItem{e: st.Entries[id], rank: int32(900 - i), flags: compactActive})
		}
		// Add duplicate slots whose dupFirst (indices 2, 5, 11) are pending inside the same page window.
		out = append(out,
			compactItem{e: st.Entries["synth-stand-02"], rank: 500, flags: compactActive},
			compactItem{e: st.Entries["synth-stand-05"], rank: 499, flags: compactActive},
			compactItem{e: st.Entries["synth-stand-11"], rank: 498, flags: compactActive},
		)
		return out
	}

	makeOpts := func(rc *exitline.ClaimsReadCache) (WireFoldOptions, exitline.Options, *exitline.ClaimsSource) {
		srcCopy := *src
		srcCopy.ReadCache = rc
		wireOpts := WireFoldOptions{
			Now:           asOf,
			HubReincluded: true,
			Base:          WireReadingBase{KnownProjects: known, KnownProjectSet: kpSet},
			Source:        &srcCopy,
			UnifiedLine:   true,
			PlaceIndex:    placeIdx,
		}
		uOpts := exitline.Options{
			Now:           asOf,
			HubReincluded: true,
			MaxBytes:      MaxText,
			ReadCache:     rc,
		}
		return wireOpts, uOpts, &srcCopy
	}

	// 1. Serial baseline: resolve every slot sequentially via resolveSlot.
	serialItems := buildItems()
	serialWireOpts, serialUOpts, serialSrc := makeOpts(exitline.NewContainerClaimsReadCache(128))
	wsSerial, metaSerial := buildWireAndUnifiedRecallStateWithOptions(st, nil, serialItems, len(serialItems), nil, &serialWireOpts, true, serialUOpts, serialSrc, true, false)
	if wsSerial.lazy == nil {
		t.Fatal("expected lazy fusedRecallLazy for hot-ready items")
	}
	for i := range serialItems {
		wsSerial.lazy.resolveSlot(i, nil)
	}

	// 2. Batch lock-free prefetch + single-lock commit.
	batchItems := buildItems()
	batchWireOpts, batchUOpts, batchSrc := makeOpts(exitline.NewContainerClaimsReadCache(128))
	wsBatch, metaBatch := buildWireAndUnifiedRecallStateWithOptions(st, nil, batchItems, len(batchItems), nil, &batchWireOpts, true, batchUOpts, batchSrc, true, true)
	if wsBatch.lazy == nil {
		t.Fatal("expected lazy fusedRecallLazy for batch test")
	}
	pageCache := exitline.NewContainerClaimsReadCache(128)
	wsBatch.lazy.prefetchPageWindow(context.Background(), 0, len(batchItems), nil, len(batchItems), func() *exitline.ClaimsReadCache {
		return pageCache
	})

	// Verify all slots (including duplicate followups) are resolved with zero pending remaining.
	for i := range batchItems {
		if wsBatch.lazy.isSlotPending(i) {
			t.Fatalf("slot %d still pending after prefetchPageWindow", i)
		}
	}

	// Compare per-slot wire JSON, unified entry view, and WireAudit byte-for-byte.
	for i, ci := range batchItems {
		sApplied, sKeep := applyWirePoolStateAt(Entry{ID: ci.id(), Text: ci.id(), Status: "active"}, wsSerial, i, true)
		bApplied, bKeep := applyWirePoolStateAt(Entry{ID: ci.id(), Text: ci.id(), Status: "active"}, wsBatch, i, true)
		if sKeep != bKeep {
			t.Fatalf("slot %d (%s) keep mismatch: batch=%v serial=%v", i, ci.id(), bKeep, sKeep)
		}
		sb, err := json.Marshal(sApplied)
		if err != nil {
			t.Fatal(err)
		}
		bb, err := json.Marshal(bApplied)
		if err != nil {
			t.Fatal(err)
		}
		if string(sb) != string(bb) {
			t.Fatalf("slot %d (%s) wire attach mismatch:\nbatch:  %s\nserial: %s", i, ci.id(), bb, sb)
		}
		sEntry, sOK := entryOfCompactUnifiedFromMetaAt(st, serialItems[i], i, metaSerial)
		bEntry, bOK := entryOfCompactUnifiedFromMetaAt(st, batchItems[i], i, metaBatch)
		if sOK != bOK {
			t.Fatalf("slot %d (%s) unified ok mismatch: batch=%v serial=%v", i, ci.id(), bOK, sOK)
		}
		sEJ, err := json.Marshal(sEntry)
		if err != nil {
			t.Fatal(err)
		}
		bEJ, err := json.Marshal(bEntry)
		if err != nil {
			t.Fatal(err)
		}
		if string(sEJ) != string(bEJ) {
			t.Fatalf("slot %d (%s) unified entry mismatch:\nbatch:  %s\nserial: %s", i, ci.id(), bEJ, sEJ)
		}
	}
	if !reflect.DeepEqual(wsBatch.cloneAudit(), wsSerial.cloneAudit()) {
		t.Fatalf("WireAudit mismatch:\nbatch:  %+v\nserial: %+v", wsBatch.cloneAudit(), wsSerial.cloneAudit())
	}

	// 3. Concurrent race: prefetchPageWindow racing with resolveSlot and resolveWireOnly.
	raceItems := buildItems()
	raceWireOpts, raceUOpts, raceSrc := makeOpts(exitline.NewContainerClaimsReadCache(128))
	wsRace, metaRace := buildWireAndUnifiedRecallStateWithOptions(st, nil, raceItems, len(raceItems), nil, &raceWireOpts, true, raceUOpts, raceSrc, true, true)
	racePageCache := exitline.NewContainerClaimsReadCache(128)
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		wsRace.lazy.prefetchPageWindow(context.Background(), 0, len(raceItems), nil, len(raceItems), func() *exitline.ClaimsReadCache {
			return racePageCache
		})
	}()
	go func() {
		defer wg.Done()
		for i := len(raceItems) - 1; i >= 0; i -= 2 {
			wsRace.lazy.resolveSlot(i, racePageCache)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < len(raceItems); i += 3 {
			wsRace.lazy.resolveWireOnly(i, racePageCache)
		}
	}()
	wg.Wait()
	for i := range raceItems {
		wsRace.lazy.resolveSlot(i, nil)
	}
	if !reflect.DeepEqual(wsRace.cloneAudit(), wsSerial.cloneAudit()) {
		t.Fatalf("raced WireAudit mismatch:\nrace:   %+v\nserial: %+v", wsRace.cloneAudit(), wsSerial.cloneAudit())
	}
	for i, ci := range raceItems {
		sEntry, _ := entryOfCompactUnifiedFromMetaAt(st, serialItems[i], i, metaSerial)
		rEntry, _ := entryOfCompactUnifiedFromMetaAt(st, raceItems[i], i, metaRace)
		if !reflect.DeepEqual(rEntry, sEntry) {
			t.Fatalf("raced slot %d (%s) unified entry mismatch", i, ci.id())
		}
	}
}

func TestPrefetchPageWindowBatchCommit_WorkerPanicPropagatesNoDeadlock(t *testing.T) {
	prevProcs := runtime.GOMAXPROCS(max(4, runtime.GOMAXPROCS(0)))
	defer runtime.GOMAXPROCS(prevProcs)

	const asOf = "2026-12-14"
	const sentinel = "synthetic batch worker panic"
	st, src, placeIdx, known, kpSet := makeSynthStandingState(t, 12)
	baseItems := make([]compactItem, 12)
	for i := range baseItems {
		id := fmt.Sprintf("synth-stand-%02d", i)
		baseItems[i] = compactItem{e: st.Entries[id], rank: int32(600 - i), flags: compactActive}
	}
	ws := newWirePoolState(baseItems, len(baseItems))
	for i := range ws.baseTriples {
		ws.baseTriples[i] = wireTriplePending
	}
	fused := &fusedRecallLazy{
		st: st,
		ws: ws,
		wireOpts: WireFoldOptions{
			Now:           asOf,
			HubReincluded: true,
			Base:          WireReadingBase{KnownProjects: known, KnownProjectSet: kpSet},
			Source:        src,
			UnifiedLine:   true,
			PlaceIndex:    placeIdx,
			Reader: func(_ *exitline.ClaimsSource, id string, _ []*entry.Entry, _ settle.ClaimsContext) exitline.ResolvedReading {
				if id == "synth-stand-05" {
					panic(sentinel)
				}
				return exitline.ResolvedReading{}
			},
		},
		effSrc: src,
		intern: newWirePoolInterner(),
	}
	ws.lazy = fused

	var recovered any
	func() {
		defer func() {
			recovered = recover()
		}()
		fused.prefetchPageWindow(context.Background(), 0, len(baseItems), nil, len(baseItems), nil)
	}()
	if recovered != sentinel {
		t.Fatalf("prefetchPageWindow worker panic recovered = %v, want %q", recovered, sentinel)
	}
	// Ensure f.mu is completely unlocked and usable after panic recovery.
	_ = fused.isSlotPending(0)
}

func TestBuildWireAndUnifiedRecallState_EagerConcurrentParityAndAuditDeterminism(t *testing.T) {
	prevProcs := runtime.GOMAXPROCS(max(4, runtime.GOMAXPROCS(0)))
	defer runtime.GOMAXPROCS(prevProcs)

	const asOf = "2026-12-14"
	st, src, placeIdx, known, kpSet := makeSynthStandingState(t, 18)

	// Build a mix of eager items:
	// - ci.cx synthetic extra items with backingIDs (exercises the non-lazy base wire loop),
	// - ci.e entries with Status != Stable (non-live -> mustEager),
	// - duplicate IDs referencing earlier eager items,
	// - hot-ready lazy items mixed in between.
	deadEntry := &entry.Entry{
		ID:     "synth-eager-dead-01",
		Facet:  entry.Workflow,
		Kind:   entry.KindRule,
		Grain:  entry.Action,
		Status: entry.Retired,
		Origin: entry.Behavior,
		Text:   "【合成样例】归档状态条目测试",
		First:  asOf,
		Last:   asOf,
		Count:  1,
	}
	st.Entries[deadEntry.ID] = deadEntry

	makeBase := func() []compactItem {
		out := make([]compactItem, 0, 26)
		for i := 0; i < 12; i++ {
			backID := fmt.Sprintf("synth-stand-%02d", i)
			cx := &compactExtra{
				x: Entry{
					ID:     fmt.Sprintf("person:fact:synth-eager-%02d", i),
					Text:   fmt.Sprintf("【合成样例】温室排班记录 %02d", i),
					Facet:  "people",
					Status: "active",
				},
				last:       asOf,
				backingIDs: []string{backID},
			}
			// Empty backingIDs on index 11 triggers mustEager even without a cold tier.
			if i == 11 {
				cx.backingIDs = nil
			}
			out = append(out, compactItem{cx: cx, rank: int32(950 - i), flags: compactActive})
		}
		// Force eager evaluation on a custom mix including dead entries and duplicates.
		out = append(out, compactItem{e: deadEntry, rank: 800, flags: compactActive})
		// Duplicate of an earlier eager item.
		dupCX := &compactExtra{
			x:          Entry{ID: "person:fact:synth-eager-02", Text: "【合成样例】重复温室记录", Facet: "people", Status: "active"},
			last:       asOf,
			backingIDs: []string{"synth-stand-02"},
		}
		out = append(out, compactItem{cx: dupCX, rank: 790, flags: compactActive})
		for i := 12; i < 18; i++ {
			id := fmt.Sprintf("synth-stand-%02d", i)
			out = append(out, compactItem{e: st.Entries[id], rank: int32(700 - i), flags: compactActive})
		}
		return out
	}

	makeOpts := func(rc *exitline.ClaimsReadCache) (WireFoldOptions, exitline.Options, *exitline.ClaimsSource) {
		srcCopy := *src
		srcCopy.ReadCache = rc
		wireOpts := WireFoldOptions{
			Now:           asOf,
			HubReincluded: true,
			Base:          WireReadingBase{KnownProjects: known, KnownProjectSet: kpSet},
			Source:        &srcCopy,
			UnifiedLine:   true,
			PlaceIndex:    placeIdx,
			// Force all base items onto the eager evaluation path while keeping reader concurrency-safe.
			Reader: func(s *exitline.ClaimsSource, id string, live []*entry.Entry, ctx settle.ClaimsContext) exitline.ResolvedReading {
				return memsrcReadingFromEntriesResolved(s, id, live, ctx)
			},
		}
		uOpts := exitline.Options{
			Now:           asOf,
			HubReincluded: true,
			MaxBytes:      MaxText,
			ReadCache:     rc,
		}
		return wireOpts, uOpts, &srcCopy
	}

	serialItems := makeBase()
	sWireOpts, sUOpts, sSrc := makeOpts(exitline.NewContainerClaimsReadCache(128))
	wsSerial, metaSerial := buildWireAndUnifiedRecallStateWithOptions(st, nil, serialItems, len(serialItems), nil, &sWireOpts, true, sUOpts, sSrc, true, false)

	concItems := makeBase()
	cWireOpts, cUOpts, cSrc := makeOpts(exitline.NewContainerClaimsReadCache(128))
	wsConc, metaConc := buildWireAndUnifiedRecallStateWithOptions(st, nil, concItems, len(concItems), nil, &cWireOpts, true, cUOpts, cSrc, true, true)

	if !reflect.DeepEqual(wsConc.cloneAudit(), wsSerial.cloneAudit()) {
		t.Fatalf("eager concurrent WireAudit mismatch:\nconc:   %+v\nserial: %+v", wsConc.cloneAudit(), wsSerial.cloneAudit())
	}
	for i, ci := range serialItems {
		sApplied, sKeep := applyWirePoolStateAt(Entry{ID: ci.id(), Text: ci.id(), Status: "active"}, wsSerial, i, true)
		cApplied, cKeep := applyWirePoolStateAt(Entry{ID: ci.id(), Text: ci.id(), Status: "active"}, wsConc, i, true)
		if sKeep != cKeep {
			t.Fatalf("slot %d (%s) keep mismatch: conc=%v serial=%v", i, ci.id(), cKeep, sKeep)
		}
		sb, err := json.Marshal(sApplied)
		if err != nil {
			t.Fatal(err)
		}
		cb, err := json.Marshal(cApplied)
		if err != nil {
			t.Fatal(err)
		}
		if string(sb) != string(cb) {
			t.Fatalf("slot %d (%s) wire attach mismatch:\nconc:   %s\nserial: %s", i, ci.id(), cb, sb)
		}
		if ci.e != nil {
			sE, sOK := entryOfCompactUnifiedFromMetaAt(st, serialItems[i], i, metaSerial)
			cE, cOK := entryOfCompactUnifiedFromMetaAt(st, concItems[i], i, metaConc)
			if sOK != cOK {
				t.Fatalf("slot %d (%s) unified ok mismatch: conc=%v serial=%v", i, ci.id(), cOK, sOK)
			}
			sEJ, _ := json.Marshal(sE)
			cEJ, _ := json.Marshal(cE)
			if string(sEJ) != string(cEJ) {
				t.Fatalf("slot %d (%s) unified entry mismatch:\nconc:   %s\nserial: %s", i, ci.id(), cEJ, sEJ)
			}
		}
	}
}

func TestBuildWireAndUnifiedRecallState_EagerWorkerPanicPropagates(t *testing.T) {
	prevProcs := runtime.GOMAXPROCS(max(4, runtime.GOMAXPROCS(0)))
	defer runtime.GOMAXPROCS(prevProcs)

	const asOf = "2026-12-14"
	const sentinel = "synthetic eager base panic"
	st, src, placeIdx, known, kpSet := makeSynthStandingState(t, 10)
	baseItems := make([]compactItem, 10)
	for i := range baseItems {
		id := fmt.Sprintf("synth-stand-%02d", i)
		baseItems[i] = compactItem{e: st.Entries[id], rank: int32(600 - i), flags: compactActive}
	}
	wireOpts := WireFoldOptions{
		Now:           asOf,
		HubReincluded: true,
		Base:          WireReadingBase{KnownProjects: known, KnownProjectSet: kpSet},
		Source:        src,
		UnifiedLine:   true,
		PlaceIndex:    placeIdx,
		Reader: func(_ *exitline.ClaimsSource, id string, _ []*entry.Entry, _ settle.ClaimsContext) exitline.ResolvedReading {
			if id == "synth-stand-04" {
				panic(sentinel)
			}
			return exitline.ResolvedReading{}
		},
	}
	uOpts := exitline.Options{Now: asOf, HubReincluded: true, MaxBytes: MaxText}

	var recovered any
	func() {
		defer func() {
			recovered = recover()
		}()
		buildWireAndUnifiedRecallStateWithOptions(st, nil, baseItems, len(baseItems), nil, &wireOpts, true, uOpts, src, true, true)
	}()
	if recovered != sentinel {
		t.Fatalf("eager concurrent worker panic recovered = %v, want %q", recovered, sentinel)
	}
}

func TestStandingClassifyCache_ForbiddenParityAndCap(t *testing.T) {
	const asOf = "2026-12-14"
	st := &store.State{ActiveDays: []string{asOf}, Entries: map[string]*entry.Entry{}}
	entries := make([]*entry.Entry, 10)
	for i := range entries {
		id := fmt.Sprintf("synth-forbid-%02d", i)
		e := &entry.Entry{
			ID:     id,
			Facet:  entry.Workflow,
			Kind:   entry.KindRule,
			Grain:  entry.Action,
			Status: entry.Stable,
			Origin: entry.Behavior,
			Text:   fmt.Sprintf("【合成样例】园艺剪枝步骤说明第%02d条", i),
			First:  asOf,
			Last:   asOf,
			Count:  3,
		}
		if i%2 == 0 {
			e.Origin = entry.OriginAssistantNote
		}
		st.Entries[id] = e
		entries[i] = e
	}

	cache := standingClassifyCache{maxEntries: 4}
	for round := 0; round < 2; round++ {
		for i, e := range entries {
			got := cache.standingForbidden(st, e)
			want := standingForbidden(st, e)
			if got != want {
				t.Fatalf("round %d entry %d standingForbidden = %v, want %v", round, i, got, want)
			}
		}
	}
	if len(cache.entryForbidden) > 4 || cache.total > 4 {
		t.Fatalf("standingClassifyCache exceeded maxEntries=4: forbidden=%d total=%d", len(cache.entryForbidden), cache.total)
	}
}
