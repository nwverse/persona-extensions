package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

func newWireApplicabilityTestApp(t *testing.T, count int) *app {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	a := newApp()
	t.Cleanup(a.Close)
	a.c = &curate.Curator{
		St:   st,
		Cfg:  curate.Defaults(),
		Loc:  time.UTC,
		Live: &curate.Live{},
		Lang: "zh-Hans",
	}

	st.Lock()
	for i := 0; i < count; i++ {
		id := fmt.Sprintf("e-botanical-%03d", i)
		st.S.Entries[id] = &entry.Entry{
			ID:     id,
			Facet:  entry.Workflow,
			Text:   fmt.Sprintf("Inspect nursery glasshouse valve %d before sunrise", i),
			Status: entry.Stable,
			Count:  1,
			First:  "2026-08-01",
			Last:   "2026-08-10",
			Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "orchard-alpha"}},
			Evidence: []entry.Evidence{{
				Source:    entry.SrcAgent,
				Ref:       fmt.Sprintf("agent/orchard-alpha-%03d", i),
				Day:       "2026-08-10",
				Workspace: "orchard-alpha",
				Space:     "botanical",
			}},
		}
	}
	a.c.Publish()
	st.Unlock()
	return a
}

func TestManifestWireApplicabilityDefaultOffAndEnvOverride(t *testing.T) {
	t.Setenv(curate.WireApplicabilityEnv, "")
	if curate.Defaults().WireApplicability {
		t.Fatal("curate.Defaults().WireApplicability must default to false")
	}
	if curate.Defaults().WireApplicabilityOn() {
		t.Fatal("WireApplicabilityOn must default to false when env is empty")
	}

	// Verify manifest schema declares wire_applicability as boolean defaulting to false.
	var m struct {
		Configuration struct {
			Properties map[string]struct {
				Type        string `json:"type"`
				Default     any    `json:"default"`
				Title       string `json:"title"`
				Description string `json:"description"`
			} `json:"properties"`
		} `json:"configuration"`
	}
	if err := json.Unmarshal(manifest, &m); err != nil {
		t.Fatal(err)
	}
	prop, ok := m.Configuration.Properties["wire_applicability"]
	if !ok {
		t.Fatal("manifest missing configuration.properties.wire_applicability")
	}
	if prop.Type != "boolean" || prop.Default != false || prop.Title == "" || prop.Description == "" {
		t.Fatalf("unexpected wire_applicability manifest property: %+v", prop)
	}

	// Env override takes precedence over saved config; unrecognized tokens fall back to config.
	cfgOff := curate.Defaults()
	t.Setenv(curate.WireApplicabilityEnv, "1")
	if !cfgOff.WireApplicabilityOn() {
		t.Error("ENKEEP_WIRE_APPLICABILITY=1 should enable switch")
	}
	t.Setenv(curate.WireApplicabilityEnv, "invalid-token")
	if cfgOff.WireApplicabilityOn() {
		t.Error("invalid env token should fall back to config false")
	}

	cfgOn := curate.Defaults()
	cfgOn.WireApplicability = true
	t.Setenv(curate.WireApplicabilityEnv, "0")
	if cfgOn.WireApplicabilityOn() {
		t.Error("ENKEEP_WIRE_APPLICABILITY=0 should override config true")
	}
	t.Setenv(curate.WireApplicabilityEnv, "")
	if !cfgOn.WireApplicabilityOn() {
		t.Error("empty env should honor config true")
	}
}

func TestAppWireApplicabilityHotReloadNextPageNoCacheBleed(t *testing.T) {
	t.Setenv(curate.WireApplicabilityEnv, "")
	memsrc.ClearPagePoolCache()

	// >64 entries so pagePoolView takes the O(1) poolFastKey path on warm reads.
	a := newWireApplicabilityTestApp(t, 72)

	readPage := func() (memsrc.Result, []byte) {
		t.Helper()
		res, _, err := a.memoryPage(memsrc.Params{
			Contribution: memorySourceID,
			Limit:        20,
			AsOfDay:      "2026-08-15",
		})
		if err != nil {
			t.Fatalf("memoryPage: %v", err)
		}
		raw, err := json.Marshal(res)
		if err != nil {
			t.Fatalf("marshal page: %v", err)
		}
		return res, raw
	}

	// 1. Default off: zero where/who/when fields on page 1 and page 2 (warm cache).
	resOff1, rawOff1 := readPage()
	if len(resOff1.Entries) != 20 {
		t.Fatalf("off page 1 len = %d, want 20", len(resOff1.Entries))
	}
	if bytes.Contains(rawOff1, []byte(`"where":`)) || bytes.Contains(rawOff1, []byte(`"who":`)) || bytes.Contains(rawOff1, []byte(`"when":`)) {
		t.Fatalf("off mode must not emit where/who/when: %s", string(rawOff1))
	}

	// 2. Hot-reload via UpdateConfig(wire_applicability=true): the very next page must carry where/who/when.
	if err := a.UpdateConfig(json.RawMessage(`{"wire_applicability":true}`)); err != nil {
		t.Fatalf("UpdateConfig(true): %v", err)
	}
	if !a.wireApplicabilityEnabled() {
		t.Fatal("wireApplicabilityEnabled must be true after UpdateConfig(true)")
	}
	resOn, _ := readPage()
	if len(resOn.Entries) != 20 {
		t.Fatalf("on page 1 len = %d, want 20", len(resOn.Entries))
	}
	for _, ent := range resOn.Entries {
		if ent.Where == nil || ent.Where.Mode != settle.WireModeLimited || ent.Who == nil || ent.When == nil {
			t.Fatalf("entry %s missing folded applicability after hot-reload: %+v", ent.ID, ent)
		}
	}

	// 3. Hot-reload back to false: the very next page must be byte-for-byte identical to initial off output.
	if err := a.UpdateConfig(json.RawMessage(`{"wire_applicability":false}`)); err != nil {
		t.Fatalf("UpdateConfig(false): %v", err)
	}
	if a.wireApplicabilityEnabled() {
		t.Fatal("wireApplicabilityEnabled must be false after UpdateConfig(false)")
	}
	_, rawOff2 := readPage()
	if !bytes.Equal(rawOff1, rawOff2) {
		t.Fatalf("page after hot-reload rollback differs from initial off-mode bytes")
	}
}

func TestAppInitRecordsHubBuildAndCapabilitiesWithoutGuessingSwitch(t *testing.T) {
	t.Setenv(curate.WireApplicabilityEnv, "")
	dir := t.TempDir()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	a := newApp()
	a.readOnly = true
	t.Cleanup(a.Close)

	initParams := &ext.Init{
		InitializeParams: wire.InitializeParams{
			Protocol: 1,
			Hub: wire.HubInfo{
				Build:        202612090000,
				Timezone:     "UTC",
				Locale:       "en",
				Capabilities: []string{"inbox_group", "tool_views"},
			},
			Extension: &wire.ExtensionInfo{
				ID:      "enkeep-memory",
				DataDir: dir,
			},
			Config: json.RawMessage(`{}`),
		},
	}
	if _, err := a.init(ctx, initParams, &ext.Hub{}); err != nil {
		t.Fatalf("app.init: %v", err)
	}
	if a.hubBuild != 202612090000 {
		t.Errorf("hubBuild = %d, want 202612090000", a.hubBuild)
	}
	if !slices.Equal(a.hubCaps, []string{"inbox_group", "tool_views"}) {
		t.Errorf("hubCaps = %v, want [inbox_group tool_views]", a.hubCaps)
	}
	// Newer Hub build number alone must NOT flip wire_applicability on.
	if a.wireApplicabilityEnabled() {
		t.Error("wire_applicability must stay false regardless of Hub build number")
	}

	// Even on a dev build (Build==0), explicit config still controls the switch.
	aDev := newApp()
	aDev.readOnly = true
	t.Cleanup(aDev.Close)
	devInit := &ext.Init{
		InitializeParams: wire.InitializeParams{
			Protocol: 1,
			Hub: wire.HubInfo{
				Build:    0,
				Timezone: "UTC",
				Locale:   "en",
			},
			Extension: &wire.ExtensionInfo{
				ID:      "enkeep-memory",
				DataDir: t.TempDir(),
			},
			Config: json.RawMessage(`{"wire_applicability":true}`),
		},
	}
	if _, err := aDev.init(ctx, devInit, &ext.Hub{}); err != nil {
		t.Fatalf("app.init (dev): %v", err)
	}
	if aDev.hubBuild != 0 {
		t.Errorf("dev hubBuild = %d, want 0", aDev.hubBuild)
	}
	if !aDev.wireApplicabilityEnabled() {
		t.Error("explicit wire_applicability=true must work even when Hub.Build == 0")
	}
}
