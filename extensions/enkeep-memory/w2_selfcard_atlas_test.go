package main

// End-to-end tests for the WP-2 Wave-2 consumption package:
//   - the exit-gate CLI compiles the real state -> W2 surface and passes on
//     synthetic sanitized fixtures, and returns the sentinel failure error
//     (non-zero exit in main) when a hard check fails;
//   - selfcard_atlas=false keeps the memory.entries surface free of W2 rows
//     (zero behavior change);
//   - selfcard_atlas=true emits the frozen surface, reuses it across same-day
//     minor state changes (publish count stays 1), and breaks the freeze on a
//     C1 correction event with the new value reaching the self card;
//   - the config resolver and the embedded manifest declare the switch default
//     off with the documented environment override.
//
// All fixtures are synthetic English placeholder data; no real names, hosts or
// paths appear.

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// w2CLIStateDir writes a synthetic two-slot core state into a fresh temp state
// directory and returns it. When withQual is false the slot entries carry no
// caliber qualifier, which makes WP-2.4 check 4 fail.
func w2CLIStateDir(t *testing.T, withQual bool) string {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	qual := "synthetic self-reported caliber"
	if !withQual {
		qual = ""
	}
	st.S.Entries = map[string]*entry.Entry{
		"e-name": {
			ID: "e-name", Facet: entry.Persona, Status: entry.Stable, Kind: entry.KindState,
			Text: "My name is Ada Lovelace", Target: "Ada Lovelace", Qual: qual,
			Flags: []string{"slot:identity.name"},
			Evidence: []entry.Evidence{{
				Who: entry.WhoSelf, Role: "user", Source: "chat", Ref: "r-name", Day: "2026-11-02",
				Ch: entry.ChannelTyped,
			}},
		},
		"e-birth": {
			ID: "e-birth", Facet: entry.Persona, Status: entry.Stable, Kind: entry.KindState,
			Text: "I was born in the year 1990", Target: "1990", Qual: "stated birth year anchor",
			Flags: []string{"slot:bio.birth_year"},
			Evidence: []entry.Evidence{{
				Who: entry.WhoSelf, Role: "user", Source: "chat", Ref: "r-birth", Day: "2026-11-02",
				Ch: entry.ChannelConfirm,
			}},
		},
	}
	if err := st.Save(); err != nil {
		t.Fatalf("store.Save: %v", err)
	}
	return dir
}

func w2CheckByName(rep *memsrc.ExitGateReport, id string) *memsrc.GateCheck {
	for i := range rep.Checks {
		if rep.Checks[i].ID == id {
			return &rep.Checks[i]
		}
	}
	return nil
}

func TestExitGateCLIHappyPath(t *testing.T) {
	dir := w2CLIStateDir(t, true)
	rep, err := runExitGate(dir, "en", "2026-12-05")
	if err != nil {
		t.Fatalf("runExitGate: %v", err)
	}
	if !rep.Pass {
		for _, c := range rep.Checks {
			if !c.Pass {
				t.Errorf("check %s failed: %s %v", c.ID, c.Message, c.Failures)
			}
		}
		t.Fatalf("gate report should pass on the clean synthetic fixture: %+v", rep)
	}
	if rep.SelfCardLineCount < 2 || rep.SelfCardLabelMissing != 0 {
		t.Fatalf("self-card metrics wrong: lines=%d missing=%d", rep.SelfCardLineCount, rep.SelfCardLabelMissing)
	}
	if rep.MapSlotValueLeaks != 0 {
		t.Fatalf("atlas leaks = %d, want 0", rep.MapSlotValueLeaks)
	}
	for _, id := range []string{"resident_bytes", "resident_rules", "atlas_slot_leaks", "selfcard_labels"} {
		c := w2CheckByName(rep, id)
		if c == nil || !c.Pass {
			t.Errorf("required check %s missing or failing: %+v", id, c)
		}
	}

	// The CLI entry point prints the JSON report and returns nil on pass.
	if err := exitGateCmd([]string{"-state", dir, "-lang", "en", "-today", "2026-12-05"}); err != nil {
		t.Fatalf("exitGateCmd happy path: %v", err)
	}
	// A direct state.json file path is accepted as well.
	if _, err := runExitGate(filepath.Join(dir, "state.json"), "en", "2026-12-05"); err != nil {
		t.Fatalf("runExitGate on state.json file: %v", err)
	}
}

func TestExitGateCLILabelFailureReturnsSentinel(t *testing.T) {
	dir := w2CLIStateDir(t, false)
	rep, err := runExitGate(dir, "en", "2026-12-05")
	if err != nil {
		t.Fatalf("runExitGate: %v", err)
	}
	// The name entry has an empty qualifier while the birth anchor keeps its
	// own qualifier, so exactly one self-card line is missing labels.
	if rep.Pass || rep.SelfCardLabelMissing != 1 {
		t.Fatalf("expected 1 missing-label line and overall fail, got pass=%v missing=%d", rep.Pass, rep.SelfCardLabelMissing)
	}
	c := w2CheckByName(rep, "selfcard_labels")
	if c == nil || c.Pass || c.Actual != 1 || len(c.Failures) == 0 {
		t.Fatalf("selfcard_labels check detail wrong: %+v", c)
	}
	err = exitGateCmd([]string{"-state", dir, "-lang", "en"})
	if !errors.Is(err, ErrExitGateFailed) {
		t.Fatalf("exitGateCmd failure error = %v, want ErrExitGateFailed", err)
	}
}

func TestSelfcardAtlasConfigResolverAndManifest(t *testing.T) {
	c := curate.Defaults()
	if c.SelfcardAtlas {
		t.Fatal("curate.Defaults must set selfcard_atlas=false")
	}
	if c.SelfcardAtlasOn() {
		t.Fatal("default resolver must be off")
	}
	t.Setenv(curate.SelfcardAtlasEnv, "true")
	if !c.SelfcardAtlasOn() {
		t.Fatal("ENKEEP_SELFCARD_ATLAS=true must enable")
	}
	t.Setenv(curate.SelfcardAtlasEnv, "0")
	c.SelfcardAtlas = true
	if c.SelfcardAtlasOn() {
		t.Fatal("env 0 must override a true saved setting")
	}
	t.Setenv(curate.SelfcardAtlasEnv, "unrecognized")
	if !c.SelfcardAtlasOn() {
		t.Fatal("unrecognized env value must be ignored and fall back to the saved setting")
	}

	// The embedded source manifest declares the boolean switch with default false.
	var authorMap map[string]any
	if err := json.Unmarshal(authorManifest, &authorMap); err != nil {
		t.Fatal(err)
	}
	cfg, ok := authorMap["configuration"].(map[string]any)
	if !ok {
		t.Fatal("authorManifest missing configuration object")
	}
	props, ok := cfg["properties"].(map[string]any)
	if !ok {
		t.Fatal("configuration missing properties")
	}
	sc, ok := props["selfcard_atlas"].(map[string]any)
	if !ok {
		t.Fatal("manifest configuration.properties.selfcard_atlas missing")
	}
	if sc["type"] != "boolean" || sc["default"] != false {
		t.Fatalf("selfcard_atlas manifest declaration wrong: %+v", sc)
	}
}

// w2MemoryPage calls the app's memory.entries handler and returns the result.
func w2MemoryPage(t *testing.T, a *app) memsrc.Result {
	t.Helper()
	raw := func(v any) json.RawMessage { b, _ := json.Marshal(v); return b }
	out, err := a.memory(t.Context(), "entries", raw(map[string]any{"contribution": memorySourceID, "limit": 500}))
	if err != nil {
		t.Fatalf("memory.entries: %v", err)
	}
	r, ok := out.(memsrc.Result)
	if !ok {
		t.Fatalf("memory.entries result type %T", out)
	}
	return r
}

func w2W2Texts(r memsrc.Result) map[string]string {
	out := map[string]string{}
	for _, e := range r.Entries {
		if strings.HasPrefix(e.ID, "w2:") {
			out[e.ID] = e.Text
		}
	}
	return out
}

func TestSelfcardAtlasOffHasNoW2Surface(t *testing.T) {
	t.Setenv(curate.SelfcardAtlasEnv, "")
	a, st := toolApp(t)
	if a.selfcardAtlasEnabled() {
		t.Fatal("selfcard_atlas must default to off in the test app")
	}
	st.S.Entries = map[string]*entry.Entry{
		"i-a": {ID: "i-a", Facet: entry.Interaction, Grain: entry.Class, Text: "report the conclusion first",
			Status: entry.Stable, Count: 2, Origin: entry.Behavior,
			Leverage: &entry.Leverage{Reach: entry.ReachCrossProject, Horizon: entry.HorizonLasting}},
	}
	a.c.Live = &curate.Live{}
	a.c.Publish()
	r := w2MemoryPage(t, a)
	for _, e := range r.Entries {
		if strings.HasPrefix(e.ID, "w2:") {
			t.Fatalf("W2 row %s served while selfcard_atlas is off", e.ID)
		}
	}
}

func TestSelfcardAtlasOnFreezeReuseAndCorrectionBreak(t *testing.T) {
	t.Setenv(curate.SelfcardAtlasEnv, "")
	a, st := toolApp(t)
	st.S.Entries = map[string]*entry.Entry{
		"e-name": {
			ID: "e-name", Facet: entry.Persona, Status: entry.Stable, Kind: entry.KindState,
			Text: "My name is Ada Lovelace", Target: "Ada Lovelace", Qual: "synthetic caliber",
			Flags: []string{"slot:identity.name"},
			Evidence: []entry.Evidence{{
				Who: entry.WhoSelf, Role: "user", Source: "chat", Ref: "r-name", Day: "2026-11-02",
				Ch: entry.ChannelTyped,
			}},
		},
		"e-birth": {
			ID: "e-birth", Facet: entry.Persona, Status: entry.Stable, Kind: entry.KindState,
			Text: "I was born in 1990", Target: "1990", Qual: "stated birth year anchor",
			Flags: []string{"slot:bio.birth_year"},
			Evidence: []entry.Evidence{{
				Who: entry.WhoSelf, Role: "user", Source: "chat", Ref: "r-birth", Day: "2026-11-02",
				Ch: entry.ChannelConfirm,
			}},
		},
	}
	a.c.Live = &curate.Live{}
	a.c.Publish()

	// Switch on and read: the W2 surface is published and persisted.
	a.c.Cfg.SelfcardAtlas = true
	r1 := w2MemoryPage(t, a)
	w21 := w2W2Texts(r1)
	nameLine, ok := w21["w2:selfcard:identity.name"]
	if !ok || !strings.Contains(nameLine, "Ada Lovelace") {
		t.Fatalf("first W2 page missing projected name line: %v", w21)
	}
	if !strings.Contains(w21["w2:selfcard:bio.birth_year"], "1990") {
		t.Fatalf("birth anchor line missing: %q", w21["w2:selfcard:bio.birth_year"])
	}
	ledger, err := memsrc.LoadFreezeLedger(st.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if ledger.PublishCount != 1 || ledger.FrozenDay != a.serviceAsOfDay() {
		t.Fatalf("initial freeze ledger wrong: %+v (day=%s)", ledger, a.serviceAsOfDay())
	}

	// A minor non-core entry fluctuates the state; the same-day freeze must
	// reuse the exact frozen W2 entries and not increment the publish count.
	st.S.Entries["i-minor"] = &entry.Entry{
		ID: "i-minor", Facet: entry.Interaction, Text: "lead every summary with the conclusion",
		Status: entry.Stable, Count: 2, Origin: entry.Behavior,
	}
	a.c.Publish()
	r2 := w2MemoryPage(t, a)
	w22 := w2W2Texts(r2)
	if len(w22) != len(w21) {
		t.Fatalf("frozen W2 row count changed: %d -> %d", len(w21), len(w22))
	}
	for id, text := range w21 {
		if w22[id] != text {
			t.Fatalf("frozen entry %s changed on same-day minor fluctuation:\nfirst=%q\nsecond=%q", id, text, w22[id])
		}
	}
	ledger2, err := memsrc.LoadFreezeLedger(st.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if ledger2.PublishCount != 1 {
		t.Fatalf("same-day reuse must not republish, count=%d", ledger2.PublishCount)
	}

	// A C1 correction event on the name slot breaks the freeze immediately and
	// the re-settled self card carries the new value. toolApp fixes the curator
	// clock at 2026-11-09 UTC, so serviceAsOfDay is 2026-11-08; the correction
	// must be dated on/before that as-of day or the time-slice filter treats it
	// as a future claim (master plan §4.2).
	ev := settle.CorrectionEvent{
		ID:       "ct-w2-test-1",
		At:       "2026-11-05T12:00:00Z",
		Type:     settle.CorrectionCorrect,
		Slot:     "self|identity.name",
		ValueFP:  settle.Fingerprint("self|identity.name", "Ada Lovelace"),
		NewValue: "Ada Lovelace-Khan",
		Ref:      settle.CorrectionRef{Source: "chat", Ref: "r-corr", Day: "2026-11-05"},
		By:       settle.CorrectionByUser,
	}
	if _, err := store.AppendCorrectionEvents(st.Dir, []settle.CorrectionEvent{ev}); err != nil {
		t.Fatalf("append correction: %v", err)
	}
	r3 := w2MemoryPage(t, a)
	w23 := w2W2Texts(r3)
	nameLine3 := w23["w2:selfcard:identity.name"]
	if !strings.Contains(nameLine3, "Ada Lovelace-Khan") {
		day := a.serviceAsOfDay()
		for _, in := range w2SlotInputsFromState(st.S, st.Dir, day) {
			if in.Spec.Slot == "identity.name" {
				t.Logf("identity.name decision: current=%+v dropped=%+v disputed=%+v",
					in.Decision.Current, in.Decision.Dropped, in.Decision.Disputed)
			}
		}
		ids := make([]string, 0, len(w23))
		for id := range w23 {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		t.Logf("r3 w2 ids (%d): %v; freeze day=%q corrSeq=%d", len(ids), ids, day, w2CoreCorrectionSeq(st.Dir))
		t.Fatalf("C1 correction did not reach the self card after freeze break: %q", nameLine3)
	}
	if strings.Contains(nameLine3, "Ada Lovelace (") {
		t.Fatalf("old name value still rendered as the slot value: %q", nameLine3)
	}
	ledger3, err := memsrc.LoadFreezeLedger(st.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if ledger3.PublishCount != 2 || ledger3.LastReason != memsrc.FreezeReasonCoreCorrection {
		t.Fatalf("correction break ledger wrong: count=%d reason=%q", ledger3.PublishCount, ledger3.LastReason)
	}
}

// TestW2SlotProjectionCorrectionReplay isolates the adapter -> pure settler ->
// self-card projection chain with a C1 correct event: the old value is
// tombstoned by its fingerprint and the event's new value becomes the confirmed
// current projected onto the self card.
func TestW2SlotProjectionCorrectionReplay(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.S.Entries = map[string]*entry.Entry{
		"e-name": {
			ID: "e-name", Facet: entry.Persona, Status: entry.Stable, Kind: entry.KindState,
			Text: "My name is Ada Lovelace", Target: "Ada Lovelace", Qual: "synthetic caliber",
			Flags: []string{"slot:identity.name"},
			Evidence: []entry.Evidence{{
				Who: entry.WhoSelf, Role: "user", Source: "chat", Ref: "r-name", Day: "2026-11-02",
				Ch: entry.ChannelTyped,
			}},
		},
	}
	ev := settle.CorrectionEvent{
		ID:       "ct-w2-isolated-1",
		At:       "2026-12-05T12:00:00Z",
		Type:     settle.CorrectionCorrect,
		Slot:     "self|identity.name",
		ValueFP:  settle.Fingerprint("self|identity.name", "Ada Lovelace"),
		NewValue: "Ada Lovelace-Khan",
		Ref:      settle.CorrectionRef{Source: "chat", Ref: "r-corr", Day: "2026-12-04"},
		By:       settle.CorrectionByUser,
	}
	if _, err := store.AppendCorrectionEvents(dir, []settle.CorrectionEvent{ev}); err != nil {
		t.Fatal(err)
	}

	inputs := w2SlotInputsFromState(st.S, dir, "2026-12-05")
	var nameIn memsrc.SelfCardSlotInput
	found := false
	for _, in := range inputs {
		if in.Spec.Slot == "identity.name" {
			nameIn = in
			found = true
		}
	}
	if !found {
		t.Fatal("identity.name input missing from the core slot projection")
	}
	if len(nameIn.Decision.Current) != 1 {
		t.Fatalf("expected exactly one current after correction, got %+v (dropped=%+v)",
			nameIn.Decision.Current, nameIn.Decision.Dropped)
	}
	if got := nameIn.Decision.Current[0].Value; got != "Ada Lovelace-Khan" {
		t.Fatalf("corrected current value = %q, want Ada Lovelace-Khan", got)
	}
	if !nameIn.Decision.Current[0].Confirmed {
		t.Fatal("C1 correction current must be confirmed")
	}
	card := memsrc.BuildSelfCard(inputs, "en")
	var line string
	for _, l := range card.Lines {
		if l.Slot == "identity.name" {
			line = l.Text
		}
	}
	if !strings.Contains(line, "Ada Lovelace-Khan") {
		t.Fatalf("self-card line missing corrected value: %q (dropped=%v)", line, card.DroppedSlots)
	}
}
