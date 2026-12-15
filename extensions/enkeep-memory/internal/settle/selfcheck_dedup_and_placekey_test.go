package settle

import (
	"cmp"
	"fmt"
	"math/rand"
	"reflect"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

func TestComparePlaceKey_ParityAndZeroAllocs(t *testing.T) {
	places := []Place{
		{},
		{System: "persona"},
		{System: "persona", Space: ""},
		{System: "persona", Space: claimsOtherSpace},
		{System: "persona", Space: claimsOtherSpace, Project: "orchard-alpha"},
		{System: "persona", Space: "orchard", Project: "orchard-alpha"},
		{System: "persona", Space: "orchard", Project: "orchard-alpha", Task: "task-01"},
		{System: "persona", Space: "orchard north", Project: "orchard-alpha"},
		{System: "persona", Space: "orchard", Project: claimsUnrelatedPlace},
		{System: "persona", Project: "orchard-alpha"},
		{System: "persona", Project: claimsUnrelatedPlace},
		{System: "  Persona ", Space: "  Orchard  North ", Project: "Orchard-Alpha"},
		{System: "notes", Space: "reading-room", Project: "shelf-1"},
		{System: "a", Space: "b", Project: "c", Task: "d"},
		{System: "a\x1fb", Space: "c", Project: "d"},
		{System: "a", Space: "b\x00x", Project: "c"},
		{System: "a", Space: "b\x1fx", Project: "c"},
		{System: "a", Space: "b", Project: "c", Task: "d\x00"},
	}

	for i, a := range places {
		for j, b := range places {
			want := cmp.Compare(placeKey(a), placeKey(b))
			got := comparePlaceKey(a, b)
			if got != want {
				t.Fatalf("comparePlaceKey(%+v [%d], %+v [%d]) = %d, want %d (keys %q vs %q)",
					a, i, b, j, got, want, placeKey(a), placeKey(b))
			}
			if placeKeyLess(a, b) != (placeKey(a) < placeKey(b)) {
				t.Fatalf("placeKeyLess(%+v, %+v) diverged from placeKey string compare", a, b)
			}
		}
	}

	if raceEnabled {
		t.Skip("allocation budget enforced without -race")
	}
	pa := Place{System: "persona", Space: "orchard", Project: "orchard-alpha", Task: "task-01"}
	pb := Place{System: "persona", Space: claimsOtherSpace, Project: "orchard-alpha", Task: "task-01"}
	allocs := testing.AllocsPerRun(200, func() {
		if comparePlaceKey(pa, pb) == 0 {
			t.Fatal("expected non-zero compare")
		}
	})
	if allocs != 0 {
		t.Fatalf("comparePlaceKey allocs = %.1f, want 0", allocs)
	}
}

func TestClaimsFoldCompressedSelfCheck_RandomizedDifferentialParity(t *testing.T) {
	const now = "2026-12-14"
	rng := rand.New(rand.NewSource(20261214))

	spaces := []string{"", "main", "greenhouse", "library", "bakery", "atelier"}
	projects := []string{"", "proj-a", "proj-b", "proj-c", "proj-d", "proj-e"}
	tasks := []string{"", "task-1", "task-2", "task-3"}
	systems := []string{SystemPersona, SystemPersona, SystemPersona, "chats", "notes"}
	actors := []ActorRole{ActorMain, ActorLeader, ActorWorker, ActorBackground}
	days := []string{"2026-12-01", "2026-12-05", "2026-12-10", "2026-12-14", "2026-12-20"}

	randPlace := func(allowSpecial bool) Place {
		sys := systems[rng.Intn(len(systems))]
		sp := spaces[rng.Intn(len(spaces))]
		pr := projects[rng.Intn(len(projects))]
		tk := ""
		if rng.Intn(4) == 0 {
			tk = tasks[rng.Intn(len(tasks))]
		}
		if allowSpecial && rng.Intn(16) == 0 {
			sp = "space\x1fsep"
		}
		return Place{System: sys, Space: sp, Project: pr, Task: tk}
	}

	for trial := 0; trial < 120; trial++ {
		nGroups := 8 + rng.Intn(72)
		if trial%15 == 0 {
			// Exercise large multi-group containers with heavy duplication + many places.
			nGroups = 120 + rng.Intn(140)
		}
		// Build a small template pool so groups contain both repeated and distinct signatures.
		templateCount := 2 + rng.Intn(10)
		if trial%7 == 0 {
			// Exercise many distinct UsedAt / LimitedTo places (including cap truncation).
			templateCount = nGroups
		}

		groups := make([]ClaimGroupReading, 0, nGroups)
		templates := make([]ClaimGroupReading, templateCount)
		includeTimed := rng.Intn(3) == 0
		includeExcl := rng.Intn(3) == 0
		includeActor := rng.Intn(3) == 0
		supersede := rng.Intn(4) == 0

		for ti := 0; ti < templateCount; ti++ {
			var g ClaimGroupReading
			g.Group.ID = fmt.Sprintf("g-t%03d-i%03d", trial, ti)
			direct := rng.Intn(3) == 0
			g.Group.K.D = direct
			if direct {
				g.Group.K.Ss = entry.ClaimStated
			} else {
				g.Group.K.Ss = entry.ClaimDefaulted
			}
			d := days[rng.Intn(len(days))]
			g.Group.U = []entry.ClaimUnit{{
				R: fmt.Sprintf("chats/synth-%03d", ti),
				X: []entry.ClaimUnitCoord{{I: 0, D: d + ":0"}},
			}}
			if direct && rng.Intn(3) == 0 {
				g.Group.U[0].C = d + ":0"
			}
			g.Group.P = []entry.ClaimCoord{{S: entry.SrcAssistant}}
			g.Input.ID = fmt.Sprintf("synth-e-%03d#%s", trial, g.Group.ID)
			g.Input.MainSpaceNames = []string{"main"}
			g.Input.MainSpaceNameSet = BindMainSpaceNameSet(g.Input.MainSpaceNames)

			pa := PlaceApplicability{}
			if rng.Intn(2) == 0 {
				pa.MainRootSystems = []string{SystemPersona}
			}
			modePick := rng.Intn(10)
			switch {
			case modePick < 5:
				pa.Value = TriUnstated
				uCount := rng.Intn(3)
				for k := 0; k < uCount; k++ {
					pa.UsedAt = append(pa.UsedAt, randPlace(true))
				}
				if len(pa.UsedAt) > 0 && rng.Intn(2) == 0 {
					g.App.Citations = []Citation{{System: pa.UsedAt[0].System, Place: pa.UsedAt[0]}}
				}
			case modePick < 9:
				pa.Value = TriLimited
				lCount := 1 + rng.Intn(2)
				for k := 0; k < lCount; k++ {
					p := randPlace(false)
					if p.Space == "" && p.Project == "" && p.Task == "" {
						p.Project = "proj-a"
					}
					pa.LimitedTo = append(pa.LimitedTo, p)
				}
				if rng.Intn(2) == 0 {
					pa.UsedAt = append(pa.UsedAt, randPlace(false))
				}
			default:
				pa.Value = TriUnlimited
			}
			if includeExcl && rng.Intn(4) == 0 {
				xp := randPlace(false)
				if xp.Space != "" || xp.Project != "" {
					pa.NotApplicableAt = append(pa.NotApplicableAt, xp)
					if rng.Intn(3) == 0 {
						wp := xp
						wp.Task = "task-1"
						pa.WidenedTo = append(pa.WidenedTo, wp)
					}
				}
			}
			if includeExcl && rng.Intn(12) == 0 {
				pa.ExcludeAll = true
				if rng.Intn(2) == 0 {
					pa.WidenedTo = append(pa.WidenedTo, randPlace(false))
				}
			}

			aa := ActorApplicability{Value: TriUnstated}
			if includeActor && rng.Intn(3) == 0 {
				aa.Value = TriLimited
				aa.LimitedTo = []ActorRole{actors[rng.Intn(len(actors))]}
			}
			if includeActor && rng.Intn(6) == 0 {
				aa.Excluded = []ActorRole{actors[rng.Intn(len(actors))]}
			}

			ta := TimeApplicability{Value: TriUnstated}
			if includeTimed && rng.Intn(3) == 0 {
				ta.Value = TriLimited
				switch rng.Intn(3) {
				case 0:
					ta.Vt = &entry.ValidTime{F: "2026-12-01", T: "2026-12-31"}
				case 1:
					ta.Vt = &entry.ValidTime{F: "2026-11-01", T: "2026-12-05"}
				default:
					ta.Vt = &entry.ValidTime{F: "2026-12-20", T: "2027-01-10"}
				}
			}
			g.App.Place = pa
			g.App.Actor = aa
			g.App.Time = ta
			templates[ti] = g
		}

		for gi := 0; gi < nGroups; gi++ {
			g := templates[gi%templateCount]
			g.Group.ID = fmt.Sprintf("g-%03d-%03d", trial, gi)
			groups = append(groups, g)
		}

		reading := ClaimsReading{
			ID:        fmt.Sprintf("synth-rand-%03d", trial),
			Groups:    groups,
			supersede: supersede,
		}
		for _, hubReinc := range []bool{false, true} {
			got := FoldForWire(reading, nil, now, hubReinc)
			want := FoldForWireWithFullSelfCheck(reading, nil, now, hubReinc)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("trial %d (nGroups=%d, supersede=%v, hubReinc=%v) diverged:\ngot:  %+v\nwant: %+v",
					trial, nGroups, supersede, hubReinc, got, want)
			}
		}
	}
}

func TestClaimGroupInputAndBuildContractMembers_ParityAndAllocCaps(t *testing.T) {
	const day = "2026-12-14"
	known := []string{"orchard-north", "orchard-south", "library-east"}
	kpSet := BindKnownProjectSet(known)
	ms := []string{"main"}
	msSet := BindMainSpaceNameSet(ms)

	// 1. Multi-coordinate ClaimGroupInput parity (single-pass FillCoordLastDays vs CoordDays).
	cl := entry.NewClaims()
	for i, ws := range []string{"orchard-north", "orchard-south", "library-east"} {
		obs, err := entry.NewClaimObs(
			entry.ClaimKey{
				Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "orchard-north"}},
				Ss: entry.ClaimStated,
				D:  true,
				To: []string{"worker"},
				T:  &entry.ClaimTime{F: "2026-12-01", U: "2027-01-15", Todo: "synth-todo-9", H: "months"},
			},
			"when inspecting shelves", "",
			fmt.Sprintf("chats/synth-cgi-%02d", i),
			fmt.Sprintf("2026-12-0%d", i+1),
			false,
			[]entry.ClaimCoord{{S: entry.SrcAssistant, Ws: ws, Sp: "main", Cls: string(entry.SessionDirectHuman), Au: string(entry.AuthDirectSelfStatement), Ro: "user"}},
		)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cl.Observe(obs); err != nil {
			t.Fatal(err)
		}
	}
	ctx := ClaimsContext{
		ID:               "synth-cgi-host",
		KnownProjects:    known,
		KnownProjectSet:  kpSet,
		MainSpaceNames:   ms,
		MainSpaceNameSet: msSet,
		TodoClosed:       map[string]string{"synth-todo-9": "2026-12-20"},
	}
	g := cl.G[0]
	in := ClaimGroupInput(g, ctx)
	if len(in.Evidence) != len(g.P) {
		t.Fatalf("ClaimGroupInput Evidence len = %d, want %d", len(in.Evidence), len(g.P))
	}
	for i := range g.P {
		_, wantLast := g.CoordDays(i)
		if in.Evidence[i].Day != wantLast {
			t.Fatalf("Evidence[%d].Day = %q, want %q", i, in.Evidence[i].Day, wantLast)
		}
	}

	// 2. BuildContractMembersWithHotLookup parity for large containers (>16 members)
	//    with both in-order ColdClaims (cursor fast path) and out-of-order ColdClaims (map fallback).
	memberIDs := make([]string, 24)
	coldInOrder := make([]entry.ColdClaimMember, 0, 20)
	hotMap := map[string]*entry.Entry{}
	for i := 0; i < 24; i++ {
		mid := fmt.Sprintf("synth-wire-m-%02d", i)
		memberIDs[i] = mid
		if i%6 == 0 {
			e := makeSynthLeafEntry(mid, known[i%len(known)], day)
			hotMap[mid] = e
		} else {
			coldInOrder = append(coldInOrder, *makeSynthColdLeaf(mid, known[i%len(known)], day))
		}
	}
	coldReversed := make([]entry.ColdClaimMember, len(coldInOrder))
	for i := range coldInOrder {
		coldReversed[len(coldInOrder)-1-i] = coldInOrder[i]
	}

	containerInOrder := &entry.Entry{
		ID:      "synth-cont-inorder",
		Facet:   entry.Workflow,
		Kind:    entry.KindRule,
		Grain:   entry.Class,
		Status:  entry.Stable,
		Origin:  entry.Behavior,
		Text:    "【合成样例】顺序冷摘要容器",
		First:   day,
		Last:    day,
		Count:   24,
		Members: memberIDs,
		MemberSummary: &entry.MemberSummary{
			ColdClaimsVersion: entry.ColdClaimsSummaryVersion,
			ColdClaims:        coldInOrder,
		},
	}
	containerReversed := *containerInOrder
	containerReversed.ID = "synth-cont-reversed"
	containerReversed.MemberSummary = &entry.MemberSummary{
		ColdClaimsVersion: entry.ColdClaimsSummaryVersion,
		ColdClaims:        coldReversed,
	}
	hotMap[containerInOrder.ID] = containerInOrder
	hotMap[containerReversed.ID] = &containerReversed
	hotLookup := func(id string) *entry.Entry { return hotMap[id] }

	mInOrder := BuildContractMembersWithHotLookup([]*entry.Entry{containerInOrder}, hotLookup, hotLookup, nil, entry.ClaimBirthChannel, true)
	mReversed := BuildContractMembersWithHotLookup([]*entry.Entry{&containerReversed}, hotLookup, hotLookup, nil, entry.ClaimBirthChannel, true)
	if len(mInOrder) != 1 || len(mReversed) != 1 || len(mInOrder[0].Members) != 24 || len(mReversed[0].Members) != 24 {
		t.Fatalf("unexpected member counts: inOrder=%d reversed=%d", len(mInOrder[0].Members), len(mReversed[0].Members))
	}
	for i := range mInOrder[0].Members {
		if mInOrder[0].Members[i].ID != mReversed[0].Members[i].ID {
			t.Fatalf("member[%d] ID mismatch: inOrder=%q reversed=%q", i, mInOrder[0].Members[i].ID, mReversed[0].Members[i].ID)
		}
	}

	// 3. Trimmed hot-path read produces identical FoldForWire and MatchClaims as uncached full read.
	cache := NewMemberReadCache(128, DefaultMemberReadCacheMaxBytes)
	ctxDigest := MemberCacheContextDigest(known, ms, nil)
	isRes := func(e *entry.Entry) bool { return e != nil && hotMap[e.ID] == e }
	cachedCtx := ctx
	cachedCtx.MemberCache = cache
	cachedCtx.MemberCacheCtxDigest = ctxDigest
	cachedCtx.MemberCacheResident = isRes
	rCached := ReadClaimsMembers(mInOrder, cachedCtx)
	rUncached := ReadClaimsMembers(mInOrder, ctx)
	if !reflect.DeepEqual(FoldForWire(rCached, nil, day, true), FoldForWire(rUncached, nil, day, true)) {
		t.Fatal("trimmed cached ReadClaimsMembers FoldForWire diverged from uncached")
	}

	if raceEnabled {
		t.Skip("allocation budget enforced without -race")
	}
	// Verify in-order container build avoids per-call coldByRef map allocation
	// (strictly fewer allocations than the out-of-order map fallback and under cap).
	inOrderTops := []*entry.Entry{containerInOrder}
	reversedTops := []*entry.Entry{&containerReversed}
	allocsInOrder := testing.AllocsPerRun(50, func() {
		msOut := BuildContractMembersWithHotLookup(inOrderTops, hotLookup, hotLookup, nil, entry.ClaimBirthChannel, true)
		if len(msOut) != 1 || len(msOut[0].Members) != 24 {
			t.Fatal("unexpected member count")
		}
	})
	allocsReversed := testing.AllocsPerRun(50, func() {
		msOut := BuildContractMembersWithHotLookup(reversedTops, hotLookup, hotLookup, nil, entry.ClaimBirthChannel, true)
		if len(msOut) != 1 || len(msOut[0].Members) != 24 {
			t.Fatal("unexpected member count")
		}
	})
	if allocsInOrder >= allocsReversed {
		t.Fatalf("in-order ColdClaims cursor path allocs (%.1f) not lower than out-of-order map fallback (%.1f)", allocsInOrder, allocsReversed)
	}
	if allocsInOrder > 18 {
		t.Fatalf("BuildContractMembersWithHotLookup(24 members, in-order ColdClaims) allocs = %.1f, want <= 18", allocsInOrder)
	}
}

func TestClaimsFoldCompressedSelfCheck_TimedTieBreakPreservesFirstDayAndID(t *testing.T) {
	const now = "2026-12-14"
	makeTimedGroup := func(id string, firstDay, lastDay string, vt *entry.ValidTime, excl, widen []Place) ClaimGroupReading {
		var u []entry.ClaimUnit
		if firstDay == lastDay {
			u = []entry.ClaimUnit{{
				R: "chats/synth-tie-1",
				X: []entry.ClaimUnitCoord{{I: 0, D: lastDay + ":0"}},
			}}
		} else {
			u = []entry.ClaimUnit{
				{R: "chats/synth-tie-1", X: []entry.ClaimUnitCoord{{I: 0, D: firstDay + ":0"}}},
				{R: "chats/synth-tie-2", X: []entry.ClaimUnitCoord{{I: 0, D: lastDay + ":0"}}},
			}
		}
		g := ClaimGroupReading{
			Group: entry.ClaimGroup{
				ID: id,
				K:  entry.ClaimKey{Ss: entry.ClaimStated, D: true},
				P:  []entry.ClaimCoord{{S: entry.SrcAssistant}},
				U:  u,
			},
			Input: ApplicabilityInput{
				ID:               "synth-tie#" + id,
				MainSpaceNames:   []string{"main"},
				MainSpaceNameSet: BindMainSpaceNameSet([]string{"main"}),
			},
			App: Applicability{
				Place: PlaceApplicability{
					Value:           TriUnstated,
					NotApplicableAt: excl,
					WidenedTo:       widen,
				},
				Actor: ActorApplicability{Value: TriUnstated},
				Time:  TimeApplicability{Value: TriLimited, Vt: vt},
			},
		}
		return g
	}

	activeVT := &entry.ValidTime{F: "2026-12-01", T: "2026-12-31"}
	expiredVT := &entry.ValidTime{F: "2026-11-01", T: "2026-12-05"}
	exclSpace := []Place{{System: SystemPersona, Space: "orchard"}}
	widenProj := []Place{{System: SystemPersona, Space: "orchard", Project: "orchard-north"}}
	reincCorrs := []ClaimsCorrection{
		{
			Event: ApplicabilityCorrection{
				ID:    "synth-c-excl",
				Type:  ApplicabilityNotHere,
				Place: &Place{System: SystemPersona, Space: "orchard"},
				At:    "2026-12-06",
			},
		},
		{
			Event: ApplicabilityCorrection{
				ID:    "synth-c-reinc",
				Type:  ApplicabilityHereToo,
				Place: &Place{System: SystemPersona, Space: "orchard", Project: "orchard-north"},
				At:    "2026-12-07",
			},
		},
	}

	cases := []struct {
		name   string
		groups []ClaimGroupReading
		corrs  []ClaimsCorrection
	}{
		{
			name: "D_active_E_expired_D_active_same_day",
			groups: []ClaimGroupReading{
				makeTimedGroup("g-1", "2026-12-05", "2026-12-05", activeVT, nil, nil),
				makeTimedGroup("g-2", "2026-12-05", "2026-12-05", expiredVT, nil, nil),
				makeTimedGroup("g-3", "2026-12-05", "2026-12-05", activeVT, nil, nil),
			},
		},
		{
			name: "D_expired_E_active_D_expired_same_day",
			groups: []ClaimGroupReading{
				makeTimedGroup("g-1", "2026-12-05", "2026-12-05", expiredVT, nil, nil),
				makeTimedGroup("g-2", "2026-12-05", "2026-12-05", activeVT, nil, nil),
				makeTimedGroup("g-3", "2026-12-05", "2026-12-05", expiredVT, nil, nil),
			},
		},
		{
			name: "D_expired_E_active_D_expired_with_reincluded",
			groups: []ClaimGroupReading{
				makeTimedGroup("g-1", "2026-12-05", "2026-12-05", expiredVT, exclSpace, widenProj),
				makeTimedGroup("g-2", "2026-12-05", "2026-12-05", activeVT, exclSpace, widenProj),
				makeTimedGroup("g-3", "2026-12-05", "2026-12-05", expiredVT, exclSpace, widenProj),
			},
			corrs: reincCorrs,
		},
		{
			name: "D_active_E_expired_D_active_with_reincluded",
			groups: []ClaimGroupReading{
				makeTimedGroup("g-1", "2026-12-05", "2026-12-05", activeVT, exclSpace, widenProj),
				makeTimedGroup("g-2", "2026-12-05", "2026-12-05", expiredVT, exclSpace, widenProj),
				makeTimedGroup("g-3", "2026-12-05", "2026-12-05", activeVT, exclSpace, widenProj),
			},
			corrs: reincCorrs,
		},
		{
			name: "firstDay_tiebreak_distinct_firstDay",
			groups: []ClaimGroupReading{
				makeTimedGroup("g-9", "2026-12-01", "2026-12-05", activeVT, nil, nil),
				makeTimedGroup("g-5", "2026-12-03", "2026-12-05", expiredVT, nil, nil),
				makeTimedGroup("g-1", "2026-12-04", "2026-12-05", activeVT, nil, nil),
			},
		},
	}

	for _, tc := range cases {
		reading := ClaimsReading{ID: "synth-tie-" + tc.name, Groups: tc.groups}
		for _, hubReinc := range []bool{false, true} {
			got := FoldForWire(reading, tc.corrs, now, hubReinc)
			want := FoldForWireWithFullSelfCheck(reading, tc.corrs, now, hubReinc)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("%s (hubReinc=%v) diverged:\ngot:  %+v\nwant: %+v", tc.name, hubReinc, got, want)
			}
		}
	}
}
