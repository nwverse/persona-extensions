package settle

import (
	"errors"
	"reflect"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

func TestNormalizeMainSpaceNames(t *testing.T) {
	if got := NormalizeMainSpaceNames(nil); !reflect.DeepEqual(got, []string{"main"}) {
		t.Fatalf("empty names = %v, want [main]", got)
	}
	got := NormalizeMainSpaceNames([]string{" Main ", "home", "HOME", "main"})
	want := []string{"home", "main"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("normalized names = %v, want %v", got, want)
	}
}

func TestKnownProjectsFromKB(t *testing.T) {
	if got := KnownProjectsFromKB(nil); got != nil {
		t.Fatalf("empty KB projects = %v, want nil", got)
	}
	got := KnownProjectsFromKB([]entry.KBProject{
		{ID: "kb-1", Name: "Garden Beds", Aliases: []string{"beds", " "}},
		{ID: "kb-2", Name: " Pantry Shelves "},
	})
	want := []string{"kb-1", "Garden Beds", "beds", "kb-2", "Pantry Shelves"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("KnownProjectsFromKB = %v, want %v", got, want)
	}
}

func TestClaimsEffectiveValidTimeAndAllExpired(t *testing.T) {
	// 1. Mixed open group + expired group: union is open (nil), not expired.
	cMixed := buildClaims(t,
		obsSpec{
			key:  entry.ClaimKey{Sc: scProject("project-greenhouse"), Ss: entry.ClaimStated, T: &entry.ClaimTime{U: "2026-12-10"}},
			unit: "chats/synth-ev1a", day: "2026-12-01", rows: []entry.ClaimCoord{wsRow("project-greenhouse")},
		},
		obsSpec{
			key:  entry.ClaimKey{Sc: scProject("project-pantry"), Ss: entry.ClaimStated},
			unit: "chats/synth-ev1b", day: "2026-12-02", rows: []entry.ClaimCoord{wsRow("project-pantry")},
		},
	)
	vt, expired, notYet := ClaimsEffectiveValidTime(ReadClaims(cMixed, ClaimsContext{ID: "synth-ev-mixed"}), nil, "2026-12-15")
	if vt != nil || expired || notYet {
		t.Fatalf("mixed open+expired: vt=%+v expired=%v notYet=%v, want nil/false/false", vt, expired, notYet)
	}

	// 2. All groups expired at different dates: union takes max end and expires after max end.
	cBothEnd := buildClaims(t,
		obsSpec{
			key:  entry.ClaimKey{Sc: scProject("project-greenhouse"), Ss: entry.ClaimStated, T: &entry.ClaimTime{F: "2026-12-01", U: "2026-12-10"}},
			unit: "chats/synth-ev2a", day: "2026-11-28", rows: []entry.ClaimCoord{wsRow("project-greenhouse")},
		},
		obsSpec{
			key:  entry.ClaimKey{Sc: scProject("project-pantry"), Ss: entry.ClaimStated, T: &entry.ClaimTime{F: "2026-12-05", U: "2026-12-20"}},
			unit: "chats/synth-ev2b", day: "2026-12-02", rows: []entry.ClaimCoord{wsRow("project-pantry")},
		},
	)
	rBoth := ReadClaims(cBothEnd, ClaimsContext{ID: "synth-ev-both"})
	vt, expired, notYet = ClaimsEffectiveValidTime(rBoth, nil, "2026-12-15")
	wantVt := &entry.ValidTime{F: "2026-12-01", T: "2026-12-20"}
	if !reflect.DeepEqual(vt, wantVt) || expired || notYet {
		t.Fatalf("mid-window: vt=%+v expired=%v notYet=%v, want %+v/false/false", vt, expired, notYet, wantVt)
	}
	vt, expired, notYet = ClaimsEffectiveValidTime(rBoth, nil, "2026-12-20")
	if !reflect.DeepEqual(vt, wantVt) || !expired || notYet {
		t.Fatalf("past max end: vt=%+v expired=%v notYet=%v, want %+v/true/false", vt, expired, notYet, wantVt)
	}
	exp2, notYet2 := ClaimsAllExpired(rBoth, nil, "2026-12-20")
	if !exp2 || notYet2 {
		t.Fatalf("ClaimsAllExpired must match ClaimsEffectiveValidTime: expired=%v notYet=%v", exp2, notYet2)
	}

	// 3. Disjoint windows [Dec 1, Dec 10) and [Dec 20, Dec 30) at Dec 15:
	// union covers [Dec 1, Dec 30), and retirement must see notYetStarted (not expired).
	cDisjoint := buildClaims(t,
		obsSpec{
			key:  entry.ClaimKey{Sc: scProject("project-greenhouse"), Ss: entry.ClaimStated, T: &entry.ClaimTime{F: "2026-12-01", U: "2026-12-10"}},
			unit: "chats/synth-ev3a", day: "2026-11-28", rows: []entry.ClaimCoord{wsRow("project-greenhouse")},
		},
		obsSpec{
			key:  entry.ClaimKey{Sc: scProject("project-pantry"), Ss: entry.ClaimStated, T: &entry.ClaimTime{F: "2026-12-20", U: "2026-12-30"}},
			unit: "chats/synth-ev3b", day: "2026-12-02", rows: []entry.ClaimCoord{wsRow("project-pantry")},
		},
	)
	vt, expired, notYet = ClaimsEffectiveValidTime(ReadClaims(cDisjoint, ClaimsContext{ID: "synth-ev-disjoint"}), nil, "2026-12-15")
	if !reflect.DeepEqual(vt, &entry.ValidTime{F: "2026-12-01", T: "2026-12-30"}) || expired || !notYet {
		t.Fatalf("disjoint gap: vt=%+v expired=%v notYet=%v, want [Dec1,Dec30)/false/true", vt, expired, notYet)
	}

	// 4. Expired group reopened by a later direct sighting without time stance:
	// union becomes open (nil) and active.
	cReopened := buildClaims(t,
		obsSpec{
			key:  entry.ClaimKey{Ss: entry.ClaimStated, D: true, T: &entry.ClaimTime{U: "2026-12-10"}},
			unit: "chats/synth-ev4a", day: "2026-12-01", rows: []entry.ClaimCoord{mainRow()},
		},
		obsSpec{
			key:  entry.ClaimKey{Ss: entry.ClaimStated, D: true},
			unit: "chats/synth-ev4b", day: "2026-12-12", rows: []entry.ClaimCoord{mainRow()},
		},
	)
	vt, expired, notYet = ClaimsEffectiveValidTime(ReadClaims(cReopened, ClaimsContext{ID: "synth-ev-reopened"}), nil, "2026-12-15")
	if vt != nil || expired || notYet {
		t.Fatalf("reopened entry: vt=%+v expired=%v notYet=%v, want nil/false/false", vt, expired, notYet)
	}

	// 5. Initially open group later narrowed with an explicit end date:
	// union carries the later end date and expires after it.
	cLaterEnd := buildClaims(t,
		obsSpec{
			key:  entry.ClaimKey{Ss: entry.ClaimStated, D: true},
			unit: "chats/synth-ev5a", day: "2026-12-01", rows: []entry.ClaimCoord{mainRow()},
		},
		obsSpec{
			key:  entry.ClaimKey{Ss: entry.ClaimStated, D: true, T: &entry.ClaimTime{U: "2026-12-10"}},
			unit: "chats/synth-ev5b", day: "2026-12-05", rows: []entry.ClaimCoord{mainRow()},
		},
	)
	vt, expired, notYet = ClaimsEffectiveValidTime(ReadClaims(cLaterEnd, ClaimsContext{ID: "synth-ev-later-end"}), nil, "2026-12-15")
	if !reflect.DeepEqual(vt, &entry.ValidTime{T: "2026-12-10"}) || !expired || notYet {
		t.Fatalf("later end entry: vt=%+v expired=%v notYet=%v, want {T:2026-12-10}/true/false", vt, expired, notYet)
	}
}

func TestCheckHubSystemMappingAndFoldForWireForHub(t *testing.T) {
	for _, id := range []string{"", " ", "persona", "Persona"} {
		if err := CheckHubSystemMapping(id); err != nil {
			t.Fatalf("CheckHubSystemMapping(%q) unexpected error: %v", id, err)
		}
	}
	if err := CheckHubSystemMapping("other-hub"); !errors.Is(err, ErrHubSystemMismatch) {
		t.Fatalf("CheckHubSystemMapping(other-hub) = %v, want ErrHubSystemMismatch", err)
	}
	c := buildClaims(t, obsSpec{
		key:  entry.ClaimKey{Sc: scGlobal(), Ss: entry.ClaimStated, D: true},
		unit: "chats/synth-hub-map", day: "2026-12-01", rows: []entry.ClaimCoord{mainRow()},
	})
	r := ReadClaims(c, ClaimsContext{ID: "synth-hub-map"})
	wOK, err := FoldForWireForHub(r, nil, "2026-12-15", false, "persona")
	if err != nil || wOK.NoSend {
		t.Fatalf("FoldForWireForHub(persona) = (%+v, %v), want sendable without error", wOK, err)
	}
	wBad, err := FoldForWireForHub(r, nil, "2026-12-15", false, "other-hub")
	if !errors.Is(err, ErrHubSystemMismatch) || !wBad.NoSend {
		t.Fatalf("FoldForWireForHub(other-hub) = (%+v, %v), want NoSend + ErrHubSystemMismatch", wBad, err)
	}
}

func TestContractTopEntriesPrunesCoveredMembers(t *testing.T) {
	leaf := &entry.Entry{ID: "synth-leaf", Status: entry.Stable, Grain: entry.Action}
	inner := &entry.Entry{ID: "synth-inner", Status: entry.Stable, Grain: entry.Class, Members: []string{leaf.ID}}
	outer := &entry.Entry{ID: "synth-outer", Status: entry.Stable, Grain: entry.Abstract, Members: []string{inner.ID}}
	standalone := &entry.Entry{ID: "synth-alone", Status: entry.Stable, Grain: entry.Action}
	byID := map[string]*entry.Entry{
		leaf.ID:       leaf,
		inner.ID:      inner,
		outer.ID:      outer,
		standalone.ID: standalone,
	}
	lookup := func(id string) *entry.Entry { return byID[id] }

	// Flattened [outer, inner, leaf, standalone] contracts to [outer, standalone].
	got := ContractTopEntries([]*entry.Entry{outer, inner, leaf, standalone, leaf}, lookup)
	gotIDs := make([]string, len(got))
	for i, e := range got {
		gotIDs[i] = e.ID
	}
	wantIDs := []string{outer.ID, standalone.ID}
	if !reflect.DeepEqual(gotIDs, wantIDs) {
		t.Fatalf("ContractTopEntries = %v, want %v", gotIDs, wantIDs)
	}

	// Standalone leaf without its container stays intact.
	gotSolo := ContractTopEntries([]*entry.Entry{leaf, standalone}, lookup)
	if len(gotSolo) != 2 || gotSolo[0].ID != leaf.ID || gotSolo[1].ID != standalone.ID {
		t.Fatalf("ContractTopEntries(solo) = %+v, want [leaf, standalone]", gotSolo)
	}
}

func TestReadingHasUserPartialExclusion(t *testing.T) {
	c := buildClaims(t, obsSpec{
		key:  entry.ClaimKey{Sc: scGlobal(), Ss: entry.ClaimStated, D: true},
		unit: "chats/synth-upe", day: "2026-12-01", rows: []entry.ClaimCoord{mainRow()},
	})
	// 1. User place partial exclusion -> true, reason=where.
	userWhere := []ClaimsCorrection{{Event: ApplicabilityCorrection{
		ID: "u-w", At: "2026-12-02T00:00:00Z", Type: ApplicabilityNotHere,
		Dimension: CorrectionDimensionPlace, DirectUser: true,
		Place: &Place{System: SystemPersona, Project: "project-compost"},
	}}}
	rWhere := ReadClaims(c, ClaimsContext{ID: "synth-upe-w", Corrections: userWhere})
	if ok, reason := ReadingHasUserPartialExclusion(rWhere, userWhere, "2026-12-15"); !ok || reason != UserPartialExclusionWhere {
		t.Fatalf("user place exclusion = (%v, %q), want (true, %q)", ok, reason, UserPartialExclusionWhere)
	}

	// 2. User actor partial exclusion -> true, reason=who.
	userWho := []ClaimsCorrection{{Event: ApplicabilityCorrection{
		ID: "u-a", At: "2026-12-02T00:00:00Z", Type: ApplicabilityNotHere,
		Dimension: CorrectionDimensionActor, DirectUser: true, Actor: ActorWorker,
	}}}
	rWho := ReadClaims(c, ClaimsContext{ID: "synth-upe-a", Corrections: userWho})
	if ok, reason := ReadingHasUserPartialExclusion(rWho, userWho, "2026-12-15"); !ok || reason != UserPartialExclusionWho {
		t.Fatalf("user actor exclusion = (%v, %q), want (true, %q)", ok, reason, UserPartialExclusionWho)
	}

	// 3. Partial time expiry across groups (group 1 expired at 2026-12-10,
	// group 2 open at 2026-12-15) -> true, reason=user_partial_exclusion_when.
	cWhen := buildClaims(t,
		obsSpec{
			key:  entry.ClaimKey{Sc: scProject("project-compost"), Ss: entry.ClaimStated, D: true, T: &entry.ClaimTime{U: "2026-12-10"}},
			unit: "chats/synth-upe-t1", day: "2026-12-01", rows: []entry.ClaimCoord{wsRow("project-compost")},
		},
		obsSpec{
			key:  entry.ClaimKey{Sc: scProject("project-garden"), Ss: entry.ClaimStated, D: true},
			unit: "chats/synth-upe-t2", day: "2026-12-02", rows: []entry.ClaimCoord{wsRow("project-garden")},
		},
	)
	rWhen := ReadClaims(cWhen, ClaimsContext{ID: "synth-upe-t", KnownProjects: []string{"project-compost", "project-garden"}})
	if ok, reason := ReadingHasUserPartialExclusion(rWhen, nil, "2026-12-15"); !ok || reason != UserPartialExclusionWhen {
		t.Fatalf("partial time expiry = (%v, %q), want (true, %q)", ok, reason, UserPartialExclusionWhen)
	}

	// 4. Reading-grade-only restriction -> false (allowed to widen).
	readingWhere := []ClaimsCorrection{{
		Reading: true,
		Event: ApplicabilityCorrection{
			ID: "r-w", At: "2026-12-02T00:00:00Z", Type: ApplicabilityNotHere,
			Dimension: CorrectionDimensionPlace, DirectUser: false,
			Place: &Place{System: SystemPersona, Project: "project-compost"},
		},
	}}
	rReading := ReadClaims(c, ClaimsContext{ID: "synth-upe-r", Corrections: readingWhere})
	if ok, reason := ReadingHasUserPartialExclusion(rReading, readingWhere, "2026-12-15"); ok || reason != "" {
		t.Fatalf("reading-grade exclusion = (%v, %q), want (false, empty)", ok, reason)
	}
}
