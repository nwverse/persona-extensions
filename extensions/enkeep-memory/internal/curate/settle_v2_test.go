package curate

// WP-1.4 wiring tests: the settle_v2 three-state switch, the entry->settle
// bridge and slot inference, shadow read-only comparison, on-mode application
// with W0 seed retirement, I-5 tombstone replay, the fact fast-cue expansion
// and the fast correction-event derivation. All fixtures are synthetic and
// offline; no model calls except the stub fast-path trigger test.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/kbsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/stub"
)

func wp14Run() *store.Run {
	return &store.Run{ID: "wp14-test-run", Kind: "daily", Period: "2026-12-05", Counts: map[string]int{}}
}

func wp14Evidence(source, ref, day string, n int, who, role string, extra func(*entry.Evidence)) entry.Evidence {
	ev := entry.Evidence{Source: source, Ref: ref, Day: day, N: n, Who: who, Role: role}
	if extra != nil {
		extra(&ev)
	}
	return ev
}

func wp14LevelEntry(id, value string, status entry.Status, kind entry.EntryKind, evs ...entry.Evidence) *entry.Entry {
	return &entry.Entry{
		ID: id, Facet: entry.Persona, Grain: entry.Action, Type: "career.level",
		Text:    "合成槽位条目 " + id + " 值 " + value,
		Subject: "self", Predicate: "career.level", Target: value,
		Kind: kind, Status: status, First: "2026-12-01", Last: "2026-12-04",
		Evidence: evs,
	}
}

// --- configuration ---------------------------------------------------------

func TestWP14SettleV2ModeResolution(t *testing.T) {
	if got := NormalizeSettleV2(""); got != SettleV2Off {
		t.Fatalf("empty normalize = %q want off", got)
	}
	if got := NormalizeSettleV2("SHADOW"); got != SettleV2Shadow {
		t.Fatalf("uppercase shadow = %q", got)
	}
	if got := NormalizeSettleV2("on"); got != SettleV2On {
		t.Fatalf("on = %q", got)
	}
	if got := NormalizeSettleV2("bogus"); got != SettleV2Off {
		t.Fatalf("unknown must fall back to off, got %q", got)
	}

	cfg := Defaults()
	if cfg.SettleV2 != SettleV2Off || cfg.SettleV2Mode() != SettleV2Off || cfg.SettleV2Active() {
		t.Fatalf("defaults must be off/inactive: field=%q mode=%q active=%v", cfg.SettleV2, cfg.SettleV2Mode(), cfg.SettleV2Active())
	}
	cfg.SettleV2 = SettleV2Shadow
	if cfg.SettleV2Mode() != SettleV2Shadow || !cfg.SettleV2Active() {
		t.Fatalf("shadow resolution wrong: %q active=%v", cfg.SettleV2Mode(), cfg.SettleV2Active())
	}

	// Environment override wins over the saved setting, including unknown -> off.
	t.Setenv(SettleV2Env, "on")
	if cfg.SettleV2Mode() != SettleV2On {
		t.Fatalf("env override = %q want on", cfg.SettleV2Mode())
	}
	t.Setenv(SettleV2Env, "weird")
	if cfg.SettleV2Mode() != SettleV2Off {
		t.Fatalf("unknown env must normalize to off, got %q", cfg.SettleV2Mode())
	}

	// ParseConfig carries the manifest setting end to end.
	parsed, err := ParseConfig([]byte(`{"settle_v2":"shadow"}`))
	if err != nil {
		t.Fatal(err)
	}
	if parsed.SettleV2 != SettleV2Shadow {
		t.Fatalf("ParseConfig settle_v2 = %q", parsed.SettleV2)
	}
}

// --- slot inference ---------------------------------------------------------

func TestWP14ResolveEntrySlot(t *testing.T) {
	// Structured subject+predicate is the contract key.
	e := wp14LevelEntry("e-struct", "P7", entry.Candidate, entry.KindState,
		wp14Evidence(entry.SrcChat, "chats/synth", "2026-12-04", 1, entry.WhoSelf, "user", nil))
	res, ok := ResolveEntrySlot(e)
	if !ok || res.Slot != "self|career.level" || !res.Core || res.Value != "P7" {
		t.Fatalf("structured resolution wrong: ok=%v res=%+v", ok, res)
	}
	if res.Spec.Slot != "career.level" || res.Spec.Cardinality != settle.CardinalitySingle {
		t.Fatalf("core spec wrong: %+v", res.Spec)
	}

	// A typed non-self namespace stays isolated (G12).
	other := wp14LevelEntry("e-other", "P9", entry.Candidate, entry.KindState)
	other.Subject = "person:synth-person"
	res2, ok := ResolveEntrySlot(other)
	if !ok || res2.Slot != "person:synth-person|career.level" || res2.Core {
		t.Fatalf("namespace isolation wrong: ok=%v res=%+v", ok, res2)
	}

	// Explicit slot flag wins and accepts a bare core name.
	flagged := &entry.Entry{ID: "e-flag", Facet: entry.Persona, Text: "x", Flags: []string{"slot:career.team"},
		Target: "合成团队"}
	res3, ok := ResolveEntrySlot(flagged)
	if !ok || res3.Slot != "self|career.team" || !res3.Core || res3.Value != "合成团队" {
		t.Fatalf("slot flag resolution wrong: ok=%v res=%+v", ok, res3)
	}

	// Text/type alias fallback maps a W0-style text-only seed to the core slot.
	w0 := &entry.Entry{
		ID: "e-w0-text", Facet: entry.Persona, Grain: entry.Class, Status: entry.Stable,
		Origin: entry.Seed, TrustLevel: entry.SeedTrustUserConfirmed,
		Type: "fact", Text: "合成 W0 过渡条目：本人职级按公司口径为 P7",
		Flags: []string{"seed:enkeep/w0", "portrait_dim:identity_stage"},
		Seed:  &entry.SeedInfo{ID: "w0", Kind: "fact"},
	}
	res4, ok := ResolveEntrySlot(w0)
	if !ok || res4.Slot != "self|career.level" || !res4.Core {
		t.Fatalf("W0 alias resolution wrong: ok=%v res=%+v", ok, res4)
	}

	// A work-method facet with coincidental vocabulary is not pulled into self slots.
	tools := &entry.Entry{ID: "e-tools", Facet: entry.Tools, Text: "合成：编程语言的排序实现", Type: "tooling"}
	if _, ok := ResolveEntrySlot(tools); ok {
		t.Fatal("Tools-facet coincidental vocabulary must not resolve a self core slot")
	}

	// No signal at all -> not slot-bearing (stays on the legacy channel).
	plain := &entry.Entry{ID: "e-plain", Facet: entry.Interaction, Text: "合成一条普通协作规矩"}
	if _, ok := ResolveEntrySlot(plain); ok {
		t.Fatal("plain entry without slot signal must not resolve")
	}
}

func TestWP14CorrectionEventForVerdictKeysMatch(t *testing.T) {
	e := wp14LevelEntry("e-mark", "P6", entry.Stable, "",
		wp14Evidence(entry.SrcChat, "chats/synth-mark", "2026-11-01", 3, entry.WhoSelf, "user",
			func(ev *entry.Evidence) { ev.Quote = "合成原话：我的职级是 P6" }))
	at := "2026-12-05T09:00:00Z"
	tomb, ok := CorrectionEventForVerdict(e, ActWrong, at, settle.CorrectionByTool)
	if !ok {
		t.Fatal("tombstone builder failed")
	}
	if tomb.Type != settle.CorrectionTombstone || tomb.By != settle.CorrectionByTool || tomb.At != at {
		t.Fatalf("tombstone header wrong: %+v", tomb)
	}
	if tomb.Slot != "self|career.level" || tomb.ValueFP != settle.Fingerprint("self|career.level", "P6") {
		t.Fatalf("tombstone keys wrong: slot=%s fp=%s", tomb.Slot, tomb.ValueFP)
	}
	if tomb.Ref.Ref != "chats/synth-mark" || tomb.Ref.Day != "2026-11-01" || tomb.Ref.N != 3 {
		t.Fatalf("tombstone coord wrong: %+v", tomb.Ref)
	}
	if tomb.Quote == "" || len([]rune(tomb.Quote)) > settle.MaxCorrectionQuoteRunes {
		t.Fatalf("tombstone quote wrong: %q", tomb.Quote)
	}
	// Untombstone must carry the identical double keys.
	un, ok := CorrectionEventForVerdict(e, ActRight, at, settle.CorrectionByTool)
	if !ok || un.Type != settle.CorrectionUntombstone {
		t.Fatalf("untombstone builder failed: ok=%v ev=%+v", ok, un)
	}
	if un.ValueFP != tomb.ValueFP || un.Ref != tomb.Ref {
		t.Fatalf("untombstone keys must match tombstone: un=%+v tomb=%+v", un, tomb)
	}
	// Non-slot entry yields nothing.
	plain := &entry.Entry{ID: "e-plain", Facet: entry.Interaction, Text: "合成普通规矩",
		Evidence: []entry.Evidence{{Ref: "chats/x", Day: "2026-12-01"}}}
	if _, ok := CorrectionEventForVerdict(plain, ActWrong, at, settle.CorrectionByTool); ok {
		t.Fatal("non-slot entry must not produce a correction event")
	}
}

// --- off mode: total no-op --------------------------------------------------

func TestWP14OffIsNoop(t *testing.T) {
	c, _ := newCurator(t, nil, "review")
	c.Cfg.SettleV2 = SettleV2Off
	e := wp14LevelEntry("e-off", "P6", entry.Stable, "",
		wp14Evidence(entry.SrcChat, "chats/synth-off", "2026-11-01", 1, entry.WhoSelf, "user", nil))
	c.St.PutNewEntry(e)
	run := wp14Run()
	rep, err := c.RunSettleV2("2026-12-05", run)
	if err != nil || rep != nil {
		t.Fatalf("off must return nil report: rep=%v err=%v", rep, err)
	}
	if _, err := os.Stat(filepath.Join(c.St.Dir, SettleShadowSummaryFile)); !os.IsNotExist(err) {
		t.Fatalf("off mode must not write the shadow summary, stat err=%v", err)
	}
	if got := c.St.S.Entries[e.ID]; got.Status != entry.Stable || got.ValidTo != "" {
		t.Fatalf("off mode mutated the entry: status=%s validTo=%q", got.Status, got.ValidTo)
	}
	if len(run.Counts) != 0 {
		t.Fatalf("off mode must add no telemetry, counts=%v", run.Counts)
	}
}

// --- shadow mode: read-only full comparison --------------------------------

func TestWP14ShadowReportReadOnlyAndComplete(t *testing.T) {
	c, _ := newCurator(t, nil, "review")
	c.Cfg.SettleV2 = SettleV2Shadow

	old := wp14LevelEntry("e-wp14-old", "P6", entry.Stable, "",
		wp14Evidence(entry.SrcChat, "chats/synth-old", "2026-10-01", 1, entry.WhoSelf, "user", nil))
	newv := wp14LevelEntry("e-wp14-new", "P7", entry.Candidate, entry.KindState,
		wp14Evidence(entry.SrcChat, "chats/synth-new", "2026-12-04", 2, entry.WhoSelf, "user",
			func(ev *entry.Evidence) { ev.Chg = true }))
	asr := wp14LevelEntry("e-wp14-asr", "P8", entry.Candidate, entry.KindState,
		wp14Evidence(entry.SrcRecording, "recordings/synth-rec", "2026-12-05", 1, entry.WhoSelf, "user", nil))
	for _, e := range []*entry.Entry{old, newv, asr} {
		c.St.PutNewEntry(e)
	}
	run := wp14Run()
	rep, err := c.RunSettleV2("2026-12-05", run)
	if err != nil {
		t.Fatal(err)
	}
	if rep == nil || rep.Mode != SettleV2Shadow || len(rep.Slots) != 1 {
		t.Fatalf("report wrong: %+v", rep)
	}
	sr := rep.Slots[0]
	if sr.Slot != "self|career.level" || !sr.Core || sr.Records != 3 {
		t.Fatalf("slot report header wrong: %+v", sr)
	}
	if sr.OldCurrent == nil || sr.OldCurrent.EntryID != old.ID || sr.OldCurrent.Value != "P6" {
		t.Fatalf("OldCurrent wrong: %+v", sr.OldCurrent)
	}
	if !sr.Flipped || sr.Filled {
		t.Fatalf("expected flipped not filled: flipped=%v filled=%v", sr.Flipped, sr.Filled)
	}
	if len(sr.NewCurrent) != 1 || sr.NewCurrent[0].Value != "P7" || sr.NewCurrent[0].RecordID != newv.ID {
		t.Fatalf("NewCurrent wrong: %+v", sr.NewCurrent)
	}
	if len(sr.Closed) != 1 || sr.Closed[0].ID != old.ID || sr.Closed[0].ValidTo != "2026-12-04" {
		t.Fatalf("Closed wrong: %+v", sr.Closed)
	}
	if len(sr.Disputed) != 1 || sr.Disputed[0].Value != "P8" || sr.Disputed[0].Reason != "lower_channel" {
		t.Fatalf("Disputed list wrong: %+v", sr.Disputed)
	}
	if rep.Totals.Flips != 1 || rep.Totals.Disputed != 1 || rep.Totals.Closed != 1 || rep.Totals.Dropped != 0 {
		t.Fatalf("totals wrong: %+v", rep.Totals)
	}
	// Telemetry through run.Counts.
	for k, want := range map[string]int{
		"settle_v2_mode_shadow": 1, "settle_v2_slots": 1, "settle_v2_core_slots": 1,
		"settle_v2_records": 3, "settle_v2_flips": 1, "settle_v2_disputed": 1, "settle_v2_closed": 1,
	} {
		if run.Counts[k] != want {
			t.Errorf("run.Counts[%q] = %d want %d (all=%v)", k, run.Counts[k], want, run.Counts)
		}
	}
	// Shadow must NOT mutate any production entry.
	if got := c.St.S.Entries[old.ID]; got.ValidTo != "" || got.Status != entry.Stable {
		t.Fatalf("shadow mutated old entry: validTo=%q status=%s", got.ValidTo, got.Status)
	}
	if got := c.St.S.Entries[newv.ID]; got.Status != entry.Candidate {
		t.Fatalf("shadow mutated new entry status: %s", got.Status)
	}
	// Sanitized summary exists, carries fingerprints but no quotes/coordinates/text.
	summaryPath := filepath.Join(c.St.Dir, SettleShadowSummaryFile)
	b, err := os.ReadFile(summaryPath)
	if err != nil {
		t.Fatalf("shadow summary not written: %v", err)
	}
	s := string(b)
	if !strings.Contains(s, "self|career.level") || !strings.Contains(s, settle.Fingerprint("self|career.level", "P6")) {
		t.Fatal("summary must contain slot and old value fingerprint")
	}
	for _, banned := range []string{"合成", "chats/synth-old", "chats/synth-new", "recordings/synth-rec", "Quote"} {
		if strings.Contains(s, banned) {
			t.Fatalf("sanitized summary leaks %q: %s", banned, s)
		}
	}
	var file shadowSummaryFile
	if err := json.Unmarshal(b, &file); err != nil {
		t.Fatalf("summary not JSON: %v", err)
	}
	if len(file.Slots) != 1 || len(file.Slots[0].Disputed) != 1 || len(file.Slots[0].ClosedIDs) != 1 {
		t.Fatalf("summary projection wrong: %+v", file.Slots)
	}
}

// --- on mode: adjudication + closures + W0 retirement ----------------------

func TestWP14OnAppliesDecisionAndRetiresW0Seed(t *testing.T) {
	c, _ := newCurator(t, nil, "review")
	c.Cfg.SettleV2 = SettleV2On

	w0 := &entry.Entry{
		ID: "e-wp14-w0-seed", Facet: entry.Persona, Grain: entry.Class, Status: entry.Stable,
		Origin: entry.Seed, TrustLevel: entry.SeedTrustUserConfirmed, MemoryClass: entry.ClassCoreProfile,
		Type: "fact", Text: "合成 W0 过渡职级条目", Subject: "self", Predicate: "career.level", Target: "P7",
		First: "2026-12-01", Last: "2026-12-01",
		Flags: []string{"seed:enkeep/w0-career", "portrait_dim:identity_stage"},
		Seed:  &entry.SeedInfo{Source: "enkeep", ID: "w0-career", Kind: "fact", Confirmed: "2026-12-01", Expiring: "role"},
		Evidence: []entry.Evidence{wp14Evidence("seed", "seed/enkeep/w0-career", "2026-12-01", 0, entry.WhoSelf, "user",
			func(ev *entry.Evidence) { ev.Authority = entry.AuthUserConfirmedSeed; ev.Quote = "合成 W0 原话" })},
		Verdicts: []entry.Verdict{{Mark: "right", At: "2026-12-01T00:00:00Z", By: "user"}},
	}
	reg := wp14LevelEntry("e-wp14-reg", "P7", entry.Candidate, entry.KindState,
		wp14Evidence(entry.SrcChat, "chats/synth-reg", "2026-12-02", 1, entry.WhoSelf, "user",
			func(ev *entry.Evidence) { ev.Chg = true }))
	reg.Vt = &entry.ValidTime{F: "2026-12-02", P: entry.VTPrecDay, B: entry.VTBasisStated}
	oldWrong := wp14LevelEntry("e-wp14-old-wrong", "P6", entry.Stable, "",
		wp14Evidence(entry.SrcChat, "chats/synth-oldwrong", "2026-10-01", 1, entry.WhoSelf, "user", nil))
	for _, e := range []*entry.Entry{w0, reg, oldWrong} {
		c.St.PutNewEntry(e)
	}
	run := wp14Run()
	rep, err := c.RunSettleV2("2026-12-05", run)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Mode != SettleV2On || rep.Totals.Closed != 1 {
		t.Fatalf("on report wrong: %+v", rep.Totals)
	}
	sr := rep.Slots[0]
	if len(sr.NewCurrent) != 1 || sr.NewCurrent[0].Value != "P7" {
		t.Fatalf("on slot current wrong: %+v", sr.NewCurrent)
	}
	if len(sr.Closed) != 1 || sr.Closed[0].ID != oldWrong.ID || sr.Closed[0].ValidTo != "2026-12-01" {
		t.Fatalf("on slot closure wrong: %+v", sr.Closed)
	}

	// The old wrong P6 interval is closed and the entry retired via COW/event path.
	gotOld := c.St.S.Entries[oldWrong.ID]
	if gotOld.ValidTo != "2026-12-01" || gotOld.Status != entry.Retired {
		t.Fatalf("old wrong entry not closed/retired: validTo=%q status=%s", gotOld.ValidTo, gotOld.Status)
	}
	// The regular P7 statement is promoted to stable as the adjudicated current.
	gotReg := c.St.S.Entries[reg.ID]
	if gotReg.Status != entry.Stable {
		t.Fatalf("regular current entry status = %s want stable", gotReg.Status)
	}
	// The W0 transition seed is retired at the as-of day but kept (I-4).
	gotW0 := c.St.S.Entries[w0.ID]
	if gotW0 == nil {
		t.Fatal("W0 seed must be retained, not deleted")
	}
	if gotW0.ValidTo != "2026-12-05" || gotW0.Status != entry.Retired {
		t.Fatalf("W0 seed not retired at as-of: validTo=%q status=%s", gotW0.ValidTo, gotW0.Status)
	}
	if !slices.Contains(gotW0.Flags, flagSettleV2W0Retired) {
		t.Fatalf("W0 seed missing retirement flag: %v", gotW0.Flags)
	}
	if run.Counts["settle_v2_w0_seed_retired"] != 1 || run.Counts["settle_v2_applied_closed"] != 1 {
		t.Fatalf("on telemetry wrong: w0=%d closed=%d counts=%v",
			run.Counts["settle_v2_w0_seed_retired"], run.Counts["settle_v2_applied_closed"], run.Counts)
	}

	// Persistence round-trip: Save + reopen keeps the closures and statuses.
	if err := c.St.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}
	reopened, err := store.Open(c.St.Dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if re := reopened.S.Entries[w0.ID]; re == nil || re.Status != entry.Retired || re.ValidTo != "2026-12-05" {
		t.Fatalf("W0 retirement did not persist: %+v", re)
	}
	if re := reopened.S.Entries[oldWrong.ID]; re == nil || re.Status != entry.Retired || re.ValidTo != "2026-12-01" {
		t.Fatalf("old closure did not persist: %+v", re)
	}
}

// W0 seeds stay when no regular record supports the slot (recovery failed -> retain).
func TestWP14OnRetainsW0SeedWithoutRegularEvidence(t *testing.T) {
	c, _ := newCurator(t, nil, "review")
	c.Cfg.SettleV2 = SettleV2On
	w0 := &entry.Entry{
		ID: "e-wp14-w0-alone", Facet: entry.Persona, Grain: entry.Class, Status: entry.Stable,
		Origin: entry.Seed, TrustLevel: entry.SeedTrustUserConfirmed,
		Subject: "self", Predicate: "career.level", Target: "P7",
		Seed: &entry.SeedInfo{ID: "w0-alone", Kind: "fact"},
		Evidence: []entry.Evidence{wp14Evidence("seed", "seed/enkeep/w0-alone", "2026-12-01", 0, entry.WhoSelf, "user",
			func(ev *entry.Evidence) { ev.Authority = entry.AuthUserConfirmedSeed })},
	}
	c.St.PutNewEntry(w0)
	run := wp14Run()
	if _, err := c.RunSettleV2("2026-12-05", run); err != nil {
		t.Fatal(err)
	}
	got := c.St.S.Entries[w0.ID]
	if got.Status == entry.Retired || got.ValidTo != "" {
		t.Fatalf("W0 seed without regular support must be retained: status=%s validTo=%q", got.Status, got.ValidTo)
	}
	if run.Counts["settle_v2_w0_seed_retired"] != 0 {
		t.Fatalf("no W0 retirement expected, counts=%v", run.Counts)
	}
}

// User-pinned entries are never auto-closed by the v2 applier.
func TestWP14OnSkipsUserOwnedClosure(t *testing.T) {
	c, _ := newCurator(t, nil, "review")
	c.Cfg.SettleV2 = SettleV2On
	pinned := wp14LevelEntry("e-pinned", "P6", entry.Stable, "",
		wp14Evidence(entry.SrcChat, "chats/synth-pinned", "2026-10-01", 1, entry.WhoSelf, "user", nil))
	pinned.Pinned = true
	challenger := wp14LevelEntry("e-challenger", "P7", entry.Candidate, entry.KindState,
		wp14Evidence(entry.SrcChat, "chats/synth-challenger", "2026-12-04", 1, entry.WhoSelf, "user",
			func(ev *entry.Evidence) { ev.Chg = true }))
	for _, e := range []*entry.Entry{pinned, challenger} {
		c.St.PutNewEntry(e)
	}
	run := wp14Run()
	if _, err := c.RunSettleV2("2026-12-05", run); err != nil {
		t.Fatal(err)
	}
	if got := c.St.S.Entries[pinned.ID]; got.ValidTo != "" || got.Status != entry.Stable {
		t.Fatalf("pinned entry must not be auto-closed: %+v", got)
	}
	if run.Counts["settle_v2_closure_skipped_user_owned"] < 1 {
		t.Fatalf("expected user-owned skip telemetry, counts=%v", run.Counts)
	}
}

// --- I-5 tombstone replay through the bridge -------------------------------

func TestWP14ShadowTombstoneDropsReplayedValue(t *testing.T) {
	c, _ := newCurator(t, nil, "review")
	c.Cfg.SettleV2 = SettleV2Shadow
	tomb := settle.CorrectionEvent{
		ID: "ct-wp14-tomb", At: "2026-12-05T08:00:00Z", Type: settle.CorrectionTombstone,
		Slot: "self|career.level", ValueFP: settle.Fingerprint("self|career.level", "P6"),
		Ref: settle.CorrectionRef{Source: "S1", Ref: "chats/synth-wrong-line", Day: "2026-10-01", N: 3},
		By:  settle.CorrectionByTool,
	}
	if err := store.AppendCorrection(c.St.Dir, tomb); err != nil {
		t.Fatal(err)
	}
	wrong := wp14LevelEntry("e-wp14-wrong-line", "P6", entry.Stable, "",
		wp14Evidence(entry.SrcChat, "chats/synth-wrong-line", "2026-10-01", 3, entry.WhoSelf, "user", nil))
	// Replayed old value under a new wording/coordinate (the G5/I-5 resurrection case).
	replay := wp14LevelEntry("e-wp14-replay", "P6", entry.Candidate, entry.KindState,
		wp14Evidence(entry.SrcChat, "chats/synth-replay-day2", "2026-12-05", 9, entry.WhoSelf, "user", nil))
	for _, e := range []*entry.Entry{wrong, replay} {
		c.St.PutNewEntry(e)
	}
	rep, err := c.RunSettleV2("2026-12-05", wp14Run())
	if err != nil {
		t.Fatal(err)
	}
	sr := rep.Slots[0]
	droppedIDs := map[string]settle.DropReason{}
	for _, d := range sr.Dropped {
		droppedIDs[d.ID] = d.Reason
	}
	if reason, ok := droppedIDs[replay.ID]; !ok || reason != settle.DropTombstone {
		t.Fatalf("replayed old value must be dropped as tombstone: %+v", sr.Dropped)
	}
	if reason, ok := droppedIDs[wrong.ID]; !ok || reason != settle.DropTombstone {
		t.Fatalf("original wrong line must be dropped as tombstone: %+v", sr.Dropped)
	}
	// The tombstoned records also produce closures at the correction day.
	closedIDs := map[string]string{}
	for _, cl := range sr.Closed {
		closedIDs[cl.ID] = cl.ValidTo
	}
	if closedIDs[replay.ID] != "2026-12-05" && closedIDs[wrong.ID] != "2026-10-01" {
		t.Fatalf("tombstone closures wrong: %+v", sr.Closed)
	}
}

// --- fast fact cue ----------------------------------------------------------

func TestWP14MatchesFastFactCue(t *testing.T) {
	yes := []string{
		"我职级不是 P6，现在是 P7",
		"我的职级改成 P8 了",
		"我最近搬到成都了",
		"我现在在上海工作",
		"我的岗位调整为资深工程师",
		"My career level is now P8",
		"She said my city changed to Beijing", // English alt needs slot noun + phrase; "city changed to"
	}
	for _, line := range yes {
		if !MatchesFastFactCue(line) {
			t.Errorf("fact cue should match %q", line)
		}
	}
	no := []string{
		"把磁盘清理一下",
		"我说过了，直接做，别再问我", // rule correction cue, not a fact-slot cue
		"今天天气不错，我们开个会吧",
		"请帮我写一个排序函数",
		"这个报错怎么修",
		"记得以后一律用中文回复",
	}
	for _, line := range no {
		if MatchesFastFactCue(line) {
			t.Errorf("fact cue must not match %q", line)
		}
	}
	// The rule cue and the fact cue are independent classifiers.
	if matched, _ := MatchesFastCue("我职级不是 P6，现在是 P7", true, true); matched {
		t.Fatal("the fact line is not a legacy base/expanded cue by construction")
	}
}

func TestWP14FastFactCorrectionEvents(t *testing.T) {
	base := &store.State{Entries: map[string]*entry.Entry{}}
	baseOld := wp14LevelEntry("e-base-level", "P6", entry.Stable, "",
		wp14Evidence(entry.SrcChat, "chats/synth-base", "2026-11-01", 1, entry.WhoSelf, "user", nil))
	base.Entries[baseOld.ID] = baseOld

	staged := &store.State{Entries: map[string]*entry.Entry{}}
	newE := wp14LevelEntry("e-fast-new-level", "P7", entry.Candidate, entry.KindState,
		wp14Evidence(entry.SrcChat, "chats/synth-fast-new", "2026-12-04", 2, entry.WhoSelf, "user",
			func(ev *entry.Evidence) { ev.Chg = true; ev.Quote = "合成：我现在是 P7" }))
	staged.Entries[newE.ID] = newE

	evs := FastFactCorrectionEvents(base, staged, "2026-12-05T08:00:00Z")
	if len(evs) != 1 {
		t.Fatalf("want 1 correction event, got %d: %+v", len(evs), evs)
	}
	ev := evs[0]
	if ev.Type != settle.CorrectionCorrect || ev.By != settle.CorrectionByUser {
		t.Fatalf("event type/by wrong: %+v", ev)
	}
	if ev.Slot != "self|career.level" || ev.NewValue != "P7" {
		t.Fatalf("event slot/new value wrong: %+v", ev)
	}
	if ev.ValueFP != settle.Fingerprint("self|career.level", "P6") {
		t.Fatalf("old value fp wrong: %s", ev.ValueFP)
	}
	if ev.Ref.Ref != "chats/synth-fast-new" || ev.Ref.Day != "2026-12-04" || ev.Ref.N != 2 {
		t.Fatalf("event ref wrong: %+v", ev.Ref)
	}
	if !strings.Contains(ev.Quote, "P7") {
		t.Fatalf("event quote should carry the short quote: %q", ev.Quote)
	}
	if reason := settle.ValidateCorrection(ev); reason != "" {
		t.Fatalf("generated event invalid: %s", reason)
	}

	// Same value -> no correction.
	same := &store.State{Entries: map[string]*entry.Entry{
		"e-same": wp14LevelEntry("e-same", "P6", entry.Candidate, entry.KindState,
			wp14Evidence(entry.SrcChat, "chats/synth-same", "2026-12-04", 1, entry.WhoSelf, "user", nil)),
	}}
	if got := FastFactCorrectionEvents(base, same, "2026-12-05T08:00:00Z"); len(got) != 0 {
		t.Fatalf("same value must not emit corrections: %+v", got)
	}

	// Off-table slot -> not considered by the core-slot fast detector.
	offTable := &store.State{Entries: map[string]*entry.Entry{}}
	ot := wp14LevelEntry("e-offtable", "X", entry.Candidate, entry.KindState,
		wp14Evidence(entry.SrcChat, "chats/synth-ot", "2026-12-04", 1, entry.WhoSelf, "user", nil))
	ot.Predicate = "custom.attr"
	offTable.Entries[ot.ID] = ot
	if got := FastFactCorrectionEvents(base, offTable, "2026-12-05T08:00:00Z"); len(got) != 0 {
		t.Fatalf("off-table slot must not emit core correction events: %+v", got)
	}

	// No base incumbent (empty slot fill) -> no tombstone/correct event here.
	emptyBase := &store.State{Entries: map[string]*entry.Entry{}}
	if got := FastFactCorrectionEvents(emptyBase, staged, "2026-12-05T08:00:00Z"); len(got) != 0 {
		t.Fatalf("empty base slot must not emit correction: %+v", got)
	}
}

// RunFast integration: the fact-cue line admits the unit only when settle_v2
// is active; in off mode the same line is invisible to the fast trigger.
func TestWP14RunFastFactCueGatedByMode(t *testing.T) {
	build := func(t *testing.T, mode string) (*Curator, *store.Store, *stub.Model) {
		t.Helper()
		dir := t.TempDir()
		if err := os.CopyFS(dir, os.DirFS("../../testdata/sample")); err != nil {
			t.Fatal(err)
		}
		conv := filepath.Join(dir, "chats", "persona-1")
		if err := os.MkdirAll(filepath.Join(conv, "messages"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(conv, "meta.json"),
			[]byte(`{"source":"persona","kind":"assistant","name":"助手","id":"persona-1"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		day := filepath.Join(conv, "messages", "2026-11-09.md")
		content := "# 2026-11-09\n\n" +
			"- 09:00 我: 把磁盘清理一下\n" +
			"- 09:01 助手: 要开始吗？\n" +
			"- 09:02 我: 我职级不是 P6，现在是 P7\n"
		if err := os.WriteFile(day, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		fx, err := kbsrc.LoadFixture(dir)
		if err != nil {
			t.Fatal(err)
		}
		st, err := store.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		m := &stub.Model{}
		now := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
		c := &Curator{Src: fx, Model: m, St: st, Cfg: Defaults(), Loc: time.UTC, Now: func() time.Time { return now }}
		c.Cfg.SettleV2 = mode
		return c, st, m
	}

	// off: the fact line is not a legacy cue and the fact expansion is disabled.
	cOff, _, mOff := build(t, SettleV2Off)
	nOff, err := cOff.RunFast(context.Background())
	if err != nil {
		t.Fatalf("off RunFast: %v", err)
	}
	if nOff != 0 || mOff.Calls["daily"] != 0 {
		t.Fatalf("off mode must not trigger fast digestion for the fact line: n=%d calls=%v", nOff, mOff.Calls)
	}

	// shadow: the fact cue admits the unit and the model digest runs.
	cShadow, stShadow, mShadow := build(t, SettleV2Shadow)
	nShadow, err := cShadow.RunFast(context.Background())
	if err != nil {
		t.Fatalf("shadow RunFast: %v", err)
	}
	if nShadow < 1 || mShadow.Calls["daily"] == 0 {
		t.Fatalf("shadow mode should digest the fact-cue unit: n=%d calls=%v", nShadow, mShadow.Calls)
	}
	seen, _ := stShadow.FastSeenOverlay()
	if seen["chats/persona-1@2026-11-09"] < 3 {
		t.Fatalf("fact unit cursor not advanced: %v", seen)
	}
}
