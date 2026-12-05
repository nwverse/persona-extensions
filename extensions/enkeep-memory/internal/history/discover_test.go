package history

import (
	"context"
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func allowAllSources(string) bool { return true }

func allowOpenwechat(source string) bool {
	return source == "" || strings.EqualFold(source, "openwechat")
}

// bucketChatID returns a synthetic chat id whose stable hash lands in bucket mod for the
// given bucket, so rotation planning can be asserted deterministically.
func bucketChatID(t *testing.T, bucket, mod int) string {
	t.Helper()
	for i := 0; i < 10000; i++ {
		id := "rotation-chat-" + strconv.Itoa(i)
		if StableBucket(id, mod) == bucket {
			return id
		}
	}
	t.Fatalf("no id found for bucket %d/%d", bucket, mod)
	return ""
}

func TestRunDiscoverEndToEndShadowLoop(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	store := h2TestStore(t)

	// Dirty hints: two ids, one duplicated (merge must collapse).
	ds := store.DirtySet()
	for _, rec := range []DirtyRecord{
		{Chat: "dirty-a", What: "messages", SeenAt: now.Format(time.RFC3339Nano)},
		{Chat: "skip-c", What: "messages", SeenAt: now.Format(time.RFC3339Nano)},
		{Chat: "dirty-a", What: "messages", SeenAt: now.Add(time.Second).Format(time.RFC3339Nano)},
	} {
		if err := ds.Append(rec); err != nil {
			t.Fatal(err)
		}
	}

	kb := newFakeKB()
	bucket := NightBucket(now, RotationBuckets)
	rotID := bucketChatID(t, bucket, RotationBuckets)
	kb.chats = []KBChat{
		{ID: "dirty-a", Source: "openwechat", Updated: time.Date(2025, 6, 15, 23, 0, 0, 0, time.UTC)},
		{ID: "skip-c", Source: "lark", Updated: time.Date(2025, 6, 10, 23, 0, 0, 0, time.UTC)},
		{ID: rotID, Source: "openwechat", Updated: now.Add(-time.Hour)},
	}
	metaA := KBMeta{ID: "dirty-a", Source: "openwechat", Messages: 3, LastAt: time.Date(2025, 6, 15, 10, 0, 0, 0, time.UTC)}
	kb.metas["dirty-a"] = metaA
	kb.setChain("dirty-a", map[string][]string{
		"2025-06-14": {"09:00 Alice: older imported day"},
		"2025-06-15": {"09:00 Alice: newest imported day", "09:01 Bob: reply"},
	})
	kb.metas["skip-c"] = KBMeta{ID: "skip-c", Source: "lark", Messages: 9, LastAt: time.Date(2025, 6, 10, 9, 0, 0, 0, time.UTC)}
	kb.setChain("skip-c", map[string][]string{
		"2025-06-10": {"should never be located"},
	})
	rotLast := now.Add(-2 * time.Hour)
	kb.metas[rotID] = KBMeta{ID: rotID, Source: "openwechat", Messages: 1, LastAt: rotLast}
	// Pre-existing watermark for the rotation chat: meta unchanged -> no chain walk.
	if err := store.Watermarks().Save(map[string]ChatWatermark{
		rotID: {Messages: 1, LastAt: rotLast.Format(time.RFC3339Nano), CheckedAt: now.Add(-24 * time.Hour).Format(time.RFC3339Nano)},
	}); err != nil {
		t.Fatal(err)
	}

	covered := func(chat, day string) (bool, error) {
		return chat == "dirty-a" && day == "2025-06-14", nil
	}
	cfg := DiscoverConfig{
		Now:           now,
		DayLoc:        time.UTC,
		Horizon:       "2026-03-01",
		BatchID:       "e2e-batch",
		Shadow:        true,
		SourceAllowed: allowOpenwechat,
	}
	rep, err := RunDiscover(context.Background(), DiscoverDeps{
		KB: kb, Store: store, Config: cfg, Covered: covered,
	})
	if err != nil {
		t.Fatalf("RunDiscover: %v", err)
	}

	if rep.ListedChats != 3 {
		t.Errorf("ListedChats = %d, want 3", rep.ListedChats)
	}
	if rep.RotationBucket != bucket || rep.RotationChats < 1 {
		t.Errorf("rotation bucket=%d chats=%d (want bucket %d, >=1)", rep.RotationBucket, rep.RotationChats, bucket)
	}
	if rep.DirtyIDs != 2 || rep.DirtyHits != 2 || rep.DirtyNotListed != 0 {
		t.Errorf("dirty counts: ids=%d hits=%d notListed=%d", rep.DirtyIDs, rep.DirtyHits, rep.DirtyNotListed)
	}
	if rep.Candidates != 3 || rep.KBGets != 3 || rep.DeferredGetBudget != 0 {
		t.Errorf("planning/get counts: candidates=%d gets=%d deferred=%d", rep.Candidates, rep.KBGets, rep.DeferredGetBudget)
	}
	if rep.SourceSkipped != 1 {
		t.Errorf("SourceSkipped = %d, want 1", rep.SourceSkipped)
	}
	// ChatsChecked counts meta reads that passed the source filter and entered
	// reconciliation: dirty-a (located) and the rotation chat (unchanged); skip-c is
	// counted only in KBGets/SourceSkipped.
	if rep.KBGets != 3 || rep.ChatsChecked != 2 || rep.ChatsUnchanged != 1 || rep.ChatsLocated != 1 {
		t.Errorf("chat outcomes: gets=%d checked=%d unchanged=%d located=%d", rep.KBGets, rep.ChatsChecked, rep.ChatsUnchanged, rep.ChatsLocated)
	}
	if rep.NewDays != 2 || rep.BootstrapSkipped != 1 || rep.Enqueued != 1 || rep.AppendedDays != 0 {
		t.Errorf("day outcomes: new=%d bootstrapSkip=%d enqueued=%d appended=%d", rep.NewDays, rep.BootstrapSkipped, rep.Enqueued, rep.AppendedDays)
	}
	if rep.BudgetTruncated || rep.ChatErrors != 0 {
		t.Errorf("unexpected truncation/errors: trunc=%v errors=%d %v", rep.BudgetTruncated, rep.ChatErrors, rep.Errors)
	}
	if rep.QueuePending != 1 {
		t.Errorf("QueuePending = %d, want 1", rep.QueuePending)
	}
	if rep.DirtyRemaining != 0 || rep.DirtyCompacted != 2 {
		t.Errorf("dirty compaction: remaining=%d compacted=%d", rep.DirtyRemaining, rep.DirtyCompacted)
	}
	if rep.BytesRead <= 0 || rep.DaysProcessed != 2 {
		t.Errorf("read accounting: bytes=%d days=%d", rep.BytesRead, rep.DaysProcessed)
	}

	q := NewTypedQueue(store.QueueLog())
	pending, err := q.DequeueBatch(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 {
		t.Fatalf("pending items = %d", len(pending))
	}
	item := pending[0]
	if item.Chat != "dirty-a" || item.Day != "2025-06-15" || item.Era != EraHistory || item.Batch != "e2e-batch" || item.Source != "openwechat" {
		t.Fatalf("queued item mismatch: %+v", item)
	}

	wms, err := store.Watermarks().Load()
	if err != nil {
		t.Fatal(err)
	}
	if wm, ok := wms["dirty-a"]; !ok || wm.Messages != 3 {
		t.Fatalf("dirty-a watermark not advanced after full scan: %+v ok=%v", wm, ok)
	}
	if _, ok := wms["skip-c"]; ok {
		t.Fatal("source-skipped chat must not get a watermark")
	}
	if _, ok := wms[rotID]; !ok {
		t.Fatal("rotation unchanged chat watermark should be refreshed")
	}
	merged, err := store.DirtySet().Merged()
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) != 0 {
		t.Fatalf("dirty set should be empty after consumption: %+v", merged)
	}

	// Second round: watermarks make dirty-a/rot-b unchanged; skip-c is re-evaluated and
	// filtered again; the queue stays at one pending item (no duplicate enqueue).
	rep2, err := RunDiscover(context.Background(), DiscoverDeps{
		KB: kb, Store: store, Config: cfg, Covered: covered,
	})
	if err != nil {
		t.Fatalf("second RunDiscover: %v", err)
	}
	if rep2.Enqueued != 0 || rep2.QueuePending != 1 {
		t.Errorf("second round enqueued=%d pending=%d, want 0/1", rep2.Enqueued, rep2.QueuePending)
	}
	if rep2.SourceSkipped != 1 || rep2.ChatsLocated != 0 || rep2.ChatsUnchanged != 2 {
		t.Errorf("second round outcomes: skipped=%d located=%d unchanged=%d", rep2.SourceSkipped, rep2.ChatsLocated, rep2.ChatsUnchanged)
	}
}

func TestRunDiscoverGetBudgetDefersCandidates(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	store := h2TestStore(t)
	kb := newFakeKB()
	for i := 0; i < 3; i++ {
		id := "dirty-" + strconv.Itoa(i)
		if err := store.DirtySet().Append(DirtyRecord{Chat: id}); err != nil {
			t.Fatal(err)
		}
		day := now.Format(DayLayout)
		kb.metas[id] = KBMeta{ID: id, Source: "synthetic", Messages: 1, LastAt: now}
		kb.chats = append(kb.chats, KBChat{ID: id, Source: "synthetic", Updated: now})
		kb.setChain(id, map[string][]string{day: {"hello from " + id}})
	}
	cfg := DiscoverConfig{Now: now, DayLoc: time.UTC, MaxKBGets: 1, BatchID: "cap", SourceAllowed: allowAllSources}
	rep, err := RunDiscover(context.Background(), DiscoverDeps{KB: kb, Store: store, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Candidates != 3 || rep.KBGets != 1 || rep.DeferredGetBudget != 2 {
		t.Fatalf("cap planning: candidates=%d gets=%d deferred=%d", rep.Candidates, rep.KBGets, rep.DeferredGetBudget)
	}
	wms, _ := store.Watermarks().Load()
	if _, ok := wms["dirty-0"]; !ok {
		t.Fatal("highest-priority first id should be fully reconciled and watermarked")
	}
	if _, ok := wms["dirty-1"]; ok {
		t.Fatal("deferred chat dirty-1 must not get a watermark")
	}
	if _, ok := wms["dirty-2"]; ok {
		t.Fatal("deferred chat dirty-2 must not get a watermark")
	}
	merged, _ := store.DirtySet().Merged()
	if len(merged) != 2 {
		t.Fatalf("deferred dirty hints must survive compaction: %d", len(merged))
	}
	if rep.QueuePending != 1 {
		t.Fatalf("queue pending = %d, want 1", rep.QueuePending)
	}
}

func TestRunDiscoverBudgetTruncationKeepsWatermarkAndDirty(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	store := h2TestStore(t)
	kb := newFakeKB()
	const id = "big-chat"
	if err := store.DirtySet().Append(DirtyRecord{Chat: id}); err != nil {
		t.Fatal(err)
	}
	meta := KBMeta{ID: id, Source: "synthetic", Messages: 5, LastAt: time.Date(2025, 6, 5, 10, 0, 0, 0, time.UTC)}
	kb.metas[id] = meta
	kb.chats = []KBChat{{ID: id, Source: "synthetic", Updated: meta.LastAt}}
	kb.setChain(id, map[string][]string{
		"2025-06-01": {"day one"},
		"2025-06-02": {"day two"},
		"2025-06-03": {"day three"},
		"2025-06-04": {"day four"},
		"2025-06-05": {"day five"},
	})
	cfg := DiscoverConfig{Now: now, DayLoc: time.UTC, MaxDaysPerNight: 2, BatchID: "trunc-1", SourceAllowed: allowAllSources}
	rep1, err := RunDiscover(context.Background(), DiscoverDeps{KB: kb, Store: store, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	if !rep1.BudgetTruncated || rep1.ChatsTruncated != 1 {
		t.Fatalf("round1 should truncate: %+v", rep1)
	}
	wms, _ := store.Watermarks().Load()
	if _, ok := wms[id]; ok {
		t.Fatal("watermark must not advance for a chain stopped by budget")
	}
	merged, _ := store.DirtySet().Merged()
	if _, ok := merged[id]; !ok {
		t.Fatal("dirty hint must survive budget truncation")
	}
	if rep1.QueuePending != 2 {
		t.Fatalf("round1 queue pending = %d, want 2", rep1.QueuePending)
	}

	// Next round with the day budget lifted converges: the two scanned days are unchanged,
	// the three older days are new and enqueued; watermark and dirty set settle.
	cfg2 := cfg
	cfg2.MaxDaysPerNight = 0
	cfg2.BatchID = "trunc-2"
	rep2, err := RunDiscover(context.Background(), DiscoverDeps{KB: kb, Store: store, Config: cfg2})
	if err != nil {
		t.Fatal(err)
	}
	if rep2.BudgetTruncated || rep2.Enqueued != 3 || rep2.UnchangedDays != 2 {
		t.Fatalf("round2 convergence: %+v", rep2)
	}
	wms, _ = store.Watermarks().Load()
	if wm, ok := wms[id]; !ok || wm.Messages != 5 {
		t.Fatalf("watermark should advance after full chain: %+v ok=%v", wm, ok)
	}
	merged, _ = store.DirtySet().Merged()
	if len(merged) != 0 {
		t.Fatalf("dirty hint consumed after completion: %+v", merged)
	}
	if rep2.QueuePending != 5 {
		t.Fatalf("converged queue pending = %d, want 5", rep2.QueuePending)
	}
}

func TestRunDiscoverListAndSetupErrors(t *testing.T) {
	store := h2TestStore(t)
	kb := newFakeKB()
	kb.listErr = errors.New("kb.list unavailable")
	if _, err := RunDiscover(context.Background(), DiscoverDeps{
		KB: kb, Store: store, Config: DiscoverConfig{Now: time.Now()},
	}); err == nil {
		t.Fatal("list error must abort RunDiscover")
	}
	if _, err := RunDiscover(context.Background(), DiscoverDeps{
		Store: store, Config: DiscoverConfig{},
	}); err == nil {
		t.Fatal("missing KBReader must error")
	}
	if _, err := RunDiscover(context.Background(), DiscoverDeps{
		KB: kb, Config: DiscoverConfig{},
	}); err == nil {
		t.Fatal("missing Store must error")
	}
}

func TestRunDiscoverRepairsTornDirtyTail(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	store := h2TestStore(t)
	// Write a torn partial line directly into dirty.jsonl.
	path := store.Path("dirty.jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte(`{"chat":"torn","seen_at":"2026-12-05T01:0`)); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	kb := newFakeKB()
	rep, err := RunDiscover(context.Background(), DiscoverDeps{
		KB: kb, Store: store, Config: DiscoverConfig{Now: now, SourceAllowed: allowAllSources},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.RepairedDirtyTail {
		t.Fatal("torn dirty tail should be reported repaired")
	}
	if rep.DirtyIDs != 0 || rep.ListedChats != 0 {
		t.Fatalf("unexpected counts after repair: dirty=%d listed=%d", rep.DirtyIDs, rep.ListedChats)
	}
}
