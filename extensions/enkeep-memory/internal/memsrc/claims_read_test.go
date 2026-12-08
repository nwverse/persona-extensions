package memsrc

import (
	"encoding/json"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func buildMemsrcClaims(t *testing.T, e *entry.Entry, groups ...struct {
	key  entry.ClaimKey
	unit string
	day  string
	rows []entry.ClaimCoord
}) *entry.Claims {
	t.Helper()
	c := entry.NewClaims()
	for _, g := range groups {
		obs, err := entry.NewClaimObs(g.key, "", "", g.unit, g.day, false, g.rows)
		if err != nil {
			t.Fatalf("NewClaimObs(%s): %v", e.ID, err)
		}
		if err := c.Apply(obs); err != nil {
			t.Fatalf("Apply(%s): %v", e.ID, err)
		}
	}
	c.Seen = entry.ClaimsSeenDigest(e.Evidence)
	return c
}

func synthMemsrcClaimsFixture(t *testing.T) *store.State {
	t.Helper()
	mainRow := entry.ClaimCoord{S: entry.SrcAssistant, RK: "chats", Cls: string(entry.SessionDirectHuman), Ro: "user"}

	// Entry 1: e.Vt is nil (legacy thinks still active), but persisted Claims
	// ended on 2026-12-10 -> expired on 2026-12-15 when claims_read="on".
	expiredClaims := &entry.Entry{
		ID: "synth-m-exp", Facet: entry.Interaction, Kind: entry.KindRule, Status: entry.Stable, Origin: entry.SelfReport,
		Text: "Use dry sand for winter bulb storage", Choice: "Use dry sand for winter bulb storage",
		Count: 2, First: "2026-12-01", Last: "2026-12-05",
		Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/synth-m-exp", Day: "2026-12-01",
			SessionClass: entry.SessionDirectHuman, Role: "user", Who: entry.WhoSelf, Quote: "Use dry sand for winter bulb storage",
		}},
	}
	expiredClaims.Claims = buildMemsrcClaims(t, expiredClaims, struct {
		key  entry.ClaimKey
		unit string
		day  string
		rows []entry.ClaimCoord
	}{
		key:  entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeGlobal}}, Ss: entry.ClaimStated, D: true, T: &entry.ClaimTime{U: "2026-12-10"}},
		unit: "chats/synth-m-exp", day: "2026-12-01", rows: []entry.ClaimCoord{mainRow},
	})

	// Entry 2: active global rule (candidate for user exclusion in corrections test).
	activeGlobal := &entry.Entry{
		ID: "synth-m-act", Facet: entry.Interaction, Kind: entry.KindRule, Status: entry.Stable, Origin: entry.SelfReport,
		Text: "Rinse ceramic pots before repotting seedlings", Choice: "Rinse ceramic pots before repotting seedlings",
		Count: 3, First: "2026-12-01", Last: "2026-12-12",
		Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/synth-m-act", Day: "2026-12-01",
			SessionClass: entry.SessionDirectHuman, Role: "user", Who: entry.WhoSelf, Quote: "Rinse ceramic pots before repotting seedlings",
		}},
	}
	activeGlobal.Claims = buildMemsrcClaims(t, activeGlobal, struct {
		key  entry.ClaimKey
		unit string
		day  string
		rows []entry.ClaimCoord
	}{
		key:  entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeGlobal}}, Ss: entry.ClaimStated, D: true},
		unit: "chats/synth-m-act", day: "2026-12-01", rows: []entry.ClaimCoord{mainRow},
	})

	return &store.State{
		Entries: map[string]*entry.Entry{
			expiredClaims.ID: expiredClaims,
			activeGlobal.ID:  activeGlobal,
		},
	}
}

func TestMemsrcClaimsReadOffAndShadowByteIdentical(t *testing.T) {
	ClearPagePoolCache()
	st := synthMemsrcClaimsFixture(t)
	asOf := "2026-12-15"

	for _, unified := range []bool{false, true} {
		offRes, offCounts, err := HubPageWith(st, nil, nil, Params{
			Contribution: "memory", Limit: 50, ResidentBytes: 4096, AsOfDay: asOf,
			UnifiedLine:  unified,
			ClaimsSource: &exitline.ClaimsSource{Mode: exitline.ClaimsReadOff},
		})
		if err != nil {
			t.Fatalf("off unified=%v: %v", unified, err)
		}
		shadowRes, shadowCounts, err := HubPageWith(st, nil, nil, Params{
			Contribution: "memory", Limit: 50, ResidentBytes: 4096, AsOfDay: asOf,
			UnifiedLine:  unified,
			ClaimsSource: &exitline.ClaimsSource{Mode: exitline.ClaimsReadShadow},
		})
		if err != nil {
			t.Fatalf("shadow unified=%v: %v", unified, err)
		}
		offJSON, _ := json.Marshal(offRes)
		shadowJSON, _ := json.Marshal(shadowRes)
		if string(offJSON) != string(shadowJSON) || offCounts != shadowCounts {
			t.Fatalf("unified=%v: claims_read=shadow must be byte-identical to off:\noff:    %s\nshadow: %s", unified, offJSON, shadowJSON)
		}
		// Under off/shadow, expiredClaims stays visible because legacy e.Vt is nil.
		foundExp := false
		for _, ent := range offRes.Entries {
			if ent.ID == "synth-m-exp" {
				foundExp = true
			}
		}
		if !foundExp {
			t.Fatalf("unified=%v: expected synth-m-exp visible under off/shadow legacy read", unified)
		}
	}
}

func TestMemsrcClaimsReadOnFiltersAndIsolatesCache(t *testing.T) {
	ClearPagePoolCache()
	st := synthMemsrcClaimsFixture(t)
	asOf := "2026-12-15"

	// 1. Warm cache with claims_read="off".
	resOff1, _, err := HubPageWith(st, nil, nil, Params{
		Contribution: "memory", Limit: 50, ResidentBytes: 4096, AsOfDay: asOf,
		ClaimsSource: &exitline.ClaimsSource{Mode: exitline.ClaimsReadOff},
	})
	if err != nil {
		t.Fatalf("off1: %v", err)
	}
	hasID := func(res Result, id string) bool {
		for _, e := range res.Entries {
			if e.ID == id {
				return true
			}
		}
		return false
	}
	if !hasID(resOff1, "synth-m-exp") || !hasID(resOff1, "synth-m-act") {
		t.Fatalf("off1 must include both entries: %+v", resOff1.Entries)
	}

	// 2. Flip to claims_read="on" on the SAME *store.State without clearing
	// caches: synth-m-exp must be dropped via persisted Claims expiry while
	// synth-m-act remains.
	resOn1, _, err := HubPageWith(st, nil, nil, Params{
		Contribution: "memory", Limit: 50, ResidentBytes: 4096, AsOfDay: asOf,
		ClaimsSource: &exitline.ClaimsSource{Mode: exitline.ClaimsReadOn, CorrectionsLoaded: true},
	})
	if err != nil {
		t.Fatalf("on1: %v", err)
	}
	if hasID(resOn1, "synth-m-exp") {
		t.Fatalf("on1 must omit expired persisted-claims entry synth-m-exp (cache must not bleed from off)")
	}
	if !hasID(resOn1, "synth-m-act") {
		t.Fatalf("on1 must still carry active entry synth-m-act")
	}

	// 3. Add a user-grade global exclusion for synth-m-act on the SAME state
	// without clearing caches: cache key includes correction hash, so
	// synth-m-act must now be omitted immediately.
	exclEv := settle.ApplicabilityLogEvent{
		V:         settle.ApplicabilityLogVersion,
		ID:        "ev-excl-act",
		At:        "2026-12-13T00:00:00Z",
		Type:      settle.ApplicabilityNotHere,
		Dimension: settle.CorrectionDimensionPlace,
		All:       true,
		Group:     "synth-m-act",
		By:        settle.ApplicabilityByUser,
		Basis:     settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: entry.SrcAssistant, Ref: "chats/synth-corr", Day: "2026-12-13"},
	}
	onWithCorr := &exitline.ClaimsSource{
		Mode:              exitline.ClaimsReadOn,
		Corrections:       []settle.ApplicabilityLogEvent{exclEv},
		CorrectionsLoaded: true,
		GroupOf:           func(id string) string { return id },
	}
	resOn2, _, err := HubPageWith(st, nil, nil, Params{
		Contribution: "memory", Limit: 50, ResidentBytes: 4096, AsOfDay: asOf,
		ClaimsSource: onWithCorr,
	})
	if err != nil {
		t.Fatalf("on2: %v", err)
	}
	if hasID(resOn2, "synth-m-act") {
		t.Fatalf("on2 must omit synth-m-act excluded everywhere by user correction (cache must not bleed across correction changes)")
	}

	// 4. Flip back to "off" on the SAME state: both entries return immediately.
	resOff2, _, err := HubPageWith(st, nil, nil, Params{
		Contribution: "memory", Limit: 50, ResidentBytes: 4096, AsOfDay: asOf,
		ClaimsSource: &exitline.ClaimsSource{Mode: exitline.ClaimsReadOff},
	})
	if err != nil {
		t.Fatalf("off2: %v", err)
	}
	if !hasID(resOff2, "synth-m-exp") || !hasID(resOff2, "synth-m-act") {
		t.Fatalf("off2 must restore both entries with zero cache bleed from on")
	}

	// 5. Trace records exact exclude reasons under claims_read="on".
	_, traces := CompileResidentWithOptions(st, nil, 4096, CompileOptions{
		AsOfDay:      asOf,
		ClaimsSource: onWithCorr,
	})
	reasonByID := map[string]string{}
	for _, tr := range traces {
		reasonByID[tr.ID] = tr.ExcludeReason
	}
	if reasonByID["synth-m-exp"] != entry.ExitReasonApplicabilityExpired {
		t.Fatalf("trace reason for synth-m-exp = %q, want %q", reasonByID["synth-m-exp"], entry.ExitReasonApplicabilityExpired)
	}
	if reasonByID["synth-m-act"] != entry.ExitReasonApplicabilityNoSend {
		t.Fatalf("trace reason for synth-m-act = %q, want %q", reasonByID["synth-m-act"], entry.ExitReasonApplicabilityNoSend)
	}
}

func TestMemsrcCorrectionsVersionAndKnownProjectsIsolateCache(t *testing.T) {
	k1 := claimsSourceCacheKey(&exitline.ClaimsSource{
		Mode:               exitline.ClaimsReadOn,
		CorrectionsLoaded:  true,
		CorrectionsVersion: "v1:0:0:0:cbf29ce484222325",
		KnownProjects:      []string{"project-herb"},
	})
	k2 := claimsSourceCacheKey(&exitline.ClaimsSource{
		Mode:               exitline.ClaimsReadOn,
		CorrectionsLoaded:  true,
		CorrectionsVersion: "v1:120:99:1:deadbeef",
		KnownProjects:      []string{"project-herb"},
	})
	k3 := claimsSourceCacheKey(&exitline.ClaimsSource{
		Mode:               exitline.ClaimsReadOn,
		CorrectionsLoaded:  true,
		CorrectionsVersion: "v1:0:0:0:cbf29ce484222325",
		KnownProjects:      []string{"project-herb", "project-pantry"},
	})
	if k1 == "" || k1 == k2 {
		t.Fatalf("CorrectionsVersion change must alter cache key: k1=%q k2=%q", k1, k2)
	}
	if k1 == k3 {
		t.Fatalf("KnownProjects change must alter cache key: k1=%q k3=%q", k1, k3)
	}
}
