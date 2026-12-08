package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

func testAppPerEntryWireReader(byID map[string][]settle.ClaimsCorrection) memsrc.WireEntriesReader {
	return func(id string, entries []*entry.Entry, base settle.ClaimsContext) exitline.EntriesReading {
		cs := byID[id]
		base.Corrections = cs
		return exitline.EntriesReading{
			Reading:        exitline.ReadingFromEntries(id, entries, base),
			Corrections:    cs,
			HasCorrections: true,
		}
	}
}

func newWireApplicabilityTestApp(t *testing.T, count int, hubCaps []string, reader memsrc.WireEntriesReader, readerKey string) *app {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	a := newApp()
	a.setHubCapabilities(hubCaps)
	a.wireReader = reader
	a.wireReaderKey = readerKey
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

// TestAppWireApplicabilityDefaultProductionReaderStaysInertByteIdentical proves
// that on the baseline shared reader (exitline.WireReadingFromEntries,
// HasCorrections=false), enabling both the extension switch and Hub capabilities
// keeps memory.entries byte-for-byte identical to off mode while recording the
// inactive reason in the snapshot audit and status line.
func TestAppWireApplicabilityDefaultProductionReaderStaysInertByteIdentical(t *testing.T) {
	t.Setenv(curate.WireApplicabilityEnv, "")
	memsrc.ClearPagePoolCache()

	a := newWireApplicabilityTestApp(t, 12,
		[]string{memsrc.HubCapMemoryApplicability, memsrc.HubCapMemoryApplicabilityReincluded},
		nil, "")

	readPage := func() []byte {
		t.Helper()
		res, _, err := a.memoryPage(memsrc.Params{
			Contribution: memorySourceID,
			Limit:        50,
			AsOfDay:      "2026-08-15",
		})
		if err != nil {
			t.Fatalf("memoryPage: %v", err)
		}
		raw, err := json.Marshal(res)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		return raw
	}

	rawOff := readPage()
	if a.wireApplicabilityStatusLine() != "" {
		t.Fatalf("off mode status line must be empty, got %q", a.wireApplicabilityStatusLine())
	}
	if a.latestWireApplicabilityAudit() != nil {
		t.Fatalf("off mode must not store wire audit, got %+v", a.latestWireApplicabilityAudit())
	}

	if err := a.UpdateConfig(json.RawMessage(`{"wire_applicability":true}`)); err != nil {
		t.Fatalf("UpdateConfig(true): %v", err)
	}
	rawOnDefaultReader := readPage()
	if !bytes.Equal(rawOff, rawOnDefaultReader) {
		t.Fatalf("without per-entry corrections reader, wire output must stay byte-identical to off mode")
	}
	audit := a.latestWireApplicabilityAudit()
	if audit == nil || !audit.InactiveNoCorrections || audit.SkippedNoCorrections != 12 || audit.Evaluated != 0 {
		t.Fatalf("expected inactive snapshot audit with SkippedNoCorrections=12, got %+v", audit)
	}
	status := a.wireApplicabilityStatusLine()
	if !strings.Contains(status, "reader lacks per-entry corrections") || strings.Contains(status, "Inspect nursery") {
		t.Fatalf("unexpected status line: %q", status)
	}
}

func TestAppWireApplicabilityHotReloadNextPageNoCacheBleed(t *testing.T) {
	t.Setenv(curate.WireApplicabilityEnv, "")
	memsrc.ClearPagePoolCache()

	// >64 entries so pagePoolView takes the O(1) poolFastKey path on warm reads;
	// inject per-entry reader with HasCorrections=true so hot-reload activates emission.
	a := newWireApplicabilityTestApp(t, 72,
		[]string{memsrc.HubCapMemoryApplicability},
		testAppPerEntryWireReader(nil), "test-empty-corr")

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
	active, reincluded := a.wireApplicabilityFlags()
	if !active || reincluded {
		t.Fatalf("flags = (active=%v, reincluded=%v), want (true, false)", active, reincluded)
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

	// Snapshot audit must count all 72 entries once (never 20, never 144 on repeat reads).
	audit1 := a.latestWireApplicabilityAudit()
	if audit1 == nil || audit1.Evaluated != 72 || audit1.Attached != 72 {
		t.Fatalf("expected snapshot audit Evaluated=72 Attached=72, got %+v", audit1)
	}
	// Reading multiple pages / calling memoryReading repeatedly must NOT accumulate counts.
	_ = a.memoryReading()
	_ = a.memoryReading()
	audit2 := a.latestWireApplicabilityAudit()
	if audit2 == nil || audit2.Evaluated != 72 || audit2.Attached != 72 {
		t.Fatalf("repeated multi-page reads must not accumulate counts: got %+v", audit2)
	}

	// 3. Hot-reload back to false: the very next page must be byte-for-byte identical to initial off output.
	if err := a.UpdateConfig(json.RawMessage(`{"wire_applicability":false}`)); err != nil {
		t.Fatalf("UpdateConfig(false): %v", err)
	}
	if a.wireApplicabilityActive() {
		t.Fatal("wireApplicabilityActive must be false after UpdateConfig(false)")
	}
	if a.latestWireApplicabilityAudit() != nil {
		t.Fatalf("UpdateConfig(false) cache invalidation must clear latest audit, got %+v", a.latestWireApplicabilityAudit())
	}
	_, rawOff2 := readPage()
	if !bytes.Equal(rawOff1, rawOff2) {
		t.Fatalf("page after hot-reload rollback differs from initial off-mode bytes")
	}
}

func TestAppWireApplicabilityCapabilityGatingPerEntryExclusionsAndStatus(t *testing.T) {
	t.Setenv(curate.WireApplicabilityEnv, "")
	memsrc.ClearPagePoolCache()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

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
	over32Corrections := make([]settle.ClaimsCorrection, 0, 33)
	for i := 0; i < 33; i++ {
		over32Corrections = append(over32Corrections, settle.ClaimsCorrection{
			Event: settle.ApplicabilityCorrection{
				ID:         fmt.Sprintf("corr-over32-%02d", i),
				At:         "2026-08-05",
				Type:       settle.ApplicabilityNotHere,
				Dimension:  settle.CorrectionDimensionPlace,
				Place:      &settle.Place{System: settle.SystemPersona, Project: fmt.Sprintf("plot-%02d", i)},
				DirectUser: true,
			},
		})
	}
	perEntryReader := testAppPerEntryWireReader(map[string][]settle.ClaimsCorrection{
		"e-botanical-cap":    reincCorrections,
		"e-botanical-over32": over32Corrections,
	})

	initWith := func(t *testing.T, build int64, caps []string, cfgJSON string) *app {
		t.Helper()
		a := newApp()
		a.readOnly = true
		a.wireReader = perEntryReader
		a.wireReaderKey = "cap-test-per-entry"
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
		a.c.St.S.Entries["e-botanical-over32"] = &entry.Entry{
			ID:     "e-botanical-over32",
			Facet:  entry.Workflow,
			Text:   "Secret botanical formula text that must never leak into audit status",
			Status: entry.Stable,
			Origin: entry.SelfReport,
			Count:  1,
			First:  "2026-08-01",
			Last:   "2026-08-10",
			Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}},
			Evidence: []entry.Evidence{{
				Source: entry.SrcAbout,
				Ref:    "about/botanical-02",
				Day:    "2026-08-01",
			}},
		}
		a.c.Publish()
		a.c.St.Unlock()
		return a
	}

	readEntries := func(t *testing.T, a *app) (map[string]memsrc.Entry, []byte) {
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
			t.Fatalf("marshal result: %v", err)
		}
		byID := make(map[string]memsrc.Entry, len(res.Entries))
		for _, ent := range res.Entries {
			byID[ent.ID] = ent
		}
		return byID, raw
	}

	// 1. Switch off + high Hub build + both caps: byte-for-byte legacy.
	aOff := initWith(t, 202612090000, []string{memsrc.HubCapMemoryApplicability, memsrc.HubCapMemoryApplicabilityReincluded}, `{}`)
	if aOff.wireApplicabilityActive() || aOff.wireHubReincluded() {
		t.Fatalf("switch off must keep applicability inactive even with caps")
	}
	byIDOff, rawOff := readEntries(t, aOff)
	if len(byIDOff) < 2 {
		t.Fatalf("switch off should emit both entries, got %+v", byIDOff)
	}
	if bytes.Contains(rawOff, []byte(`"where":`)) || bytes.Contains(rawOff, []byte(`"who":`)) || bytes.Contains(rawOff, []byte(`"when":`)) {
		t.Fatalf("switch off emitted applicability keys: %s", string(rawOff))
	}

	// 2. Switch on + high Hub build + NO memory_applicability capability (legacy Hub):
	// byte-for-byte identical to switch off, status reports hub lacks capability.
	aLegacyHub := initWith(t, 202612090000, []string{"inbox_group", "tool_views"}, `{"wire_applicability":true}`)
	if !aLegacyHub.wireApplicabilityEnabled() || aLegacyHub.wireApplicabilityActive() || aLegacyHub.wireHubReincluded() {
		t.Fatalf("legacy hub must not activate wire applicability despite high build number")
	}
	_, rawLegacy := readEntries(t, aLegacyHub)
	if !bytes.Equal(rawOff, rawLegacy) {
		t.Fatalf("legacy hub output must be byte-for-byte identical to off mode")
	}
	if !strings.Contains(aLegacyHub.wireApplicabilityStatusLine(), "hub lacks memory_applicability") {
		t.Fatalf("unexpected legacy hub status line: %q", aLegacyHub.wireApplicabilityStatusLine())
	}

	// 3. Switch on + ONLY memory_applicability_reincluded (missing memory_applicability): stays inactive.
	aReincOnly := initWith(t, 0, []string{memsrc.HubCapMemoryApplicabilityReincluded}, `{"wire_applicability":true}`)
	if aReincOnly.wireApplicabilityActive() || aReincOnly.wireHubReincluded() {
		t.Fatalf("reincluded cap alone without memory_applicability must stay inactive")
	}
	_, rawReincOnly := readEntries(t, aReincOnly)
	if !bytes.Equal(rawOff, rawReincOnly) {
		t.Fatalf("reincluded-only hub must match off mode byte-for-byte")
	}

	// 4. Switch on + Hub.Build==0 + memory_applicability ONLY:
	// e-botanical-cap attached without reincluded; e-botanical-over32 omitted whole!
	aCapOnly := initWith(t, 0, []string{memsrc.HubCapMemoryApplicability}, `{"wire_applicability":true}`)
	byIDCapOnly, _ := readEntries(t, aCapOnly)
	if _, leaked := byIDCapOnly["e-botanical-over32"]; leaked {
		t.Fatalf("entry with 33 user exclusions must be omitted whole from page")
	}
	entCapOnly, ok := byIDCapOnly["e-botanical-cap"]
	if !ok || entCapOnly.Where == nil || entCapOnly.Who == nil || entCapOnly.When == nil {
		t.Fatalf("expected sibling e-botanical-cap attached: %+v", entCapOnly)
	}
	if len(entCapOnly.Where.Reincluded) != 0 {
		t.Errorf("without memory_applicability_reincluded, where.reincluded must stay empty: %+v", entCapOnly.Where)
	}

	// 5. Switch on + Hub.Build==0 + BOTH capabilities:
	// e-botanical-cap carries excluded+reincluded; e-botanical-over32 omitted whole;
	// latest audit and status line report counts + omitted ID and ZERO entry text!
	aBothCaps := initWith(t, 0, []string{memsrc.HubCapMemoryApplicability, memsrc.HubCapMemoryApplicabilityReincluded}, `{"wire_applicability":true}`)
	byIDBoth, _ := readEntries(t, aBothCaps)
	if _, leaked := byIDBoth["e-botanical-over32"]; leaked {
		t.Fatalf("entry with 33 user exclusions must be omitted whole from page")
	}
	entBoth, ok := byIDBoth["e-botanical-cap"]
	if !ok || entBoth.Where == nil || len(entBoth.Where.Excluded) != 1 || entBoth.Where.Excluded[0].ID != "botanical" {
		t.Fatalf("expected excluded [space:botanical] with both capabilities, got %+v", entBoth.Where)
	}
	if len(entBoth.Where.Reincluded) != 1 || entBoth.Where.Reincluded[0].ID != "orchard-alpha" {
		t.Fatalf("expected reincluded [project:orchard-alpha] with both capabilities, got %+v", entBoth.Where)
	}
	audit := aBothCaps.latestWireApplicabilityAudit()
	if audit == nil || audit.Evaluated != 2 || audit.Attached != 1 || audit.NoSend != 1 || audit.UserExclusionsOver32 != 1 {
		t.Fatalf("unexpected snapshot audit: %+v", audit)
	}
	if !slices.Equal(audit.NoSendIDs, []string{"e-botanical-over32"}) ||
		!slices.Equal(audit.UserExclusionsOver32IDs, []string{"e-botanical-over32"}) {
		t.Fatalf("unexpected omitted IDs in audit: %+v", audit)
	}
	status := aBothCaps.wireApplicabilityStatusLine()
	for _, wantSub := range []string{
		"active (reincluded=true)",
		"evaluated=2",
		"attached=1",
		"no_send=1",
		"user_exclusions_over_32=1",
		"no_send_ids=[e-botanical-over32]",
	} {
		if !strings.Contains(status, wantSub) {
			t.Errorf("status line %q missing %q", status, wantSub)
		}
	}
	if strings.Contains(status, "Secret botanical formula") {
		t.Fatalf("status line must NEVER contain entry text: %q", status)
	}
}

// TestAppWireApplicabilityConcurrentHotReloadReadsAndAudit exercises concurrent
// UpdateConfig toggles, memoryPage reads, warmMemoryPoolForSnapshot builds,
// wireApplicabilityFlags snapshots, and latestWireApplicabilityAudit / status
// queries under -race, verifying consistent per-call snapshots and zero torn pairs.
func TestAppWireApplicabilityConcurrentHotReloadReadsAndAudit(t *testing.T) {
	t.Setenv(curate.WireApplicabilityEnv, "")
	memsrc.ClearPagePoolCache()

	a := newWireApplicabilityTestApp(t, 24,
		[]string{memsrc.HubCapMemoryApplicability, memsrc.HubCapMemoryApplicabilityReincluded},
		testAppPerEntryWireReader(nil), "concurrent-reader")

	const iterations = 120
	var wg sync.WaitGroup
	errCh := make(chan string, 16)
	reportErr := func(msg string) {
		select {
		case errCh <- msg:
		default:
		}
	}

	// Writer goroutine flipping wire_applicability via UpdateConfig.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < iterations; i++ {
			raw := `{"wire_applicability":true}`
			if i%2 == 1 {
				raw = `{"wire_applicability":false}`
			}
			if err := a.UpdateConfig(json.RawMessage(raw)); err != nil {
				reportErr(fmt.Sprintf("UpdateConfig(%s): %v", raw, err))
				return
			}
		}
	}()

	// Reader goroutines asserting atomic flag invariant + consistent pages + race-free audit reads.
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				active, reincluded := a.wireApplicabilityFlags()
				if active != reincluded {
					reportErr(fmt.Sprintf("torn flags with both caps: active=%v reincluded=%v", active, reincluded))
					return
				}
				res, _, err := a.memoryPage(memsrc.Params{
					Contribution: memorySourceID,
					Limit:        20,
					AsOfDay:      "2026-08-15",
				})
				if err != nil {
					reportErr(fmt.Sprintf("memoryPage: %v", err))
					return
				}
				// Within one page, curated entries must either all carry triples or all omit them.
				sawWith, sawWithout := false, false
				for _, ent := range res.Entries {
					if strings.HasPrefix(ent.ID, "profile:") {
						continue
					}
					if ent.Where != nil {
						sawWith = true
					} else {
						sawWithout = true
					}
				}
				if sawWith && sawWithout {
					reportErr("mixed page: curated entries partially attached within one page")
					return
				}
				if audit := a.latestWireApplicabilityAudit(); audit != nil {
					if audit.Evaluated < 0 || audit.Attached > audit.Evaluated {
						reportErr(fmt.Sprintf("corrupt audit snapshot: %+v", audit))
						return
					}
				}
				_ = a.wireApplicabilityStatusLine()
			}
		}()
	}

	// Background pool warm goroutine running alongside config flips.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < iterations/2; i++ {
			snap := a.c.Live.Snapshot()
			if snap != nil && snap.State != nil {
				a.warmMemoryPoolForSnapshot(snap.State)
			}
		}
	}()

	wg.Wait()
	close(errCh)
	for msg := range errCh {
		t.Fatal(msg)
	}
}

// TestWireApplicabilitySingleReadSelfProofAgainstTornFlags proves that a naive
// two-read implementation (reading wire_applicability twice per request) can
// observe the illegal torn pair (active=false, reincluded=true) when UpdateConfig
// flips the switch between the two reads, whereas app.wireApplicabilityFlags
// snapshots the switch once and can never return a torn pair.
func TestWireApplicabilitySingleReadSelfProofAgainstTornFlags(t *testing.T) {
	t.Setenv(curate.WireApplicabilityEnv, "")
	a := newWireApplicabilityTestApp(t, 2,
		[]string{memsrc.HubCapMemoryApplicability, memsrc.HubCapMemoryApplicabilityReincluded},
		nil, "")

	// Simulate an unprotected two-read sequence paused between read 1 and read 2:
	// read 1 sees false, UpdateConfig flips to true, read 2 sees true -> torn (false, true).
	tornActive := a.wireApplicabilityActive()
	if err := a.UpdateConfig(json.RawMessage(`{"wire_applicability":true}`)); err != nil {
		t.Fatalf("UpdateConfig(true): %v", err)
	}
	tornReincluded := a.wireHubReincluded()
	if !(!tornActive && tornReincluded) {
		t.Fatalf("self-proof control failed: expected split two-read to tear as (false, true), got (%v, %v)", tornActive, tornReincluded)
	}

	// By contrast, the protected single-read wireApplicabilityFlags never tears under either state.
	for _, want := range []bool{false, true} {
		raw := fmt.Sprintf(`{"wire_applicability":%t}`, want)
		if err := a.UpdateConfig(json.RawMessage(raw)); err != nil {
			t.Fatalf("UpdateConfig(%t): %v", want, err)
		}
		active, reincluded := a.wireApplicabilityFlags()
		if active != want || reincluded != want {
			t.Fatalf("wireApplicabilityFlags() = (%v, %v), want (%v, %v)", active, reincluded, want, want)
		}
	}
}
