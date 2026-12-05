package history

import (
	"context"
	"errors"
	"testing"
	"time"
)

func h2TestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func h2Cfg(now time.Time) DiscoverConfig {
	return DiscoverConfig{
		Now:     now,
		DayLoc:  time.UTC,
		Horizon: "2026-03-01",
		BatchID: "locate-batch",
	}
}

func TestLocateChatNewDaysBootstrapAndEra(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	kb := newFakeKB()
	kb.chats = []KBChat{{ID: "chat-a", Source: "openwechat", Updated: now}}
	kb.metas["chat-a"] = KBMeta{ID: "chat-a", Source: "openwechat", Messages: 3, LastAt: time.Date(2025, 6, 15, 10, 0, 0, 0, time.UTC)}
	kb.setChain("chat-a", map[string][]string{
		"2025-06-14": {"09:00 Alice: old day one"},
		"2025-06-15": {"09:00 Alice: new day two", "09:01 Bob: reply"},
	})
	store := h2TestStore(t)
	q := NewTypedQueue(store.QueueLog())
	covered := func(chat, day string) (bool, error) {
		return chat == "chat-a" && day == "2025-06-14", nil
	}
	budget := &RunBudget{}

	res, err := LocateChat(context.Background(), kb, store, q, h2Cfg(now), kb.metas["chat-a"], covered, budget, "locate-batch", now)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Complete || res.Truncated {
		t.Fatalf("result not complete: %+v", res)
	}
	if res.DaysScan != 2 || res.NewDays != 2 || res.BootstrapSkip != 1 || res.Enqueued != 1 {
		t.Fatalf("counts wrong: %+v", res)
	}
	if res.BytesRead <= 0 || budget.Days != 2 {
		t.Fatalf("budget accounting wrong: res.Bytes=%d budget.Days=%d", res.BytesRead, budget.Days)
	}
	pending, err := q.DequeueBatch(10)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 {
		t.Fatalf("queue pending = %d, want 1", len(pending))
	}
	item := pending[0]
	if item.Day != "2025-06-15" || item.Era != EraHistory || item.Source != "openwechat" || item.Batch != "locate-batch" {
		t.Fatalf("queued item wrong: %+v", item)
	}
	if item.Fingerprint == "" {
		t.Fatal("fingerprint must be set")
	}
	// Both days got fingerprint records in the monthly log.
	fpLog, err := store.DayFPLog("2025-06")
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := fpLog.Count(); n != 2 {
		t.Fatalf("dayfp records = %d, want 2", n)
	}
	// The covered day must not be in the queue.
	for _, p := range pending {
		if p.Day == "2025-06-14" {
			t.Fatal("bootstrap-covered day must not be enqueued")
		}
	}
}

func TestLocateChatSecondScanUnchanged(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	kb := newFakeKB()
	kb.metas["chat-a"] = KBMeta{ID: "chat-a", Source: "synthetic", Messages: 2, LastAt: time.Date(2025, 6, 15, 10, 0, 0, 0, time.UTC)}
	kb.setChain("chat-a", map[string][]string{
		"2025-06-15": {"09:00 Alice: hello", "09:01 Bob: hi"},
	})
	store := h2TestStore(t)
	q := NewTypedQueue(store.QueueLog())
	cfg := h2Cfg(now)

	first, err := LocateChat(context.Background(), kb, store, q, cfg, kb.metas["chat-a"], nil, &RunBudget{}, "b", now)
	if err != nil {
		t.Fatal(err)
	}
	if first.NewDays != 1 || first.Enqueued != 1 {
		t.Fatalf("first scan: %+v", first)
	}
	fpCountBefore, _ := store.DayFPLog("2025-06")
	n1, _ := fpCountBefore.Count()

	second, err := LocateChat(context.Background(), kb, store, q, cfg, kb.metas["chat-a"], nil, &RunBudget{}, "b", now)
	if err != nil {
		t.Fatal(err)
	}
	if second.UnchangedDays != 1 || second.NewDays != 0 || second.Enqueued != 0 {
		t.Fatalf("second scan must be unchanged: %+v", second)
	}
	n2, _ := fpCountBefore.Count()
	if n2 != n1 {
		t.Fatalf("unchanged rescan must not append fingerprints: %d -> %d", n1, n2)
	}
	if pending, _ := q.PendingCount(); pending != 1 {
		t.Fatalf("queue must stay at 1 pending, got %d", pending)
	}
}

func TestLocateChatAppendedDay(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	kb := newFakeKB()
	meta := KBMeta{ID: "chat-a", Source: "synthetic", Messages: 2, LastAt: time.Date(2025, 6, 15, 10, 0, 0, 0, time.UTC)}
	kb.metas["chat-a"] = meta
	kb.setChain("chat-a", map[string][]string{
		"2025-06-15": {"09:00 Alice: hello", "09:01 Bob: hi"},
	})
	store := h2TestStore(t)
	q := NewTypedQueue(store.QueueLog())
	cfg := h2Cfg(now)
	if _, err := LocateChat(context.Background(), kb, store, q, cfg, meta, nil, &RunBudget{}, "b", now); err != nil {
		t.Fatal(err)
	}
	// A new message is appended to the same day file (OWC tail-append semantics).
	meta.Messages = 3
	kb.metas["chat-a"] = meta
	kb.addDay("chat-a", "2025-06-15", []string{"09:00 Alice: hello", "09:01 Bob: hi", "09:02 Alice: one more"}, "")
	second, err := LocateChat(context.Background(), kb, store, q, cfg, meta, nil, &RunBudget{}, "b", now)
	if err != nil {
		t.Fatal(err)
	}
	if second.AppendedDays != 1 || second.Enqueued != 1 {
		t.Fatalf("appended scan: %+v", second)
	}
	pending, _ := q.Pending()
	if len(pending) != 2 {
		t.Fatalf("two fingerprints for the same day -> two queue items, got %d", len(pending))
	}
}

func TestLocateChatBudgetTruncationConverges(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	kb := newFakeKB()
	meta := KBMeta{ID: "chat-a", Source: "synthetic", Messages: 5, LastAt: time.Date(2025, 6, 5, 10, 0, 0, 0, time.UTC)}
	kb.metas["chat-a"] = meta
	kb.setChain("chat-a", map[string][]string{
		"2025-06-01": {"day one"},
		"2025-06-02": {"day two"},
		"2025-06-03": {"day three"},
		"2025-06-04": {"day four"},
		"2025-06-05": {"day five"},
	})
	store := h2TestStore(t)
	q := NewTypedQueue(store.QueueLog())
	cfg := h2Cfg(now)

	// Round 1: only 2 day reads allowed; the walk stops after the newest two days.
	budget1 := &RunBudget{MaxDays: 2}
	r1, err := LocateChat(context.Background(), kb, store, q, cfg, meta, nil, budget1, "b", now)
	if err != nil {
		t.Fatal(err)
	}
	if r1.Complete || !r1.Truncated || r1.DaysScan != 2 {
		t.Fatalf("round1 should truncate after 2 days: %+v", r1)
	}
	if n, _ := q.PendingCount(); n != 2 {
		t.Fatalf("round1 queue pending = %d, want 2", n)
	}

	// Round 2: the same MaxDays=2 budget allows two re-walks; both already-fingerprinted
	// newest days classify unchanged, then the budget blocks the third (older) day.
	budget2 := &RunBudget{MaxDays: 2}
	r2, err := LocateChat(context.Background(), kb, store, q, cfg, meta, nil, budget2, "b", now)
	if err != nil {
		t.Fatal(err)
	}
	if r2.Complete || !r2.Truncated || r2.UnchangedDays != 2 {
		t.Fatalf("round2 should re-walk two unchanged days then truncate: %+v", r2)
	}

	// Round 3: unlimited budget walks the whole chain; the three older days are new.
	r3, err := LocateChat(context.Background(), kb, store, q, cfg, meta, nil, &RunBudget{}, "b", now)
	if err != nil {
		t.Fatal(err)
	}
	if !r3.Complete || r3.Truncated {
		t.Fatalf("round3 should complete: %+v", r3)
	}
	if r3.NewDays != 3 || r3.UnchangedDays != 2 || r3.Enqueued != 3 {
		t.Fatalf("round3 counts: %+v", r3)
	}
	if n, _ := q.PendingCount(); n != 5 {
		t.Fatalf("converged queue pending = %d, want 5", n)
	}
}

func TestLocateChatStartMissingAndChainGap(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	store := h2TestStore(t)
	q := NewTypedQueue(store.QueueLog())
	cfg := h2Cfg(now)

	// Start day absent.
	kb := newFakeKB()
	meta := KBMeta{ID: "ghost", Source: "synthetic", Messages: 1, LastAt: time.Date(2025, 6, 15, 10, 0, 0, 0, time.UTC)}
	kb.metas["ghost"] = meta
	r, err := LocateChat(context.Background(), kb, store, q, cfg, meta, nil, &RunBudget{}, "b", now)
	if err != nil {
		t.Fatal(err)
	}
	if !r.StartMissing || r.Complete {
		t.Fatalf("start missing outcome: %+v", r)
	}

	// Prev link points at an unreadable day after one good day.
	kb2 := newFakeKB()
	meta2 := KBMeta{ID: "gap", Source: "synthetic", Messages: 2, LastAt: time.Date(2025, 6, 15, 10, 0, 0, 0, time.UTC)}
	kb2.metas["gap"] = meta2
	kb2.addDay("gap", "2025-06-15", []string{"newest day"}, "2025-06-14")
	kb2.dayErr["gap/2025-06-14"] = ErrDayNotFound
	r2, err := LocateChat(context.Background(), kb2, store, q, cfg, meta2, nil, &RunBudget{}, "b", now)
	if err != nil {
		t.Fatal(err)
	}
	if !r2.ChainGap || r2.Complete {
		t.Fatalf("chain gap outcome: %+v", r2)
	}

	// A cycle in prev links is detected and reported as a gap.
	kb3 := newFakeKB()
	meta3 := KBMeta{ID: "cycle", Source: "synthetic", Messages: 2, LastAt: time.Date(2025, 6, 15, 10, 0, 0, 0, time.UTC)}
	kb3.metas["cycle"] = meta3
	kb3.addDay("cycle", "2025-06-15", []string{"day a"}, "2025-06-14")
	kb3.addDay("cycle", "2025-06-14", []string{"day b"}, "2025-06-15")
	r3, err := LocateChat(context.Background(), kb3, store, q, cfg, meta3, nil, &RunBudget{}, "b", now)
	if err != nil {
		t.Fatal(err)
	}
	if !r3.ChainGap || r3.Complete {
		t.Fatalf("cycle outcome: %+v", r3)
	}
}

func TestLocateChatPropagatesReadError(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	store := h2TestStore(t)
	q := NewTypedQueue(store.QueueLog())
	kb := newFakeKB()
	meta := KBMeta{ID: "err-chat", Source: "synthetic", Messages: 1, LastAt: time.Date(2025, 6, 15, 10, 0, 0, 0, time.UTC)}
	kb.metas["err-chat"] = meta
	kb.dayErr["err-chat/2025-06-15"] = errors.New("rpc unavailable")
	_, err := LocateChat(context.Background(), kb, store, q, h2Cfg(now), meta, nil, &RunBudget{}, "b", now)
	if err == nil {
		t.Fatal("expected day read error to propagate")
	}
}
