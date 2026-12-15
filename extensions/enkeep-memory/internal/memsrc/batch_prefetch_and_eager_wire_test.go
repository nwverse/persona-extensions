package memsrc

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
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

func buildWireAndUnifiedRecallStateLegacySerialRef(
	st *store.State,
	standing []item,
	baseItems []compactItem,
	baseEnd int,
	promotedIDs map[string]bool,
	wireOpts *WireFoldOptions,
	recallUOpts exitline.Options,
	effSrc *exitline.ClaimsSource,
	enrichAppSubjects bool,
) (*wirePoolState, *unifiedRecallMeta) {
	if recallUOpts.MaxBytes <= 0 {
		recallUOpts.MaxBytes = MaxText
	}
	if recallUOpts.ReadCache == nil && effSrc != nil && effSrc.ReadCache != nil {
		recallUOpts.ReadCache = effSrc.ReadCache
	}
	hasPairs := effSrc != nil && len(effSrc.Pairs) > 0
	wireBaseEmpty := len(wireOpts.Base.KnownProjects) == 0 && len(wireOpts.Base.MainSpaceNames) == 0 && len(wireOpts.Base.TodoClosed) == 0
	canFuseBase := wireOpts.Reader == nil && wireOpts.Source == effSrc &&
		((effSrc != nil && effSrc.Active() && wireBaseMatchesSource(wireOpts.Base, effSrc)) || wireBaseEmpty)
	canReuseFoldBase := recallUOpts.Session == nil && recallUOpts.FoldForWire == nil && wireOpts.UnifiedLine && strings.TrimSpace(recallUOpts.Now) == strings.TrimSpace(wireOpts.Now)

	ws := newWirePoolState(baseItems, baseEnd)
	intern := newWirePoolInterner()
	personCold := wirePersonColdLookup{st: st}
	defer personCold.close()
	seen := make(map[string]int, len(standing)+baseEnd)
	metaBuilder := newUnifiedMetaBuilder(baseItems[:baseEnd])
	var dupOf map[int]int
	hasPending := false

	evalStandingWireItemsWithOptions(st, standing, seen, *wireOpts, ws, intern, &personCold, false)

	for i := 0; i < baseEnd; i++ {
		ci := baseItems[i]
		id := ci.id()
		if len(promotedIDs) > 0 && promotedIDs[id] {
			continue
		}
		firstIdx, alreadySeen := seen[id]
		wantWire := id != "" && !alreadySeen
		wantUnified := ci.cx == nil && ci.e != nil
		if wantWire {
			seen[id] = i
		} else if alreadySeen && firstIdx >= 0 && firstIdx < len(ws.baseTriples) && i < len(ws.baseTriples) {
			if prevCode := ws.baseTriples[firstIdx]; prevCode == wireTriplePending {
				if dupOf == nil {
					dupOf = make(map[int]int)
				}
				dupOf[i] = firstIdx
				ws.baseTriples[i] = wireTriplePending
				ws.basePopulated = true
				hasPending = true
			} else if prevCode != wireTripleNone {
				ws.baseTriples[i] = prevCode
				ws.basePopulated = true
			}
		}

		mustEager := wireOpts.Reader != nil
		if !mustEager {
			if ci.cx == nil && ci.e != nil {
				mustEager = !ci.e.Live() || entryHasUnreadyColdMembers(st, ci.e)
			} else if ci.cx != nil {
				mustEager = len(ci.cx.backingIDs) == 0 || extraHasColdOrUnreadyBacking(st, ci.cx.backingIDs)
			} else {
				mustEager = true
			}
		}
		if !mustEager && (wantWire || wantUnified) {
			if wantWire {
				ws.baseTriples[i] = wireTriplePending
				ws.basePopulated = true
			}
			if wantUnified {
				wireKnownNoSend := !wantWire && (ws.baseTriples[i] == wireTripleNoSend ||
					(alreadySeen && firstIdx == -1 && len(ws.standingIdx) > 0 && ws.standingIdx[id] == wireTripleNoSend))
				if !wireKnownNoSend {
					metaBuilder.ensureSlots()
					metaBuilder.meta.slots[i] = unifiedRecallSlot{flags: unifiedSlotPending}
				}
			}
			hasPending = true
			continue
		}

		if wantWire && wantUnified && canFuseBase && ci.e.Live() {
			live := []*entry.Entry{ci.e}
			rr := memsrcReadingFromEntriesResolved(effSrc, ci.e.ID, live, wireOpts.Base.claimsContext(ci.e.ID))
			noSend, rawFold := evalWirePoolItemWithReading(st, ci.e.ID, i, live, rr, *wireOpts, ws, intern)
			if noSend {
				continue
			}
			if isFastPlainUnifiedRecall(ci.e, rr, rawFold, recallUOpts, hasPairs, enrichAppSubjects, canReuseFoldBase, wireOpts.HubReincluded) {
				continue
			}
			useWireFold := canReuseFoldBase && rawFold != nil && (recallUOpts.HubReincluded == wireOpts.HubReincluded || len(rr.Corrections) == 0)
			it := entryToExitItemWithResolvedReading(ci.e, "", "", exitline.Identity{}, rr)
			uOpts := recallUOpts
			if useWireFold {
				folded := *rawFold
				uOpts.FoldForWire = func(_ string, _ settle.ClaimsReading, _ []settle.ClaimsCorrection, _ string, _ bool) settle.WireApplicability {
					return folded
				}
			}
			recordUnifiedRecallEntry(metaBuilder, i, ci.e, it, uOpts, effSrc, hasPairs, enrichAppSubjects)
			continue
		}

		if wantWire {
			var backingIDs []string
			if ci.cx != nil {
				backingIDs = ci.cx.backingIDs
			}
			evalWirePoolItem(st, id, i, ci.e, backingIDs, *wireOpts, ws, intern, &personCold)
		}
		if wantUnified && !ws.isNoSendAt(i, ci.e.ID) {
			it := entryToExitItemWithResolvedSource(ci.e, "", "", exitline.Identity{}, settle.ClaimsContext{}, effSrc)
			recordUnifiedRecallEntry(metaBuilder, i, ci.e, it, recallUOpts, effSrc, hasPairs, enrichAppSubjects)
		}
	}
	if hasPending {
		detachedEffSrc := detachScopedCachesForBackground(st, effSrc)
		detachedWireOpts := *wireOpts
		if wireOpts.Source == effSrc {
			detachedWireOpts.Source = detachedEffSrc
		} else {
			detachedWireOpts.Source = detachScopedCachesForBackground(st, wireOpts.Source)
		}
		detachedUOpts := recallUOpts
		detachedUOpts.ReadCache = nil
		detachedUOpts.FoldForWire = nil
		fused := &fusedRecallLazy{
			st:                st,
			ws:                ws,
			meta:              metaBuilder.meta,
			wireOpts:          detachedWireOpts,
			effSrc:            detachedEffSrc,
			uOpts:             detachedUOpts,
			hasPairs:          hasPairs,
			enrichAppSubjects: enrichAppSubjects,
			canFuseBase:       canFuseBase,
			canReuseFoldBase:  canReuseFoldBase,
			dupOf:             dupOf,
			intern:            intern,
			suffixIdx:         metaBuilder.suffixIdx,
			projIdx:           metaBuilder.projIdx,
			strIntern:         metaBuilder.strIntern,
		}
		ws.lazy = fused
		metaBuilder.meta.fused = fused
	}
	ws.finish()
	return ws, metaBuilder.finish()
}

func assertWireAndMetaParity(t *testing.T, label string, st *store.State, items []compactItem, gotWS, refWS *wirePoolState, gotMeta, refMeta *unifiedRecallMeta) {
	t.Helper()
	if !reflect.DeepEqual(gotWS.cloneAudit(), refWS.cloneAudit()) {
		t.Fatalf("%s WireAudit mismatch:\ngot: %+v\nref: %+v", label, gotWS.cloneAudit(), refWS.cloneAudit())
	}
	for i, ci := range items {
		gApplied, gKeep := applyWirePoolStateAt(Entry{ID: ci.id(), Text: ci.id(), Status: "active"}, gotWS, i, true)
		rApplied, rKeep := applyWirePoolStateAt(Entry{ID: ci.id(), Text: ci.id(), Status: "active"}, refWS, i, true)
		if gKeep != rKeep {
			t.Fatalf("%s slot %d (%s) keep mismatch: got=%v ref=%v", label, i, ci.id(), gKeep, rKeep)
		}
		gb, err := json.Marshal(gApplied)
		if err != nil {
			t.Fatal(err)
		}
		rb, err := json.Marshal(rApplied)
		if err != nil {
			t.Fatal(err)
		}
		if string(gb) != string(rb) {
			t.Fatalf("%s slot %d (%s) wire attach mismatch:\ngot: %s\nref: %s", label, i, ci.id(), gb, rb)
		}
		if ci.e != nil {
			gE, gOK := entryOfCompactUnifiedFromMetaAt(st, items[i], i, gotMeta)
			rE, rOK := entryOfCompactUnifiedFromMetaAt(st, items[i], i, refMeta)
			if gOK != rOK {
				t.Fatalf("%s slot %d (%s) unified ok mismatch: got=%v ref=%v", label, i, ci.id(), gOK, rOK)
			}
			gEJ, _ := json.Marshal(gE)
			rEJ, _ := json.Marshal(rE)
			if string(gEJ) != string(rEJ) {
				t.Fatalf("%s slot %d (%s) unified entry mismatch:\ngot: %s\nref: %s", label, i, ci.id(), gEJ, rEJ)
			}
		}
	}
}

func TestBuildWireAndUnifiedRecallState_LegacySerialBaselineAndDupNoSendParity(t *testing.T) {
	prevProcs := runtime.GOMAXPROCS(max(4, runtime.GOMAXPROCS(0)))
	defer runtime.GOMAXPROCS(prevProcs)

	const asOf = "2026-12-14"
	st, src, placeIdx, known, kpSet := makeSynthStandingState(t, 12)

	// Add a NoSend eager entry (user-rejected) and a normal eager entry (retired),
	// plus duplicates targeting both:
	//  - a lazy duplicate pointing to an eager NoSend entry (must clear pending unified slot),
	//  - a mustEager duplicate pointing to an eager entry (exercises deferredUnifiedDups).
	noSendLive := &entry.Entry{
		ID:     "synth-nosend-eager-01",
		Facet:  entry.Workflow,
		Kind:   entry.KindRule,
		Grain:  entry.Action,
		Status: entry.Stable,
		Origin: entry.Behavior,
		Text:   "【合成样例】用户拒发条目重复槽测试",
		First:  asOf,
		Last:   asOf,
		Count:  1,
	}
	noSendDead := &entry.Entry{
		ID:       "synth-nosend-eager-01",
		Facet:    entry.Workflow,
		Kind:     entry.KindRule,
		Grain:    entry.Action,
		Status:   entry.Retired,
		Origin:   entry.Behavior,
		Text:     "【合成样例】用户拒发条目首现测试",
		First:    asOf,
		Last:     asOf,
		Count:    1,
		Verdicts: []entry.Verdict{{Mark: "wrong", By: "user", At: asOf}},
	}
	st.Entries[noSendLive.ID] = noSendLive

	okLive := &entry.Entry{
		ID:     "synth-ok-eager-02",
		Facet:  entry.Workflow,
		Kind:   entry.KindRule,
		Grain:  entry.Action,
		Status: entry.Stable,
		Origin: entry.Behavior,
		Text:   "【合成样例】正常条目重复槽测试",
		First:  asOf,
		Last:   asOf,
		Count:  1,
	}
	okDead := &entry.Entry{
		ID:     "synth-ok-eager-02",
		Facet:  entry.Workflow,
		Kind:   entry.KindRule,
		Grain:  entry.Action,
		Status: entry.Retired,
		Origin: entry.Behavior,
		Text:   "【合成样例】正常条目首现测试",
		First:  asOf,
		Last:   asOf,
		Count:  1,
	}
	st.Entries[okLive.ID] = okLive

	items := []compactItem{
		// First occurrence of NoSend entry (mustEager via Retired).
		{e: noSendDead, rank: 900, flags: compactActive},
		// First occurrence of normal eager entry (mustEager via Retired).
		{e: okDead, rank: 890, flags: compactActive},
		// Lazy duplicate of the eager NoSend entry (without custom Reader, must clear pending unified slot).
		{e: noSendLive, rank: 880, flags: compactActive},
		// mustEager duplicate of the eager NoSend entry (exercises deferredUnifiedDups + NoSend skip).
		{e: noSendDead, rank: 870, flags: compactActive},
		// mustEager duplicate of the normal eager entry (exercises deferredUnifiedDups emit).
		{e: okDead, rank: 860, flags: compactActive},
		// Lazy duplicate of the normal eager entry.
		{e: okLive, rank: 850, flags: compactActive},
		// Synthetic extra with empty backingIDs (mustEager).
		{cx: &compactExtra{x: Entry{ID: "person:fact:synth-empty-backing", Text: "【合成样例】空回溯条目", Facet: "people", Status: "active"}, last: asOf}, rank: 840, flags: compactActive},
	}
	for i := 0; i < 8; i++ {
		id := fmt.Sprintf("synth-stand-%02d", i)
		items = append(items, compactItem{e: st.Entries[id], rank: int32(800 - i), flags: compactActive})
	}

	makeOpts := func(rc *exitline.ClaimsReadCache, withReader bool) (WireFoldOptions, exitline.Options, *exitline.ClaimsSource) {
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
		if withReader {
			wireOpts.Reader = func(s *exitline.ClaimsSource, id string, live []*entry.Entry, ctx settle.ClaimsContext) exitline.ResolvedReading {
				if id == noSendLive.ID {
					return exitline.ResolvedReading{
						Reading: settle.ClaimsReading{ID: id, NoGroupReason: settle.NoGroupUserRejected},
					}
				}
				return memsrcReadingFromEntriesResolved(s, id, live, ctx)
			}
		}
		uOpts := exitline.Options{
			Now:           asOf,
			HubReincluded: true,
			MaxBytes:      MaxText,
			ReadCache:     rc,
		}
		return wireOpts, uOpts, &srcCopy
	}

	// Test both with custom Reader (all eager) and default Reader (mixed eager + lazy dup).
	for _, withReader := range []bool{false, true} {
		refWireOpts, refUOpts, refSrc := makeOpts(exitline.NewContainerClaimsReadCache(128), withReader)
		refWS, refMeta := buildWireAndUnifiedRecallStateLegacySerialRef(st, nil, items, len(items), nil, &refWireOpts, refUOpts, refSrc, true)

		concWireOpts, concUOpts, concSrc := makeOpts(exitline.NewContainerClaimsReadCache(128), withReader)
		concWS, concMeta := buildWireAndUnifiedRecallStateWithOptions(st, nil, items, len(items), nil, &concWireOpts, true, concUOpts, concSrc, true, true)

		assertWireAndMetaParity(t, fmt.Sprintf("legacy_ref(withReader=%v)", withReader), st, items, concWS, refWS, concMeta, refMeta)
		if !concWS.isNoSendAt(2, noSendLive.ID) {
			t.Fatalf("withReader=%v: expected duplicate slot 2 to inherit NoSend from eager slot 0", withReader)
		}
		if concMeta.isSlotPending(2) {
			t.Fatalf("withReader=%v: expected duplicate slot 2 pending unified bit to be cleared on NoSend", withReader)
		}
	}
}

func TestBuildWireAndUnifiedRecallState_EagerChunkBoundariesAndMidChunkPanic(t *testing.T) {
	prevProcs := runtime.GOMAXPROCS(max(4, runtime.GOMAXPROCS(0)))
	defer runtime.GOMAXPROCS(prevProcs)

	const asOf = "2026-12-14"
	st, src, placeIdx, known, kpSet := makeSynthStandingState(t, 8)

	// 1. Verify exact parity across chunk boundaries (255, 256, 257, 600 tasks).
	for _, nTasks := range []int{eagerBaseWireChunkSize - 1, eagerBaseWireChunkSize, eagerBaseWireChunkSize + 1, 600} {
		items := make([]compactItem, nTasks)
		for i := 0; i < nTasks; i++ {
			backID := fmt.Sprintf("synth-stand-%02d", i%8)
			items[i] = compactItem{
				cx: &compactExtra{
					x: Entry{
						ID:     fmt.Sprintf("person:fact:synth-chunk-%04d", i),
						Text:   fmt.Sprintf("【合成样例】分块边界测试条目 %04d", i),
						Facet:  "people",
						Status: "active",
					},
					last:       asOf,
					backingIDs: []string{backID},
				},
				rank:  int32(10000 - i),
				flags: compactActive,
			}
		}
		makeOpts := func(rc *exitline.ClaimsReadCache) (WireFoldOptions, exitline.Options, *exitline.ClaimsSource) {
			srcCopy := *src
			srcCopy.ReadCache = rc
			wOpts := WireFoldOptions{
				Now:           asOf,
				HubReincluded: true,
				Base:          WireReadingBase{KnownProjects: known, KnownProjectSet: kpSet},
				Source:        &srcCopy,
				UnifiedLine:   true,
				PlaceIndex:    placeIdx,
				Reader: func(s *exitline.ClaimsSource, id string, live []*entry.Entry, ctx settle.ClaimsContext) exitline.ResolvedReading {
					return memsrcReadingFromEntriesResolved(s, id, live, ctx)
				},
			}
			uOpts := exitline.Options{Now: asOf, HubReincluded: true, MaxBytes: MaxText, ReadCache: rc}
			return wOpts, uOpts, &srcCopy
		}
		refW, refU, refS := makeOpts(exitline.NewContainerClaimsReadCache(128))
		refWS, refMeta := buildWireAndUnifiedRecallStateLegacySerialRef(st, nil, items, len(items), nil, &refW, refU, refS, true)

		concW, concU, concS := makeOpts(exitline.NewContainerClaimsReadCache(128))
		concWS, concMeta := buildWireAndUnifiedRecallStateWithOptions(st, nil, items, len(items), nil, &concW, true, concU, concS, true, true)

		assertWireAndMetaParity(t, fmt.Sprintf("chunk_n=%d", nTasks), st, items, concWS, refWS, concMeta, refMeta)
	}

	// 2. Mid-chunk worker panic in chunk 2 (index 260 of 600) must propagate cleanly
	//    and never start chunk 3 (indices >= 512).
	const sentinel = "synthetic mid-chunk worker panic"
	const totalTasks = 600
	panicItems := make([]compactItem, totalTasks)
	for i := 0; i < totalTasks; i++ {
		panicItems[i] = compactItem{
			cx: &compactExtra{
				x: Entry{
					ID:     fmt.Sprintf("person:fact:synth-panic-%04d", i),
					Text:   fmt.Sprintf("【合成样例】分块异常测试条目 %04d", i),
					Facet:  "people",
					Status: "active",
				},
				last:       asOf,
				backingIDs: []string{"synth-stand-00"},
			},
			rank:  int32(10000 - i),
			flags: compactActive,
		}
	}
	var chunk3Started atomic.Bool
	panicTarget := fmt.Sprintf("person:fact:synth-panic-%04d", eagerBaseWireChunkSize+4)
	chunk3First := fmt.Sprintf("person:fact:synth-panic-%04d", eagerBaseWireChunkSize*2)
	panicOpts := WireFoldOptions{
		Now:           asOf,
		HubReincluded: true,
		Base:          WireReadingBase{KnownProjects: known, KnownProjectSet: kpSet},
		Source:        src,
		UnifiedLine:   true,
		PlaceIndex:    placeIdx,
		Reader: func(_ *exitline.ClaimsSource, id string, _ []*entry.Entry, _ settle.ClaimsContext) exitline.ResolvedReading {
			if id == panicTarget {
				panic(sentinel)
			}
			if id >= chunk3First {
				chunk3Started.Store(true)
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
		buildWireAndUnifiedRecallStateWithOptions(st, nil, panicItems, len(panicItems), nil, &panicOpts, true, uOpts, src, true, true)
	}()
	if recovered != sentinel {
		t.Fatalf("mid-chunk worker panic recovered = %v, want %q", recovered, sentinel)
	}
	if chunk3Started.Load() {
		t.Fatal("chunk 3 started executing after a panic in chunk 2")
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

	cache := standingClassifyCache{maxEntries: 4, maxForbiddenEntries: 3}
	for round := 0; round < 2; round++ {
		for i, e := range entries {
			got := cache.standingForbidden(st, e)
			want := standingForbidden(st, e)
			if got != want {
				t.Fatalf("round %d entry %d standingForbidden = %v, want %v", round, i, got, want)
			}
		}
	}
	if len(cache.entryForbidden) != 3 || cache.forbiddenTotal != 3 {
		t.Fatalf("entryForbidden cap = %d (total=%d), want 3/3", len(cache.entryForbidden), cache.forbiddenTotal)
	}
	// Saturating entryForbidden must NOT crowd out entryPolarity / entryClass capacity.
	if cache.total != 0 {
		t.Fatalf("entryForbidden consumed primary classify cache budget: total=%d, want 0", cache.total)
	}
	for i := 0; i < 4; i++ {
		_ = cache.entryPermissionPolarity(entries[i])
	}
	if len(cache.entryPolarity) != 4 || cache.total != 4 {
		t.Fatalf("entryPolarity after forbidden saturation = %d (total=%d), want 4/4", len(cache.entryPolarity), cache.total)
	}
}
