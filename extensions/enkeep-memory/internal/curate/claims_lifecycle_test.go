package curate

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/stub"
)

func TestClaimsSeedNewUpdateAndConservativeLegacy(t *testing.T) {
	now := "2026-12-06T09:00:00Z"
	today := "2026-12-06"

	// 1. Persona seed with empty Scope -> ss=defaulted (reads unknown, not unlimited).
	scEmpty, _ := seedScopes("")
	itEmpty := SeedItem{
		ID:        "s-empty",
		Kind:      "rule",
		Text:      "rinse greenhouse trays before seeding",
		Scope:     "",
		Confirmed: "2026-12-01",
	}
	eEmpty := seedNew("persona", itEmpty, entry.Interaction, scEmpty, nil, entry.SeedTrustUserConfirmed, "", now, today)
	if !eEmpty.ScopeDefaulted {
		t.Fatal("empty seed scope must set ScopeDefaulted=true")
	}
	if eEmpty.Claims == nil || len(eEmpty.Claims.G) != 1 {
		t.Fatalf("expected 1 claim group on confirmed seed, got %+v", eEmpty.Claims)
	}
	gEmpty := eEmpty.Claims.G[0]
	if gEmpty.K.Ss != entry.ClaimDefaulted || gEmpty.K.B != entry.ClaimBornSeedConfirmed || gEmpty.K.D {
		t.Fatalf("empty seed key = %+v, want ss=defaulted b=seed_confirmed d=false", gEmpty.K)
	}
	if len(gEmpty.U) != 1 || gEmpty.U[0].R != "seed/persona/s-empty" {
		t.Fatalf("seed unit ref = %+v, want seed/persona/s-empty", gEmpty.U)
	}
	if !settle.ClaimGroupLegacyDefaultGlobal(gEmpty) {
		t.Fatal("empty-scope seed group (ss=defaulted) must read as unknown (LegacyDefaultGlobal=true)")
	}

	// 2. Persona seed with explicit Scope="global" -> ss=stated, b=seed_confirmed, persona system -> unlimited.
	scGlobal, _ := seedScopes("global")
	itPersonaGlobal := SeedItem{
		ID:        "s-global",
		Kind:      "rule",
		Text:      "label greenhouse seed trays by sow date",
		Scope:     "global",
		Confirmed: "2026-12-01",
	}
	eGlobal := seedNew("persona", itPersonaGlobal, entry.Interaction, scGlobal, nil, entry.SeedTrustUserConfirmed, "", now, today)
	if eGlobal.ScopeDefaulted {
		t.Fatal("explicit global seed must have ScopeDefaulted=false")
	}
	gGlobal := eGlobal.Claims.G[0]
	if gGlobal.K.Ss != entry.ClaimStated || gGlobal.K.B != entry.ClaimBornSeedConfirmed || gGlobal.K.D {
		t.Fatalf("explicit persona global seed key = %+v, want ss=stated b=seed_confirmed d=false", gGlobal.K)
	}
	if settle.ClaimGroupLegacyDefaultGlobal(gGlobal) {
		t.Fatal("explicit global persona confirmed seed must read as unlimited (LegacyDefaultGlobal=false)")
	}

	// 3. External-platform seed with explicit Scope="global" -> ss=stated, b=seed_confirmed, d=false -> unknown.
	eExternal := seedNew("oldnotebook", itPersonaGlobal, entry.Interaction, scGlobal, nil, entry.SeedTrustUserConfirmed, "", now, today)
	gExt := eExternal.Claims.G[0]
	if gExt.K.D {
		t.Fatalf("seed group must never set d=true (would bypass system check): %+v", gExt.K)
	}
	if !settle.ClaimGroupLegacyDefaultGlobal(gExt) {
		t.Fatal("external-platform confirmed seed must stay unknown (LegacyDefaultGlobal=true)")
	}

	// 4. Legacy seed (Claims==nil, empty vs global indistinguishable) freezes as ss=legacy -> stays unknown.
	legacySeed := eGlobal.Clone()
	legacySeed.Claims = nil
	lc, err := entry.LegacyClaims(legacySeed, entry.ClaimBirthChannel(legacySeed))
	if err != nil {
		t.Fatalf("LegacyClaims on legacy seed: %v", err)
	}
	if !settle.ClaimGroupLegacyDefaultGlobal(lc.G[0]) {
		t.Fatal("legacy seed frozen group must stay conservative (LegacyDefaultGlobal=true)")
	}

	// 5. updateSeed refreshes scope/text and keeps Claims readable.
	c, _ := newCurator(t, &stub.Model{}, "shadow")
	c.St.Lock()
	c.St.S.Entries[eEmpty.ID] = eEmpty
	scProj, _ := seedScopes("project:Greenhouse")
	itUpdated := itEmpty
	itUpdated.Scope = "project:Greenhouse"
	itUpdated.Text = "rinse greenhouse trays in warm water before seeding"
	c.updateSeed(eEmpty, itUpdated, scProj, nil, entry.SeedTrustUserConfirmed, "2026-12-07T09:00:00Z", "2026-12-07")
	c.St.Unlock()

	if eEmpty.Claims == nil || len(eEmpty.Claims.G) != 1 || eEmpty.Claims.G[0].K.Sc[0].K != entry.ScopeProject {
		t.Fatalf("updateSeed did not refresh Claims group: %+v", eEmpty.Claims)
	}
	if ok, why := eEmpty.Claims.ReadableFor(eEmpty.Evidence); !ok {
		t.Fatalf("updated seed Claims not readable: %s", why)
	}
}

func TestClaimsProposalHighLeverageUpdatesClaimsAndSeen(t *testing.T) {
	c, _ := newCurator(t, &stub.Model{}, "shadow")
	c.Now = func() time.Time { return time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC) }
	c.St.Lock()
	defer c.St.Unlock()

	for _, kind := range []string{"portrait_fact", "guardrail_new"} {
		e := &entry.Entry{
			ID:     "e-prop-" + kind,
			Facet:  entry.Persona,
			Grain:  entry.Class,
			Text:   "store dried herbs in dark glass jars (" + kind + ")",
			Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "Pantry"}},
			Status: entry.Candidate,
			Origin: entry.Seed,
			Seed:   &entry.SeedInfo{Source: "persona", ID: "sp-" + kind, Kind: "fact"},
		}
		c.St.S.Entries[e.ID] = e
		p := &store.Proposal{ID: "K-" + kind, Kind: kind}
		if err := c.applyHighLeverage(p, Change{EntryID: e.ID}, "r-prop", false); err != nil {
			t.Fatalf("applyHighLeverage(%s): %v", kind, err)
		}
		got := c.St.S.Entries[e.ID]
		if got.Claims == nil || !got.Claims.HasUnit("proposal/"+p.ID) {
			t.Fatalf("proposal %s did not record proposal unit in Claims: %+v", kind, got.Claims)
		}
		if ok, why := got.Claims.ReadableFor(got.Evidence); !ok {
			t.Fatalf("proposal %s Claims not readable: %s", kind, why)
		}
	}
}

func TestClaimsForgetTrimmedUnitColdArchiveAndMonotonicCount(t *testing.T) {
	c, _ := newCurator(t, &stub.Model{}, "shadow")
	c.St.Lock()

	// 1. Entry with 65 sightings: chats/orchard-001 rotates out of Evidence (60-row cap)
	//    but stays inside Claims. Forgetting "orchard" must still scrub Claims & keep Count=65!
	sc := []entry.Scope{{Kind: entry.ScopeProject, Name: "Greenhouse"}}
	var trimID string
	for i := 1; i <= 65; i++ {
		month := 10
		dayNum := i
		if i > 31 {
			month = 11
			dayNum = i - 31
		}
		if dayNum > 30 {
			month = 12
			dayNum -= 30
		}
		day := fmt.Sprintf("2026-%02d-%02d", month, dayNum)
		ref := fmt.Sprintf("chats/garden-%03d", i)
		if i == 1 {
			ref = "chats/orchard-001"
		}
		trimID = c.Observe(synthGardenObsEntry("prune tomato suckers every week", ref, day, sc, false, nil), "r-trim")
	}

	// 2. Seed (Class grain) entry that also absorbed a behavior sighting (Count=2).
	//    Forgetting the behavior sighting MUST NOT drop Seed.Count from 2 to 1!
	seed := seedNew("persona", SeedItem{
		ID:        "s-count",
		Kind:      "rule",
		Text:      "wash garden shears after pruning",
		Scope:     "global",
		Confirmed: "2026-11-01",
	}, entry.Interaction, []entry.Scope{{Kind: entry.ScopeGlobal}}, nil, entry.SeedTrustUserConfirmed, "", "2026-11-01T08:00:00Z", "2026-11-01")
	seed.Evidence = append(seed.Evidence, entry.Evidence{
		Source: entry.SrcChat,
		Ref:    "chats/orchard-001",
		Day:    "2026-11-05",
		N:      2,
		Who:    entry.WhoSelf,
		Role:   "user",
		Quote:  "wash garden shears after pruning",
	})
	seed.Count = 2
	seed.Claims = nil // simulate pre-claims seed with mixed behavior row before freeze
	c.St.S.Entries[seed.ID] = seed

	// 3. Also write an archive/entries-cold.jsonl line holding chats/orchard-001 in Claims only.
	coldDir := filepath.Join(c.St.Dir, "archive")
	if err := os.MkdirAll(coldDir, 0o700); err != nil {
		t.Fatal(err)
	}
	coldClaims := entry.NewClaims()
	coldObs1, _ := entry.NewClaimObs(
		entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "Greenhouse"}}, Ss: entry.ClaimStated, D: true},
		"", "", "chats/orchard-001", "2026-10-01", false, syntheticGardenCoord("greenhouse"),
	)
	coldObs2, _ := entry.NewClaimObs(
		entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "Greenhouse"}}, Ss: entry.ClaimStated, D: true},
		"", "", "chats/library-keep", "2026-10-02", false, syntheticGardenCoord("library"),
	)
	_, _ = coldClaims.Observe(coldObs1)
	_, _ = coldClaims.Observe(coldObs2)
	coldEv := []entry.Evidence{{Source: entry.SrcChat, Ref: "chats/library-keep", Day: "2026-10-02", N: 1, Who: entry.WhoSelf, Role: "user", Quote: "keep me"}}
	coldClaims.SetSeen(coldEv)
	coldLine, _ := json.Marshal(&entry.Entry{
		ID:       "e-cold-archive-garden",
		Facet:    entry.Interaction,
		Grain:    entry.Action,
		Text:     "archive entry holding rotated unit in claims",
		Origin:   entry.Behavior,
		Evidence: coldEv,
		Claims:   coldClaims,
	})
	coldPath := filepath.Join(coldDir, "entries-cold.jsonl")
	if err := os.WriteFile(coldPath, append(coldLine, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := c.St.Save(); err != nil {
		t.Fatal(err)
	}
	c.St.Unlock()

	if _, err := c.Forget("orchard"); err != nil {
		t.Fatalf("Forget(orchard): %v", err)
	}

	// Verify trimmed entry scrubbed orchard-001 from Claims, stayed readable, and kept Count=65.
	gotTrim := c.St.S.Entries[trimID]
	if gotTrim.Claims.HasUnit("chats/orchard-001") {
		t.Fatal("trimmed-out forgotten unit still present in Claims")
	}
	if !gotTrim.Claims.HasUnit("chats/garden-065") {
		t.Fatal("unrelated unit wrongly removed from Claims")
	}
	if gotTrim.Count != 65 {
		t.Fatalf("Action Count dropped on forget: got %d, want 65", gotTrim.Count)
	}
	if ok, why := gotTrim.Claims.ReadableFor(gotTrim.Evidence); !ok {
		t.Fatalf("Claims not readable after forget: %s", why)
	}

	// Verify Seed (Class) entry kept Count=2 so LegacyClaims computes Tr=1 and clears b!
	gotSeed := c.St.S.Entries[seed.ID]
	if gotSeed.Count != 2 {
		t.Fatalf("Seed Class Count dropped on forget: got %d, want 2", gotSeed.Count)
	}
	lcSeed, err := entry.LegacyClaims(gotSeed, entry.ClaimBirthChannel(gotSeed))
	if err != nil {
		t.Fatal(err)
	}
	if lcSeed.G[0].Tr != 1 || lcSeed.G[0].K.B != "" {
		t.Fatalf("Seed frozen after forgetting mixed behavior row must have Tr=1 and B=\"\", got Tr=%d B=%q", lcSeed.G[0].Tr, lcSeed.G[0].K.B)
	}

	// Verify event log contains zero trace of orchard-001 in ClObs/ClSet/Entry.Claims and replays identically.
	rawEvents, err := os.ReadFile(filepath.Join(c.St.Dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawEvents), "orchard-001") {
		t.Fatal("events.jsonl still references forgotten unit orchard-001")
	}
	evs, err := c.St.Events()
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := ReplayEntries(evs)
	if err != nil {
		t.Fatal(err)
	}
	assertClaimsByteEqual(t, "Forget replay", replayed[trimID].Claims, gotTrim.Claims)

	// Verify archive/entries-cold.jsonl scrubbed orchard-001 from Claims and updated Seen.
	coldRaw, err := os.ReadFile(coldPath)
	if err != nil {
		t.Fatal(err)
	}
	var gotCold entry.Entry
	if err := json.Unmarshal(coldRaw, &gotCold); err != nil {
		t.Fatal(err)
	}
	if gotCold.Claims.HasUnit("chats/orchard-001") || !gotCold.Claims.HasUnit("chats/library-keep") {
		t.Fatalf("archive/entries-cold.jsonl did not scrub Claims cleanly: %+v", gotCold.Claims)
	}
	if ok, why := gotCold.Claims.ReadableFor(gotCold.Evidence); !ok {
		t.Fatalf("cold archive Claims not readable after scrub: %s", why)
	}
}

func TestClaimsMigrateNeverDecreasesCount(t *testing.T) {
	c, _ := newCurator(t, &stub.Model{}, "shadow")
	c.St.Lock()
	defer c.St.Unlock()

	c.St.S.Patterns["pat-garden"] = &store.Pattern{
		ID:         "pat-garden",
		Name:       "MorningWatering",
		Dimension:  "沟通",
		Definition: "water greenhouse seedlings before sunrise",
		Count:      7,
		Inherited:  9,
		Status:     "habitual",
		FirstSeen:  "2026-10-01",
		LastSeen:   "2026-11-15",
		Prior: []store.Evidence{
			{Chat: "chats/garden-club", Day: "2026-10-01", N: 1, Speaker: "gardener", Role: "user", Quote: "water seedlings early"},
		},
	}
	c.St.S.Rules["rule-library"] = &store.Rule{
		ID:        "rule-library",
		Text:      "return botanical books to the north shelf",
		Scope:     "global",
		Count:     5,
		Status:    "active",
		FirstSeen: "2026-10-01",
		LastSeen:  "2026-11-15",
		Evidence: []store.Evidence{
			{Chat: "chats/library-desk", Day: "2026-10-01", N: 1, Speaker: "librarian", Role: "user", Quote: "north shelf"},
		},
	}
	if _, err := c.Migrate(); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	var sawPat, sawRule bool
	for _, e := range c.St.S.Entries {
		switch e.Text {
		case "water greenhouse seedlings before sunrise":
			sawPat = true
			if e.Count < 9 {
				t.Fatalf("migrated pattern Count dropped: got %d, want >= 9", e.Count)
			}
		case "return botanical books to the north shelf":
			sawRule = true
			if e.Count < 5 {
				t.Fatalf("migrated rule Count dropped: got %d, want >= 5", e.Count)
			}
		}
	}
	if !sawPat || !sawRule {
		t.Fatalf("missing migrated entries: sawPat=%v sawRule=%v", sawPat, sawRule)
	}
}

func TestClaimsLiveDeltaDrainAndNightlyRereadOverride(t *testing.T) {
	c, _ := newCurator(t, &stub.Model{}, "shadow")
	c.Now = func() time.Time { return time.Date(2026, 12, 6, 14, 0, 0, 0, time.UTC) }
	c.St.Lock()

	// Daytime fast-path writes an entry carrying Claims into LiveDelta.
	fastEntry := synthGardenObsEntry("check kitchen compost bin nightly", "chats/kitchen-notes", "2026-12-06", []entry.Scope{{Kind: entry.ScopeProject, Name: "Pantry"}}, false, nil)
	fastEntry.ID = EntryID(fastEntry.Facet, fastEntry.Grain, fastEntry.Text, "")
	initNewEntryClaims(fastEntry)

	ok := c.applyLiveDeltaFastObserveLocked(store.LiveDeltaEvent{
		Seq:     1,
		EventID: "ld-kitchen-1",
		Kind:    store.LiveDeltaFastObserve,
		At:      "2026-12-06T14:00:00Z",
		Day:     "2026-12-06",
		RunID:   "fast-1",
		Entry:   fastEntry,
	}, nil)
	if !ok {
		t.Fatal("applyLiveDeltaFastObserveLocked returned false")
	}
	got := c.St.S.Entries[fastEntry.ID]
	if got == nil || got.Claims == nil || !got.Claims.HasUnitDay("chats/kitchen-notes", "2026-12-06") {
		t.Fatalf("fast-path drain did not persist Claims: %+v", got)
	}

	// Nightly authoritative pass begins and runs forgetClaimsForUnitDayOnce on (chats/kitchen-notes, 2026-12-06).
	c.beginDailyClaimsReread("2026-12-06", "daily/21", "rules/5", "daily-2026-12-06")
	c.forgetClaimsForUnitDayOnce("chats/kitchen-notes", "2026-12-06")
	if got = c.St.S.Entries[fastEntry.ID]; got.Claims.HasUnitDay("chats/kitchen-notes", "2026-12-06") {
		t.Fatal("nightly authoritative pass did not forget daytime fast-path sighting")
	}
	if ok, why := got.Claims.ReadableFor(got.Evidence); !ok {
		t.Fatalf("Claims must stay readable after nightly forget (preventing legacy fallback resurrection): %s", why)
	}

	// Nightly authoritative pass inserts updated wording/scope for the same entry.
	c.Observe(synthGardenObsEntry("check kitchen compost bin nightly", "chats/kitchen-notes", "2026-12-06", []entry.Scope{{Kind: entry.ScopeProject, Name: "Bakehouse"}}, true, nil), "daily-2026-12-06")
	// Second part of the same unit in the same round MUST NOT forget part 1's new group.
	c.forgetClaimsForUnitDayOnce("chats/kitchen-notes", "2026-12-06")
	c.finishClaimsReread()
	c.St.Unlock()

	final := c.St.S.Entries[fastEntry.ID]
	if len(final.Claims.G) != 1 || final.Claims.G[0].K.Sc[0].N != "bakehouse" || final.Claims.G[0].K.T == nil || !final.Claims.G[0].K.T.Lt {
		t.Fatalf("expected only authoritative nightly Bakehouse+lt group, got %+v", final.Claims.G)
	}
	if c.St.S.ClaimsReread != nil {
		t.Fatalf("ClaimsReread must be cleared on finishClaimsReread, got %v", c.St.S.ClaimsReread)
	}
}
