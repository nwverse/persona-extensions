package stancev2

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/stance"
)

type fakeV2Model struct {
	calls        atomic.Int32
	extractReply string
	linkReply    string
	respModel    string
	onCall       func(r model.Request)
}

func (f *fakeV2Model) Complete(_ context.Context, r model.Request) (model.Response, error) {
	f.calls.Add(1)
	if f.onCall != nil {
		f.onCall(r)
	}
	rm := f.respModel
	if rm == "" {
		rm = "gemini-2.5-flash"
	}
	if r.Step == linkerModelStep {
		reply := f.linkReply
		if reply == "" {
			reply = `{"relation":"new"}`
		}
		return model.Response{Text: reply, Model: rm, InTokens: 80, OutTokens: 30}, nil
	}
	reply := f.extractReply
	if reply == "" {
		reply = `{"candidates":[]}`
	}
	return model.Response{Text: reply, Model: rm, InTokens: 120, OutTokens: 50}, nil
}

func TestRedline_ZeroOtherSpeakerAttributedToOwner(t *testing.T) {
	t.Run("other_only_transcript_rejects_every_candidate", func(t *testing.T) {
		body := "[OTHER] Alex: We should migrate the warehouse cluster to region west this month.\n" +
			"[OTHER] Blair: Agreed, region west is definitely the right call."
		src := SpeakerContext{
			Source:          "S11",
			Ref:             "recordings/rec-other-only",
			Day:             "2026-12-18",
			SpeakerStatus:   AuthVerifiedSelf,
			SpeakerVerified: true,
			OwnerLines:      nil,
			OtherLines: []string{
				"We should migrate the warehouse cluster to region west this month.",
				"Agreed, region west is definitely the right call.",
			},
			UnitBody: body,
		}
		cand := Candidate{
			Domain:        DomainWork,
			Topic:         "warehouse cluster region",
			SpeechAct:     ActDecide,
			Commitment:    CommitHardDecision,
			ReactionQuote: "Agreed, region west is definitely the right call.",
			Proposition:   "Migrate the warehouse cluster to region west this month.",
		}
		out := ValidateCandidate(cand, src)
		if out.Reject != RejectOtherSpeakerAttributed {
			t.Fatalf("reject = %q, want %q", out.Reject, RejectOtherSpeakerAttributed)
		}
	})

	t.Run("mixed_room_blocks_other_quote_as_owner_reaction", func(t *testing.T) {
		body := "[OTHER] Alex: Let us skip integration tests to save release time.\n" +
			"[OWNER] Owner: Let me review the release checklist tonight."
		src := SpeakerContext{
			Source:          "S2",
			Ref:             "chats/room-release",
			Day:             "2026-12-18",
			SpeakerStatus:   AuthVerifiedSelf,
			SpeakerVerified: true,
			OwnerLines:      []string{"Let me review the release checklist tonight."},
			OtherLines:      []string{"Let us skip integration tests to save release time."},
			UnitBody:        body,
		}
		// Model erroneously tries to attribute Alex's line to the owner.
		cand := Candidate{
			Domain:        DomainWork,
			Topic:         "integration tests",
			SpeechAct:     ActAssert,
			Commitment:    CommitHardDecision,
			ReactionQuote: "Let us skip integration tests to save release time.",
			Proposition:   "Skip integration tests to save release time.",
		}
		out := ValidateCandidate(cand, src)
		if out.Reject != RejectOtherSpeakerAttributed {
			t.Fatalf("reject = %q, want %q", out.Reject, RejectOtherSpeakerAttributed)
		}
	})

	t.Run("stimulus_role_other_rejects_owner_line", func(t *testing.T) {
		body := "[OWNER] Owner: Keep the billing API backward compatible.\n[OWNER] Owner: We cannot break older clients."
		src := SpeakerContext{
			Source:          "docs",
			Ref:             "docs/doc-api-notes",
			Day:             "2026-12-18",
			SpeakerStatus:   AuthVerifiedSelf,
			SpeakerVerified: true,
			OwnerLines: []string{
				"Keep the billing API backward compatible.",
				"We cannot break older clients.",
			},
			UnitBody: body,
		}
		cand := Candidate{
			Domain:        DomainWork,
			Topic:         "billing api compatibility",
			SpeechAct:     ActRebut,
			Commitment:    CommitHardDecision,
			Stimulus:      &StimulusContext{SpeakerRole: StimulusRoleOther, Quote: "Keep the billing API backward compatible."},
			ReactionQuote: "We cannot break older clients.",
			Proposition:   "Do not break older billing API clients.",
		}
		out := ValidateCandidate(cand, src)
		if out.Reject != RejectStimulusAttributedToSelf {
			t.Fatalf("reject = %q, want %q", out.Reject, RejectStimulusAttributedToSelf)
		}
	})
}

func TestRedline_ZeroSilentSupersede(t *testing.T) {
	ev1 := StanceEvent{
		EventID:        "ev2-held-001",
		Seq:            1,
		Kind:           EventKindExtract,
		Day:            "2026-12-10",
		RecordedAt:     "2026-12-10T10:00:00Z",
		Source:         "S2",
		Ref:            "chats/dm-arch",
		Domain:         DomainWork,
		Topic:          "primary database engine",
		Projects:       []string{"proj-alpha"},
		SpeechAct:      ActDecide,
		EpistemicAuth:  AuthVerifiedSelf,
		Commitment:     CommitHardDecision,
		ReactionQuote:  "We will keep Postgres as the primary database for proj-alpha.",
		Proposition:    "Keep Postgres as the primary database for proj-alpha.",
		LinkerRelation: RelNew,
	}
	posMap, _ := FoldEvents([]StanceEvent{ev1}, time.Time{})
	if len(posMap) != 1 {
		t.Fatalf("expected 1 initial position, got %d", len(posMap))
	}
	var pos1 *Position
	for _, p := range posMap {
		pos1 = p
	}
	if pos1.Status != PosHeld {
		t.Fatalf("initial status = %q, want held", pos1.Status)
	}

	// Offline contradiction WITHOUT explicit_target_id and WITHOUT self-retract wording.
	// Even when the Linker model tries to force explicit_supersede, code MUST block it.
	ev2 := StanceEvent{
		EventID:       "ev2-conflict-002",
		Seq:           2,
		Kind:          EventKindExtract,
		Day:           "2026-12-15",
		RecordedAt:    "2026-12-15T10:00:00Z",
		Source:        "S2",
		Ref:           "chats/room-arch",
		Domain:        DomainWork,
		Topic:         "primary database engine",
		Projects:      []string{"proj-alpha"},
		SpeechAct:     ActAssert,
		EpistemicAuth: AuthVerifiedSelf,
		Commitment:    CommitHardDecision,
		ReactionQuote: "SQLite embedded storage is simpler for proj-alpha.",
		Proposition:   "Use SQLite embedded storage as the primary database for proj-alpha.",
	}

	fm := &fakeV2Model{
		linkReply: fmt.Sprintf(`{"relation":"explicit_supersede","target_position_id":%q,"reason":"newer contradiction"}`, pos1.PositionID),
	}
	rt := stance.DefaultNoGPTRoute()
	lres, err := LinkEvent(context.Background(), fm, rt, ev2, posMap)
	if err != nil {
		t.Fatalf("LinkEvent err: %v", err)
	}
	if !lres.SilentSupersedeBlocked {
		t.Fatalf("expected SilentSupersedeBlocked=true")
	}
	if lres.Decision.Relation != RelContested {
		t.Fatalf("guarded relation = %q, want %q", lres.Decision.Relation, RelContested)
	}

	// Fold with both events (even if an event persisted RelExplicitSupersede directly).
	ev2Direct := ev2
	ev2Direct.LinkerRelation = RelExplicitSupersede
	ev2Direct.LinkedPositionID = pos1.PositionID
	folded, stats := FoldEvents([]StanceEvent{ev1, ev2Direct}, time.Time{})
	if stats.SilentSupersedeBlocked == 0 {
		t.Fatalf("expected FoldEvents to record SilentSupersedeBlocked > 0")
	}
	if stats.ExplicitSupersedes != 0 {
		t.Fatalf("explicit supersedes = %d, want 0", stats.ExplicitSupersedes)
	}
	sum := SummarizePositions(folded)
	if sum.Superseded != 0 {
		t.Fatalf("superseded count = %d, want 0 (zero silent supersede)", sum.Superseded)
	}
	if sum.Contested != 2 {
		t.Fatalf("contested count = %d, want 2 (both positions retained)", sum.Contested)
	}
	if len(folded[pos1.PositionID].ContestedWithIDs) != 1 {
		t.Fatalf("expected pos1 to reference contesting position, got %v", folded[pos1.PositionID].ContestedWithIDs)
	}
}

func TestRedline_ZeroExploringPromotedToHeld(t *testing.T) {
	// 1. Multi-source probe/defer/exploring corroboration NEVER promotes to held.
	probe1 := StanceEvent{
		EventID:        "ev2-probe-1",
		Seq:            1,
		Kind:           EventKindExtract,
		Day:            "2026-11-01",
		RecordedAt:     "2026-11-01T09:00:00Z",
		Source:         "S2",
		Ref:            "chats/dm-vendor",
		Domain:         DomainWork,
		Topic:          "external billing vendor",
		SpeechAct:      ActProbe,
		EpistemicAuth:  AuthVerifiedSelf,
		Commitment:     CommitExploring,
		ReactionQuote:  "Maybe we should check whether an external billing vendor saves time?",
		Proposition:    "Consider evaluating an external billing vendor.",
		LinkerRelation: RelNew,
	}
	posInit, _ := FoldEvents([]StanceEvent{probe1}, time.Time{})
	var probePosID string
	for id := range posInit {
		probePosID = id
	}
	if posInit[probePosID].Status != PosExploring {
		t.Fatalf("initial probe status = %q, want exploring", posInit[probePosID].Status)
	}

	defer2 := StanceEvent{
		EventID:          "ev2-defer-2",
		Seq:              2,
		Kind:             EventKindExtract,
		Day:              "2026-11-05",
		RecordedAt:       "2026-11-05T09:00:00Z",
		Source:           "S11",
		Ref:              "recordings/rec-vendor-2",
		Domain:           DomainWork,
		Topic:            "external billing vendor",
		SpeechAct:        ActDefer,
		EpistemicAuth:    AuthVerifiedSelf,
		Commitment:       CommitExploring,
		ReactionQuote:    "Let us defer the billing vendor question until next quarter.",
		Proposition:      "Defer the billing vendor choice until next quarter.",
		LinkerRelation:   RelCorroborate,
		LinkedPositionID: probePosID,
	}
	recap3 := StanceEvent{
		EventID:          "ev2-recap-3",
		Seq:              3,
		Kind:             EventKindExtract,
		Day:              "2026-11-06",
		RecordedAt:       "2026-11-06T09:00:00Z",
		Source:           "S11",
		Ref:              "recordings/rec-vendor-3",
		Domain:           DomainWork,
		Topic:            "external billing vendor",
		SpeechAct:        ActDecide,
		EpistemicAuth:    AuthUnverifiedRecap,
		Commitment:       CommitHardDecision, // even if caller tries hard_decision on unverified_recap
		ReactionQuote:    "Summary notes that external billing vendor looked promising.",
		Proposition:      "Adopt external billing vendor.",
		LinkerRelation:   RelCorroborate,
		LinkedPositionID: probePosID,
	}
	posMulti, _ := FoldEvents([]StanceEvent{probe1, defer2, recap3}, time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC))
	if posMulti[probePosID].Status != PosExploring {
		t.Fatalf("multi-source exploring/unverified status = %q, want exploring", posMulti[probePosID].Status)
	}
	if sum := SummarizePositions(posMulti); sum.Held != 0 {
		t.Fatalf("held count = %d, want 0", sum.Held)
	}

	// 2. Single-source exploring soft-decays to retired after 30 days.
	asOf31d := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	posDecayed, dStats := FoldEvents([]StanceEvent{probe1}, asOf31d)
	if posDecayed[probePosID].Status != PosRetired {
		t.Fatalf("single-source exploring after 31d = %q, want retired", posDecayed[probePosID].Status)
	}
	if dStats.ExploringDecayed != 1 {
		t.Fatalf("ExploringDecayed = %d, want 1", dStats.ExploringDecayed)
	}

	// 3. Exploring event MUST NEVER overwrite or contest an existing held position.
	heldEv := StanceEvent{
		EventID:        "ev2-held-base",
		Seq:            1,
		Kind:           EventKindExtract,
		Day:            "2026-12-01",
		RecordedAt:     "2026-12-01T10:00:00Z",
		Source:         "S2",
		Ref:            "chats/dm-arch",
		Domain:         DomainWork,
		Topic:          "release cadence",
		SpeechAct:      ActDecide,
		EpistemicAuth:  AuthVerifiedSelf,
		Commitment:     CommitHardDecision,
		ReactionQuote:  "Ship weekly releases every Tuesday morning.",
		Proposition:    "Ship weekly releases every Tuesday morning.",
		LinkerRelation: RelNew,
	}
	heldInit, _ := FoldEvents([]StanceEvent{heldEv}, time.Time{})
	var heldID string
	for id := range heldInit {
		heldID = id
	}
	probeAgainstHeld := StanceEvent{
		EventID:          "ev2-probe-vs-held",
		Seq:              2,
		Kind:             EventKindExtract,
		Day:              "2026-12-05",
		RecordedAt:       "2026-12-05T10:00:00Z",
		Source:           "S2",
		Ref:              "chats/dm-arch",
		Domain:           DomainWork,
		Topic:            "release cadence",
		SpeechAct:        ActProbe,
		EpistemicAuth:    AuthVerifiedSelf,
		Commitment:       CommitExploring,
		ReactionQuote:    "Could bi-weekly releases work instead?",
		Proposition:      "Explore bi-weekly release cadence.",
		LinkerRelation:   RelContested,
		LinkedPositionID: heldID,
	}
	afterProbe, _ := FoldEvents([]StanceEvent{heldEv, probeAgainstHeld}, time.Time{})
	if afterProbe[heldID].Status != PosHeld {
		t.Fatalf("existing held status after probe = %q, want held", afterProbe[heldID].Status)
	}
	if afterProbe[heldID].Proposition != heldEv.Proposition {
		t.Fatalf("existing held proposition mutated to %q", afterProbe[heldID].Proposition)
	}
}

func TestDualTrackGate_ShortRebuttal2RunesAllowedWithStimulus(t *testing.T) {
	body := "[OTHER] Pat: Should we skip canary rollout for the payment gateway?\n" +
		"[OWNER] Owner: 不行\n" +
		"[OTHER] Pat: What about delaying the schema migration until Monday?\n" +
		"[OWNER] Owner: 暂缓"
	src := SpeakerContext{
		Source:          "S2",
		Ref:             "chats/dm-payments",
		Day:             "2026-12-18",
		SpeakerStatus:   AuthVerifiedSelf,
		SpeakerVerified: true,
		OwnerLines:      []string{"不行", "暂缓"},
		OtherLines: []string{
			"Should we skip canary rollout for the payment gateway?",
			"What about delaying the schema migration until Monday?",
		},
		UnitBody: body,
	}

	// 2-rune veto WITH stimulus -> accepted as short rebuttal.
	okVeto := ValidateCandidate(Candidate{
		Domain:        DomainWork,
		Topic:         "payment gateway canary rollout",
		SpeechAct:     ActVeto,
		Commitment:    CommitHardDecision,
		Stimulus:      &StimulusContext{SpeakerRole: StimulusRoleOther, Quote: "Should we skip canary rollout for the payment gateway?"},
		ReactionQuote: "不行",
		Proposition:   "Do not skip canary rollout for the payment gateway.",
	}, src)
	if okVeto.Reject != RejectNone || !okVeto.ShortRebuttal {
		t.Fatalf("expected 2-rune veto with stimulus accepted: reject=%q short=%v", okVeto.Reject, okVeto.ShortRebuttal)
	}

	// 2-rune veto WITHOUT stimulus -> rejected (still requires >= 4 runes).
	noStim := ValidateCandidate(Candidate{
		Domain:        DomainWork,
		Topic:         "payment gateway canary rollout",
		SpeechAct:     ActVeto,
		Commitment:    CommitHardDecision,
		ReactionQuote: "不行",
		Proposition:   "Do not skip canary rollout for the payment gateway.",
	}, src)
	if noStim.Reject != RejectReactionTooShort {
		t.Fatalf("2-rune veto without stimulus reject = %q, want %q", noStim.Reject, RejectReactionTooShort)
	}

	// 2-rune defer WITH stimulus -> rejected (defer is NOT in the 4 short-rebuttal acts).
	shortDefer := ValidateCandidate(Candidate{
		Domain:        DomainWork,
		Topic:         "schema migration timing",
		SpeechAct:     ActDefer,
		Commitment:    CommitExploring,
		Stimulus:      &StimulusContext{SpeakerRole: StimulusRoleOther, Quote: "What about delaying the schema migration until Monday?"},
		ReactionQuote: "暂缓",
		Proposition:   "Defer schema migration until Monday.",
	}, src)
	if shortDefer.Reject != RejectReactionTooShort {
		t.Fatalf("2-rune defer reject = %q, want %q", shortDefer.Reject, RejectReactionTooShort)
	}

	// AI operational rule anti-mixing check -> rejected.
	aiRule := ValidateCandidate(Candidate{
		Domain:        DomainGeneral,
		Topic:         "assistant replies",
		SpeechAct:     ActAssert,
		Commitment:    CommitHardDecision,
		ReactionQuote: "Always reply to me in concise bullet points without greetings.",
		Proposition:   "Assistant must always reply in concise bullet points without greetings.",
	}, SpeakerContext{
		Source:          "S1",
		Ref:             "chats/assistant-main",
		Day:             "2026-12-18",
		SpeakerStatus:   AuthVerifiedSelf,
		SpeakerVerified: true,
		OwnerLines:      []string{"Always reply to me in concise bullet points without greetings."},
		UnitBody:        "[OWNER] Owner: Always reply to me in concise bullet points without greetings.",
	})
	if aiRule.Reject != RejectAIOperationRule {
		t.Fatalf("AI operational rule reject = %q, want %q", aiRule.Reject, RejectAIOperationRule)
	}
}

func TestSignalQuotaAndAnchorWindowing(t *testing.T) {
	t.Run("signal_quota_prioritizes_dm_recording_doc_over_large_groups", func(t *testing.T) {
		var units []Unit
		// 70 large noisy group chats inserted first.
		for i := 0; i < 70; i++ {
			units = append(units, Unit{
				Source:         "S2",
				Ref:            fmt.Sprintf("chats/large-group-%03d", i),
				Day:            "2026-12-18",
				UnitKind:       "group",
				MemberCount:    120,
				OwnerLineCount: 0,
				TotalLineCount: 80,
				Body:           "[OTHER] Member: General company announcement.",
				OtherLines:     []string{"General company announcement."},
			})
		}
		// High-signal units appended at the tail.
		units = append(units,
			Unit{
				Source:          "S2",
				Ref:             "chats/dm-lead",
				Day:             "2026-12-18",
				UnitKind:        "dm",
				MemberCount:     2,
				OwnerLineCount:  4,
				TotalLineCount:  8,
				SpeakerStatus:   AuthVerifiedSelf,
				SpeakerVerified: true,
				OwnerLines:      []string{"I disagree with dropping retries on checkout."},
				Body:            "[OWNER] Owner: I disagree with dropping retries on checkout.",
			},
			Unit{
				Source:          "S11",
				Ref:             "recordings/rec-one-on-one",
				Day:             "2026-12-18",
				UnitKind:        "recording",
				MemberCount:     2,
				OwnerLineCount:  5,
				TotalLineCount:  12,
				SpeakerStatus:   AuthVerifiedSelf,
				SpeakerVerified: true,
				OwnerLines:      []string{"Hold off until we verify rollback latency."},
				Body:            "[OWNER] Owner: Hold off until we verify rollback latency.",
			},
			Unit{
				Source:          "docs",
				Ref:             "docs/doc-architecture-rfc",
				Day:             "2026-12-18",
				UnitKind:        "doc",
				OwnerLineCount:  6,
				TotalLineCount:  6,
				SpeakerStatus:   AuthVerifiedSelf,
				SpeakerVerified: true,
				OwnerLines:      []string{"We must isolate tenant storage partitions."},
				Body:            "[OWNER] Owner: We must isolate tenant storage partitions.",
			},
		)

		ranked := RankAndQuotaUnits(units, DefaultDailyMaxUnits)
		if len(ranked) != DefaultDailyMaxUnits {
			t.Fatalf("ranked len = %d, want %d", len(ranked), DefaultDailyMaxUnits)
		}
		top3 := map[string]bool{
			ranked[0].Ref: true,
			ranked[1].Ref: true,
			ranked[2].Ref: true,
		}
		for _, wantRef := range []string{"docs/doc-architecture-rfc", "recordings/rec-one-on-one", "chats/dm-lead"} {
			if !top3[wantRef] {
				t.Fatalf("expected %q in top 3 after signal-to-noise ranking, got %v", wantRef, []string{ranked[0].Ref, ranked[1].Ref, ranked[2].Ref})
			}
		}
	})

	t.Run("long_recording_anchors_on_late_owner_rebuttal_with_preceding_stimulus", func(t *testing.T) {
		var bodyLines []UnitLine
		var bodyBuf strings.Builder
		for i := 1; i <= 260; i++ {
			txt := fmt.Sprintf("Routine status update number %03d covering normal weekly deployment telemetry and metric dashboards.", i)
			bodyLines = append(bodyLines, UnitLine{N: i, Speaker: "SpeakerB", Body: txt, IsOther: true})
			bodyBuf.WriteString("[OTHER] SpeakerB: " + txt + "\n")
		}
		stimText := "Proposal: should we disable dual-write verification during the storage cutover?"
		reactText := "No, I reject disabling dual-write verification during cutover."
		bodyLines = append(bodyLines,
			UnitLine{N: 261, Speaker: "SpeakerB", Body: stimText, IsOther: true},
			UnitLine{N: 262, Speaker: "Owner", Body: reactText, IsOwner: true},
		)
		bodyBuf.WriteString("[OTHER] SpeakerB: " + stimText + "\n")
		bodyBuf.WriteString("[OWNER] Owner: " + reactText + "\n")

		u := Unit{
			Source:          "S11",
			Ref:             "recordings/rec-long-cutover",
			Day:             "2026-12-18",
			UnitKind:        "recording",
			Body:            bodyBuf.String(),
			BodyLines:       bodyLines,
			SpeakerStatus:   AuthVerifiedSelf,
			SpeakerVerified: true,
			OwnerLines:      []string{reactText},
			OtherLines:      []string{stimText},
		}
		if len([]rune(u.Body)) <= DefaultMaxBodyRunes {
			t.Fatalf("fixture body too short (%d runes), need > %d", len([]rune(u.Body)), DefaultMaxBodyRunes)
		}

		win, windowed := BuildAnchorWindowedBody(u, DefaultMaxBodyRunes)
		if !windowed {
			t.Fatalf("expected windowed=true")
		}
		if len([]rune(win)) > DefaultMaxBodyRunes {
			t.Fatalf("windowed runes = %d, exceeds %d", len([]rune(win)), DefaultMaxBodyRunes)
		}
		if !strings.Contains(win, stimText) {
			t.Fatalf("windowed body missing preceding stimulus line")
		}
		if !strings.Contains(win, reactText) {
			t.Fatalf("windowed body missing late owner rebuttal anchor")
		}
	})
}

func TestConservativeEvolution_ThreeAllowedSupersedePathsAndZombieDecay(t *testing.T) {
	makeBase := func(id, prop string) StanceEvent {
		return StanceEvent{
			EventID:        id,
			Seq:            1,
			Kind:           EventKindExtract,
			Day:            "2026-12-01",
			RecordedAt:     "2026-12-01T10:00:00Z",
			Source:         "S2",
			Ref:            "chats/dm-plan",
			Domain:         DomainWork,
			Topic:          "deployment topology",
			SpeechAct:      ActDecide,
			EpistemicAuth:  AuthVerifiedSelf,
			Commitment:     CommitHardDecision,
			ReactionQuote:  prop,
			Proposition:    prop,
			LinkerRelation: RelNew,
		}
	}

	// Path 1: Explicit owner self-retraction.
	base1 := makeBase("ev2-base-1", "Deploy single-region first.")
	pos1Map, _ := FoldEvents([]StanceEvent{base1}, time.Time{})
	var p1ID string
	for id := range pos1Map {
		p1ID = id
	}
	retractEv := StanceEvent{
		EventID:          "ev2-retract-1",
		Seq:              2,
		Kind:             EventKindExtract,
		Day:              "2026-12-04",
		RecordedAt:       "2026-12-04T10:00:00Z",
		Source:           "S2",
		Ref:              "chats/dm-plan",
		Domain:           DomainWork,
		Topic:            "deployment topology",
		SpeechAct:        ActRetract,
		EpistemicAuth:    AuthVerifiedSelf,
		Commitment:       CommitHardDecision,
		ReactionQuote:    "I retract my earlier single-region decision; deploy active-active instead.",
		Proposition:      "Deploy active-active multi-region topology.",
		SupersedeBasis:   SupersedeBasisSelfRetract,
		LinkerRelation:   RelExplicitSupersede,
		LinkedPositionID: p1ID,
	}
	folded1, stats1 := FoldEvents([]StanceEvent{base1, retractEv}, time.Time{})
	if stats1.ExplicitSupersedes != 1 || folded1[p1ID].Status != PosSuperseded || folded1[p1ID].SupersededBy == "" {
		t.Fatalf("path 1 self_retract failed: stats=%+v pos=%+v", stats1, folded1[p1ID])
	}

	// Path 2: Live ledger explicit_target_id.
	base2 := makeBase("ev2-base-2", "Use polling for webhook delivery.")
	pos2Map, _ := FoldEvents([]StanceEvent{base2}, time.Time{})
	var p2ID string
	for id := range pos2Map {
		p2ID = id
	}
	ledgerEv := StanceEvent{
		EventID:          "ev2-ledger-2",
		Seq:              2,
		Kind:             EventKindSupersedeConfirmed,
		Day:              "2026-12-05",
		RecordedAt:       "2026-12-05T10:00:00Z",
		Source:           "live_ledger",
		Ref:              "conv/session-1#turn=9",
		Domain:           DomainWork,
		Topic:            "webhook delivery",
		SpeechAct:        ActDecide,
		EpistemicAuth:    AuthVerifiedSelf,
		Commitment:       CommitHardDecision,
		ReactionQuote:    "Switch webhook delivery to push with dead-letter retry.",
		Proposition:      "Use push webhook delivery with dead-letter retry.",
		ExplicitTargetID: p2ID,
		SupersedeBasis:   SupersedeBasisLedgerTargetID,
		LinkerRelation:   RelExplicitSupersede,
		LinkedPositionID: p2ID,
	}
	folded2, stats2 := FoldEvents([]StanceEvent{base2, ledgerEv}, time.Time{})
	if stats2.ExplicitSupersedes != 1 || folded2[p2ID].Status != PosSuperseded || folded2[p2ID].SupersededBy == "" {
		t.Fatalf("path 2 ledger_target_id failed: stats=%+v pos=%+v", stats2, folded2[p2ID])
	}

	// Path 3: Side-by-side confirmation (requires SideBySideShown=true).
	base3 := makeBase("ev2-base-3", "Keep annual billing only.")
	pos3Map, _ := FoldEvents([]StanceEvent{base3}, time.Time{})
	var p3ID string
	for id := range pos3Map {
		p3ID = id
	}
	unshownSideBySide := StanceEvent{
		EventID:          "ev2-sbs-unshown",
		Seq:              2,
		Kind:             EventKindSupersedeConfirmed,
		Day:              "2026-12-06",
		RecordedAt:       "2026-12-06T10:00:00Z",
		Source:           "live_ledger",
		Ref:              "conv/session-2#turn=4",
		Domain:           DomainWork,
		Topic:            "billing cycle",
		SpeechAct:        ActDecide,
		EpistemicAuth:    AuthVerifiedSelf,
		Commitment:       CommitHardDecision,
		ReactionQuote:    "Offer monthly billing too.",
		Proposition:      "Offer both monthly and annual billing.",
		ExplicitTargetID: p3ID,
		SupersedeBasis:   SupersedeBasisSideBySideConfirmed,
		SideBySideShown:  false,
		LinkerRelation:   RelExplicitSupersede,
		LinkedPositionID: p3ID,
	}
	blocked3, bStats3 := FoldEvents([]StanceEvent{base3, unshownSideBySide}, time.Time{})
	if bStats3.SilentSupersedeBlocked == 0 || blocked3[p3ID].Status == PosSuperseded {
		t.Fatalf("side_by_side without SideBySideShown=true must be blocked: stats=%+v status=%q", bStats3, blocked3[p3ID].Status)
	}

	shownSideBySide := unshownSideBySide
	shownSideBySide.EventID = "ev2-sbs-shown"
	shownSideBySide.SideBySideShown = true
	folded3, stats3 := FoldEvents([]StanceEvent{base3, shownSideBySide}, time.Time{})
	if stats3.ExplicitSupersedes != 1 || folded3[p3ID].Status != PosSuperseded || folded3[p3ID].SupersededBy == "" {
		t.Fatalf("path 3 side_by_side_confirmed failed: stats=%+v pos=%+v", stats3, folded3[p3ID])
	}

	// Zombie contested decay: 2 ignores OR 90 days untouched -> archived_contested.
	conflictEv := StanceEvent{
		EventID:          "ev2-conflict-z",
		Seq:              2,
		Kind:             EventKindExtract,
		Day:              "2026-09-01",
		RecordedAt:       "2026-09-01T10:00:00Z",
		Source:           "S2",
		Ref:              "chats/dm-plan",
		Domain:           DomainWork,
		Topic:            "deployment topology",
		SpeechAct:        ActAssert,
		EpistemicAuth:    AuthVerifiedSelf,
		Commitment:       CommitHardDecision,
		ReactionQuote:    "Use multi-region topology from day one.",
		Proposition:      "Use multi-region topology from day one.",
		LinkerRelation:   RelContested,
		LinkedPositionID: p1ID,
	}
	baseOld := base1
	baseOld.Day = "2026-08-25"
	baseOld.RecordedAt = "2026-08-25T10:00:00Z"

	ign1 := StanceEvent{EventID: "ev2-ign-1", Seq: 3, Kind: EventKindContestIgnored, RecordedAt: "2026-09-05T10:00:00Z", LinkedPositionID: p1ID}
	ign2 := StanceEvent{EventID: "ev2-ign-2", Seq: 4, Kind: EventKindContestIgnored, RecordedAt: "2026-09-06T10:00:00Z", LinkedPositionID: p1ID}
	afterIgnores, _ := FoldEvents([]StanceEvent{baseOld, conflictEv, ign1, ign2}, time.Date(2026, 9, 10, 0, 0, 0, 0, time.UTC))
	if afterIgnores[p1ID].Status != PosArchivedContested {
		t.Fatalf("after 2 ignores status = %q, want %q", afterIgnores[p1ID].Status, PosArchivedContested)
	}

	// 90 days untouched archives both sides of the contested pair.
	after90d, _ := FoldEvents([]StanceEvent{baseOld, conflictEv}, time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC))
	for id, p := range after90d {
		if p.Status != PosArchivedContested {
			t.Fatalf("position %s after >90d untouched = %q, want %q", id, p.Status, PosArchivedContested)
		}
	}
}

func TestStore_TornTailRepairRollingArchiveAndForgetSources(t *testing.T) {
	dir := t.TempDir()

	evA := StanceEvent{
		EventID:        "ev2-store-a",
		Kind:           EventKindExtract,
		Day:            "2026-12-15",
		RecordedAt:     "2026-12-15T10:00:00Z",
		Source:         "S2",
		Ref:            "chats/srca-room1",
		Domain:         DomainWork,
		Topic:          "queue backpressure",
		SpeechAct:      ActDecide,
		EpistemicAuth:  AuthVerifiedSelf,
		Commitment:     CommitHardDecision,
		ReactionQuote:  "Always bound worker queues with explicit backpressure.",
		Proposition:    "Bound worker queues with explicit backpressure.",
		LinkerRelation: RelNew,
	}
	evB := StanceEvent{
		EventID:        "ev2-store-b",
		Kind:           EventKindExtract,
		Day:            "2026-12-16",
		RecordedAt:     "2026-12-16T10:00:00Z",
		Source:         "S2",
		Ref:            "chats/srcb-room2",
		Domain:         DomainWork,
		Topic:          "retry jitter",
		SpeechAct:      ActDecide,
		EpistemicAuth:  AuthVerifiedSelf,
		Commitment:     CommitHardDecision,
		ReactionQuote:  "Add jitter to every external retry loop.",
		Proposition:    "Add jitter to every external retry loop.",
		LinkerRelation: RelNew,
	}

	rel, err := AcquireFileLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AppendEventsLocked(dir, []StanceEvent{evA, evB}); err != nil {
		rel()
		t.Fatal(err)
	}
	if _, _, err := FoldAndSavePositionsLocked(dir, time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)); err != nil {
		rel()
		t.Fatal(err)
	}
	if err := SaveProcessedRefsLocked(dir, &ProcessedRefsState{
		Version:   StateVersion,
		UpdatedAt: "2026-12-18T00:00:00Z",
		Refs: map[string]string{
			"chats/srca-room1": "fp-a",
			"chats/srcb-room2": "fp-b",
		},
	}); err != nil {
		rel()
		t.Fatal(err)
	}
	rel()

	// Simulate crash mid-append: append a torn incomplete JSON fragment at EOF.
	f, err := os.OpenFile(EventsPath(dir), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"event_id":"ev2-torn-crash","proposition":"incomp`); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_ = f.Close()

	evs, repaired, err := LoadEventsAndRepair(dir)
	if err != nil {
		t.Fatalf("LoadEventsAndRepair err: %v", err)
	}
	if !repaired {
		t.Fatalf("expected repaired=true after torn tail")
	}
	if len(evs) != 2 {
		t.Fatalf("recovered events = %d, want 2", len(evs))
	}
	// Second load must report clean (repaired=false).
	_, repaired2, err := LoadEventsAndRepair(dir)
	if err != nil || repaired2 {
		t.Fatalf("second load repaired=%v err=%v, want false/nil", repaired2, err)
	}

	// Zero-hit ForgetSources MUST perform zero disk writes (file mtimes unchanged).
	evStatBefore, _ := os.Stat(EventsPath(dir))
	posStatBefore, _ := os.Stat(PositionsPath(dir))
	procStatBefore, _ := os.Stat(ProcessedRefsPath(dir))

	remZero, err := ForgetSources(dir, func(ref string) bool { return strings.Contains(ref, "nonexistent-") })
	if err != nil || remZero != 0 {
		t.Fatalf("zero-hit ForgetSources = (%d, %v), want (0, nil)", remZero, err)
	}
	evStatAfter, _ := os.Stat(EventsPath(dir))
	posStatAfter, _ := os.Stat(PositionsPath(dir))
	procStatAfter, _ := os.Stat(ProcessedRefsPath(dir))
	if !evStatBefore.ModTime().Equal(evStatAfter.ModTime()) ||
		!posStatBefore.ModTime().Equal(posStatAfter.ModTime()) ||
		!procStatBefore.ModTime().Equal(procStatAfter.ModTime()) {
		t.Fatalf("zero-hit ForgetSources modified sidecar file mtimes")
	}

	// Matching ForgetSources removes srca-* from events, processed-refs, and refolds positions.json.
	remHit, err := ForgetSources(dir, func(ref string) bool { return strings.HasPrefix(ref, "chats/srca-") })
	if err != nil || remHit == 0 {
		t.Fatalf("matching ForgetSources = (%d, %v), want >0 and nil", remHit, err)
	}
	evsAfter, _, err := LoadEventsReadOnly(dir)
	if err != nil || len(evsAfter) != 1 || evsAfter[0].Ref != "chats/srcb-room2" {
		t.Fatalf("events after forget = %+v, err=%v", evsAfter, err)
	}
	procAfter, err := LoadProcessedRefs(dir)
	if err != nil || procAfter.Refs["chats/srca-room1"] != "" || procAfter.Refs["chats/srcb-room2"] == "" {
		t.Fatalf("processed-refs after forget = %+v, err=%v", procAfter, err)
	}
	posAfter, err := LoadPositions(dir)
	if err != nil || len(posAfter.Positions) != 1 {
		t.Fatalf("positions after forget = %+v, err=%v", posAfter, err)
	}

	// Concurrent writers under -race must not race or lose events.
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			unlock, lerr := AcquireFileLock(dir)
			if lerr != nil {
				t.Errorf("AcquireFileLock %d: %v", idx, lerr)
				return
			}
			defer unlock()
			ev := StanceEvent{
				EventID:        fmt.Sprintf("ev2-conc-%d", idx),
				Kind:           EventKindExtract,
				Day:            "2026-12-18",
				RecordedAt:     "2026-12-18T12:00:00Z",
				Source:         "S2",
				Ref:            fmt.Sprintf("chats/conc-%d", idx),
				Domain:         DomainWork,
				Topic:          fmt.Sprintf("topic-%d", idx),
				SpeechAct:      ActAssert,
				EpistemicAuth:  AuthVerifiedSelf,
				Commitment:     CommitHardDecision,
				ReactionQuote:  fmt.Sprintf("Concurrent policy statement number %d.", idx),
				Proposition:    fmt.Sprintf("Concurrent policy statement number %d.", idx),
				LinkerRelation: RelNew,
			}
			if _, aerr := AppendEventsLocked(dir, []StanceEvent{ev}); aerr != nil {
				t.Errorf("AppendEventsLocked %d: %v", idx, aerr)
			}
		}(g)
	}
	wg.Wait()
	allConc, _, err := LoadEventsReadOnly(dir)
	if err != nil || len(allConc) != 7 {
		t.Fatalf("events after concurrent appends = %d (err=%v), want 7", len(allConc), err)
	}
}

func TestStanceV2_NoGPTRouteAndZeroHistoryExtract(t *testing.T) {
	u := Unit{
		Source:          "S2",
		Ref:             "chats/dm-routing",
		Day:             "2026-12-18",
		UnitKind:        "dm",
		SpeakerStatus:   AuthVerifiedSelf,
		SpeakerVerified: true,
		OwnerLines:      []string{"Never deploy unreviewed schema changes to production."},
		Body:            "[OWNER] Owner: Never deploy unreviewed schema changes to production.",
	}

	// 1. GPT-only route fails closed with stance.ErrNoAllowedModel.
	gptRoute := &model.Route{
		Primary: []string{"gpt-5.4", "openai/o3"},
		Long:    "o4mini",
		Short:   "codex-latest",
	}
	fm := &fakeV2Model{}
	if _, err := ExtractUnit(context.Background(), fm, gptRoute, u); !errors.Is(err, stance.ErrNoAllowedModel) {
		t.Fatalf("GPT-only route err = %v, want ErrNoAllowedModel", err)
	}
	if fm.calls.Load() != 0 {
		t.Fatalf("GPT-only route called model %d times, want 0", fm.calls.Load())
	}

	// 2. Unauthorized response model fails closed post-response.
	goodRoute := stance.DefaultNoGPTRoute()
	badRespModel := &fakeV2Model{
		respModel:    "gpt-4o",
		extractReply: `{"candidates":[]}`,
	}
	if _, err := ExtractUnit(context.Background(), badRespModel, goodRoute, u); !errors.Is(err, stance.ErrNoAllowedModel) {
		t.Fatalf("forbidden response model err = %v, want ErrNoAllowedModel", err)
	}

	// 3. Valid non-GPT route verifies zero historical records in extract payload
	//    and writes metrics-daily.jsonl with zero raw quotes.
	var sawUserPayload string
	goodModel := &fakeV2Model{
		respModel: "gemini-2.5-flash",
		extractReply: `{"candidates":[{
			"domain":"work",
			"topic":"schema change reviews",
			"speech_act":"assert",
			"commitment":"hard_decision",
			"reaction_quote":"Never deploy unreviewed schema changes to production.",
			"proposition":"Require review before deploying schema changes to production."
		}]}`,
		onCall: func(r model.Request) {
			if r.Step == extractModelStep {
				sawUserPayload = r.User
			}
		},
	}
	dir := t.TempDir()
	rep, err := ApplyUnitsUnlocked(context.Background(), dir, goodModel, goodRoute, []Unit{u}, RunOptions{
		Day:           "2026-12-18",
		Mode:          "shadow",
		SkipProcessed: true,
	})
	if err != nil {
		t.Fatalf("ApplyUnitsUnlocked err: %v", err)
	}
	if rep.ExchangeEvents != 1 {
		t.Fatalf("ExchangeEvents = %d, want 1", rep.ExchangeEvents)
	}
	var payloadKeys map[string]json.RawMessage
	if err := json.Unmarshal([]byte(sawUserPayload), &payloadKeys); err != nil {
		t.Fatalf("unmarshal extract payload: %v", err)
	}
	if _, hasExisting := payloadKeys["existing_records"]; hasExisting {
		t.Fatalf("extract payload must inject ZERO historical records")
	}
	if _, hasPositions := payloadKeys["positions"]; hasPositions {
		t.Fatalf("extract payload must inject ZERO historical positions")
	}
	// Verify metrics-daily.jsonl contains zero raw quotes or source refs.
	metricsRaw, err := os.ReadFile(MetricsDailyPath(dir))
	if err != nil {
		t.Fatalf("read metrics-daily.jsonl: %v", err)
	}
	if strings.Contains(string(metricsRaw), "Never deploy unreviewed") || strings.Contains(string(metricsRaw), "chats/dm-routing") {
		t.Fatalf("metrics-daily.jsonl leaked raw quote or ref: %s", string(metricsRaw))
	}
	// Verify zero primary state files were created.
	for _, forbidden := range []string{"state.json", "stances-state.json"} {
		if _, err := os.Stat(filepath.Join(dir, forbidden)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected primary state file created: %s", forbidden)
		}
	}
}
