package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

func TestStateV043CompatibilityAndDirtyRecordingsPersistence(t *testing.T) {
	legacyStateJSON := `{
		"version": 2,
		"installed": "2026-10-01T00:00:00Z",
		"done": {},
		"items": {},
		"rejections": [],
		"digests": {},
		"triage": {},
		"proposals": [],
		"applied": [],
		"runs": [],
		"usage": [],
		"graph": {},
		"funnel": {},
		"samples": {},
		"next_proposal": 1,
		"next_applied": 1,
		"entries": {
			"i-0123456789": {
				"id": "i-0123456789",
				"facet": "interaction",
				"grain": "class",
				"text": "先查原始证据再给结论",
				"impact": {"moment": "every_turn", "action": "verify before concluding"},
				"evidence": [{"source": "S1", "ref": "chats/persona-main", "day": "2026-11-28", "who": "self", "role": "user", "quote": "先查证据"}],
				"first": "2026-11-28",
				"last": "2026-11-28",
				"count": 2,
				"status": "stable",
				"origin": "behavior",
				"updated": "2026-11-28T10:00:00Z"
			}
		},
		"contacts": {
			"person:p1": {
				"person": "person:p1",
				"name": "Alex",
				"ties": {"dm": 4},
				"score": 12,
				"first": "2026-11-01",
				"last": "2026-11-28"
			}
		},
		"cursors": {
			"S11/rec-001": "1|1|sum-a"
		}
	}`

	// Direct unmarshal without Open must stay backward compatible and keep nil zero value safe.
	var rawState State
	if err := json.Unmarshal([]byte(legacyStateJSON), &rawState); err != nil {
		t.Fatalf("direct unmarshal legacy 0.4.3 State: %v", err)
	}
	if rawState.DirtyRecordings != nil {
		t.Errorf("expected nil DirtyRecordings on direct legacy unmarshal, got %v", rawState.DirtyRecordings)
	}
	if len(rawState.Entries) != 1 || len(rawState.Contacts) != 1 || rawState.Cursors["S11/rec-001"] != "1|1|sum-a" {
		t.Fatalf("unexpected decoded legacy State: entries=%d contacts=%d cursors=%v", len(rawState.Entries), len(rawState.Contacts), rawState.Cursors)
	}
	if got := entry.ClockOf(rawState.Entries["i-0123456789"]); got != entry.ClockGuardrail {
		t.Errorf("legacy interaction entry ClockOf = %q, want %q", got, entry.ClockGuardrail)
	}

	// Open from disk must initialize DirtyRecordings cleanly and omit it on Save when empty.
	dir := t.TempDir()
	statePath := filepath.Join(dir, "state.json")
	if err := os.WriteFile(statePath, []byte(legacyStateJSON), 0o600); err != nil {
		t.Fatalf("write legacy state.json: %v", err)
	}
	st, err := Open(dir)
	if err != nil {
		t.Fatalf("Open legacy state.json: %v", err)
	}
	if st.S.DirtyRecordings == nil || len(st.S.DirtyRecordings) != 0 {
		t.Fatalf("expected initialized empty DirtyRecordings, got %#v", st.S.DirtyRecordings)
	}
	if err := st.Save(); err != nil {
		t.Fatalf("Save empty DirtyRecordings: %v", err)
	}
	savedEmpty, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("read saved state.json: %v", err)
	}
	if strings.Contains(string(savedEmpty), "\"dirty_recordings\"") {
		t.Errorf("empty DirtyRecordings must be omitted from JSON: %s", savedEmpty)
	}

	// DirtyRecordings must persist across Save and subsequent Open (restart safety).
	st.S.DirtyRecordings["rec-001"] = "2026-11-30T10:15:00Z|kb.changed"
	st.S.DirtyRecordings["rec-002"] = "2026-11-30T10:16:00Z|minutes_updated"
	if err := st.Save(); err != nil {
		t.Fatalf("Save populated DirtyRecordings: %v", err)
	}

	reopened, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen state.json: %v", err)
	}
	if got := reopened.S.DirtyRecordings["rec-001"]; got != "2026-11-30T10:15:00Z|kb.changed" {
		t.Errorf("rec-001 dirty marker = %q", got)
	}
	if got := reopened.S.DirtyRecordings["rec-002"]; got != "2026-11-30T10:16:00Z|minutes_updated" {
		t.Errorf("rec-002 dirty marker = %q", got)
	}
}
