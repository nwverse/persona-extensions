package curate

import (
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func buildRecallRoundFixture(t *testing.T, actionCount, coldCount int) (dir, day string, actionIDs []string) {
	t.Helper()
	t.Setenv("ENKEEP_COLD_TIER", "on")
	dir = t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	day = "2026-12-20"
	st.Lock()
	types := []string{"review", "release", "testing", "planning"}
	for i := 0; i < coldCount; i++ {
		cls := synthTieredClass(entry.Workflow, types[i%len(types)],
			fmt.Sprintf("synthetic library workflow class %04d verify checks", i),
			fmt.Sprintf("during phase %d", i%7), "run the deterministic check", "library",
			entry.Dormant, "2026-08-01", 1+(i%9))
		st.S.Entries[cls.ID] = cls
	}
	for i := 0; i < 24; i++ {
		cls := synthTieredClass(entry.Workflow, types[i%len(types)],
			fmt.Sprintf("synthetic hot kitchen workflow class %02d verify checks", i),
			"during review", "check the pantry first", "kitchen",
			entry.Stable, day, 2+i)
		st.S.Entries[cls.ID] = cls
	}
	for i := 0; i < actionCount; i++ {
		a := synthTieredAction(entry.Workflow, types[i%len(types)],
			fmt.Sprintf("pending garden consolidation action %03d verify checks", i),
			fmt.Sprintf("during phase %d", i%5), "record the garden result", "garden",
			fmt.Sprintf("chats/garden-round-%03d", i), day, entry.Candidate)
		a.Flags = []string{"durable"}
		st.S.Entries[a.ID] = a
		actionIDs = append(actionIDs, a.ID)
	}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	if err := st.Retier(day); err != nil {
		t.Fatal(err)
	}
	st.Unlock()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	return dir, day, actionIDs
}

func openRecallFixtureStore(t *testing.T, dir string) *store.Store {
	t.Helper()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Lock()
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func recallEntryIDs(entries []*entry.Entry) []string {
	ids := make([]string, len(entries))
	for i, e := range entries {
		ids[i] = e.ID
	}
	return ids
}

func TestStreamingRecallRoundsMatchFullCorpusAndCutScans(t *testing.T) {
	const actionCount = 96
	dir, _, actionIDs := buildRecallRoundFixture(t, actionCount, 700)

	reS, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	reS.Lock()
	var scans atomic.Int64
	reS.S.ColdStreamHook = func() { scans.Add(1) }
	actions := make([]*entry.Entry, 0, actionCount)
	for _, id := range actionIDs {
		a := reS.S.Entries[id]
		if a == nil {
			t.Fatalf("pending action %s was unexpectedly tiered cold", id)
		}
		actions = append(actions, a)
	}

	got := map[string][]string{}
	roundStarts := 0
	for start := 0; start < len(actions); start += consolidateRecallRoundActions {
		roundStarts++
		end := min(start+consolidateRecallRoundActions, len(actions))
		p := buildStreamingRecallPlan(reS.S, actions[start:end], recallTop)
		for _, acc := range p.accs {
			if len(acc.globalTop) > recallAll {
				t.Fatalf("global top kept %d candidates, want <= %d", len(acc.globalTop), recallAll)
			}
			for _, sc := range acc.globalTop {
				if sc.e != nil {
					t.Fatal("compact cold plan retained a decoded entry pointer")
				}
			}
			for _, xs := range acc.byType {
				if len(xs) > acc.sameLimit {
					t.Fatalf("per-type top kept %d candidates, want <= %d", len(xs), acc.sameLimit)
				}
				for _, sc := range xs {
					if sc.e != nil {
						t.Fatal("compact per-type list retained a decoded entry pointer")
					}
				}
			}
		}
		for b := start; b < end; b += consolidateBatchItems {
			be := min(b+consolidateBatchItems, end)
			for id, entries := range p.recalledFor(actions[b:be]) {
				got[id] = recallEntryIDs(entries)
			}
		}
		p.Close()
	}
	newScans := scans.Load()
	if want := int64(roundStarts); newScans != want {
		t.Fatalf("cold scans for %d-action rounds = %d, want %d", actionCount, newScans, want)
	}

	scans.Store(0)
	for b := 0; b < len(actions); b += consolidateBatchItems {
		be := min(b+consolidateBatchItems, len(actions))
		_ = recallStreamingBatch(reS.S, actions[b:be], recallTop)
	}
	oldScans := scans.Load()
	if want := int64(actionCount / consolidateBatchItems); oldScans != want {
		t.Fatalf("per-batch cold scans = %d, want %d", oldScans, want)
	}
	if newScans*2 > oldScans {
		t.Fatalf("round scans %d are not significantly below per-batch scans %d", newScans, oldScans)
	}
	reS.Unlock()
	if err := reS.Close(); err != nil {
		t.Fatal(err)
	}

	reF, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	reF.Lock()
	rel, err := reF.AcquireCold()
	if err != nil {
		t.Fatal(err)
	}
	defer rel()
	defer reF.Unlock()
	for _, a := range actions {
		want := recallEntryIDs(recall(reF.S, a, recallTop))
		if !slices.Equal(got[a.ID], want) {
			t.Fatalf("recall mismatch for %s:\nround=%v\nfull =%v", a.ID, got[a.ID], want)
		}
	}
}

func TestStreamingRecallPlansConcurrentAndRaceFree(t *testing.T) {
	const actionCount = 48
	dir, _, actionIDs := buildRecallRoundFixture(t, actionCount, 300)
	reS, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	reS.Lock()
	defer reS.Unlock()
	actions := make([]*entry.Entry, 0, actionCount)
	for _, id := range actionIDs {
		actions = append(actions, reS.S.Entries[id])
	}

	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for worker := 0; worker < 4; worker++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			start := (i * len(actions)) / 4
			end := ((i + 1) * len(actions)) / 4
			p := buildStreamingRecallPlan(reS.S, actions[start:end], recallTop)
			defer p.Close()
			got := p.recalledFor(actions[start:end])
			if len(got) != end-start {
				errs <- fmt.Errorf("worker %d returned %d recalls for %d actions", i, len(got), end-start)
			}
		}(worker)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}
