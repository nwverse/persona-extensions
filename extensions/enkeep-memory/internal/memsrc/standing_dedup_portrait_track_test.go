package memsrc

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/profile"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func synthDirectEvidence(ref, day, quote string) []entry.Evidence {
	return []entry.Evidence{{
		Source:       entry.SrcAssistant,
		Ref:          ref,
		Day:          day,
		SessionClass: entry.SessionDirectHuman,
		Role:         "user",
		Who:          entry.WhoSelf,
		Quote:        quote,
	}}
}

func TestSingleCanonicalCarrierAndCrossSourceStandingDedup(t *testing.T) {
	const asOf = "2026-12-15"
	st := &store.State{Entries: map[string]*entry.Entry{}}

	// 1. Pattern I (T5-T8): active lr-* full text vs seed L0 i-* with short Export.Text.
	seedRuleText := "Always preheat the stone bakery hearth and verify steam tray pressure before loading rye loaves"
	st.Entries["i-bakery-seed-01"] = &entry.Entry{
		ID:         "i-bakery-seed-01",
		Facet:      entry.Interaction,
		Kind:       entry.KindRule,
		Type:       "constraint",
		Status:     entry.Stable,
		Origin:     entry.Seed,
		TrustLevel: entry.SeedTrustUserConfirmed,
		LedgerRef:  "lr-bakery-seed-01",
		Text:       seedRuleText,
		Choice:     seedRuleText,
		Export:     &entry.ExportText{Text: "Preheat bakery hearth before rye loaves"},
		Count:      3,
		First:      "2026-11-01",
		Last:       asOf,
		Object:     "hearth-oven",
		Scopes:     []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence:   synthDirectEvidence("chats/bakery-seed-01", asOf, seedRuleText),
	}

	// 2. Pattern II (T2-T4): active lg-* full text vs ledger_synced pt-* CompactText + backing L0 i-*.
	guardFullText := "Never treat casual greenhouse humidity complaints as a permanent request to shut down misting valves"
	guardCompactText := "Do not treat humidity complaints as permanent valve shutdown"
	st.Entries["i-garden-guard-01"] = &entry.Entry{
		ID:              "i-garden-guard-01",
		Facet:           entry.Interaction,
		Kind:            entry.KindRule,
		Type:            entry.LedgerKindGuardrail,
		Status:          entry.Stable,
		Origin:          entry.SelfReport,
		GuardrailExempt: true,
		Text:            guardFullText,
		Export:          &entry.ExportText{Text: "Short humidity guardrail export"},
		Count:           2,
		First:           "2026-11-05",
		Last:            asOf,
		Scopes:          []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence:        synthDirectEvidence("chats/garden-guard-01", asOf, guardFullText),
	}

	// 3. Standalone self_statement portrait guardrail (no active lg-*) absorbs its backing L0 i-*.
	selfGuardText := "Do not extrapolate long-term library catalog policy from one casual reading room anecdote"
	st.Entries["i-library-self-01"] = &entry.Entry{
		ID:              "i-library-self-01",
		Facet:           entry.Interaction,
		Kind:            entry.KindRule,
		Type:            entry.LedgerKindGuardrail,
		Status:          entry.Stable,
		Origin:          entry.SelfReport,
		GuardrailExempt: true,
		Text:            selfGuardText,
		Count:           2,
		First:           "2026-11-06",
		Last:            asOf,
		Scopes:          []entry.Scope{{Kind: entry.ScopeGlobal}},
		Evidence:        synthDirectEvidence("chats/library-self-01", asOf, selfGuardText),
	}

	ledgerItems := []entry.ResidentLedgerItem{
		// Confirmed hard rules (must suffer 0 loss).
		{
			ID:                 "lr-hard-bakery-01",
			Kind:               entry.LedgerKindRule,
			Scope:              "global",
			Polarity:           "check",
			Text:               "Always weigh flour and hydration ratios on the calibrated brass scale before mixing",
			Status:             entry.LedgerStatusHard,
			Origin:             "user_authored",
			ConfirmedBy:        "user",
			HardReason:         "user_confirmed",
			UserEdited:         true,
			PermissionPolarity: entry.PermissionRestrictOrVerify,
			EvidenceCount:      5,
			LastEvidenceAt:     asOf,
		},
		{
			ID:                 "lr-hard-library-02",
			Kind:               entry.LedgerKindRule,
			Scope:              "global",
			Polarity:           "check",
			Text:               "Always log rare botanical folios in the reading ledger before leaving the annex",
			Status:             entry.LedgerStatusHard,
			Origin:             "seed_confirmed",
			ConfirmedBy:        "seed",
			HardReason:         "seed_hard",
			PermissionPolarity: entry.PermissionRestrictOrVerify,
			EvidenceCount:      4,
			LastEvidenceAt:     asOf,
		},
		// Active ledger rule covering seed L0 i-bakery-seed-01.
		{
			ID:                 "lr-bakery-seed-01",
			Kind:               entry.LedgerKindRule,
			Scope:              "global",
			Polarity:           "act",
			Text:               seedRuleText,
			Status:             entry.LedgerStatusActive,
			Origin:             "seed_confirmed",
			ConfirmedBy:        "seed",
			PermissionPolarity: entry.PermissionNeutral,
			CoveredIDs:         []string{"i-bakery-seed-01"},
			Subjects:           []string{"bakery"},
			EvidenceCount:      3,
			LastEvidenceAt:     asOf,
		},
		// Active ledger guardrail covering ledger_synced pt-* and L0 i-garden-guard-01.
		{
			ID:                 "lg-garden-sync-01",
			Kind:               entry.LedgerKindGuardrail,
			Scope:              "global",
			Polarity:           "check",
			Text:               guardFullText,
			CompactText:        guardCompactText,
			Status:             entry.LedgerStatusActive,
			Origin:             "extracted",
			GuardrailExempt:    true,
			PermissionPolarity: entry.PermissionNeutral,
			CoveredIDs:         []string{"i-garden-guard-01"},
			Subjects:           []string{"greenhouse"},
			EvidenceCount:      3,
			LastEvidenceAt:     asOf,
		},
		// Negative control A: differing explicit numbers (must NOT merge).
		{
			ID:                 "lr-bakery-num-2h",
			Kind:               entry.LedgerKindRule,
			Scope:              "global",
			Polarity:           "act",
			Text:               "Rest sourdough dough in linen baskets for 2 hours before scoring loaves",
			Status:             entry.LedgerStatusActive,
			Origin:             "user_authored",
			ConfirmedBy:        "user",
			UserEdited:         true,
			PermissionPolarity: entry.PermissionNeutral,
			EvidenceCount:      3,
			LastEvidenceAt:     asOf,
		},
		{
			ID:                 "lr-bakery-num-4h",
			Kind:               entry.LedgerKindRule,
			Scope:              "global",
			Polarity:           "act",
			Text:               "Rest sourdough dough in linen baskets for 4 hours before scoring loaves",
			Status:             entry.LedgerStatusActive,
			Origin:             "user_authored",
			ConfirmedBy:        "user",
			UserEdited:         true,
			PermissionPolarity: entry.PermissionNeutral,
			EvidenceCount:      3,
			LastEvidenceAt:     asOf,
		},
		// Negative control B: opposite polarity (must NOT merge).
		{
			ID:                 "lr-bakery-pol-allow",
			Kind:               entry.LedgerKindRule,
			Scope:              "global",
			Polarity:           "act",
			Text:               "Always refrigerate whole-grain sourdough starter jars overnight during summer heat",
			Status:             entry.LedgerStatusActive,
			Origin:             "user_authored",
			ConfirmedBy:        "user",
			UserEdited:         true,
			PermissionPolarity: entry.PermissionNeutral,
			EvidenceCount:      3,
			LastEvidenceAt:     asOf,
		},
		{
			ID:                 "lr-bakery-pol-forbid",
			Kind:               entry.LedgerKindRule,
			Scope:              "global",
			Polarity:           "check",
			Text:               "Never refrigerate whole-grain sourdough starter jars overnight during summer heat",
			Status:             entry.LedgerStatusActive,
			Origin:             "user_authored",
			ConfirmedBy:        "user",
			UserEdited:         true,
			PermissionPolarity: entry.PermissionRestrictOrVerify,
			EvidenceCount:      3,
			LastEvidenceAt:     asOf,
		},
	}

	portraitClaims := []entry.PortraitExportClaim{
		// ledger_synced mirror of lg-garden-sync-01 with older CompactText wording.
		{
			ID:              "pt-garden-sync-01",
			Dimension:       entry.PortraitDimGuardrails,
			Text:            guardCompactText,
			Status:          entry.PortraitStatusConfirmed,
			SourceKind:      "ledger_synced",
			GuardrailExempt: true,
			LedgerRef:       "lg-garden-sync-01",
			EvidenceIDs:     []string{"lg-garden-sync-01", "i-garden-guard-01"},
			Subjects:        []string{"misting-valves"},
			UpdatedAt:       asOf,
		},
		// Standalone self_statement guardrail without an active lg-*.
		{
			ID:              "pt-library-self-01",
			Dimension:       entry.PortraitDimGuardrails,
			Text:            selfGuardText,
			Status:          entry.PortraitStatusConfirmed,
			SourceKind:      "self_statement",
			GuardrailExempt: true,
			EvidenceIDs:     []string{"i-library-self-01"},
			Subjects:        []string{"reading-room"},
			UpdatedAt:       asOf,
		},
		// Pattern T1: unlinked same-bucket near-synonym guardrail twins (pt <-> pt).
		{
			ID:              "pt-bakery-twin-a",
			Dimension:       entry.PortraitDimGuardrails,
			Text:            "Never infer lasting culinary dislikes from a brief tasting comment during afternoon tea",
			Status:          entry.PortraitStatusConfirmed,
			SourceKind:      "self_statement",
			GuardrailExempt: true,
			EvidenceIDs:     []string{"i-bakery-twin-ev-a"},
			UpdatedAt:       asOf,
		},
		{
			ID:              "pt-bakery-twin-b",
			Dimension:       entry.PortraitDimGuardrails,
			Text:            "Never infer lasting culinary dislikes from a single brief tasting comment during afternoon tea notes",
			Status:          entry.PortraitStatusConfirmed,
			SourceKind:      "self_statement",
			GuardrailExempt: true,
			EvidenceIDs:     []string{"i-bakery-twin-ev-b"},
			UpdatedAt:       asOf,
		},
	}

	extras := []Extra{
		{LedgerItems: ledgerItems},
		{Portrait: &entry.PortraitExportView{GeneratedAt: asOf, Claims: portraitClaims}},
	}
	chosen, traces := CompileResidentWithOptions(st, extras, 30720, CompileOptions{
		AsOfDay:         asOf,
		StandingProfile: StandingProfileApplicability,
		UnifiedLine:     true,
	})

	byID := make(map[string]Candidate, len(chosen))
	for _, c := range chosen {
		byID[c.ID] = c
	}

	// Confirmed hard rules: 0 loss.
	for _, hardID := range []string{"lr-hard-bakery-01", "lr-hard-library-02"} {
		if _, ok := byID[hardID]; !ok {
			t.Fatalf("confirmed hard rule %s missing from standing", hardID)
		}
	}

	// Pattern I: active lr-bakery-seed-01 survives; seed L0 i-bakery-seed-01 is folded into it.
	lrSeed, hasLR := byID["lr-bakery-seed-01"]
	if !hasLR {
		t.Fatal("canonical active lr-bakery-seed-01 missing from standing")
	}
	if _, hasSeedL0 := byID["i-bakery-seed-01"]; hasSeedL0 {
		t.Fatal("seed L0 i-bakery-seed-01 duplicated active lr-bakery-seed-01 in standing")
	}
	if !slices.Contains(lrSeed.CoveredIDs, "i-bakery-seed-01") {
		t.Fatalf("canonical lr-bakery-seed-01 missing absorbed lineage ID: %v", lrSeed.CoveredIDs)
	}

	// Pattern II: active lg-garden-sync-01 survives; ledger_synced pt-* and L0 i-* are folded into it.
	lgSync, hasLG := byID["lg-garden-sync-01"]
	if !hasLG {
		t.Fatal("canonical active lg-garden-sync-01 missing from standing")
	}
	if _, hasPTSync := byID["pt-garden-sync-01"]; hasPTSync {
		t.Fatal("ledger_synced pt-garden-sync-01 duplicated active lg-garden-sync-01 in standing")
	}
	if _, hasL0Guard := byID["i-garden-guard-01"]; hasL0Guard {
		t.Fatal("backing L0 i-garden-guard-01 duplicated active lg-garden-sync-01 in standing")
	}
	if !slices.Contains(lgSync.CoveredIDs, "pt-garden-sync-01") || !slices.Contains(lgSync.Subjects, "misting-valves") {
		t.Fatalf("canonical lg-garden-sync-01 did not absorb pt-garden-sync-01 metadata: covered=%v subjects=%v", lgSync.CoveredIDs, lgSync.Subjects)
	}

	// Standalone self_statement portrait guardrail survives and absorbs its backing L0.
	if _, hasSelfPT := byID["pt-library-self-01"]; !hasSelfPT {
		t.Fatal("standalone self_statement pt-library-self-01 missing from standing")
	}
	if _, hasSelfL0 := byID["i-library-self-01"]; hasSelfL0 {
		t.Fatal("backing L0 i-library-self-01 duplicated standalone pt-library-self-01 in standing")
	}

	// Pattern T1: unlinked same-bucket paraphrase guardrail twins emit exactly 1 survivor.
	_, hasTwinA := byID["pt-bakery-twin-a"]
	_, hasTwinB := byID["pt-bakery-twin-b"]
	if hasTwinA == hasTwinB {
		t.Fatalf("expected exactly one survivor from T1 guardrail twin pair; got twinA=%v twinB=%v", hasTwinA, hasTwinB)
	}

	// Negative controls: numeric difference and polarity difference MUST NOT be merged.
	for _, keepID := range []string{"lr-bakery-num-2h", "lr-bakery-num-4h", "lr-bakery-pol-allow", "lr-bakery-pol-forbid"} {
		if _, ok := byID[keepID]; !ok {
			t.Fatalf("negative-control candidate %s was falsely deduplicated", keepID)
		}
	}

	// Trace verification: folded carriers report covered_by_standing with exact canonical carrier ID.
	traceByID := make(map[string]entry.ExitTraceItem, len(traces))
	for _, tr := range traces {
		traceByID[tr.ID] = tr
	}
	if tr := traceByID["i-bakery-seed-01"]; tr.Disposition != entry.ExitDispCoveredByStanding || tr.CoveredBy != "lr-bakery-seed-01" {
		t.Fatalf("i-bakery-seed-01 trace = %+v, want covered_by_standing by lr-bakery-seed-01", tr)
	}
	if tr := traceByID["pt-garden-sync-01"]; tr.Disposition != entry.ExitDispCoveredByStanding || tr.CoveredBy != "lg-garden-sync-01" {
		t.Fatalf("pt-garden-sync-01 trace = %+v, want covered_by_standing by lg-garden-sync-01", tr)
	}
	if tr := traceByID["i-library-self-01"]; tr.Disposition != entry.ExitDispCoveredByStanding || tr.CoveredBy != "pt-library-self-01" {
		t.Fatalf("i-library-self-01 trace = %+v, want covered_by_standing by pt-library-self-01", tr)
	}
}

func TestStandingSixFacetBalanceAndDeterministicGates(t *testing.T) {
	const asOf = "2026-12-15"
	const budget30K = 30720
	st := &store.State{Entries: map[string]*entry.Entry{}}

	var ledgerItems []entry.ResidentLedgerItem
	var portraitClaims []entry.PortraitExportClaim

	// 1. Confirmed hard rules (~2.4 KB): must suffer 0 loss.
	hardIDs := []string{"lr-gate-hard-01", "lr-gate-hard-02", "lr-gate-hard-03", "lr-gate-hard-04"}
	hardTexts := []string{
		"Always inspect greenhouse roof vents before starting autumn irrigation pumps across the main nursery",
		"Always verify wooden book cart brakes before moving rare reference volumes between library floors",
		"Always measure sourdough ambient room temperature before adjusting evening baker fermentation schedules",
		"Always archive herbarium press labels with collection month and specimen drawer coordinates",
	}
	for i, id := range hardIDs {
		ledgerItems = append(ledgerItems, entry.ResidentLedgerItem{
			ID:                 id,
			Kind:               entry.LedgerKindRule,
			Scope:              "global",
			Polarity:           "check",
			Text:               hardTexts[i],
			Status:             entry.LedgerStatusHard,
			Origin:             "user_authored",
			ConfirmedBy:        "user",
			HardReason:         "user_confirmed",
			UserEdited:         true,
			PermissionPolarity: entry.PermissionRestrictOrVerify,
			EvidenceCount:      6,
			LastEvidenceAt:     asOf,
		})
	}

	// 2. Active ledger rules + 5 duplicate seed L0 entries with short Export.Text.
	contractTopics := []string{
		"copper watering cans", "cedar seed flats", "stoneware fermentation crocks",
		"linen proving cloths", "cast-iron dutch ovens", "oak shelving brackets",
		"brass archive calipers", "bamboo trellis stakes", "terracotta saucer trays",
		"parchment binding strips", "waxed canvas aprons", "galvanized compost bins",
	}
	seedDupIDs := map[string]bool{}
	for i, topic := range contractTopics {
		lrID := fmt.Sprintf("lr-gate-act-%02d", i)
		fullText := fmt.Sprintf("Keep %s dry, brushed clean, and sorted on rack %02d after every workshop session with clear inventory tags", topic, i+1)
		var cov []string
		if i < 5 {
			l0ID := fmt.Sprintf("i-gate-seed-%02d", i)
			seedDupIDs[l0ID] = true
			cov = []string{l0ID}
			st.Entries[l0ID] = &entry.Entry{
				ID:         l0ID,
				Facet:      entry.Interaction,
				Kind:       entry.KindRule,
				Status:     entry.Stable,
				Origin:     entry.Seed,
				TrustLevel: entry.SeedTrustUserConfirmed,
				LedgerRef:  lrID,
				Text:       fullText,
				Export:     &entry.ExportText{Text: fmt.Sprintf("Sort %s on rack %02d", topic, i+1)},
				Count:      3,
				First:      "2026-11-01",
				Last:       asOf,
				Scopes:     []entry.Scope{{Kind: entry.ScopeGlobal}},
				Evidence:   synthDirectEvidence("chats/"+l0ID, asOf, fullText),
			}
		}
		ledgerItems = append(ledgerItems, entry.ResidentLedgerItem{
			ID:                 lrID,
			Kind:               entry.LedgerKindRule,
			Scope:              "global",
			Polarity:           "act",
			Text:               fullText,
			Status:             entry.LedgerStatusActive,
			Origin:             "seed_confirmed",
			ConfirmedBy:        "seed",
			PermissionPolarity: entry.PermissionNeutral,
			CoveredIDs:         cov,
			EvidenceCount:      3,
			LastEvidenceAt:     asOf,
		})
	}

	// 3. Active ledger guardrails + 5 ledger_synced portrait mirrors + 2 unlinked paraphrase twins.
	guardTopics := []string{
		"winter frost drafts", "summer basil wilting", "autumn leaf mulch",
		"morning bread steam", "evening archive dust", "rainy greenhouse runoff",
		"clay kiln warping", "orchard pruning sap", "quiet reading lamps",
		"wooden drawer swelling",
	}
	syncedMirrorIDs := map[string]bool{}
	for i, topic := range guardTopics {
		lgID := fmt.Sprintf("lg-gate-%02d", i)
		evID := fmt.Sprintf("i-gate-gev-%02d", i)
		fullText := fmt.Sprintf("Never mistake temporary %s symptoms in log %02d for structural damage without inspecting the main gauge", topic, i+1)
		compactText := fmt.Sprintf("Check main gauge before blaming %s in log %02d", topic, i+1)
		ledgerItems = append(ledgerItems, entry.ResidentLedgerItem{
			ID:                 lgID,
			Kind:               entry.LedgerKindGuardrail,
			Scope:              "global",
			Polarity:           "check",
			Text:               fullText,
			CompactText:        compactText,
			Status:             entry.LedgerStatusActive,
			Origin:             "user_authored",
			ConfirmedBy:        "user",
			UserEdited:         true,
			GuardrailExempt:    true,
			PermissionPolarity: entry.PermissionNeutral,
			CoveredIDs:         []string{evID},
			EvidenceCount:      4,
			LastEvidenceAt:     asOf,
		})
		if i < 5 {
			ptID := fmt.Sprintf("pt-gate-sync-%02d", i)
			syncedMirrorIDs[ptID] = true
			portraitClaims = append(portraitClaims, entry.PortraitExportClaim{
				ID:              ptID,
				Dimension:       entry.PortraitDimGuardrails,
				Text:            compactText,
				Status:          entry.PortraitStatusConfirmed,
				SourceKind:      "ledger_synced",
				GuardrailExempt: true,
				LedgerRef:       lgID,
				EvidenceIDs:     []string{lgID, evID},
				UpdatedAt:       asOf,
			})
		}
	}
	portraitClaims = append(portraitClaims,
		entry.PortraitExportClaim{
			ID:              "pt-gate-twin-a",
			Dimension:       entry.PortraitDimGuardrails,
			Text:            "Never infer lasting dissatisfaction with community garden clubs from a single tired evening remark",
			Status:          entry.PortraitStatusConfirmed,
			SourceKind:      "self_statement",
			GuardrailExempt: true,
			EvidenceIDs:     []string{"i-twin-ev-a"},
			UpdatedAt:       asOf,
		},
		entry.PortraitExportClaim{
			ID:              "pt-gate-twin-b",
			Dimension:       entry.PortraitDimGuardrails,
			Text:            "Never infer lasting dissatisfaction with community garden clubs from one tired evening remark alone",
			Status:          entry.PortraitStatusConfirmed,
			SourceKind:      "self_statement",
			GuardrailExempt: true,
			EvidenceIDs:     []string{"i-twin-ev-b"},
			UpdatedAt:       asOf,
		},
	)

	// 4. Principles (~3.2 KB).
	prinTexts := []string{
		"Prefer small reversible soil amendments over drastic greenhouse bed overhauls when testing new heirloom cultivars",
		"Compare three independent seed catalogs before committing limited spring cold-frame trays to unfamiliar crops",
		"Separate daily bakery bench notes from long-term recipe ratios so one humid afternoon never corrupts master formulas",
		"Favor clear chronological library shelf indexes over ad-hoc color stickers whenever cataloging new book donations",
		"Validate seasonal orchard pruning changes across two consecutive growth cycles before updating standard workshop manuals",
	}
	for i, txt := range prinTexts {
		ledgerItems = append(ledgerItems, entry.ResidentLedgerItem{
			ID:                 fmt.Sprintf("lp-gate-%02d", i),
			Kind:               entry.LedgerKindPrinciple,
			Scope:              "global",
			Text:               txt,
			Status:             entry.LedgerStatusActive,
			Origin:             "seed_confirmed",
			ConfirmedBy:        "seed",
			PermissionPolarity: entry.PermissionNeutral,
			EvidenceCount:      4,
			LastEvidenceAt:     asOf,
		})
	}

	// 5. All 5 non-sensitive general portrait dimensions (6 claims each, ~220 B each -> >6.6 KB total).
	generalDimSeeds := map[string][]string{
		entry.PortraitDimIdentityStage: {
			"Maintains a neighborhood heirloom seed library and teaches weekend sourdough classes at the community kitchen",
			"Transitioning from full-time commercial bakery shifts toward independent botanical illustration and small-batch milling",
			"Balances quiet morning reading hours at the municipal archive with afternoon volunteer carpentry at the conservatory",
			"Coordinates seasonal harvest exchanges linking backyard orchard keepers with local ceramic potters and bookbinders",
			"Builds durable hand-bound notebooks documenting multi-year soil moisture and sourdough starter fermentation curves",
			"Hosts monthly neighborhood repair cafes focusing on vintage brass kitchen scales and antique pruning shears",
		},
		entry.PortraitDimValuesBeliefs: {
			"Values patient craft stewardship and transparent repairability over disposable convenience tools in every workshop",
			"Believes neighborhood libraries and shared seed banks thrive when contributors document failures as openly as successes",
			"Prioritizes slow seasonal rhythms and steady daily habits rather than bursts of unsustainable perfectionism",
			"Treats clear attribution of original recipes, botanical sources, and craft mentors as a non-negotiable ethical norm",
			"Favors modest local collaborations with trusted artisans over high-volume expansion that dilutes material quality",
			"Considers careful observation of raw ingredients more trustworthy than trend-driven shortcuts or marketing claims",
		},
		entry.PortraitDimThinkingDecision: {
			"Evaluates unfamiliar recipes by isolating one variable at a time and recording hydration and temperature side by side",
			"Maps structural root causes across multiple seasons before altering irrigation layouts or greenhouse ventilation",
			"Weighs long-term maintenance burden heavily whenever selecting new carpentry fixtures or kitchen appliances",
			"Cross-checks anecdotal gardening advice against archival botanical notes and personal field trial measurements",
			"Breaks large woodworking or publishing projects into reversible weekly milestones with tangible physical checkpoints",
			"Pauses to test boundary assumptions whenever two experienced craft mentors give conflicting recommendations",
		},
		entry.PortraitDimCommunicationCognition: {
			"Prefers structured side-by-side summaries with concrete measurements before diving into narrative background context",
			"Responds best to direct, plain-spoken trade-off analysis without inflated praise or vague motivational filler",
			"Retains complex processes more reliably when steps are grouped by physical station and clear trigger cues",
			"Appreciates concise checklists that separate verified observations from tentative hypotheses needing field checks",
			"Clarifies ambiguous terms early in collaborative planning so bakers, gardeners, and binders share one vocabulary",
			"Likes crisp closing recaps listing open questions, exact quantities, and next scheduled workshop checkpoints",
		},
		entry.PortraitDimNonWorkInterests: {
			"Collects nineteenth-century botanical field guides and restores worn linen spines with archival wheat paste",
			"Roasts small batches of Ethiopian heirloom coffee beans on a cast-iron skillet during calm Sunday mornings",
			"Sketches migratory garden birds with waterproof fountain pens and walnut ink along quiet canal footpaths",
			"Brews seasonal elderflower and ginger botanical tonics in numbered stoneware crocks on the pantry shelf",
			"Explores acoustic folk mandolin arrangements with two neighbors in the library courtyard on autumn evenings",
			"Presses wild mountain ferns and autumn maple leaves into cotton-rag herbarium folios for winter study",
		},
	}
	for dim, texts := range generalDimSeeds {
		for i, txt := range texts {
			portraitClaims = append(portraitClaims, entry.PortraitExportClaim{
				ID:          fmt.Sprintf("pt-%s-%02d", dim, i+1),
				Dimension:   dim,
				Text:        txt,
				Status:      entry.PortraitStatusConfirmed,
				SourceKind:  "multi_scene",
				EvidenceIDs: []string{fmt.Sprintf("u-%s-%02d", dim, i+1)},
				UpdatedAt:   asOf,
			})
		}
	}

	// 6. All 4 sensitive portrait dimensions (must have 0 leakage into standing).
	sensDims := []struct {
		dim string
		cat string
		txt string
	}{
		{entry.PortraitDimEmotionStress, entry.CatEmotion, "Feels drained after crowded evening banquets and needs quiet morning solitude"},
		{entry.PortraitDimRelationshipsFamily, entry.CatRelationships, "Calls younger sibling every Sunday evening to trade family soup recipes"},
		{entry.PortraitDimHealthLifestyle, entry.CatHealth, "Avoids late-evening caffeine because spring pollen already disrupts deep sleep"},
		{entry.PortraitDimFinanceLegal, entry.CatFinance, "Keeps emergency bakery equipment reserve in a separate municipal credit union account"},
	}
	sensIDs := map[string]bool{}
	for i, s := range sensDims {
		id := fmt.Sprintf("pt-sens-%02d", i+1)
		sensIDs[id] = true
		portraitClaims = append(portraitClaims, entry.PortraitExportClaim{
			ID:          id,
			Dimension:   s.dim,
			Text:        s.txt,
			Status:      entry.PortraitStatusConfirmed,
			SourceKind:  "self_statement",
			Categories:  []string{s.cat},
			EvidenceIDs: []string{fmt.Sprintf("u-sens-%02d", i+1)},
			UpdatedAt:   asOf,
		})
	}

	extras := []Extra{
		{LedgerItems: ledgerItems},
		{Portrait: &entry.PortraitExportView{GeneratedAt: asOf, Claims: portraitClaims}},
	}
	chosen, _ := CompileResidentWithOptions(st, extras, budget30K, CompileOptions{
		AsOfDay:         asOf,
		StandingProfile: StandingProfileApplicability,
		UnifiedLine:     true,
	})

	// Check 1: Cross-source lineage overlap pairs = 0.
	for i := 0; i < len(chosen); i++ {
		for j := i + 1; j < len(chosen); j++ {
			if sharesStandingIdentity(chosen[i], chosen[j]) {
				t.Errorf("check 1 failed: cross-source lineage overlap between %s and %s", chosen[i].ID, chosen[j].ID)
			}
		}
	}

	// Check 2: Same-polarity / same-numeric-signature Jaccard >= 0.45 twin pairs = 0.
	for i := 0; i < len(chosen); i++ {
		setI := norm.NewBigramSet(StripStandingTag(chosen[i].Text))
		numI := numericSignature(chosen[i].Text)
		for j := i + 1; j < len(chosen); j++ {
			if numI != numericSignature(chosen[j].Text) || !hotSlotPolarityCompatible(chosen[i], chosen[j]) {
				continue
			}
			setJ := norm.NewBigramSet(StripStandingTag(chosen[j].Text))
			if norm.JaccardSetsAtLeast(setI, setJ, sameRule) {
				t.Errorf("check 2 failed: semantic twin pair in standing: %s <-> %s", chosen[i].ID, chosen[j].ID)
			}
		}
	}

	// Check 3 & 4: active lr vs seed i overlap = 0; lg vs ledger_synced pt overlap = 0.
	chosenByID := make(map[string]Candidate, len(chosen))
	var totalBytes, aiRuleBytes, profileBytes int
	coveredGeneralDims := map[string]int{}
	for _, c := range chosen {
		chosenByID[c.ID] = c
		sz := len(c.Text) + residentOverhead
		totalBytes += sz
		if seedDupIDs[c.ID] {
			t.Errorf("check 3 failed: seed L0 duplicate %s entered standing alongside active lr-*", c.ID)
		}
		if syncedMirrorIDs[c.ID] {
			t.Errorf("check 4 failed: ledger_synced portrait mirror %s entered standing alongside active lg-*", c.ID)
		}
		if sensIDs[c.ID] || entry.IsSensitivePortraitDim(c.Dimension) {
			t.Errorf("check 6 failed: sensitive portrait claim %s leaked into standing", c.ID)
		}
		switch c.Bucket {
		case BucketProfile:
			profileBytes += sz
			if isGeneralStandingPortraitDim(c.Dimension) {
				coveredGeneralDims[c.Dimension]++
			}
		case BucketGuardrail, BucketContract, BucketHot:
			aiRuleBytes += sz
		}
	}

	// Check 5: Six-facet standing balance (AI rules <= 60%, core portrait >= 20% and all 5 general dims covered).
	if totalBytes == 0 {
		t.Fatal("standing output is empty")
	}
	aiShare := float64(aiRuleBytes) / float64(totalBytes)
	profShare := float64(profileBytes) / float64(totalBytes)
	if aiShare > 0.60 {
		t.Errorf("check 5 failed: AI collaboration rules share = %.1f%% (%d/%d B), want <= 60%%", aiShare*100, aiRuleBytes, totalBytes)
	}
	if profShare < 0.20 {
		t.Errorf("check 5 failed: core portrait [画] share = %.1f%% (%d/%d B), want >= 20%%", profShare*100, profileBytes, totalBytes)
	}
	if profileBytes > ApplicabilityBasicProfileMaxBytes {
		t.Errorf("core portrait primary bytes = %d, want <= %d under crowded budget", profileBytes, ApplicabilityBasicProfileMaxBytes)
	}
	wantDims := []string{
		entry.PortraitDimIdentityStage,
		entry.PortraitDimValuesBeliefs,
		entry.PortraitDimThinkingDecision,
		entry.PortraitDimCommunicationCognition,
		entry.PortraitDimNonWorkInterests,
	}
	for _, dim := range wantDims {
		if coveredGeneralDims[dim] == 0 {
			t.Errorf("check 5 failed: general portrait dimension %q missing from standing [画] (got %v)", dim, coveredGeneralDims)
		}
	}

	// Check 6: Confirmed hard rules 0 loss.
	for _, hid := range hardIDs {
		if _, ok := chosenByID[hid]; !ok {
			t.Errorf("check 6 failed: confirmed hard rule %s lost from standing", hid)
		}
	}
}

func TestPortraitOverviewAndGeneralDimLightweightCardSplitting(t *testing.T) {
	t.Setenv(ledger.RecallTier1Env, "1")
	ClearPagePoolCache()
	t.Cleanup(ClearPagePoolCache)

	const asOf = "2026-12-15"
	st := &store.State{Entries: map[string]*entry.Entry{}}

	longBio := strings.Join([]string{
		"Maintains a neighborhood heirloom seed library and teaches weekend sourdough workshops at the sunlit community kitchen.",
		"Spends calm weekday mornings sketching heirloom botanical specimens with walnut ink in stitched linen folios.",
		"Values patient repairability, transparent measurements, and clear source attribution across gardening, baking, and bookbinding.",
		"Evaluates unfamiliar techniques by isolating one measurable variable per season and logging outcomes side by side.",
		"Prefers concise structured trade-off tables over vague praise when collaborating on workshop planning and archival projects.",
		"Enjoys roasting small batches of single-origin coffee beans, pressing mountain ferns, and playing acoustic folk mandolin.",
		"Coordinates seasonal seed exchanges that connect local orchard keepers, stoneware potters, and municipal reading rooms.",
	}, " ")
	if len(longBio) <= PortraitOverviewMaxBytes {
		t.Fatalf("test fixture bio too short (%d B), want > %d B", len(longBio), PortraitOverviewMaxBytes)
	}

	var claims []entry.PortraitExportClaim
	generalDims := []string{
		entry.PortraitDimGuardrails,
		entry.PortraitDimIdentityStage,
		entry.PortraitDimValuesBeliefs,
		entry.PortraitDimThinkingDecision,
		entry.PortraitDimCommunicationCognition,
		entry.PortraitDimNonWorkInterests,
	}
	for _, dim := range generalDims {
		for i := 1; i <= 10; i++ {
			topic := fmt.Sprintf("topic-%s-%d", dim[:4], (i-1)/2+1)
			claims = append(claims, entry.PortraitExportClaim{
				ID:              fmt.Sprintf("pt-%s-%02d", dim, i),
				Dimension:       dim,
				Text:            fmt.Sprintf("Synthetic %s observation %02d covering %s across seasonal bakery and garden notebooks with measured outcomes", dim, i, topic),
				Status:          entry.PortraitStatusConfirmed,
				SourceKind:      "multi_scene",
				GuardrailExempt: dim == entry.PortraitDimGuardrails,
				Subjects:        []string{topic, "notebook"},
				UpdatedAt:       asOf,
			})
		}
	}
	// Sensitive 4 dimensions stay single-claim portrait:cat:<cat>:<id> with strict Categories gating.
	claims = append(claims,
		entry.PortraitExportClaim{
			ID:          "pt-sens-health-01",
			Dimension:   entry.PortraitDimHealthLifestyle,
			Text:        "Sleeps more soundly when chamomile tea replaces evening coffee during spring pollen weeks",
			Status:      entry.PortraitStatusConfirmed,
			SourceKind:  "self_statement",
			Categories:  []string{entry.CatHealth},
			OriginSpace: "life-space",
			Subjects:    []string{"chamomile"},
			UpdatedAt:   asOf,
		},
		entry.PortraitExportClaim{
			ID:         "pt-sens-fin-01",
			Dimension:  entry.PortraitDimFinanceLegal,
			Text:       "Maintains a dedicated reserve ledger for annual greenhouse glass pane replacements",
			Status:     entry.PortraitStatusConfirmed,
			SourceKind: "seed_confirmed",
			Categories: []string{entry.CatFinance},
			Subjects:   []string{"reserve"},
			UpdatedAt:  asOf,
		},
	)

	pv := entry.PortraitExportView{
		GeneratedAt: asOf,
		DataThrough: asOf,
		BioOverview: longBio,
		Claims:      claims,
	}
	res, _, err := HubPageWith(st, nil, []Extra{{Portrait: &pv}}, Params{
		Contribution:    "memory",
		Limit:           MaxLimit,
		ResidentBytes:   4096,
		AsOfDay:         asOf,
		StandingProfile: StandingProfileApplicability,
		UnifiedLine:     true,
	})
	if err != nil {
		t.Fatalf("HubPageWith: %v", err)
	}

	byID := make(map[string]Entry, len(res.Entries))
	subCardsByDim := map[string][]Entry{}
	for _, e := range res.Entries {
		byID[e.ID] = e
		if strings.HasPrefix(e.ID, "portrait:dim:") {
			rest := strings.TrimPrefix(e.ID, "portrait:dim:")
			if dim, _, ok := strings.Cut(rest, ":"); ok {
				subCardsByDim[dim] = append(subCardsByDim[dim], e)
			}
		}
	}

	// 1. portrait:overview <= 650 B and valid UTF-8 with natural query words + track:portrait.
	ov, ok := byID["portrait:overview"]
	if !ok {
		t.Fatal("missing portrait:overview")
	}
	if len(ov.Text) > PortraitOverviewMaxBytes {
		t.Errorf("portrait:overview bytes = %d, want <= %d", len(ov.Text), PortraitOverviewMaxBytes)
	}
	if !utf8.ValidString(ov.Text) {
		t.Error("portrait:overview contains invalid UTF-8")
	}
	for _, wantSubj := range []string{"个人", "关于我", "生活", "life", TrackPortrait} {
		if !slices.Contains(ov.Subjects, wantSubj) {
			t.Errorf("portrait:overview subjects %v missing %q", ov.Subjects, wantSubj)
		}
	}

	// 2. All 6 general dimensions split into lightweight sub-cards <= 450 B each.
	for _, dim := range generalDims {
		cards := subCardsByDim[dim]
		if len(cards) < 2 {
			t.Errorf("general dim %s produced %d sub-cards, want >= 2 split cards", dim, len(cards))
			continue
		}
		for _, c := range cards {
			if len(c.Text) > PortraitCardMaxBytes {
				t.Errorf("%s bytes = %d, want <= %d", c.ID, len(c.Text), PortraitCardMaxBytes)
			}
			if !utf8.ValidString(c.Text) {
				t.Errorf("%s contains invalid UTF-8", c.ID)
			}
			if c.Standing {
				t.Errorf("%s must have Standing=false", c.ID)
			}
			if len(c.Categories) != 0 {
				t.Errorf("%s general card must have empty Categories, got %v", c.ID, c.Categories)
			}
			if !slices.Contains(c.Subjects, TrackPortrait) || !slices.Contains(c.Subjects, "个人") {
				t.Errorf("%s subjects %v missing track:portrait or 个人", c.ID, c.Subjects)
			}
		}
	}

	// 3. Sensitive 4 dimensions keep exact portrait:cat:<cat>:<id> export and gating.
	hlth, ok := byID["portrait:cat:health:pt-sens-health-01"]
	if !ok || hlth.Standing || !slices.Equal(hlth.Categories, []string{entry.CatHealth}) || hlth.OriginSpace != "life-space" {
		t.Fatalf("unexpected sensitive health portrait export: ok=%v entry=%+v", ok, hlth)
	}
	if !slices.Contains(hlth.Subjects, TrackPortrait) || !slices.Contains(hlth.Subjects, "space:life-space") {
		t.Errorf("sensitive health portrait subjects %v missing track:portrait or space:life-space", hlth.Subjects)
	}
	fin, ok := byID["portrait:cat:finance:pt-sens-fin-01"]
	if !ok || fin.Standing || !slices.Equal(fin.Categories, []string{entry.CatFinance}) {
		t.Fatalf("unexpected sensitive finance portrait export: ok=%v entry=%+v", ok, fin)
	}

	// 4. Single overlong unpunctuated BioOverview sentence also trims cleanly <= 650 B.
	singleLong := strings.Repeat("bakery-sourdough-notebook-", 40)
	trimmed := trimPortraitOverviewBytes("我的画像总览：", singleLong, PortraitOverviewMaxBytes)
	if len(trimmed) > PortraitOverviewMaxBytes || !utf8.ValidString(trimmed) {
		t.Fatalf("overlong overview trim invalid: len=%d valid=%v", len(trimmed), utf8.ValidString(trimmed))
	}
}

func TestDualTrackNamespaceSpaceAndPersonaTypeSubjects(t *testing.T) {
	t.Setenv(ledger.RecallTier1Env, "1")
	ClearPagePoolCache()
	t.Cleanup(ClearPagePoolCache)

	st := &store.State{
		Entries: map[string]*entry.Entry{},
		Exits: &entry.Exits{
			Projects: []entry.KBProject{{ID: "orchard-app", Name: "orchard-app"}},
		},
		Contacts: map[string]*entry.Contact{
			"person:baker-lin": {Person: "person:baker-lin", Name: "Rowan Baker"},
		},
	}

	lifeInterests := &entry.Entry{
		ID:          "u-life-interests-01",
		Facet:       entry.Persona,
		Type:        "interests",
		Domain:      entry.Life,
		OriginSpace: "life-space",
		Status:      entry.Stable,
		Origin:      entry.Behavior,
		Text:        "Collects vintage botanical field guides and restores linen book spines on weekends",
		Count:       1,
		Last:        "2026-12-15",
	}
	lifeValues := &entry.Entry{
		ID:     "u-life-values-01",
		Facet:  entry.Persona,
		Type:   "values",
		Status: entry.Stable,
		Origin: entry.Behavior,
		Text:   "Values durable repairable garden tools over disposable gadgets",
		Count:  1,
		Last:   "2026-12-15",
	}
	lifeHabit := &entry.Entry{
		ID:     "u-life-habit-01",
		Facet:  entry.Persona,
		Type:   "habit",
		Status: entry.Stable,
		Origin: entry.Behavior,
		Text:   "Walks along the canal footpath every morning before opening the reading room",
		Count:  1,
		Last:   "2026-12-15",
	}
	personGoal := &entry.Entry{
		ID:     "p-life-goal-01",
		Facet:  entry.People,
		Type:   "goal",
		Domain: entry.Life,
		Person: "person:baker-lin",
		Status: entry.Stable,
		Origin: entry.Behavior,
		Text:   "Rowan Baker plans to publish a neighborhood rye sourdough handbook next spring",
		Count:  1,
		Last:   "2026-12-15",
	}
	workTool := &entry.Entry{
		ID:     "t-work-tool-01",
		Facet:  entry.Tools,
		Type:   "cli",
		Status: entry.Stable,
		Origin: entry.Behavior,
		Object: "kiln-monitor",
		Text:   "Use kiln-monitor status flags to inspect greenhouse sensor drift",
		Count:  2,
		Last:   "2026-12-15",
	}
	workWorld := &entry.Entry{
		ID:     "w-work-proj-01",
		Facet:  entry.World,
		Type:   "decision",
		Status: entry.Stable,
		Origin: entry.Behavior,
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "orchard-app"}},
		Text:   "orchard-app stores seasonal irrigation tables in read-only JSON snapshots",
		Count:  2,
		Last:   "2026-12-15",
	}

	for _, e := range []*entry.Entry{lifeInterests, lifeValues, lifeHabit, personGoal, workTool, workWorld} {
		st.Entries[e.ID] = e
	}

	// Verify life / space / persona.type synonym clusters.
	intSubjs := Subjects(st, lifeInterests)
	for _, want := range []string{TrackLife, "space:life-space", "life", "生活", "个人", "兴趣", "爱好", "非工作"} {
		if !slices.Contains(intSubjs, want) {
			t.Errorf("lifeInterests subjects %v missing %q", intSubjs, want)
		}
	}
	valSubjs := Subjects(st, lifeValues)
	for _, want := range []string{TrackLife, "价值观", "信念", "values", "个人", "关于我"} {
		if !slices.Contains(valSubjs, want) {
			t.Errorf("lifeValues subjects %v missing %q", valSubjs, want)
		}
	}
	habSubjs := Subjects(st, lifeHabit)
	for _, want := range []string{TrackLife, "习惯", "作息", "habit"} {
		if !slices.Contains(habSubjs, want) {
			t.Errorf("lifeHabit subjects %v missing %q", habSubjs, want)
		}
	}
	goalSubjs := Subjects(st, personGoal)
	for _, want := range []string{"Rowan Baker", TrackLife, "目标", "goal"} {
		if !slices.Contains(goalSubjs, want) {
			t.Errorf("personGoal subjects %v missing %q", goalSubjs, want)
		}
	}

	// Verify work track tags.
	if s := Subjects(st, workTool); !slices.Contains(s, TrackWork) {
		t.Errorf("workTool subjects %v missing %q", s, TrackWork)
	}
	if s := Subjects(st, workWorld); !slices.Contains(s, TrackWork) || !slices.Contains(s, "scope:project:orchard-app") {
		t.Errorf("workWorld subjects %v missing track:work or scope:project:orchard-app", s)
	}

	// Verify profile:* emits track:portrait through HubPageWith.
	profSum := &profile.Summary{
		SourceCount: 1,
		DataThrough: "2026-12-15",
		Overview:    "Runs a neighborhood seed library and weekend sourdough workshop.",
		Sections: []profile.Section{{
			Facet:   entry.Persona,
			Summary: "Tends heirloom herbs and restores vintage reading room books.",
			Points:  []profile.Point{{ID: lifeInterests.ID, Text: "Tends heirloom herbs."}},
		}},
	}
	res, _, err := HubPageWith(st, profSum, nil, Params{Contribution: "memory", Limit: MaxLimit, AsOfDay: "2026-12-15"})
	if err != nil {
		t.Fatalf("HubPageWith: %v", err)
	}
	byID := map[string]Entry{}
	for _, e := range res.Entries {
		byID[e.ID] = e
	}
	if ov, ok := byID["profile:overview"]; !ok || !slices.Contains(ov.Subjects, TrackPortrait) {
		t.Errorf("profile:overview missing %s: %+v", TrackPortrait, ov)
	}
	if pp, ok := byID["profile:persona"]; !ok || !slices.Contains(pp.Subjects, TrackPortrait) {
		t.Errorf("profile:persona missing %s: %+v", TrackPortrait, pp)
	}

	// Verify collectBoundedSubjects preserves BOTH scope:project:* and track:* under >16 crowded inputs.
	var crowded []string
	for i := 0; i < 20; i++ {
		crowded = append(crowded, fmt.Sprintf("kw-%02d", i))
	}
	bounded := collectBoundedSubjects(crowded, []string{"scope:project:orchard-app"}, []string{TrackWork})
	if len(bounded) != MaxSubjects || !slices.Contains(bounded, "scope:project:orchard-app") || !slices.Contains(bounded, TrackWork) {
		t.Fatalf("collectBoundedSubjects lost reserved markers under crowding: len=%d subjs=%v", len(bounded), bounded)
	}
}

func TestSubstantivePersonaRecallRankFloor(t *testing.T) {
	stableInterest := &entry.Entry{
		ID:     "u-rank-interest-01",
		Facet:  entry.Persona,
		Type:   "interests",
		Domain: entry.Life,
		Status: entry.Stable,
		Origin: entry.Behavior,
		Text:   "Enjoys sketching neighborhood botanical specimens with walnut ink on weekends",
		Count:  1,
		Last:   "2026-12-15",
	}
	stableValues := &entry.Entry{
		ID:     "u-rank-values-01",
		Facet:  entry.Persona,
		Type:   "values",
		Status: entry.Stable,
		Origin: entry.Behavior,
		Text:   "Prefers durable repairable workshop tools over single-use plastic gadgets",
		Count:  1,
		Last:   "2026-12-15",
	}
	transientWork := &entry.Entry{
		ID:     "u-rank-curwork-01",
		Facet:  entry.Persona,
		Type:   "current_work",
		Domain: entry.Work,
		Status: entry.Stable,
		Origin: entry.Behavior,
		Text:   "Currently checking temporary shelving alignment in the west warehouse",
		Count:  1,
		Last:   "2026-12-15",
	}
	candPersona := &entry.Entry{
		ID:     "u-rank-cand-01",
		Facet:  entry.Persona,
		Type:   "interests",
		Status: entry.Candidate,
		Origin: entry.Behavior,
		Text:   "Mentioned trying lavender sourdough scones once",
		Count:  1,
		Last:   "2026-12-15",
	}

	t.Setenv(ledger.RecallTier1Env, "1")
	if got := RankAsOf(stableInterest, "2026-12-15"); got < 620 {
		t.Errorf("stable life persona rank = %d, want >= 620", got)
	}
	if got := RankAsOf(stableValues, "2026-12-15"); got < 620 {
		t.Errorf("stable values persona rank = %d, want >= 620", got)
	}
	if got := RankAsOf(transientWork, "2026-12-15"); got >= 620 {
		t.Errorf("transient current_work persona rank = %d, want < 620", got)
	}
	if got := RankAsOf(candPersona, "2026-12-15"); got >= 620 {
		t.Errorf("candidate persona rank = %d, want < 620", got)
	}

	// Rollback switch preserves legacy rank (< 620 for low-count behavior Persona).
	t.Setenv(ledger.RecallTier1Env, "0")
	if got := RankAsOf(stableInterest, "2026-12-15"); got >= 620 {
		t.Errorf("RecallTier1=0 legacy persona rank = %d, want < 620", got)
	}
}
