package portrait

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func TestV07PR1HydrateQuotesThroughMembersAndLedgerSynced(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	st := &store.State{
		Entries: map[string]*entry.Entry{
			// Abstract -> Class -> Action (2-hop Members penetration).
			"act-a1": {
				ID: "act-a1", Facet: entry.Judgement, Grain: entry.Action, Type: "decision",
				Text: "Check primary logs before conclusions", Status: entry.Candidate, Count: 1, Last: "2026-11-20",
				Origin: entry.Behavior,
				Evidence: []entry.Evidence{{
					Source: entry.SrcAssistant, Ref: "chats/persona-a1", Day: "2026-11-20",
					Who: entry.WhoSelf, Role: "user", Quote: "Always check primary logs before drawing conclusions.",
					Authority: entry.AuthDirectSelfStatement,
				}},
			},
			"act-a2": {
				ID: "act-a2", Facet: entry.Judgement, Grain: entry.Action, Type: "decision",
				Text: "Verify benchmark numbers first", Status: entry.Candidate, Count: 1, Last: "2026-11-25",
				Origin: entry.Behavior,
				Evidence: []entry.Evidence{{
					Source: entry.SrcAgent, Ref: "agents/host-a/s1", Day: "2026-11-25",
					Who: entry.WhoSelf, Role: "user", Quote: "Show measured benchmark numbers instead of estimates.",
					SessionClass: entry.SessionDirectHuman, Authority: entry.AuthDirectSelfStatement,
				}},
			},
			"cls-a": {
				ID: "cls-a", Facet: entry.Judgement, Grain: entry.Class, Type: "decision",
				Text: "Demands first-hand verification data before technical decisions", Status: entry.Stable, Count: 3, Last: "2026-11-25",
				Origin: entry.Behavior, Members: []string{"act-a1", "act-a2"},
			},
			"abs-a": {
				ID: "abs-a", Facet: entry.Judgement, Grain: entry.Abstract, Type: "decision",
				Text: "Grounds architectural choices in primary measurements and reproducible benchmarks", Status: entry.Stable, Count: 5, Last: "2026-11-25",
				Origin: entry.Behavior, Members: []string{"cls-a"},
			},
			// S6 assistant note must NOT satisfy quote hydration.
			"s6-only-leaf": {
				ID: "s6-only-leaf", Facet: entry.Persona, Grain: entry.Action, Type: "values",
				Text: "Assistant note clue only", Status: entry.Candidate, Count: 1, Last: "2026-11-24",
				Origin: entry.OriginAssistantNote,
				Evidence: []entry.Evidence{{
					Source: entry.SrcMemory, Ref: "memory/notes.md", Day: "2026-11-24",
					Who: "", Role: "assistant", Quote: "Assistant guessed this preference",
					Authority: entry.AuthAIInferred,
				}},
			},
			// Non-sensitive behavior claim with zero valid quotes: MUST be demoted from confirmed to proposed.
			"no-quote-behavior": {
				ID: "no-quote-behavior", Facet: entry.Persona, Grain: entry.Class, Type: "values",
				Text: "Prefers incremental rollouts over big-bang launches", Status: entry.Stable, Count: 4, Last: "2026-11-26",
				Origin: entry.Behavior, Members: []string{"s6-only-leaf"},
			},
			// Confirmed seed with zero quotes: EXEMPT from mandatory quote gate (stays confirmed).
			"seed-conf-no-quote": {
				ID: "seed-conf-no-quote", Facet: entry.Persona, Grain: entry.Class, Type: "role",
				Text: "Leads core platform reliability initiatives", Status: entry.Stable, Count: 2, Last: "2026-11-20",
				Origin: entry.Seed,
			},
			// User-edited claim with zero quotes: EXEMPT from mandatory quote gate (stays confirmed).
			"user-edited-no-quote": {
				ID: "user-edited-no-quote", Facet: entry.Persona, Grain: entry.Class, Type: "communication",
				Text: "Prefers brief written summaries", Status: entry.Stable, Count: 2, Last: "2026-11-22",
				Origin: entry.Behavior,
				User:   &entry.UserEdit{Text: "Prefers concise written summaries first", At: "2026-11-22T09:00:00Z"},
			},
			// Backing entry for ledger_synced guardrail (via CoveredIDs + Members).
			"lg-leaf-1": {
				ID: "lg-leaf-1", Facet: entry.Interaction, Grain: entry.Action, Type: "guardrail",
				Text: "Brief replies are focus not anger", Status: entry.Candidate, Count: 1, Last: "2026-11-28",
				Origin: entry.Behavior,
				Evidence: []entry.Evidence{{
					Source: entry.SrcAssistant, Ref: "chats/persona-g1", Day: "2026-11-28",
					Who: entry.WhoSelf, Role: "user", Quote: "Short messages just mean I am focused, not upset.",
					Authority: entry.AuthDirectSelfStatement,
				}},
			},
			"lg-cls-1": {
				ID: "lg-cls-1", Facet: entry.Interaction, Grain: entry.Class, Type: "guardrail",
				Text: "Do not misread short messages as frustration", Status: entry.Stable, Count: 2, Last: "2026-11-28",
				Origin: entry.Behavior, Members: []string{"lg-leaf-1"},
			},
		},
		Switches: map[string]entry.SwitchSetting{
			entry.K21Seeds: {Value: "on"},
		},
	}

	ledgerItems := []entry.ResidentLedgerItem{
		{
			ID: "lg-synced-1", Kind: entry.LedgerKindGuardrail, Status: entry.LedgerStatusActive,
			Text: "Do not equate terse technical messages with impatience", GuardrailExempt: true,
			EvidenceCount: 3, CoveredIDs: []string{"lg-cls-1@chats/persona-g1@2026-11-28"},
			LastEvidenceAt: "2026-11-28",
		},
		{
			// Unbacked ledger_synced guardrail with zero quotes -> demoted to proposed.
			ID: "lg-unbacked-2", Kind: entry.LedgerKindGuardrail, Status: entry.LedgerStatusActive,
			Text: "Do not assume silence implies agreement during design review", GuardrailExempt: true,
			EvidenceCount: 2, LastEvidenceAt: "2026-11-28",
		},
	}

	pt := Build(st, BuildOptions{Now: now, Lang: "en", DataThrough: "2026-11-28", LedgerItems: ledgerItems})

	// 1. Abstract claim hydrated quotes across 2 hops (abstract -> class -> action).
	var foundAbs, foundNoQuote, foundSeed, foundUserEdit, foundLedgerBacked, foundLedgerUnbacked *PortraitClaim
	for _, cl := range pt.AllClaims() {
		c := cl
		switch {
		case strings.Contains(c.Text, "reproducible benchmarks"):
			foundAbs = &c
		case strings.Contains(c.Text, "incremental rollouts"):
			foundNoQuote = &c
		case strings.Contains(c.Text, "core platform reliability"):
			foundSeed = &c
		case strings.Contains(c.Shown(), "concise written summaries"):
			foundUserEdit = &c
		case c.LedgerRef == "lg-synced-1":
			foundLedgerBacked = &c
		case c.LedgerRef == "lg-unbacked-2":
			foundLedgerUnbacked = &c
		}
	}

	if foundAbs == nil || foundAbs.Status != entry.PortraitStatusConfirmed || len(foundAbs.Quotes) != 2 {
		t.Fatalf("abstract claim should hydrate 2 leaf quotes and stay confirmed: %+v", foundAbs)
	}
	if foundLedgerBacked == nil || foundLedgerBacked.Status != entry.PortraitStatusConfirmed || len(foundLedgerBacked.Quotes) != 1 {
		t.Fatalf("ledger_synced guardrail should hydrate quote through CoveredIDs->Members: %+v", foundLedgerBacked)
	}
	if foundNoQuote == nil || foundNoQuote.Status != entry.PortraitStatusProposed || len(foundNoQuote.Quotes) != 0 {
		t.Fatalf("non-sensitive claim without quotes must be demoted to proposed: %+v", foundNoQuote)
	}
	if foundLedgerUnbacked == nil || foundLedgerUnbacked.Status != entry.PortraitStatusProposed || len(foundLedgerUnbacked.Quotes) != 0 {
		t.Fatalf("unbacked ledger_synced claim without quotes must be demoted to proposed: %+v", foundLedgerUnbacked)
	}
	if foundSeed == nil || foundSeed.Status != entry.PortraitStatusConfirmed {
		t.Fatalf("confirmed seed must remain exempt and confirmed: %+v", foundSeed)
	}
	if foundUserEdit == nil || foundUserEdit.Status != entry.PortraitStatusConfirmed {
		t.Fatalf("user-edited claim must remain exempt and confirmed: %+v", foundUserEdit)
	}

	// Deterministic build also populates sentence-level bio_sentences bound to confirmed general claim IDs.
	if len(pt.BioSentences) == 0 {
		t.Fatal("expected deterministic BioSentences to be populated")
	}
	for _, bs := range pt.BioSentences {
		if bs.Text == "" || len(bs.ClaimIDs) == 0 {
			t.Fatalf("invalid deterministic BioSentence: %+v", bs)
		}
	}
}

func TestV07PR1BioSentencesBindingValidationAndBackwardCompat(t *testing.T) {
	now := func() time.Time { return time.Date(2026, 12, 2, 11, 0, 0, 0, time.UTC) }
	st := &store.State{
		Entries: map[string]*entry.Entry{
			"id-en": {
				ID: "id-en", Facet: entry.Persona, Grain: entry.Class, Type: "role",
				Text: "Synth role holder focusing on storage reliability", Status: entry.Stable, Count: 3, Last: "2026-11-28",
				Origin: entry.Behavior,
				Evidence: []entry.Evidence{{
					Source: entry.SrcAssistant, Ref: "chats/persona-en-1", Day: "2026-11-28",
					Who: entry.WhoSelf, Role: "user", Quote: "I work as a synth role holder on storage reliability.",
					Authority: entry.AuthDirectSelfStatement,
				}},
			},
			"interest-en": {
				ID: "interest-en", Facet: entry.Persona, Grain: entry.Class, Type: "interests", Domain: entry.Life,
				Text: "Exploring macroeconomics reading in spare time", Status: entry.Stable, Count: 2, Last: "2026-11-27",
				Origin: entry.Behavior,
				Evidence: []entry.Evidence{{
					Source: entry.SrcAssistant, Ref: "chats/persona-en-2", Day: "2026-11-27",
					Who: entry.WhoSelf, Role: "user", Quote: "I enjoy reading about macroeconomics on weekends.",
					Authority: entry.AuthDirectSelfStatement,
				}},
			},
			"guard-en": {
				ID: "guard-en", Facet: entry.Persona, Grain: entry.Class, Type: "guardrail",
				Text: "Do not misread direct technical questions as anger", Status: entry.Stable, Count: 2, Last: "2026-11-28",
				Origin: entry.SelfReport, GuardrailExempt: true,
				Evidence: []entry.Evidence{{
					Source: entry.SrcAbout, Ref: "about/me", Day: "2026-11-28",
					Who: entry.WhoSelf, Role: "user", Quote: "Direct questions are analytical, not anger.",
					Authority: entry.AuthDirectSelfStatement,
				}},
			},
			"sens-en": {
				ID: "sens-en", Facet: entry.Persona, Grain: entry.Class, Type: "health",
				Text: "Tracks a placeholder health item weekly", Status: entry.Stable, Count: 2, Last: "2026-11-28",
				Origin: entry.Behavior, Categories: []entry.Category{{Name: entry.CatHealth, By: entry.ByModel}},
			},
		},
	}

	base := Build(st, BuildOptions{Now: now(), Lang: "en", DataThrough: "2026-11-28"})
	var idClaimID, interestClaimID, sensClaimID string
	for _, cl := range base.AllClaims() {
		switch {
		case strings.Contains(cl.Text, "role holder"):
			idClaimID = cl.ID
		case strings.Contains(cl.Text, "macroeconomics"):
			interestClaimID = cl.ID
		case strings.Contains(cl.Text, "placeholder health item"):
			sensClaimID = cl.ID
		}
	}
	if idClaimID == "" || interestClaimID == "" || sensClaimID == "" {
		t.Fatalf("missing test claim IDs: id=%q int=%q sens=%q", idClaimID, interestClaimID, sensClaimID)
	}

	// 1. Unknown/sensitive claim_id or role-upgrade overclaim fails attempt 1, retries, and succeeds on grounded attempt 2.
	t.Run("rejects_bad_claim_id_and_overclaim_then_accepts_grounded_retry", func(t *testing.T) {
		dir := t.TempDir()
		badResp, _ := json.Marshal(synthOutput{
			BioOverview: "Works as a professional macroeconomics analyst.",
			BioSentences: []BioSentence{
				{Text: "Works as a professional macroeconomics analyst.", ClaimIDs: []string{interestClaimID}},
			},
			DimensionSummaries: map[string]string{"identity_stage": "Synth role holder."},
		})
		goodResp, _ := json.Marshal(synthOutput{
			BioOverview: "A synth role holder focused on storage reliability. Enjoys exploring macroeconomics reading in spare time.",
			BioSentences: []BioSentence{
				{Text: "A synth role holder focused on storage reliability.", ClaimIDs: []string{idClaimID}},
				{Text: "Enjoys exploring macroeconomics reading in spare time.", ClaimIDs: []string{interestClaimID}},
			},
			DimensionSummaries: map[string]string{"identity_stage": "Focuses on storage reliability."},
		})
		fm := &seqModel{resps: []string{string(badResp), string(goodResp)}}
		got, err := Refresh(context.Background(), st, dir, RefreshOptions{Model: fm, Lang: "en", Now: now})
		if err != nil {
			t.Fatal(err)
		}
		if fm.calls != 2 {
			t.Fatalf("expected 2 model calls (1 overclaim rejected + 1 clean retry), got %d", fm.calls)
		}
		if got.Mode != ModeModel || len(got.BioSentences) != 2 {
			t.Fatalf("expected model portrait with 2 bound BioSentences, got mode=%s len=%d", got.Mode, len(got.BioSentences))
		}
		if !slices.Equal(got.BioSentences[0].ClaimIDs, []string{idClaimID}) || !slices.Equal(got.BioSentences[1].ClaimIDs, []string{interestClaimID}) {
			t.Fatalf("unexpected BioSentences bindings: %+v", got.BioSentences)
		}
		if !strings.Contains(fm.reqs[1].User, "retry_notice") {
			t.Fatalf("expected retry_notice in second prompt")
		}
	})

	// 2. Binding a sensitive or nonexistent claim_id twice falls back deterministically.
	t.Run("sensitive_or_fabricated_claim_id_falls_back_deterministically", func(t *testing.T) {
		dir := t.TempDir()
		bad1, _ := json.Marshal(synthOutput{
			BioOverview: "Monitors weekly health metrics.",
			BioSentences: []BioSentence{
				{Text: "Monitors weekly routines closely.", ClaimIDs: []string{sensClaimID}},
			},
			DimensionSummaries: map[string]string{},
		})
		bad2, _ := json.Marshal(synthOutput{
			BioOverview: "Fabricated claim reference.",
			BioSentences: []BioSentence{
				{Text: "Leads global expansion teams.", ClaimIDs: []string{"pt-doesnotexist"}},
			},
			DimensionSummaries: map[string]string{},
		})
		fm := &seqModel{resps: []string{string(bad1), string(bad2)}}
		got, err := Refresh(context.Background(), st, dir, RefreshOptions{Model: fm, Lang: "en", Now: now})
		if err != nil {
			t.Fatal(err)
		}
		if got.Mode != ModeDeterministic {
			t.Fatalf("expected deterministic fallback on invalid claim_ids, got mode=%s", got.Mode)
		}
		if len(got.BioSentences) == 0 {
			t.Fatalf("expected deterministic BioSentences on fallback")
		}
	})

	// 3. Backward compatibility: Portrait without BioSentences omits "bio_sentences" in JSON, and legacy JSON loads cleanly.
	t.Run("omitempty_backward_compatibility", func(t *testing.T) {
		p := New("en")
		p.BioOverview = "Legacy overview only."
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), `"bio_sentences"`) {
			t.Fatalf("expected bio_sentences omitempty when empty, got: %s", raw)
		}
		var decoded Portrait
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.BioOverview != "Legacy overview only." || len(decoded.BioSentences) != 0 {
			t.Fatalf("unexpected decoded legacy portrait: %+v", decoded)
		}
	})
}
