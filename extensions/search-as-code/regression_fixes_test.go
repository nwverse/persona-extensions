package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

type vectorServiceSnapshot struct {
	stats       vecStats
	lastRefresh time.Time
	dirty       bool
	file        []byte
}

func captureVectorService(t *testing.T, v *vecService) vectorServiceSnapshot {
	t.Helper()
	idx := v.index()
	v.mu.Lock()
	last := v.lastRefresh
	v.mu.Unlock()
	idx.mu.RLock()
	dirty := idx.dirty
	idx.mu.RUnlock()
	raw, err := os.ReadFile(idx.path)
	if err != nil {
		t.Fatal(err)
	}
	return vectorServiceSnapshot{stats: idx.stats(), lastRefresh: last, dirty: dirty, file: raw}
}

func assertVectorServiceUnchanged(t *testing.T, v *vecService, before vectorServiceSnapshot) {
	t.Helper()
	after := captureVectorService(t, v)
	if !reflect.DeepEqual(after.stats, before.stats) || !after.lastRefresh.Equal(before.lastRefresh) ||
		after.dirty != before.dirty || !bytes.Equal(after.file, before.file) {
		t.Fatalf("cancelled refresh changed the index:\nbefore stats=%+v last=%s dirty=%v file=%d\nafter stats=%+v last=%s dirty=%v file=%d",
			before.stats, before.lastRefresh, before.dirty, len(before.file), after.stats, after.lastRefresh, after.dirty, len(after.file))
	}
}

func newVectorRefreshService(t *testing.T) (*vecService, *State, string) {
	t.Helper()
	data, sessions := t.TempDir(), t.TempDir()
	writeSession(t, sessions, "sess-existing", "/work/existing", "existing local conversation", "existing answer", t0.Add(-time.Hour))
	idx := openVectorIndex(data, hashEmbedder{dim: hashDim})
	local, _ := loadSessions(&State{SessionDirs: []string{sessions}})
	if _, err := idx.refresh(context.Background(), []sessionSet{{Sessions: local}}); err != nil {
		t.Fatal(err)
	}
	if err := idx.save(); err != nil {
		t.Fatal(err)
	}
	v := newVecService()
	v.dir, v.idx = data, idx
	v.lastRefresh = t0.Add(-30 * time.Minute)
	return v, &State{SessionDirs: []string{sessions}}, sessions
}

func TestVectorRefreshCancelDuringLocalLoadDoesNotDeleteIndex(t *testing.T) {
	v, st, _ := newVectorRefreshService(t)
	before := captureVectorService(t, v)
	started := make(chan struct{})
	oldHook := sessionParseHook
	sessionParseHook = func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}
	defer func() { sessionParseHook = oldHook }()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- v.refresh(ctx, st, nil) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("local session load did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("refresh error = %v, want canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled local load did not release refresh")
	}
	assertVectorServiceUnchanged(t, v, before)
}

type blockingEmbedder struct {
	hashEmbedder
	started chan struct{}
	once    sync.Once
}

func (e *blockingEmbedder) Embed(ctx context.Context, _ []string) ([][]float32, error) {
	e.once.Do(func() { close(e.started) })
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestVectorRefreshCancelDuringEmbeddingDoesNotCommitOrSave(t *testing.T) {
	v, st, sessions := newVectorRefreshService(t)
	// A second real session creates work in the embedding stage while the existing local entry must stay intact.
	writeSession(t, sessions, "sess-new", "/work/new", "new conversation needing vectors", "new answer", t0)
	emb := &blockingEmbedder{hashEmbedder: hashEmbedder{dim: hashDim}, started: make(chan struct{})}
	v.idx.emb = emb // same promoted ID/band as the initial hash index
	before := captureVectorService(t, v)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- v.refresh(ctx, st, nil) }()
	select {
	case <-emb.started:
	case <-time.After(2 * time.Second):
		t.Fatal("embedding stage did not start")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("refresh error = %v, want canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancelled embedding did not release refresh")
	}
	assertVectorServiceUnchanged(t, v, before)
}

func assertCommittedRefreshSaved(t *testing.T, v *vecService, before vectorServiceSnapshot) {
	t.Helper()
	after := captureVectorService(t, v)
	if after.stats.Sessions != before.stats.Sessions+1 || !after.lastRefresh.After(before.lastRefresh) || after.dirty || bytes.Equal(after.file, before.file) {
		t.Fatalf("committed refresh did not save/timestamp consistently: before=%+v after=%+v", before, after)
	}
	disk := openVectorIndex(v.dir, hashEmbedder{dim: hashDim})
	if got := disk.stats().Sessions; got != before.stats.Sessions+1 {
		t.Fatalf("persisted sessions = %d, want %d", got, before.stats.Sessions+1)
	}
}

func TestVectorRefreshCancellationAfterCommitCompletesSaveAndTimestamp(t *testing.T) {
	for _, stage := range []string{"after commit before save", "save blocked", "before lastRefresh"} {
		t.Run(stage, func(t *testing.T) {
			v, st, sessions := newVectorRefreshService(t)
			writeSession(t, sessions, "sess-committed", "/work/committed", "new committed conversation", "new answer", t0)
			before := captureVectorService(t, v)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch stage {
			case "after commit before save":
				v.afterCommit = cancel
			case "before lastRefresh":
				v.beforeLastRefresh = cancel
			}
			if stage == "save blocked" {
				committed := make(chan struct{})
				v.afterCommit = func() { close(committed) }
				v.idx.saveMu.Lock()
				done := make(chan error, 1)
				go func() { done <- v.refresh(ctx, st, nil) }()
				select {
				case <-committed:
				case <-time.After(2 * time.Second):
					v.idx.saveMu.Unlock()
					t.Fatal("refresh did not reach commit")
				}
				// The commit is visible and save cannot finish while saveMu is held. Cancellation in this window must
				// not turn the committed result into an uncommitted one or prevent the subsequent save/timestamp.
				cancel()
				v.idx.saveMu.Unlock()
				if err := <-done; err != nil {
					t.Fatalf("committed refresh returned cancellation: %v", err)
				}
			} else if err := v.refresh(ctx, st, nil); err != nil {
				t.Fatalf("committed refresh returned cancellation: %v", err)
			}
			if !errors.Is(ctx.Err(), context.Canceled) {
				t.Fatal("test did not cancel in the requested commit window")
			}
			assertCommittedRefreshSaved(t, v, before)
		})
	}
}

func TestExplicitCodeAndHistoryKeepRemoteLastRun(t *testing.T) {
	for _, action := range []string{"run-code", "rerun-history"} {
		t.Run(action, func(t *testing.T) {
			a, _, _ := newAPIApp(t)
			var implicit atomic.Int32
			a.executeScan = func(_ context.Context, _ *State, prog SearchProgram, ranAt time.Time) *ExecutionResult {
				implicit.Add(1)
				return &ExecutionResult{Program: prog, ScannedSessions: 1, Hits: []*SearchHit{}, RanAt: ranAt}
			}
			ctx := context.Background()
			var historyBefore int
			if action == "rerun-history" {
				first, err := a.action(ctx, &ext.UIRequest{UIParams: wire.UIParams{State: ext.EncodeState(page{}), Action: "search", Values: map[string]string{"q": "quota"}}})
				if err != nil || first.View == nil {
					t.Fatalf("seed explicit history: %+v, %v", first, err)
				}
				historyBefore = 1
			}
			values := map[string]string{}
			if action == "run-code" {
				values["custom_code"] = `scan_sessions(query="quota", scope="conversation") |> limit(n=25)`
			} else {
				values["i"] = "0"
			}
			res, err := a.action(ctx, &ext.UIRequest{UIParams: wire.UIParams{State: ext.EncodeState(page{}), Action: action, Values: values}})
			if err != nil || res.View == nil {
				t.Fatalf("%s: %+v, %v", action, res, err)
			}
			var stored *ExecutionResult
			_ = a.db().read(func(st *State) {
				stored = st.LastRun
				if len(st.History) != historyBefore+1 {
					t.Errorf("history length = %d, want %d", len(st.History), historyBefore+1)
				}
			})
			if stored == nil || len(stored.Machines) == 0 {
				t.Fatalf("%s lost explicit machine results: %+v", action, stored)
			}
			remote := false
			for _, h := range stored.Hits {
				if h.Machine == "m-1a2b" {
					remote = true
				}
			}
			if !remote {
				t.Fatalf("%s lost remote hits: %+v", action, stored.Hits)
			}
			raw, _ := json.Marshal(res.View)
			if !strings.Contains(string(raw), "Laptop 2") {
				t.Fatalf("%s returned a local-only replacement view: %s", action, raw)
			}
			p := page{Tab: "code", Query: stored.Program.Query, Scope: stored.Program.Scope, RecipeID: stored.Program.RecipeID}
			v := renderTestView(t, a, p)
			raw, _ = json.Marshal(v)
			if !strings.Contains(string(raw), "fan_out") || !strings.Contains(string(raw), "Laptop 2") {
				t.Fatalf("%s redraw replaced the explicit remote result: %s", action, raw)
			}
			if got := implicit.Load(); got != 0 {
				t.Fatalf("%s started %d local-only implicit scans", action, got)
			}
			a.scans.Wait()
		})
	}
}

func TestSourcesControlsSurvivePendingFailedAndMissingSnapshot(t *testing.T) {
	tf := newTestFleet(t)
	for _, tc := range []struct {
		name string
		res  *ExecutionResult
	}{
		{name: "pending", res: &ExecutionResult{pending: true}},
		{name: "failed", res: &ExecutionResult{failed: true}},
		{name: "nil snapshot", res: &ExecutionResult{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := draw{
				st:  &State{SessionDirs: []string{"/work/custom-sessions"}, RepoDirs: []string{"/work/repo"}},
				now: t0, loc: time.UTC, ctx: context.Background(), fleet: tf.f,
			}
			v := &wire.View{Title: pageTitle, Sections: d.sourcesSections(page{Tab: "sources"}, tc.res)}
			if err := wire.CheckView(v); err != nil {
				t.Fatal(err)
			}
			var directory, field, save, machines, syncControl bool
			for _, sec := range v.Sections {
				for _, item := range sec.Items {
					directory = directory || item.Key == "sdir-0" && strings.Contains(item.Title, "custom-sessions")
					field = field || item.Name == "session_dirs" && item.Value == "/work/custom-sessions"
					save = save || item.Action != nil && item.Action.ID == "save-sources"
					machines = machines || sec.Title == "要搜的电脑" && item.Type == wire.ComponentRow &&
						item.Value == "machine:laptop-zc" && item.Action != nil && item.Action.ID == "pivot-query"
					syncControl = syncControl || item.Key == "sync-machines"
				}
			}
			if !directory || !field || !save || !machines || !syncControl {
				t.Fatalf("controls missing: directory=%v field=%v save=%v machines=%v sync=%v\n%s", directory, field, save, machines, syncControl, viewText(v))
			}
		})
	}
}

type cancelAfterNodes struct {
	*fakeNodes
	cancel context.CancelFunc
}

func (n cancelAfterNodes) Call(ctx context.Context, machine, method string, params, out any) error {
	err := n.fakeNodes.Call(ctx, machine, method, params, out)
	n.cancel()
	return err
}

func seedExplicitRunForCancellation(t *testing.T, a *app) {
	t.Helper()
	if err := a.db().update(func(st *State, _ time.Time) error {
		st.LastRun = &ExecutionResult{Program: SearchProgram{Query: "original", Scope: "conversation"}, ScannedSessions: 1}
		st.History = []RunSummary{{ID: "original", Query: "original"}}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func assertExplicitRunUnchangedAfterCancellation(t *testing.T, a *app) {
	t.Helper()
	_ = a.db().read(func(st *State) {
		if st.LastRun == nil || st.LastRun.Program.Query != "original" || len(st.History) != 1 || st.History[0].ID != "original" {
			t.Errorf("cancelled search changed LastRun/History: %+v %+v", st.LastRun, st.History)
		}
	})
}

func TestUIActionCancellationBeforeRecordRun(t *testing.T) {
	a, tf, _ := newAPIApp(t)
	tf.f.setSelected([]string{"m-1a2b"})
	seedExplicitRunForCancellation(t, a)
	ctx, cancel := context.WithCancel(context.Background())
	a.fleet.nodes = cancelAfterNodes{fakeNodes: tf.nodes, cancel: cancel}
	res, err := a.action(ctx, &ext.UIRequest{UIParams: wire.UIParams{State: ext.EncodeState(page{}), Action: "search", Values: map[string]string{"q": "replacement"}}})
	if !errors.Is(err, context.Canceled) || res != nil {
		t.Fatalf("cancelled UI action = %+v, %v", res, err)
	}
	assertExplicitRunUnchangedAfterCancellation(t, a)
}

func TestAPICancellationBeforeRecordRun(t *testing.T) {
	a, tf, handler := newAPIApp(t)
	tf.f.setSelected([]string{"m-1a2b"})
	seedExplicitRunForCancellation(t, a)
	ctx, cancel := context.WithCancel(context.Background())
	a.fleet.nodes = cancelAfterNodes{fakeNodes: tf.nodes, cancel: cancel}
	req := httptest.NewRequest(http.MethodGet, "/search/laptop-zc/persona-extensions/conversation?q=quota", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestTimeout || !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("cancelled API response = %d %s, ctx=%v", rec.Code, rec.Body.String(), ctx.Err())
	}
	assertExplicitRunUnchangedAfterCancellation(t, a)
}

type blockingRecordNodes struct {
	*fakeNodes
	started     chan struct{}
	release     chan struct{}
	once        sync.Once
	releaseOnce sync.Once
}

func (n *blockingRecordNodes) Call(ctx context.Context, machine, method string, params, out any) error {
	n.once.Do(func() { close(n.started) })
	<-n.release
	return n.fakeNodes.Call(ctx, machine, method, params, out)
}

func (n *blockingRecordNodes) releaseNow() {
	n.releaseOnce.Do(func() { close(n.release) })
}

func TestRecordRunCancellationWhileStoreLockWaits(t *testing.T) {
	for _, api := range []bool{false, true} {
		name := "UI"
		if api {
			name = "API"
		}
		t.Run(name, func(t *testing.T) {
			a, tf, handler := newAPIApp(t)
			tf.f.setSelected([]string{"m-1a2b"})
			seedExplicitRunForCancellation(t, a)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			nodes := &blockingRecordNodes{fakeNodes: tf.nodes, started: make(chan struct{}), release: make(chan struct{})}
			defer nodes.releaseNow()
			a.fleet.nodes = nodes
			recordAttempt := make(chan struct{})
			oldHook := beforeRecordRun
			beforeRecordRun = func() { close(recordAttempt) }
			defer func() { beforeRecordRun = oldHook }()
			db := a.db()
			locked := false
			defer func() {
				if locked {
					db.mu.Unlock()
				}
			}()
			done := make(chan error, 1)
			var rec *httptest.ResponseRecorder
			if api {
				rec = httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodGet, "/search/laptop-zc/persona-extensions/conversation?q=quota", nil).WithContext(ctx)
				go func() { handler.ServeHTTP(rec, req); done <- nil }()
			} else {
				go func() {
					_, err := a.action(ctx, &ext.UIRequest{UIParams: wire.UIParams{State: ext.EncodeState(page{}), Action: "search", Values: map[string]string{"q": "replacement"}}})
					done <- err
				}()
			}
			await := func(ch <-chan struct{}, what string) {
				t.Helper()
				select {
				case <-ch:
				case <-time.After(2 * time.Second):
					t.Fatal(what)
				}
			}
			await(nodes.started, "explicit search did not reach the remote call")
			// The initial state read/update is complete and execution is in flight. Hold the state lock before
			// releasing execution so the record update must wait for this test.
			db.mu.Lock()
			locked = true
			nodes.releaseNow()
			await(recordAttempt, "record update did not reach the lock-wait window")
			cancel()
			db.mu.Unlock()
			locked = false
			select {
			case err := <-done:
				if api {
					if rec.Code != http.StatusRequestTimeout {
						t.Fatalf("API lock-wait cancellation status = %d, body=%s", rec.Code, rec.Body.String())
					}
				} else if !errors.Is(err, context.Canceled) {
					t.Fatalf("UI lock-wait cancellation error = %v", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("record update did not finish after lock release")
			}
			assertExplicitRunUnchangedAfterCancellation(t, a)
		})
	}
}

func TestRemoteCachedDetailBypassesLocalPendingAndFailure(t *testing.T) {
	tf := newTestFleet(t)
	tf.f.syncAll(context.Background())
	a := newApp(t.TempDir())
	a.fleet = tf.f
	var implicit atomic.Int32
	a.executeScan = func(_ context.Context, _ *State, prog SearchProgram, ranAt time.Time) *ExecutionResult {
		implicit.Add(1)
		return &ExecutionResult{Program: prog, pending: true, RanAt: ranAt}
	}
	p := page{Mode: modeHit, HitID: "m:m-3c4d/session:sess-desk-1", Query: "quota"}
	assertRemoteTranscript := func() {
		t.Helper()
		v := renderTestView(t, a, p)
		text := viewText(v)
		if !strings.Contains(text, "聊天经过") || !strings.Contains(text, "desktop quota planning") || strings.Contains(text, "正在搜索") || strings.Contains(text, "后台搜索超时") {
			t.Fatalf("cached remote transcript was hidden:\n%s", text)
		}
	}
	assertRemoteTranscript()
	a.scanMu.Lock()
	a.background = &backgroundScan{result: &ExecutionResult{failed: true}}
	a.scanMu.Unlock()
	assertRemoteTranscript()
	if got := implicit.Load(); got != 0 {
		t.Fatalf("cached remote detail started %d local implicit scans", got)
	}
	a.scans.Wait()
}
