package entry

import "testing"

func TestMatchesExplicitHardCueVocabularyAndSeparation(t *testing.T) {
	positives := []string{
		"This is a red line for warehouse labeling.",
		"Treat this as a hard rule on every shipping run.",
		"Keep sealed crates dry; this requirement is non-negotiable.",
		"Skipping the moisture check is strictly forbidden.",
		"There is zero tolerance for unlabeled seed trays.",
		"Bottom line: never mix fertilizer batches before testing.",
		"Mark this as a hard rule for the greenhouse checklist.",
	}
	for _, q := range positives {
		if !MatchesExplicitHardCue(q) {
			t.Errorf("MatchesExplicitHardCue(%q) = false, want true", q)
		}
	}

	// Ordinary frustration phrases and ordinary confirmation/pinning words must NOT match explicitHardCue.
	negatives := []string{
		"",
		"   ",
		"Never do that again when sorting crates.",
		"Stop asking me about the north shelf order.",
		"Confirmed, looks right.",
		"Yes, pin this note for later.",
		"Agreed, please keep the greenhouse log tidy.",
	}
	for _, q := range negatives {
		if MatchesExplicitHardCue(q) {
			t.Errorf("MatchesExplicitHardCue(%q) = true, want false", q)
		}
	}
}

func TestExplicitHardCueEvidenceHitRequiresStrictDirect(t *testing.T) {
	const cueQuote = "This is a red line: always verify crate seals before loading."

	cases := []struct {
		name string
		ev   Evidence
		hint SessionQuoteHint
		want bool
	}{
		{
			name: "strict_direct_owner_quote_hits",
			ev: Evidence{
				Source:       SrcAssistant,
				Ref:          "chats/orchard-main",
				Day:          "2026-12-10",
				Who:          WhoSelf,
				Role:         "user",
				Authority:    AuthDirectSelfStatement,
				SessionClass: SessionDirectHuman,
			},
			want: true,
		},
		{
			name: "legacy_unknown_session_blocked_by_strict",
			ev: Evidence{
				Source:    SrcAgent,
				Ref:       "agents/host-a/enkeep.ses_1001",
				Day:       "2026-12-10",
				Who:       WhoSelf,
				Role:      "user",
				Authority: AuthDirectSelfStatement,
			},
			want: false,
		},
		{
			name: "dispatched_hint_blocked_ahead_of_authority",
			ev: Evidence{
				Source:    SrcAgent,
				Ref:       "agents/host-a/ses-auto-1",
				Day:       "2026-12-10",
				Who:       WhoSelf,
				Role:      "user",
				Authority: AuthDirectSelfStatement,
			},
			hint: SessionQuoteHint{
				ByPersona:    true,
				SessionClass: SessionDispatchedTask,
			},
			want: false,
		},
		{
			name: "weak_worktree_path_blocked_by_strict",
			ev: Evidence{
				Source:       SrcAgent,
				Ref:          "agents/host-a/ses-work-1",
				Day:          "2026-12-10",
				Who:          WhoSelf,
				Role:         "user",
				Authority:    AuthDirectSelfStatement,
				SessionClass: SessionCodingAgent,
			},
			hint: SessionQuoteHint{
				Cwd: "/workspace/_worktrees/task-todo_sample",
			},
			want: false,
		},
		{
			name: "empty_authority_and_session_class_blocked_by_strict",
			ev: Evidence{
				Source: SrcLedger,
				Ref:    "ledger/2026-12-10",
				Day:    "2026-12-10",
				Who:    WhoSelf,
				Role:   "user",
			},
			want: false,
		},
		{
			name: "reported_speech_blocked",
			ev: Evidence{
				Source:       SrcAssistant,
				Ref:          "chats/orchard-main",
				Day:          "2026-12-10",
				Who:          WhoSelf,
				Role:         "user",
				Reported:     true,
				Authority:    AuthDirectSelfStatement,
				SessionClass: SessionDirectHuman,
			},
			want: false,
		},
		{
			name: "assistant_role_blocked",
			ev: Evidence{
				Source:       SrcAssistant,
				Ref:          "chats/orchard-main",
				Day:          "2026-12-10",
				Who:          WhoSelf,
				Role:         "assistant",
				Authority:    AuthDirectSelfStatement,
				SessionClass: SessionDirectHuman,
			},
			want: false,
		},
		{
			name: "non_self_who_blocked",
			ev: Evidence{
				Source:       SrcChat,
				Ref:          "chats/orchard-team",
				Day:          "2026-12-10",
				Who:          "person:colleague-a",
				Role:         "user",
				Authority:    AuthDirectSelfStatement,
				SessionClass: SessionDirectHuman,
			},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ExplicitHardCueEvidenceHit(tc.ev, tc.hint, cueQuote)
			if got != tc.want {
				t.Fatalf("ExplicitHardCueEvidenceHit = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestFindRootEntryExplicitHardCueEnforcesRootGranularity(t *testing.T) {
	directEv := Evidence{
		Source:       SrcAssistant,
		Ref:          "chats/orchard-main",
		Day:          "2026-12-10",
		Who:          WhoSelf,
		Role:         "user",
		Authority:    AuthDirectSelfStatement,
		SessionClass: SessionDirectHuman,
		Quote:        "Treat this as a hard rule: weigh every seed sack before sealing.",
	}

	root := &Entry{
		ID:       "e-root",
		Status:   Stable,
		Evidence: []Evidence{directEv},
	}
	if q, ok := FindRootEntryExplicitHardCue(root, nil, nil); !ok || q == "" {
		t.Fatalf("expected root entry with strict direct cue to hit, got (%q, %v)", q, ok)
	}

	child := &Entry{
		ID:       "e-child",
		Parent:   "e-parent",
		Status:   Stable,
		Evidence: []Evidence{directEv},
	}
	if q, ok := FindRootEntryExplicitHardCue(child, nil, nil); ok {
		t.Fatalf("child member must not trigger explicit hard cue, got (%q, %v)", q, ok)
	}

	merged := &Entry{
		ID:         "e-merged",
		MergedInto: "e-root",
		Status:     Stable,
		Evidence:   []Evidence{directEv},
	}
	if q, ok := FindRootEntryExplicitHardCue(merged, nil, nil); ok {
		t.Fatalf("merged entry must not trigger explicit hard cue, got (%q, %v)", q, ok)
	}

	// Aggregate shell with cold MemberSummary confirmation and Members, but no direct inline Evidence.
	aggregate := &Entry{
		ID:      "e-agg",
		Grain:   Class,
		Status:  Stable,
		Members: []string{"e-child"},
		MemberSummary: &MemberSummary{
			Overview: &MemberOverviewSummary{
				HasUserConfirmed: true,
				CueDays:          []string{"2026-12-10"},
			},
		},
		Pinned:   true,
		Verdicts: []Verdict{{By: "user", Mark: "right"}},
	}
	if q, ok := FindRootEntryExplicitHardCue(aggregate, nil, nil); ok {
		t.Fatalf("aggregate shell without direct root cue must not inherit child/cold confirmations, got (%q, %v)", q, ok)
	}
}
