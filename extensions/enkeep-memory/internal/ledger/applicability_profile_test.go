package ledger

import (
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func TestRuleMemoryClassV06PreservingCoreProfile(t *testing.T) {
	st := &store.State{Entries: map[string]*entry.Entry{
		"synth-core-1": {
			ID:     "synth-core-1",
			Facet:  entry.Persona,
			Type:   "role",
			Status: entry.Stable,
			Origin: entry.SelfReport,
			Text:   "Maintains an experimental terrace herbarium on weekends",
			Count:  2,
			First:  "2026-11-01",
			Last:   "2026-12-01",
			Evidence: []entry.Evidence{{
				Source: entry.SrcAbout,
				Ref:    "about/terrace-herbarium",
				Day:    "2026-11-01",
				Role:   "user",
				Who:    entry.WhoSelf,
				Quote:  "Maintains an experimental terrace herbarium on weekends",
			}},
		},
	}}

	coreRule := &LedgerRule{
		ID:             "lr-synth-core-1",
		Kind:           KindRule,
		Scope:          "global",
		Polarity:       PolarityCommunicate,
		Text:           "Always list synthetic herb cultivar notes before watering intervals",
		Status:         StatusActive,
		Origin:         OriginUserAuthored,
		EvidenceCount:  2,
		EvidenceIDs:    []string{"synth-core-1"},
		LastEvidenceAt: "2026-12-01",
		UserEdited:     true,
	}
	adhocRule := &LedgerRule{
		ID:             "lr-synth-adhoc-1",
		Kind:           KindRule,
		Scope:          "global",
		Polarity:       PolarityCheck,
		Text:           "Verified working on synth-greenhouse-box-99 after rebooting relay",
		Status:         StatusActive,
		Origin:         OriginUserAuthored,
		EvidenceCount:  1,
		EvidenceIDs:    []string{"synth-core-1"},
		LastEvidenceAt: "2026-12-01",
		UserEdited:     true,
	}

	s := &State{
		Rules: map[string]*LedgerRule{
			coreRule.ID:  coreRule,
			adhocRule.ID: adhocRule,
		},
	}

	// Legacy behavior must stay byte-identical (core_profile-only falls through to ephemeral).
	if got := RuleMemoryClassV06(coreRule, st); got != entry.ClassEphemeral {
		t.Fatalf("legacy RuleMemoryClassV06 = %q, want %q", got, entry.ClassEphemeral)
	}
	// Applicability profile preserves core_profile classification.
	if got := RuleMemoryClassV06PreservingCoreProfile(coreRule, st); got != entry.ClassCoreProfile {
		t.Fatalf("RuleMemoryClassV06PreservingCoreProfile = %q, want %q", got, entry.ClassCoreProfile)
	}
	// Hard safety gate: adhoc incident shell still classifies as ephemeral even when preserving core_profile.
	if got := RuleMemoryClassV06PreservingCoreProfile(adhocRule, st); got != entry.ClassEphemeral {
		t.Fatalf("adhoc incident shell class = %q, want %q", got, entry.ClassEphemeral)
	}

	pol := DefaultPolicy()
	legacyItems := s.ExportResidentWithOptions(st, "2026-12-09", pol, ExportOptions{
		UnifiedLine:              false,
		PreserveCoreProfileClass: false,
	})
	var gotLegacy *entry.ResidentLedgerItem
	for i := range legacyItems {
		if legacyItems[i].ID == coreRule.ID {
			gotLegacy = &legacyItems[i]
			break
		}
	}
	if gotLegacy == nil {
		t.Fatalf("legacy export missing %s", coreRule.ID)
	}
	if gotLegacy.MemoryClassV06 != string(entry.ClassEphemeral) || !gotLegacy.StandingDisqualified {
		t.Fatalf("legacy export = (class=%q disq=%v), want (ephemeral, true)",
			gotLegacy.MemoryClassV06, gotLegacy.StandingDisqualified)
	}

	appItems := s.ExportResidentWithOptions(st, "2026-12-09", pol, ExportOptions{
		UnifiedLine:              true,
		PreserveCoreProfileClass: true,
	})
	var gotAppCore, gotAppAdhoc *entry.ResidentLedgerItem
	for i := range appItems {
		switch appItems[i].ID {
		case coreRule.ID:
			gotAppCore = &appItems[i]
		case adhocRule.ID:
			gotAppAdhoc = &appItems[i]
		}
	}
	if gotAppCore == nil {
		t.Fatalf("applicability export missing %s", coreRule.ID)
	}
	if gotAppCore.MemoryClassV06 != string(entry.ClassCoreProfile) || gotAppCore.StandingDisqualified {
		t.Fatalf("applicability export core rule = (class=%q disq=%v), want (core_profile, false)",
			gotAppCore.MemoryClassV06, gotAppCore.StandingDisqualified)
	}
	if gotAppAdhoc == nil {
		t.Fatalf("applicability export missing %s", adhocRule.ID)
	}
	if gotAppAdhoc.MemoryClassV06 != string(entry.ClassEphemeral) || !gotAppAdhoc.StandingDisqualified {
		t.Fatalf("applicability export adhoc rule = (class=%q disq=%v), want (ephemeral, true)",
			gotAppAdhoc.MemoryClassV06, gotAppAdhoc.StandingDisqualified)
	}
}
