package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// TestDailyTxnAppWritersAndReaders: while a daily pass's transaction is open (its store lock released for a call),
// a recording mark goes to the durable busy-time file and the pending set rather than only into memory the pass may
// drop, a non-blocking reader sees the published snapshot and not the pass's uncommitted state, and a person-card
// undo is refused before any write to the hub. After the pass stops and the store is read again the mark is written.
func TestDailyTxnAppWritersAndReaders(t *testing.T) {
	a, st := toolApp(t)
	a.c.Live = &curate.Live{}
	st.Lock()
	a.c.Publish()
	st.BeginTxn()
	st.S.Cursors["uncommitted-placeholder"] = "x"
	st.Unlock()

	a.markRecordingDirty("rec-placeholder", "changed")
	a.mu.Lock()
	_, pending := a.pendingDirtyRecordings["rec-placeholder"]
	a.mu.Unlock()
	if !pending {
		t.Fatal("the recording mark made during the pass is not pending")
	}

	seen := "unread"
	if !a.withStateNonBlocking(func(s *store.State) { seen = s.Cursors["uncommitted-placeholder"] }) {
		t.Fatal("no state was read")
	}
	if seen != "" {
		t.Fatalf("a non-blocking reader saw the pass's uncommitted state (%q)", seen)
	}

	if _, err := call(t, a, "enkeep_people_manage", map[string]any{"action": "undo", "applied_id": "A-placeholder"}); err == nil {
		t.Fatal("an undo went through while a daily pass was in flight")
	}

	// The pass stops before its commit: the store is read again, and the pending mark is written then.
	st.Lock()
	st.AbortTxn()
	if err := st.ReloadFromDiskLocked(); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	st.Unlock()
	a.mu.Lock()
	dirty := a.takePendingDirtyLocked()
	a.mu.Unlock()
	if !a.persistDirtyRecordings(dirty) {
		t.Fatal("the pending marks were not written after the reload")
	}
	st.Lock()
	reason := st.S.DirtyRecordings["rec-placeholder"]
	st.Unlock()
	if reason == "" {
		t.Fatal("the recording mark was lost with the stopped pass")
	}
}

// TestDailyStatusSurfaces reads a stopped day's checkpoint through the three read-only surfaces (the daily-status
// CLI, enkeep_rerun_status and extension.drain), then lets passes start again with {"resume":true}.
func TestDailyStatusSurfaces(t *testing.T) {
	a, st := toolApp(t)
	const day = "2026-11-08"
	dir := curate.DailyCheckpointDir(st.Dir, day)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	meta := map[string]any{"version": curate.DailyCheckpointVersion, "day": day, "stage": curate.DailyStageS2,
		"completed_stages": []string{curate.DailyStageS1}, "done": 3, "total": 10, "running": false,
		"graceful_stop": true, "stop_reason": "context canceled", "resumes": 1}
	b, _ := json.Marshal(meta)
	if err := os.WriteFile(filepath.Join(dir, "meta.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := dailyStatusCmd([]string{"-state", st.Dir, "-json"}, &out); err != nil {
		t.Fatal(err)
	}
	var probe curate.DailyProbe
	if err := json.Unmarshal(out.Bytes(), &probe); err != nil {
		t.Fatalf("daily-status -json: %v\n%s", err, out.String())
	}
	if !probe.SafeToCutover || len(probe.Days) != 1 || probe.Days[0].Day != day || !probe.Days[0].Pending ||
		!probe.Days[0].GracefulStop || probe.Days[0].Done != 3 {
		t.Fatalf("daily-status -json = %+v", probe)
	}
	out.Reset()
	if err := dailyStatusCmd([]string{"-state", st.Dir}, &out); err != nil || !strings.Contains(out.String(), "safe_to_cutover=true") {
		t.Fatalf("daily-status text: %v\n%s", err, out.String())
	}
	if err := dailyStatusCmd(nil, &out); err == nil {
		t.Fatal("daily-status without -state did not fail")
	}

	status, err := call(t, a, "enkeep_rerun_status", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(status, "Daily checkpoint: "+day) || !strings.Contains(status, "graceful_stop=true") ||
		!strings.Contains(status, "safe_to_cutover=true") {
		t.Fatalf("enkeep_rerun_status:\n%s", status)
	}

	res, err := a.event(context.Background(), "extension.drain", json.RawMessage(`{"timeout_ms":500}`))
	if err != nil {
		t.Fatal(err)
	}
	m, _ := res.(map[string]any)
	if m["drained"] != true || m["safe_to_cutover"] != true {
		t.Fatalf("extension.drain = %v", res)
	}
	res, err = a.event(context.Background(), "extension.drain", json.RawMessage(`{"resume":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := res.(map[string]any); m["resumed"] != true {
		t.Fatalf("extension.drain resume = %v", res)
	}
	a.mu.Lock()
	draining := a.draining
	a.mu.Unlock()
	if draining {
		t.Fatal("passes are still held after the resume")
	}
}
