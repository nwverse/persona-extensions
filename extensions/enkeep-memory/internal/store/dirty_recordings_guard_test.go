package store

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestDirtyRecordingsClearGuardedAgainstConcurrentMarks(t *testing.T) {
	for _, split := range []bool{false, true} {
		name := "single_file"
		if split {
			name = "split_layout"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			st, err := Open(dir)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			st.S.DirtyRecordings = map[string]string{
				"rec-stale":            "kb.changed:metadata",
				"rec-concurrent-same":  "kb.changed:metadata",
				"rec-concurrent-state": "kb.changed:v1",
				"rec-stage3-redirty":   "kb.changed:v1",
			}
			if err := st.Save(); err != nil {
				t.Fatalf("initial Save: %v", err)
			}
			if split {
				if _, err := st.MigrateToSplit(SplitMigrateOptions{}); err != nil {
					t.Fatalf("MigrateToSplit: %v", err)
				}
			}

			st.Lock()
			snap := st.SnapshotDirtyRecordingsLocked()
			st.Unlock()

			// Concurrent durable mark arrives for rec-concurrent-same with the exact same reason string.
			if err := st.MarkRecordingsDirtyDurable(map[string]string{
				"rec-concurrent-same": "kb.changed:metadata",
			}); err != nil {
				t.Fatalf("MarkRecordingsDirtyDurable: %v", err)
			}

			// Concurrent direct state mutation updates rec-concurrent-state to a newer reason.
			st.Lock()
			st.S.DirtyRecordings["rec-concurrent-state"] = "kb.changed:v2"

			// Stage 2 clears rec-stage3-redirty while no concurrent mark has arrived for it yet.
			clearedStage2, preservedStage2 := st.ClearDirtyRecordingsLocked([]string{"rec-stage3-redirty"}, snap)
			if len(clearedStage2) != 1 || clearedStage2[0] != "rec-stage3-redirty" || len(preservedStage2) != 0 {
				st.Unlock()
				t.Fatalf("stage2 clear = (%v, %v), want ([rec-stage3-redirty], [])", clearedStage2, preservedStage2)
			}
			st.Unlock()

			// Later during Stage 3, rec-stage3-redirty receives a fresh kb.changed durable mark.
			if err := st.MarkRecordingsDirtyDurable(map[string]string{
				"rec-stage3-redirty": "kb.changed:v2",
			}); err != nil {
				t.Fatalf("MarkRecordingsDirtyDurable stage3: %v", err)
			}

			// Stage 5 clears non-admitted recordings and preserves late concurrent durable marks.
			st.Lock()
			cleared, preserved := st.ClearDirtyRecordingsLocked([]string{
				"rec-stale",
				"rec-concurrent-same",
				"rec-concurrent-state",
			}, snap)
			st.PreserveConcurrentDirtyRecordingsLocked(snap)
			err = st.Save()
			st.Unlock()
			if err != nil {
				t.Fatalf("commit Save: %v", err)
			}

			if len(cleared) != 1 || cleared[0] != "rec-stale" {
				t.Fatalf("cleared = %v, want [rec-stale]", cleared)
			}
			if len(preserved) != 2 {
				t.Fatalf("preserved = %v, want 2 concurrent entries", preserved)
			}
			if _, still := st.S.DirtyRecordings["rec-stale"]; still {
				t.Fatalf("rec-stale should be cleared in memory: %+v", st.S.DirtyRecordings)
			}
			for _, id := range []string{"rec-concurrent-same", "rec-concurrent-state", "rec-stage3-redirty"} {
				if st.S.DirtyRecordings[id] == "" {
					t.Fatalf("%s lost from in-memory DirtyRecordings: %+v", id, st.S.DirtyRecordings)
				}
			}

			side := st.DirtyRecordingsSidecar()
			if _, still := side["rec-stale"]; still {
				t.Fatalf("rec-stale leaked in sidecar: %+v", side)
			}
			for _, id := range []string{"rec-concurrent-same", "rec-concurrent-state", "rec-stage3-redirty"} {
				if side[id] == "" {
					t.Fatalf("%s lost from dirty-recordings sidecar: %+v", id, side)
				}
			}

			// Reload from disk to verify persistence across restart.
			reloaded, err := Open(dir)
			if err != nil {
				t.Fatalf("reopen: %v", err)
			}
			if _, still := reloaded.S.DirtyRecordings["rec-stale"]; still {
				t.Fatalf("rec-stale persisted after reload: %+v", reloaded.S.DirtyRecordings)
			}
			for _, id := range []string{"rec-concurrent-same", "rec-concurrent-state", "rec-stage3-redirty"} {
				if reloaded.S.DirtyRecordings[id] == "" {
					t.Fatalf("%s missing after reload: %+v", id, reloaded.S.DirtyRecordings)
				}
			}
		})
	}
}

func TestRunRecordingByKindSerializationAndProjection(t *testing.T) {
	// Empty RecordingByKind and RecordingKinds must be omitted from JSON (backward compatibility).
	emptyRun := &Run{ID: "daily-2026-09-01-1", Kind: "daily", Period: "2026-09-01", Counts: map[string]int{"passed": 1}}
	b, err := json.Marshal(emptyRun)
	if err != nil {
		t.Fatalf("marshal emptyRun: %v", err)
	}
	if strings.Contains(string(b), "recording_by_kind") {
		t.Fatalf("expected recording_by_kind to be omitted when empty, got %s", string(b))
	}
	emptyFunnel := Funnel{Chats: map[string]int{"rule->include": 1}, Tokens: map[string]int{"include": 100}, Admitted: 1, Sources: map[string]int{"chats": 1}}
	fb, err := json.Marshal(emptyFunnel)
	if err != nil {
		t.Fatalf("marshal emptyFunnel: %v", err)
	}
	if strings.Contains(string(fb), "recording_kinds") {
		t.Fatalf("expected recording_kinds to be omitted when empty, got %s", string(fb))
	}

	// Populated RecordingByKind survives deep cloning, ProjectState, and split-layout round-trip.
	dir := t.TempDir()
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	run := &Run{
		ID:      "daily-2026-09-02-1",
		Kind:    "daily",
		Period:  "2026-09-02",
		Started: "2026-09-02T00:00:00Z",
		Counts:  map[string]int{"passed": 3, "rejected": 4},
		RecordingByKind: map[string]*RecordingKindStats{
			"day": {
				Scanned:      1,
				Admitted:     1,
				Digested:     1,
				Passed:       2,
				Rejected:     1,
				RejectByCode: map[string]int{"IMPACT_OBJECT": 1},
			},
			"meeting": {
				Scanned:      2,
				Admitted:     2,
				Digested:     2,
				Passed:       1,
				Rejected:     3,
				RejectByCode: map[string]int{"NOT_ABOUT_OWNER": 3},
			},
		},
	}
	st.S.Runs = append(st.S.Runs, run)
	st.S.Funnel["2026-09-02"] = Funnel{
		Chats:          map[string]int{"D1_meeting->include": 3},
		Tokens:         map[string]int{"include": 300},
		Admitted:       3,
		Sources:        map[string]int{"recordings": 3},
		RecordingKinds: map[string]int{"day": 1, "meeting": 2},
	}

	proj := st.S.ReadProjection(time.Date(2026, 9, 2, 12, 0, 0, 0, time.UTC))
	proj.Runs[0].RecordingByKind["meeting"].RejectByCode["NOT_ABOUT_OWNER"] = 99
	proj.Funnel["2026-09-02"].RecordingKinds["meeting"] = 99
	if st.S.Runs[0].RecordingByKind["meeting"].RejectByCode["NOT_ABOUT_OWNER"] != 3 {
		t.Fatalf("ReadProjection shared RecordingByKind map with live state")
	}
	if st.S.Funnel["2026-09-02"].RecordingKinds["meeting"] != 2 {
		t.Fatalf("ReadProjection shared Funnel.RecordingKinds map with live state")
	}

	if err := st.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if _, err := st.MigrateToSplit(SplitMigrateOptions{}); err != nil {
		t.Fatalf("MigrateToSplit: %v", err)
	}
	reloaded, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen split store: %v", err)
	}
	if len(reloaded.S.Runs) != 1 {
		t.Fatalf("reloaded runs = %d, want 1", len(reloaded.S.Runs))
	}
	gotDay := reloaded.S.Runs[0].RecordingByKind["day"]
	gotMeeting := reloaded.S.Runs[0].RecordingByKind["meeting"]
	if gotDay == nil || gotDay.Passed != 2 || gotDay.RejectByCode["IMPACT_OBJECT"] != 1 || gotDay.RejectByCode["NOT_ABOUT_OWNER"] != 0 {
		t.Fatalf("reloaded day stats mismatch: %+v", gotDay)
	}
	if gotMeeting == nil || gotMeeting.Scanned != 2 || gotMeeting.RejectByCode["NOT_ABOUT_OWNER"] != 3 {
		t.Fatalf("reloaded meeting stats mismatch: %+v", gotMeeting)
	}
	if got := reloaded.S.Funnel["2026-09-02"].RecordingKinds; got["day"] != 1 || got["meeting"] != 2 {
		t.Fatalf("reloaded funnel RecordingKinds mismatch: %+v", got)
	}
}
