package people

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
)

func synthPeopleClaims(t *testing.T, id string) *entry.Claims {
	t.Helper()
	c := entry.NewClaims()
	obs, err := entry.NewClaimObs(
		entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeGlobal}}, Ss: entry.ClaimStated, D: true},
		"", "", "chats/synth-ppl-"+id, "2026-12-01", false,
		[]entry.ClaimCoord{{S: "S1", Cls: string(entry.SessionDirectHuman), Au: string(entry.AuthDirectSelfStatement), Ro: "user"}},
	)
	if err != nil {
		t.Fatalf("NewClaimObs(%s): %v", id, err)
	}
	if _, err := c.Observe(obs); err != nil {
		t.Fatalf("Observe(%s): %v", id, err)
	}
	return c
}

func synthPeopleClaimsFixture(t *testing.T) (Input, []settle.ApplicabilityLogEvent) {
	t.Helper()
	makeFact := func(id, dim, text string) *entry.Entry {
		evs := []entry.Evidence{{
			Source: "S1", Ref: "chats/synth-ppl-" + id, Day: "2026-12-01", N: 1,
			Who: "person:p1", Quote: "synth-q-" + id,
			SessionClass: entry.SessionDirectHuman, Authority: entry.AuthDirectSelfStatement, Role: "user",
		}}
		cl := synthPeopleClaims(t, id)
		cl.SetSeen(evs)
		return &entry.Entry{
			ID: id, Facet: entry.People, Grain: entry.Class, Person: "person:p1",
			Part: entry.PartFact, Type: dim, Text: text, Status: entry.Stable,
			Count: 3, First: "2026-12-01", Last: "2026-12-10",
			Scopes:   []entry.Scope{{Kind: entry.ScopeGlobal}},
			Evidence: evs, Claims: cl,
		}
	}

	cExclWhen := makeFact("c-excl-when", "shared_focus", "Organizes winter bulb exchange")
	cWhenClaims := entry.NewClaims()
	obsW1, err := entry.NewClaimObs(
		entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "project-compost"}}, Ss: entry.ClaimStated, D: true, T: &entry.ClaimTime{U: "2026-12-10"}},
		"", "", "chats/synth-ppl-when-1", "2026-12-01", false,
		[]entry.ClaimCoord{{S: "S1", Ws: "project-compost", Cls: string(entry.SessionDirectHuman), Au: string(entry.AuthDirectSelfStatement), Ro: "user"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cWhenClaims.Observe(obsW1); err != nil {
		t.Fatal(err)
	}
	obsW2, err := entry.NewClaimObs(
		entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "project-garden"}}, Ss: entry.ClaimStated, D: true},
		"", "", "chats/synth-ppl-when-2", "2026-12-02", false,
		[]entry.ClaimCoord{{S: "S1", Ws: "project-garden", Cls: string(entry.SessionDirectHuman), Au: string(entry.AuthDirectSelfStatement), Ro: "user"}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cWhenClaims.Observe(obsW2); err != nil {
		t.Fatal(err)
	}
	cExclWhen.Evidence = []entry.Evidence{
		{Source: "S1", Ref: "chats/synth-ppl-when-1", Day: "2026-12-01", N: 1, Workspace: "project-compost", Who: "person:p1", Quote: "synth-q-when-1", SessionClass: entry.SessionDirectHuman, Authority: entry.AuthDirectSelfStatement, Role: "user"},
		{Source: "S1", Ref: "chats/synth-ppl-when-2", Day: "2026-12-02", N: 1, Workspace: "project-garden", Who: "person:p1", Quote: "synth-q-when-2", SessionClass: entry.SessionDirectHuman, Authority: entry.AuthDirectSelfStatement, Role: "user"},
	}
	cWhenClaims.SetSeen(cExclWhen.Evidence)
	cExclWhen.Claims = cWhenClaims

	entries := map[string]*entry.Entry{
		"c-keep":         makeFact("c-keep", "role", "Lead botanist for greenhouse trials"),
		"c-excl-all":     makeFact("c-excl-all", "responsibility", "Handles seasonal orchard inventory"),
		"c-excl-where":   makeFact("c-excl-where", "projects", "Coordinates compost bed rotation"),
		"c-excl-who":     makeFact("c-excl-who", "background", "Trained in alpine seed saving"),
		"c-excl-when":    cExclWhen,
		"c-reading-only": makeFact("c-reading-only", "interests", "Collects heirloom citrus cuttings"),
	}
	log := []settle.ApplicabilityLogEvent{
		settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
			At: "2026-12-02T00:00:00Z", Type: settle.ApplicabilityNotHere,
			Group: "c-excl-all", Dimension: settle.CorrectionDimensionPlace, All: true,
			By:    settle.ApplicabilityByUser,
			Basis: settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: "S1", Ref: "chats/u-1", Day: "2026-12-02", N: 1},
		}),
		settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
			At: "2026-12-02T00:01:00Z", Type: settle.ApplicabilityNotHere,
			Group: "c-excl-where", Dimension: settle.CorrectionDimensionPlace,
			Place: &settle.Place{System: settle.SystemPersona, Project: "project-compost"},
			By:    settle.ApplicabilityByUser,
			Basis: settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: "S1", Ref: "chats/u-2", Day: "2026-12-02", N: 1},
		}),
		settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
			At: "2026-12-02T00:02:00Z", Type: settle.ApplicabilityNotHere,
			Group: "c-excl-who", Dimension: settle.CorrectionDimensionActor, Actor: settle.ActorWorker,
			By:    settle.ApplicabilityByUser,
			Basis: settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: "S1", Ref: "chats/u-3", Day: "2026-12-02", N: 1},
		}),
		settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
			At: "2026-12-02T00:04:00Z", Type: settle.ApplicabilityNotHere,
			Group: "c-reading-only", Dimension: settle.CorrectionDimensionPlace,
			Place: &settle.Place{System: settle.SystemPersona, Project: "project-compost"},
			By:    settle.ApplicabilityByReading,
			Basis: settle.ApplicabilityBasis{Kind: settle.BasisDraftRuling, Ref: "draft/r-1", Day: "2026-12-02"},
		}),
	}
	in := Input{
		Entries: entries,
		Contacts: map[string]*entry.Contact{
			"person:p1": {Person: "person:p1", Name: "Lin Botanist", Score: 12, First: "2026-12-01", Last: "2026-12-10", PortraitTier: entry.PortraitTierFocus},
		},
		Today: "2026-12-15",
	}
	return in, log
}

func TestPeopleCardsClaimsReadOffAndShadowByteIdenticalAndOnOmitsUserExclusions(t *testing.T) {
	inOff, log := synthPeopleClaimsFixture(t)
	lookup := func(id string) *entry.Entry { return inOff.Entries[id] }
	corrIdx := settle.NewApplicabilityCorrectionIndex(log)

	inShadow := inOff
	inShadow.ClaimsSource = &exitline.ClaimsSource{
		Mode:              exitline.ClaimsReadShadow,
		Lookup:            lookup,
		Corrections:       log,
		CorrectionIndex:   corrIdx,
		CorrectionsLoaded: true,
		GroupOf:           settle.DefaultCorrectionGroupID,
	}

	expOff := ExportPersonPortraits(inOff, 5, "en")
	expShadow := ExportPersonPortraits(inShadow, 5, "en")
	bOff, err := json.Marshal(expOff)
	if err != nil {
		t.Fatal(err)
	}
	bShadow, err := json.Marshal(expShadow)
	if err != nil {
		t.Fatal(err)
	}
	if string(bOff) != string(bShadow) {
		t.Fatalf("shadow person portraits must be byte-identical to off:\noff:    %s\nshadow: %s", bOff, bShadow)
	}
	if len(expOff) != 1 || len(expOff[0].Facts) != 6 {
		t.Fatalf("precondition: off/shadow must include all 6 facts, got %+v", expOff)
	}
	wantOffFacts := []string{
		"Collects heirloom citrus cuttings",
		"Coordinates compost bed rotation",
		"Handles seasonal orchard inventory",
		"Lead botanist for greenhouse trials",
		"Organizes winter bulb exchange",
		"Trained in alpine seed saving",
	}
	gotShadowFacts := slices.Clone(expShadow[0].Facts)
	slices.Sort(gotShadowFacts)
	if !reflect.DeepEqual(gotShadowFacts, wantOffFacts) {
		t.Fatalf("shadow facts = %v, want literal %v", gotShadowFacts, wantOffFacts)
	}

	// Under claims_read=on: person cards are context-unaware, so entries excluded
	// everywhere OR carrying any user-grade partial exclusion (where/who/when)
	// MUST be omitted and counted in ClaimsAudit, while c-keep and reading-grade-only
	// c-reading-only remain included.
	audit := &ClaimsFilterAudit{}
	inOn := inOff
	inOn.ClaimsSource = &exitline.ClaimsSource{
		Mode:              exitline.ClaimsReadOn,
		Lookup:            lookup,
		Corrections:       log,
		CorrectionIndex:   corrIdx,
		CorrectionsLoaded: true,
		GroupOf:           settle.DefaultCorrectionGroupID,
		KnownProjects:     []string{"project-compost", "project-garden"},
	}
	inOn.ClaimsAudit = audit
	expOn := ExportPersonPortraits(inOn, 5, "en")
	if len(expOn) != 1 {
		t.Fatalf("expected 1 person portrait under on, got %d", len(expOn))
	}
	gotCardJSON, err := json.Marshal(expOn[0])
	if err != nil {
		t.Fatal(err)
	}
	gotCardText := string(gotCardJSON)

	// Excluded texts MUST NOT appear anywhere in the exported portrait card.
	for _, forbidden := range []string{
		"Handles seasonal orchard inventory",
		"Coordinates compost bed rotation",
		"Trained in alpine seed saving",
		"Organizes winter bulb exchange",
	} {
		if strings.Contains(gotCardText, forbidden) {
			t.Fatalf("claims_read=on person portrait leaked excluded entry %q:\n%s", forbidden, gotCardText)
		}
	}
	// Allowed texts (unexcluded + reading-grade-only) MUST remain present.
	wantFacts := []string{
		"Lead botanist for greenhouse trials",
		"Collects heirloom citrus cuttings",
	}
	gotFacts := slices.Clone(expOn[0].Facts)
	slices.Sort(gotFacts)
	slices.Sort(wantFacts)
	if !reflect.DeepEqual(gotFacts, wantFacts) {
		t.Fatalf("on person portrait facts = %v, want %v", gotFacts, wantFacts)
	}

	// Audit records exact counts, reasons, and IDs with zero entry text.
	wantReasons := map[string]int{
		settle.FoldNoSendExcludedEverywhere: 1,
		settle.UserPartialExclusionWhere:    1,
		settle.UserPartialExclusionWho:      1,
		settle.UserPartialExclusionWhen:     1,
	}
	if audit.Total != 4 || !reflect.DeepEqual(audit.ByReason, wantReasons) {
		t.Fatalf("ClaimsFilterAudit = (total=%d byReason=%+v), want (4, %+v)", audit.Total, audit.ByReason, wantReasons)
	}
	gotIDs := slices.Clone(audit.ExcludedIDs)
	slices.Sort(gotIDs)
	wantIDs := []string{"c-excl-all", "c-excl-when", "c-excl-where", "c-excl-who"}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("ClaimsFilterAudit.ExcludedIDs = %v, want %v", gotIDs, wantIDs)
	}
	auditJSON, _ := json.Marshal(audit)
	for _, forbidden := range []string{"orchard", "compost", "alpine", "dahlia", "bulb"} {
		if strings.Contains(string(auditJSON), forbidden) {
			t.Fatalf("ClaimsFilterAudit leaked raw text %q: %s", forbidden, auditJSON)
		}
	}
}
