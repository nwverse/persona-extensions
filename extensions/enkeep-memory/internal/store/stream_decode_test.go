package store

import (
	"bytes"
	"encoding/json"
	"testing"
)

// The streamed decode of state.json gives what json.Unmarshal gives: every field, the two large maps element by
// element (null elements and a null map included), unknown keys skipped, a key in another case matched, a repeated
// key decoded again.
func TestDecodeStateStreamMatchesUnmarshal(t *testing.T) {
	docs := []string{
		`{"version":4,"installed":"2026-11-01T00:00:00Z","rejections":[{"day":"2026-11-02","claim":"synthetic"}],
		  "entries":{"e-1":{"id":"e-1","facet":"judgement","grain":"action","status":"stable","text":"synthetic one","evidence":[{"src":"S1","ref":"chats/team-alpha","day":"2026-11-02","n":3}]},
		             "e-2":null,"e-3":{"id":"e-3","text":"synthetic three","evidence":null}},
		  "digests":{"chats/team-alpha@2026-11-02":{"chat":"chats/team-alpha","day":"2026-11-02","points":null,"items":["i-1"],"key":"k"}},
		  "unknown_field":{"nested":[1,2,{"x":null}]},"Active_Days":["2026-11-02"],"next_proposal":7,
		  "graph":null,"contacts":{"person:p1":{"person":"person:p1"}},"entries":{"e-4":{"id":"e-4","text":"synthetic four"}}}`,
		`{"entries":null,"digests":{}}`,
		`null`,
	}
	for i, doc := range docs {
		var want State
		if err := json.Unmarshal([]byte(doc), &want); err != nil {
			t.Fatalf("doc %d: unmarshal: %v", i, err)
		}
		var got State
		if err := decodeStateStream(bytes.NewReader([]byte(doc)), &got); err != nil {
			t.Fatalf("doc %d: stream: %v", i, err)
		}
		wb, _ := json.Marshal(&want)
		gb, _ := json.Marshal(&got)
		if !bytes.Equal(wb, gb) {
			t.Fatalf("doc %d:\n got %s\nwant %s", i, gb, wb)
		}
		if (want.Entries == nil) != (got.Entries == nil) || (want.Digests == nil) != (got.Digests == nil) {
			t.Fatalf("doc %d: nil maps differ", i)
		}
	}
	var bad State
	if err := decodeStateStream(bytes.NewReader([]byte(`{"entries":{"e-1":{"id":`)), &bad); err == nil {
		t.Fatal("a truncated document decoded")
	}
}
