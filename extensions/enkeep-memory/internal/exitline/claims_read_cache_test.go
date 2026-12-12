package exitline

import (
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
)

func TestClaimsReadCache_IsolatedAndParity(t *testing.T) {
	t.Setenv(ClaimsReadEnv, "")

	makeLeaf := func(id, project, unit string) *entry.Entry {
		ev := []entry.Evidence{{
			Source: "S1", Ref: unit, Day: "2026-12-01",
			Workspace: project, Who: entry.WhoSelf, Role: "user",
			SessionClass: entry.SessionDirectHuman, Authority: entry.AuthDirectSelfStatement,
		}}
		c := entry.NewClaims()
		obs, err := entry.NewClaimObs(
			entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: project}}, Ss: entry.ClaimStated, D: true},
			"", "", unit, "2026-12-01", false,
			[]entry.ClaimCoord{{S: "S1", Ws: project, Cls: string(entry.SessionDirectHuman), Au: string(entry.AuthDirectSelfStatement), Ro: "user"}},
		)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Observe(obs); err != nil {
			t.Fatal(err)
		}
		c.SetSeen(ev)
		return &entry.Entry{
			ID: id, Facet: entry.Workflow, Kind: entry.KindRule, Grain: entry.Action,
			Status: entry.Stable, Origin: entry.Behavior,
			Text: "Synthetic verify build artifacts in " + project, Evidence: ev, Claims: c,
		}
	}

	m1 := makeLeaf("synth-rc-m1", "project-build", "chats/synth-rc-1")
	m2 := makeLeaf("synth-rc-m2", "project-deploy", "chats/synth-rc-2")
	cls := &entry.Entry{
		ID: "synth-rc-cls", Facet: entry.Workflow, Kind: entry.KindRule, Grain: entry.Class,
		Status: entry.Stable, Origin: entry.Behavior,
		Text:    "Synthetic container rule",
		Members: []string{m1.ID, m2.ID},
	}
	byID := map[string]*entry.Entry{m1.ID: m1, m2.ID: m2, cls.ID: cls}

	exclEv := settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
		At:        "2026-12-02T00:00:00Z",
		Type:      settle.ApplicabilityNotHere,
		Group:     cls.ID,
		Dimension: settle.CorrectionDimensionPlace,
		Place:     &settle.Place{System: settle.SystemPersona, Project: "project-staging"},
		By:        settle.ApplicabilityByUser,
		Basis:     settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: "S1", Ref: "chats/synth-rc-u", Day: "2026-12-02", N: 1},
	})
	corrLog := []settle.ApplicabilityLogEvent{exclEv}
	corrIdx := settle.NewApplicabilityCorrectionIndex(corrLog)

	// Uncached baseline.
	var uncachedLookups atomic.Int64
	srcUncached := &ClaimsSource{
		Mode:              ClaimsReadOn,
		Lookup:            func(id string) *entry.Entry { uncachedLookups.Add(1); return byID[id] },
		Corrections:       corrLog,
		CorrectionIndex:   corrIdx,
		CorrectionsLoaded: true,
		KnownProjects:     []string{"project-build", "project-deploy", "project-staging"},
	}
	wantSingle := ReadingFromEntriesResolved(srcUncached, cls.ID, []*entry.Entry{cls}, settle.ClaimsContext{})
	wantCarrier := ReadingFromEntriesResolved(srcUncached, "carrier-synth-1", []*entry.Entry{cls, m1}, settle.ClaimsContext{})
	wantFold := settle.FoldForWire(wantSingle.Reading, wantSingle.Corrections, "2026-12-15", true)

	// Cached pass: identical field-by-field output, container expanded only once.
	var cachedLookups atomic.Int64
	cache := NewClaimsReadCache(0)
	srcCached := &ClaimsSource{
		Mode:              ClaimsReadOn,
		Lookup:            func(id string) *entry.Entry { cachedLookups.Add(1); return byID[id] },
		Corrections:       corrLog,
		CorrectionIndex:   corrIdx,
		CorrectionsLoaded: true,
		KnownProjects:     []string{"project-build", "project-deploy", "project-staging"},
		ReadCache:         cache,
	}

	gotSingle1 := ReadingFromEntriesResolved(srcCached, cls.ID, []*entry.Entry{cls}, settle.ClaimsContext{})
	lookupsAfterFirst := cachedLookups.Load()
	if lookupsAfterFirst == 0 {
		t.Fatal("expected initial container resolution to invoke Lookup")
	}
	for i := 0; i < 5; i++ {
		gotSingleN := ReadingFromEntriesResolved(srcCached, cls.ID, []*entry.Entry{cls}, settle.ClaimsContext{})
		if !reflect.DeepEqual(gotSingleN, wantSingle) {
			t.Fatalf("cached single call %d diverged from uncached baseline", i)
		}
	}
	if cachedLookups.Load() != lookupsAfterFirst {
		t.Fatalf("repeated cached container reads triggered extra lookups: got %d, want %d", cachedLookups.Load(), lookupsAfterFirst)
	}
	if !reflect.DeepEqual(gotSingle1, wantSingle) {
		t.Fatalf("initial cached reading diverged from uncached baseline")
	}

	gotCarrier1 := ReadingFromEntriesResolved(srcCached, "carrier-synth-1", []*entry.Entry{cls, m1}, settle.ClaimsContext{})
	lookupsAfterCarrier := cachedLookups.Load()
	gotCarrier2 := ReadingFromEntriesResolved(srcCached, "carrier-synth-1", []*entry.Entry{cls, m1}, settle.ClaimsContext{})
	if cachedLookups.Load() != lookupsAfterCarrier {
		t.Fatalf("repeated cached carrier reads triggered extra lookups: got %d, want %d", cachedLookups.Load(), lookupsAfterCarrier)
	}
	if !reflect.DeepEqual(gotCarrier1, wantCarrier) || !reflect.DeepEqual(gotCarrier2, wantCarrier) {
		t.Fatalf("cached carrier reading diverged from uncached baseline")
	}

	gotFold1 := FoldForWireCached(srcCached, cls.ID, gotSingle1.Reading, gotSingle1.Corrections, "2026-12-15", true)
	gotFold2 := FoldForWireCached(srcCached, cls.ID, gotSingle1.Reading, gotSingle1.Corrections, "2026-12-15", true)
	if !reflect.DeepEqual(gotFold1, wantFold) || !reflect.DeepEqual(gotFold2, wantFold) {
		t.Fatalf("FoldForWireCached diverged from settle.FoldForWire")
	}
	rLen, fLen := cache.Len()
	if rLen != 2 || fLen != 1 {
		t.Fatalf("cache.Len() = (%d, %d), want (2, 1)", rLen, fLen)
	}

	// Separate pass cache is isolated and Clear drops retained entries.
	otherCache := NewClaimsReadCache(2)
	srcOther := &ClaimsSource{
		Mode:              ClaimsReadOn,
		Lookup:            func(id string) *entry.Entry { return byID[id] },
		CorrectionsLoaded: false,
		ReadCache:         otherCache,
	}
	otherRes := ReadingFromEntriesResolved(srcOther, cls.ID, []*entry.Entry{cls}, settle.ClaimsContext{})
	if otherRes.PerEntryCorrections {
		t.Fatal("isolated cache without CorrectionsLoaded should have PerEntryCorrections=false")
	}
	if !gotSingle1.PerEntryCorrections {
		t.Fatal("first cache reading should retain PerEntryCorrections=true")
	}

	// Capacity bound prevents unbounded growth.
	for i := 0; i < 5; i++ {
		_ = otherCache.FoldForWire(fmt.Sprintf("k-%d", i), gotSingle1.Reading, nil, "2026-12-15", true)
	}
	_, otherFLen := otherCache.Len()
	if otherFLen > 2 {
		t.Fatalf("bounded cache exceeded maxEntries=2: got %d", otherFLen)
	}

	// Concurrency (-race) check on one read-only snapshot cache.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				rr := ReadingFromEntriesResolved(srcCached, cls.ID, []*entry.Entry{cls}, settle.ClaimsContext{})
				w := FoldForWireCached(srcCached, cls.ID, rr.Reading, rr.Corrections, "2026-12-15", true)
				if !reflect.DeepEqual(w, wantFold) {
					t.Errorf("concurrent FoldForWireCached mismatch")
					return
				}
			}
		}()
	}
	wg.Wait()

	cache.Clear()
	if rAfter, fAfter := cache.Len(); rAfter != 0 || fAfter != 0 {
		t.Fatalf("cache.Len() after Clear = (%d, %d), want (0, 0)", rAfter, fAfter)
	}
}
