package exitaudit

import (
	"encoding/json"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
)

func mustClaimsForEntry(t *testing.T, e *entry.Entry, key entry.ClaimKey, rows []entry.ClaimCoord) *entry.Claims {
	t.Helper()
	c := entry.NewClaims()
	day := "2026-12-01"
	unit := "chats/synth-cl-" + e.ID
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

// TestExitAuditClaimsReadOnZeroContractMismatch verifies that with
// claims_read="on" both the contract path and the wired exit path share
// settle.BuildContractMembers through exitline.ReadingFromEntriesResolved,
// driving MembersContractMismatch to zero across nested containers and
// per-member corrections, while "off" and "shadow" remain byte-identical.
func TestExitAuditClaimsReadOnZeroContractMismatch(t *testing.T) {
	leafA := synthEntry("synth-leaf-a", "Label seed packets before storage.")
	leafA.Claims = mustClaimsForEntry(t, leafA,
		entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeGlobal}}, Ss: entry.ClaimStated, D: true},
		[]entry.ClaimCoord{{S: entry.SrcAssistant, RK: "chats", Cls: string(entry.SessionDirectHuman), Ro: "user"}},
	)
	leafB := synthEntry("synth-leaf-b", "Water garden trays every morning.")
	leafB.Claims = mustClaimsForEntry(t, leafB,
		entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeGlobal}}, Ss: entry.ClaimStated, D: true},
		[]entry.ClaimCoord{{S: entry.SrcAssistant, RK: "chats", Cls: string(entry.SessionDirectHuman), Ro: "user"}},
	)

	// Two-level container: inner class holds leafA; outer abstract holds inner + leafB.
	inner := synthEntry("synth-inner-class", "Garden storage habits.")
	inner.Grain = entry.Class
	inner.Members = []string{leafA.ID}

	outer := synthEntry("synth-outer-abs", "Garden daily routine.")
	outer.Grain = entry.Abstract
	outer.Members = []string{inner.ID, leafB.ID}

	// User-grade exclusion on leafB only (for ActorMain): under the old
	// pre-wiring exit model, reading outer from its own entry fields ignores
	// member corrections and causes a contract mismatch when inner is also
	// excluded; with claims_read="on" both sides evaluate the same member tree
	// so MembersContractMismatch is 0.
	log := []settle.ApplicabilityLogEvent{
		actorMainNarrowing("ev-leaf-a", leafA.ID, settle.ApplicabilityByUser),
		actorMainNarrowing("ev-leaf-b", leafB.ID, settle.ApplicabilityByUser),
	}
	groupOf := func(id string) string { return id }

	baseInput := Input{
		Today: auditToday,
		Exits: []Exit{
			perTurn(
				line(outer.ID, outer.Text, outer.ID),
				line("lr-synth-nested", "Ledger rule over container.", outer.ID),
				line("lr-synth-multi", "Ledger rule over two leaves.", leafA.ID, leafB.ID),
			),
		},
		Entries: entriesOf(leafA, leafB, inner, outer),
		Log:     log,
		GroupOf: groupOf,
		PerTurn: PerTurn{List: "legacy", Room: 1400},
	}

	offIn := baseInput
	offIn.ClaimsRead = exitline.ClaimsReadOff
	offRep := Run(offIn)

	shadowIn := baseInput
	shadowIn.ClaimsRead = exitline.ClaimsReadShadow
	shadowRep := Run(shadowIn)

	offJSON, err := json.Marshal(offRep)
	if err != nil {
		t.Fatalf("marshal off: %v", err)
	}
	shadowJSON, err := json.Marshal(shadowRep)
	if err != nil {
		t.Fatalf("marshal shadow: %v", err)
	}
	if string(offJSON) != string(shadowJSON) {
		t.Fatalf("claims_read=shadow must be byte-identical to off:\noff:    %s\nshadow: %s", offJSON, shadowJSON)
	}
	// Precondition: legacy off mode exhibits contract mismatch because outer
	// is read from its own fields while the contract reads its members.
	if offRep.MembersContractMismatch == 0 {
		t.Fatalf("precondition failed: expected legacy off mode to detect members_contract_mismatch > 0, got 0")
	}

	onIn := baseInput
	onIn.ClaimsRead = exitline.ClaimsReadOn
	onRep := Run(onIn)
	if onRep.MembersContractMismatch != 0 {
		t.Fatalf("claims_read=on must yield members_contract_mismatch == 0, got %d (exits=%+v)", onRep.MembersContractMismatch, onRep.Exits)
	}
}

// TestExitAuditIndependentContractCatchesMemberBypass verifies that exitaudit
// derives the contract side independently from Line.Entries while evaluating
// the exit side from Line.ExitEntries: if an exit flattens or bypasses a class
// container (passing only the member without the class's user exclusion),
// MembersContractMismatch MUST be non-zero rather than silently passing.
func TestExitAuditIndependentContractCatchesMemberBypass(t *testing.T) {
	leaf := synthEntry("synth-ind-leaf", "Keep kiln vents clear during firing.")
	leaf.Claims = mustClaimsForEntry(t, leaf,
		entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeGlobal}}, Ss: entry.ClaimStated, D: true},
		[]entry.ClaimCoord{{S: entry.SrcAssistant, RK: "chats", Cls: string(entry.SessionDirectHuman), Ro: "user"}},
	)
	cls := synthEntry("synth-ind-cls", "Kiln venting discipline.")
	cls.Grain = entry.Class
	cls.Members = []string{leaf.ID}

	clsNotHere := settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
		At:        "2026-12-02T00:00:00Z",
		Type:      settle.ApplicabilityNotHere,
		Group:     cls.ID,
		Dimension: settle.CorrectionDimensionActor,
		Actor:     settle.ActorMain,
		By:        settle.ApplicabilityByUser,
		Basis:     settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: entry.SrcAssistant, Ref: "chats/synth-ind-u", Day: "2026-12-02", N: 1},
	})
	brokenLine := Line{
		ID:          "ov-synth-broken",
		Text:        cls.Text,
		Entries:     []string{cls.ID},  // independent contract side owns the class
		ExitEntries: []string{leaf.ID}, // broken exit dropped class and read member alone
	}
	rep := Run(Input{
		Today:      auditToday,
		ClaimsRead: exitline.ClaimsReadOn,
		Exits:      []Exit{perTurn(brokenLine)},
		Entries:    entriesOf(leaf, cls),
		Log:        []settle.ApplicabilityLogEvent{clsNotHere},
		GroupOf:    settle.DefaultCorrectionGroupID,
		PerTurn:    PerTurn{List: "legacy", Room: 1400},
	})
	if rep.MembersContractMismatch != 1 {
		t.Fatalf("independent contract side must catch broken exit member bypass: MembersContractMismatch=%d, want 1 (exits=%+v)",
			rep.MembersContractMismatch, rep.Exits)
	}
}
