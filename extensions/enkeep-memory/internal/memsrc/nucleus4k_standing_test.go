package memsrc

import (
	"fmt"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func TestNucleus4KSegmentBudgetsAndGenericAdmission(t *testing.T) {
	var cands []Candidate

	// Segment 0: Core identity candidates exceeding 500 B in aggregate.
	for i := 0; i < 10; i++ {
		cands = append(cands, Candidate{
			ID:            fmt.Sprintf("id-core-%02d", i),
			Text:          fmt.Sprintf("[画] Botanical archivist focusing on greenhouse records and seasonal catalog number %02d.", i),
			Bucket:        BucketProfile,
			BasicIdentity: true,
			Facet:         string(entry.Persona),
			Domain:        WireDomainWork, // Core identity is allowed even when tagged work.
			Score:         90 - i,
			Days:          10,
			Last:          "2026-12-10",
		})
	}

	// Segment 1: Cross-scene hard redlines + hot slot exceeding 1800 B in aggregate.
	for i := 0; i < 25; i++ {
		cands = append(cands, Candidate{
			ID:          fmt.Sprintf("hard-rule-%02d", i),
			Text:        fmt.Sprintf("[硬] Always double-check greenhouse moisture gauges and archive checklist item %02d before sealing.", i),
			Bucket:      BucketContract,
			Hard:        true,
			HardReason:  "user_confirmed",
			ConfirmedBy: "user",
			UserOwned:   true,
			Facet:       string(entry.Workflow),
			Domain:      WireDomainGeneral,
			Score:       100 - i,
			Days:        12,
			Last:        "2026-12-10",
		})
	}

	// Segment 2: User-sovereign core (class >= 3) fitting within 900 B (so Seg 3 still gets its own room).
	for i := 0; i < 6; i++ {
		cands = append(cands, Candidate{
			ID:            fmt.Sprintf("sov-seed-%02d", i),
			Text:          fmt.Sprintf("Keep botanical field summaries concise and structured for review item %02d.", i),
			Bucket:        BucketContract,
			UserOwned:     true,
			SeedConfirmed: true,
			Facet:         string(entry.Interaction),
			Domain:        WireDomainGeneral,
			Score:         80 - i,
			Days:          8,
			Last:          "2026-12-10",
		})
	}

	// Segment 3: General meta-principles exceeding 600 B in aggregate.
	for i := 0; i < 15; i++ {
		cands = append(cands, Candidate{
			ID:     fmt.Sprintf("prin-meta-%02d", i),
			Text:   fmt.Sprintf("[原] Prefer direct measurements over assumptions during seasonal review %02d.", i),
			Bucket: BucketPrinciple,
			Facet:  string(entry.Judgement),
			Domain: WireDomainGeneral,
			Score:  70 - i,
			Days:   6,
			Last:   "2026-12-10",
		})
	}

	// Generic exclusions (must NEVER enter nucleus4k standing):
	// 1. facet == tools
	cands = append(cands, Candidate{
		ID:        "excl-tools-1",
		Text:      "Run greenhouse sensor diagnostic script before starting pump.",
		Bucket:    BucketContract,
		Hard:      true,
		UserOwned: true,
		Facet:     string(entry.Tools),
		Domain:    WireDomainGeneral,
		Score:     999,
		Last:      "2026-12-10",
	})
	// 2. non-general domain (work) on non-identity rule
	cands = append(cands, Candidate{
		ID:        "excl-work-domain-1",
		Text:      "[硬] Log every greenhouse shipment in the warehouse binder.",
		Bucket:    BucketContract,
		Hard:      true,
		UserOwned: true,
		Facet:     string(entry.Workflow),
		Domain:    WireDomainWork,
		Score:     999,
		Last:      "2026-12-10",
	})
	// 3. synthetic candidate with empty Domain but track:life subject
	cands = append(cands, Candidate{
		ID:        "excl-synth-life-1",
		Text:      "[硬] Keep kitchen herb pots watered on Sundays.",
		Bucket:    BucketContract,
		Hard:      true,
		UserOwned: true,
		Facet:     string(entry.Workflow),
		Subjects:  []string{"track:life", "kitchen"},
		Score:     999,
		Last:      "2026-12-10",
	})
	// 4. health domain even on identity candidate
	cands = append(cands, Candidate{
		ID:            "excl-health-1",
		Text:          "[画] Daily allergy medication reminder.",
		Bucket:        BucketProfile,
		BasicIdentity: true,
		Facet:         string(entry.Persona),
		Subjects:      []string{"track:health"},
		Score:         999,
		Last:          "2026-12-10",
	})
	// 5. personal detail item (must stay in entity recall, not 4 KB nucleus)
	cands = append(cands, Candidate{
		ID:             "excl-personal-detail-1",
		Text:           "[画] Prefers oolong tea during afternoon reading.",
		Bucket:         BucketProfile,
		PersonalDetail: true,
		UserOwned:      true,
		Facet:          string(entry.Persona),
		Domain:         WireDomainGeneral,
		Score:          999,
		Last:           "2026-12-10",
	})
	// 6. scoped via production Scope field
	cands = append(cands, Candidate{
		ID:        "excl-scoped-field-1",
		Text:      "[硬] Label library return carts by call number prefix.",
		Bucket:    BucketContract,
		Hard:      true,
		UserOwned: true,
		Facet:     string(entry.Workflow),
		Domain:    WireDomainGeneral,
		Scope:     "project:library",
		Score:     999,
		Last:      "2026-12-10",
	})
	// 7. limited where via production ApplicabilityReading fold path
	limitedReading := settle.ReadEntryClaims(&entry.Entry{
		ID:     "excl-limited-fold-1",
		Status: entry.Stable,
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "greenhouse"}},
		Evidence: []entry.Evidence{{
			Source: entry.SrcChat, Ref: "chats/gh-1", Day: "2026-12-10", N: 1,
			Speaker: "Owner", Who: entry.WhoSelf, Role: "user", Quote: "Lock greenhouse skylights during storms.",
		}},
	}, nil, "", settle.ClaimsContext{KnownProjects: []string{"greenhouse"}})
	cands = append(cands, Candidate{
		ID:                   "excl-limited-fold-1",
		Text:                 "[硬] Keep conservatory skylights locked during storms.",
		Bucket:               BucketContract,
		Hard:                 true,
		UserOwned:            true,
		Facet:                string(entry.Workflow),
		Domain:               WireDomainGeneral,
		ApplicabilityReading: &limitedReading,
		Score:                999,
		Last:                 "2026-12-10",
	})

	chosen, traces := ResidentWithinWithOptions(cands, Nucleus4KContentBudgetBytes, 100, ResidentOptions{
		StandingProfile: StandingProfileNucleus4K,
		AsOfDay:         "2026-12-10",
	})

	var totalBytes, seg0Bytes, seg1Bytes, seg2Bytes, seg3Bytes int
	chosenIDs := make(map[string]bool, len(chosen))
	for _, c := range chosen {
		chosenIDs[c.ID] = true
		sz := len(c.Text) + residentOverhead
		totalBytes += sz
		switch {
		case strings.HasPrefix(c.ID, "id-core-"):
			seg0Bytes += sz
		case strings.HasPrefix(c.ID, "hard-rule-"):
			seg1Bytes += sz
		case strings.HasPrefix(c.ID, "sov-seed-"):
			seg2Bytes += sz
		case strings.HasPrefix(c.ID, "prin-meta-"):
			seg3Bytes += sz
		}
	}

	if totalBytes > Nucleus4KContentBudgetBytes {
		t.Fatalf("total standing bytes %d exceeded Nucleus4KContentBudgetBytes (%d)", totalBytes, Nucleus4KContentBudgetBytes)
	}
	if seg0Bytes == 0 || seg0Bytes > Nucleus4KSeg0IdentityBytes {
		t.Fatalf("seg0 bytes = %d, want in (0, %d]", seg0Bytes, Nucleus4KSeg0IdentityBytes)
	}
	if seg1Bytes == 0 || seg1Bytes > Nucleus4KSeg1HardHotBytes {
		t.Fatalf("seg1 bytes = %d, want in (0, %d]", seg1Bytes, Nucleus4KSeg1HardHotBytes)
	}
	if seg2Bytes == 0 || seg2Bytes > Nucleus4KSeg2SovereignBytes {
		t.Fatalf("seg2 bytes = %d, want in (0, %d]", seg2Bytes, Nucleus4KSeg2SovereignBytes)
	}
	if seg3Bytes == 0 || seg3Bytes > Nucleus4KSeg3PrincipleBytes {
		t.Fatalf("seg3 bytes = %d, want in (0, %d]", seg3Bytes, Nucleus4KSeg3PrincipleBytes)
	}

	for _, forbidden := range []string{
		"excl-tools-1",
		"excl-work-domain-1",
		"excl-synth-life-1",
		"excl-health-1",
		"excl-personal-detail-1",
		"excl-scoped-field-1",
		"excl-limited-fold-1",
	} {
		if chosenIDs[forbidden] {
			t.Fatalf("generic admission filter failed: %s must not enter nucleus4k standing", forbidden)
		}
	}
	if len(traces) == 0 {
		t.Fatal("expected non-empty ExitTrace under nucleus4k")
	}
}

func TestNucleus4KZeroLossFromApplicability32KBaselineAndDemotedRankFloor(t *testing.T) {
	st := &store.State{
		Entries: map[string]*entry.Entry{},
	}
	for i := 0; i < 30; i++ {
		id := fmt.Sprintf("e-rule-%02d", i)
		dom := ""
		facet := entry.Workflow
		if i%3 == 1 {
			dom = entry.Work
		} else if i%3 == 2 {
			facet = entry.Tools
		}
		st.Entries[id] = &entry.Entry{
			ID:     id,
			Facet:  facet,
			Grain:  entry.Action,
			Type:   "rule",
			Text:   fmt.Sprintf("Verify greenhouse watering valve checklist step %02d before closing the conservatory doors.", i),
			Status: entry.Stable,
			Pinned: i < 4,
			Origin: entry.SelfReport,
			Domain: dom,
			Object: "greenhouse",
			Last:   "2026-12-10",
			Scopes: []entry.Scope{{Kind: entry.ScopeGlobal}},
			Evidence: []entry.Evidence{{
				Source: entry.SrcChat, Ref: "chats/gh-main", Day: "2026-12-10", N: i + 1,
				Speaker: "Owner", Who: entry.WhoSelf, Role: "user", Quote: fmt.Sprintf("Check valve step %02d.", i),
			}},
		}
	}

	// Build a 32 KB applicability baseline.
	appRes, _, err := HubPageWith(st, nil, nil, Params{
		Contribution:    "memory",
		Limit:           200,
		AsOfDay:         "2026-12-10",
		StandingProfile: StandingProfileApplicability,
		ResidentBytes:   ApplicabilityMaxResidentBytes,
		UnifiedLine:     true,
	})
	if err != nil {
		t.Fatalf("applicability baseline: %v", err)
	}
	var baselineStandingIDs []string
	for _, e := range appRes.Entries {
		if e.Standing {
			baselineStandingIDs = append(baselineStandingIDs, e.ID)
		}
	}
	if len(baselineStandingIDs) == 0 {
		t.Fatal("expected non-empty applicability standing baseline")
	}

	// Compile full nucleus4k pool.
	nucRes, _, err := HubPageWith(st, nil, nil, Params{
		Contribution:    "memory",
		Limit:           200,
		AsOfDay:         "2026-12-10",
		StandingProfile: StandingProfileNucleus4K,
		ResidentBytes:   Nucleus4KContentBudgetBytes,
		UnifiedLine:     true,
	})
	if err != nil {
		t.Fatalf("nucleus4k page: %v", err)
	}
	if nucRes.StandingBytes != Nucleus4KTotalBudgetBytes {
		t.Fatalf("nucleus4k StandingBytes = %d, want %d", nucRes.StandingBytes, Nucleus4KTotalBudgetBytes)
	}

	// Verify 100% zero-loss invariants.
	rep := VerifyZeroLossPool(baselineStandingIDs, nucRes.Entries, nil)
	if !rep.Pass || rep.CoverageRate != 1.0 || len(rep.LostIDs) != 0 || len(rep.LowRankMigratedIDs) != 0 {
		t.Fatalf("zero-loss verification failed: %+v", rep)
	}
	if rep.Nucleus4KStandingBytes > Nucleus4KContentBudgetBytes {
		t.Fatalf("standing bytes %d > %d", rep.Nucleus4KStandingBytes, Nucleus4KContentBudgetBytes)
	}

	// Migrated active items must remain in dynamic recall with guaranteed rank 760..880.
	byID := make(map[string]Entry, len(nucRes.Entries))
	for _, e := range nucRes.Entries {
		byID[e.ID] = e
	}
	checkedDemoted := 0
	for _, id := range baselineStandingIDs {
		e, ok := byID[id]
		if !ok {
			t.Fatalf("baseline ID %s missing from nucleus4k pool", id)
		}
		if !e.Standing {
			checkedDemoted++
			if e.Status != "active" {
				t.Fatalf("migrated entry %s has status %q, want active", id, e.Status)
			}
			if e.Rank < Nucleus4KDemotedRankMin || e.Rank > Nucleus4KDemotedRankMax {
				t.Fatalf("migrated entry %s rank = %d, want in [%d, %d]", id, e.Rank, Nucleus4KDemotedRankMin, Nucleus4KDemotedRankMax)
			}
		}
	}
	if checkedDemoted == 0 {
		t.Fatal("expected at least one baseline entry to migrate from standing to dynamic recall")
	}
}

func TestStripStandingScopeParensPreservesBodyConditions(t *testing.T) {
	// 1. Conditional permission rules written inside the rule body MUST NEVER
	// have their parenthesized conditions stripped (prevents widening grants).
	grantZH := "[硬] 可以直接推送到主分支（仅在用户明确授权后）"
	if got := exitline.StripStandingScopeParens(grantZH, grantZH); got != grantZH {
		t.Fatalf("conditional grant body must be preserved verbatim: got %q want %q", got, grantZH)
	}
	grantEN := "[硬] May push directly to main (only after explicit user confirmation)"
	if got := exitline.StripStandingScopeParens(grantEN, grantEN); got != grantEN {
		t.Fatalf("conditional grant body (EN) must be preserved verbatim: got %q want %q", got, grantEN)
	}
	// Body-level scope parenthetical is also part of the user rule body and must stay untouched.
	bodyScoped := "[硬] 归档温室记录前先核对日期（仅在温室项目生效）"
	if got := exitline.StripStandingScopeParens(bodyScoped, bodyScoped); got != bodyScoped {
		t.Fatalf("rule body parenthetical must remain intact: got %q want %q", got, bodyScoped)
	}

	// 2. Only an exitline-appended trailing scope/source tail AFTER coreHead is filtered,
	// while explicit exception clauses inside that appended tail are preserved.
	core := "[硬] 归档温室记录前先核对日期"
	withExitlineTail := core + "（适用范围：在项目 greenhouse；除非湿度低于 30%）"
	gotTail := exitline.StripStandingScopeParens(withExitlineTail, core)
	if strings.Contains(gotTail, "适用范围") || strings.Contains(gotTail, "在项目 greenhouse") {
		t.Fatalf("expected exitline-appended scope tail stripped, got %q", gotTail)
	}
	if !strings.Contains(gotTail, "除非湿度低于 30%") {
		t.Fatalf("expected explicit exception in appended tail preserved, got %q", gotTail)
	}

	// 3. Pure exitline-appended scope tail with no exception is removed cleanly while coreHead is preserved.
	pureTail := grantZH + "（适用范围：主对话；来源：chats/c1）"
	if got := exitline.StripStandingScopeParens(pureTail, grantZH); got != grantZH {
		t.Fatalf("expected only exitline-appended tail stripped while body condition kept: got %q want %q", got, grantZH)
	}
}
