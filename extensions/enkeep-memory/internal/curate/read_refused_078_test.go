package curate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/convsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/kbsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/stub"
	"github.com/nwverse/persona/sdk/go/wire"
)

// synthRefusalSource wraps a base kbsrc.Source and injects controlled per-chat Day errors
// (explicit read refusals or transient errors) for synthetic 0.7.8 regression tests.
type synthRefusalSource struct {
	kbsrc.Source
	mu        sync.Mutex
	extra     []wire.KBEntry
	extraMeta map[string]wire.KBDetail
	extraDay  map[string]wire.KBDayResult
	dayErrs   map[string]error
	dayCalls  map[string]int
}

func (s *synthRefusalSource) Recent(ctx context.Context, since, until time.Time) ([]wire.KBEntry, error) {
	base, err := s.Source.Recent(ctx, since, until)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := append([]wire.KBEntry(nil), base...)
	out = append(out, s.extra...)
	return out, nil
}

func (s *synthRefusalSource) Get(ctx context.Context, kind, id string) (wire.KBDetail, error) {
	s.mu.Lock()
	d, ok := s.extraMeta[kind+"/"+id]
	s.mu.Unlock()
	if ok {
		return d, nil
	}
	return s.Source.Get(ctx, kind, id)
}

func (s *synthRefusalSource) Day(ctx context.Context, chat, day string) (wire.KBDayResult, error) {
	s.mu.Lock()
	if s.dayCalls == nil {
		s.dayCalls = map[string]int{}
	}
	s.dayCalls[chat]++
	derr, hasErr := s.dayErrs[chat]
	dres, hasRes := s.extraDay[chat+"@"+day]
	s.mu.Unlock()
	if hasErr {
		return wire.KBDayResult{}, derr
	}
	if hasRes {
		return dres, nil
	}
	return s.Source.Day(ctx, chat, day)
}

func makeSynthAssistantEntry(id, title string, updated time.Time) (wire.KBEntry, wire.KBDetail) {
	meta, _ := json.Marshal(map[string]any{
		"id":     id,
		"source": "persona",
		"kind":   "assistant",
		"name":   title,
		"mine":   true,
	})
	return wire.KBEntry{
			Kind:    "chats",
			ID:      id,
			Name:    title,
			Updated: updated,
			Source:  "persona",
			Extra:   "assistant",
		}, wire.KBDetail{
			Kind: "chats",
			ID:   id,
			Meta: meta,
		}
}

// TestRunFastSkipsRefusedConversationAndAdvancesOthers078 verifies:
//   - a single refused conversation does not fail RunFast;
//   - sanitized logs carry the conversation ID, never any message body;
//   - remaining conversations still digest corrections and advance their FastSeen cursors;
//   - the refused conversation is NOT marked processed in FastSeen, so once the refusal clears
//     a subsequent RunFast reads and digests it without skipping past it;
//   - read_refused_skipped is exposed via Live.ReadRefused() and summary logs.
func TestRunFastSkipsRefusedConversationAndAdvancesOthers078(t *testing.T) {
	day := "2026-12-06"
	now := time.Date(2026, 12, 6, 20, 35, 0, 0, time.UTC)

	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../testdata/sample")); err != nil {
		t.Fatal(err)
	}
	fx, err := kbsrc.LoadFixture(dir)
	if err != nil {
		t.Fatal(err)
	}

	const secretBody = "SYNTH_SECRET_CORRECTION_BODY_DO_NOT_LOG"
	eRefused, dRefused := makeSynthAssistantEntry("persona-seg-refused-1", "Persona 对话 · 分段甲", now)
	eGood, dGood := makeSynthAssistantEntry("persona-root-ok-1", "Persona 对话 · 正常主对话", now)

	src := &synthRefusalSource{
		Source: fx,
		extra:  []wire.KBEntry{eRefused, eGood},
		extraMeta: map[string]wire.KBDetail{
			"chats/persona-seg-refused-1": dRefused,
			"chats/persona-root-ok-1":     dGood,
		},
		extraDay: map[string]wire.KBDayResult{
			"persona-root-ok-1@" + day: {
				Day: day,
				Messages: []wire.KBDayMessage{
					{N: 1, Text: "20:20 我: " + secretBody + " 我说过了，以后一律直接做，别再问我"},
					{N: 2, Text: "20:21 助手: 收到，直接执行。"},
				},
			},
			"persona-seg-refused-1@" + day: {
				Day: day,
				Messages: []wire.KBDayMessage{
					{N: 1, Text: "20:30 我: 我说过了，发布前一律先跑冒烟检查"},
					{N: 2, Text: "20:31 助手: 明白。"},
				},
			},
		},
		dayErrs: map[string]error{
			"persona-seg-refused-1": fmt.Errorf("%w (bad_request): Open this message through its conversation.", convsrc.ErrReadRefused),
		},
	}

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var logMu sync.Mutex
	var logs []string
	m := &stub.Model{}
	live := &Live{}
	c := &Curator{
		Src:   src,
		Model: m,
		St:    st,
		Cfg:   Defaults(),
		Loc:   time.UTC,
		Now:   func() time.Time { return now },
		Live:  live,
		Logf: func(format string, args ...any) {
			logMu.Lock()
			logs = append(logs, fmt.Sprintf(format, args...))
			logMu.Unlock()
		},
	}

	ctx := context.Background()
	n, err := c.RunFast(ctx)
	if err != nil {
		t.Fatalf("RunFast should skip refused conversation instead of failing: %v", err)
	}
	if n != 1 {
		t.Fatalf("RunFast digested %d conversation(s), want 1 (persona-root-ok-1)", n)
	}

	// Verify cursor advancement: good conversation advanced, refused conversation NOT marked processed.
	seen, _ := c.St.FastSeenOverlay()
	if seen["chats/persona-root-ok-1@"+day] != 2 {
		t.Fatalf("good conversation FastSeen = %d, want 2 (all=%v)", seen["chats/persona-root-ok-1@"+day], seen)
	}
	if _, marked := seen["chats/persona-seg-refused-1@"+day]; marked {
		t.Fatalf("refused conversation must NOT be marked in FastSeen: %v", seen)
	}

	// Verify Live skip visibility.
	rr := live.ReadRefused()
	if rr.FastDay != day || rr.FastSkipped != 1 {
		t.Fatalf("Live.ReadRefused() = %+v, want FastDay=%s FastSkipped=1", rr, day)
	}

	// Verify sanitized logs contain the conversation ID and skip count, never message body.
	logMu.Lock()
	joined := strings.Join(logs, "\n")
	logMu.Unlock()
	if !strings.Contains(joined, "persona-seg-refused-1") {
		t.Errorf("logs missing skipped conversation ID:\n%s", joined)
	}
	if !strings.Contains(joined, "skipped 1 refused") {
		t.Errorf("logs missing summary skip count:\n%s", joined)
	}
	if strings.Contains(joined, secretBody) {
		t.Errorf("logs leaked message body:\n%s", joined)
	}

	// Second RunFast while still refused (0 new lines in good conv): succeeds, logs 0 correction + 1 refused.
	logMu.Lock()
	logs = nil
	logMu.Unlock()
	n2, err := c.RunFast(ctx)
	if err != nil || n2 != 0 {
		t.Fatalf("second RunFast = (%d, %v), want (0, nil)", n2, err)
	}
	logMu.Lock()
	joined2 := strings.Join(logs, "\n")
	logMu.Unlock()
	if !strings.Contains(joined2, "skipped 1 refused conversation(s)") {
		t.Errorf("0-correction RunFast must still report refused skip count in logs: %s", joined2)
	}

	// Once platform stops refusing persona-seg-refused-1, next RunFast retries and digests it cleanly.
	src.mu.Lock()
	delete(src.dayErrs, "persona-seg-refused-1")
	src.mu.Unlock()
	n3, err := c.RunFast(ctx)
	if err != nil || n3 != 1 {
		t.Fatalf("recovery RunFast = (%d, %v), want (1, nil)", n3, err)
	}
	seenAfter, _ := c.St.FastSeenOverlay()
	if seenAfter["chats/persona-seg-refused-1@"+day] != 2 {
		t.Fatalf("recovered conversation FastSeen = %d, want 2", seenAfter["chats/persona-seg-refused-1@"+day])
	}
	if got := live.ReadRefused(); got.FastSkipped != 0 {
		t.Fatalf("recovered Live.ReadRefused().FastSkipped = %d, want 0", got.FastSkipped)
	}
}

// TestRunFastPropagatesTransientError078 verifies timeouts and network/transport errors are NOT swallowed.
func TestRunFastPropagatesTransientError078(t *testing.T) {
	day := "2026-12-06"
	now := time.Date(2026, 12, 6, 20, 40, 0, 0, time.UTC)

	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../testdata/sample")); err != nil {
		t.Fatal(err)
	}
	fx, err := kbsrc.LoadFixture(dir)
	if err != nil {
		t.Fatal(err)
	}
	e1, d1 := makeSynthAssistantEntry("persona-net-err-1", "Persona 对话 · 网络异常", now)
	src := &synthRefusalSource{
		Source:    fx,
		extra:     []wire.KBEntry{e1},
		extraMeta: map[string]wire.KBDetail{"chats/persona-net-err-1": d1},
		dayErrs:   map[string]error{"persona-net-err-1": context.DeadlineExceeded},
	}
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := &Curator{Src: src, Model: &stub.Model{}, St: st, Cfg: Defaults(), Loc: time.UTC, Now: func() time.Time { return now }}
	if _, err := c.RunFast(context.Background()); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("RunFast transient error = %v, want context.DeadlineExceeded", err)
	}
	// Verify empty fast-seen on error.
	seen, _ := c.St.FastSeenOverlay()
	if len(seen) != 0 {
		t.Fatalf("FastSeen must stay empty on transient error: %v", seen)
	}
	_ = day
}

// TestRunDailySkipsRefusedConversationAndPreservesOthers078 verifies:
//   - RunDaily skips a refused single conversation without failing the day;
//   - remaining conversations are processed and persisted cleanly;
//   - run.Counts["read_refused_skipped"], run.Notes, dailyReport, Live.ReadRefused(), and logs surface the skip count;
//   - refused conversation is never marked Done.
func TestRunDailySkipsRefusedConversationAndPreservesOthers078(t *testing.T) {
	day := "2026-12-06"
	now := time.Date(2026, 12, 7, 3, 30, 0, 0, time.UTC)

	dir := t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../../testdata/sample")); err != nil {
		t.Fatal(err)
	}
	fx, err := kbsrc.LoadFixture(dir)
	if err != nil {
		t.Fatal(err)
	}

	const secretBody = "SYNTH_DAILY_BODY_MUST_NOT_APPEAR_IN_LOGS"
	eRefused, dRefused := makeSynthAssistantEntry("persona-seg-daily-1", "Persona 对话 · 被拒分段", time.Date(2026, 12, 6, 20, 30, 0, 0, time.UTC))
	eGood, dGood := makeSynthAssistantEntry("persona-root-daily-1", "Persona 对话 · 正常日对话", time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC))
	src := &synthRefusalSource{
		Source: fx,
		extra:  []wire.KBEntry{eRefused, eGood},
		extraMeta: map[string]wire.KBDetail{
			"chats/persona-seg-daily-1":  dRefused,
			"chats/persona-root-daily-1": dGood,
		},
		extraDay: map[string]wire.KBDayResult{
			"persona-root-daily-1@" + day: {
				Day: day,
				Messages: []wire.KBDayMessage{
					{N: 1, Text: "18:00 我: " + secretBody + " 以后发版前一律先核对校验和。"},
					{N: 2, Text: "18:01 助手: 记住了。"},
				},
			},
		},
		dayErrs: map[string]error{
			"persona-seg-daily-1": fmt.Errorf("%w (bad_request): Open this message through its conversation.", convsrc.ErrReadRefused),
		},
	}

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := Defaults()
	cfg.Mode = "shadow"
	var logMu sync.Mutex
	var logs []string
	live := &Live{}
	c := &Curator{
		Src:   src,
		Model: &stub.Model{},
		St:    st,
		Cfg:   cfg,
		Loc:   time.UTC,
		Now:   func() time.Time { return now },
		Live:  live,
		Logf: func(format string, args ...any) {
			logMu.Lock()
			logs = append(logs, fmt.Sprintf(format, args...))
			logMu.Unlock()
		},
	}

	run, err := c.RunDaily(context.Background(), day, false)
	if err != nil {
		t.Fatalf("RunDaily should succeed after skipping refused conversation, got err: %v", err)
	}
	if run == nil || run.Finished == "" {
		t.Fatalf("expected completed run, got %+v", run)
	}
	if got := run.Counts["read_refused_skipped"]; got != 1 {
		t.Fatalf("run.Counts[read_refused_skipped] = %d, want 1", got)
	}
	if !strings.Contains(run.Report, "读取阶段跳过 1 个被平台拒绝访问的会话") {
		t.Errorf("dailyReport missing read-refused note:\n%s", run.Report)
	}
	if rr := live.ReadRefused(); rr.DailyDay != day || rr.DailySkipped != 1 {
		t.Fatalf("Live.ReadRefused() = %+v, want DailyDay=%s DailySkipped=1", rr, day)
	}
	if snap := live.Snapshot(); snap == nil || snap.Daily == nil || snap.Daily.ReadRefusedSkipped != 1 {
		t.Fatalf("Snapshot.Daily.ReadRefusedSkipped not published: %+v", snap)
	}
	// Verify refused conversation was NOT written to Done, while the good one was.
	st.Lock()
	for k, d := range st.S.Done {
		if d != nil && strings.Contains(d.Chat, "persona-seg-daily-1") {
			st.Unlock()
			t.Fatalf("refused conversation must NOT be marked Done: key=%s done=%+v", k, d)
		}
	}
	st.Unlock()

	logMu.Lock()
	joined := strings.Join(logs, "\n")
	logMu.Unlock()
	for _, want := range []string{"persona-seg-daily-1", "refused_skipped=1", "read_refused_skipped=1"} {
		if !strings.Contains(joined, want) {
			t.Errorf("daily logs missing %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, secretBody) {
		t.Errorf("daily logs leaked message body:\n%s", joined)
	}
}

// TestRunDailyReadFailureDoesNotRewriteItemsSidecar078 verifies that when RunDaily fails during the
// read stage (transient error or ErrAway), AcquireItems is never called and items-v3.json is never rewritten.
func TestRunDailyReadFailureDoesNotRewriteItemsSidecar078(t *testing.T) {
	day := "2026-12-06"
	now := time.Date(2026, 12, 7, 3, 30, 0, 0, time.UTC)

	for _, tc := range []struct {
		name      string
		dayErr    error
		wantMatch error
	}{
		{name: "transient_timeout", dayErr: context.DeadlineExceeded, wantMatch: context.DeadlineExceeded},
		{name: "assistant_away", dayErr: fmt.Errorf("%w: computer offline", convsrc.ErrAway), wantMatch: ErrModelDown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fxDir := t.TempDir()
			if err := os.CopyFS(fxDir, os.DirFS("../../testdata/sample")); err != nil {
				t.Fatal(err)
			}
			fx, err := kbsrc.LoadFixture(fxDir)
			if err != nil {
				t.Fatal(err)
			}
			e1, d1 := makeSynthAssistantEntry("persona-fail-1", "Persona 对话 · 异常", time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC))
			src := &synthRefusalSource{
				Source:    fx,
				extra:     []wire.KBEntry{e1},
				extraMeta: map[string]wire.KBDetail{"chats/persona-fail-1": d1},
				dayErrs:   map[string]error{"persona-fail-1": tc.dayErr},
			}

			stateDir := t.TempDir()
			st, err := store.Open(stateDir)
			if err != nil {
				t.Fatal(err)
			}
			itemsPath := filepath.Join(stateDir, "items-v3.json")
			origContent := []byte(`{"it-synth-1":{"id":"it-synth-1","class":"fact","status":"active","text":"synthetic fact"}}`)
			if err := os.WriteFile(itemsPath, origContent, 0o600); err != nil {
				t.Fatal(err)
			}
			oldTime := time.Date(2026, 12, 6, 1, 2, 3, 0, time.UTC)
			if err := os.Chtimes(itemsPath, oldTime, oldTime); err != nil {
				t.Fatal(err)
			}
			if !st.HasItemsSidecar() {
				t.Fatal("expected HasItemsSidecar() == true")
			}

			c := &Curator{
				Src:   src,
				Model: &stub.Model{},
				St:    st,
				Cfg:   Defaults(),
				Loc:   time.UTC,
				Now:   func() time.Time { return now },
			}
			_, runErr := c.RunDaily(context.Background(), day, false)
			if !errors.Is(runErr, tc.wantMatch) {
				t.Fatalf("RunDaily err = %v, want %v", runErr, tc.wantMatch)
			}
			info, err := os.Stat(itemsPath)
			if err != nil {
				t.Fatal(err)
			}
			if !info.ModTime().Equal(oldTime) {
				t.Fatalf("items-v3.json was rewritten on read-stage failure: mtime=%v, want unchanged %v", info.ModTime(), oldTime)
			}
		})
	}
}
