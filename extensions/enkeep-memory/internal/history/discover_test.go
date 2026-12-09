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

// allowOpenwechat is the STRICT matcher used by the app's HistoryLaneConfig.SourceAllowed
// with Sources=["openwechat"]: an empty source does NOT match a restrictive allow-list.
func allowOpenwechat(source string) bool {
	return strings.EqualFold(source, "openwechat")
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
		// skip-c carries its disallowed source on the LIST row: it must be filtered at
		// planning with zero kb.get.
		{ID: "skip-c", Source: "lark", Updated: time.Date(2025, 6, 10, 23, 0, 0, 0, time.UTC)},
		{ID: rotID, Source: "openwechat", Updated: now.Add(-time.Hour)},
	}
	metaA := KBMeta{ID: "dirty-a", Source: "openwechat", Messages: 3, LastAt: time.Date(2025, 6, 15, 10, 0, 0, 0, time.UTC)}
	kb.metas["dirty-a"] = metaA
	kb.setChain("dirty-a", map[string][]string{
		"2025-06-14": {"09:00 SynthPol: older imported day"},
		"2025-06-15": {"09:00 SynthPol: newest imported day", "09:01 Rho: reply"},
	})
	kb.metas["skip-c"] = KBMeta{ID: "skip-c", Source: "lark", Messages: 9, LastAt: time.Date(2025, 6, 10, 9, 0, 0, 0, time.UTC)}
	kb.setChain("skip-c", map[string][]string{
		"2025-06-10": {"should never be located"},
	})
	rotLast := now.Add(-2 * time.Hour)
	kb.metas[rotID] = KBMeta{ID: rotID, Source: "openwechat", Messages: 1, LastAt: rotLast}
	// Pre-existing scanned watermark for the rotation chat: meta unchanged -> no chain walk.
	if err := store.Watermarks().Save(map[string]ChatWatermark{
		rotID: {Messages: 1, LastAt: rotLast.Format(time.RFC3339Nano), CheckedAt: now.Add(-24 * time.Hour).Format(time.RFC3339Nano), Source: "openwechat", Scanned: true},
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
	// skip-c is removed at planning by its list source, so only two candidates reach the
	// get cap and exactly two kb.get calls happen (skip-c never read).
	if rep.Candidates != 2 || rep.KBGets != 2 || rep.DeferredGetBudget != 0 {
		t.Errorf("planning/get counts: candidates=%d gets=%d deferred=%d", rep.Candidates, rep.KBGets, rep.DeferredGetBudget)
	}
	if got := kb.getCallsSnapshot(); len(got) != 2 {
		t.Errorf("kb.get calls = %v, want exactly the two allowed chats", got)
	}
	for _, id := range kb.getCallsSnapshot() {
		if id == "skip-c" {
			t.Fatal("source-disallowed list chat must not be kb.get")
		}
	}
	if rep.SourceSkipped != 1 {
		t.Errorf("SourceSkipped = %d, want 1", rep.SourceSkipped)
	}
	if rep.ChatsChecked != 2 || rep.ChatsUnchanged != 1 || rep.ChatsLocated != 1 {
		t.Errorf("chat outcomes: checked=%d unchanged=%d located=%d", rep.ChatsChecked, rep.ChatsUnchanged, rep.ChatsLocated)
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

	q := store.TypedQueue()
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
	if wm, ok := wms["dirty-a"]; !ok || wm.Messages != 3 || !wm.Scanned {
		t.Fatalf("dirty-a watermark not advanced after full scan: %+v ok=%v", wm, ok)
	}
	// The source-skipped chat gets a lightweight marker (Source+CheckedAt, Scanned=false).
	if wm, ok := wms["skip-c"]; !ok || wm.Source != "lark" || wm.Scanned || wm.Messages != 0 {
		t.Fatalf("skip-c must have a lightweight source-skip marker: %+v ok=%v", wm, ok)
	}
	if wm, ok := wms[rotID]; !ok || !wm.Scanned {
		t.Fatalf("rotation unchanged chat watermark should be scanned: %+v ok=%v", wm, ok)
	}
	merged, err := store.DirtySet().Merged()
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) != 0 {
		t.Fatalf("dirty set should be empty after consumption: %+v", merged)
	}

	// Second round: the lark chat is again filtered from its list source with zero gets;
	// the two allowed chats are unchanged; the queue stays at one pending item.
	rep2, err := RunDiscover(context.Background(), DiscoverDeps{
		KB: kb, Store: store, Config: cfg, Covered: covered,
	})
	if err != nil {
		t.Fatalf("second RunDiscover: %v", err)
	}
	if rep2.Enqueued != 0 || rep2.QueuePending != 1 {
		t.Errorf("second round enqueued=%d pending=%d, want 0/1", rep2.Enqueued, rep2.QueuePending)
	}
	if rep2.SourceSkipped != 1 || rep2.ChatsLocated != 0 || rep2.ChatsUnchanged != 2 || rep2.KBGets != 2 {
		t.Errorf("second round outcomes: skipped=%d located=%d unchanged=%d gets=%d",
			rep2.SourceSkipped, rep2.ChatsLocated, rep2.ChatsUnchanged, rep2.KBGets)
	}
	for _, id := range kb.getCallsSnapshot() {
		if id == "skip-c" {
			t.Fatal("skip-c must never be kb.get across rounds")
		}
	}
}

// TestRunDiscoverSourcePreFilterStarvation is the check production regression: with a
// restrictive source allow-list and hundreds of out-of-scope listed chats, the in-scope
// dirty chat must be located and enqueued while the out-of-scope chats cost zero kb.get
// and get lightweight skip watermarks instead of occupying the 400-get cap forever.
func TestRunDiscoverSourcePreFilterStarvation(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	store := h2TestStore(t)
	kb := newFakeKB()
	const outOfScope = 500
	for i := 0; i < outOfScope; i++ {
		id := "github-" + strconv.Itoa(i)
		kb.chats = append(kb.chats, KBChat{ID: id, Source: "github", Updated: now})
	}
	const inScope = "owc-history-1"
	if err := store.DirtySet().Append(DirtyRecord{Chat: inScope, SeenAt: now.Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	inMeta := KBMeta{ID: inScope, Source: "openwechat", Messages: 1, LastAt: time.Date(2025, 6, 15, 10, 0, 0, 0, time.UTC)}
	kb.metas[inScope] = inMeta
	kb.chats = append(kb.chats, KBChat{ID: inScope, Source: "openwechat", Updated: inMeta.LastAt})
	kb.setChain(inScope, map[string][]string{
		"2025-06-15": {"09:00 SynthPol: imported history"},
	})

	cfg := DiscoverConfig{
		Now: now, DayLoc: time.UTC, MaxKBGets: 400, BatchID: "starve",
		SourceAllowed: allowOpenwechat,
	}
	rep, err := RunDiscover(context.Background(), DiscoverDeps{KB: kb, Store: store, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	if rep.SourceSkipped != outOfScope {
		t.Errorf("SourceSkipped = %d, want %d", rep.SourceSkipped, outOfScope)
	}
	if rep.Candidates != 1 || rep.KBGets != 1 {
		t.Errorf("in-scope chat must be the only candidate/get: candidates=%d gets=%d", rep.Candidates, rep.KBGets)
	}
	if rep.Enqueued != 1 || rep.QueuePending != 1 {
		t.Errorf("in-scope dirty chat must enqueue: enqueued=%d pending=%d", rep.Enqueued, rep.QueuePending)
	}
	for _, id := range kb.getCallsSnapshot() {
		if id != inScope {
			t.Fatalf("out-of-scope chat %q must never be kb.get (calls=%v)", id, kb.getCallsSnapshot())
		}
	}
	wms, _ := store.Watermarks().Load()
	if wm, ok := wms[inScope]; !ok || !wm.Scanned {
		t.Fatalf("in-scope watermark should be scanned: %+v ok=%v", wm, ok)
	}
	skipMarkers := 0
	for id, wm := range wms {
		if strings.HasPrefix(id, "github-") {
			if wm.Scanned || wm.Source != "github" {
				t.Fatalf("github %s must be a lightweight skip marker: %+v", id, wm)
			}
			skipMarkers++
		}
	}
	if skipMarkers != outOfScope {
		t.Fatalf("skip markers = %d, want %d", skipMarkers, outOfScope)
	}

	// Second round: the same out-of-scope set is still filtered at planning and the
	// in-scope chat is already scanned; no out-of-scope get ever happens.
	rep2, err := RunDiscover(context.Background(), DiscoverDeps{KB: kb, Store: store, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	if rep2.SourceSkipped != outOfScope {
		t.Errorf("round2 SourceSkipped = %d, want %d", rep2.SourceSkipped, outOfScope)
	}
	for _, id := range kb.getCallsSnapshot() {
		if id != inScope {
			t.Fatalf("round2 out-of-scope get leaked: calls=%v", kb.getCallsSnapshot())
		}
	}
}

// TestRunDiscoverSourceSkipMarkerWithoutListSource covers old Hub/Fixture rows whose list
// entry lacks a source: the first round learns the disallowed source from meta and writes a
// Scanned=false marker; later rounds honor the marker without kb.get; opening the allow-list
// re-admits the chat.
func TestRunDiscoverSourceSkipMarkerWithoutListSource(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	store := h2TestStore(t)
	kb := newFakeKB()
	const id = "legacy-chat"
	kb.chats = []KBChat{{ID: id, Source: ""}} // list projection has no source
	meta := KBMeta{ID: id, Source: "github", Messages: 1, LastAt: time.Date(2025, 6, 15, 10, 0, 0, 0, time.UTC)}
	kb.metas[id] = meta
	kb.setChain(id, map[string][]string{"2025-06-15": {"legacy day"}})

	strict := DiscoverConfig{Now: now, DayLoc: time.UTC, BatchID: "marker", SourceAllowed: allowOpenwechat}
	rep1, err := RunDiscover(context.Background(), DiscoverDeps{KB: kb, Store: store, Config: strict})
	if err != nil {
		t.Fatal(err)
	}
	if rep1.SourceSkipped != 1 || rep1.KBGets != 1 || rep1.Enqueued != 0 {
		t.Fatalf("round1 should meta-skip github source: %+v", rep1)
	}
	wms, _ := store.Watermarks().Load()
	if wm := wms[id]; wm.Source != "github" || wm.Scanned {
		t.Fatalf("expected lightweight github skip marker: %+v", wm)
	}

	rep2, err := RunDiscover(context.Background(), DiscoverDeps{KB: kb, Store: store, Config: strict})
	if err != nil {
		t.Fatal(err)
	}
	if rep2.KBGets != 0 || rep2.SourceSkipped != 1 {
		t.Fatalf("round2 must honor the marker with zero gets: gets=%d skipped=%d", rep2.KBGets, rep2.SourceSkipped)
	}
	if calls := kb.getCallsSnapshot(); len(calls) != 1 || calls[0] != id {
		t.Fatalf("cumulative get calls = %v, want only the round-1 call", calls)
	}

	// Allow-list now covers github: the Scanned=false marker re-admits the chat and it is
	// located and enqueued.
	open := strict
	open.SourceAllowed = allowAllSources
	open.BatchID = "marker-open"
	rep3, err := RunDiscover(context.Background(), DiscoverDeps{KB: kb, Store: store, Config: open})
	if err != nil {
		t.Fatal(err)
	}
	if rep3.Enqueued != 1 || rep3.QueuePending != 1 {
		t.Fatalf("opened allow-list must re-admit and enqueue: %+v", rep3)
	}
	wms, _ = store.Watermarks().Load()
	if wm := wms[id]; !wm.Scanned || wm.Messages != 1 {
		t.Fatalf("chat should now be scanned: %+v", wm)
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

// TestRunDiscoverBudgetResumeThreeRounds is the check end-to-end regression: the same fixed
// MaxDaysPerNight=2 budget is kept for three rounds (no lifting); the resume checkpoint in
// watermark.json drives 2+2+1 day scans to full convergence, the dirty hint survives until
// completion, and the watermark only advances on the final round.
func TestRunDiscoverBudgetResumeThreeRounds(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	store := h2TestStore(t)
	kb := newFakeKB()
	const id = "big-chat"
	if err := store.DirtySet().Append(DirtyRecord{Chat: id, SeenAt: now.Format(time.RFC3339Nano)}); err != nil {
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
	cfg := DiscoverConfig{Now: now, DayLoc: time.UTC, MaxDaysPerNight: 2, BatchID: "trunc", SourceAllowed: allowAllSources}

	rep1, err := RunDiscover(context.Background(), DiscoverDeps{KB: kb, Store: store, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	if !rep1.BudgetTruncated || rep1.ChatsTruncated != 1 || rep1.QueuePending != 2 {
		t.Fatalf("round1 should truncate after 2 days: %+v", rep1)
	}
	wms, _ := store.Watermarks().Load()
	wm1 := wms[id]
	if wm1.ResumeDay != "2025-06-03" || wm1.Scanned || wm1.Messages != 0 || wm1.ScanMessages != 5 {
		t.Fatalf("round1 resume watermark wrong: %+v", wm1)
	}
	merged, _ := store.DirtySet().Merged()
	if _, ok := merged[id]; !ok {
		t.Fatal("dirty hint must survive truncation")
	}

	rep2, err := RunDiscover(context.Background(), DiscoverDeps{KB: kb, Store: store, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	if !rep2.BudgetTruncated || rep2.Enqueued != 2 || rep2.QueuePending != 4 {
		t.Fatalf("round2 should resume and scan 2 more days: %+v", rep2)
	}
	wms, _ = store.Watermarks().Load()
	if wms[id].ResumeDay != "2025-06-01" || wms[id].Scanned {
		t.Fatalf("round2 resume checkpoint wrong: %+v", wms[id])
	}

	rep3, err := RunDiscover(context.Background(), DiscoverDeps{KB: kb, Store: store, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	if rep3.BudgetTruncated || rep3.Enqueued != 1 || rep3.QueuePending != 5 {
		t.Fatalf("round3 should finish the last day and converge: %+v", rep3)
	}
	wms, _ = store.Watermarks().Load()
	wm3 := wms[id]
	if !wm3.Scanned || wm3.Messages != 5 || wm3.ResumeDay != "" || wm3.LastAt == "" {
		t.Fatalf("final watermark must advance and clear resume: %+v", wm3)
	}
	merged, _ = store.DirtySet().Merged()
	if len(merged) != 0 {
		t.Fatalf("dirty hint consumed after completion: %+v", merged)
	}
	wantCalls := []string{
		id + "/2025-06-05", id + "/2025-06-04",
		id + "/2025-06-03", id + "/2025-06-02",
		id + "/2025-06-01",
	}
	if got := kb.dayCallsSnapshot(); len(got) != len(wantCalls) {
		t.Fatalf("day calls = %v, want %v", got, wantCalls)
	} else {
		for i := range wantCalls {
			if got[i] != wantCalls[i] {
				t.Fatalf("resume must scan each day exactly once in chain order: got %v want %v", got, wantCalls)
			}
		}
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

func TestRunDiscoverCrossSourceFairnessAndNoAbortOnTruncate(t *testing.T) {
	now := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	store := h2TestStore(t)
	kb := newFakeKB()

	// Source "alpha" has one dirty 20-day chat that would have exhausted the round budget
	// and aborted discovery under the old lexicographic ordering; "beta", "gamma", and
	// lexicographically last "zeta" each have an unscanned 2-day chat.
	alphaDays := map[string][]string{}
	for d := 1; d <= 20; d++ {
		day := time.Date(2025, 5, d, 9, 0, 0, 0, time.UTC).Format(DayLayout)
		alphaDays[day] = []string{"09:00 Miller: flour sack " + strconv.Itoa(d)}
	}
	alphaLast := time.Date(2025, 5, 20, 9, 0, 0, 0, time.UTC)
	kb.chats = append(kb.chats, KBChat{ID: "alpha-long", Source: "alpha", Updated: alphaLast})
	kb.metas["alpha-long"] = KBMeta{ID: "alpha-long", Source: "alpha", Messages: 20, LastAt: alphaLast}
	kb.setChain("alpha-long", alphaDays)
	if err := store.DirtySet().Append(DirtyRecord{Chat: "alpha-long", SeenAt: now.Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}

	for _, src := range []string{"beta", "gamma", "zeta"} {
		id := src + "-1"
		last := time.Date(2025, 6, 2, 10, 0, 0, 0, time.UTC)
		kb.chats = append(kb.chats, KBChat{ID: id, Source: src, Updated: last})
		kb.metas[id] = KBMeta{ID: id, Source: src, Messages: 2, LastAt: last}
		kb.setChain(id, map[string][]string{
			"2025-06-01": {"10:00 Grower: " + src + " apple crate one"},
			"2025-06-02": {"10:00 Grower: " + src + " apple crate two"},
		})
	}

	cfg := DiscoverConfig{
		Now:             now,
		DayLoc:          time.UTC,
		Horizon:         "2026-03-01",
		MaxDaysPerNight: 16,
		BatchID:         "fair-round",
		SourceAllowed:   allowAllSources,
	}
	rep, err := RunDiscover(context.Background(), DiscoverDeps{KB: kb, Store: store, Config: cfg})
	if err != nil {
		t.Fatalf("RunDiscover: %v", err)
	}

	// alpha-long receives a fair 16/4=4 day slice and truncates WITHOUT aborting the round;
	// beta, gamma, and zeta are all scanned and enqueued in the very same round.
	if rep.ChatsChecked != 4 || rep.ChatsLocated != 4 || rep.ChatsTruncated != 1 || !rep.BudgetTruncated {
		t.Fatalf("round outcomes = checked:%d located:%d trunc:%d budgetTrunc:%v, want 4/4/1/true",
			rep.ChatsChecked, rep.ChatsLocated, rep.ChatsTruncated, rep.BudgetTruncated)
	}
	if rep.DaysProcessed != 10 || rep.Enqueued != 10 {
		t.Fatalf("days=%d enqueued=%d, want 10/10", rep.DaysProcessed, rep.Enqueued)
	}
	wantBySource := map[string]SourceDiscoverStats{
		"alpha": {Checked: 1, Located: 1, Enqueued: 4, Truncated: 1},
		"beta":  {Checked: 1, Located: 1, Enqueued: 2, Truncated: 0},
		"gamma": {Checked: 1, Located: 1, Enqueued: 2, Truncated: 0},
		"zeta":  {Checked: 1, Located: 1, Enqueued: 2, Truncated: 0},
	}
	for src, want := range wantBySource {
		if got := rep.BySource[src]; got != want {
			t.Errorf("BySource[%q] = %+v, want %+v", src, got, want)
		}
	}

	summary := rep.SummaryLine()
	wantSub := "by_source=[alpha:checked=1/enq=4/trunc=1,beta:checked=1/enq=2/trunc=0,gamma:checked=1/enq=2/trunc=0,zeta:checked=1/enq=2/trunc=0]"
	if !strings.Contains(summary, wantSub) {
		t.Fatalf("SummaryLine() = %q, missing %q", summary, wantSub)
	}
	for _, forbidden := range []string{"alpha-long", "zeta-1", "flour sack", "apple crate"} {
		if strings.Contains(summary, forbidden) {
			t.Fatalf("SummaryLine() leaked forbidden token %q: %q", forbidden, summary)
		}
	}
}

func TestRunDiscoverSourceRotationWhenBudgetSmallerThanSources(t *testing.T) {
	t0 := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	store := h2TestStore(t)
	kb := newFakeKB()

	// Four sources, two unscanned 1-day chats each, with MaxDaysPerNight=2 (< 4 sources).
	day := time.Date(2025, 6, 10, 9, 0, 0, 0, time.UTC)
	for _, src := range []string{"alpha", "beta", "gamma", "zeta"} {
		for n := 1; n <= 2; n++ {
			id := src + "-chat-" + strconv.Itoa(n)
			kb.chats = append(kb.chats, KBChat{ID: id, Source: src, Updated: day})
			kb.metas[id] = KBMeta{ID: id, Source: src, Messages: 1, LastAt: day}
			kb.setChain(id, map[string][]string{"2025-06-10": {"09:00 Weaver: loom thread " + id}})
		}
	}

	cfg1 := DiscoverConfig{Now: t0, DayLoc: time.UTC, Horizon: "2026-03-01", MaxDaysPerNight: 2, BatchID: "rot-1", SourceAllowed: allowAllSources}
	rep1, err := RunDiscover(context.Background(), DiscoverDeps{KB: kb, Store: store, Config: cfg1})
	if err != nil {
		t.Fatalf("round 1: %v", err)
	}
	if rep1.DaysProcessed != 2 || !rep1.BudgetTruncated {
		t.Fatalf("round 1 budget mismatch: days=%d trunc=%v", rep1.DaysProcessed, rep1.BudgetTruncated)
	}
	if rep1.BySource["alpha"].Enqueued != 1 || rep1.BySource["beta"].Enqueued != 1 {
		t.Fatalf("round 1 should serve alpha and beta first: %+v", rep1.BySource)
	}
	if rep1.BySource["gamma"].Enqueued != 0 || rep1.BySource["zeta"].Enqueued != 0 {
		t.Fatalf("round 1 should leave gamma and zeta for round 2: %+v", rep1.BySource)
	}

	// On the second pass, gamma and zeta have never been served (zero sourceLastChecked), so they
	// must rotate ahead of alpha and beta even though alpha/beta still have unscanned chats.
	cfg2 := cfg1
	cfg2.Now = t0.Add(10 * time.Minute)
	cfg2.BatchID = "rot-2"
	rep2, err := RunDiscover(context.Background(), DiscoverDeps{KB: kb, Store: store, Config: cfg2})
	if err != nil {
		t.Fatalf("round 2: %v", err)
	}
	if rep2.DaysProcessed != 2 || rep2.BySource["gamma"].Enqueued != 1 || rep2.BySource["zeta"].Enqueued != 1 {
		t.Fatalf("round 2 must rotate to gamma and zeta first: %+v", rep2.BySource)
	}
	if rep2.BySource["alpha"].Enqueued != 0 || rep2.BySource["beta"].Enqueued != 0 {
		t.Fatalf("round 2 should not re-pick alpha/beta before gamma/zeta: %+v", rep2.BySource)
	}
}

func TestRunDiscoverWithinSourceOldestCheckedFirst(t *testing.T) {
	t0 := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	store := h2TestStore(t)
	kb := newFakeKB()

	// Three chats in the same source "bakery":
	//   - bakery-a-hot: already checked 5m ago, dirty with 1 new message (sorts FIRST by ID alone)
	//   - bakery-b-resume: truncated 2h ago with ResumeDay
	//   - bakery-z-unscanned: never checked (empty CheckedAt; sorts LAST by ID alone)
	day1 := time.Date(2025, 6, 1, 8, 0, 0, 0, time.UTC)
	day2 := time.Date(2025, 6, 2, 8, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		id   string
		last time.Time
		days map[string][]string
	}{
		{"bakery-a-hot", day2, map[string][]string{"2025-06-01": {"08:00 Baker: loaf 1"}, "2025-06-02": {"08:00 Baker: loaf 2"}}},
		{"bakery-b-resume", day2, map[string][]string{"2025-06-01": {"08:00 Baker: rye 1"}, "2025-06-02": {"08:00 Baker: rye 2"}}},
		{"bakery-z-unscanned", day1, map[string][]string{"2025-06-01": {"08:00 Baker: tart 1"}}},
	} {
		kb.chats = append(kb.chats, KBChat{ID: c.id, Source: "bakery", Updated: c.last})
		kb.metas[c.id] = KBMeta{ID: c.id, Source: "bakery", Messages: int64(len(c.days)), LastAt: c.last}
		kb.setChain(c.id, c.days)
	}
	if err := store.Watermarks().Save(map[string]ChatWatermark{
		"bakery-a-hot": {
			Source:        "bakery",
			Messages:      1,
			LastAt:        day1.Format(time.RFC3339Nano),
			CheckedAt:     t0.Add(-5 * time.Minute).Format(time.RFC3339Nano),
			Scanned:       true,
			FullScannedAt: t0.Add(-5 * time.Minute).Format(time.RFC3339Nano),
		},
		"bakery-b-resume": {
			Source:       "bakery",
			Messages:     0,
			CheckedAt:    t0.Add(-2 * time.Hour).Format(time.RFC3339Nano),
			Scanned:      false,
			ResumeDay:    "2025-06-01",
			ScanMessages: 2,
			ScanLastAt:   day2.Format(time.RFC3339Nano),
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.DirtySet().Append(DirtyRecord{Chat: "bakery-a-hot", SeenAt: t0.Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}

	// Run 3 rounds with MaxKBGets=1: order must be unscanned -> older resume -> recent hot.
	wantOrder := []string{"bakery-z-unscanned", "bakery-b-resume", "bakery-a-hot"}
	for i, wantID := range wantOrder {
		before := len(kb.getCallsSnapshot())
		cfg := DiscoverConfig{
			Now:           t0.Add(time.Duration(i) * 10 * time.Minute),
			DayLoc:        time.UTC,
			MaxKBGets:     1,
			BatchID:       "within-" + strconv.Itoa(i),
			SourceAllowed: allowAllSources,
		}
		if _, err := RunDiscover(context.Background(), DiscoverDeps{KB: kb, Store: store, Config: cfg}); err != nil {
			t.Fatalf("round %d: %v", i+1, err)
		}
		got := kb.getCallsSnapshot()[before:]
		if len(got) != 1 || got[0] != wantID {
			t.Fatalf("round %d kb.get = %v, want [%s]", i+1, got, wantID)
		}
	}
}

func TestRunDiscoverPeriodicFullReconcileAndNoUpgradeHerd(t *testing.T) {
	tDay0 := time.Date(2026, 12, 5, 2, 0, 0, 0, time.UTC)
	store := h2TestStore(t)
	kb := newFakeKB()

	// Pick a deterministic synthetic chat id that lands in tonight's 7-day AND 28-day buckets.
	wantMetaBucket := NightBucket(tDay0, RotationBuckets)
	wantFullBucket := NightBucket(tDay0, DefaultFullReconcileDays)
	var id string
	for i := 0; i < 10000; i++ {
		cand := "cellar-chat-" + strconv.Itoa(i)
		if StableBucket(cand, RotationBuckets) == wantMetaBucket &&
			StableBucket(cand, DefaultFullReconcileDays) == wantFullBucket {
			id = cand
			break
		}
	}
	if id == "" {
		t.Fatal("failed to find synthetic id matching both rotation buckets")
	}

	lastAt := time.Date(2025, 5, 4, 10, 0, 0, 0, time.UTC)
	kb.chats = []KBChat{{ID: id, Source: "cellar", Updated: lastAt}}
	kb.metas[id] = KBMeta{ID: id, Source: "cellar", Messages: 4, LastAt: lastAt}
	kb.setChain(id, map[string][]string{
		"2025-05-01": {"10:00 Vintner: oak barrel 1"},
		"2025-05-02": {"10:00 Vintner: oak barrel 2"},
		"2025-05-03": {"10:00 Vintner: oak barrel 3"},
		"2025-05-04": {"10:00 Vintner: oak barrel 4"},
	})

	// Seed dayfp via an initial scan, then replace watermark with a legacy Scanned record
	// (empty FullScannedAt, CheckedAt 1 day before tDay0) to test upgrade behavior.
	tInit := tDay0.Add(-24 * time.Hour)
	initCfg := DiscoverConfig{Now: tInit, DayLoc: time.UTC, Horizon: "2026-03-01", BatchID: "init", SourceAllowed: allowAllSources}
	if _, err := RunDiscover(context.Background(), DiscoverDeps{KB: kb, Store: store, Config: initCfg}); err != nil {
		t.Fatalf("init discover: %v", err)
	}
	legacyChecked := tInit.UTC().Format(time.RFC3339Nano)
	if err := store.Watermarks().Save(map[string]ChatWatermark{
		id: {
			Source:    "cellar",
			Messages:  4,
			LastAt:    lastAt.Format(time.RFC3339Nano),
			CheckedAt: legacyChecked,
			Scanned:   true,
			// FullScannedAt intentionally empty (legacy schema).
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Edit oldest day in place (same line count and LastAt unchanged).
	kb.addDay(id, "2025-05-01", []string{"10:00 Vintner: oak barrel 1 revised"}, "")

	// 1. Upgrade day (1 day after legacy CheckedAt): must NOT herd into a full scan, and
	// the weekly meta-check must pin FullScannedAt to legacyChecked rather than bumping it.
	cfg0 := DiscoverConfig{Now: tDay0, DayLoc: time.UTC, Horizon: "2026-03-01", BatchID: "upgrade-day", SourceAllowed: allowAllSources}
	rep0, err := RunDiscover(context.Background(), DiscoverDeps{KB: kb, Store: store, Config: cfg0})
	if err != nil {
		t.Fatalf("upgrade-day discover: %v", err)
	}
	if rep0.ChatsChecked != 1 || rep0.ChatsUnchanged != 1 || rep0.ChatsLocated != 0 || rep0.DaysProcessed != 0 || rep0.Enqueued != 0 {
		t.Fatalf("legacy recent watermark must not trigger full-reconcile herd: %+v", rep0)
	}
	wms, _ := store.Watermarks().Load()
	if wms[id].FullScannedAt != legacyChecked {
		t.Fatalf("meta-check must preserve legacy FullScannedAt=%q, got %q", legacyChecked, wms[id].FullScannedAt)
	}

	// 2. 28 days later (same 28-day bucket): full-reconcile becomes due, walks all 4 days,
	// catches the in-place edit on 2025-05-01, and stamps FullScannedAt = tDay28.
	tDay28 := tDay0.Add(28 * 24 * time.Hour)
	cfg28 := DiscoverConfig{Now: tDay28, DayLoc: time.UTC, Horizon: "2026-03-01", BatchID: "reconcile-day28", SourceAllowed: allowAllSources}
	rep28, err := RunDiscover(context.Background(), DiscoverDeps{KB: kb, Store: store, Config: cfg28})
	if err != nil {
		t.Fatalf("day-28 discover: %v", err)
	}
	if rep28.ChatsLocated != 1 || rep28.DaysProcessed != 4 || rep28.AppendedDays != 1 || rep28.Enqueued != 1 {
		t.Fatalf("day-28 full reconcile must catch in-place edit: %+v", rep28)
	}
	wms, _ = store.Watermarks().Load()
	if wms[id].FullScannedAt != tDay28.UTC().Format(time.RFC3339Nano) {
		t.Fatalf("FullScannedAt after day-28 reconcile = %q, want %q", wms[id].FullScannedAt, tDay28.UTC().Format(time.RFC3339Nano))
	}

	// 3. 10 minutes later on the same UTC day: must NOT repeat the full walk.
	cfgLater := cfg28
	cfgLater.Now = tDay28.Add(10 * time.Minute)
	cfgLater.BatchID = "reconcile-same-day-repeat"
	repLater, err := RunDiscover(context.Background(), DiscoverDeps{KB: kb, Store: store, Config: cfgLater})
	if err != nil {
		t.Fatalf("same-day repeat discover: %v", err)
	}
	if repLater.ChatsLocated != 0 || repLater.DaysProcessed != 0 || repLater.Enqueued != 0 {
		t.Fatalf("same-day repeat must not re-run full reconcile: %+v", repLater)
	}
}
