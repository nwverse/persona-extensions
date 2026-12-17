package main

// Tests for the controlled History Lane ops CLI (history-status / history-purge /
// history-replay). They build a synthetic sidecar + state in a temp directory and
// assert the structured reports and the dry-run/apply semantics. synthetic data only.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/history"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memguard"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

const cliSynthAnswer = `{
  "summary": [],
  "observations": [
    {
      "facet": "world",
      "type": "fact",
      "text": "Synthetic archived history fact for the CLI replay test.",
      "kind": "state",
      "ctx": "real",
      "evidence": [{"n": 1, "quote": "A synthetic older message.", "speaker": "Me"}]
    }
  ]
}`

// buildHistoryCLIFixture creates a data dir with: two queue items (one acked, one
// pending), one extract-done marker, one archived raw answer for 2025-06, and a
// state containing one all-history entry (purge target), one mixed-era entry and
// one live entry (both must survive purge).
func buildHistoryCLIFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	hs, err := history.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	q := hs.TypedQueue()
	acked := history.QueueItem{
		Chat: "synth-cli-chat-1", Day: "2025-06-15", Fingerprint: "fp-cli-1",
		Era: history.EraHistory, Source: "synth-im", Batch: "cli-test",
		EnqueuedAt: "2026-12-01T00:00:00Z", Kind: history.QueueKindEnqueued,
	}
	pending := history.QueueItem{
		Chat: "synth-cli-chat-2", Day: "2025-07-02", Fingerprint: "fp-cli-2",
		Era: history.EraHistory, Source: "synth-im", Batch: "cli-test",
		EnqueuedAt: "2026-12-01T00:01:00Z", Kind: history.QueueKindEnqueued,
	}
	if _, err := q.EnqueueIfNew(acked); err != nil {
		t.Fatal(err)
	}
	if _, err := q.EnqueueIfNew(pending); err != nil {
		t.Fatal(err)
	}
	if err := q.Ack(acked); err != nil {
		t.Fatal(err)
	}
	if err := hs.ExtractDone().Append(history.ExtractDoneRecord{
		Key:  history.QueueKey(acked.Chat, acked.Day, acked.Fingerprint),
		Chat: acked.Chat, Day: acked.Day, Fingerprint: acked.Fingerprint,
		Batch: acked.Batch, Mode: "pilot", At: "2026-12-01T01:00:00Z",
		Month: "2025-06", ArchiveKey: "ak-cli-1", AnswerBytes: len(cliSynthAnswer),
		Observations: 1, Entries: 1, Slots: 0, ModelCalls: 1,
	}); err != nil {
		t.Fatal(err)
	}
	arch, err := hs.RawArchive()
	if err != nil {
		t.Fatal(err)
	}
	if err := arch.Append("2025-06", history.RawEntry{
		Key: "ak-cli-1", Chat: acked.Chat, Day: acked.Day,
		At: "2026-12-01T01:00:00Z", Step: "daily", Text: cliSynthAnswer,
	}); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	histOnly := &entry.Entry{
		ID: "h3-cli-purge-target", Facet: entry.World, Kind: entry.KindState,
		Text: "Synthetic all-history pilot entry.", Status: entry.Candidate,
		Origin: entry.Behavior, First: "2025-06-15", Last: "2025-06-15",
		Evidence: []entry.Evidence{{Source: entry.SrcChat, Ref: "chats/synth-cli-chat-1", Day: "2025-06-15", Who: entry.WhoSelf, Role: "user", Era: entry.EraHistory}},
	}
	mixed := &entry.Entry{
		ID: "h3-cli-mixed", Facet: entry.Interaction, Kind: entry.KindRule,
		Text: "Synthetic mixed-era entry that must be kept.", Status: entry.Stable,
		Origin: entry.Behavior, First: "2025-06-15", Last: "2026-12-01",
		Evidence: []entry.Evidence{
			{Source: entry.SrcChat, Ref: "chats/synth-cli-chat-1", Day: "2025-06-15", Who: entry.WhoSelf, Role: "user", Era: entry.EraHistory},
			{Source: entry.SrcChat, Ref: "chats/synth-live", Day: "2026-12-01", Who: entry.WhoSelf, Role: "user"},
		},
	}
	live := &entry.Entry{
		ID: "i-cli-live", Facet: entry.Interaction, Kind: entry.KindRule,
		Text: "Synthetic live entry that must be kept.", Status: entry.Stable,
		Origin: entry.Behavior, First: "2026-12-01", Last: "2026-12-01",
		Evidence: []entry.Evidence{{Source: entry.SrcChat, Ref: "chats/synth-live", Day: "2026-12-01", Who: entry.WhoSelf, Role: "user"}},
	}
	st.S.Entries[histOnly.ID] = histOnly
	st.S.Entries[mixed.ID] = mixed
	st.S.Entries[live.ID] = live
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestHistoryStatusCLIReport(t *testing.T) {
	t.Setenv(memguard.EnvMemoryLimitMiB, "320")
	dir := buildHistoryCLIFixture(t)
	rep, err := runHistoryStatus(dir, "")
	if err != nil {
		t.Fatalf("runHistoryStatus: %v", err)
	}
	if !rep.SidecarPresent {
		t.Error("sidecar should be present")
	}
	if rep.Queue.Pending != 1 || rep.Queue.AckedEvents != 1 || rep.Queue.EnqueuedEvents != 2 {
		t.Errorf("queue counts = %+v, want pending=1 acked=1 enqueued=2", rep.Queue)
	}
	if rep.ExtractDone != 1 {
		t.Errorf("extract_done = %d, want 1", rep.ExtractDone)
	}
	if rep.RawArchive.TotalEntries != 1 || len(rep.RawArchive.Months) != 1 || rep.RawArchive.Months[0] != "2025-06" {
		t.Errorf("raw archive summary = %+v", rep.RawArchive)
	}
	if rep.Config.ConfigSource != "shipped_defaults" || rep.Config.Enabled ||
		rep.Config.Mode != "shadow" || rep.Config.Effort != "low" || rep.Config.MaxTokens != 16384 ||
		rep.Config.MaxConcurrency != 2 || rep.Config.MaxRPM != 8 ||
		rep.Config.MemoryYieldMiB != 0 || rep.Config.EffectiveMemoryYieldMiB != 312 {
		t.Errorf("default config summary wrong: %+v", rep.Config)
	}

	// A config overlay is parsed through the same validation/normalization.
	cfgPath := filepath.Join(t.TempDir(), "history-config.json")
	cfg := `{"history_lane":{"enabled":true,"mode":"pilot","model":"synth-cli-model",
		"effort":"medium","max_tokens":20000,"max_concurrency":4,"max_rpm":20,"memory_yield_mib":300,
		"pilot_months":["2025-06","2025-06"],"pilot_chats":["synth-cli-chat-1"]}}`
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	rep2, err := runHistoryStatus(dir, cfgPath)
	if err != nil {
		t.Fatalf("runHistoryStatus with config: %v", err)
	}
	if !rep2.Config.Enabled || rep2.Config.Mode != "pilot" || !rep2.Config.ModelSet ||
		rep2.Config.Model != "synth-cli-model" || rep2.Config.Effort != "medium" ||
		rep2.Config.MaxTokens != 20000 || rep2.Config.MaxConcurrency != 4 || rep2.Config.MaxRPM != 20 ||
		rep2.Config.MemoryYieldMiB != 300 || rep2.Config.EffectiveMemoryYieldMiB != 300 {
		t.Errorf("overlay config summary wrong: %+v", rep2.Config)
	}

	// An out-of-range memory_yield_mib is refused through the same ParseConfig path.
	badCfgPath := filepath.Join(t.TempDir(), "history-config-bad.json")
	if err := os.WriteFile(badCfgPath, []byte(`{"history_lane":{"memory_yield_mib":50}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runHistoryStatus(dir, badCfgPath); err == nil {
		t.Error("history-status with memory_yield_mib=50 must fail config validation")
	}
	if len(rep2.Config.PilotMonths) != 1 || rep2.Config.PilotMonths[0] != "2025-06" {
		t.Errorf("pilot_months summary = %v, want deduped [2025-06]", rep2.Config.PilotMonths)
	}
	if rep2.Config.PilotChatsCount != 1 {
		t.Errorf("pilot_chats_count = %d, want 1 (ids must not be echoed)", rep2.Config.PilotChatsCount)
	}

	// The flag wrapper runs and emits valid JSON (stdout is captured by the test harness).
	if err := historyStatusCmd([]string{"-state", dir}); err != nil {
		t.Fatalf("historyStatusCmd: %v", err)
	}
	if err := historyStatusCmd(nil); err == nil {
		t.Error("history-status without -state must fail")
	}
}

func TestHistoryPurgeCLIDryRunAndApply(t *testing.T) {
	dir := buildHistoryCLIFixture(t)

	dry, err := runHistoryPurge(dir, true)
	if err != nil {
		t.Fatalf("dry purge: %v", err)
	}
	if dry.DryRun != true || dry.Report == nil || dry.Report.PurgedEntries != 1 || dry.Report.PurgedEvidence != 1 {
		t.Fatalf("dry report = %+v", dry)
	}
	// Dry run must not persist: all three entries remain on disk.
	reloaded, err := readState(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"h3-cli-purge-target", "h3-cli-mixed", "i-cli-live"} {
		if _, ok := reloaded.Entries[id]; !ok {
			t.Errorf("dry-run purge removed %s from disk", id)
		}
	}

	pr, err := runHistoryPurge(dir, false)
	if err != nil {
		t.Fatalf("apply purge: %v", err)
	}
	if pr.Report == nil || pr.Report.PurgedEntries != 1 {
		t.Fatalf("apply report = %+v", pr.Report)
	}
	if pr.Report.KeptMixed != 1 {
		t.Errorf("KeptMixed = %d, want 1 (mixed-era entry preserved)", pr.Report.KeptMixed)
	}
	if len(pr.Report.PreservedRawMonths) != 1 || pr.Report.PreservedDoneKeys != 1 {
		t.Errorf("preserved artifacts = months %v done %d", pr.Report.PreservedRawMonths, pr.Report.PreservedDoneKeys)
	}
	reloaded, err = readState(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reloaded.Entries["h3-cli-purge-target"]; ok {
		t.Error("all-history entry still present after apply purge")
	}
	for _, id := range []string{"h3-cli-mixed", "i-cli-live"} {
		if _, ok := reloaded.Entries[id]; !ok {
			t.Errorf("non-purgeable entry %s was deleted", id)
		}
	}

	// Idempotent second purge removes nothing.
	pr2, err := runHistoryPurge(dir, false)
	if err != nil {
		t.Fatalf("second purge: %v", err)
	}
	if pr2.Report.PurgedEntries != 0 {
		t.Errorf("second purge purged %d, want 0", pr2.Report.PurgedEntries)
	}

	// Flag wrapper validation.
	if err := historyPurgeCmd([]string{"-state", dir, "-dry-run"}); err != nil {
		t.Fatalf("historyPurgeCmd dry-run: %v", err)
	}
	if err := historyPurgeCmd(nil); err == nil {
		t.Error("history-purge without -state must fail")
	}
}

func TestHistoryReplayCLIReport(t *testing.T) {
	dir := buildHistoryCLIFixture(t)
	rr, err := runHistoryReplay(dir, "2025-06", "", false)
	if err != nil {
		t.Fatalf("runHistoryReplay: %v", err)
	}
	if rr.Report == nil {
		t.Fatal("nil replay report")
	}
	if rr.Report.Month != "2025-06" || rr.Report.RawEntries != 1 || rr.Report.Projections != 1 ||
		rr.Report.Entries != 1 || rr.Report.ModelCalls != 0 {
		t.Fatalf("replay report wrong: %+v", rr.Report)
	}
	// Replay is read-only: the purge target entry still exists (this test does not purge).
	reloaded, err := readState(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reloaded.Entries["h3-cli-purge-target"]; !ok {
		t.Error("replay must not modify state")
	}

	// The flag wrapper validates the month and runs.
	if err := historyReplayCmd([]string{"-state", dir, "-month", "2025-06"}); err != nil {
		t.Fatalf("historyReplayCmd: %v", err)
	}
	if err := historyReplayCmd([]string{"-state", dir, "-month", "2025-13"}); err == nil {
		t.Error("invalid month must fail")
	}
	if err := historyReplayCmd([]string{"-state", dir, "-month", "2025-06", "-as-of", "bad"}); err == nil {
		t.Error("invalid as-of must fail")
	}
	if err := historyReplayCmd(nil); err == nil {
		t.Error("history-replay without flags must fail")
	}
}

// TestHistoryCLIJSONShape ensures the command reports serialize as JSON with the
// expected top-level command discriminator (the deployment ops flow parses these
// documents).
func TestHistoryCLIJSONShape(t *testing.T) {
	dir := buildHistoryCLIFixture(t)
	rep, err := runHistoryStatus(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{`"command":"history-status"`, `"queue"`, `"extract_done"`, `"raw_archive"`, `"config"`} {
		if !strings.Contains(s, want) {
			t.Errorf("status JSON missing %s: %s", want, s)
		}
	}
}

// TestHistorySlotPopulationDeterministicOrderAndReplayIdempotent verifies that
// historySlotPopulation returns entries sorted by ID regardless of Go map
// iteration order, and that repeated history-replay runs over a multi-entry
// state produce byte-identical reports.
func TestHistorySlotPopulationDeterministicOrderAndReplayIdempotent(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 24; i++ {
		id := fmt.Sprintf("i-pop-%02d", i)
		e := &entry.Entry{
			ID:        id,
			Facet:     entry.World,
			Grain:     entry.Action,
			Kind:      entry.KindState,
			Subject:   "self",
			Predicate: "career.level",
			Target:    fmt.Sprintf("synth-level-%02d", i%4),
			Text:      fmt.Sprintf("Synthetic career level record %02d", i),
			Status:    entry.Candidate,
			First:     "2025-05-01",
			Last:      "2025-05-01",
			Count:     1,
		}
		if i%3 == 0 {
			// Intentionally leave some records without valid evidence so the
			// settler exercises dropped/adjudicated tie-breaking across map keys.
			e.Evidence = nil
		} else {
			e.Evidence = []entry.Evidence{{
				Source: entry.SrcChat,
				Ref:    fmt.Sprintf("chats/synth-live-%02d", i),
				Day:    "2025-05-01",
				N:      1,
				Who:    entry.WhoSelf,
				Role:   "user",
			}}
		}
		st.PutNewEntry(e)
	}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}

	pop := historySlotPopulation{st: st}
	firstPop, err := pop.SlotPopulation(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(firstPop) != 24 {
		t.Fatalf("population len = %d, want 24", len(firstPop))
	}
	for i := 1; i < len(firstPop); i++ {
		if firstPop[i-1].ID >= firstPop[i].ID {
			t.Fatalf("population not sorted by ID at %d: %s >= %s", i, firstPop[i-1].ID, firstPop[i].ID)
		}
	}
	for iter := 0; iter < 5; iter++ {
		got, err := pop.SlotPopulation(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		for i := range firstPop {
			if got[i].ID != firstPop[i].ID {
				t.Fatalf("iteration %d order diverged at %d: %s vs %s", iter, i, got[i].ID, firstPop[i].ID)
			}
		}
	}

	hs, err := history.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	arch, err := hs.RawArchive()
	if err != nil {
		t.Fatal(err)
	}
	slotAnswer := `{
	  "summary": [],
	  "observations": [
	    {
	      "facet": "world",
	      "type": "career.level",
	      "text": "My job level is synth-level-01.",
	      "kind": "state",
	      "vt": {"f": "2025-06", "p": "month", "b": "stated"},
	      "ctx": "real",
	      "evidence": [{"n": 1, "quote": "My job level is synth-level-01.", "speaker": "Me"}]
	    }
	  ]
	}`
	if err := arch.Append("2025-06", history.RawEntry{
		Key:  history.ArchiveKeyFor("chats/synth-det", "2025-06-15", "fp-det"),
		Chat: "chats/synth-det",
		Day:  "2025-06-15",
		Text: slotAnswer,
	}); err != nil {
		t.Fatal(err)
	}

	rr1, err := runHistoryReplay(dir, "2025-06", "2026-12-15", false)
	if err != nil {
		t.Fatalf("first replay: %v", err)
	}
	b1, err := json.Marshal(rr1)
	if err != nil {
		t.Fatal(err)
	}
	for iter := 0; iter < 5; iter++ {
		rrN, err := runHistoryReplay(dir, "2025-06", "2026-12-15", false)
		if err != nil {
			t.Fatalf("replay iteration %d: %v", iter+2, err)
		}
		bN, err := json.Marshal(rrN)
		if err != nil {
			t.Fatal(err)
		}
		if string(bN) != string(b1) {
			t.Fatalf("history-replay non-deterministic on iteration %d:\nfirst=%s\ngot  =%s", iter+2, b1, bN)
		}
	}
}
