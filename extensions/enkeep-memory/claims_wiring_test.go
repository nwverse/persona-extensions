package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/overview"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/portrait"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func buildAppClaims(t *testing.T, e *entry.Entry, key entry.ClaimKey, rows []entry.ClaimCoord) *entry.Claims {
	t.Helper()
	c := entry.NewClaims()
	day := "2026-12-01"
	unit := "chats/synth-app-" + e.ID
	if len(e.Evidence) > 0 {
		if e.Evidence[0].Day != "" {
			day = e.Evidence[0].Day
		}
		if e.Evidence[0].Ref != "" {
			unit = e.Evidence[0].Ref
		}
	}
	obs, err := entry.NewClaimObs(key, "", "", unit, day, false, rows)
	if err != nil {
		t.Fatalf("NewClaimObs(%s): %v", e.ID, err)
	}
	if err := c.Apply(obs); err != nil {
		t.Fatalf("Apply(%s): %v", e.ID, err)
	}
	c.Seen = entry.ClaimsSeenDigest(e.Evidence)
	return c
}

// TestAppClaimsReadHotReloadAndCacheIsolation verifies that flipping
// claims_read via app.UpdateConfig (off -> shadow -> on -> off) updates every
// wired exit, clears cached portrait/memory views, keeps off and shadow
// byte-identical, responds immediately to applicability-corrections.jsonl
// appends without restart, and never leaks raw text in claims audit output.
func TestAppClaimsReadHotReloadAndCacheIsolation(t *testing.T) {
	t.Setenv(curate.ClaimsReadEnv, "")
	defer func() {
		overview.SetExitClaimsRead(curate.ClaimsReadOff)
		exitline.SetClaimsRead(exitline.ClaimsReadOff)
		memsrc.ClearPagePoolCache()
	}()

	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	mainRow := entry.ClaimCoord{S: entry.SrcAssistant, RK: "chats", Cls: string(entry.SessionDirectHuman), Ro: "user"}

	const sentinel = "SYNTH_APP_CLAIMS_SENTINEL_7741"
	expEntry := &entry.Entry{
		ID: "synth-app-exp", Facet: entry.Interaction, Kind: entry.KindRule, Status: entry.Stable, Origin: entry.SelfReport,
		Text: "Store winter bulbs in dry sand " + sentinel, Choice: "Store winter bulbs in dry sand " + sentinel,
		Count: 2, First: "2026-12-01", Last: "2026-12-05",
		Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/synth-app-exp", Day: "2026-12-01",
			SessionClass: entry.SessionDirectHuman, Role: "user", Who: entry.WhoSelf, Quote: "Store winter bulbs in dry sand " + sentinel,
		}},
	}
	expEntry.Claims = buildAppClaims(t, expEntry,
		entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeGlobal}}, Ss: entry.ClaimStated, D: true, T: &entry.ClaimTime{U: "2026-12-10"}},
		[]entry.ClaimCoord{mainRow},
	)

	actEntry := &entry.Entry{
		ID: "synth-app-act", Facet: entry.Interaction, Kind: entry.KindRule, Status: entry.Stable, Origin: entry.SelfReport,
		Text: "Label garden trays before sowing", Choice: "Label garden trays before sowing",
		Count: 3, First: "2026-12-01", Last: "2026-12-12",
		Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/synth-app-act", Day: "2026-12-01",
			SessionClass: entry.SessionDirectHuman, Role: "user", Who: entry.WhoSelf, Quote: "Label garden trays before sowing",
		}},
	}
	actEntry.Claims = buildAppClaims(t, actEntry,
		entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeGlobal}}, Ss: entry.ClaimStated, D: true},
		[]entry.ClaimCoord{mainRow},
	)

	st.S.Entries[expEntry.ID] = expEntry
	st.S.Entries[actEntry.ID] = actEntry
	st.S.ActiveDays = []string{"2026-12-15"}
	if err := st.Save(); err != nil {
		t.Fatalf("st.Save: %v", err)
	}

	a := &app{
		dataDir: dir,
		c: &curate.Curator{
			St:   st,
			Cfg:  curate.Defaults(),
			Loc:  time.UTC,
			Live: &curate.Live{},
		},
	}
	a.c.Publish()
	overview.SetExitClaimsRead(a.claimsReadMode())
	exitline.SetClaimsRead(a.claimsReadMode())
	a.setPortrait(&portrait.Portrait{GeneratedAt: "2026-12-15T00:00:00Z"})

	hasID := func(res memsrc.Result, id string) bool {
		for _, e := range res.Entries {
			if e.ID == id {
				return true
			}
		}
		return false
	}

	pageParams := memsrc.Params{Contribution: memorySourceID, Limit: 50, ResidentBytes: 4096, AsOfDay: "2026-12-15"}

	// 1. Default "off": both entries visible; correctionLogStat performs 0 stat calls (0, 0).
	offRes, _, err := a.memoryPage(pageParams)
	if err != nil {
		t.Fatalf("off memoryPage: %v", err)
	}
	if !hasID(offRes, expEntry.ID) || !hasID(offRes, actEntry.ID) {
		t.Fatalf("off mode must include both entries: %+v", offRes.Entries)
	}
	if sz, mod := a.correctionLogStat(curate.ClaimsReadOff); sz != 0 || mod != 0 {
		t.Fatalf("off correctionLogStat = (%d, %d), want (0, 0)", sz, mod)
	}

	// 2. Hot-reload to "shadow": byte-identical to "off", portraitSnap cleared.
	if err := a.UpdateConfig(json.RawMessage(`{"claims_read":"shadow"}`)); err != nil {
		t.Fatalf("UpdateConfig(shadow): %v", err)
	}
	if a.portraitLoadedSnapshot() != nil {
		t.Fatal("UpdateConfig changing claims_read must drop cached portraitSnap")
	}
	shadowRes, _, err := a.memoryPage(pageParams)
	if err != nil {
		t.Fatalf("shadow memoryPage: %v", err)
	}
	offJSON, _ := json.Marshal(offRes)
	shadowJSON, _ := json.Marshal(shadowRes)
	if string(offJSON) != string(shadowJSON) {
		t.Fatalf("shadow memoryPage must be byte-identical to off:\noff:    %s\nshadow: %s", offJSON, shadowJSON)
	}

	// 3. Hot-reload to "on": expired persisted-claims entry disappears immediately
	// with zero cache bleed; exitline and overview switches track "on".
	if err := a.UpdateConfig(json.RawMessage(`{"claims_read":"on"}`)); err != nil {
		t.Fatalf("UpdateConfig(on): %v", err)
	}
	if exitline.ClaimsReadMode() != exitline.ClaimsReadOn {
		t.Fatalf("exitline.ClaimsReadMode = %q, want on", exitline.ClaimsReadMode())
	}
	onRes1, _, err := a.memoryPage(pageParams)
	if err != nil {
		t.Fatalf("on1 memoryPage: %v", err)
	}
	if hasID(onRes1, expEntry.ID) {
		t.Fatal("on mode must omit expired persisted-claims entry synth-app-exp")
	}
	if !hasID(onRes1, actEntry.ID) {
		t.Fatal("on mode must keep active entry synth-app-act")
	}

	// 4. Append a user-grade exclusion to applicability-corrections.jsonl:
	// extrasCacheKey stat changes and memsrc cache key updates immediately.
	exclEv := settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
		At:        "2026-12-14T00:00:00Z",
		Type:      settle.ApplicabilityNotHere,
		Dimension: settle.CorrectionDimensionPlace,
		All:       true,
		Group:     applicabilityImportGroupOf(actEntry.ID),
		By:        settle.ApplicabilityByUser,
		Basis:     settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: entry.SrcAssistant, Ref: "chats/synth-app-corr", Day: "2026-12-14", N: 1},
	})
	if _, _, err := store.AppendApplicabilityCorrections(dir, []settle.ApplicabilityLogEvent{exclEv}); err != nil {
		t.Fatalf("AppendApplicabilityCorrections: %v", err)
	}
	if sz, _ := a.correctionLogStat(curate.ClaimsReadOn); sz <= 0 {
		t.Fatalf("on correctionLogStat expected positive size after append, got %d", sz)
	}
	onRes2, _, err := a.memoryPage(pageParams)
	if err != nil {
		t.Fatalf("on2 memoryPage: %v", err)
	}
	if hasID(onRes2, actEntry.ID) {
		t.Fatal("on mode must omit synth-app-act after user-grade exclusion appended to log")
	}

	// 5. Hot-reload back to "off": byte-identical to original "off" output.
	if err := a.UpdateConfig(json.RawMessage(`{"claims_read":"off"}`)); err != nil {
		t.Fatalf("UpdateConfig(off): %v", err)
	}
	offRes2, _, err := a.memoryPage(pageParams)
	if err != nil {
		t.Fatalf("off2 memoryPage: %v", err)
	}
	off2JSON, _ := json.Marshal(offRes2)
	if string(offJSON) != string(off2JSON) {
		t.Fatalf("hot-reload back to off must be byte-identical to initial off:\ninit: %s\nback: %s", offJSON, off2JSON)
	}

	// 6. E7 claims audit output contains only counts/IDs and zero raw entry text.
	evs, _, err := store.LoadApplicabilityCorrections(dir)
	if err != nil {
		t.Fatalf("LoadApplicabilityCorrections: %v", err)
	}
	auditSum := curate.AuditClaimsState(st.S, evs, curate.ClaimsAuditOptions{
		Now: "2026-12-15",
	})
	auditJSON, err := json.Marshal(auditSum)
	if err != nil {
		t.Fatalf("marshal AuditClaimsState: %v", err)
	}
	if strings.Contains(string(auditJSON), sentinel) {
		t.Fatalf("AuditClaimsState JSON leaked raw entry text: %s", auditJSON)
	}
	if auditSum.TotalLiveEntries != 2 {
		t.Fatalf("AuditClaimsState.TotalLiveEntries = %d, want 2", auditSum.TotalLiveEntries)
	}
}

// TestExitAuditCLIClaimsReadOnZeroContractMismatch verifies runExitAudit honors
// ENKEEP_CLAIMS_READ=on (driving members_contract_mismatch to 0) while leaving
// ENKEEP_CLAIMS_READ=off and shadow byte-identical.
func TestExitAuditCLIClaimsReadOnZeroContractMismatch(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	mainRow := entry.ClaimCoord{S: entry.SrcAssistant, RK: "chats", Cls: string(entry.SessionDirectHuman), Ro: "user"}

	leaf := &entry.Entry{
		ID: "synth-ea-leaf", Facet: entry.Interaction, Kind: entry.KindRule, Status: entry.Stable, Origin: entry.SelfReport,
		Text: "Keep potting soil covered between sessions", Choice: "Keep potting soil covered between sessions",
		Count: 3, First: "2026-12-01", Last: "2026-12-05",
		Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/synth-ea-leaf", Day: "2026-12-01",
			SessionClass: entry.SessionDirectHuman, Role: "user", Who: entry.WhoSelf, Quote: "Keep potting soil covered between sessions",
		}},
	}
	leaf.Claims = buildAppClaims(t, leaf,
		entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeGlobal}}, Ss: entry.ClaimStated, D: true},
		[]entry.ClaimCoord{mainRow},
	)

	cls := &entry.Entry{
		ID: "synth-ea-cls", Facet: entry.Interaction, Kind: entry.KindRule, Grain: entry.Class,
		Status: entry.Stable, Origin: entry.SelfReport,
		Text: "Keep potting tools tidy", Choice: "Keep potting tools tidy",
		Count: 3, First: "2026-12-01", Last: "2026-12-05",
		Scopes:  []entry.Scope{{Kind: entry.ScopeGlobal}},
		Members: []string{leaf.ID},
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/synth-ea-cls", Day: "2026-12-01",
			SessionClass: entry.SessionDirectHuman, Role: "user", Who: entry.WhoSelf, Quote: "Keep potting tools tidy",
		}},
	}
	st.S.Entries[leaf.ID] = leaf
	st.S.Entries[cls.ID] = cls
	st.S.ActiveDays = []string{"2026-12-07"}
	if err := st.Save(); err != nil {
		t.Fatalf("st.Save: %v", err)
	}
	// Ensure applicability-corrections.jsonl exists with a member-level actor exclusion.
	ev := settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
		At:        "2026-12-06T00:00:00Z",
		Type:      settle.ApplicabilityNotHere,
		Dimension: settle.CorrectionDimensionActor,
		Actor:     settle.ActorMain,
		Group:     applicabilityImportGroupOf(leaf.ID),
		By:        settle.ApplicabilityByUser,
		Basis:     settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: entry.SrcAssistant, Ref: "chats/synth-ea-corr", Day: "2026-12-06", N: 1},
	})
	if _, _, err := store.AppendApplicabilityCorrections(dir, []settle.ApplicabilityLogEvent{ev}); err != nil {
		t.Fatalf("AppendApplicabilityCorrections: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, store.ApplicabilityCorrectionsFile)); err != nil {
		t.Fatalf("expected corrections file: %v", err)
	}

	opts := exitAuditOpts{State: dir, Today: "2026-12-07", Lang: "en", ResidentBytes: 4096, List: memsrc.StandingProfileLegacy}

	t.Setenv(curate.ClaimsReadEnv, curate.ClaimsReadOff)
	offRep, err := runExitAudit(opts)
	if err != nil {
		t.Fatalf("runExitAudit(off): %v", err)
	}
	if offRep.ClaimsAudit != nil {
		t.Fatalf("exit-audit under off must omit ClaimsAudit, got %+v", offRep.ClaimsAudit)
	}
	t.Setenv(curate.ClaimsReadEnv, curate.ClaimsReadShadow)
	shadowRep, err := runExitAudit(opts)
	if err != nil {
		t.Fatalf("runExitAudit(shadow): %v", err)
	}
	if shadowRep.ClaimsAudit == nil || shadowRep.ClaimsAudit.TotalLiveEntries != 2 {
		t.Fatalf("exit-audit under shadow must populate ClaimsAudit with 2 live entries, got %+v", shadowRep.ClaimsAudit)
	}
	shadowAuditJSON, _ := json.Marshal(shadowRep.ClaimsAudit)
	if strings.Contains(string(shadowAuditJSON), "potting") {
		t.Fatalf("exit-audit ClaimsAudit JSON leaked raw entry text: %s", shadowAuditJSON)
	}
	shadowWithoutClaims := *shadowRep
	shadowWithoutClaims.ClaimsAudit = nil
	offB, _ := json.Marshal(offRep)
	shadowB, _ := json.Marshal(&shadowWithoutClaims)
	if string(offB) != string(shadowB) {
		t.Fatalf("exit-audit shadow exit checks must be byte-identical to off:\noff:    %s\nshadow: %s", offB, shadowB)
	}

	t.Setenv(curate.ClaimsReadEnv, curate.ClaimsReadOn)
	onRep, err := runExitAudit(opts)
	if err != nil {
		t.Fatalf("runExitAudit(on): %v", err)
	}
	if onRep.MembersContractMismatch != 0 {
		t.Fatalf("exit-audit under claims_read=on must yield MembersContractMismatch == 0, got %d", onRep.MembersContractMismatch)
	}
	if onRep.ClaimsAudit == nil || onRep.ClaimsAudit.TotalLiveEntries != 2 {
		t.Fatalf("exit-audit under on must populate ClaimsAudit with 2 live entries, got %+v", onRep.ClaimsAudit)
	}
}

// TestW2SlotInputsClaimsReadOnUsesPerGroupValidTime verifies that the W2
// self-card slot projection (w2SlotInputsFromStateWithClaims) routes through
// curate.EntryToSettleRecordWithClaims so claims_read=on honors per-group
// valid-time bounds while off and shadow remain byte-identical.
func TestW2SlotInputsClaimsReadOnUsesPerGroupValidTime(t *testing.T) {
	dir := t.TempDir()
	mainRow := entry.ClaimCoord{S: entry.SrcAssistant, RK: "chats", Cls: string(entry.SessionDirectHuman), Ro: "user"}
	e := &entry.Entry{
		ID: "synth-w2-slot", Facet: entry.Persona, Type: "role", Kind: entry.KindState, Status: entry.Stable, Origin: entry.SelfReport,
		Predicate: "self|career.level",
		Text: "Currently coordinating the greenhouse renovation", Choice: "Greenhouse Coordinator",
		Count: 2, First: "2026-12-01", Last: "2026-12-02",
		// Legacy e.Vt is nil, but persisted Claims ended on 2026-12-10.
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/synth-w2-slot", Day: "2026-12-01",
			SessionClass: entry.SessionDirectHuman, Role: "user", Who: entry.WhoSelf, Quote: "Currently coordinating the greenhouse renovation",
		}},
	}
	e.Claims = buildAppClaims(t, e,
		entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeGlobal}}, Ss: entry.ClaimStated, D: true, T: &entry.ClaimTime{U: "2026-12-10"}},
		[]entry.ClaimCoord{mainRow},
	)
	st := &store.State{Entries: map[string]*entry.Entry{e.ID: e}}

	offIn := w2SlotInputsFromStateWithClaims(st, dir, "2026-12-15", curate.ClaimsReadOff)
	shadowIn := w2SlotInputsFromStateWithClaims(st, dir, "2026-12-15", curate.ClaimsReadShadow)
	offB, _ := json.Marshal(offIn)
	shadowB, _ := json.Marshal(shadowIn)
	if string(offB) != string(shadowB) {
		t.Fatalf("W2 slot inputs shadow must match off:\noff:    %s\nshadow: %s", offB, shadowB)
	}
	onIn := w2SlotInputsFromStateWithClaims(st, dir, "2026-12-15", curate.ClaimsReadOn)
	if res, ok := curate.ResolveEntrySlot(e); ok && res.Core {
		findCurrent := func(inputs []memsrc.SelfCardSlotInput) int {
			for _, in := range inputs {
				if "self|"+in.Spec.Slot == res.Slot {
					return len(in.Decision.Current)
				}
			}
			return -1
		}
		if findCurrent(offIn) == 0 {
			t.Fatalf("precondition: expected slot %s current under off/legacy (e.Vt==nil)", res.Slot)
		}
		if got := findCurrent(onIn); got != 0 {
			t.Fatalf("expected slot %s expired under claims_read=on, got %d current", res.Slot, got)
		}
	}
}
