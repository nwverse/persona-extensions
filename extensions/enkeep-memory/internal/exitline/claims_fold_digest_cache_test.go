package exitline

import (
	"fmt"
	"reflect"
	"slices"
	"sync"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
)

func buildMultiGroupContainerForFoldCacheTest(t *testing.T, groupCount int) (*entry.Entry, map[string]*entry.Entry, []settle.ApplicabilityLogEvent) {
	t.Helper()
	entries := make(map[string]*entry.Entry, groupCount+1)
	members := make([]string, 0, groupCount)
	for i := 0; i < groupCount; i++ {
		mid := fmt.Sprintf("synth-fold-leaf-%03d", i)
		proj := fmt.Sprintf("project-synth-%02d", i%12)
		ev := []entry.Evidence{{
			Source:       entry.SrcAssistant,
			Ref:          "chats/" + mid,
			Day:          "2026-12-01",
			Workspace:    proj,
			Who:          entry.WhoSelf,
			Role:         "user",
			SessionClass: entry.SessionDirectHuman,
			Authority:    entry.AuthDirectSelfStatement,
		}}
		cl := entry.NewClaims()
		obs, err := entry.NewClaimObs(
			entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: proj}}, Ss: entry.ClaimStated, D: true},
			"", "", "chats/"+mid, "2026-12-01", false,
			[]entry.ClaimCoord{{S: entry.SrcAssistant, Ws: proj, Cls: string(entry.SessionDirectHuman), Au: string(entry.AuthDirectSelfStatement), Ro: "user"}},
		)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cl.Observe(obs); err != nil {
			t.Fatal(err)
		}
		cl.SetSeen(ev)
		entries[mid] = &entry.Entry{
			ID:       mid,
			Facet:    entry.Workflow,
			Kind:     entry.KindRule,
			Grain:    entry.Action,
			Status:   entry.Stable,
			Origin:   entry.Behavior,
			Text:     fmt.Sprintf("Synthetic leaf rule %03d", i),
			First:    "2026-12-01",
			Last:     "2026-12-14",
			Count:    2,
			Evidence: ev,
			Claims:   cl,
		}
		members = append(members, mid)
	}
	parent := &entry.Entry{
		ID:      "synth-fold-parent-80",
		Facet:   entry.Workflow,
		Kind:    entry.KindRule,
		Grain:   entry.Class,
		Status:  entry.Stable,
		Origin:  entry.Behavior,
		Text:    "Synthetic multi-group parent container",
		Members: members,
		First:   "2026-12-01",
		Last:    "2026-12-14",
		Count:   groupCount,
	}
	entries[parent.ID] = parent

	corrLog := []settle.ApplicabilityLogEvent{
		settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
			At:        "2026-12-05T00:00:00Z",
			Type:      settle.ApplicabilityNotHere,
			Group:     parent.ID,
			Dimension: settle.CorrectionDimensionPlace,
			Place:     &settle.Place{System: settle.SystemPersona, Project: "project-synth-01"},
			By:        settle.ApplicabilityByUser,
			Basis:     settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: entry.SrcAssistant, Ref: "chats/corr-1", Day: "2026-12-05", N: 1},
		}),
	}
	return parent, entries, corrLog
}

func TestClaimsFoldCacheKey_ReusesDigestDistinguishesAllInputsAndRaceFree(t *testing.T) {
	t.Setenv(ClaimsReadEnv, "")
	const groupCount = 80

	parent, entries, corrLog := buildMultiGroupContainerForFoldCacheTest(t, groupCount)
	known := make([]string, 0, 12)
	for i := 0; i < 12; i++ {
		known = append(known, fmt.Sprintf("project-synth-%02d", i))
	}
	knownSet := settle.BindKnownProjectSet(known)
	corrIdx := settle.NewApplicabilityCorrectionIndex(corrLog)

	cache := NewContainerClaimsReadCache(0)
	defer cache.Clear()

	src := &ClaimsSource{
		Mode:              ClaimsReadOn,
		Lookup:            func(id string) *entry.Entry { return entries[id] },
		Corrections:       corrLog,
		CorrectionIndex:   corrIdx,
		CorrectionsLoaded: true,
		KnownProjects:     known,
		KnownProjectSet:   knownSet,
		ReadCache:         cache,
	}

	rr1 := ReadingFromEntriesResolved(src, parent.ID, []*entry.Entry{parent}, settle.ClaimsContext{})
	if len(rr1.Reading.Groups) < 12 {
		t.Fatalf("expected multi-group container reading, got %d groups", len(rr1.Reading.Groups))
	}
	rr2 := ReadingFromEntriesResolved(src, parent.ID, []*entry.Entry{parent}, settle.ClaimsContext{})

	want := settle.FoldForWire(rr1.Reading, rr1.Corrections, "2026-12-14", true)
	got1, hit1 := cache.FoldForWireWithHit(parent.ID, rr1.Reading, rr1.Corrections, "2026-12-14", true)
	if hit1 || !reflect.DeepEqual(got1, want) {
		t.Fatalf("first FoldForWireWithHit: hit=%v equal=%v", hit1, reflect.DeepEqual(got1, want))
	}
	// Second call using a separate clone returned from ReadingFromEntriesResolved must hit cache via shared digest box.
	got2, hit2 := cache.FoldForWireWithHit(parent.ID, rr2.Reading, rr2.Corrections, "2026-12-14", true)
	if !hit2 || !reflect.DeepEqual(got2, want) {
		t.Fatalf("second FoldForWireWithHit on cached clone: hit=%v equal=%v", hit2, reflect.DeepEqual(got2, want))
	}

	// Mutating any folding input field on a fresh copy must NOT false-hit the cached fold.
	rDiffID := rr1.Reading
	rDiffID.ID = "synth-other-id"
	if _, hit := cache.FoldForWireWithHit(parent.ID, rDiffID, rr1.Corrections, "2026-12-14", true); hit {
		t.Fatal("cache false-hit when Reading.ID changed")
	}

	rDiffReason := rr1.Reading
	rDiffReason.NoGroupReason = settle.NoGroupExpired
	if _, hit := cache.FoldForWireWithHit(parent.ID, rDiffReason, rr1.Corrections, "2026-12-14", true); hit {
		t.Fatal("cache false-hit when Reading.NoGroupReason changed")
	}

	rDiffFallback := rr1.Reading
	rDiffFallback.Fallback = "different-fallback"
	if _, hit := cache.FoldForWireWithHit(parent.ID, rDiffFallback, rr1.Corrections, "2026-12-14", true); hit {
		t.Fatal("cache false-hit when Reading.Fallback changed")
	}

	rDiffGroups := rr1.Reading
	rDiffGroups.Groups = slices.Clone(rr1.Reading.Groups)
	rDiffGroups.Groups[len(rDiffGroups.Groups)/2].App.Place.ExcludeAll = true
	gotDiffGroups, hitDiffGroups := cache.FoldForWireWithHit(parent.ID, rDiffGroups, rr1.Corrections, "2026-12-14", true)
	wantDiffGroups := settle.FoldForWire(rDiffGroups, rr1.Corrections, "2026-12-14", true)
	if hitDiffGroups || !reflect.DeepEqual(gotDiffGroups, wantDiffGroups) {
		t.Fatalf("cache false-hit or mismatch when Reading.Groups element changed: hit=%v", hitDiffGroups)
	}

	// Changing corrections, now, hubReincluded, or cacheID must miss.
	corrsDiff := slices.Clone(rr1.Corrections)
	corrsDiff[0].Event.Place = &settle.Place{System: settle.SystemPersona, Project: "project-synth-02"}
	gotCorrDiff, hitCorrDiff := cache.FoldForWireWithHit(parent.ID, rr1.Reading, corrsDiff, "2026-12-14", true)
	wantCorrDiff := settle.FoldForWire(rr1.Reading, corrsDiff, "2026-12-14", true)
	if hitCorrDiff || !reflect.DeepEqual(gotCorrDiff, wantCorrDiff) {
		t.Fatalf("cache false-hit or mismatch when Corrections changed: hit=%v", hitCorrDiff)
	}

	if _, hit := cache.FoldForWireWithHit(parent.ID, rr1.Reading, rr1.Corrections, "2026-12-15", true); hit {
		t.Fatal("cache false-hit when now changed")
	}
	if _, hit := cache.FoldForWireWithHit(parent.ID, rr1.Reading, rr1.Corrections, "2026-12-14", false); hit {
		t.Fatal("cache false-hit when hubReincluded changed with non-empty corrections")
	}

	// Key calculation on repeated calls must perform 0 heap allocations.
	keyAllocs := testing.AllocsPerRun(100, func() {
		_ = cache.claimsFoldCacheKey(parent.ID, rr1.Reading, rr1.Corrections, "2026-12-14", true)
	})
	if keyAllocs != 0 {
		t.Fatalf("cached claimsFoldCacheKey allocs = %.1f, want 0", keyAllocs)
	}

	// Concurrent -race stress test across reading + folding + cache reads.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 20; i++ {
				rr := ReadingFromEntriesResolved(src, parent.ID, []*entry.Entry{parent}, settle.ClaimsContext{})
				w, _ := cache.FoldForWireWithHit(parent.ID, rr.Reading, rr.Corrections, "2026-12-14", true)
				if !reflect.DeepEqual(w, want) {
					t.Errorf("concurrent FoldForWireWithHit mismatch")
					return
				}
			}
		}()
	}
	wg.Wait()

	cache.Clear()
	cache.digestMu.RLock()
	leftover := len(cache.readingFoldDigests) + len(cache.corrFoldDigests)
	cache.digestMu.RUnlock()
	if leftover != 0 {
		t.Fatalf("Clear did not release fold digest caches: leftover=%d", leftover)
	}
}
