package exitline

import (
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
)

func TestClaimsReadingCacheKey_ParityAndFieldSensitivity(t *testing.T) {
	e1 := &entry.Entry{
		ID:      "synth-key-1",
		Status:  entry.Stable,
		Members: []string{"synth-m1"},
	}
	e2 := &entry.Entry{
		ID:      "synth-key-2",
		Status:  entry.Stable,
		Members: []string{"synth-m2"},
	}

	corrA := settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
		At:        "2026-12-01T00:00:00Z",
		Type:      settle.ApplicabilityNotHere,
		Group:     "synth-key-1",
		Dimension: settle.CorrectionDimensionPlace,
		Place:     &settle.Place{System: settle.SystemPersona, Project: "orchard"},
		By:        settle.ApplicabilityByUser,
		Basis:     settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: "S1", Ref: "chat:1", Day: "2026-12-01", N: 1},
	})
	corrB := settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
		At:        "2026-12-02T00:00:00Z",
		Type:      settle.ApplicabilityNotHere,
		Group:     "synth-key-1",
		Dimension: settle.CorrectionDimensionPlace,
		Place:     &settle.Place{System: settle.SystemPersona, Project: "bakery"},
		By:        settle.ApplicabilityByUser,
		Basis:     settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: "S1", Ref: "chat:2", Day: "2026-12-02", N: 1},
	})

	kp := []string{"orchard", "greenhouse", "bakery"}
	ms := []string{"main-hall", "studio"}
	tc := map[string]string{"todo-alpha": "2026-12-05"}
	aliases := map[string][]settle.CorrectionAlias{
		"synth-key-1": {{From: "synth-old-1", Kind: settle.CorrectionAliasMerged}},
	}

	rc := NewClaimsReadCache(64)
	baseSrc := func() *ClaimsSource {
		return &ClaimsSource{
			Mode:               ClaimsReadOn,
			Corrections:        []settle.ApplicabilityLogEvent{corrA},
			CorrectionIndex:    settle.NewApplicabilityCorrectionIndex([]settle.ApplicabilityLogEvent{corrA}),
			CorrectionsLoaded:  true,
			CorrectionsVersion: "v1:corr-a",
			CarrierAliases:     aliases,
			KnownProjects:      kp,
			MainSpaceNames:     ms,
			TodoClosed:         tc,
			ReadCache:          rc,
		}
	}
	baseCtx := settle.ClaimsContext{
		ID:             "synth-key-1",
		KnownProjects:  kp,
		MainSpaceNames: ms,
		TodoClosed:     tc,
	}

	kBase, ok := claimsReadingCacheKey(baseSrc(), "synth-key-1", []*entry.Entry{e1}, baseCtx)
	if !ok {
		t.Fatal("expected valid cache key")
	}

	// Parity: uncached (ReadCache == nil) and separately cloned slices with identical values must match.
	uncached := baseSrc()
	uncached.ReadCache = nil
	kUncached, ok := claimsReadingCacheKey(uncached, "synth-key-1", []*entry.Entry{e1}, baseCtx)
	if !ok || kUncached != kBase {
		t.Fatalf("uncached key mismatch: got %x want %x", kUncached, kBase)
	}
	clonedCtx := settle.ClaimsContext{
		ID:             "synth-key-1",
		KnownProjects:  slices.Clone(kp),
		MainSpaceNames: slices.Clone(ms),
		TodoClosed:     map[string]string{"todo-alpha": "2026-12-05"},
	}
	kCloned, ok := claimsReadingCacheKey(baseSrc(), "synth-key-1", []*entry.Entry{e1}, clonedCtx)
	if !ok || kCloned != kBase {
		t.Fatalf("cloned identical context key mismatch: got %x want %x", kCloned, kBase)
	}

	// Empty base.TodoClosed falls back to src.TodoClosed and shares the exact same key.
	fallbackTodoCtx := baseCtx
	fallbackTodoCtx.TodoClosed = nil
	kFallbackTodo, ok := claimsReadingCacheKey(baseSrc(), "synth-key-1", []*entry.Entry{e1}, fallbackTodoCtx)
	if !ok || kFallbackTodo != kBase {
		t.Fatalf("fallback todo key mismatch: got %x want %x", kFallbackTodo, kBase)
	}

	// Every single context or entry change must produce a distinct key.
	cases := []struct {
		name string
		key  func() ([32]byte, bool)
	}{
		{
			name: "CorrectionsLoaded",
			key: func() ([32]byte, bool) {
				s := baseSrc()
				s.CorrectionsLoaded = false
				return claimsReadingCacheKey(s, "synth-key-1", []*entry.Entry{e1}, baseCtx)
			},
		},
		{
			name: "CorrectionsVersion",
			key: func() ([32]byte, bool) {
				s := baseSrc()
				s.CorrectionsVersion = "v1:corr-b"
				return claimsReadingCacheKey(s, "synth-key-1", []*entry.Entry{e1}, baseCtx)
			},
		},
		{
			name: "Corrections_unversioned",
			key: func() ([32]byte, bool) {
				sA := baseSrc()
				sA.CorrectionsVersion = ""
				kA, _ := claimsReadingCacheKey(sA, "synth-key-1", []*entry.Entry{e1}, baseCtx)
				sB := baseSrc()
				sB.CorrectionsVersion = ""
				sB.Corrections = []settle.ApplicabilityLogEvent{corrB}
				kB, okB := claimsReadingCacheKey(sB, "synth-key-1", []*entry.Entry{e1}, baseCtx)
				if kA == kB {
					t.Fatalf("unversioned corrections A and B collided: %x", kA)
				}
				return kB, okB
			},
		},
		{
			name: "CarrierAliases",
			key: func() ([32]byte, bool) {
				s := baseSrc()
				s.CarrierAliases = map[string][]settle.CorrectionAlias{
					"synth-key-1": {{From: "synth-old-2", Kind: settle.CorrectionAliasMerged}},
				}
				return claimsReadingCacheKey(s, "synth-key-1", []*entry.Entry{e1}, baseCtx)
			},
		},
		{
			name: "src.KnownProjects",
			key: func() ([32]byte, bool) {
				s := baseSrc()
				s.KnownProjects = []string{"orchard", "greenhouse", "pottery"}
				return claimsReadingCacheKey(s, "synth-key-1", []*entry.Entry{e1}, baseCtx)
			},
		},
		{
			name: "base.KnownProjects",
			key: func() ([32]byte, bool) {
				c := baseCtx
				c.KnownProjects = []string{"orchard", "pottery"}
				return claimsReadingCacheKey(baseSrc(), "synth-key-1", []*entry.Entry{e1}, c)
			},
		},
		{
			name: "src.MainSpaceNames",
			key: func() ([32]byte, bool) {
				s := baseSrc()
				s.MainSpaceNames = []string{"main-hall", "workshop"}
				return claimsReadingCacheKey(s, "synth-key-1", []*entry.Entry{e1}, baseCtx)
			},
		},
		{
			name: "base.MainSpaceNames",
			key: func() ([32]byte, bool) {
				c := baseCtx
				c.MainSpaceNames = []string{"workshop"}
				return claimsReadingCacheKey(baseSrc(), "synth-key-1", []*entry.Entry{e1}, c)
			},
		},
		{
			name: "src.TodoClosed",
			key: func() ([32]byte, bool) {
				s := baseSrc()
				s.TodoClosed = map[string]string{"todo-alpha": "2026-12-09"}
				c := baseCtx
				c.TodoClosed = nil
				return claimsReadingCacheKey(s, "synth-key-1", []*entry.Entry{e1}, c)
			},
		},
		{
			name: "base.TodoClosed",
			key: func() ([32]byte, bool) {
				c := baseCtx
				c.TodoClosed = map[string]string{"todo-alpha": "2026-12-11"}
				return claimsReadingCacheKey(baseSrc(), "synth-key-1", []*entry.Entry{e1}, c)
			},
		},
		{
			name: "entry_ID",
			key: func() ([32]byte, bool) {
				return claimsReadingCacheKey(baseSrc(), "synth-key-2", []*entry.Entry{e2}, baseCtx)
			},
		},
		{
			name: "entry_Members",
			key: func() ([32]byte, bool) {
				eMod := *e1
				eMod.Members = []string{"synth-m1", "synth-m3"}
				return claimsReadingCacheKey(baseSrc(), "synth-key-1", []*entry.Entry{&eMod}, baseCtx)
			},
		},
		{
			name: "base.PersonFact",
			key: func() ([32]byte, bool) {
				c := baseCtx
				c.PersonFact = true
				return claimsReadingCacheKey(baseSrc(), "synth-key-1", []*entry.Entry{e1}, c)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			k, ok := tc.key()
			if !ok {
				t.Fatalf("%s: expected valid key", tc.name)
			}
			if k == kBase {
				t.Fatalf("%s: expected key to differ from baseline %x", tc.name, kBase)
			}
		})
	}
}

func TestClaimsReadingCacheKey_LargeKnownProjectsLowAllocAndConcurrent(t *testing.T) {
	projects := make([]string, 3000)
	for i := range projects {
		projects[i] = fmt.Sprintf("synth-project-%04d", i)
	}
	spaces := []string{"main-hall", "garden-room"}
	todoClosed := map[string]string{
		"todo-1": "2026-12-01",
		"todo-2": "2026-12-02",
	}
	aliases := map[string][]settle.CorrectionAlias{
		"synth-entry-0": {{From: "synth-prev-0", Kind: settle.CorrectionAliasMerged}},
	}

	rc := NewContainerClaimsReadCache(DefaultClaimsReadCacheMaxEntries)
	src := &ClaimsSource{
		Mode:               ClaimsReadOn,
		CorrectionsLoaded:  true,
		CorrectionsVersion: "v1:large",
		CarrierAliases:     aliases,
		KnownProjects:      projects,
		MainSpaceNames:     spaces,
		TodoClosed:         todoClosed,
		ReadCache:          rc,
	}
	base := settle.ClaimsContext{
		ID:             "synth-entry-0",
		KnownProjects:  projects,
		MainSpaceNames: spaces,
		TodoClosed:     todoClosed,
	}
	e := &entry.Entry{ID: "synth-entry-0", Status: entry.Stable, Members: []string{"m-1"}}

	entries := []*entry.Entry{e}
	// Warm the pass-level source digest once.
	wantKey, ok := claimsReadingCacheKey(src, e.ID, entries, base)
	if !ok {
		t.Fatal("expected valid key")
	}

	var gotKey [32]byte
	var gotOK bool
	allocs := testing.AllocsPerRun(200, func() {
		gotKey, gotOK = claimsReadingCacheKey(src, e.ID, entries, base)
	})
	if !gotOK || gotKey != wantKey {
		t.Fatalf("unexpected key result: ok=%v key=%x", gotOK, gotKey)
	}
	if allocs > 4 {
		t.Fatalf("claimsReadingCacheKey allocated %.1f times/op with 3000 KnownProjects, want <= 4 (no O(P) rescan)", allocs)
	}

	// Concurrent reads + Clear under -race.
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				k, ok := claimsReadingCacheKey(src, e.ID, []*entry.Entry{e}, base)
				if !ok || k != wantKey {
					t.Errorf("worker %d iter %d: key mismatch", worker, i)
					return
				}
				if worker == 0 && i == 50 {
					rc.Clear()
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestIsNormalizedMainSpaceNames(t *testing.T) {
	cases := []struct {
		names []string
		want  bool
	}{
		{nil, false},
		{[]string{""}, false},
		{[]string{"main"}, true},
		{[]string{"alpha room", "main"}, true},
		{[]string{"main", "alpha room"}, false},
		{[]string{"main", "main"}, false},
		{[]string{"Main"}, false},
		{[]string{" main"}, false},
		{[]string{"main "}, false},
		{[]string{"alpha  room"}, false},
		{[]string{"alpha\troom"}, false},
	}
	for _, tc := range cases {
		if got := isNormalizedMainSpaceNames(tc.names); got != tc.want {
			t.Errorf("isNormalizedMainSpaceNames(%q) = %v, want %v", tc.names, got, tc.want)
		}
	}
}
