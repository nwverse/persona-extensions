package main

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestInitializeResponseAddsMemoryEntriesCapability(t *testing.T) {
	var output bytes.Buffer
	writer := &initializeCapabilityWriter{dst: &output}
	input := []byte(`{"id":"initialize-1","result":{"protocol":1,"id":"hindsight-memory","version":"` + version + `"}}
`)
	if n, err := writer.Write(input); err != nil || n != len(input) {
		t.Fatalf("write: n=%d err=%v", n, err)
	}

	var frame struct {
		Result struct {
			HostCapabilities []struct {
				Name    string `json:"name"`
				Methods []struct {
					Contribution string `json:"contribution"`
					Name         string `json:"name"`
					Version      int    `json:"version"`
				} `json:"methods"`
			} `json:"host_capabilities"`
		} `json:"result"`
	}
	if err := json.Unmarshal(output.Bytes(), &frame); err != nil {
		t.Fatal(err)
	}
	if len(frame.Result.HostCapabilities) != 1 || frame.Result.HostCapabilities[0].Name != "memory.entries.contract" {
		t.Fatalf("host capabilities: %+v", frame.Result.HostCapabilities)
	}
	methods := frame.Result.HostCapabilities[0].Methods
	if len(methods) != 1 || methods[0].Contribution != "memory" || methods[0].Name != "memory.entries" || methods[0].Version != 2 {
		t.Fatalf("capability methods: %+v", methods)
	}
}
