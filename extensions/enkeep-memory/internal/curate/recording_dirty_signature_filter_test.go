package curate

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona/sdk/go/wire"
)

const sigFilterDay = "2026-12-20"

var sigFilterTime = time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)

func sigFilterMeta(id string) map[string]any {
	return map[string]any{
		"id":              id,
		"title":           "Synthetic Design Review",
		"kind":            "meeting",
		"revision":        3,
		"minutes_version": 2,
		"writer_sum":      "sum-v3",
		"updated":         "2026-12-20T09:00:00Z",
	}
}

func sigFilterDetail(t *testing.T, id string, meta map[string]any) wire.KBDetail {
	t.Helper()
	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatalf("marshal meta: %v", err)
	}
	return wire.KBDetail{
		Kind: "recordings",
		ID:   id,
		Meta: raw,
		Minutes: json.RawMessage(`{
			"title": "Synthetic Design Review",
			"points": [{"text": "Reviewed the release checklist and assigned one follow-up task."}]
		}`),
	}
}

func newSigFilterCurator(t *testing.T, kb *recordingDirtyTestKB) (*Curator, *store.Store) {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	cfg := Defaults()
	cfg.Language = "en"
	return &Curator{
		Src:  kb,
		St:   st,
		Cfg:  cfg,
		Loc:  time.UTC,
		Now:  func() time.Time { return sigFilterTime },
	}, st
}

func sigFilterKB(id string, detail wire.KBDetail) *recordingDirtyTestKB {
	return &recordingDirtyTestKB{
		syntheticKB: &syntheticKB{
			owner: wire.KBOwner{Name: "Synthetic Owner", Aliases: []string{"Synthetic"}},
			listed: map[string][]wire.KBEntry{
				"recordings": {{Kind: "recordings", ID: id, Name: "Synthetic Design Review", Updated: sigFilterTime}},
			},
			details: map[string]wire.KBDetail{
				"recordings/" + id: detail,
			},
		},
	}
}

func scanSigFilter(t *testing.T, c *Curator, id string) ([]Unit, []recordingDirtyResolution, store.DirtyRecordingsSnapshot) {
	t.Helper()
	c.St.Lock()
	snap := c.St.SnapshotDirtyRecordingsLocked()
	c.St.Unlock()

	var resolutions []recordingDirtyResolution
	units, err := c.scanRecordingUnitsWithResolutions(context.Background(), sigFilterDay, nil, map[string]bool{}, &resolutions)
	if err != nil {
		t.Fatalf("scan recordings: %v", err)
	}
	return units, resolutions, snap
}

func applySigFilterResolutions(c *Curator, resolutions []recordingDirtyResolution, snap store.DirtyRecordingsSnapshot) *store.Run {
	run := &store.Run{Counts: map[string]int{}}
	c.St.Lock()
	defer c.St.Unlock()
	c.applyRecordingDirtyResolutionsLocked(resolutions, snap, run)
	return run
}

func countModelStep(m *funcModel, step string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, r := range m.reqs {
		if r.Step == step {
			n++
		}
	}
	return n
}

func TestRecordingUnchangedDirtySignatureClearsWithoutUnit(t *testing.T) {
	const id = "rec-sig-unchanged"
	before := sigFilterDetail(t, id, sigFilterMeta(id))
	sig, _ := RecordingVersionSig(before)
	if sig == "" {
		t.Fatal("expected a non-empty content signature")
	}

	meta := sigFilterMeta(id)
	meta["meeting"] = map[string]any{"id": "synthetic-event"}
	meta["items"] = []string{"synthetic-item"}
	meta["match_version"] = 9
	current := sigFilterDetail(t, id, meta)
	if got, _ := RecordingVersionSig(current); got != sig {
		t.Fatalf("display/association metadata changed signature: got %q want %q", got, sig)
	}

	kb := sigFilterKB(id, current)
	c, st := newSigFilterCurator(t, kb)
	CommitRecordingCursor(st.S, id, sig)
	MarkRecordingDirty(st.S, id, "kb.changed:metadata")

	units, resolutions, snap := scanSigFilter(t, c, id)
	if len(units) != 0 {
		t.Fatalf("unchanged dirty recording produced %d unit(s), want 0", len(units))
	}
	if len(resolutions) != 1 || resolutions[0].reason != "unchanged" || !resolutions[0].clearDirty {
		t.Fatalf("resolutions = %+v, want one unchanged clear", resolutions)
	}
	run := applySigFilterResolutions(c, resolutions, snap)
	if run.Counts["recording_dirty_cleared"] != 1 || run.Counts["recording_dirty_cleared:unchanged"] != 1 {
		t.Fatalf("clear counts = %v, want one total and one unchanged", run.Counts)
	}
	if _, still := st.S.DirtyRecordings[id]; still {
		t.Fatal("unchanged recording remained dirty")
	}
	if got := st.S.Cursors[RecordingCursorKey(id)]; got != sig {
		t.Fatalf("content cursor changed to %q, want %q", got, sig)
	}
}

func TestRecordingDirtySignatureFailOpenBoundaries(t *testing.T) {
	const id = "rec-sig-boundary"
	base := sigFilterDetail(t, id, sigFilterMeta(id))
	sig, _ := RecordingVersionSig(base)

	changed := func(mutate func(map[string]any)) map[string]any {
		meta := sigFilterMeta(id)
		mutate(meta)
		return meta
	}

	tests := []struct {
		name   string
		prev   string
		detail wire.KBDetail
	}{
		{
			name:   "never processed",
			prev:   "",
			detail: base,
		},
		{
			name:   "previous empty skip",
			prev:   formatRecordingNonContentCursor("empty", sigFilterTime),
			detail: base,
		},
		{
			name:   "previous body-state skip",
			prev:   formatRecordingBodyStateCursor("no_minutes", 0, sigFilterTime),
			detail: base,
		},
		{
			name: "revision changed",
			prev: sig,
			detail: sigFilterDetail(t, id, changed(func(meta map[string]any) {
				meta["revision"] = 4
			})),
		},
		{
			name: "minutes version changed",
			prev: sig,
			detail: sigFilterDetail(t, id, changed(func(meta map[string]any) {
				meta["minutes_version"] = 3
			})),
		},
		{
			name: "writer sum changed",
			prev: sig,
			detail: sigFilterDetail(t, id, changed(func(meta map[string]any) {
				meta["writer_sum"] = "sum-v4"
			})),
		},
		{
			name: "updated changed",
			prev: sig,
			detail: sigFilterDetail(t, id, changed(func(meta map[string]any) {
				meta["updated"] = "2026-12-20T10:00:00Z"
			})),
		},
		{
			name:   "recap changed",
			prev:   sig,
			detail: func() wire.KBDetail {
				d := base
				d.Recap = json.RawMessage(`{"version":2,"final":true}`)
				return d
			}(),
		},
		{
			name: "empty current signature",
			prev: "",
			detail: sigFilterDetail(t, id, changed(func(meta map[string]any) {
				delete(meta, "revision")
				delete(meta, "minutes_version")
				delete(meta, "writer_sum")
				delete(meta, "updated")
			})),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			kb := sigFilterKB(id, tc.detail)
			c, st := newSigFilterCurator(t, kb)
			if tc.prev != "" {
				CommitRecordingCursor(st.S, id, tc.prev)
			}
			MarkRecordingDirty(st.S, id, "kb.changed:metadata")

			units, resolutions, _ := scanSigFilter(t, c, id)
			if len(units) != 1 {
				t.Fatalf("fail-open case produced %d unit(s), want 1 (resolutions=%+v)", len(units), resolutions)
			}
			for _, res := range resolutions {
				if res.reason == "unchanged" {
					t.Fatalf("fail-open case incorrectly resolved as unchanged: %+v", res)
				}
			}
		})
	}
}

func TestRecordingDirtyNotFoundAndMissingBodyKeepExistingResolution(t *testing.T) {
	const id = "rec-sig-missing"
	base := sigFilterDetail(t, id, sigFilterMeta(id))
	sig, _ := RecordingVersionSig(base)

	t.Run("not found", func(t *testing.T) {
		kb := &recordingDirtyTestKB{
			syntheticKB: &syntheticKB{
				listed: map[string][]wire.KBEntry{
					"recordings": {{Kind: "recordings", ID: id, Updated: sigFilterTime}},
				},
				details: map[string]wire.KBDetail{},
			},
		}
		c, st := newSigFilterCurator(t, kb)
		CommitRecordingCursor(st.S, id, sig)
		MarkRecordingDirty(st.S, id, "kb.changed:metadata")

		units, resolutions, snap := scanSigFilter(t, c, id)
		if len(units) != 0 || len(resolutions) != 1 || resolutions[0].reason != "not_found" {
			t.Fatalf("units=%d resolutions=%+v, want one not_found resolution", len(units), resolutions)
		}
		run := applySigFilterResolutions(c, resolutions, snap)
		if run.Counts["recording_dirty_cleared:not_found"] != 1 {
			t.Fatalf("not_found clear count = %d, want 1 (%v)", run.Counts["recording_dirty_cleared:not_found"], run.Counts)
		}
		if got := st.S.Cursors[RecordingCursorKey(id)]; got == sig || len(got) < len(RecordingSkipCursorPrefix) {
			t.Fatalf("not_found cursor = %q, want a synthetic skip cursor", got)
		}
	})

	t.Run("metadata only body waits", func(t *testing.T) {
		meta := sigFilterMeta(id)
		meta["body_state"] = "pending_sync"
		meta["body_bytes"] = 0
		detail := sigFilterDetail(t, id, meta)
		detail.Minutes = nil
		detail.Summary = ""
		kb := sigFilterKB(id, detail)
		c, st := newSigFilterCurator(t, kb)
		CommitRecordingCursor(st.S, id, sig)
		MarkRecordingDirty(st.S, id, "kb.changed:metadata")

		units, resolutions, snap := scanSigFilter(t, c, id)
		if len(units) != 0 {
			t.Fatalf("metadata-only recording produced %d unit(s), want 0", len(units))
		}
		for _, res := range resolutions {
			if res.reason == "unchanged" {
				t.Fatalf("metadata-only recording was incorrectly classified unchanged: %+v", res)
			}
		}
		applySigFilterResolutions(c, resolutions, snap)
		if _, still := st.S.DirtyRecordings[id]; !still {
			t.Fatal("pending body_state must preserve the dirty mark for retry")
		}
	})
}

func seedUnchangedRecordingEntry(t *testing.T, st *store.Store, id string) string {
	t.Helper()
	ref := "recordings/" + id
	old := &entry.Entry{
		Facet:   entry.World,
		Grain:   entry.Action,
		Status:  entry.Candidate,
		Origin:  entry.Behavior,
		Flags:   []string{flagStandalone},
		Text:    "Synthetic decision from the previous recording revision",
		First:   "2026-11-01",
		Last:    "2026-11-01",
		Updated: "2026-11-01T08:00:00Z",
		Evidence: []entry.Evidence{{
			Source:         entry.SrcRecording,
			Ref:            ref,
			Day:            "2026-11-01",
			N:              1,
			SourceRev:      "1|1|sum-v1|2026-11-01T08:00:00Z",
			MinutesVersion: 1,
			Quote:          "Synthetic previous quote",
		}},
	}
	old.ID = entry.EntryID(old.Facet, old.Grain, old.Text, old.Person)
	st.S.Entries[old.ID] = old
	return old.ID
}

func TestRunDailyClearsUnchangedDirtyRecordingWithoutRetirement(t *testing.T) {
	const id = "rec-sig-daily"
	detail := sigFilterDetail(t, id, sigFilterMeta(id))
	sig, _ := RecordingVersionSig(detail)
	kb := sigFilterKB(id, detail)
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	CommitRecordingCursor(st.S, id, sig)
	MarkRecordingDirty(st.S, id, "kb.changed:metadata")
	entryID := seedUnchangedRecordingEntry(t, st, id)
	if err := st.Save(); err != nil {
		t.Fatalf("seed Save: %v", err)
	}
	if _, err := st.MigrateToSplit(store.SplitMigrateOptions{}); err != nil {
		t.Fatalf("MigrateToSplit: %v", err)
	}

	m := &funcModel{answer: func(string, map[string]any) any { return map[string]any{} }}
	cfg := Defaults()
	cfg.Language = "en"
	c := &Curator{Src: kb, St: st, Model: m, Cfg: cfg, Loc: time.UTC, Now: func() time.Time { return sigFilterTime }}

	// Control: a dirty re-digest would treat the older evidence as superseded and retire it.
	prior := c.soleRecordingCandidates("recordings/"+id, recordingVersionInfo{SourceRev: sig, MinutesVersion: 2}, true, false)
	if len(prior) != 1 || prior[0].ID != entryID {
		t.Fatalf("retirement control found %d prior entries, want %s", len(prior), entryID)
	}

	run, err := c.RunDaily(context.Background(), sigFilterDay, false)
	if err != nil {
		t.Fatalf("RunDaily pass 1: %v", err)
	}
	if run.Counts["recording_dirty_cleared"] != 1 || run.Counts["recording_dirty_cleared:unchanged"] != 1 {
		t.Fatalf("pass 1 clear counts = %v, want one unchanged", run.Counts)
	}
	if run.Counts["recording_old_entries_retired"] != 0 {
		t.Fatalf("unchanged recording retired %d old entries", run.Counts["recording_old_entries_retired"])
	}
	if got := st.S.Entries[entryID]; got == nil || got.Status == entry.Retired || got.ValidTo != "" {
		t.Fatalf("prior entry was retired by a false dirty mark: %+v", got)
	}
	if _, still := st.S.DirtyRecordings[id]; still {
		t.Fatal("dirty mark survived successful unchanged resolution")
	}
	if side := st.DirtyRecordingsSidecar(); side[id] != "" {
		t.Fatalf("dirty sidecar retained %q after clear", side[id])
	}
	if calls := countModelStep(m, "daily"); calls != 0 {
		t.Fatalf("unchanged recording reached daily extraction %d time(s), want 0", calls)
	}

	run2, err := c.RunDaily(context.Background(), sigFilterDay, false)
	if err != nil {
		t.Fatalf("RunDaily pass 2: %v", err)
	}
	if run2.Counts["recording_dirty_cleared:unchanged"] != 0 {
		t.Fatalf("second pass repeated unchanged clearing: %v", run2.Counts)
	}
	if calls := countModelStep(m, "daily"); calls != 0 {
		t.Fatalf("idempotent second pass reached daily extraction %d time(s), want 0", calls)
	}

	reopened, err := store.Open(st.Dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if _, still := reopened.S.DirtyRecordings[id]; still {
		t.Fatal("reopened state retained the cleared dirty mark")
	}
	if got := reopened.S.Cursors[RecordingCursorKey(id)]; got != sig {
		t.Fatalf("reopened cursor = %q, want %q", got, sig)
	}
}

func TestRunDailyPreservesConcurrentMarkForUnchangedRecording(t *testing.T) {
	const id = "rec-sig-concurrent"
	detail := sigFilterDetail(t, id, sigFilterMeta(id))
	sig, _ := RecordingVersionSig(detail)
	kb := sigFilterKB(id, detail)

	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	CommitRecordingCursor(st.S, id, sig)
	MarkRecordingDirty(st.S, id, "kb.changed:metadata")
	if err := st.Save(); err != nil {
		t.Fatalf("seed Save: %v", err)
	}
	if _, err := st.MigrateToSplit(store.SplitMigrateOptions{}); err != nil {
		t.Fatalf("MigrateToSplit: %v", err)
	}

	var once sync.Once
	kb.onGet = func(kind, gotID string) {
		if kind != "recordings" || gotID != id {
			return
		}
		once.Do(func() {
			if err := st.MarkRecordingsDirtyDurable(map[string]string{id: "kb.changed:metadata"}); err != nil {
				t.Errorf("concurrent dirty mark: %v", err)
			}
		})
	}

	cfg := Defaults()
	cfg.Language = "en"
	c := &Curator{Src: kb, St: st, Cfg: cfg, Loc: time.UTC, Now: func() time.Time { return sigFilterTime }}

	run1, err := c.RunDaily(context.Background(), sigFilterDay, false)
	if err != nil {
		t.Fatalf("RunDaily pass 1: %v", err)
	}
	if run1.Counts["recording_dirty_preserved_concurrent"] != 1 {
		t.Fatalf("concurrent preserved = %d, want 1 (%v)", run1.Counts["recording_dirty_preserved_concurrent"], run1.Counts)
	}
	if run1.Counts["recording_dirty_cleared:unchanged"] != 0 {
		t.Fatalf("concurrent mark was counted as cleared: %v", run1.Counts)
	}
	if st.S.DirtyRecordings[id] == "" || st.DirtyRecordingsSidecar()[id] == "" {
		t.Fatalf("concurrent mark lost: memory=%q sidecar=%q", st.S.DirtyRecordings[id], st.DirtyRecordingsSidecar()[id])
	}

	run2, err := c.RunDaily(context.Background(), sigFilterDay, false)
	if err != nil {
		t.Fatalf("RunDaily pass 2: %v", err)
	}
	if run2.Counts["recording_dirty_cleared:unchanged"] != 1 {
		t.Fatalf("second pass unchanged clear = %d, want 1 (%v)", run2.Counts["recording_dirty_cleared:unchanged"], run2.Counts)
	}
	if _, still := st.S.DirtyRecordings[id]; still {
		t.Fatal("second pass did not clear the settled dirty mark")
	}
}
