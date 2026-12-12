package ledger

import (
	"bytes"
	"log"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

// All fixtures in this file are synthetic, neutral examples with invented identifiers.

func a1cConfirmedHard(id string) *LedgerRule {
	return &LedgerRule{
		ID:             id,
		Kind:           KindRule,
		Scope:          "global",
		Text:           "Return library books before the listed due date",
		Status:         StatusHard,
		Origin:         OriginSeedConfirmed,
		ConfirmedBy:    "seed",
		HardReason:     HardSeedHard,
		EvidenceIDs:    []string{"ev-" + strings.TrimPrefix(id, "lr-")},
		FirstSeen:      "2026-12-01",
		LastEvidenceAt: "2026-12-10",
	}
}

func a1cAutoHard(id string) *LedgerRule {
	return &LedgerRule{
		ID:                 id,
		Kind:               KindRule,
		Scope:              "global",
		Text:               "Keep garden tools locked after use",
		Status:             StatusHard,
		Origin:             OriginExtracted,
		ConfirmedBy:        "evidence_auto",
		HardReason:         HardViolationPromoted,
		GuardrailExempt:    true,
		PermissionPolarity: PermissionNeutral,
		FirstSeen:          "2026-12-01",
		LastEvidenceAt:     "2026-12-10",
	}
}

func TestA1CRuleObservationDoesNotInheritEventCategoriesOrSpace(t *testing.T) {
	s := NewState()
	ev := ObservationEvent{
		EntryID:     "ev-aaaaaaaaaa",
		Kind:        KindRule,
		Scope:       "global",
		Text:        "Label kitchen shelves by storage type",
		Day:         "2026-12-10",
		Categories:  []string{"synthetic_sensitive_category"},
		OriginSpace: "garden-space",
	}
	res := Record(s, ev, "2026-12-10")
	if !res.Created || res.RuleID == "" {
		t.Fatalf("first observation result = %+v, want created rule", res)
	}
	r := s.Resolve(res.RuleID)
	if r == nil {
		t.Fatalf("created rule %q not found", res.RuleID)
	}
	if len(r.Categories) != 0 || r.OriginSpace != "" {
		t.Fatalf("new KindRule inherited event sensitivity: categories=%v origin_space=%q", r.Categories, r.OriginSpace)
	}

	ev.EntryID = "ev-bbbbbbbbbb"
	ev.Day = "2026-12-11"
	ev.LedgerRef = r.ID
	Record(s, ev, "2026-12-11")
	if len(r.Categories) != 0 || r.OriginSpace != "" {
		t.Fatalf("matched KindRule inherited event sensitivity: categories=%v origin_space=%q", r.Categories, r.OriginSpace)
	}
}

func TestA1CConfirmedHardTombstoneIsolationAndRulePageRetirement(t *testing.T) {
	origLogOut := log.Writer()
	var logBuf bytes.Buffer
	log.SetOutput(&logBuf)
	defer log.SetOutput(origLogOut)

	s := NewState()
	hard := a1cConfirmedHard("lr-aaaaaaaaaa")
	s.Rules[hard.ID] = hard

	retired := s.RetireByLineage("", []string{"ev-aaaaaaaaaa"}, "", "hub_mark_wrong", "2026-12-11", "wrong")
	if len(retired) != 0 {
		t.Fatalf("evidence-only rejection retired %v, want no rules", retired)
	}
	if hard.Status != StatusHard {
		t.Fatalf("confirmed hard status = %q, want hard", hard.Status)
	}
	if s.IsRuleTombstoned(hard) {
		t.Fatal("evidence-only rejection must not tombstone a confirmed-hard rule")
	}
	if !s.IsLineageTombstoned(hard.ID, hard.BaseEvidenceIDs(), hard.Text) {
		t.Fatal("shared lineage tombstone should still be recorded for other consumers")
	}
	logLine := logBuf.String()
	if !strings.Contains(logLine, `"op":"tombstone_isolated"`) || !strings.Contains(logLine, hard.ID) {
		t.Fatalf("missing text-free tombstone_isolated audit event: %q", logLine)
	}
	if strings.Contains(logLine, hard.Text) {
		t.Fatalf("audit log leaked rule text: %q", logLine)
	}

	// A later observation carrying the rejected evidence must not retire or resurrect the hard rule.
	ar := Record(s, ObservationEvent{
		EntryID: "ev-aaaaaaaaaa", LedgerRef: hard.ID, Kind: KindRule, Scope: "global",
		Text: hard.Text, Day: "2026-12-11",
	}, "2026-12-11")
	if ar.Tombstoned || hard.Status != StatusHard {
		t.Fatalf("observation after isolated tombstone: result=%+v status=%q", ar, hard.Status)
	}

	explicit := a1cConfirmedHard("lr-bbbbbbbbbb")
	explicit.EvidenceIDs = []string{"ev-bbbbbbbbbb"}
	s.Rules[explicit.ID] = explicit
	if !s.RetireRuleWithTombstone(explicit.ID, "ledger_retire", "2026-12-11", "user_retire") {
		t.Fatal("explicit rule-page retirement failed")
	}
	if explicit.Status != StatusRetired || !s.IsRuleTombstoned(explicit) {
		t.Fatalf("explicit retirement: status=%q tombstoned=%t", explicit.Status, s.IsRuleTombstoned(explicit))
	}

	items := s.ExportResidentWithPolicy(nil, "2026-12-11", DefaultPolicy())
	for _, it := range items {
		if it.ID == explicit.ID {
			t.Fatal("explicitly retired hard rule exported into resident carrier")
		}
	}
}

func TestA1CRulePageRetirementMarkerSurvivesLaterLineageRejections(t *testing.T) {
	s := NewState()
	hard := a1cConfirmedHard("lr-aaaaaaaaaa")
	s.Rules[hard.ID] = hard

	s.AddLineageTombstone(entry.LineageTombstone{
		LedgerRef: hard.ID, EvidenceIDs: []string{"ev-aaaaaaaaaa"},
		MarkedBy: "ledger_retire", MarkedAt: "2026-12-10", Reason: "retired",
	})
	s.AddLineageTombstone(entry.LineageTombstone{
		LedgerRef: hard.ID, EvidenceIDs: []string{"ev-aaaaaaaaaa", "ev-cccccccccc"},
		MarkedBy: "portrait_reject", MarkedAt: "2026-12-11", Reason: "portrait_rejected",
	})
	if len(s.RejectedLineages) != 1 {
		t.Fatalf("same-target tombstones coalesced into %d, want 1", len(s.RejectedLineages))
	}
	if !s.IsRuleTombstoned(hard) {
		t.Fatal("later lineage rejection erased the explicit rule-page retirement marker")
	}

	other := a1cConfirmedHard("lr-bbbbbbbbbb")
	other.EvidenceIDs = []string{"ev-aaaaaaaaaa"}
	s.Rules[other.ID] = other
	s.AddLineageTombstone(entry.LineageTombstone{
		LedgerRef: other.ID, EvidenceIDs: []string{"ev-aaaaaaaaaa"},
		MarkedBy: "ledger_retire", MarkedAt: "2026-12-11", Reason: "retired",
	})
	if len(s.RejectedLineages) != 2 {
		t.Fatalf("distinct explicit targets coalesced: %+v", s.RejectedLineages)
	}
}

func TestA1CMergeRulesDoesNotAbsorbOrRewriteHardRules(t *testing.T) {
	s := NewState()
	active := &LedgerRule{
		ID: "lr-cccccccccc", Kind: KindRule, Scope: "global", Text: "Sort seed packets by month",
		CompactText: "Sort seed packets", Status: StatusActive, Origin: OriginExtracted,
		EvidenceIDs: []string{"ev-cccccccccc"},
	}
	hardDrop := a1cConfirmedHard("lr-aaaaaaaaaa")
	hardDrop.Text = "Never leave the greenhouse door open during frost"
	hardDrop.CompactText = "Keep the greenhouse door closed in frost"
	s.Rules[active.ID] = active
	s.Rules[hardDrop.ID] = hardDrop

	if err := s.MergeRules(active.ID, []string{hardDrop.ID}, "rewritten active text", "rewritten compact", "", nil, "2026-12-11"); err != nil {
		t.Fatal(err)
	}
	if hardDrop.Status != StatusHard || hardDrop.MergedInto != "" {
		t.Fatalf("hard drop was merged away: status=%q merged_into=%q", hardDrop.Status, hardDrop.MergedInto)
	}
	if hardDrop.Text != "Never leave the greenhouse door open during frost" || hardDrop.CompactText != "Keep the greenhouse door closed in frost" {
		t.Fatalf("hard drop text changed: %+v", hardDrop)
	}

	hardKeep := a1cConfirmedHard("lr-bbbbbbbbbb")
	hardKeep.Text = "Check the library book return slot before closing"
	hardKeep.CompactText = "Check the return slot"
	other := &LedgerRule{
		ID: "lr-dddddddddd", Kind: KindRule, Scope: "global", Text: "Count returned books",
		Status: StatusActive, Origin: OriginExtracted, EvidenceIDs: []string{"ev-dddddddddd"},
	}
	s.Rules[hardKeep.ID] = hardKeep
	s.Rules[other.ID] = other
	if err := s.MergeRules(hardKeep.ID, []string{other.ID}, "model replacement text", "model replacement compact", "", nil, "2026-12-11"); err != nil {
		t.Fatal(err)
	}
	if hardKeep.Text != "Check the library book return slot before closing" || hardKeep.CompactText != "Check the return slot" {
		t.Fatalf("hard keep wording rewritten: text=%q compact=%q", hardKeep.Text, hardKeep.CompactText)
	}
	if !strings.Contains(strings.Join(hardKeep.EvidenceIDs, ","), "ev-dddddddddd") {
		t.Fatalf("hard keep did not absorb evidence: %v", hardKeep.EvidenceIDs)
	}
}

func TestA1CAutoHardStandingQualificationBoundaries(t *testing.T) {
	pol := DefaultPolicy() // shadow mode must not block an automatic hard rule.

	t.Run("missing user quote", func(t *testing.T) {
		r := a1cAutoHard("lr-aaaaaaaaaa")
		ok, reason := NewState().standingQualifiedWithReason(r, nil, "2026-12-11", pol, false)
		if ok || reason != entry.ExitReasonAutoHardNoUserQuote {
			t.Fatalf("qualified=%t reason=%q, want false/%q", ok, reason, entry.ExitReasonAutoHardNoUserQuote)
		}
		if r.Status != StatusHard {
			t.Fatalf("status changed to %q, want hard", r.Status)
		}
	})

	t.Run("safety gate", func(t *testing.T) {
		r := a1cAutoHard("lr-bbbbbbbbbb")
		r.Text = "Visitors may use the garden gate without asking"
		r.PermissionPolarity = PermissionGrantOrRelax
		r.PromotionBasis = &PromotionBasis{QuoteIDs: []string{"ev-bbbbbbbbbb"}}
		ok, reason := NewState().standingQualifiedWithReason(r, nil, "2026-12-11", pol, false)
		if ok || reason != entry.ExitReasonAutoHardSafetyBlocked {
			t.Fatalf("qualified=%t reason=%q, want false/%q", ok, reason, entry.ExitReasonAutoHardSafetyBlocked)
		}
		if r.Status != StatusHard {
			t.Fatalf("status changed to %q, want hard", r.Status)
		}
	})

	t.Run("breadth and shadow exempt", func(t *testing.T) {
		r := a1cAutoHard("lr-cccccccccc")
		r.PromotionBasis = &PromotionBasis{
			QuoteIDs: []string{"ev-cccccccccc"},
			Method:   PromotionMethod1107Strict,
		}
		r.HydratedWeeks = []string{"2026-W50"}
		r.HydratedSceneTypes = []string{entry.SceneAssistantChat}
		ok, reason := NewState().standingQualifiedWithReason(r, nil, "2026-12-11", pol, false)
		if !ok || reason != "" {
			t.Fatalf("qualified=%t reason=%q, want true/empty", ok, reason)
		}
	})
}

func TestA1CResidentProjectionCarriesConfirmationAndDisqualificationReason(t *testing.T) {
	s := NewState()
	noQuote := a1cAutoHard("lr-aaaaaaaaaa")
	blocked := a1cAutoHard("lr-bbbbbbbbbb")
	blocked.PermissionPolarity = PermissionGrantOrRelax
	blocked.PromotionBasis = &PromotionBasis{QuoteIDs: []string{"ev-bbbbbbbbbb"}}
	allowed := a1cAutoHard("lr-cccccccccc")
	allowed.PromotionBasis = &PromotionBasis{QuoteIDs: []string{"ev-cccccccccc"}}
	confirmed := a1cConfirmedHard("lr-dddddddddd")
	for _, r := range []*LedgerRule{noQuote, blocked, allowed, confirmed} {
		s.Rules[r.ID] = r
	}

	items := s.ExportAllWithPolicy(nil, "2026-12-11", DefaultPolicy())
	byID := make(map[string]entry.ResidentLedgerItem, len(items))
	for _, it := range items {
		byID[it.ID] = it
	}
	if got := byID[noQuote.ID]; !got.StandingDisqualified || got.StandingDisqualifiedReason != entry.ExitReasonAutoHardNoUserQuote || got.ConfirmedBy != "evidence_auto" {
		t.Fatalf("no-quote projection = %+v", got)
	}
	if got := byID[blocked.ID]; !got.StandingDisqualified || got.StandingDisqualifiedReason != entry.ExitReasonAutoHardSafetyBlocked {
		t.Fatalf("safety-blocked projection = %+v", got)
	}
	if got := byID[allowed.ID]; got.StandingDisqualified || got.StandingDisqualifiedReason != "" {
		t.Fatalf("allowed auto-hard projection = %+v", got)
	}
	if got := byID[confirmed.ID]; got.StandingDisqualified || got.StandingDisqualifiedReason != "" || got.ConfirmedBy != "seed" {
		t.Fatalf("confirmed-hard projection = %+v", got)
	}
}

func TestA1CUnifiedLinePathsUseRuleTombstonePolicy(t *testing.T) {
	s := NewState()
	hard := a1cConfirmedHard("lr-aaaaaaaaaa")
	s.Rules[hard.ID] = hard
	s.RejectedLineages = []entry.LineageTombstone{
		{
			LedgerRef: hard.ID, EvidenceIDs: hard.BaseEvidenceIDs(),
			MarkedBy: "portrait_reject", MarkedAt: "2026-12-11", Reason: "portrait_rejected",
		},
		{
			EvidenceIDs: hard.BaseEvidenceIDs(),
			MarkedBy:    "hub_mark_wrong", MarkedAt: "2026-12-11", Reason: "wrong",
		},
	}

	day := "2026-12-11"
	opts := ExportOptions{UnifiedLine: true}
	items := s.ExportResidentWithOptions(nil, day, DefaultPolicy(), opts)
	if len(items) != 1 || items[0].ID != hard.ID {
		t.Fatalf("unified export with non-rule tombstones = %+v, want the confirmed-hard rule", items)
	}
	formatted := s.FormatResidentLines(nil, day, DefaultPolicy(), opts)
	if len(formatted) != 1 || formatted[0].Primary == nil || formatted[0].Primary.ID != hard.ID {
		t.Fatalf("unified formatting with non-rule tombstones = %+v, want the confirmed-hard rule", formatted)
	}

	s.AddLineageTombstone(entry.LineageTombstone{
		LedgerRef: hard.ID, EvidenceIDs: hard.BaseEvidenceIDs(),
		MarkedBy: "ledger_retire", MarkedAt: day, Reason: "retired",
	})
	if items = s.ExportResidentWithOptions(nil, day, DefaultPolicy(), opts); len(items) != 0 {
		t.Fatalf("unified export after explicit retirement = %+v, want none", items)
	}
	if formatted = s.FormatResidentLines(nil, day, DefaultPolicy(), opts); len(formatted) != 0 {
		t.Fatalf("unified formatting after explicit retirement = %+v, want none", formatted)
	}
}
