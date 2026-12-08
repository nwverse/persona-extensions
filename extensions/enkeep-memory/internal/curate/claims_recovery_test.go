package curate

import (
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/stub"
)

func TestRecoverClaimsFromEventsRebuildsAfterRollback(t *testing.T) {
	c, _ := newCurator(t, &stub.Model{}, "shadow")
	c.St.Lock()

	sc := []entry.Scope{{Kind: entry.ScopeProject, Name: "Greenhouse"}}
	id := c.Observe(synthGardenObsEntry("check rain barrels after storms", "chats/garden-1", "2026-12-01", sc, true, nil), "r1")
	c.Observe(synthGardenObsEntry("check rain barrels after storms", "chats/garden-2", "2026-12-02", sc, false, nil), "r2")
	wantClaims := c.St.S.Entries[id].Claims.Clone()

	// Also place a pure legacy entry that never had Claims in events.jsonl;
	// recovery must leave it Claims=nil.
	c.St.S.Entries["e-pure-legacy"] = &entry.Entry{
		ID:      "e-pure-legacy",
		Facet:   entry.World,
		Grain:   entry.Action,
		Text:    "compost bin sits behind the greenhouse",
		Status:  entry.Candidate,
		Origin:  entry.Behavior,
		Count:   1,
		Updated: "2026-11-01T08:00:00Z",
		Evidence: []entry.Evidence{{
			Source: entry.SrcChat,
			Ref:    "chats/garden-0",
			Day:    "2026-11-01",
			N:      1,
			Who:    entry.WhoSelf,
			Role:   "user",
		}},
	}

	// Simulate rollback to an older binary stripping Claims on state.json rewrite.
	c.St.S.Entries[id].Claims = nil
	if err := c.St.Save(); err != nil {
		c.St.Unlock()
		t.Fatal(err)
	}
	c.St.Unlock()

	reopened, err := store.Open(c.St.Dir)
	if err != nil {
		t.Fatal(err)
	}
	reopened.Lock()
	if !NeedsClaimsRollbackRecovery(reopened.S) {
		reopened.Unlock()
		t.Fatal("NeedsClaimsRollbackRecovery should be true when rollback stripped all Claims")
	}
	rep, err := RecoverClaimsFromEvents(reopened)
	stillNeeds := NeedsClaimsRollbackRecovery(reopened.S)
	reopened.Unlock()
	if err != nil {
		t.Fatalf("RecoverClaimsFromEvents: %v", err)
	}
	if stillNeeds {
		t.Fatal("NeedsClaimsRollbackRecovery should be false after rebuilding Claims")
	}
	if rep.Rebuilt != 1 || rep.Refrozen != 0 || rep.Refused != 0 {
		t.Fatalf("unexpected recovery report: %+v", rep)
	}
	assertClaimsByteEqual(t, "rebuilt after rollback", reopened.S.Entries[id].Claims, wantClaims)
	if reopened.S.Entries["e-pure-legacy"].Claims != nil {
		t.Fatal("pure legacy entry without claims events must stay Claims=nil")
	}
}

func TestRecoverClaimsFromEventsFallsBackWhenArchiveTruncatedOrEvidenceChanged(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	st.Lock()

	// Entry 1: archive pruned before baseline -> only an incremental cl_obs event remains.
	eTrunc := &entry.Entry{
		ID:      "e-trunc",
		Facet:   entry.Interaction,
		Grain:   entry.Action,
		Text:    "label seed packets by year",
		Scopes:  []entry.Scope{{Kind: entry.ScopeProject, Name: "Greenhouse"}},
		Status:  entry.Stable,
		Origin:  entry.Behavior,
		Count:   2,
		Updated: "2026-12-02T08:00:00Z",
		Evidence: []entry.Evidence{{
			Source:       entry.SrcChat,
			Ref:          "chats/garden-2",
			Day:          "2026-12-02",
			N:            1,
			Who:          entry.WhoSelf,
			Role:         "user",
			SessionClass: entry.SessionDirectHuman,
			Space:        "greenhouse",
		}},
	}
	obsTrunc, err := entry.NewClaimObs(
		entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "Greenhouse"}}, Ss: entry.ClaimStated, D: true},
		"", "", "chats/garden-2", "2026-12-02", false, syntheticGardenCoord("greenhouse"),
	)
	if err != nil {
		t.Fatal(err)
	}

	// Entry 2: full baseline exists in events, but older binary appended a new evidence row
	// while rolled back, causing seen_mismatch -> must fall back to LegacyClaims.
	evBase := []entry.Evidence{{
		Source:       entry.SrcChat,
		Ref:          "chats/library-1",
		Day:          "2026-12-01",
		N:            1,
		Who:          entry.WhoSelf,
		Role:         "user",
		SessionClass: entry.SessionDirectHuman,
		Space:        "library",
	}}
	clBase := entry.NewClaims()
	obsBase, err := entry.NewClaimObs(
		entry.ClaimKey{Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: "ReadingRoom"}}, Ss: entry.ClaimStated, D: true},
		"", "", "chats/library-1", "2026-12-01", false, syntheticGardenCoord("library"),
	)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = clBase.Observe(obsBase)
	clBase.SetSeen(evBase)
	eMismatchBase := &entry.Entry{
		ID:       "e-mismatch",
		Facet:    entry.Interaction,
		Grain:    entry.Action,
		Text:     "shelve reference atlases flat",
		Scopes:   []entry.Scope{{Kind: entry.ScopeProject, Name: "ReadingRoom"}},
		Status:   entry.Stable,
		Origin:   entry.Behavior,
		Count:    1,
		Updated:  "2026-12-01T08:00:00Z",
		Evidence: evBase,
		Claims:   clBase,
	}
	eMismatchCur := eMismatchBase.Clone()
	eMismatchCur.Claims = nil
	eMismatchCur.Count = 2
	eMismatchCur.Evidence = append(eMismatchCur.Evidence, entry.Evidence{
		Source: entry.SrcChat,
		Ref:    "chats/library-2",
		Day:    "2026-12-03",
		N:      2,
		Who:    entry.WhoSelf,
		Role:   "user",
	})

	// Entry 3: truncated baseline AND out-of-domain legacy date -> Refused, Claims stays nil.
	eRefused := &entry.Entry{
		ID:      "e-refused",
		Facet:   entry.Interaction,
		Grain:   entry.Action,
		Text:    "clean pantry shelves before winter",
		Scopes:  []entry.Scope{{Kind: entry.ScopeProject, Name: "Pantry"}},
		ValidTo: "next-winter",
		Status:  entry.Stable,
		Origin:  entry.Behavior,
		Count:   1,
		Updated: "2026-12-01T08:00:00Z",
		Evidence: []entry.Evidence{{
			Source: entry.SrcChat,
			Ref:    "chats/kitchen-1",
			Day:    "2026-12-01",
			N:      1,
			Who:    entry.WhoSelf,
			Role:   "user",
		}},
	}

	st.S.Entries[eTrunc.ID] = eTrunc
	st.S.Entries[eMismatchCur.ID] = eMismatchCur
	st.S.Entries[eRefused.ID] = eRefused

	if err := st.AppendEvents(
		entry.Event{
			V:     entry.EventVersionV2,
			At:    "2026-12-02T08:00:00Z",
			Kind:  entry.EvObserve,
			Entry: eTrunc.ID,
			Patch: entry.MarshalPatch(&entry.EventPatch{EvAdd: eTrunc.Evidence, ClObs: []entry.ClaimObs{obsTrunc}}),
		},
		entry.Event{
			V:     entry.EventVersionV2,
			At:    "2026-12-01T08:00:00Z",
			Kind:  entry.EvCreate,
			Entry: eMismatchBase.ID,
			Patch: entry.MarshalPatch(&entry.EventPatch{Entry: eMismatchBase}),
		},
		entry.Event{
			V:     entry.EventVersionV2,
			At:    "2026-12-01T08:00:00Z",
			Kind:  entry.EvObserve,
			Entry: eRefused.ID,
			Patch: entry.MarshalPatch(&entry.EventPatch{ClObs: []entry.ClaimObs{obsTrunc}}),
		},
	); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	if err := st.Save(); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	st.Unlock()

	reopened, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	reopened.Lock()
	if !NeedsClaimsRollbackRecovery(reopened.S) {
		reopened.Unlock()
		t.Fatal("NeedsClaimsRollbackRecovery should be true when rollback stripped all Claims")
	}
	rep, err := RecoverClaimsFromEvents(reopened)
	stillNeeds := NeedsClaimsRollbackRecovery(reopened.S)
	reopened.Unlock()
	if err != nil {
		t.Fatalf("RecoverClaimsFromEvents: %v", err)
	}
	if stillNeeds {
		t.Fatal("NeedsClaimsRollbackRecovery should be false after rebuilding Claims")
	}
	if rep.Rebuilt != 0 || rep.Refrozen != 2 || rep.Refused != 1 || rep.ArchiveTruncated != 2 {
		t.Fatalf("unexpected fallback recovery report: %+v", rep)
	}
	if got := reopened.S.Entries[eTrunc.ID]; got.Claims == nil || got.Claims.G[0].K.Ss != entry.ClaimLegacy {
		t.Fatalf("eTrunc should be refrozen as legacy: %+v", got.Claims)
	}
	if ok, why := reopened.S.Entries[eTrunc.ID].Claims.ReadableFor(reopened.S.Entries[eTrunc.ID].Evidence); !ok {
		t.Fatalf("refrozen eTrunc not readable: %s", why)
	}
	if got := reopened.S.Entries[eMismatchCur.ID]; got.Claims == nil || got.Claims.G[0].K.Ss != entry.ClaimLegacy {
		t.Fatalf("eMismatch should be refrozen as legacy: %+v", got.Claims)
	}
	if ok, why := reopened.S.Entries[eMismatchCur.ID].Claims.ReadableFor(reopened.S.Entries[eMismatchCur.ID].Evidence); !ok {
		t.Fatalf("refrozen eMismatch not readable: %s", why)
	}
	if reopened.S.Entries[eRefused.ID].Claims != nil {
		t.Fatalf("eRefused with out-of-domain legacy date must stay Claims=nil, got %+v", reopened.S.Entries[eRefused.ID].Claims)
	}
}
