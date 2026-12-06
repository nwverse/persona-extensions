package history

import (
	"context"
	"fmt"
	"testing"
)

// P0-3 review fixes:
//  1. Shadow rounds must make cumulative progress across a large backlog
//     (done-marker filtering) and the later pilot/active transition must reuse
//     archived answers with zero model calls.
//  2. The bounded rank-scan window must promote an early high-priority unit
//     into the execution cut even when it sits far beyond MaxUnitsPerRun in
//     the baseline order.

func enqueueBacklog(t *testing.T, hs *Store, n int, specialIndex int, specialText string) (*fakeKB, *TypedQueue, []QueueItem) {
	t.Helper()
	kb := newFakeKB()
	q := hs.TypedQueue()
	items := make([]QueueItem, 0, n)
	for i := 0; i < n; i++ {
		day := fmt.Sprintf("2000-%02d-%01d", (i%12)+1, (i%27)+1)
		chat := fmt.Sprintf("synth-backlog-%03d", i)
		fp := fmt.Sprintf("fp-%03d", i)
		text := "09:00 Me: synthetic ordinary line about routine matters."
		if i == specialIndex && specialText != "" {
			text = specialText
		}
		kb.addDay(chat, day, []string{text}, "")
		it := QueueItem{Chat: chat, Day: day, Fingerprint: fp, Era: EraHistory, Batch: "review-test"}
		if _, err := q.EnqueueIfNew(it); err != nil {
			t.Fatalf("enqueue %s: %v", chat, err)
		}
		items = append(items, it)
	}
	return kb, q, items
}

func shadowConfig() ExecConfig {
	cfg := DefaultExecConfig()
	cfg.Mode = ModeShadow
	cfg.Now = fixedClock()
	cfg.MemorySample = func() int64 { return 100 }
	cfg.Model = &fakeCaller{answer: `{"observations":[]}`}
	return cfg
}

// TestShadowRoundsCoverBacklogWithoutDuplicates reproduces the W3 gate's
// >=200-unit shadow accumulation requirement at a smaller scale: 120 pending
// units, 50 per round, three shadow rounds must cover all 120 exactly once
// with exactly 120 model calls. A subsequent active phase reuses the archives
// (0 new model calls), commits all 120 via the sink and Acks the queue.
func TestShadowRoundsCoverBacklogWithoutDuplicates(t *testing.T) {
	hs, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const n, perRound = 120, 50
	kb, q, items := enqueueBacklog(t, hs, n, -1, "")
	cfg := shadowConfig()
	cfg.MaxUnitsPerRun = perRound
	cfg.RankScanLimit = 500
	caller := cfg.Model.(*fakeCaller)

	seenKeys := map[string]int{}
	planned := []int{}
	for round := 1; round <= 3; round++ {
		rep, rerr := RunExecute(context.Background(), ExecDeps{Store: hs, KB: kb, Queue: q, Config: cfg})
		if rerr != nil {
			t.Fatalf("shadow round %d: %v", round, rerr)
		}
		planned = append(planned, rep.Planned)
		if rep.ModelCalls != perRound && round < 3 {
			t.Errorf("round %d model calls=%d want %d", round, rep.ModelCalls, perRound)
		}
		for _, oc := range rep.Outcomes {
			if oc.Status != "shadow" {
				t.Errorf("round %d outcome %s status=%s", round, oc.Key, oc.Status)
			}
			seenKeys[oc.Key]++
		}
	}
	if got := planned; fmt.Sprint(got) != "[50 50 20]" {
		t.Fatalf("planned per round = %v, want [50 50 20]", got)
	}
	if len(seenKeys) != n {
		t.Fatalf("distinct covered keys = %d, want %d", len(seenKeys), n)
	}
	for key, count := range seenKeys {
		if count != 1 {
			t.Fatalf("key %s executed %d times (must be exactly once)", key, count)
		}
	}
	if calls := caller.calls.Load(); calls != n {
		t.Fatalf("shadow model calls = %d, want %d (no duplicate replay)", calls, n)
	}
	if pc, _ := q.PendingCount(); pc != n {
		t.Fatalf("shadow must not Ack; pending=%d want %d", pc, n)
	}
	if dc, _ := hs.ExtractDone().Count(); dc != n {
		t.Fatalf("done markers = %d distinct keys, want %d", dc, n)
	}

	// Switch to active: reuse shadow archives/done markers, zero model calls,
	// commit through the sink and Ack until the queue drains.
	sink := &memorySink{}
	activeCaller := &fakeCaller{failIfCalled: true}
	cfgA := DefaultExecConfig()
	cfgA.Mode = ModeActive
	cfgA.Now = fixedClock()
	cfgA.MemorySample = func() int64 { return 100 }
	cfgA.MaxUnitsPerRun = perRound
	cfgA.RankScanLimit = 500
	cfgA.Model = activeCaller
	cfgA.Sink = sink

	for round := 0; round < 6; round++ {
		pc, _ := q.PendingCount()
		if pc == 0 {
			break
		}
		if _, rerr := RunExecute(context.Background(), ExecDeps{Store: hs, KB: kb, Queue: q, Config: cfgA}); rerr != nil {
			t.Fatalf("active round %d: %v", round+1, rerr)
		}
	}
	if calls := activeCaller.calls.Load(); calls != 0 {
		t.Fatalf("active reuse must make 0 model calls, got %d", calls)
	}
	if commits := len(sink.snapshot()); commits != n {
		t.Fatalf("active sink commits = %d, want %d", commits, n)
	}
	if pc, _ := q.PendingCount(); pc != 0 {
		t.Fatalf("active phase left %d pending items", pc)
	}
}

// TestRunExecuteRankScanPromotesEarlyHighPriority verifies that with a 100-item
// backlog and a 10-item execution cut, a correction/event unit at baseline
// position 90 is promoted into the executed batch by the four-level ranker.
func TestRunExecuteRankScanPromotesEarlyHighPriority(t *testing.T) {
	hs, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const n, special = 100, 89
	specialText := "Wait, that is wrong — I meant I got promoted in 2015 and moved to a new city after graduation."
	kb, q, items := enqueueBacklog(t, hs, n, special, specialText)
	specialKey := QueueKey(items[special].Chat, items[special].Day, items[special].Fingerprint)

	cfg := shadowConfig()
	cfg.MaxUnitsPerRun = 10
	cfg.RankScanLimit = 500
	rep, err := RunExecute(context.Background(), ExecDeps{Store: hs, KB: kb, Queue: q, Config: cfg})
	if err != nil {
		t.Fatalf("RunExecute: %v", err)
	}
	if rep.Scanned != n {
		t.Errorf("scanned = %d, want %d", rep.Scanned, n)
	}
	if rep.Planned != 10 {
		t.Fatalf("planned = %d, want 10", rep.Planned)
	}
	found := false
	for _, oc := range rep.Outcomes {
		if oc.Key == specialKey {
			found = true
			if oc.Tier != int(TierCorrectionConflict) {
				t.Errorf("special unit tier = %d, want %d (correction)", oc.Tier, TierCorrectionConflict)
			}
		}
	}
	if !found {
		t.Fatalf("high-priority unit at baseline position %d was not promoted into the top %d: outcomes=%+v",
			special, cfg.MaxUnitsPerRun, rep.Outcomes)
	}
}
