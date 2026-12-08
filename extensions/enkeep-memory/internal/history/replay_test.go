package history

import (
	"context"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
)

// Zero-model replay and rule-change tests for the archived answers.

const synthHometownAnswer = `{
  "observations": [
    {
      "facet": "world",
      "type": "bio.hometown",
      "text": "My hometown is Synth Old Town, a generic synthetic place.",
      "domain": "life",
      "kind": "state",
      "vt": {"f": "2008", "p": "year", "b": "event"},
      "ctx": "real",
      "impact": {"moment": "kb_lookup", "action": "answer hometown history"},
      "evidence": [{"n": 1, "quote": "My hometown is Synth Old Town.", "speaker": "Me"}]
    }
  ]
}`

func TestReplayArchiveMonthZeroModel(t *testing.T) {
	hs, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	arch, err := hs.RawArchive()
	if err != nil {
		t.Fatal(err)
	}
	if err := arch.Append("2008-07", RawEntry{
		Key: ArchiveKeyFor("synth-chat", "2008-07-01", "fp"), Chat: "synth-chat", Day: "2008-07-01",
		Text: synthHometownAnswer,
	}); err != nil {
		t.Fatal(err)
	}

	rep, err := ReplayArchiveMonth(context.Background(), hs, "2008-07", ReplayOptions{AsOf: "2026-12-05"})
	if err != nil {
		t.Fatalf("ReplayArchiveMonth: %v", err)
	}
	if rep.ModelCalls != 0 {
		t.Fatal("replay must never call a model")
	}
	if rep.RawEntries != 1 || rep.Projections != 1 || rep.Entries != 1 {
		t.Fatalf("replay counts = %+v", rep)
	}
	if rep.SlotResults != 1 {
		t.Fatalf("slot results = %d want 1", rep.SlotResults)
	}
	p := rep.ProjectionsOut[0]
	if len(p.SlotResults) != 1 {
		t.Fatalf("projection slot results = %+v", p.SlotResults)
	}
	d := p.SlotResults[0].Decision
	if len(d.Current) != 1 || d.Current[0].Era != "history" {
		t.Fatalf("stable history fill missing: %+v", d.Current)
	}

	// A tombstone correction keyed to the archived evidence coordinate drops
	// the same record on replay — a settlement-rule change with zero model.
	corr := []settle.CorrectionEvent{{
		ID: "ct-replay-1", At: "2026-12-01T00:00:00Z", Type: settle.CorrectionTombstone,
		Slot: "self|bio.hometown",
		Ref:  settle.CorrectionRef{Source: "S8", Ref: "chats/synth-chat", Day: "2008-07-01", N: 1},
		By:   settle.CorrectionByUser,
	}}
	rep2, err := ReplayArchiveMonth(context.Background(), hs, "2008-07", ReplayOptions{
		AsOf:        "2026-12-05",
		Corrections: corr,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep2.Dropped != 1 {
		t.Fatalf("tombstone replay dropped=%d want 1 (report=%+v)", rep2.Dropped, rep2)
	}
	if rep2.CurrentValues != 0 {
		t.Fatalf("tombstoned replay must have no current, got %d", rep2.CurrentValues)
	}

	// A missing month is an empty success.
	rep3, err := ReplayArchiveMonth(context.Background(), hs, "1999-01", ReplayOptions{AsOf: "2026-12-05"})
	if err != nil || rep3.RawEntries != 0 {
		t.Fatalf("missing month replay err=%v rep=%+v", err, rep3)
	}
}

// TestReplayRuleChangeAliasZeroModel demonstrates that changing a settlement
// input rule (the deterministic alias map) and re-settling the same archived
// answer changes the output while making zero model calls; repeated identical
// replay is byte-stable.
func TestReplayRuleChangeAliasZeroModel(t *testing.T) {
	item := QueueItem{Chat: "synth-chat", Day: "2008-07-01", Fingerprint: "fp"}
	pA, err := ReplaySettlementAt(item, synthHometownAnswer, "2026-12-05", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	curA := pA.SlotResults[0].Decision.Current[0].Value
	if !strings.Contains(curA, "Synth Old Town") {
		t.Fatalf("policy A value = %q", curA)
	}

	// Policy B applies a deterministic alias normalization to the full value.
	aliasKey := strings.ToLower(settle.NormalizeValue(curA, nil))
	aliases := map[string]string{aliasKey: "Canonical Synth Hometown"}
	pB, err := ReplaySettlementAt(item, synthHometownAnswer, "2026-12-05", nil, aliases)
	if err != nil {
		t.Fatal(err)
	}
	curB := pB.SlotResults[0].Decision.Current[0].Value
	if curB != "Canonical Synth Hometown" {
		t.Fatalf("policy B value = %q, want aliased canonical", curB)
	}

	// Policy A repeated is identical (deterministic replay).
	pA2, err := ReplaySettlementAt(item, synthHometownAnswer, "2026-12-05", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if pA2.SlotResults[0].Decision.Current[0].Value != curA {
		t.Fatal("repeated replay not deterministic")
	}
}

// TestReplayArchiveMonthEntryIDsAlignWithExecute (P1-2) verifies that
// ReplayArchiveMonth reconstructs the original queue fingerprint from the
// extract-done index, so replayed Entry IDs are byte-identical to the
// original RunExecute projection.
func TestReplayArchiveMonthEntryIDsAlignWithExecute(t *testing.T) {
	hs, kb, q, _ := setupExecutorStore(t, 1)
	kb.addDay("synth-chat-1", "2010-01-01", []string{"09:00 Me: I have a degree in Synthetic Studies and graduated in 1904."}, "")
	caller := &fakeCaller{answer: synthEduAnswer}
	sink := &memorySink{}
	cfg := DefaultExecConfig()
	cfg.Mode = ModePilot
	cfg.Now = fixedClock()
	cfg.Model = caller
	cfg.Sink = sink
	cfg.MemorySample = func() int64 { return 100 }
	if _, err := RunExecute(context.Background(), ExecDeps{Store: hs, KB: kb, Queue: q, Config: cfg}); err != nil {
		t.Fatalf("RunExecute: %v", err)
	}
	execIDs := map[string]bool{}
	for _, p := range sink.snapshot() {
		for _, e := range p.Entries {
			execIDs[e.ID] = true
		}
	}
	if len(execIDs) != 1 {
		t.Fatalf("expected 1 executed entry, got %d", len(execIDs))
	}

	rep, err := ReplayArchiveMonth(context.Background(), hs, "2010-01", ReplayOptions{AsOf: "2026-12-05"})
	if err != nil {
		t.Fatalf("ReplayArchiveMonth: %v", err)
	}
	replayIDs := map[string]bool{}
	for _, p := range rep.ProjectionsOut {
		for _, e := range p.Entries {
			replayIDs[e.ID] = true
		}
	}
	if len(replayIDs) != len(execIDs) {
		t.Fatalf("replay produced %d ids %v, execute produced %v", len(replayIDs), replayIDs, execIDs)
	}
	for id := range execIDs {
		if !replayIDs[id] {
			t.Fatalf("replay Entry ID %s does not match original execution (replay=%v)", id, replayIDs)
		}
	}
}
