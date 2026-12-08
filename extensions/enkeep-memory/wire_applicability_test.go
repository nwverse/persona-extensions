package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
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

func newWireApplicabilityTestApp(t *testing.T, count int, hubCaps []string) *app {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	a := newApp()
	a.hubCaps = slices.Clone(hubCaps)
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

	// >64 entries so pagePoolView takes the O(1) poolFastKey path on warm reads;
	// Hub advertises memory_applicability so enabling the switch activates emission.
	a := newWireApplicabilityTestApp(t, 72, []string{memsrc.HubCapMemoryApplicability})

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

	// 1. Default off: zero where/who/when fields on page 1 even when Hub advertises capability.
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
	if !a.wireApplicabilityActive() || a.wireHubReincluded() {
		t.Fatalf("active=%v reincluded=%v, want active=true reincluded=false", a.wireApplicabilityActive(), a.wireHubReincluded())
	}
	resOn, _ := readPage()
	if len(resOn.Entries) != 20 {
		t.Fatalf("on page 1 len = %d, want 20", len(resOn.Entries))
	}
	checkedCurated := 0
	for _, ent := range resOn.Entries {
		if strings.HasPrefix(ent.ID, "profile:") {
			if ent.Where != nil || ent.Who != nil || ent.When != nil {
				t.Fatalf("pure synthetic %s must omit applicability blocks: %+v", ent.ID, ent)
			}
			continue
		}
		checkedCurated++
		if ent.Where == nil || ent.Where.Mode != settle.WireModeLimited || ent.Who == nil || ent.When == nil {
			t.Fatalf("entry %s missing folded applicability after hot-reload: %+v", ent.ID, ent)
		}
	}
	if checkedCurated == 0 {
		t.Fatal("expected curated entries with folded applicability on page 1")
	}

	// 3. Hot-reload back to false: the very next page must be byte-for-byte identical to initial off output.
	if err := a.UpdateConfig(json.RawMessage(`{"wire_applicability":false}`)); err != nil {
		t.Fatalf("UpdateConfig(false): %v", err)
	}
	if a.wireApplicabilityActive() {
		t.Fatal("wireApplicabilityActive must be false after UpdateConfig(false)")
	}
	_, rawOff2 := readPage()
	if !bytes.Equal(rawOff1, rawOff2) {
		t.Fatalf("page after hot-reload rollback differs from initial off-mode bytes")
	}
}

func TestAppWireApplicabilityCapabilityGatingAndReincluded(t *testing.T) {
	t.Setenv(curate.WireApplicabilityEnv, "")
	memsrc.ClearPagePoolCache()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	initWith := func(t *testing.T, build int64, caps []string, cfgJSON string) *app {
		t.Helper()
		a := newApp()
		a.readOnly = true
		t.Cleanup(a.Close)
		initParams := &ext.Init{
			InitializeParams: wire.InitializeParams{
				Protocol: 1,
				Hub: wire.HubInfo{
					Build:        build,
					Timezone:     "UTC",
					Locale:       "en",
					Capabilities: caps,
				},
				Extension: &wire.ExtensionInfo{
					ID:      "enkeep-memory",
					DataDir: t.TempDir(),
				},
				Config: json.RawMessage(cfgJSON),
			},
		}
		if _, err := a.init(ctx, initParams, &ext.Hub{}); err != nil {
			t.Fatalf("app.init: %v", err)
		}
		a.c.St.Lock()
		a.c.St.S.Entries["e-botanical-cap"] = &entry.Entry{
			ID:     "e-botanical-cap",
			Facet:  entry.Workflow,
			Text:   "Record soil moisture before misting seedlings",
			Status: entry.Stable,
			Origin: entry.SelfReport,
			Count:  1,
			First:  "2026-08-01",
			Last:   "2026-08-10",
			Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}},
			Evidence: []entry.Evidence{{
				Source: entry.SrcAbout,
				Ref:    "about/botanical-01",
				Day:    "2026-08-01",
			}},
		}
		a.c.Publish()
		a.c.St.Unlock()
		return a
	}

	reincCorrections := []settle.ClaimsCorrection{
		{
			Event: settle.ApplicabilityCorrection{
				ID:         "corr-excl-space",
				At:         "2026-08-05",
				Type:       settle.ApplicabilityNotHere,
				Dimension:  settle.CorrectionDimensionPlace,
				Place:      &settle.Place{System: settle.SystemPersona, Space: "botanical"},
				DirectUser: true,
			},
		},
		{
			Event: settle.ApplicabilityCorrection{
				ID:         "corr-reinc-proj",
				At:         "2026-08-08",
				Type:       settle.ApplicabilityHereToo,
				Dimension:  settle.CorrectionDimensionPlace,
				Place:      &settle.Place{System: settle.SystemPersona, Space: "botanical", Project: "orchard-alpha"},
				DirectUser: true,
			},
		},
	}

	readCapEntry := func(t *testing.T, a *app) (memsrc.Entry, []byte) {
		t.Helper()
		res, _, err := a.memoryPage(memsrc.Params{
			Contribution: memorySourceID,
			Limit:        20,
			AsOfDay:      "2026-08-15",
			WireContext:  settle.ClaimsContext{Corrections: reincCorrections},
		})
		if err != nil {
			t.Fatalf("memoryPage: %v", err)
		}
		raw, err := json.Marshal(res)
		if err != nil {
			t.Fatalf("marshal result: %v", err)
		}
		for _, ent := range res.Entries {
			if ent.ID == "e-botanical-cap" {
				return ent, raw
			}
		}
		t.Fatalf("missing e-botanical-cap in result: %s", string(raw))
		return memsrc.Entry{}, nil
	}

	// 1. Switch off + high Hub build + both caps: byte-for-byte legacy (never guessed from build or caps).
	aOff := initWith(t, 202612090000, []string{memsrc.HubCapMemoryApplicability, memsrc.HubCapMemoryApplicabilityReincluded}, `{}`)
	if aOff.wireApplicabilityActive() || aOff.wireHubReincluded() {
		t.Fatalf("switch off must keep applicability inactive even with caps")
	}
	entOff, rawOff := readCapEntry(t, aOff)
	if entOff.Where != nil || entOff.Who != nil || entOff.When != nil {
		t.Fatalf("switch off must emit nil blocks, got %+v", entOff)
	}
	if bytes.Contains(rawOff, []byte(`"where":`)) || bytes.Contains(rawOff, []byte(`"who":`)) || bytes.Contains(rawOff, []byte(`"when":`)) {
		t.Fatalf("switch off emitted applicability keys: %s", string(rawOff))
	}

	// 2. Switch on + high Hub build + NO memory_applicability capability (legacy Hub):
	// must emit zero applicability fields, byte-for-byte identical to switch off.
	aLegacyHub := initWith(t, 202612090000, []string{"inbox_group", "tool_views"}, `{"wire_applicability":true}`)
	if !aLegacyHub.wireApplicabilityEnabled() || aLegacyHub.wireApplicabilityActive() || aLegacyHub.wireHubReincluded() {
		t.Fatalf("legacy hub must not activate wire applicability despite high build number")
	}
	entLegacy, rawLegacy := readCapEntry(t, aLegacyHub)
	if entLegacy.Where != nil || entLegacy.Who != nil || entLegacy.When != nil {
		t.Fatalf("legacy hub must omit applicability blocks, got %+v", entLegacy)
	}
	if !bytes.Equal(rawOff, rawLegacy) {
		t.Fatalf("legacy hub output must be byte-for-byte identical to off mode:\n got=%s\nwant=%s", string(rawLegacy), string(rawOff))
	}

	// 3. Switch on + ONLY memory_applicability_reincluded (missing memory_applicability): stays inactive.
	aReincOnly := initWith(t, 0, []string{memsrc.HubCapMemoryApplicabilityReincluded}, `{"wire_applicability":true}`)
	if aReincOnly.wireApplicabilityActive() || aReincOnly.wireHubReincluded() {
		t.Fatalf("reincluded cap alone without memory_applicability must stay inactive")
	}
	_, rawReincOnly := readCapEntry(t, aReincOnly)
	if !bytes.Equal(rawOff, rawReincOnly) {
		t.Fatalf("reincluded-only hub must match off mode byte-for-byte")
	}

	// 4. Switch on + Hub.Build==0 + memory_applicability ONLY: attaches triple with HubReincluded=false.
	aCapOnly := initWith(t, 0, []string{memsrc.HubCapMemoryApplicability}, `{"wire_applicability":true}`)
	if !aCapOnly.wireApplicabilityActive() || aCapOnly.wireHubReincluded() {
		t.Fatalf("expected active=true reincluded=false with memory_applicability only")
	}
	entCapOnly, _ := readCapEntry(t, aCapOnly)
	if entCapOnly.Where == nil || entCapOnly.Who == nil || entCapOnly.When == nil {
		t.Fatalf("expected attached triple when Hub advertises memory_applicability: %+v", entCapOnly)
	}
	if len(entCapOnly.Where.Reincluded) != 0 {
		t.Errorf("without memory_applicability_reincluded, where.reincluded must stay empty: %+v", entCapOnly.Where)
	}

	// 5. Switch on + Hub.Build==0 + BOTH capabilities: attaches triple AND emits where.reincluded.
	aBothCaps := initWith(t, 0, []string{memsrc.HubCapMemoryApplicability, memsrc.HubCapMemoryApplicabilityReincluded}, `{"wire_applicability":true}`)
	if !aBothCaps.wireApplicabilityActive() || !aBothCaps.wireHubReincluded() {
		t.Fatalf("expected active=true reincluded=true with both capabilities")
	}
	entBoth, _ := readCapEntry(t, aBothCaps)
	if entBoth.Where == nil || len(entBoth.Where.Excluded) != 1 || entBoth.Where.Excluded[0].ID != "botanical" {
		t.Fatalf("expected excluded [space:botanical] with both capabilities, got %+v", entBoth.Where)
	}
	if len(entBoth.Where.Reincluded) != 1 || entBoth.Where.Reincluded[0].ID != "orchard-alpha" {
		t.Fatalf("expected reincluded [project:orchard-alpha] with both capabilities, got %+v", entBoth.Where)
	}
}
