package curate

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// memClaimsBank is a synthetic hot+cold claimsBank for verifying all four
// rules of the day re-read contract before wiring Entry.Claims into Curator.
type memClaimsBank struct {
	hot     map[string]*entry.Claims
	cold    map[string]*entry.Claims
	faulted []string
	forgets []string
}

func newMemClaimsBank() *memClaimsBank {
	return &memClaimsBank{
		hot:  map[string]*entry.Claims{},
		cold: map[string]*entry.Claims{},
	}
}

func (b *memClaimsBank) ensureHot(id string) *entry.Claims {
	c := b.hot[id]
	if c == nil {
		if cc, ok := b.cold[id]; ok {
			c = cc
			b.hot[id] = c
			delete(b.cold, id)
			b.faulted = append(b.faulted, id)
		} else {
			c = entry.NewClaims()
			b.hot[id] = c
		}
	}
	return c
}

func (b *memClaimsBank) RangeClaims(fn func(id string, c *entry.Claims) error) error {
	for id, c := range b.hot {
		if err := fn(id, c); err != nil {
			return err
		}
	}
	for id, c := range b.cold {
		if _, inHot := b.hot[id]; inHot {
			continue
		}
		if err := fn(id, c); err != nil {
			return err
		}
	}
	return nil
}

func (b *memClaimsBank) LoadClaims(id string) (*entry.Claims, error) {
	if c, ok := b.hot[id]; ok {
		return c, nil
	}
	if c, ok := b.cold[id]; ok {
		b.hot[id] = c
		delete(b.cold, id)
		b.faulted = append(b.faulted, id)
		return c, nil
	}
	return nil, nil
}

func (b *memClaimsBank) AfterForget(id, unit, day string, c *entry.Claims) error {
	b.forgets = append(b.forgets, fmt.Sprintf("%s|%s|%s", id, unit, day))
	return nil
}

func (b *memClaimsBank) observe(t *testing.T, id string, raw entry.ClaimKey, sit, exc, unit, day string, rows []entry.ClaimCoord) {
	t.Helper()
	obs, err := entry.NewClaimObs(raw, sit, exc, unit, day, false, rows)
	if err != nil {
		t.Fatalf("NewClaimObs(%s, %s, %s): %v", id, unit, day, err)
	}
	c := b.ensureHot(id)
	if _, err := c.Observe(obs); err != nil {
		t.Fatalf("Observe(%s): %v", id, err)
	}
}

func syntheticGardenCoord(space string) []entry.ClaimCoord {
	return []entry.ClaimCoord{{
		S:   entry.SrcChat,
		Sp:  space,
		Cls: string(entry.SessionDirectHuman),
	}}
}

// Rule 1: Authoritative re-read forgets stale groups/entries for (unit, day)
// before inserting new observations, including 0-observation re-reads.
func TestClaimsRereadRule1ForgetBeforeInsert(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	bank := newMemClaimsBank()

	keyOld := entry.ClaimKey{
		Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "Greenhouse"}},
		Ss: entry.ClaimStated,
		D:  true,
	}
	keyNew := entry.ClaimKey{
		Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "Conservatory"}},
		Ss: entry.ClaimStated,
		D:  true,
	}
	keyDropped := entry.ClaimKey{
		Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "ToolShed"}},
		Ss: entry.ClaimStated,
		D:  true,
	}

	// Prior pass wrote two entries on (chats/garden-club, 2026-12-05), plus one
	// sighting on an earlier day (2026-12-04) that must survive re-reading Dec 05.
	bank.observe(t, "e-water", keyOld, "morning mist", "", "chats/garden-club", "2026-12-05", syntheticGardenCoord("greenhouse"))
	bank.observe(t, "e-water", keyOld, "morning mist", "", "chats/garden-club", "2026-12-04", syntheticGardenCoord("greenhouse"))
	bank.observe(t, "e-dropped", keyDropped, "lock shed", "", "chats/garden-club", "2026-12-05", syntheticGardenCoord("shed"))

	roundKey := claimsDailyRoundKey("2026-12-05", "daily/21", "r1", true)
	pass, err := newClaimsRereadPass(st.S, roundKey, "2026-12-05", bank)
	if err != nil {
		t.Fatal(err)
	}

	// Re-read (chats/garden-club, 2026-12-05): phrasing on e-water changed to
	// keyNew, and e-dropped was not extracted at all.
	didForget, affected, err := pass.ForgetUnitDayOnce("chats/garden-club", "2026-12-05")
	if err != nil {
		t.Fatal(err)
	}
	if !didForget {
		t.Fatal("expected first ForgetUnitDayOnce in round to run")
	}
	sort.Strings(affected)
	if !reflect.DeepEqual(affected, []string{"e-dropped", "e-water"}) {
		t.Fatalf("affected = %v, want [e-dropped e-water]", affected)
	}

	// Insert only the new reading for e-water.
	bank.observe(t, "e-water", keyNew, "morning mist", "", "chats/garden-club", "2026-12-05", syntheticGardenCoord("greenhouse"))
	pass.RecordObserved("e-water", "chats/garden-club", "2026-12-05")
	pass.Finish()

	// e-dropped lost its only sighting on Dec 05 and now has 0 groups.
	if len(bank.hot["e-dropped"].G) != 0 {
		t.Fatalf("e-dropped should have 0 groups after re-read, got %+v", bank.hot["e-dropped"].G)
	}
	// e-water keeps Dec 04 under keyOld and has ONLY Dec 05 under keyNew (never both on Dec 05).
	ew := bank.hot["e-water"]
	if len(ew.G) != 2 {
		t.Fatalf("e-water expected 2 groups (Dec 04 old + Dec 05 new), got %d", len(ew.G))
	}
	if !ew.HasUnitDay("chats/garden-club", "2026-12-04") || !ew.HasUnitDay("chats/garden-club", "2026-12-05") {
		t.Fatal("e-water missing expected days")
	}
	for _, g := range ew.G {
		if g.K.Sc[0].N == "greenhouse" {
			if g.LastDay() != "2026-12-04" || g.Sightings() != 1 {
				t.Fatalf("old group should hold only Dec 04, got last=%s sightings=%d", g.LastDay(), g.Sightings())
			}
		} else if g.K.Sc[0].N == "conservatory" {
			if g.FirstDay() != "2026-12-05" || g.LastDay() != "2026-12-05" || g.Sightings() != 1 {
				t.Fatalf("new group should hold only Dec 05, got first=%s last=%s sightings=%d", g.FirstDay(), g.LastDay(), g.Sightings())
			}
		} else {
			t.Fatalf("unexpected scope in group: %+v", g.K.Sc)
		}
	}

	// A 0-observation re-read of Dec 05 clears e-water's Dec 05 group completely.
	roundKey2 := claimsDailyRoundKey("2026-12-05", "daily/21", "r2", true)
	pass2, err := newClaimsRereadPass(st.S, roundKey2, "2026-12-05", bank)
	if err != nil {
		t.Fatal(err)
	}
	didForget2, affected2, err := pass2.ForgetUnitDayOnce("chats/garden-club", "2026-12-05")
	if err != nil {
		t.Fatal(err)
	}
	if !didForget2 || !reflect.DeepEqual(affected2, []string{"e-water"}) {
		t.Fatalf("zero-obs re-read = (%v, %v), want (true, [e-water])", didForget2, affected2)
	}
	pass2.Finish()
	if bank.hot["e-water"].HasUnitDay("chats/garden-club", "2026-12-05") {
		t.Fatal("zero-observation re-read must leave no Dec 05 sighting")
	}
	if !bank.hot["e-water"].HasUnitDay("chats/garden-club", "2026-12-04") {
		t.Fatal("zero-observation re-read of Dec 05 must not disturb Dec 04")
	}
}

// Rule 2: Multi-part unit forgets only once per round, survives crash/pause
// checkpoint resume via state.json, omits claims_reread after normal Finish,
// and allows a subsequent round to forget again.
func TestClaimsRereadRule2OncePerRoundAndCheckpointResume(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	bank := newMemClaimsBank()
	keyStale := entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "OldCatalog"}}, Ss: entry.ClaimStated, D: true}
	keyPart1 := entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "LibraryEast"}}, Ss: entry.ClaimStated, D: true}
	keyPart2 := entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "LibraryWest"}}, Ss: entry.ClaimStated, D: true}

	// Seed a stale sighting from an earlier pass for (chats/library-desk, 2026-12-06).
	bank.observe(t, "e-stale", keyStale, "", "", "chats/library-desk", "2026-12-06", syntheticGardenCoord("library"))

	roundKey := claimsDailyRoundKey("2026-12-06", "daily/21", "r1", false)
	pass1, err := newClaimsRereadPass(st.S, roundKey, "2026-12-06", bank)
	if err != nil {
		t.Fatal(err)
	}

	// Part 1 of (chats/library-desk, 2026-12-06): forgets stale, inserts e-part1.
	didForget, affected, err := pass1.ForgetUnitDayOnce("chats/library-desk", "2026-12-06")
	if err != nil {
		t.Fatal(err)
	}
	if !didForget || !reflect.DeepEqual(affected, []string{"e-stale"}) {
		t.Fatalf("part 1 forget = (%v, %v), want (true, [e-stale])", didForget, affected)
	}
	bank.observe(t, "e-part1", keyPart1, "index shelves", "", "chats/library-desk", "2026-12-06", syntheticGardenCoord("library"))
	pass1.RecordObserved("e-part1", "chats/library-desk", "2026-12-06")

	// Also test brand-new unit with zero prior entries on part 1: marker must
	// still be set so part 2 does not wipe part 1's brand-new sighting.
	didForgetNew, affectedNew, err := pass1.ForgetUnitDayOnce("chats/kitchen-notes", "2026-12-06")
	if err != nil {
		t.Fatal(err)
	}
	if !didForgetNew || len(affectedNew) != 0 {
		t.Fatalf("brand-new unit part 1 = (%v, %v), want (true, [])", didForgetNew, affectedNew)
	}
	bank.observe(t, "e-kitchen-1", keyPart1, "stock flour", "", "chats/kitchen-notes", "2026-12-06", syntheticGardenCoord("kitchen"))
	pass1.RecordObserved("e-kitchen-1", "chats/kitchen-notes", "2026-12-06")

	// Simulate checkpoint save + process pause/crash BEFORE part 2 runs.
	pass1.Release()
	st.Lock()
	if err := st.Save(); err != nil {
		st.Unlock()
		t.Fatalf("checkpoint Save: %v", err)
	}
	st.Unlock()

	// Reopen state.json from disk as a fresh process.
	reopened, err := store.Open(dir)
	if err != nil {
		t.Fatalf("reopen after crash: %v", err)
	}
	if len(reopened.S.ClaimsReread[roundKey]) != 2 {
		t.Fatalf("restored ClaimsReread[%s] = %v, want 2 tokens", roundKey, reopened.S.ClaimsReread[roundKey])
	}

	// Resume same round for Part 2 of both units.
	passResumed, err := newClaimsRereadPass(reopened.S, roundKey, "2026-12-06", bank)
	if err != nil {
		t.Fatal(err)
	}
	didForgetP2, affectedP2, err := passResumed.ForgetUnitDayOnce("chats/library-desk", "2026-12-06")
	if err != nil {
		t.Fatal(err)
	}
	if didForgetP2 || len(affectedP2) != 0 {
		t.Fatalf("resumed part 2 must NOT re-forget: got (%v, %v)", didForgetP2, affectedP2)
	}
	bank.observe(t, "e-part2", keyPart2, "check returns", "", "chats/library-desk", "2026-12-06", syntheticGardenCoord("library"))
	passResumed.RecordObserved("e-part2", "chats/library-desk", "2026-12-06")

	didForgetKitchenP2, affectedKitchenP2, err := passResumed.ForgetUnitDayOnce("chats/kitchen-notes", "2026-12-06")
	if err != nil {
		t.Fatal(err)
	}
	if didForgetKitchenP2 || len(affectedKitchenP2) != 0 {
		t.Fatalf("resumed brand-new unit part 2 must NOT re-forget: got (%v, %v)", didForgetKitchenP2, affectedKitchenP2)
	}

	// Both Part 1 and Part 2 sightings survive; stale sighting stays gone.
	if len(bank.hot["e-stale"].G) != 0 {
		t.Fatal("stale entry should remain forgotten")
	}
	if !bank.hot["e-part1"].HasUnitDay("chats/library-desk", "2026-12-06") {
		t.Fatal("part 1 entry was wrongly wiped on resumed part 2")
	}
	if !bank.hot["e-part2"].HasUnitDay("chats/library-desk", "2026-12-06") {
		t.Fatal("part 2 entry missing")
	}
	if !bank.hot["e-kitchen-1"].HasUnitDay("chats/kitchen-notes", "2026-12-06") {
		t.Fatal("brand-new unit part 1 entry was wrongly wiped on part 2")
	}

	// Normal round completion clears ClaimsReread and omits it from state.json.
	passResumed.Finish()
	if reopened.S.ClaimsReread != nil {
		t.Fatalf("ClaimsReread should be nil after Finish, got %v", reopened.S.ClaimsReread)
	}
	reopened.Lock()
	if err := reopened.Save(); err != nil {
		reopened.Unlock()
		t.Fatalf("final Save: %v", err)
	}
	reopened.Unlock()
	raw, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "claims_reread") {
		t.Fatal("quiescent state.json must omit claims_reread after round finishes")
	}

	// A subsequent forced rerun on the same day runs ForgetUnitDayOnce cleanly.
	forceKey := claimsDailyRoundKey("2026-12-06", "daily/21", "r1", true)
	passForce, err := newClaimsRereadPass(reopened.S, forceKey, "2026-12-06", bank)
	if err != nil {
		t.Fatal(err)
	}
	didForgetForce, affectedForce, err := passForce.ForgetUnitDayOnce("chats/library-desk", "2026-12-06")
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(affectedForce)
	if !didForgetForce || !reflect.DeepEqual(affectedForce, []string{"e-part1", "e-part2"}) {
		t.Fatalf("subsequent forced rerun = (%v, %v), want (true, [e-part1 e-part2])", didForgetForce, affectedForce)
	}
	passForce.Finish()
}

// Rule 3: Nightly authoritative pass overriding daytime fast-path writes goes
// through the exact same ForgetUnitDayOnce path.
func TestClaimsRereadRule3NightlyOverridesFastPath(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	bank := newMemClaimsBank()
	keyFast := entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "Pantry"}}, Ss: entry.ClaimStated, D: true}
	keyNightly := entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "Bakehouse"}}, Ss: entry.ClaimStated, D: true}

	// Daytime fast-path writes incremental sighting directly (no day-forget).
	bank.observe(t, "e-fast-only", keyFast, "check oven", "", "chats/kitchen-notes", "2026-12-06", syntheticGardenCoord("kitchen"))
	bank.observe(t, "e-shared", keyFast, "check timer", "", "chats/kitchen-notes", "2026-12-06", syntheticGardenCoord("kitchen"))
	// Earlier day sighting on e-shared must remain untouched.
	bank.observe(t, "e-shared", keyNightly, "check timer", "", "chats/kitchen-notes", "2026-12-03", syntheticGardenCoord("kitchen"))

	// Nightly authoritative pass runs through ForgetUnitDayOnce.
	roundKey := claimsDailyRoundKey("2026-12-06", "daily/21", "r1", false)
	pass, err := newClaimsRereadPass(st.S, roundKey, "2026-12-06", bank)
	if err != nil {
		t.Fatal(err)
	}
	didForget, affected, err := pass.ForgetUnitDayOnce("chats/kitchen-notes", "2026-12-06")
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(affected)
	if !didForget || !reflect.DeepEqual(affected, []string{"e-fast-only", "e-shared"}) {
		t.Fatalf("nightly override forget = (%v, %v), want (true, [e-fast-only e-shared])", didForget, affected)
	}
	// Nightly pass writes authoritative reading only for e-shared (dropping fast-only false positive).
	bank.observe(t, "e-shared", keyNightly, "check timer", "", "chats/kitchen-notes", "2026-12-06", syntheticGardenCoord("kitchen"))
	pass.RecordObserved("e-shared", "chats/kitchen-notes", "2026-12-06")
	pass.Finish()

	if len(bank.hot["e-fast-only"].G) != 0 {
		t.Fatalf("fast-path-only entry must be wiped by nightly pass, got %+v", bank.hot["e-fast-only"].G)
	}
	es := bank.hot["e-shared"]
	if len(es.G) != 1 || es.G[0].K.Sc[0].N != "bakehouse" || es.G[0].Sightings() != 2 {
		t.Fatalf("e-shared should hold only authoritative bakehouse group across Dec 03 + Dec 06, got %+v", es.G)
	}
}

// Rule 4: Reverse index locates ALL entries holding (unit, day) across both
// hot and cold tiers without faulting in unrelated cold entries, matches full
// scan 100%, and stays fast on 5,000 synthetic entries.
func TestClaimsRereadRule4FindAllEntriesHotColdAndScale(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	bank := newMemClaimsBank()
	coord := syntheticGardenCoord("library")
	key := entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "ArchiveRoom"}}, Ss: entry.ClaimStated, D: true}

	// Build 5,000 synthetic entries: 4,000 hot + 1,000 cold across 500 units.
	// Target unit "chats/library-0042" on "2026-12-06" sits in 3 hot entries
	// and 2 cold entries; another cold entry holds the same unit on "2026-12-01"
	// and must NOT be faulted in during a targetDay="2026-12-06" pass.
	for i := 0; i < 4000; i++ {
		id := fmt.Sprintf("e-hot-%04d", i)
		unit := fmt.Sprintf("chats/library-%04d", i%500)
		day := fmt.Sprintf("2026-11-%02d", (i%28)+1)
		bank.observe(t, id, key, "", "", unit, day, coord)
	}
	for i := 0; i < 1000; i++ {
		id := fmt.Sprintf("e-cold-%04d", i)
		unit := fmt.Sprintf("chats/library-%04d", i%500)
		day := fmt.Sprintf("2026-10-%02d", (i%28)+1)
		c := entry.NewClaims()
		obs, err := entry.NewClaimObs(key, "", "", unit, day, false, coord)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Observe(obs); err != nil {
			t.Fatal(err)
		}
		bank.cold[id] = c
	}

	targetUnit := "chats/library-0042"
	targetDay := "2026-12-06"
	wantHits := []string{"e-cold-0042", "e-cold-0542", "e-hot-0042", "e-hot-0542", "e-hot-1042"}
	for _, id := range []string{"e-hot-0042", "e-hot-0542", "e-hot-1042"} {
		bank.observe(t, id, key, "", "", targetUnit, targetDay, coord)
	}
	for _, id := range []string{"e-cold-0042", "e-cold-0542"} {
		obs, err := entry.NewClaimObs(key, "", "", targetUnit, targetDay, false, coord)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := bank.cold[id].Observe(obs); err != nil {
			t.Fatal(err)
		}
	}
	// Extra cold entry on same unit but DIFFERENT day (must not be faulted in).
	obsOtherDay, err := entry.NewClaimObs(key, "", "", targetUnit, "2026-12-01", false, coord)
	if err != nil {
		t.Fatal(err)
	}
	cOther := entry.NewClaims()
	if _, err := cOther.Observe(obsOtherDay); err != nil {
		t.Fatal(err)
	}
	bank.cold["e-cold-other-day"] = cOther

	// Compare full scan vs index build + lookup timing.
	scanStart := time.Now()
	scanned, err := scanClaimsBankUnitDay(bank, targetUnit, targetDay)
	if err != nil {
		t.Fatal(err)
	}
	scanDur := time.Since(scanStart)
	if !reflect.DeepEqual(scanned, wantHits) {
		t.Fatalf("full scan = %v, want %v", scanned, wantHits)
	}

	roundKey := claimsDailyRoundKey(targetDay, "daily/21", "r1", false)
	idxStart := time.Now()
	pass, err := newClaimsRereadPass(st.S, roundKey, targetDay, bank)
	if err != nil {
		t.Fatal(err)
	}
	idxBuildDur := time.Since(idxStart)

	lookupStart := time.Now()
	candidates := pass.idx.Candidates(targetUnit)
	lookupDur := time.Since(lookupStart)
	if !reflect.DeepEqual(candidates, wantHits) {
		t.Fatalf("index candidates = %v, want %v", candidates, wantHits)
	}
	t.Logf("5000 entries: fullScan=%v, indexBuild=%v, indexLookup=%v", scanDur, idxBuildDur, lookupDur)

	// Run ForgetUnitDayOnce: must touch all 5 hits and fault in ONLY the 2 matching cold entries.
	didForget, affected, err := pass.ForgetUnitDayOnce(targetUnit, targetDay)
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(affected)
	if !didForget || !reflect.DeepEqual(affected, wantHits) {
		t.Fatalf("ForgetUnitDayOnce = (%v, %v), want (true, %v)", didForget, affected, wantHits)
	}
	sort.Strings(bank.faulted)
	wantFaulted := []string{"e-cold-0042", "e-cold-0542"}
	if !reflect.DeepEqual(bank.faulted, wantFaulted) {
		t.Fatalf("faulted cold entries = %v, want %v (must not fault in unrelated days)", bank.faulted, wantFaulted)
	}
	if _, stillCold := bank.cold["e-cold-other-day"]; !stillCold {
		t.Fatal("unrelated cold entry on same unit/different day should remain cold")
	}

	// Verify multi-day pass (targetDay=="", e.g. weekly Revalidate) finds all entries too.
	revalKey := claimsRevalidateRoundKey("r2")
	revalPass, err := newClaimsRereadPass(st.S, revalKey, "", bank)
	if err != nil {
		t.Fatal(err)
	}
	didForgetReval, affectedReval, err := revalPass.ForgetUnitDayOnce(targetUnit, "2026-12-01")
	if err != nil {
		t.Fatal(err)
	}
	if !didForgetReval || !reflect.DeepEqual(affectedReval, []string{"e-cold-other-day"}) {
		t.Fatalf("revalidate ForgetUnitDayOnce = (%v, %v), want (true, [e-cold-other-day])", didForgetReval, affectedReval)
	}
	revalPass.Finish()
	pass.Finish()
}

// Verify future-version Claims store is never rewritten by ForgetUnitDayOnce.
func TestClaimsRereadSkipsFutureVersion(t *testing.T) {
	st := &store.State{}
	bank := newMemClaimsBank()
	// Construct a v2 store containing the target unit/day.
	c := entry.NewClaims()
	obs, err := entry.NewClaimObs(
		entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "Greenhouse"}}, Ss: entry.ClaimStated, D: true},
		"", "", "chats/garden-club", "2026-12-06", false, syntheticGardenCoord("greenhouse"),
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Observe(obs); err != nil {
		t.Fatal(err)
	}
	c.V = entry.ClaimsVersion + 1
	bank.hot["e-future"] = c

	pass, err := newClaimsRereadPass(st, claimsDailyRoundKey("2026-12-06", "daily/21", "r1", false), "2026-12-06", bank)
	if err != nil {
		t.Fatal(err)
	}
	didForget, affected, err := pass.ForgetUnitDayOnce("chats/garden-club", "2026-12-06")
	if err != nil {
		t.Fatalf("future version should be skipped, not fail pass: %v", err)
	}
	if !didForget || len(affected) != 0 {
		t.Fatalf("got (%v, %v), want (true, [])", didForget, affected)
	}
	if len(bank.hot["e-future"].G) != 1 {
		t.Fatal("future-version store must remain untouched")
	}
	pass.Finish()
}
