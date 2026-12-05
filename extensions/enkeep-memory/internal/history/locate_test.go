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

// locateRound runs one LocateChat round with a fresh per-round budget and a fresh monthly
// fingerprint cache (a new RunDiscover round reloads the durable dayfp logs).
func locateRound(t *testing.T, kb *fakeKB, store *Store, q *TypedQueue, cfg DiscoverConfig, meta KBMeta, wm ChatWatermark, covered CoveredFunc, maxDays int, now time.Time) *ChatLocateResult {
	t.Helper()
	budget := &RunBudget{MaxDays: maxDays}
	fp := NewDayFPCache(store)
	res, err := LocateChat(context.Background(), kb, q, cfg, meta, wm, covered, budget, fp, cfg.BatchID, now)
	if err != nil {
		t.Fatalf("LocateChat: %v", err)
	}
	return res
}

func TestLocateChatNewDaysBootstrapAndEra(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	kb := newFakeKB()
	kb.chats = []KBChat{{ID: "chat-a", Source: "openwechat", Updated: now}}
	meta := KBMeta{ID: "chat-a", Source: "openwechat", Messages: 3, LastAt: time.Date(2025, 6, 15, 10, 0, 0, 0, time.UTC)}
	kb.metas["chat-a"] = meta
	kb.setChain("chat-a", map[string][]string{
		"2025-06-14": {"09:00 Alice: older imported day"},
		"2025-06-15": {"09:00 Alice: newest imported day", "09:01 Bob: reply"},
	})
	store := h2TestStore(t)
	q := NewTypedQueue(store.QueueLog())
	covered := func(chat, day string) (bool, error) {
		return chat == "chat-a" && day == "2025-06-14", nil
	}

	res := locateRound(t, kb, store, q, h2Cfg(now), meta, ChatWatermark{}, covered, 0, now)
	if !res.Complete || res.Truncated {
		t.Fatalf("result not complete: %+v", res)
	}
	if res.DaysScan != 2 || res.NewDays != 2 || res.BootstrapSkip != 1 || res.Enqueued != 1 {
		t.Fatalf("counts wrong: %+v", res)
	}
	if res.BytesRead <= 0 {
		t.Fatalf("bytes accounting wrong: %+v", res)
	}
	if !res.WM.Scanned || res.WM.Messages != 3 || res.WM.LastAt == "" {
		t.Fatalf("completed chat must advance a scanned watermark: %+v", res.WM)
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
	fpLog, err := store.DayFPLog("2025-06")
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := fpLog.Count(); n != 2 {
		t.Fatalf("dayfp records = %d, want 2", n)
	}
	for _, p := range pending {
		if p.Day == "2025-06-14" {
			t.Fatal("bootstrap-covered day must not be enqueued")
		}
	}
}

func TestLocateChatSecondScanUnchanged(t *testing.T) {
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

	first := locateRound(t, kb, store, q, cfg, meta, ChatWatermark{}, nil, 0, now)
	if first.NewDays != 1 || first.Enqueued != 1 {
		t.Fatalf("first scan: %+v", first)
	}
	fpLog, _ := store.DayFPLog("2025-06")
	n1, _ := fpLog.Count()

	// Second round with the advanced watermark and a fresh cache reloading dayfp.
	second := locateRound(t, kb, store, q, cfg, meta, first.WM, nil, 0, now)
	if second.UnchangedDays != 1 || second.NewDays != 0 || second.Enqueued != 0 {
		t.Fatalf("second scan must be unchanged: %+v", second)
	}
	n2, _ := fpLog.Count()
	if n2 != n1 {
		t.Fatalf("unchanged rescan must not append fingerprints: %d -> %d", n1, n2)
	}
	if pending, _ := q.PendingCount(); pending != 1 {
		t.Fatalf("queue must stay at 1 pending, got %d", pending)
	}
}

func TestLocateChatAppendedDaySupersedesOldPending(t *testing.T) {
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
	first := locateRound(t, kb, store, q, cfg, meta, ChatWatermark{}, nil, 0, now)
	if first.Enqueued != 1 {
		t.Fatalf("first scan enqueued = %d", first.Enqueued)
	}

	// A new message is appended to the same day file (OWC tail-append semantics).
	meta.Messages = 3
	kb.metas["chat-a"] = meta
	kb.addDay("chat-a", "2025-06-15", []string{"09:00 Alice: hello", "09:01 Bob: hi", "09:02 Alice: one more"}, "")
	second := locateRound(t, kb, store, q, cfg, meta, first.WM, nil, 0, now)
	if second.AppendedDays != 1 || second.Enqueued != 1 || second.Superseded != 1 {
		t.Fatalf("appended scan: %+v", second)
	}
	pending, _ := q.Pending()
	if len(pending) != 1 {
		t.Fatalf("same (chat,day) must keep exactly one latest pending item, got %d: %+v", len(pending), pending)
	}
	// The surviving item must be the newest fingerprint recorded for the day.
	fpCache := NewDayFPCache(store)
	latest, ok, err := fpCache.Latest("chat-a", "2025-06-15")
	if err != nil || !ok {
		t.Fatalf("latest dayfp lookup: ok=%v err=%v", ok, err)
	}
	if pending[0].Fingerprint != latest.Fingerprint {
		t.Fatalf("surviving queue fp %q != latest dayfp %q", pending[0].Fingerprint, latest.Fingerprint)
	}
	if pending[0].Day != "2025-06-15" {
		t.Fatalf("unexpected day: %+v", pending[0])
	}
}

// TestLocateChatBudgetResumeConvergesFixedBudget is the P0-2 regression: with a fixed
// MaxDays=2 and NO budget lift between rounds, a 5-day chain converges in exactly three
// rounds scanning 2+2+1 days, following the resume checkpoint rather than re-walking the
// already fingerprinted newest days.
func TestLocateChatBudgetResumeConvergesFixedBudget(t *testing.T) {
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

	var wm ChatWatermark
	wantScans := []int{2, 2, 1}
	wantResume := []string{"2025-06-03", "2025-06-01", ""}
	for round, wantDays := range wantScans {
		res := locateRound(t, kb, store, q, cfg, meta, wm, nil, 2, now)
		if res.DaysScan != wantDays {
			t.Fatalf("round %d DaysScan=%d, want %d (res=%+v)", round+1, res.DaysScan, wantDays, res)
		}
		if res.WM.ResumeDay != wantResume[round] {
			t.Fatalf("round %d ResumeDay=%q, want %q (WM=%+v)", round+1, res.WM.ResumeDay, wantResume[round], res.WM)
		}
		if round < 2 {
			if res.Complete || !res.Truncated {
				t.Fatalf("round %d must truncate incomplete: %+v", round+1, res)
			}
			if res.WM.Scanned {
				t.Fatalf("round %d must not mark the chat scanned", round+1)
			}
		} else {
			if !res.Complete || res.Truncated {
				t.Fatalf("round 3 must complete: %+v", res)
			}
			if !res.WM.Scanned || res.WM.Messages != 5 || res.WM.ResumeDay != "" {
				t.Fatalf("final watermark must be advanced/cleared: %+v", res.WM)
			}
		}
		wm = res.WM
	}

	wantCalls := []string{
		"chat-a/2025-06-05", "chat-a/2025-06-04",
		"chat-a/2025-06-03", "chat-a/2025-06-02",
		"chat-a/2025-06-01",
	}
	if got := kb.dayCallsSnapshot(); len(got) != len(wantCalls) {
		t.Fatalf("day calls = %v, want %v", got, wantCalls)
	} else {
		for i := range wantCalls {
			if got[i] != wantCalls[i] {
				t.Fatalf("day call sequence mismatch at %d: got %v want %v (full=%v)", i, got[i], wantCalls[i], got)
			}
		}
	}
	if n, _ := q.PendingCount(); n != 5 {
		t.Fatalf("converged queue pending = %d, want 5", n)
	}
}

func TestLocateChatResumeInvalidatedByMetaChange(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	kb := newFakeKB()
	meta := KBMeta{ID: "chat-a", Source: "synthetic", Messages: 5, LastAt: time.Date(2025, 6, 5, 10, 0, 0, 0, time.UTC)}
	kb.metas["chat-a"] = meta
	kb.setChain("chat-a", map[string][]string{
		"2025-06-01": {"day one"}, "2025-06-02": {"day two"},
		"2025-06-03": {"day three"}, "2025-06-04": {"day four"},
		"2025-06-05": {"day five"},
	})
	store := h2TestStore(t)
	q := NewTypedQueue(store.QueueLog())
	cfg := h2Cfg(now)

	// Round 1 truncates after the two newest days, checkpoint at 06-03.
	r1 := locateRound(t, kb, store, q, cfg, meta, ChatWatermark{}, nil, 2, now)
	if r1.WM.ResumeDay != "2025-06-03" {
		t.Fatalf("r1 resume = %q", r1.WM.ResumeDay)
	}
	// Meta moved (a new message at the top) before the resume round: the checkpoint must be
	// discarded and the walk restart from the new top, not continue at 06-03.
	newMeta := meta
	newMeta.Messages = 6
	newMeta.LastAt = time.Date(2025, 6, 6, 9, 0, 0, 0, time.UTC)
	kb.metas["chat-a"] = newMeta
	kb.addDay("chat-a", "2025-06-06", []string{"day six new top"}, "2025-06-05")
	r2 := locateRound(t, kb, store, q, cfg, newMeta, r1.WM, nil, 0, now)
	if r2.StartDay != "2025-06-06" {
		t.Fatalf("meta change must restart at new top, StartDay=%q", r2.StartDay)
	}
	if r2.WM.Scanned != true || r2.WM.Messages != 6 {
		t.Fatalf("unlimited round completes and advances to new meta: %+v", r2.WM)
	}
}

func TestLocateChatEmptyChatCompletes(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	kb := newFakeKB()
	store := h2TestStore(t)
	q := NewTypedQueue(store.QueueLog())
	meta := KBMeta{ID: "empty-chat", Source: "synthetic"} // zero Messages + zero LastAt
	res := locateRound(t, kb, store, q, h2Cfg(now), meta, ChatWatermark{}, nil, 0, now)
	if !res.Complete || res.DaysScan != 0 || res.StartMissing {
		t.Fatalf("empty chat must complete without reading days: %+v", res)
	}
	if !res.WM.Scanned || res.WM.Messages != 0 || res.WM.LastAt != "" {
		t.Fatalf("empty chat watermark must be scanned with empty LastAt: %+v", res.WM)
	}
	if kb.dayCallCount() != 0 {
		t.Fatalf("empty chat must issue no day reads, got %d", kb.dayCallCount())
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
	r := locateRound(t, kb, store, q, cfg, meta, ChatWatermark{}, nil, 0, now)
	if !r.StartMissing || r.Complete {
		t.Fatalf("start missing outcome: %+v", r)
	}
	if r.WM != (ChatWatermark{}) {
		t.Fatalf("start-missing must preserve the prior (zero) watermark: %+v", r.WM)
	}

	// Prev link points at an unreadable day after one good day.
	kb2 := newFakeKB()
	meta2 := KBMeta{ID: "gap", Source: "synthetic", Messages: 2, LastAt: time.Date(2025, 6, 15, 10, 0, 0, 0, time.UTC)}
	kb2.metas["gap"] = meta2
	kb2.addDay("gap", "2025-06-15", []string{"newest day"}, "2025-06-14")
	kb2.dayErr["gap/2025-06-14"] = ErrDayNotFound
	r2 := locateRound(t, kb2, store, q, cfg, meta2, ChatWatermark{}, nil, 0, now)
	if !r2.ChainGap || r2.Complete {
		t.Fatalf("chain gap outcome: %+v", r2)
	}

	// A cycle in prev links is detected and reported as a gap.
	kb3 := newFakeKB()
	meta3 := KBMeta{ID: "cycle", Source: "synthetic", Messages: 2, LastAt: time.Date(2025, 6, 15, 10, 0, 0, 0, time.UTC)}
	kb3.metas["cycle"] = meta3
	kb3.addDay("cycle", "2025-06-15", []string{"day a"}, "2025-06-14")
	kb3.addDay("cycle", "2025-06-14", []string{"day b"}, "2025-06-15")
	r3 := locateRound(t, kb3, store, q, cfg, meta3, ChatWatermark{}, nil, 0, now)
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
	fp := NewDayFPCache(store)
	_, err := LocateChat(context.Background(), kb, q, h2Cfg(now), meta, ChatWatermark{}, nil, &RunBudget{}, fp, "b", now)
	if err == nil {
		t.Fatal("expected day read error to propagate")
	}
}
