package overview

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	settlepkg "github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func synthOverviewClaimsEntry(t *testing.T, id, text string, evs []entry.Evidence, specs []struct {
	key  entry.ClaimKey
	unit string
	day  string
	rows []entry.ClaimCoord
}) *entry.Entry {
	t.Helper()
	c := entry.NewClaims()
	for _, s := range specs {
		o, err := entry.NewClaimObs(s.key, "", "", s.unit, s.day, false, s.rows)
		if err != nil {
			t.Fatalf("NewClaimObs(%s): %v", id, err)
		}
		if _, err := c.Observe(o); err != nil {
			t.Fatalf("Observe(%s): %v", id, err)
		}
	}
	c.SetSeen(evs)
	return &entry.Entry{
		ID:       id,
		Facet:    entry.Interaction,
		Kind:     entry.KindRule,
		Grain:    entry.Action,
		Status:   entry.Stable,
		Origin:   entry.Behavior,
		Text:     text,
		First:    "2026-12-01",
		Last:     "2026-12-05",
		Count:    len(evs),
		Evidence: evs,
		Claims:   c,
	}
}

func TestOverviewClaimsReadUnlimitedPromotionAndStockPreserved(t *testing.T) {
	t.Cleanup(func() { SetExitClaimsRead(curate.ClaimsReadOff) })

	st := &store.State{Entries: map[string]*entry.Entry{}}

	// 1. Entry with two claim groups: one direct-stated global (unlimited) and
	// one project-scoped (project-greenhouse). Entry-level Scopes holds only
	// project-greenhouse (as if merged or legacy-read), so legacy
	// entryPlaceUnlimited returns false while per-group claims reading sees the
	// direct-stated global group as TriUnlimited.
	evDirectGlobal := []entry.Evidence{
		{Source: "S1", Ref: "chats/synth-ov1", Day: "2026-12-01", Workspace: "project-greenhouse", Quote: "synth-q1", Who: entry.WhoSelf, Role: "user", SessionClass: entry.SessionDirectHuman, Authority: entry.AuthDirectSelfStatement},
		{Source: "S1", Ref: "chats/synth-ov2", Day: "2026-12-02", Workspace: "project-greenhouse", Quote: "synth-q2", Who: entry.WhoSelf, Role: "user", SessionClass: entry.SessionDirectHuman, Authority: entry.AuthDirectSelfStatement},
	}
	eDirectGlobal := synthOverviewClaimsEntry(t, "synth-ov-direct-global", "Synthetic keep greenhouse tidy.", evDirectGlobal, []struct {
		key  entry.ClaimKey
		unit string
		day  string
		rows []entry.ClaimCoord
	}{
		{
			key:  entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeGlobal}}, Ss: entry.ClaimStated, D: true},
			unit: "chats/synth-ov1", day: "2026-12-01",
			rows: []entry.ClaimCoord{{S: "S1", Ws: "project-greenhouse", Cls: string(entry.SessionDirectHuman), Au: string(entry.AuthDirectSelfStatement), Ro: "user"}},
		},
		{
			key:  entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "project-greenhouse"}}, Ss: entry.ClaimStated},
			unit: "chats/synth-ov2", day: "2026-12-02",
			rows: []entry.ClaimCoord{{S: "S1", Ws: "project-greenhouse", Cls: string(entry.SessionDirectHuman), Ro: "user"}},
		},
	})
	eDirectGlobal.Scopes = []entry.Scope{{Kind: entry.ScopeProject, Name: "project-greenhouse"}}
	st.Entries[eDirectGlobal.ID] = eDirectGlobal

	// 2. Channel-global entry (about_me birth channel).
	evAbout := []entry.Evidence{
		{Source: entry.SrcAbout, Ref: "about/me", Day: "2026-12-01", Quote: "synth-q3", Who: entry.WhoSelf, Role: "user"},
		{Source: "S1", Ref: "chats/synth-ov3", Day: "2026-12-02", Workspace: "project-greenhouse", Quote: "synth-q4", Who: entry.WhoSelf, Role: "user", SessionClass: entry.SessionDirectHuman},
	}
	eChannel := synthOverviewClaimsEntry(t, "synth-ov-channel", "Synthetic prefer plain checklists.", evAbout, []struct {
		key  entry.ClaimKey
		unit string
		day  string
		rows []entry.ClaimCoord
	}{
		{
			key:  entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeGlobal}}, Ss: entry.ClaimDefaulted, B: entry.ClaimBornAboutMe},
			unit: "about/me", day: "2026-12-01",
			rows: []entry.ClaimCoord{{S: entry.SrcAbout, Ro: "user"}},
		},
	})
	eChannel.Origin = entry.SelfReport
	eChannel.Scopes = []entry.Scope{{Kind: entry.ScopeGlobal}}
	st.Entries[eChannel.ID] = eChannel

	// 3. Direct-stated entry limited to workspace W: MUST NOT count as unlimited.
	evLimited := []entry.Evidence{
		{Source: "S1", Ref: "chats/synth-ov4", Day: "2026-12-01", Workspace: "project-greenhouse", Quote: "synth-q5", Who: entry.WhoSelf, Role: "user", SessionClass: entry.SessionDirectHuman, Authority: entry.AuthDirectSelfStatement},
		{Source: "S1", Ref: "chats/synth-ov5", Day: "2026-12-02", Workspace: "project-greenhouse", Quote: "synth-q6", Who: entry.WhoSelf, Role: "user", SessionClass: entry.SessionDirectHuman, Authority: entry.AuthDirectSelfStatement},
	}
	eLimited := synthOverviewClaimsEntry(t, "synth-ov-limited", "Synthetic greenhouse-only watering.", evLimited, []struct {
		key  entry.ClaimKey
		unit string
		day  string
		rows []entry.ClaimCoord
	}{
		{
			key:  entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "project-greenhouse"}}, Ss: entry.ClaimStated, D: true},
			unit: "chats/synth-ov4", day: "2026-12-01",
			rows: []entry.ClaimCoord{{S: "S1", Ws: "project-greenhouse", Cls: string(entry.SessionDirectHuman), Au: string(entry.AuthDirectSelfStatement), Ro: "user"}},
		},
	})
	eLimited.Scopes = []entry.Scope{{Kind: entry.ScopeProject, Name: "project-greenhouse"}}
	st.Entries[eLimited.ID] = eLimited

	// Single-scene contract patterns backed by each entry.
	pDirect := &Pattern{ID: "ov:synth-direct", Facet: string(entry.Interaction), Kind: KindContract, Lifecycle: Candidate, EvidenceIDs: []string{eDirectGlobal.ID}}
	pChannel := &Pattern{ID: "ov:synth-channel", Facet: string(entry.Interaction), Kind: KindContract, Lifecycle: Candidate, EvidenceIDs: []string{eChannel.ID}}
	pLimited := &Pattern{ID: "ov:synth-limited", Facet: string(entry.Interaction), Kind: KindContract, Lifecycle: Candidate, EvidenceIDs: []string{eLimited.ID}}

	// Off and shadow keep legacy behavior (pDirect fails GateScenes because
	// legacy entry-level Scopes has only project-greenhouse).
	for _, mode := range []string{curate.ClaimsReadOff, curate.ClaimsReadShadow} {
		t.Setenv(curate.ClaimsReadEnv, mode)
		if g, _, _ := evaluateScopedGate(st, pDirect, ""); g != GateScenes {
			t.Fatalf("mode %s: pDirect gate = %q, want %q", mode, g, GateScenes)
		}
		if g, _, _ := evaluateScopedGate(st, pLimited, ""); g != GateScenes {
			t.Fatalf("mode %s: pLimited gate = %q, want %q", mode, g, GateScenes)
		}
	}

	// On: pDirect and pChannel pass the single-scene gate (unlimited group),
	// while pLimited (direct-stated limited to W) still fails GateScenes.
	t.Setenv(curate.ClaimsReadEnv, curate.ClaimsReadOn)
	if g, _, _ := evaluateScopedGate(st, pDirect, ""); g != "" {
		t.Fatalf("mode on: pDirect with direct-stated global group must pass gate, got %q", g)
	}
	if g, _, _ := evaluateScopedGate(st, pChannel, ""); g != "" {
		t.Fatalf("mode on: pChannel with about_me channel-global group must pass gate, got %q", g)
	}
	if g, _, _ := evaluateScopedGate(st, pLimited, ""); g != GateScenes {
		t.Fatalf("mode on: pLimited (direct-stated limited to W) must stay blocked (%s), got %q", GateScenes, g)
	}

	// Stock used patterns that passed the legacy multi-scene gate must never
	// drop when RefreshWithOptions runs under claims_read=on, even when their
	// persisted claims are limited to one workspace (so the tightened gate only
	// writes a suggestion rather than withdrawing stock).
	evStock := []entry.Evidence{
		{Source: "S1", Ref: "chats/synth-ov-st1", Day: "2026-12-01", Space: "space-garden", Workspace: "project-greenhouse", Quote: "synth-st-q1", Who: entry.WhoSelf, Role: "user", SessionClass: entry.SessionDirectHuman},
		{Source: "S3", Ref: "agents/synth-ov-st2", Day: "2026-12-02", Space: "space-garden", Workspace: "project-pantry", Quote: "synth-st-q2", Who: entry.WhoSelf, Role: "user", SessionClass: entry.SessionCodingAgent},
	}
	eStock := synthOverviewClaimsEntry(t, "synth-ov-stock-e", "Synthetic stock habit.", evStock, []struct {
		key  entry.ClaimKey
		unit string
		day  string
		rows []entry.ClaimCoord
	}{
		{
			key:  entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "project-greenhouse"}}, Ss: entry.ClaimStated, D: true},
			unit: "chats/synth-ov-st1", day: "2026-12-01",
			rows: []entry.ClaimCoord{{S: "S1", Sp: "space-garden", Ws: "project-greenhouse", Cls: string(entry.SessionDirectHuman), Ro: "user"}},
		},
	})
	st.Entries[eStock.ID] = eStock

	stock := &Pattern{
		ID: "ov:synth-stock", Facet: string(entry.Interaction), Kind: KindContract, Lifecycle: Core,
		Text: "Synthetic stock contract.", EvidenceIDs: []string{eStock.ID},
	}
	ovState := &State{Patterns: map[string]*Pattern{stock.ID: stock}}
	RefreshWithOptions(st, ovState, time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC), RefreshOptions{
		ApplicabilityMerge: ApplicabilityMergeOn,
		ClaimsRead:         curate.ClaimsReadOn,
	})
	if !ovState.Patterns[stock.ID].Used() {
		t.Fatalf("stock pattern must remain Used under claims_read=on: %+v", ovState.Patterns[stock.ID])
	}
}

func TestOverviewShadowSnapshotMemberWidensAndZeroRawText(t *testing.T) {
	const sentinel = "SYNTH_OVERVIEW_SECRET_SENTINEL_7731"
	st := &store.State{Entries: map[string]*entry.Entry{}}

	evLeaf := []entry.Evidence{
		{Source: "S1", Ref: "chats/synth-ow1", Day: "2026-12-01", Workspace: "project-greenhouse", Quote: sentinel, Who: entry.WhoSelf, Role: "user", SessionClass: entry.SessionDirectHuman},
		{Source: "S1", Ref: "chats/synth-ow2", Day: "2026-12-02", Workspace: "project-greenhouse", Quote: sentinel + "2", Who: entry.WhoSelf, Role: "user", SessionClass: entry.SessionDirectHuman},
	}
	leaf := synthOverviewClaimsEntry(t, "synth-ow-leaf", sentinel+" leaf body", evLeaf, []struct {
		key  entry.ClaimKey
		unit string
		day  string
		rows []entry.ClaimCoord
	}{
		{
			key:  entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "project-greenhouse"}}, Ss: entry.ClaimStated},
			unit: "chats/synth-ow1", day: "2026-12-01",
			rows: []entry.ClaimCoord{{S: "S1", Ws: "project-greenhouse", Cls: string(entry.SessionDirectHuman), Ro: "user"}},
		},
	})
	st.Entries[leaf.ID] = leaf
	cls := &entry.Entry{
		ID: "synth-ow-cls", Facet: entry.Interaction, Kind: entry.KindRule, Grain: entry.Class, Status: entry.Stable, Origin: entry.Behavior,
		Text: sentinel + " class body", Members: []string{leaf.ID},
	}
	st.Entries[cls.ID] = cls

	pat := &Pattern{
		ID: "ov:synth-widen", Facet: string(entry.Interaction), Kind: KindContract, Lifecycle: Core,
		Text: sentinel + " pattern text", EvidenceIDs: []string{cls.ID},
	}
	s := &State{Patterns: map[string]*Pattern{pat.ID: pat}}
	startUsed := usedSet(s)

	widenEv := settlepkg.FinalizeApplicabilityLogEvent(settlepkg.ApplicabilityLogEvent{
		At:        "2026-12-03T00:00:00Z",
		Type:      settlepkg.ApplicabilityHereToo,
		Group:     curate.SameTextGroupID(leaf.ID),
		Dimension: settlepkg.CorrectionDimensionPlace,
		Place:     &settlepkg.Place{System: settlepkg.SystemPersona, Project: "project-pantry"},
		By:        settlepkg.ApplicabilityByUser,
		Basis:     settlepkg.ApplicabilityBasis{Kind: settlepkg.BasisUserSaid, Source: "S1", Ref: "chats/synth-u5", Day: "2026-12-03", N: 1},
	})
	corrLog := []settlepkg.ApplicabilityLogEvent{widenEv}

	// Off: shadow snapshot omits claims_read fields completely.
	snapOff := shadowSnapshotWithClaims(st, s, startUsed, nil, "overview_refresh", "", "2026-12-15T00:00:00Z", "", curate.ClaimsReadOff, corrLog)
	if len(snapOff.MemberWidensDropped) != 0 || len(snapOff.ClaimsReadUnlimitedDiffs) != 0 {
		t.Fatalf("off snapshot must omit claims_read fields: %+v", snapOff)
	}
	if _, ok := snapOff.Counts["member_widens_dropped_events"]; ok {
		t.Fatalf("off snapshot must not add claims_read counts: %+v", snapOff.Counts)
	}

	// Shadow: surfaces dropped member widening event IDs with zero raw text.
	snapShadow := shadowSnapshotWithClaims(st, s, startUsed, nil, "overview_refresh", "", "2026-12-15T00:00:00Z", "", curate.ClaimsReadShadow, corrLog)
	if got := snapShadow.MemberWidensDropped[pat.ID]; len(got) != 1 || got[0] != widenEv.ID {
		t.Fatalf("shadow MemberWidensDropped[%s] = %v, want [%s]", pat.ID, got, widenEv.ID)
	}
	if snapShadow.Counts["member_widens_dropped_events"] != 1 || snapShadow.Counts["member_widens_dropped_patterns"] != 1 {
		t.Fatalf("shadow dropped counts = %+v", snapShadow.Counts)
	}
	raw, err := json.Marshal(snapShadow)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), sentinel) {
		t.Fatalf("OverviewShadowSnapshot JSON leaked raw entry text: %s", raw)
	}

	// Independent switch check: when applicability_merge is "off" (production
	// default), claims_read="off" writes no shadow file while claims_read="shadow"
	// writes OverviewShadowSnapshot (carrying MemberWidensDropped, zero text)
	// and keeps Pattern state byte-identical.
	t.Setenv(curate.ClaimsReadEnv, "")
	dirOff := t.TempDir()
	sOff := &State{Patterns: map[string]*Pattern{pat.ID: {
		ID: pat.ID, Facet: pat.Facet, Kind: pat.Kind, Lifecycle: pat.Lifecycle,
		Text: pat.Text, EvidenceIDs: append([]string(nil), pat.EvidenceIDs...),
	}}}
	RefreshWithOptions(st, sOff, time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC), RefreshOptions{
		ApplicabilityMerge: ApplicabilityMergeOff,
		ClaimsRead:         curate.ClaimsReadOff,
		StateDir:           dirOff,
	})
	if _, err := os.Stat(filepath.Join(dirOff, OverviewShadowFile)); !os.IsNotExist(err) {
		t.Fatalf("both switches off must not create %s (err=%v)", OverviewShadowFile, err)
	}

	dirShadow := t.TempDir()
	if _, _, err := store.AppendApplicabilityCorrections(dirShadow, corrLog); err != nil {
		t.Fatalf("AppendApplicabilityCorrections: %v", err)
	}
	sShadow := &State{Patterns: map[string]*Pattern{pat.ID: {
		ID: pat.ID, Facet: pat.Facet, Kind: pat.Kind, Lifecycle: pat.Lifecycle,
		Text: pat.Text, EvidenceIDs: append([]string(nil), pat.EvidenceIDs...),
	}}}
	RefreshWithOptions(st, sShadow, time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC), RefreshOptions{
		ApplicabilityMerge: ApplicabilityMergeOff,
		ClaimsRead:         curate.ClaimsReadShadow,
		StateDir:           dirShadow,
	})
	bOff, _ := json.Marshal(sOff)
	bShadow, _ := json.Marshal(sShadow)
	if string(bOff) != string(bShadow) {
		t.Fatalf("claims_read=shadow mutated overview state vs off:\noff:    %s\nshadow: %s", bOff, bShadow)
	}
	shadowRaw, err := os.ReadFile(filepath.Join(dirShadow, OverviewShadowFile))
	if err != nil {
		t.Fatalf("expected %s under applicability_merge=off + claims_read=shadow: %v", OverviewShadowFile, err)
	}
	if strings.Contains(string(shadowRaw), sentinel) {
		t.Fatalf("overview shadow file leaked raw entry text: %s", shadowRaw)
	}
	if !strings.Contains(string(shadowRaw), widenEv.ID) {
		t.Fatalf("overview shadow file missing dropped widening event ID %s: %s", widenEv.ID, shadowRaw)
	}
}
