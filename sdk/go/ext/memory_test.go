package ext

import (
	"encoding/json"
	"github.com/nwverse/persona/sdk/go/wire"
	"testing"
)

func TestMemoryLabelWire(t *testing.T) {
	for input, want := range map[string]string{"private": "private", "assistant_only": "private", "owner_only": "private", "shared": "shared", "shared_with_workers": "shared", "unknown": ""} {
		if NormalizeMemoryVisibility(input) != want {
			t.Fatal(input)
		}
	}
	for _, v := range []any{
		MemoryEntriesParams{MemoryEntriesParams: wire.MemoryEntriesParams{Space: "team"}, Project: "atlas", Topic: "delivery", Visibility: MemoryShared},
		MemoryRetainParams{Space: "team", Project: "atlas", Topic: "delivery", Visibility: MemoryShared},
		MemoryEntry{MemoryEntry: wire.MemoryEntry{Topic: "delivery"}, Space: "team", Project: "atlas", Visibility: MemoryShared},
	} {
		raw, err := json.Marshal(v)
		var labels map[string]any
		if err != nil || json.Unmarshal(raw, &labels) != nil || labels["space"] != "team" || labels["project"] != "atlas" || labels["topic"] != "delivery" || labels["visibility"] != "shared" {
			t.Fatal(string(raw), err)
		}
	}
}
