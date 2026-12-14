package memsrc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// TestLazyUnifiedRecall_ZeroNonPage1FormatLineAndByteExactParity verifies that
// buildWireAndUnifiedRecallState avoids eager FormatLine calls on non-page-1
// recall items during page 1 while remaining 100% byte-for-byte identical to
// the eager 2-pass reference across standing, page 1, page 2, and page 3, with
// zero FoldForWire calls on warm continuation pages and race-free concurrency.
func TestLazyUnifiedRecall_ZeroNonPage1FormatLineAndByteExactParity(t *testing.T) {
	t.Cleanup(ClearPagePoolCache)
	const asOf = "2026-12-14"

	makeEntry := func(id, proj, text, sit, exc string, pinned bool, validTo string) *entry.Entry {
		ev := []entry.Evidence{{
			Source:       entry.SrcAssistant,
			Ref:          "chats/" + id,
			Day:          "2026-12-01",
			Workspace:    proj,
			Who:          entry.WhoSelf,
			Role:         "user",
			SessionClass: entry.SessionDirectHuman,
			Authority:    entry.AuthDirectSelfStatement,
		}}
		cl := entry.NewClaims()
		var sc []entry.ClaimScope
		ss := entry.ClaimDefaulted
		if proj != "" {
			sc = []entry.ClaimScope{{K: entry.ScopeProject, N: proj}}
			ss = entry.ClaimStated
		}
		var ct *entry.ClaimTime
		if validTo != "" {
			ct = &entry.ClaimTime{U: validTo}
		}
		obs, err := entry.NewClaimObs(
			entry.ClaimKey{Sc: sc, Ss: ss, D: proj != "", T: ct},
			sit, exc, "chats/"+id, "2026-12-01", false,
			[]entry.ClaimCoord{{S: entry.SrcAssistant, Ws: proj, Cls: string(entry.SessionDirectHuman), Au: string(entry.AuthDirectSelfStatement), Ro: "user"}},
		)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cl.Observe(obs); err != nil {
			t.Fatal(err)
		}
		cl.SetSeen(ev)
		return &entry.Entry{
			ID:        id,
			Facet:     entry.Workflow,
			Kind:      entry.KindRule,
			Grain:     entry.Action,
			Status:    entry.Stable,
			Origin:    entry.Behavior,
			Text:      text,
			Situation: sit,
			Exception: exc,
			First:     "2026-12-01",
			Last:      asOf,
			Count:     3,
			Pinned:    pinned,
			Evidence:  ev,
			Claims:    cl,
		}
	}

	st := &store.State{
		Entries: make(map[string]*entry.Entry, 130),
		Exits: &entry.Exits{
			Projects: []entry.KBProject{
				{ID: "project-maple", Name: "project-maple"},
				{ID: "project-cedar", Name: "project-cedar"},
			},
		},
	}

	// Standing items.
	for i := 0; i < 4; i++ {
		id := fmt.Sprintf("synth-lazy-stand-%02d", i)
		st.Entries[id] = makeEntry(id, "", fmt.Sprintf("Synthetic standing guideline %02d", i), "", "", true, "")
	}
	// Mix of plain recall, project-scoped recall, leading-tag recall, duplicate body,
	// situation/exception recall, time-bounded recall, and excluded item.
	for i := 0; i < 110; i++ {
		id := fmt.Sprintf("synth-lazy-rec-%03d", i)
		switch i % 6 {
		case 0:
			// Plain unconditional recall (eligible for zero-FormatLine fast-plain path).
			st.Entries[id] = makeEntry(id, "", fmt.Sprintf("Synthetic plain workflow habit %03d", i), "", "", false, "")
		case 1:
			// Project-limited recall (pending -> lazily formatted on its page).
			st.Entries[id] = makeEntry(id, "project-maple", fmt.Sprintf("Synthetic maple project rule %03d", i), "", "", false, "")
		case 2:
			// Leading standing tag + duplicate body pair.
			st.Entries[id] = makeEntry(id, "project-cedar", fmt.Sprintf("[硬] Synthetic tagged cedar rule %03d", i/2), "", "", false, "")
		case 3:
			// Situation + exception recall.
			st.Entries[id] = makeEntry(id, "", fmt.Sprintf("Synthetic conditional check %03d", i), "during release triage", "skip on hotfix", false, "")
		case 4:
			// Future valid-time bounded recall.
			st.Entries[id] = makeEntry(id, "project-maple", fmt.Sprintf("Synthetic bounded deadline rule %03d", i), "", "", false, "2027-06-01")
		default:
			// Multi-whitespace body.
			st.Entries[id] = makeEntry(id, "", fmt.Sprintf("  Synthetic   spaced   rule   %03d  ", i), "", "", false, "")
		}
	}
	excl := makeEntry("synth-lazy-excl-001", "project-maple", "Synthetic excluded recall rule", "", "", false, "")
	st.Entries[excl.ID] = excl

	corrLog := []settle.ApplicabilityLogEvent{
		settle.FinalizeApplicabilityLogEvent(settle.ApplicabilityLogEvent{
			At:        "2026-12-05T00:00:00Z",
			Type:      settle.ApplicabilityNotHere,
			Group:     excl.ID,
			Dimension: settle.CorrectionDimensionPlace,
			All:       true,
			By:        settle.ApplicabilityByUser,
			Basis:     settle.ApplicabilityBasis{Kind: settle.BasisUserSaid, Source: entry.SrcAssistant, Ref: "chats/synth-excl", Day: "2026-12-05", N: 1},
		}),
	}
	corrIdx := settle.NewApplicabilityCorrectionIndex(corrLog)
	known := []string{"project-maple", "project-cedar"}
	knownSet := settle.BindKnownProjectSet(known)
	placeIdx := BuildWirePlaceIndex(st.Exits.Projects, nil, nil, nil)

	src := &exitline.ClaimsSource{
		Mode:              exitline.ClaimsReadOn,
		Lookup:            store.EntryLookup(st),
		HotLookup:         store.HotEntryLookup(st),
		Corrections:       corrLog,
		CorrectionIndex:   corrIdx,
		CorrectionsLoaded: true,
		KnownProjects:     known,
		KnownProjectSet:   knownSet,
	}

	baseParams := Params{
		Limit:             20,
		ResidentBytes:     ApplicabilityMaxResidentBytes,
		AsOfDay:           asOf,
		StandingProfile:   StandingProfileApplicability,
		UnifiedLine:       true,
		ClaimsSource:      src,
		WireApplicability: true,
		WireHubReincluded: true,
		WirePlaceIndex:    placeIdx,
		WireBase:          WireReadingBase{KnownProjects: known, KnownProjectSet: knownSet},
		WireSource:        src,
	}

	// Track FormatLine invocations during page 1.
	var fmtMu sync.Mutex
	formattedOnP1 := map[string]int{}
	restoreFmt := setTestFormatLineHook(func(id string) {
		fmtMu.Lock()
		formattedOnP1[id]++
		fmtMu.Unlock()
	})

	p1, _, err := HubPageWith(st, nil, nil, baseParams)
	restoreFmt()
	if err != nil {
		t.Fatalf("p1 error: %v", err)
	}
	if len(p1.Entries) != 20 || !p1.HasMore || p1.After == "" {
		t.Fatalf("unexpected p1: entries=%d hasMore=%v", len(p1.Entries), p1.HasMore)
	}

	// Warm continuation pages p2 and p3 must trigger 0 FoldForWire calls.
	var warmFolds atomic.Int64
	restoreFold := setTestFoldForWireHook(func() { warmFolds.Add(1) })
	defer restoreFold()

	p2Params := baseParams
	p2Params.After = p1.After
	p2, _, err := HubPageWith(st, nil, nil, p2Params)
	if err != nil {
		t.Fatalf("p2 error: %v", err)
	}
	p3Params := baseParams
	p3Params.After = p2.After
	p3, _, err := HubPageWith(st, nil, nil, p3Params)
	if err != nil {
		t.Fatalf("p3 error: %v", err)
	}
	if got := warmFolds.Load(); got != 0 {
		t.Fatalf("warm p2 & p3 triggered %d FoldForWire calls, want 0", got)
	}

	// Hard assertion: page 1 must NEVER invoke FormatLine for non-page-1 recall entries
	// (other than the single HasMore lookahead entry that starts page 2).
	p1AllowedIDs := make(map[string]bool, len(p1.Entries)+1)
	for _, ent := range p1.Entries {
		p1AllowedIDs[ent.ID] = true
	}
	if len(p2.Entries) > 0 {
		p1AllowedIDs[p2.Entries[0].ID] = true
	}
	for id, cnt := range formattedOnP1 {
		if id != "" && !p1AllowedIDs[id] && id != excl.ID {
			t.Fatalf("page 1 eagerly called FormatLine %d time(s) for non-page-1 recall entry %q", cnt, id)
		}
	}
	if len(p2.Entries) < 2 || len(p3.Entries) < 1 {
		t.Fatalf("expected populated continuation pages, got p2=%d p3=%d", len(p2.Entries), len(p3.Entries))
	}
	// Fast-plain entries on page 1 should also skip FormatLine, keeping total page-1 FormatLine calls bounded.
	if len(formattedOnP1) >= 25 {
		t.Fatalf("page 1 invoked FormatLine on %d distinct IDs, want <25 out of 110+ recall entries", len(formattedOnP1))
	}

	// Compare every emitted Entry across p1, p2, p3 byte-for-byte against the
	// eager 2-pass reference (buildWirePoolState + buildUnifiedRecallMeta).
	wireOpts := WireFoldOptions{
		Now:           asOf,
		HubReincluded: true,
		Base:          baseParams.WireBase,
		Source:        src,
		UnifiedLine:   true,
		PlaceIndex:    placeIdx,
	}
	recallUOpts := recallUnifiedLineOptions(asOf, nil)
	recallUOpts.SuppressUnstatedTail = true

	base, view := pagePoolView(st, nil, nil, ClampResidentBytesForProfile(baseParams.ResidentBytes, StandingProfileApplicability), true, asOf, 0, false, StandingProfileApplicability, true, false, nil, src, true, "", nil, true)
	eagerWire := buildWirePoolState(st, view.standing, base.items, view.baseEnd, view.promotedIDs, wireOpts)
	eagerMeta := buildUnifiedRecallMeta(base.items[:view.baseEnd], view.promotedIDs, eagerWire, recallUOpts, src, true)

	wantByID := make(map[string][]byte, len(view.standing)+view.baseEnd)
	for _, it := range view.standing {
		ent := entryOf(st, it)
		if ent, keep := applyWirePoolState(ent, eagerWire, true); keep {
			b, _ := json.Marshal(ent)
			wantByID[ent.ID] = b
		}
	}
	for i := 0; i < view.baseEnd; i++ {
		ci := base.items[i]
		if view.promotedIDs[ci.id()] {
			continue
		}
		ent, ok := entryOfCompactUnifiedFromMetaAt(st, ci, i, eagerMeta)
		if !ok {
			continue
		}
		if ent, keep := applyWirePoolStateAt(ent, eagerWire, i, true); keep {
			b, _ := json.Marshal(ent)
			wantByID[ent.ID] = b
		}
	}

	checked := 0
	for pageNum, pageRes := range []Result{p1, p2, p3} {
		for _, ent := range pageRes.Entries {
			wantBytes, ok := wantByID[ent.ID]
			if !ok {
				t.Fatalf("page %d emitted unexpected entry %q absent from eager reference", pageNum+1, ent.ID)
			}
			gotBytes, _ := json.Marshal(ent)
			if !bytes.Equal(gotBytes, wantBytes) {
				t.Fatalf("page %d entry %q byte mismatch:\ngot:  %s\nwant: %s", pageNum+1, ent.ID, gotBytes, wantBytes)
			}
			checked++
		}
	}
	if checked < 60 {
		t.Fatalf("expected >= 60 entries verified across p1/p2/p3, got %d", checked)
	}

	// Concurrent reads on the same pending page under -race must be deterministic and race-free.
	ClearPagePoolCache()
	p1Fresh, _, err := HubPageWith(st, nil, nil, baseParams)
	if err != nil {
		t.Fatal(err)
	}
	p2FreshParams := baseParams
	p2FreshParams.After = p1Fresh.After
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got2, _, err := HubPageWith(st, nil, nil, p2FreshParams)
			if err != nil {
				t.Errorf("concurrent lazy p2 error: %v", err)
				return
			}
			gb, _ := json.Marshal(got2)
			wb, _ := json.Marshal(p2)
			if !bytes.Equal(gb, wb) {
				t.Errorf("concurrent lazy p2 diverged from reference")
			}
		}()
	}
	wg.Wait()
}
