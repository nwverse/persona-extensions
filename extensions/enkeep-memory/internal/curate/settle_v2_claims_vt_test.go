package curate

import (
	"reflect"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func synthConfirmSeedEntry(id, slot, value, day, seedEffective string) *entry.Entry {
	return &entry.Entry{
		ID:          id,
		Facet:       entry.Persona,
		Grain:       entry.Class,
		Type:        "fact",
		Kind:        entry.KindState,
		Status:      entry.Stable,
		Origin:      entry.Seed,
		TrustLevel:  entry.SeedTrustUserConfirmed,
		MemoryClass: entry.ClassCoreProfile,
		Subject:     "self",
		Predicate:   slot,
		Target:      value,
		Text:        "Synthetic profile fact for " + slot + ": " + value,
		First:       day,
		Last:        day,
		Flags:       []string{"seed:synth-archive/" + id},
		Seed: &entry.SeedInfo{
			Source:    "synth-archive",
			ID:        id,
			Kind:      "fact",
			Confirmed: day,
			Effective: seedEffective,
		},
		Evidence: []entry.Evidence{{
			Source:    "seed",
			Ref:       "seed/synth-archive/" + id,
			Day:       day,
			Who:       entry.WhoSelf,
			Role:      "user",
			Authority: entry.AuthUserConfirmedSeed,
			Quote:     "Synthetic confirmed seed statement: " + value,
		}},
		Verdicts: []entry.Verdict{{Mark: "right", At: day + "T00:00:00Z", By: "user"}},
	}
}

// TestRunSettleV2ClaimsReadSeedCorrectionDoesNotFlipBack reproduces the
// claims_read=on reverse-flip defect where two confirm seeds on the same
// single-value core slot both have e.Vt==nil and e.Claims==nil, and the newer
// user-correction seed carries an earlier Seed.Effective date that
// ReadStateEntryClaimsWithSource derives into claimsVt. Both claims_read=shadow
// and claims_read=on must select the newer user-correction seed and close the
// older seed.
func TestRunSettleV2ClaimsReadSeedCorrectionDoesNotFlipBack(t *testing.T) {
	const (
		slot  = "career.employer"
		asOf  = "2026-12-14"
		oldV  = "Northwind Orchard"
		corrV = "Sunridge Nursery"
	)

	cases := []struct {
		name            string
		oldEffective    string
		corrEffective   string
		oldValue        string
		corrValue       string
		wantMismatchIDs []string
		wantOnClosedAt  string
	}{
		{
			name:            "correction seed with historical effective vs old seed without effective",
			oldEffective:    "",
			corrEffective:   "2024-06",
			oldValue:        oldV,
			corrValue:       corrV,
			wantMismatchIDs: []string{"synth-seed-corr"},
			wantOnClosedAt:  "2024-06",
		},
		{
			name:            "correction seed with earlier historical effective vs old seed with confirmation-day effective",
			oldEffective:    "2026-11-03",
			corrEffective:   "2025-01-01",
			oldValue:        oldV,
			corrValue:       corrV,
			wantMismatchIDs: []string{"synth-seed-corr", "synth-seed-old"},
			wantOnClosedAt:  "2025-01-01",
		},
		{
			name:            "same historical effective date with lexicographically smaller correction value",
			oldEffective:    "2024-06",
			corrEffective:   "2024-06",
			oldValue:        "Zeta Orchard",
			corrValue:       "Alpha Nursery",
			wantMismatchIDs: []string{"synth-seed-corr", "synth-seed-old"},
			wantOnClosedAt:  "2024-06",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runMode := func(claimsMode string) *SettleV2Report {
				t.Helper()
				c, _ := newCurator(t, nil, "review")
				c.Cfg.SettleV2 = SettleV2Shadow
				c.Cfg.ClaimsRead = claimsMode

				oldSeed := synthConfirmSeedEntry("synth-seed-old", slot, tc.oldValue, "2026-11-03", tc.oldEffective)
				corrSeed := synthConfirmSeedEntry("synth-seed-corr", slot, tc.corrValue, "2026-12-05", tc.corrEffective)
				if oldSeed.Vt != nil || oldSeed.Claims != nil || corrSeed.Vt != nil || corrSeed.Claims != nil {
					t.Fatal("precondition failed: both seeds must have nil Vt and nil Claims")
				}
				c.St.PutNewEntry(oldSeed)
				c.St.PutNewEntry(corrSeed)

				rep, err := c.RunSettleV2(asOf, wp14Run())
				if err != nil || rep == nil {
					t.Fatalf("RunSettleV2(%s) failed: rep=%+v err=%v", claimsMode, rep, err)
				}
				return rep
			}

			repShadow := runMode(ClaimsReadShadow)
			repOn := runMode(ClaimsReadOn)

			for label, rep := range map[string]*SettleV2Report{"shadow": repShadow, "on": repOn} {
				if len(rep.Slots) != 1 {
					t.Fatalf("%s: slots = %d, want 1", label, len(rep.Slots))
				}
				sr := rep.Slots[0]
				if len(sr.NewCurrent) != 1 || sr.NewCurrent[0].RecordID != "synth-seed-corr" || sr.NewCurrent[0].Value != tc.corrValue {
					t.Fatalf("%s: NewCurrent = %+v, want synth-seed-corr (%q)", label, sr.NewCurrent, tc.corrValue)
				}
				if len(sr.Closed) != 1 || sr.Closed[0].ID != "synth-seed-old" {
					t.Fatalf("%s: Closed = %+v, want only synth-seed-old", label, sr.Closed)
				}
				if len(sr.Disputed) != 0 || len(sr.Dropped) != 0 {
					t.Fatalf("%s: unexpected disputed=%+v dropped=%+v", label, sr.Disputed, sr.Dropped)
				}
				if !reflect.DeepEqual(rep.ClaimsVtMismatchIDs, tc.wantMismatchIDs) {
					t.Fatalf("%s: ClaimsVtMismatchIDs = %v, want %v", label, rep.ClaimsVtMismatchIDs, tc.wantMismatchIDs)
				}
			}
			if repShadow.Slots[0].Closed[0].ValidTo != "2026-12-05" {
				t.Fatalf("shadow Closed ValidTo = %q, want 2026-12-05", repShadow.Slots[0].Closed[0].ValidTo)
			}
			if repOn.Slots[0].Closed[0].ValidTo != tc.wantOnClosedAt {
				t.Fatalf("on Closed ValidTo = %q, want %q", repOn.Slots[0].Closed[0].ValidTo, tc.wantOnClosedAt)
			}
		})
	}

	t.Run("settle_v2=on with claims_read=on retires old seed and keeps correction stable across days", func(t *testing.T) {
		c, _ := newCurator(t, nil, "review")
		c.Cfg.SettleV2 = SettleV2On
		c.Cfg.ClaimsRead = ClaimsReadOn

		oldSeed := synthConfirmSeedEntry("synth-seed-old", slot, oldV, "2026-11-03", "")
		corrSeed := synthConfirmSeedEntry("synth-seed-corr", slot, corrV, "2026-12-05", "2024-06")
		c.St.PutNewEntry(oldSeed)
		c.St.PutNewEntry(corrSeed)

		rep1, err := c.RunSettleV2(asOf, wp14Run())
		if err != nil || rep1 == nil {
			t.Fatalf("day1 RunSettleV2 failed: rep=%+v err=%v", rep1, err)
		}
		gotOld := c.St.S.Entries[oldSeed.ID]
		gotCorr := c.St.S.Entries[corrSeed.ID]
		if gotOld.Status != entry.Retired || gotOld.ValidTo != "2024-06" {
			t.Fatalf("old seed not retired: status=%s validTo=%q", gotOld.Status, gotOld.ValidTo)
		}
		if gotCorr.Status != entry.Stable || gotCorr.ValidTo != "" || !gotCorr.Live() {
			t.Fatalf("correction seed must stay stable and live: status=%s validTo=%q live=%v", gotCorr.Status, gotCorr.ValidTo, gotCorr.Live())
		}

		// Day 2 replay must be idempotent with zero additional closures.
		rep2, err := c.RunSettleV2("2026-12-15", wp14Run())
		if err != nil || rep2 == nil {
			t.Fatalf("day2 RunSettleV2 failed: rep=%+v err=%v", rep2, err)
		}
		if rep2.Totals.AppliedClosed != 0 || len(rep2.Slots) != 1 || len(rep2.Slots[0].NewCurrent) != 1 || rep2.Slots[0].NewCurrent[0].RecordID != corrSeed.ID {
			t.Fatalf("day2 replay diverged: rep=%+v", rep2)
		}
	})
}

// TestEntryToSettleRecordWithClaimsSourcePreservesStartedEntryVtF verifies that
// claims_read=on preserves an already-started entry-level Vt.F (which
// NormalizeClaimKey strips from claims keys when F <= firstDay), while never
// restoring a reopened future Vt.F or overriding a NoSend exclusion.
func TestEntryToSettleRecordWithClaimsSourcePreservesStartedEntryVtF(t *testing.T) {
	st := &store.State{Entries: map[string]*entry.Entry{}}

	started := &entry.Entry{
		ID: "synth-vt-started", Facet: entry.Persona, Grain: entry.Action,
		Kind: entry.KindState, Status: entry.Stable, Origin: entry.SelfReport,
		Subject: "self", Predicate: "career.employer", Target: "Sunridge Nursery",
		Text:  "Synthetic employer fact since 2024-06",
		First: "2026-12-05", Last: "2026-12-05",
		Vt: &entry.ValidTime{F: "2024-06", P: entry.VTPrecMonth, B: entry.VTBasisStated},
		Evidence: []entry.Evidence{{
			Source: entry.SrcAssistant, Ref: "chats/synth-vt-started", Day: "2026-12-05",
			Who: entry.WhoSelf, Role: "user", SessionClass: entry.SessionDirectHuman, Authority: entry.AuthDirectSelfStatement,
		}},
	}
	st.Entries[started.ID] = started

	reopenedFuture := synthClaimsEntry(t, "synth-vt-reopened-future", "Synthetic reopened future start.", []entry.Evidence{
		{Source: "S1", Ref: "chats/synth-rf1", Day: "2026-12-01", Who: entry.WhoSelf, Role: "user", SessionClass: entry.SessionDirectHuman, Authority: entry.AuthDirectSelfStatement},
		{Source: "S1", Ref: "chats/synth-rf2", Day: "2026-12-12", Who: entry.WhoSelf, Role: "user", SessionClass: entry.SessionDirectHuman, Authority: entry.AuthDirectSelfStatement},
	}, []struct {
		key  entry.ClaimKey
		unit string
		day  string
		rows []entry.ClaimCoord
	}{
		{
			key:  entry.ClaimKey{Ss: entry.ClaimStated, D: true, T: &entry.ClaimTime{F: "2027-06-01"}},
			unit: "chats/synth-rf1", day: "2026-12-01",
			rows: []entry.ClaimCoord{{S: "S1", Cls: string(entry.SessionDirectHuman), Au: string(entry.AuthDirectSelfStatement), Ro: "user"}},
		},
		{
			key:  entry.ClaimKey{Ss: entry.ClaimStated, D: true},
			unit: "chats/synth-rf2", day: "2026-12-12",
			rows: []entry.ClaimCoord{{S: "S1", Cls: string(entry.SessionDirectHuman), Au: string(entry.AuthDirectSelfStatement), Ro: "user"}},
		},
	})
	reopenedFuture.Kind = entry.KindState
	reopenedFuture.Subject = "self"
	reopenedFuture.Predicate = "career.employer"
	reopenedFuture.Target = "Cedar Mill"
	reopenedFuture.Vt = &entry.ValidTime{F: "2027-06-01", P: entry.VTPrecDay, B: entry.VTBasisStated}
	st.Entries[reopenedFuture.ID] = reopenedFuture

	src := BuildClaimsSource(st, ClaimsReadOn, nil, nil, true, nil, nil)

	resStarted, ok := ResolveEntrySlot(started)
	if !ok {
		t.Fatal("ResolveEntrySlot failed on started")
	}
	recStarted, _ := EntryToSettleRecordWithClaimsSource(started, resStarted, "2026-12-14", ClaimsReadOn, src)
	if recStarted.Vt == nil || recStarted.Vt.F != "2024-06" || recStarted.Vt.P != entry.VTPrecMonth || recStarted.Vt.B != entry.VTBasisStated {
		t.Fatalf("already-started entry Vt.F must be preserved under claims_read=on, got %+v", recStarted.Vt)
	}

	resFuture, ok := ResolveEntrySlot(reopenedFuture)
	if !ok {
		t.Fatal("ResolveEntrySlot failed on reopenedFuture")
	}
	recFuture, _ := EntryToSettleRecordWithClaimsSource(reopenedFuture, resFuture, "2026-12-14", ClaimsReadOn, src)
	if recFuture.Vt != nil {
		t.Fatalf("reopened future Vt.F must not be restored under claims_read=on, got %+v", recFuture.Vt)
	}
	if !settle.Valid(recFuture.Vt, settle.TimePoint("2026-12-14")) {
		t.Fatal("reopened future record must be valid at 2026-12-14")
	}
}
