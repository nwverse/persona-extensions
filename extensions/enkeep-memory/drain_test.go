package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/history"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/hubapi"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/people"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/rulebook"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/exttest"
	"github.com/nwverse/persona/sdk/go/wire"
)

// TestDrainProtocolExttestRoundTripAndInvalidAction verifies the top-level "drain"
// RPC contract end-to-end through exttest (schema-validated drain/status/resume) and
// confirms invalid actions/timeouts return invalid_params at both SDK and handler layers.
func TestDrainProtocolExttestRoundTripAndInvalidAction(t *testing.T) {
	a := newApp()
	a.rb = rulebook.NewService(nil, nil, time.UTC)
	h := exttest.Start(t, manifest, exttest.Serve(t, program(a)))

	var st wire.DrainResult
	if err := h.Call(wire.MethodDrain, wire.DrainParams{Action: wire.DrainActionStatus}, &st); err != nil {
		t.Fatalf("drain status (initial): %v", err)
	}
	if st.Drained || st.SafeToCutover {
		t.Fatalf("initial status = %+v, want active (not drained/safe)", st)
	}
	if !strings.Contains(st.Detail, "phase=active") {
		t.Fatalf("initial detail = %q, want phase=active", st.Detail)
	}

	var dr wire.DrainResult
	if err := h.Call(wire.MethodDrain, wire.DrainParams{
		Action:    wire.DrainActionDrain,
		TimeoutMS: 2000,
		Reason:    "cutover",
	}, &dr); err != nil {
		t.Fatalf("drain start: %v", err)
	}
	if !dr.Drained || !dr.SafeToCutover || dr.Committing || dr.EstimatedDrainMS != 0 {
		t.Fatalf("drain result = %+v, want drained=true safe_to_cutover=true committing=false est=0", dr)
	}

	// Idempotent second drain fast-returns drained.
	var dr2 wire.DrainResult
	if err := h.Call(wire.MethodDrain, wire.DrainParams{Action: wire.DrainActionDrain, TimeoutMS: 500}, &dr2); err != nil {
		t.Fatalf("second drain: %v", err)
	}
	if !dr2.Drained || !dr2.SafeToCutover {
		t.Fatalf("second drain = %+v, want drained+safe", dr2)
	}

	var st2 wire.DrainResult
	if err := h.Call(wire.MethodDrain, wire.DrainParams{Action: wire.DrainActionStatus}, &st2); err != nil {
		t.Fatalf("drain status (after drain): %v", err)
	}
	if !st2.Drained || !st2.SafeToCutover {
		t.Fatalf("status after drain = %+v, want drained+safe", st2)
	}

	var rs wire.DrainResult
	if err := h.Call(wire.MethodDrain, wire.DrainParams{Action: wire.DrainActionResume}, &rs); err != nil {
		t.Fatalf("drain resume: %v", err)
	}
	if !rs.Resumed || rs.Drained || rs.SafeToCutover {
		t.Fatalf("resume result = %+v, want resumed=true drained=false safe=false", rs)
	}

	// Handler-level invalid_params check.
	for _, bad := range []wire.DrainParams{
		{Action: "bogus"},
		{Action: ""},
		{Action: wire.DrainActionDrain, TimeoutMS: -5},
	} {
		_, err := a.handleDrain(context.Background(), bad)
		var extErr *ext.Error
		if !errors.As(err, &extErr) || extErr.Code != "invalid_params" {
			t.Fatalf("handleDrain(%+v) err = %v, want *ext.Error(invalid_params)", bad, err)
		}
	}

	// Wire-level invalid_params check over raw JSON-lines pipe against ext.Program.Drain.
	a2 := newApp()
	a2.rb = rulebook.NewService(nil, nil, time.UTC)
	run := exttest.Serve(t, program(a2))
	defer run.ToProgram.Close()
	br := bufio.NewReader(run.FromProgram)

	sendRPC := func(id string, method string, params any) map[string]any {
		t.Helper()
		b, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := run.ToProgram.Write(append(b, '\n')); err != nil {
			t.Fatal(err)
		}
		for {
			line, err := br.ReadBytes('\n')
			if err != nil {
				t.Fatalf("read rpc reply for %s: %v", method, err)
			}
			var msg map[string]any
			if err := json.Unmarshal(line, &msg); err != nil {
				t.Fatal(err)
			}
			if gotID, ok := msg["id"].(string); ok && gotID == id {
				return msg
			}
		}
	}

	initReply := sendRPC("1", "initialize", map[string]any{
		"protocol":  ext.Protocol,
		"extension": map[string]any{"id": "enkeep-memory", "version": "0.7.61", "data_dir": t.TempDir()},
		"hub":       map[string]any{"version": "20261220", "timezone": "UTC", "locale": "en"},
	})
	if initReply["error"] != nil {
		t.Fatalf("raw initialize error: %v", initReply["error"])
	}
	badReply := sendRPC("2", "drain", map[string]any{"action": "unknown_action"})
	errObj, _ := badReply["error"].(map[string]any)
	if errObj == nil {
		t.Fatalf("expected invalid_params error for unknown_action, got %v", badReply)
	}
	if codeStr, _ := errObj["code"].(string); codeStr != "invalid_params" {
		rawErr, _ := json.Marshal(errObj)
		if !strings.Contains(string(rawErr), "invalid_params") {
			t.Fatalf("expected invalid_params in error payload, got %s", rawErr)
		}
	}
	_ = run.ToProgram.Close()
	a2.Close()
}

type blockingDrainModel struct {
	entered chan struct{}
	once    sync.Once
	step    string // optional filter: block only when req.Step == step (empty blocks all)
}

func (m *blockingDrainModel) Complete(ctx context.Context, req model.Request) (model.Response, error) {
	if m.step != "" && req.Step != m.step {
		return model.Response{Text: `{}`}, nil
	}
	m.once.Do(func() { close(m.entered) })
	timer := time.NewTimer(60 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return model.Response{}, ctx.Err()
	case <-timer.C:
		return model.Response{Text: `{}`}, nil
	}
}

// TestDrainBoundedConvergenceUnderLongModelCalls verifies that 60s-blocked model calls in
// Daily S2, Weekly S10, and History Lane are actively canceled on drain and converge in <1.5s.
func TestDrainBoundedConvergenceUnderLongModelCalls(t *testing.T) {
	t.Run("daily_s2", func(t *testing.T) {
		dir := t.TempDir()
		st, err := store.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		day := "2026-12-03"
		now := time.Date(2026, 12, 4, 4, 0, 0, 0, time.UTC)
		src := makeV07PR4AppFixture(t, "persona-app", "Synthetic Assistant", day,
			"- 09:00 "+norm.Me+": Always label every synthetic batch clearly before shipping.")
		bm := &blockingDrainModel{entered: make(chan struct{}), step: "daily"}
		a := newApp()
		a.c = &curate.Curator{
			Src:   src,
			Model: bm,
			St:    st,
			Cfg:   curate.Defaults(),
			Loc:   time.UTC,
			Now:   func() time.Time { return now },
			Live:  &curate.Live{},
		}
		st.Lock()
		a.c.Publish()
		st.Unlock()
		defer a.Close()

		if !a.start(context.Background(), "daily", day) {
			t.Fatal("failed to start daily pass")
		}
		select {
		case <-bm.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("daily pass did not reach S2 model call")
		}

		t0 := time.Now()
		res, err := a.handleDrain(context.Background(), wire.DrainParams{
			Action:    wire.DrainActionDrain,
			TimeoutMS: 5000,
			Reason:    "cutover",
		})
		elapsed := time.Since(t0)
		if err != nil {
			t.Fatalf("handleDrain: %v", err)
		}
		if !res.Drained || !res.SafeToCutover {
			t.Fatalf("daily drain result = %+v (elapsed=%s), want drained+safe", res, elapsed)
		}
		if elapsed >= 1500*time.Millisecond {
			t.Fatalf("daily drain converged too slowly: %s (want < 1.5s)", elapsed)
		}
	})

	t.Run("weekly_s10", func(t *testing.T) {
		dir := t.TempDir()
		st, err := store.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		pA := "person:synth-alpha"
		st.Lock()
		st.S.Contacts[pA] = &entry.Contact{
			Person: pA,
			Name:   "Contact Alpha",
			Ties:   map[string]int{people.TieDM: 3},
			Score:  9,
			First:  "2026-11-01",
			Last:   "2026-11-05",
		}
		st.S.Entries["act-1"] = &entry.Entry{
			ID:     "act-1",
			Facet:  entry.People,
			Grain:  entry.Action,
			Person: pA,
			Part:   entry.PartFact,
			Type:   "role",
			Text:   "Synthetic operations lead",
			Status: entry.Stable,
			First:  "2026-11-02",
			Last:   "2026-11-02",
			Count:  1,
			Evidence: []entry.Evidence{{
				Ref: "chats/g1", Day: "2026-11-02", Quote: "Leads weekly operations.", Who: pA,
			}},
		}
		if err := st.Save(); err != nil {
			st.Unlock()
			t.Fatal(err)
		}
		st.Unlock()

		bm := &blockingDrainModel{entered: make(chan struct{}), step: "cards"}
		a := newApp()
		a.c = &curate.Curator{
			Model: bm,
			St:    st,
			Cfg:   curate.Defaults(),
			Loc:   time.UTC,
			Now:   func() time.Time { return time.Date(2026, 11, 9, 6, 0, 0, 0, time.UTC) },
			Live:  &curate.Live{},
			Cards: curate.PeopleCards{},
		}
		st.Lock()
		a.c.Publish()
		st.Unlock()
		defer a.Close()

		if !a.start(context.Background(), "weekly", "2026-W45") {
			t.Fatal("failed to start weekly pass")
		}
		select {
		case <-bm.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("weekly pass did not reach S10 cards call")
		}

		t0 := time.Now()
		res, err := a.handleDrain(context.Background(), wire.DrainParams{
			Action:    wire.DrainActionDrain,
			TimeoutMS: 5000,
			Reason:    "cutover",
		})
		elapsed := time.Since(t0)
		if err != nil {
			t.Fatalf("handleDrain weekly: %v", err)
		}
		if !res.Drained || !res.SafeToCutover {
			t.Fatalf("weekly drain result = %+v (elapsed=%s), want drained+safe", res, elapsed)
		}
		if elapsed >= 1500*time.Millisecond {
			t.Fatalf("weekly drain converged too slowly: %s (want < 1.5s)", elapsed)
		}
		cp, lerr := curate.LoadWeeklyCheckpoint(dir)
		if lerr != nil || cp == nil {
			t.Fatalf("expected persisted weekly checkpoint after cancel, got %+v, %v", cp, lerr)
		}
		if cp.Counts["cards_errors"] != 0 {
			t.Fatalf("weekly checkpoint cards_errors = %d, want 0", cp.Counts["cards_errors"])
		}
	})

	t.Run("history_lane", func(t *testing.T) {
		a, _ := newQueuedH2App(t, curate.HistoryModePilot)
		defer a.Close()
		cfg := a.cfg()
		cfg.HistoryLane.PilotMonths = []string{"2025-06"}
		a.c.Cfg = cfg

		entered := make(chan struct{})
		var once sync.Once
		a.histSeams = &historyRunSeams{
			Caller: &drainBlockingHistoryCaller{
				fn: func(ctx context.Context, _ history.ContractRequest) (string, error) {
					once.Do(func() { close(entered) })
					timer := time.NewTimer(60 * time.Second)
					defer timer.Stop()
					select {
					case <-ctx.Done():
						return "", ctx.Err()
					case <-timer.C:
						return wiringSynthAnswer, nil
					}
				},
			},
		}
		a.histMu.Lock()
		a.histLastDiscover = time.Now()
		a.histMu.Unlock()

		a.maybeRunHistory(context.Background())
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("history lane round did not enter caller")
		}

		t0 := time.Now()
		res, err := a.handleDrain(context.Background(), wire.DrainParams{
			Action:    wire.DrainActionDrain,
			TimeoutMS: 5000,
			Reason:    "cutover",
		})
		elapsed := time.Since(t0)
		if err != nil {
			t.Fatalf("handleDrain history: %v", err)
		}
		if !res.Drained || !res.SafeToCutover {
			t.Fatalf("history drain result = %+v (elapsed=%s), want drained+safe", res, elapsed)
		}
		if elapsed >= 1500*time.Millisecond {
			t.Fatalf("history drain converged too slowly: %s (want < 1.5s)", elapsed)
		}
	})
}

type drainBlockingHistoryCaller struct {
	fn func(ctx context.Context, req history.ContractRequest) (string, error)
}

func (c *drainBlockingHistoryCaller) CallContract(ctx context.Context, req history.ContractRequest) (string, error) {
	return c.fn(ctx, req)
}

// TestDrainWriteCriticalSectionGuardNonBlockingStatus verifies that holding Store.saveMu
// during disk persistence never blocks action="status", reports Committing=true /
// SafeToCutover=false, and flips to SafeToCutover=true immediately once the save completes.
func TestDrainWriteCriticalSectionGuardNonBlockingStatus(t *testing.T) {
	a, st := toolApp(t)
	defer a.Close()

	enteredWrite := make(chan struct{})
	releaseWrite := make(chan struct{})
	var hookOnce sync.Once
	st.BeforeStateWriteHook = func() error {
		hookOnce.Do(func() { close(enteredWrite) })
		<-releaseWrite
		return nil
	}

	saveDone := make(chan error, 1)
	go func() {
		st.Lock()
		st.S.Entries["e-guard"] = &entry.Entry{
			ID: "e-guard", Facet: entry.Interaction, Grain: entry.Action,
			Type: "rule", Text: "Synthetic guard rule", Status: entry.Stable,
			First: "2026-12-01", Last: "2026-12-01",
		}
		err := st.Save()
		st.Unlock()
		saveDone <- err
	}()

	select {
	case <-enteredWrite:
	case <-time.After(3 * time.Second):
		t.Fatal("save did not reach BeforeStateWriteHook")
	}

	// Trigger drain with short initial wait; must return intermediate committing state with nil error.
	res, err := a.handleDrain(context.Background(), wire.DrainParams{
		Action:    wire.DrainActionDrain,
		TimeoutMS: 50,
		Reason:    "cutover",
	})
	if err != nil {
		t.Fatalf("handleDrain during write: %v", err)
	}
	if !res.Committing || res.SafeToCutover || res.Drained {
		t.Fatalf("drain during save = %+v, want committing=true safe=false drained=false", res)
	}

	// Concurrent status polling must be zero-blocking even while saveMu and st.mu are held.
	statusStart := time.Now()
	stRes, err := a.handleDrain(context.Background(), wire.DrainParams{Action: wire.DrainActionStatus})
	statusElapsed := time.Since(statusStart)
	if err != nil {
		t.Fatalf("status during write: %v", err)
	}
	if statusElapsed > 100*time.Millisecond {
		t.Fatalf("status blocked for %s while saveMu held", statusElapsed)
	}
	if !stRes.Committing || stRes.SafeToCutover || stRes.Drained {
		t.Fatalf("status during save = %+v, want committing=true safe=false drained=false", stRes)
	}
	if !strings.Contains(stRes.Detail, "saves=1") {
		t.Fatalf("status detail = %q, want saves=1", stRes.Detail)
	}

	// Release the disk write; status must converge immediately to safe_to_cutover=true.
	close(releaseWrite)
	if serr := <-saveDone; serr != nil {
		t.Fatalf("Save: %v", serr)
	}
	st.BeforeStateWriteHook = nil

	deadline := time.Now().Add(2 * time.Second)
	for {
		after, err := a.handleDrain(context.Background(), wire.DrainParams{Action: wire.DrainActionStatus})
		if err != nil {
			t.Fatalf("status after write: %v", err)
		}
		if after.Drained && after.SafeToCutover && !after.Committing {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("status did not converge to safe_to_cutover=true after save release: %+v", after)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestDrainResumeIdempotencyEpochOrderingAndPauseOrthogonality verifies:
//   - resume on already-active app returns Resumed=true idempotently;
//   - pause_background=true is strictly orthogonal to drain/resume;
//   - an in-flight drain monitor superseded by resume (epoch bump) cannot flip phase back to drained;
//   - resume after Close() returns Resumed=false and a clear error.
func TestDrainResumeIdempotencyEpochOrderingAndPauseOrthogonality(t *testing.T) {
	a, st := toolApp(t)

	// 1. Idempotent resume while already active.
	r0, err := a.handleDrain(context.Background(), wire.DrainParams{Action: wire.DrainActionResume})
	if err != nil || !r0.Resumed || r0.Drained || r0.SafeToCutover {
		t.Fatalf("resume when active = %+v, %v; want resumed=true nil err", r0, err)
	}

	// 2. pause_background=true stays true across drain -> resume.
	a.SetPauseBackground(true)
	if !a.backgroundPaused() {
		t.Fatal("expected pause_background=true")
	}
	d1, err := a.handleDrain(context.Background(), wire.DrainParams{Action: wire.DrainActionDrain, TimeoutMS: 500})
	if err != nil || !d1.Drained || !d1.SafeToCutover {
		t.Fatalf("drain with pause_background=true = %+v, %v", d1, err)
	}
	r1, err := a.handleDrain(context.Background(), wire.DrainParams{Action: wire.DrainActionResume})
	if err != nil || !r1.Resumed {
		t.Fatalf("resume with pause_background=true = %+v, %v", r1, err)
	}
	if !a.backgroundPaused() {
		t.Fatal("resume must never mutate user pause_background=true")
	}
	a.SetPauseBackground(false)

	// 3. Epoch out-of-order guard: hold a save while drain starts, issue resume before save ends,
	// then release the save and confirm the stale drain monitor never flips phase to drained.
	releaseSave := st.BeginInFlightSave()
	d2, err := a.handleDrain(context.Background(), wire.DrainParams{Action: wire.DrainActionDrain, TimeoutMS: 30})
	if err != nil || d2.Drained || !d2.Committing {
		t.Fatalf("drain with held save = %+v, %v", d2, err)
	}
	r2, err := a.handleDrain(context.Background(), wire.DrainParams{Action: wire.DrainActionResume})
	if err != nil || !r2.Resumed {
		t.Fatalf("concurrent resume = %+v, %v", r2, err)
	}
	releaseSave()
	time.Sleep(40 * time.Millisecond)

	s2, err := a.handleDrain(context.Background(), wire.DrainParams{Action: wire.DrainActionStatus})
	if err != nil {
		t.Fatalf("status after stale drain release: %v", err)
	}
	if s2.Drained || s2.SafeToCutover || !strings.Contains(s2.Detail, "phase=active") {
		t.Fatalf("stale drain overwrote resume! status = %+v", s2)
	}

	// 4. resume after Close() fails cleanly with Resumed=false.
	a.Close()
	rClosed, err := a.handleDrain(context.Background(), wire.DrainParams{Action: wire.DrainActionResume})
	if err == nil || rClosed.Resumed {
		t.Fatalf("resume after Close() = %+v, %v; want error and Resumed=false", rClosed, err)
	}
}

type countingProfileHub struct {
	hubapi.None
	profileChecks atomic.Int32
}

func (h *countingProfileHub) SupportsPersonProfiles(context.Context) (bool, error) {
	h.profileChecks.Add(1)
	return false, nil
}

// TestDrainBlocksTickJumpTheGun verifies that tick() returns immediately while draining so
// retryAfterPause, releaseProfiles, TryStartBackfill, scheduleFast, and maybeRunHistory all execute 0 times.
func TestDrainBlocksTickJumpTheGun(t *testing.T) {
	a, st := newQueuedH2App(t, curate.HistoryModeShadow)
	defer a.Close()

	cfg := a.cfg()
	cfg.BackfillDays = 7
	cfg.FastMinutes = 1
	cfg.DailyAt = "00:01"
	a.c.Cfg = cfg

	hubStub := &countingProfileHub{}
	a.c.Hub = hubStub
	a.c.Now = func() time.Time { return time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC) }

	a.mu.Lock()
	a.paused = []string{"2026-12-09"}
	a.tried = []string{"2026-12-09"}
	a.lastFast = time.Time{}
	a.mu.Unlock()

	var fastCalls, passCalls, histCalls atomic.Int32
	a.fastRun = func(context.Context) error {
		fastCalls.Add(1)
		return nil
	}
	a.startPassForTest = func(_ context.Context, _, _ string) bool {
		passCalls.Add(1)
		return true
	}
	a.histSeams = &historyRunSeams{
		Caller: &drainBlockingHistoryCaller{
			fn: func(context.Context, history.ContractRequest) (string, error) {
				histCalls.Add(1)
				return wiringSynthAnswer, nil
			},
		},
	}

	dr, err := a.handleDrain(context.Background(), wire.DrainParams{Action: wire.DrainActionDrain, TimeoutMS: 1000})
	if err != nil || !dr.Drained || !dr.SafeToCutover {
		t.Fatalf("drain = %+v, %v", dr, err)
	}

	// Trigger tick and history scheduler multiple times while drained.
	for range 3 {
		a.tick(context.Background())
		a.maybeRunHistory(context.Background())
	}
	time.Sleep(30 * time.Millisecond)

	if fastCalls.Load() != 0 {
		t.Fatalf("fastRun invoked %d times while draining", fastCalls.Load())
	}
	if passCalls.Load() != 0 {
		t.Fatalf("startPass invoked %d times while draining", passCalls.Load())
	}
	if histCalls.Load() != 0 {
		t.Fatalf("history lane invoked %d times while draining", histCalls.Load())
	}
	if hubStub.profileChecks.Load() != 0 {
		t.Fatalf("releaseProfiles invoked %d times while draining", hubStub.profileChecks.Load())
	}
	a.mu.Lock()
	pausedLeft := len(a.paused)
	a.mu.Unlock()
	if pausedLeft != 1 {
		t.Fatalf("retryAfterPause mutated a.paused while draining: len=%d, want 1", pausedLeft)
	}
	st.Lock()
	bf := st.S.Backfill
	st.Unlock()
	if bf != nil {
		t.Fatalf("TryStartBackfill initialized Backfill while draining: %+v", bf)
	}
}

// TestDrainHistoryLaneZeroLossAndLiveDeltaResume verifies:
//   - history_lane flushes committed units via flushHistoryOnDrain() with zero data loss and consistent sidecars;
//   - LiveDelta pauses on drain without closing deltaCloseCh and resumes cleanly after action="resume".
func TestDrainHistoryLaneZeroLossAndLiveDeltaResume(t *testing.T) {
	t.Run("history_zero_loss", func(t *testing.T) {
		a, st := newQueuedH2App(t, curate.HistoryModePilot)
		defer a.Close()

		// Enqueue a second synthetic history unit so unit 1 commits and unit 2 blocks on ctx.Done().
		hs, err := history.Open(st.Dir)
		if err != nil {
			t.Fatal(err)
		}
		item2 := history.QueueItem{
			Chat: "h2-open-dm", Day: "2025-06-14", Fingerprint: "fp-wiring-2",
			Era: history.EraHistory, Source: "synth-im", Batch: "wiring-test",
			EnqueuedAt: "2026-12-01T00:00:01Z", Kind: history.QueueKindEnqueued,
		}
		if _, err := hs.TypedQueue().EnqueueIfNew(item2); err != nil {
			t.Fatalf("enqueue second item: %v", err)
		}

		// Force sequential concurrency=1 so unit 1 completes before unit 2 starts.
		cfg := a.cfg()
		cfg.HistoryLane.MaxConcurrency = 1
		cfg.HistoryLane.PilotMonths = []string{"2025-06"}
		a.c.Cfg = cfg
		a.histMu.Lock()
		a.histLastDiscover = time.Now()
		a.histMu.Unlock()

		unit2Entered := make(chan struct{})
		var calls atomic.Int32
		a.histSeams = &historyRunSeams{
			Caller: &drainBlockingHistoryCaller{
				fn: func(ctx context.Context, _ history.ContractRequest) (string, error) {
					n := calls.Add(1)
					if n == 1 {
						return wiringSynthAnswer, nil
					}
					close(unit2Entered)
					<-ctx.Done()
					return "", ctx.Err()
				},
			},
		}

		a.maybeRunHistory(context.Background())
		select {
		case <-unit2Entered:
		case <-time.After(5 * time.Second):
			t.Fatal("history lane did not reach unit 2")
		}

		dr, err := a.handleDrain(context.Background(), wire.DrainParams{
			Action:    wire.DrainActionDrain,
			TimeoutMS: 5000,
			Reason:    "cutover",
		})
		if err != nil || !dr.Drained || !dr.SafeToCutover {
			t.Fatalf("history drain = %+v, %v", dr, err)
		}

		// Re-open the store from disk to verify unit 1's entry was durably persisted with zero loss.
		reopened, err := store.Open(st.Dir)
		if err != nil {
			t.Fatalf("reopen store: %v", err)
		}
		defer reopened.Close()
		found := 0
		for _, e := range reopened.S.Entries {
			if e != nil && strings.Contains(e.Text, "blue can") {
				found++
			}
		}
		if found != 1 {
			t.Fatalf("reopened store has %d history entries matching unit 1, want 1", found)
		}
	})

	t.Run("livedelta_resumes_after_drain", func(t *testing.T) {
		a, st := toolApp(t)
		defer a.Close()

		entryID := "e-ld-drain"
		st.Lock()
		st.S.Entries[entryID] = &entry.Entry{
			ID: entryID, Facet: entry.Interaction, Grain: entry.Action,
			Type: "rule", Text: "Synthetic live-delta rule", Status: entry.Stable,
			First: "2026-12-01", Last: "2026-12-01", Count: 2,
		}
		if err := st.Save(); err != nil {
			st.Unlock()
			t.Fatal(err)
		}
		a.c.Publish()
		// Keep store locked so initial scheduleLiveDeltaDrain worker spins waiting for lock.
		if _, _, err := st.LiveDelta().Append(store.LiveDeltaEvent{
			Kind:      store.LiveDeltaMarkWrong,
			At:        "2026-12-02T00:00:00Z",
			Day:       "2026-12-02",
			TargetIDs: []string{entryID},
			MarkedBy:  "user",
			Reason:    "synthetic drain test",
		}); err != nil {
			st.Unlock()
			t.Fatal(err)
		}
		a.scheduleLiveDeltaDrain()

		// Drain must pause and converge the LiveDelta worker without closing deltaCloseCh.
		dr, err := a.handleDrain(context.Background(), wire.DrainParams{
			Action:    wire.DrainActionDrain,
			TimeoutMS: 2000,
			Reason:    "cutover",
		})
		st.Unlock()
		if err != nil || !dr.Drained || !dr.SafeToCutover {
			t.Fatalf("drain with active LiveDelta worker = %+v, %v", dr, err)
		}

		// deltaCloseCh must remain open so resume can restart draining.
		a.deltaDrainMu.Lock()
		closeCh := a.deltaCloseCh
		closedFlag := a.deltaDrainClosed
		a.deltaDrainMu.Unlock()
		if closedFlag {
			t.Fatal("drain set deltaDrainClosed=true; only Close() may close it")
		}
		if closeCh != nil {
			select {
			case <-closeCh:
				t.Fatal("drain closed deltaCloseCh; LiveDelta would be permanently broken after resume")
			default:
			}
		}

		// Pending LiveDelta remains queued while drained; resume must restart worker and persist it.
		pendingBefore, _ := st.LiveDelta().PendingUpTo()
		if len(pendingBefore) == 0 {
			t.Fatal("expected pending LiveDelta event to remain queued until resume")
		}

		rs, err := a.handleDrain(context.Background(), wire.DrainParams{Action: wire.DrainActionResume})
		if err != nil || !rs.Resumed {
			t.Fatalf("resume = %+v, %v", rs, err)
		}

		deadline := time.Now().Add(3 * time.Second)
		for {
			rem, _ := st.LiveDelta().PendingUpTo()
			if len(rem) == 0 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("LiveDelta did not resume draining after action=resume; remaining=%d", len(rem))
			}
			time.Sleep(15 * time.Millisecond)
		}
		st.Lock()
		got := st.S.Entries[entryID]
		st.Unlock()
		if got == nil || len(got.Verdicts) == 0 || got.Verdicts[len(got.Verdicts)-1].Mark != "wrong" {
			t.Fatalf("entry after resumed LiveDelta drain = %+v, want latest verdict mark=wrong", got)
		}
	})
}

// TestDrainConcurrentStressRace hammers drain/status/resume/Close concurrently with read RPCs
// (memory.entries, memory.tension_brief) and write events (kb.forgotten, kb.changed) under -race.
func TestDrainConcurrentStressRace(t *testing.T) {
	a, st := toolApp(t)
	if a.c.Live == nil {
		a.c.Live = &curate.Live{}
	}
	st.Lock()
	st.S.Entries["e-race-1"] = &entry.Entry{
		ID: "e-race-1", Facet: entry.Interaction, Grain: entry.Action,
		Type: "rule", Text: "Synthetic concurrent read rule", Status: entry.Stable,
		First: "2026-12-01", Last: "2026-12-01", Count: 2,
	}
	if err := st.Save(); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	a.c.Publish()
	st.Unlock()

	// Verify read RPCs continue succeeding while drained.
	if res, err := a.handleDrain(context.Background(), wire.DrainParams{Action: wire.DrainActionDrain, TimeoutMS: 1000}); err != nil || !res.Drained {
		t.Fatalf("initial drain = %+v, %v", res, err)
	}
	if _, err := a.memory(context.Background(), "entries", json.RawMessage(`{"contribution":"memory","limit":10}`)); err != nil {
		t.Fatalf("memory.entries during drain failed: %v", err)
	}
	if _, err := a.memory(context.Background(), "tension_brief", json.RawMessage(`{"contribution":"memory","domain":"work","current_fork":"synthetic drain read check"}`)); err != nil {
		t.Fatalf("memory.tension_brief during drain failed: %v", err)
	}
	_, _ = a.handleDrain(context.Background(), wire.DrainParams{Action: wire.DrainActionResume})

	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()

	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for ctx.Err() == nil {
				switch worker % 4 {
				case 0:
					_, _ = a.handleDrain(context.Background(), wire.DrainParams{Action: wire.DrainActionDrain, TimeoutMS: 10})
					_, _ = a.handleDrain(context.Background(), wire.DrainParams{Action: wire.DrainActionStatus})
				case 1:
					_, _ = a.handleDrain(context.Background(), wire.DrainParams{Action: wire.DrainActionResume})
					_, _ = a.handleDrain(context.Background(), wire.DrainParams{Action: wire.DrainActionStatus})
				case 2:
					_, _ = a.memory(context.Background(), "entries", json.RawMessage(`{"contribution":"memory","limit":5}`))
					_, _ = a.memory(context.Background(), "tension_brief", json.RawMessage(`{"contribution":"memory","domain":"work","current_fork":"synthetic drain read check"}`))
				case 3:
					_, _ = a.event(context.Background(), "kb.forgotten", json.RawMessage(`{"source":"chats/synth-forget"}`))
					_, _ = a.event(context.Background(), "kb.changed", json.RawMessage(`{"kind":"chats","id":"synth-chat","what":"messages"}`))
				}
			}
		}(i)
	}
	time.Sleep(150 * time.Millisecond)
	a.Close()
	cancel()
	wg.Wait()
}

// TestDrainDetailSanitization asserts that DrainResult.Detail contains only fixed structured
// ASCII tokens and numeric counts across every state, with zero leakage of names, chats, paths, or hosts.
func TestDrainDetailSanitization(t *testing.T) {
	a, st := toolApp(t)
	defer a.Close()

	secretChat := "ConfidentialChatTitle"
	secretPerson := "SyntheticSecretPerson"
	secretPath := "/private/home/state.json"
	secretHost := "internal-host-99"

	// Put synthetic sensitive strings into running metadata and drain reason to confirm they never leak.
	a.mu.Lock()
	a.running = "daily " + secretChat
	a.mu.Unlock()
	a.drain.activeRunKind.Store(int32(drainRunDaily))
	a.drain.activeRun.Store(1)
	a.drain.activeHist.Store(1)
	releaseSave := st.BeginInFlightSave()
	releaseWrite := a.beginWrite()

	allowedPattern := regexp.MustCompile(`^[a-z0-9_=, ]+$`)
	checkDetail := func(label string, detail string) {
		t.Helper()
		if !allowedPattern.MatchString(detail) {
			t.Fatalf("%s: detail %q does not match strict sanitized pattern", label, detail)
		}
		for _, forbidden := range []string{secretChat, secretPerson, secretPath, secretHost, "/"} {
			if strings.Contains(detail, forbidden) {
				t.Fatalf("%s: detail %q leaked forbidden token %q", label, detail, forbidden)
			}
		}
	}

	sActive, _ := a.handleDrain(context.Background(), wire.DrainParams{Action: wire.DrainActionStatus})
	checkDetail("active_busy", sActive.Detail)
	if !strings.Contains(sActive.Detail, "active=daily,hist") || !strings.Contains(sActive.Detail, "saves=1") || !strings.Contains(sActive.Detail, "writes=1") {
		t.Fatalf("unexpected busy detail: %q", sActive.Detail)
	}

	dMid, _ := a.handleDrain(context.Background(), wire.DrainParams{
		Action:    wire.DrainActionDrain,
		TimeoutMS: 20,
		Reason:    secretHost + ":" + secretPath + ":" + secretPerson,
	})
	checkDetail("draining_mid", dMid.Detail)

	a.drain.activeRun.Store(0)
	a.drain.activeRunKind.Store(int32(drainRunNone))
	a.drain.activeHist.Store(0)
	releaseSave()
	releaseWrite()

	dDone, _ := a.handleDrain(context.Background(), wire.DrainParams{Action: wire.DrainActionDrain, TimeoutMS: 1000})
	checkDetail("drained", dDone.Detail)

	rRes, _ := a.handleDrain(context.Background(), wire.DrainParams{Action: wire.DrainActionResume})
	checkDetail("resumed", rRes.Detail)

	a.Close()
	sClosed, _ := a.handleDrain(context.Background(), wire.DrainParams{Action: wire.DrainActionStatus})
	checkDetail("closing", sClosed.Detail)
}

var _ io.Closer = (*store.Store)(nil)
