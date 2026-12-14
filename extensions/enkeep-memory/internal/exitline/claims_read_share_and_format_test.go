package exitline

import (
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
)

func TestClaimsReadCacheRetainDefersClearUntilFinalRelease(t *testing.T) {
	const day = "2026-12-14"
	leaf := &entry.Entry{
		ID:     "synth-retain-leaf",
		Facet:  entry.Workflow,
		Kind:   entry.KindRule,
		Grain:  entry.Action,
		Status: entry.Stable,
		Origin: entry.Behavior,
		Text:   "【合成样例】花园浇水步骤一",
		First:  day,
		Last:   day,
		Count:  1,
		Evidence: []entry.Evidence{{
			Source:       entry.SrcAssistant,
			Ref:          "chats/synth-retain-1",
			Day:          day,
			N:            1,
			Workspace:    "garden-plot",
			Who:          entry.WhoSelf,
			Role:         "user",
			SessionClass: entry.SessionDirectHuman,
			Authority:    entry.AuthDirectSelfStatement,
		}},
	}
	container := &entry.Entry{
		ID:      "synth-retain-container",
		Facet:   entry.Workflow,
		Kind:    entry.KindRule,
		Grain:   entry.Class,
		Status:  entry.Stable,
		Origin:  entry.Behavior,
		Text:    "【合成样例】花园浇水总纲",
		First:   day,
		Last:    day,
		Count:   1,
		Members: []string{leaf.ID},
	}

	rc := NewContainerClaimsReadCache(64)
	known := []string{"garden-plot"}
	lookupLeaf := func(id string) *entry.Entry {
		if id == leaf.ID {
			return leaf
		}
		return nil
	}
	src := &ClaimsSource{
		Mode:              ClaimsReadOn,
		Lookup:            lookupLeaf,
		HotLookup:         lookupLeaf,
		CorrectionsLoaded: true,
		KnownProjects:     known,
		KnownProjectSet:   settle.BindKnownProjectSet(known),
		MainSpaceNames:    []string{"main"},
		MainSpaceNameSet:  settle.BindMainSpaceNameSet([]string{"main"}),
		ReadCache:         rc,
	}

	release1 := rc.Retain()
	release2 := rc.Retain()

	_ = ReadingFromEntriesResolved(src, container.ID, []*entry.Entry{container}, settle.ClaimsContext{})
	rLen, _ := rc.Len()
	mLen, _ := rc.MemberStats()
	if rLen != 1 || mLen == 0 {
		t.Fatalf("expected populated cache before Clear, got readings=%d members=%d", rLen, mLen)
	}

	// Caller Clear while 2 leases are active must defer clearing.
	rc.Clear()
	rLen, _ = rc.Len()
	if rLen != 1 {
		t.Fatalf("Clear() wiped retained cache early: readings=%d, want 1", rLen)
	}

	// Releasing first lease still keeps cache alive for second lease.
	release1()
	release1() // idempotent
	rLen, _ = rc.Len()
	if rLen != 1 {
		t.Fatalf("first Release() wiped cache with 1 lease still active: readings=%d, want 1", rLen)
	}

	// Releasing final lease immediately clears readings, folds, and member cache.
	release2()
	rLen, fLen := rc.Len()
	mLen, mBytes := rc.MemberStats()
	if rLen != 0 || fLen != 0 || mLen != 0 || mBytes != 0 {
		t.Fatalf("expected full clear after final release, got readings=%d folds=%d members=%d bytes=%d", rLen, fLen, mLen, mBytes)
	}
}

func TestClaimsReadCacheCrossPhaseKeyUnification(t *testing.T) {
	const day = "2026-12-14"
	leaf := &entry.Entry{
		ID:     "synth-phase-leaf",
		Facet:  entry.Workflow,
		Kind:   entry.KindRule,
		Grain:  entry.Action,
		Status: entry.Stable,
		Origin: entry.Behavior,
		Text:   "【合成样例】图书馆归档规则",
		First:  day,
		Last:   day,
		Count:  1,
		Evidence: []entry.Evidence{{
			Source:       entry.SrcAssistant,
			Ref:          "chats/synth-phase-1",
			Day:          day,
			N:            1,
			Workspace:    "library-wing",
			Who:          entry.WhoSelf,
			Role:         "user",
			SessionClass: entry.SessionDirectHuman,
			Authority:    entry.AuthDirectSelfStatement,
		}},
	}
	container := &entry.Entry{
		ID:      "synth-phase-container",
		Facet:   entry.Workflow,
		Kind:    entry.KindRule,
		Grain:   entry.Class,
		Status:  entry.Stable,
		Origin:  entry.Behavior,
		Text:    "【合成样例】图书馆归档合集",
		First:   day,
		Last:    day,
		Count:   1,
		Members: []string{leaf.ID},
	}

	known := []string{"library-wing"}
	kpSet := settle.BindKnownProjectSet(known)
	ms := []string{"main"}
	msSet := settle.BindMainSpaceNameSet(ms)
	todo := map[string]string{"todo-1": "2026-12-10"}

	rc := NewContainerClaimsReadCache(64)
	defer rc.Clear()
	lookupLeaf := func(id string) *entry.Entry {
		if id == leaf.ID {
			return leaf
		}
		return nil
	}
	src := &ClaimsSource{
		Mode:              ClaimsReadOn,
		Lookup:            lookupLeaf,
		HotLookup:         lookupLeaf,
		CorrectionsLoaded: true,
		KnownProjects:     known,
		KnownProjectSet:   kpSet,
		MainSpaceNames:    ms,
		MainSpaceNameSet:  msSet,
		TodoClosed:        todo,
		ReadCache:         rc,
	}

	// Phase 1 (person portraits): base carries src slices, base.ID == "".
	p1Base := settle.ClaimsContext{
		KnownProjects:    known,
		KnownProjectSet:  kpSet,
		MainSpaceNames:   ms,
		MainSpaceNameSet: msSet,
		TodoClosed:       todo,
	}
	rr1 := ReadingFromEntriesResolved(src, container.ID, []*entry.Entry{container}, p1Base)

	// Phase 2 (profileItems): empty ClaimsContext{}.
	rr2 := ReadingFromEntriesResolved(src, container.ID, []*entry.Entry{container}, settle.ClaimsContext{})

	// Phase 3 (FoldEntriesForWire): base.ID == container.ID with same slices.
	p3Base := p1Base
	p3Base.ID = container.ID
	rr3 := ReadingFromEntriesResolved(src, container.ID, []*entry.Entry{container}, p3Base)

	if !reflect.DeepEqual(rr1, rr2) || !reflect.DeepEqual(rr1, rr3) {
		t.Fatalf("cross-phase readings differ:\nrr1=%+v\nrr2=%+v\nrr3=%+v", rr1, rr2, rr3)
	}
	rLen, _ := rc.Len()
	if rLen != 1 {
		t.Fatalf("expected all 3 phases to share 1 ClaimsReadCache entry, got %d", rLen)
	}

	// Verify concurrent reads with Retain + Clear under -race.
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		rel := rc.Retain()
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			defer rel()
			var b settle.ClaimsContext
			if idx%2 == 0 {
				b = p3Base
			}
			got := ReadingFromEntriesResolved(src, container.ID, []*entry.Entry{container}, b)
			if !reflect.DeepEqual(got, rr1) {
				t.Errorf("concurrent read %d mismatch", idx)
			}
		}(i)
	}
	wg.Wait()
}

func TestToLowerASCIIFastAndFormatLineParityAndAllocs(t *testing.T) {
	samples := []string{
		"",
		"orchard-inventory-2026",
		"Orchard Inventory: Apples & Pears (Lot #42)!",
		"【合成样例】果园仓库盘点：每日清点苹果，例外：暴雨天除外。",
		"【合成样例】厨房烘焙清单：温度180C，EXCEPT: holiday schedule",
		"Café ÜBER Straße ΣΟΦΊΑ",
		"ＦＵＬＬＷＩＤＴＨ　ＡＢＣ",
		"invalid-\xff-bytes",
	}
	for _, s := range samples {
		got := toLowerASCIIFast(s)
		want := strings.ToLower(s)
		if got != want {
			t.Fatalf("toLowerASCIIFast(%q) = %q, want %q", s, got, want)
		}
	}

	item := Item{
		ID:       "synth-fmt-1",
		Lane:     "recall",
		Body:     "【合成样例】果园仓库盘点：每日清点苹果，例外：暴雨天。",
		Identity: Identity{Tier: IdentityNormal, Status: StatusActive},
		Reading: &settle.ClaimsReading{
			ID: "synth-fmt-1",
			Groups: []settle.ClaimGroupReading{{
				Group: entry.ClaimGroup{
					ID:  "g1-synth",
					Exc: "暴雨天",
				},
				App: settle.Applicability{
					Place: settle.PlaceApplicability{Value: settle.TriUnlimited},
					Actor: settle.ActorApplicability{Value: settle.TriUnstated},
					Time:  settle.TimeApplicability{Value: settle.TriUnstated},
				},
			}},
		},
	}
	opts := Options{Now: "2026-12-14", Lang: "zh", MaxBytes: 512}
	resLine := FormatLine(item, opts)
	resLines, _ := FormatLines([]Item{item}, opts)
	if len(resLines) != 1 || !reflect.DeepEqual(resLine, resLines[0]) {
		t.Fatalf("FormatLine != FormatLines:\nline:  %+v\nlines: %+v", resLine, resLines)
	}
	if !bodyAlreadyContainsException(item.Body, "暴雨天") {
		t.Fatal("expected bodyAlreadyContainsException to detect explicit Chinese cue")
	}

	if raceEnabled {
		t.Skip("allocation bounds skipped under -race")
	}
	lowerSample := "【合成样例】果园仓库盘点：每日清点apples，例外：暴雨天。"
	if allocs := testing.AllocsPerRun(200, func() {
		if got := toLowerASCIIFast(lowerSample); got != lowerSample {
			t.Fatalf("toLowerASCIIFast = %q, want %q", got, lowerSample)
		}
	}); allocs != 0 {
		t.Fatalf("toLowerASCIIFast(already lowercase ASCII+CJK) allocs = %.1f, want 0", allocs)
	}
}
