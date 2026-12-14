package settle

import (
	"fmt"
	"reflect"
	"sync"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

func makeSynthLeafEntry(id, proj, day string) *entry.Entry {
	ev := []entry.Evidence{{
		Source:       entry.SrcAssistant,
		Ref:          "chats/synth-" + id,
		Day:          day,
		N:            1,
		Workspace:    proj,
		Who:          entry.WhoSelf,
		Role:         "user",
		SessionClass: entry.SessionDirectHuman,
		Authority:    entry.AuthDirectSelfStatement,
	}}
	cl := entry.NewClaims()
	obs, err := entry.NewClaimObs(
		entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: proj}}, Ss: entry.ClaimStated, D: true},
		"", "", "chats/synth-"+id, day, false,
		[]entry.ClaimCoord{{S: entry.SrcAssistant, Ws: proj, Cls: string(entry.SessionDirectHuman), Au: string(entry.AuthDirectSelfStatement), Ro: "user"}},
	)
	if err != nil {
		panic(err)
	}
	if _, err := cl.Observe(obs); err != nil {
		panic(err)
	}
	cl.SetSeen(ev)
	return &entry.Entry{
		ID:       id,
		Facet:    entry.Workflow,
		Kind:     entry.KindRule,
		Grain:    entry.Action,
		Status:   entry.Stable,
		Origin:   entry.Behavior,
		Text:     "【合成样例】果园仓库盘点规则 " + id,
		First:    day,
		Last:     day,
		Count:    1,
		Evidence: ev,
		Claims:   cl,
	}
}

func makeSynthColdLeaf(id, proj, day string) *entry.ColdClaimMember {
	e := makeSynthLeafEntry(id, proj, day)
	return &entry.ColdClaimMember{
		ID:     id,
		Groups: e.Claims.G,
	}
}

func TestMemberReadCacheHardCapsAndDegradationParity(t *testing.T) {
	const day = "2026-12-14"
	known := []string{"orchard-north", "orchard-south", "library-east", "kitchen-west"}
	kpSet := BindKnownProjectSet(known)
	ms := []string{"main"}
	msSet := BindMainSpaceNameSet(ms)
	ctxDigest := MemberCacheContextDigest(known, ms, nil)

	const totalLeaves = 16
	hotLeaves := make([]*entry.Entry, totalLeaves)
	coldLeaves := make([]*entry.ColdClaimMember, totalLeaves)
	for i := 0; i < totalLeaves; i++ {
		proj := known[i%len(known)]
		hotLeaves[i] = makeSynthLeafEntry(fmt.Sprintf("hot-%02d", i), proj, day)
		coldLeaves[i] = makeSynthColdLeaf(fmt.Sprintf("cold-%02d", i), proj, day)
	}
	coldFallback := &entry.ColdClaimMember{
		ID: "cold-fallback",
		Fallback: &entry.ColdClaimFallback{
			Scopes:   []entry.Scope{{Kind: entry.ScopeProject, Name: "orchard-north"}},
			Evidence: hotLeaves[0].Evidence,
		},
	}

	buildMembers := func(i int) []ClaimsMember {
		return []ClaimsMember{
			{ID: hotLeaves[i].ID, Entry: hotLeaves[i], Claims: hotLeaves[i].Claims, Born: entry.ClaimBirthChannel(hotLeaves[i])},
			{ID: coldLeaves[i].ID, ColdSummary: coldLeaves[i]},
			{ID: coldFallback.ID, ColdSummary: coldFallback},
		}
	}

	baseCtx := func(cid string, cache *MemberReadCache) ClaimsContext {
		ctx := ClaimsContext{
			ID:               cid,
			KnownProjects:    known,
			KnownProjectSet:  kpSet,
			MainSpaceNames:   ms,
			MainSpaceNameSet: msSet,
		}
		if cache != nil {
			ctx.MemberCache = cache
			ctx.MemberCacheCtxDigest = ctxDigest
		}
		return ctx
	}

	// 1. Entry-count hard cap: maxEntries = 4, verify truncation & exact parity across distinct container IDs.
	countCache := NewMemberReadCache(4, DefaultMemberReadCacheMaxBytes)
	for pass := 0; pass < 2; pass++ {
		for i := 0; i < totalLeaves; i++ {
			cid := fmt.Sprintf("container-%d-%02d", pass, i)
			members := buildMembers(i)
			got := ReadClaimsMembers(members, baseCtx(cid, countCache))
			want := ReadClaimsMembers(members, baseCtx(cid, nil))
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("count-capped MemberReadCache mismatch for %s:\ngot:  %+v\nwant: %+v", cid, got, want)
			}
		}
	}
	if gotLen := countCache.Len(); gotLen != 4 {
		t.Fatalf("countCache.Len() = %d, want exactly 4 (hard entry cap + verified truncation)", gotLen)
	}

	// 2. Byte hard cap: maxBytes = 2400, verify bytes never exceed cap and truncation occurs.
	byteCache := NewMemberReadCache(1024, 2400)
	for i := 0; i < totalLeaves; i++ {
		cid := fmt.Sprintf("byte-container-%02d", i)
		members := buildMembers(i)
		got := ReadClaimsMembers(members, baseCtx(cid, byteCache))
		want := ReadClaimsMembers(members, baseCtx(cid, nil))
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("byte-capped MemberReadCache mismatch for %s", cid)
		}
	}
	if b := byteCache.Bytes(); b <= 0 || b > 2400 {
		t.Fatalf("byteCache.Bytes() = %d, want in (0, 2400]", b)
	}
	if n := byteCache.Len(); n >= totalLeaves*2 {
		t.Fatalf("byteCache.Len() = %d, expected byte-cap truncation below %d", n, totalLeaves*2)
	}

	// 3. Concurrency safety under -race with shared leaves across distinct container IDs.
	sharedCache := NewMemberReadCache(64, DefaultMemberReadCacheMaxBytes)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < totalLeaves; i++ {
				cid := fmt.Sprintf("race-w%d-c%02d", worker, i)
				members := buildMembers(i)
				got := ReadClaimsMembers(members, baseCtx(cid, sharedCache))
				want := ReadClaimsMembers(members, baseCtx(cid, nil))
				if !reflect.DeepEqual(got, want) {
					t.Errorf("concurrent MemberReadCache mismatch for %s", cid)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	sharedCache.Clear()
	if sharedCache.Len() != 0 || sharedCache.Bytes() != 0 {
		t.Fatalf("expected Clear() to zero cache, got len=%d bytes=%d", sharedCache.Len(), sharedCache.Bytes())
	}
}

func TestNoCorrectionFastPathsAllocBounds(t *testing.T) {
	if raceEnabled {
		t.Skip("allocation bounds skipped under -race")
	}
	const day = "2026-12-14"
	known := []string{"orchard-north"}
	kpSet := BindKnownProjectSet(known)
	ms := []string{"main"}
	msSet := BindMainSpaceNameSet(ms)

	if allocs := testing.AllocsPerRun(200, func() {
		st := replayApplicabilityCorrections(nil)
		if st.placeExcludeAll || st.actorExcludeAll {
			t.Fatal("unexpected excludeAll")
		}
	}); allocs != 0 {
		t.Fatalf("replayApplicabilityCorrections(nil) allocs = %.1f, want 0", allocs)
	}

	leaf := makeSynthLeafEntry("alloc-leaf-1", "orchard-north", day)
	if allocs := testing.AllocsPerRun(200, func() {
		msOut := BuildContractMembersWithHotLookup([]*entry.Entry{leaf}, nil, nil, nil, entry.ClaimBirthChannel, true)
		if len(msOut) != 1 || msOut[0].ID != leaf.ID {
			t.Fatal("unexpected contract member")
		}
	}); allocs > 2 {
		t.Fatalf("BuildContractMembersWithHotLookup(single leaf, no corr) allocs = %.1f, want <= 2", allocs)
	}

	in := ApplicabilityInput{
		ID:               "alloc-in-1",
		Scopes:           []entry.Scope{{Kind: entry.ScopeProject, Name: "orchard-north"}},
		Evidence:         leaf.Evidence,
		KnownProjects:    known,
		KnownProjectSet:  kpSet,
		MainSpaceNames:   ms,
		MainSpaceNameSet: msSet,
	}
	if allocs := testing.AllocsPerRun(200, func() {
		app := ComputeApplicability(in)
		if app.Place.Value != TriLimited || len(app.Place.LimitedTo) != 1 {
			t.Fatalf("unexpected applicability: %+v", app)
		}
	}); allocs > 16 {
		t.Fatalf("ComputeApplicability(no corrections) allocs = %.1f, want <= 16", allocs)
	}
}
