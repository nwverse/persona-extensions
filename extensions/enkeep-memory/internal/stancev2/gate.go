package stancev2

import (
	"strings"
	"time"
	"unicode"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/stance"
)

const (
	minStandardReactionRunes = 4
	minShortRebuttalRunes    = 2
)

// Candidate is one raw model-extracted exchange-pair candidate before the
// deterministic dual-track speaker and anti-mixing gate.
type Candidate struct {
	Domain                 string           `json:"domain"`
	Topic                  string           `json:"topic"`
	SpeechAct              string           `json:"speech_act"`
	Commitment             string           `json:"commitment"`
	Stimulus               *StimulusContext `json:"stimulus,omitempty"`
	ReactionQuote          string           `json:"reaction_quote"`
	Proposition            string           `json:"proposition"`
	Condition              string           `json:"condition,omitempty"`
	Projects               []string         `json:"projects,omitempty"`
	Entities               []string         `json:"entities,omitempty"`
	Locator                string           `json:"locator,omitempty"`
	IsAssistantInstruction bool             `json:"is_assistant_instruction,omitempty"`
}

// SpeakerContext provides authoritative unit provenance for dual-track gating.
// Fields are constructed exclusively from host/unit metadata, never from model output.
type SpeakerContext struct {
	Source          string
	Ref             string
	Day             string
	Locator         string
	SpeakerStatus   string
	SpeakerVerified bool
	StaleFetchedAt  string
	OriginSpace     string
	Projects        []string
	RecordedAt      string
	OwnerLines      []string
	OtherLines      []string
	UnitBody        string
}

// GateOutcome carries the validated StanceEvent plus diagnostic metadata.
type GateOutcome struct {
	Event            StanceEvent
	ShortRebuttal    bool
	SelfRetractValid bool
	Reject           RejectReason
}

// selfRetractMarkers require explicit owner self-referential retraction wording
// for the offline self_retract supersede path.
var selfRetractMarkers = []string{
	"i retract", "i take back", "taking back my", "retract my", "withdraw my",
	"changing my mind", "changed my mind", "reversing my earlier", "reverse my earlier",
	"reversed my previous", "override my earlier", "scratch my earlier", "forget what i said",
	"撤回", "收回我", "收回之前", "收回刚才", "收回上次", "我改口", "我推翻之前",
	"推翻我之前", "推翻之前", "收回原话", "作废我之前", "撤销我之前",
}

// HasExplicitSelfRetractSignal reports whether quote carries explicit
// self-referential owner retraction wording.
func HasExplicitSelfRetractSignal(quote string) bool {
	low := strings.ToLower(strings.TrimSpace(quote))
	if low == "" {
		return false
	}
	for _, m := range selfRetractMarkers {
		if strings.Contains(low, m) {
			return true
		}
	}
	return false
}

// ValidateCandidate runs the Stimulus-Response dual-track speaker gate and the
// AI operational rule anti-mixing check.
//
// Hard invariants enforced here:
//  1. Other participants' lines may ONLY enter Stimulus, NEVER ReactionQuote
//     and NEVER verified_self.
//  2. ReactionQuote must appear verbatim (normalized) in UnitBody, and on any
//     unit with speaker attribution it MUST match OwnerLines (100% owner-line hit)
//     and never match OtherLines-only.
//  3. Minimum reaction quote length is 4 normalized runes by default, relaxed to
//     2 normalized runes ONLY when a verified non-owner Stimulus is attached AND
//     speech_act is in {veto, rebut, condition, probe}.
//  4. AI/assistant operational rules are hard-rejected via stance.IsAIOperationRule.
//  5. probe/defer acts and unverified speaker contexts are capped at exploring
//     commitment so they can never be promoted to held.
func ValidateCandidate(cand Candidate, src SpeakerContext) GateOutcome {
	prop := strings.TrimSpace(cand.Proposition)
	if prop == "" {
		return GateOutcome{Reject: RejectEmptyProposition}
	}
	act := normalizeSpeechAct(cand.SpeechAct)
	if act == "" {
		return GateOutcome{Reject: RejectInvalidSpeechAct}
	}
	domain := normalizeDomain(cand.Domain)
	if domain == "" {
		return GateOutcome{Reject: RejectInvalidDomain}
	}
	topic := strings.TrimSpace(cand.Topic)
	cond := strings.TrimSpace(cand.Condition)
	reaction := strings.TrimSpace(cand.ReactionQuote)

	// Anti-mixing gate: reject AI/assistant operational rules before any attribution.
	if cand.IsAssistantInstruction ||
		stance.IsAIOperationRule(topic, prop, cond, reaction) ||
		stance.IsAIOperationRule(topic, reaction, "", "") {
		return GateOutcome{Reject: RejectAIOperationRule}
	}

	if reaction == "" {
		return GateOutcome{Reject: RejectMissingReactionQuote}
	}

	unitBodyTrimmed := strings.TrimSpace(src.UnitBody)
	unitBodyNorm := normalizeMatchRunes(unitBodyTrimmed)

	// Verify optional Stimulus (strictly non-owner track).
	var verifiedStim *StimulusContext
	if cand.Stimulus != nil && strings.TrimSpace(cand.Stimulus.Quote) != "" {
		stimRole := normalizeStimulusRole(cand.Stimulus.SpeakerRole)
		if stimRole == "" {
			return GateOutcome{Reject: RejectStimulusAttributedToSelf}
		}
		stimQuote := strings.TrimSpace(cand.Stimulus.Quote)
		stimNorm := normalizeMatchRunes(stimQuote)
		if len([]rune(stimNorm)) < minShortRebuttalRunes {
			return GateOutcome{Reject: RejectStimulusNotInBody}
		}
		if unitBodyNorm != "" && !strings.Contains(unitBodyNorm, stimNorm) {
			return GateOutcome{Reject: RejectStimulusNotInBody}
		}
		// Stimulus must not be an owner-only utterance when speaker lines are resolved.
		if len(src.OwnerLines) > 0 && stimRole == StimulusRoleOther {
			stimOwner := quoteMatchesAnyLine(stimQuote, src.OwnerLines, minShortRebuttalRunes)
			stimOther := len(src.OtherLines) > 0 && quoteMatchesAnyLine(stimQuote, src.OtherLines, minShortRebuttalRunes)
			if stimOwner && !stimOther {
				return GateOutcome{Reject: RejectStimulusAttributedToSelf}
			}
		}
		verifiedStim = &StimulusContext{
			SpeakerRole: stimRole,
			Quote:       stimQuote,
			Locator:     strings.TrimSpace(cand.Stimulus.Locator),
		}
	}

	// Determine effective minimum reaction length:
	// 2 normalized runes ONLY with a verified stimulus AND speech_act in {veto, rebut, condition, probe}.
	minRunes := minStandardReactionRunes
	allowShort := verifiedStim != nil && IsShortRebuttalAct(act)
	if allowShort {
		minRunes = minShortRebuttalRunes
	}

	reactionNorm := normalizeMatchRunes(reaction)
	reactionRuneLen := len([]rune(reactionNorm))
	if reactionRuneLen < minRunes {
		return GateOutcome{Reject: RejectReactionTooShort}
	}
	if unitBodyNorm != "" && !strings.Contains(unitBodyNorm, reactionNorm) {
		return GateOutcome{Reject: RejectReactionNotInBody}
	}

	// Dual-track speaker attribution verification.
	// Redline 1: Other participants' utterances may NEVER become owner reactions
	// or verified_self events.
	hasOwnerLines := len(src.OwnerLines) > 0
	hasOtherLines := len(src.OtherLines) > 0
	matchedOwner := hasOwnerLines && quoteMatchesAnyLine(reaction, src.OwnerLines, minRunes)
	matchedOther := hasOtherLines && quoteMatchesAnyLine(reaction, src.OtherLines, minRunes)

	if hasOtherLines && !hasOwnerLines {
		// Multi-speaker unit where the owner did not speak at all.
		return GateOutcome{Reject: RejectOtherSpeakerAttributed}
	}
	if matchedOther && !matchedOwner {
		return GateOutcome{Reject: RejectOtherSpeakerAttributed}
	}
	if hasOwnerLines && !matchedOwner {
		// Owner lines are resolved on this unit, yet the reaction quote does not
		// appear in any owner utterance -> reject to uphold 100% owner-line hit.
		return GateOutcome{Reject: RejectOtherSpeakerAttributed}
	}

	// Enforce speaker epistemic authority ceiling from SpeakerContext.
	auth := normalizeEpistemicAuth(src.SpeakerStatus)
	if auth == "" {
		if src.SpeakerVerified {
			auth = AuthVerifiedSelf
		} else {
			auth = AuthUnverifiedRecap
		}
	}
	if auth == AuthVerifiedSelf && !src.SpeakerVerified {
		auth = AuthUnverifiedRecap
	}
	if auth == AuthVerifiedSelf && hasOwnerLines && !matchedOwner {
		return GateOutcome{Reject: RejectOtherSpeakerAttributed}
	}
	// Short 2-3 rune rebuttals require verified owner attribution so unverified
	// recaps cannot accidentally match 2-rune fragments.
	isShortRebuttal := allowShort && reactionRuneLen < minStandardReactionRunes
	if isShortRebuttal && auth != AuthVerifiedSelf {
		return GateOutcome{Reject: RejectReactionTooShort}
	}

	// Normalize commitment axis conservatively.
	commit := normalizeCommitment(cand.Commitment)
	if commit == "" {
		switch act {
		case ActDecide, ActVeto, ActRetract:
			commit = CommitHardDecision
		case ActCondition:
			commit = CommitConditional
		case ActProbe, ActDefer:
			commit = CommitExploring
		default:
			commit = CommitExploring
		}
	}
	// probe and defer NEVER carry hard_decision or conditional commitment.
	if act == ActProbe || act == ActDefer {
		commit = CommitExploring
	}
	if act == ActCondition && commit == CommitHardDecision {
		commit = CommitConditional
	}
	// Unverified sources NEVER carry hard_decision or conditional commitment.
	if auth != AuthVerifiedSelf && (commit == CommitHardDecision || commit == CommitConditional) {
		commit = CommitExploring
	}

	recordedAt := strings.TrimSpace(src.RecordedAt)
	if recordedAt == "" && strings.TrimSpace(src.Day) != "" {
		if t, err := time.Parse("2006-01-02", strings.TrimSpace(src.Day)); err == nil {
			recordedAt = t.UTC().Format(time.RFC3339)
		}
	}
	if recordedAt == "" {
		recordedAt = time.Now().UTC().Format(time.RFC3339)
	}

	locator := strings.TrimSpace(cand.Locator)
	if locator == "" {
		locator = strings.TrimSpace(src.Locator)
	}

	ev := StanceEvent{
		Kind:           EventKindExtract,
		Day:            strings.TrimSpace(src.Day),
		RecordedAt:     recordedAt,
		Source:         strings.TrimSpace(src.Source),
		Ref:            strings.TrimSpace(src.Ref),
		Locator:        locator,
		Domain:         domain,
		Topic:          topic,
		OriginSpace:    strings.TrimSpace(src.OriginSpace),
		Projects:       mergeUniqueSortedLowerStrings(src.Projects, cand.Projects),
		Entities:       mergeUniqueSortedStrings(nil, cand.Entities),
		SpeechAct:      act,
		EpistemicAuth:  auth,
		Commitment:     commit,
		Stimulus:       verifiedStim,
		ReactionQuote:  reaction,
		Proposition:    prop,
		Condition:      cond,
		StaleFetchedAt: strings.TrimSpace(src.StaleFetchedAt),
	}
	selfRetractValid := act == ActRetract && auth == AuthVerifiedSelf && HasExplicitSelfRetractSignal(reaction)
	if selfRetractValid {
		ev.SupersedeBasis = SupersedeBasisSelfRetract
	}
	ev.EventID = DeterministicEventID(ev)

	return GateOutcome{
		Event:            ev,
		ShortRebuttal:    isShortRebuttal,
		SelfRetractValid: selfRetractValid,
		Reject:           RejectNone,
	}
}

func quoteMatchesAnyLine(quote string, lines []string, minRunes int) bool {
	qn := normalizeMatchRunes(quote)
	if len([]rune(qn)) < minRunes {
		return false
	}
	for _, line := range lines {
		ln := normalizeMatchRunes(line)
		if ln != "" && strings.Contains(ln, qn) {
			return true
		}
	}
	return false
}

func normalizeMatchRunes(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}
