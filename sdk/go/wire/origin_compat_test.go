package wire

import (
	"encoding/json"
	"testing"
	"time"
)

func TestAssistantMessageOriginJSONCompat(t *testing.T) {
	// Legacy payload without origin/sender_kind decodes cleanly with empty fields.
	const legacyJSON = `{"seq":1,"at":"2026-05-01T10:00:00Z","role":"user","text":"hello"}`
	var decoded AssistantMessage
	if err := json.Unmarshal([]byte(legacyJSON), &decoded); err != nil {
		t.Fatalf("unmarshal legacy AssistantMessage: %v", err)
	}
	if decoded.Origin != "" || decoded.SenderKind != "" {
		t.Fatalf("legacy AssistantMessage got origin=%q sender_kind=%q, want empty", decoded.Origin, decoded.SenderKind)
	}

	// Empty origin/sender_kind must be omitted on marshal (omitempty).
	raw, err := json.Marshal(decoded)
	if err != nil {
		t.Fatalf("marshal legacy AssistantMessage: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["origin"]; ok {
		t.Fatalf("empty origin serialized in %s", raw)
	}
	if _, ok := m["sender_kind"]; ok {
		t.Fatalf("empty sender_kind serialized in %s", raw)
	}

	// New payload with origin/sender_kind stays readable by old readers that ignore unknown fields.
	modern := AssistantMessage{
		Seq:        2,
		At:         time.Date(2026, 5, 1, 10, 1, 0, 0, time.UTC),
		Role:       AssistantRoleUser,
		Text:       "scheduled patrol",
		Origin:     AssistantMessageOriginCron,
		SenderKind: AssistantMessageSenderKindSystem,
	}
	modernRaw, err := json.Marshal(modern)
	if err != nil {
		t.Fatalf("marshal modern AssistantMessage: %v", err)
	}
	type legacyReader struct {
		Seq  int       `json:"seq"`
		At   time.Time `json:"at"`
		Role string    `json:"role"`
		Text string    `json:"text"`
	}
	var old legacyReader
	if err := json.Unmarshal(modernRaw, &old); err != nil {
		t.Fatalf("old reader failed on modern payload: %v", err)
	}
	if old.Seq != 2 || old.Role != "user" || old.Text != "scheduled patrol" {
		t.Fatalf("old reader decoded %+v", old)
	}

	// Forward compatibility: unknown future enum strings decode without error.
	const futureJSON = `{"seq":3,"at":"2026-05-01T10:02:00Z","role":"user","text":"x","origin":"future_origin","sender_kind":"future_kind"}`
	var future AssistantMessage
	if err := json.Unmarshal([]byte(futureJSON), &future); err != nil {
		t.Fatalf("unmarshal future AssistantMessage: %v", err)
	}
	if future.Origin != "future_origin" || future.SenderKind != "future_kind" {
		t.Fatalf("future AssistantMessage = %+v", future)
	}
}

func TestKBDayAndConnectorAuthorTypeJSONCompat(t *testing.T) {
	// Legacy KBDayMessage without author_type decodes cleanly and omits author_type on marshal.
	const legacyDay = `{"n":1,"text":"10:00 alice: hi"}`
	var msg KBDayMessage
	if err := json.Unmarshal([]byte(legacyDay), &msg); err != nil {
		t.Fatalf("unmarshal legacy KBDayMessage: %v", err)
	}
	if msg.AuthorType != "" {
		t.Fatalf("legacy AuthorType = %q, want empty", msg.AuthorType)
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["author_type"]; ok {
		t.Fatalf("empty author_type serialized in %s", raw)
	}

	// Modern KBDayMessage with author_type stays compatible with old readers and future enum values.
	modern := KBDayMessage{N: 2, Text: "10:01 alice: done", AuthorType: KBAuthorTypeAgentOnBehalf}
	modernRaw, err := json.Marshal(modern)
	if err != nil {
		t.Fatal(err)
	}
	type legacyDayReader struct {
		N    int    `json:"n"`
		Text string `json:"text"`
	}
	var old legacyDayReader
	if err := json.Unmarshal(modernRaw, &old); err != nil {
		t.Fatalf("old reader failed on KBDayMessage: %v", err)
	}
	if old.N != 2 || old.Text != "10:01 alice: done" {
		t.Fatalf("old reader got %+v", old)
	}

	// ConnectorArchiveMessage omits empty author_type and preserves known/future values.
	var cm ConnectorArchiveMessage
	if err := json.Unmarshal([]byte(`{"id":"c1","author_type":"future_actor"}`), &cm); err != nil {
		t.Fatalf("unmarshal future ConnectorArchiveMessage: %v", err)
	}
	if cm.AuthorType != "future_actor" {
		t.Fatalf("ConnectorArchiveMessage.AuthorType = %q", cm.AuthorType)
	}
}
