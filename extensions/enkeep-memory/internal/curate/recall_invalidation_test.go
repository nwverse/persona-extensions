package curate

import (
	"slices"
	"sync/atomic"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

func TestRecallPlanColdPromotionAndInvalidation(t *testing.T) {
	for _, tc := range []struct {
		name        string
		retire      bool
		wantRescans int64
	}{
		{name: "still live promotion needs no rescan", retire: false, wantRescans: 0},
		{name: "invalidated ranked entry rescans once", retire: true, wantRescans: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, _, ids := buildRecallRoundFixture(t, 4, 160)
			reS := openRecallFixtureStore(t, dir)
			defer reS.Unlock()
			a := reS.S.Entries[ids[0]]
			if a == nil {
				t.Fatal("pending action is not hot")
			}
			var scans atomic.Int64
			reS.S.ColdStreamHook = func() { scans.Add(1) }

			plan := buildStreamingRecallPlan(reS.S, []*entry.Entry{a}, recallTop)
			base := plan.accs[a.ID]
			if base == nil || base.total <= recallAll || len(base.globalTop) == 0 {
				t.Fatalf("cold accumulator = %+v, want more than %d candidates", base, recallAll)
			}
			target := base.globalTop[0].entryID()
			cold, _ := reS.S.LookupColdBatch(map[string]bool{target: true}, false)
			e := cold[target]
			if e == nil {
				t.Fatalf("cold target %s was not found", target)
			}
			reS.S.Entries[target] = e
			if tc.retire {
				e.Status = entry.Retired
			}
			clone := base.cloneForHot(reS.S)
			if clone.total != base.total-1 {
				t.Fatalf("adjusted total = %d, want %d", clone.total, base.total-1)
			}

			scans.Store(0) // exclude the initial plan scan from the refresh assertion
			got := plan.refreshFor([]*entry.Entry{a})
			if scans.Load() != tc.wantRescans {
				t.Fatalf("cold scans after refresh = %d, want %d", scans.Load(), tc.wantRescans)
			}
			plan.Close()

			rel, err := reS.AcquireCold()
			if err != nil {
				t.Fatal(err)
			}
			defer rel()
			want := recallEntryIDs(recall(reS.S, a, recallTop))
			if !slices.Equal(recallEntryIDs(got[a.ID]), want) {
				t.Fatalf("recall after promotion/invalidation differs:\nplan=%v\nfull=%v",
					recallEntryIDs(got[a.ID]), want)
			}
		})
	}
}
