package stance

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
)

// ErrNoAllowedModel is returned when no permitted non-GPT model remains after
// allowlist + denylist filtering, when a forbidden CLI provider/command is
// requested, or when a model response arrives from an unauthorized model.
var ErrNoAllowedModel = errors.New("stance extraction route has no allowed non-GPT model")

// DefaultAllowedModelPrefixes defines the default allowlist of non-GPT model
// families permitted for stance extraction (Gemini and Claude families).
var DefaultAllowedModelPrefixes = []string{"gemini-", "claude-"}

// DefaultNoGPTRoute returns the default permitted route for offline CLI stance
// extraction: Gemini Flash primary, Claude Sonnet long fallback, Claude Haiku
// short fallback.
func DefaultNoGPTRoute() *model.Route {
	return &model.Route{
		Primary:   []string{"gemini-2.5-flash"},
		Long:      "claude-sonnet-5-5",
		Short:     "claude-haiku-5-5",
		LongAbove: 16000,
		Timeout:   180,
	}
}

var (
	// Matches o1/o3/o4/o5/... series including compact variants such as o1preview,
	// o3@2025, o4mini, o5, openai/o3-mini, etc.
	forbiddenOSeriesRe = regexp.MustCompile(`(^|[/._:@-])o[1-9]($|[/._:@-]|mini|preview|pro|high|low|medium|[0-9])`)
	// Explicit non-GPT CLI binaries permitted for stance-backfill -model-cmd.
	allowedCLIModelCmds = []string{"claude", "gemini", "pi"}
)

// IsForbiddenGPTModel reports whether modelName matches any forbidden OpenAI,
// GPT, Codex, Azure OpenAI, legacy completion, moderation, or o-series model.
func IsForbiddenGPTModel(modelName string) bool {
	s := strings.ToLower(strings.TrimSpace(modelName))
	if s == "" {
		return false
	}
	if idx := strings.IndexAny(s, " \t"); idx >= 0 {
		s = s[:idx]
	}
	for _, sub := range []string{
		"gpt", "openai", "codex", "chatgpt",
		"davinci", "babbage", "curie", "ada-002",
		"computer-use", "omni-moderation",
		"azure/", "azure:",
	} {
		if strings.Contains(s, sub) {
			return true
		}
	}
	if forbiddenOSeriesRe.MatchString(s) {
		return true
	}
	return false
}

// IsAllowedStanceModel enforces BOTH the denylist (IsForbiddenGPTModel) and
// prefix allowlist (DefaultAllowedModelPrefixes plus any optional extra
// non-GPT prefixes). Unknown custom aliases or unallowlisted providers fail closed.
func IsAllowedStanceModel(modelName string, extraAllowPrefixes ...string) bool {
	s := strings.ToLower(strings.TrimSpace(modelName))
	if s == "" {
		return false
	}
	if idx := strings.IndexAny(s, " \t"); idx >= 0 {
		s = s[:idx]
	}
	if IsForbiddenGPTModel(s) {
		return false
	}
	// Strip optional provider prefix (e.g. "google/gemini-2.5-flash" or
	// "anthropic/claude-sonnet-5-5"), rejecting forbidden providers first.
	base := s
	if slash := strings.LastIndexByte(s, '/'); slash >= 0 {
		prov := s[:slash]
		if strings.Contains(prov, "openai") || strings.Contains(prov, "azure") {
			return false
		}
		base = s[slash+1:]
	}
	if base == "" {
		return false
	}
	for _, pfx := range DefaultAllowedModelPrefixes {
		if strings.HasPrefix(base, pfx) {
			return true
		}
	}
	for _, rawPfx := range extraAllowPrefixes {
		pfx := strings.ToLower(strings.TrimSpace(rawPfx))
		if pfx == "" || IsForbiddenGPTModel(pfx) {
			continue
		}
		if strings.HasPrefix(base, pfx) || strings.HasPrefix(s, pfx) {
			return true
		}
	}
	return false
}

// ModelMatchesAllowedChain verifies a response's reported model ID after a call
// returns: it must pass IsAllowedStanceModel and match one of the candidates in
// chain (either exact, stripped-provider exact, or a version-suffixed variant of
// a chain candidate such as "gemini-2.5-flash-001").
func ModelMatchesAllowedChain(respModel string, chain []string, extraAllowPrefixes ...string) bool {
	rm := strings.ToLower(strings.TrimSpace(respModel))
	if rm == "" || !IsAllowedStanceModel(rm, extraAllowPrefixes...) {
		return false
	}
	stripProvider := func(m string) string {
		if slash := strings.LastIndexByte(m, '/'); slash >= 0 {
			return m[slash+1:]
		}
		return m
	}
	rmBase := stripProvider(rm)
	for _, raw := range chain {
		c := strings.ToLower(strings.TrimSpace(raw))
		if c == "" {
			continue
		}
		cBase := stripProvider(c)
		if rm == c || rmBase == cBase {
			return true
		}
		for _, sep := range []string{"-", "@", ":"} {
			if strings.HasPrefix(rm, c+sep) || strings.HasPrefix(rmBase, cBase+sep) {
				return true
			}
		}
	}
	return false
}

// ValidateCLIProvider rejects forbidden provider names (such as openai or azure)
// on offline CLI invocations.
func ValidateCLIProvider(provider string) error {
	p := strings.ToLower(strings.TrimSpace(provider))
	if p == "" {
		return nil
	}
	for _, bad := range []string{"openai", "azure", "chatgpt", "codex"} {
		if strings.Contains(p, bad) {
			return fmt.Errorf("%w: forbidden provider %q", ErrNoAllowedModel, provider)
		}
	}
	return nil
}

// ValidateCLIModelCmd restricts -model-cmd to the known non-GPT CLI allowlist.
func ValidateCLIModelCmd(cmd string) error {
	c := strings.TrimSpace(cmd)
	if c == "" {
		return fmt.Errorf("%w: empty model command", ErrNoAllowedModel)
	}
	base := strings.ToLower(filepath.Base(c))
	base = strings.TrimSuffix(base, ".exe")
	if !slices.Contains(allowedCLIModelCmds, base) {
		return fmt.Errorf("%w: model command %q is not in non-GPT allowlist (%s)",
			ErrNoAllowedModel, cmd, strings.Join(allowedCLIModelCmds, ", "))
	}
	return nil
}

// SanitizeNoGPTModels filters models using both IsForbiddenGPTModel and the
// allowlist (DefaultAllowedModelPrefixes plus extraAllowPrefixes), returning
// (allowed, stripped, err). Returns ErrNoAllowedModel when empty.
func SanitizeNoGPTModels(models []string, extraAllowPrefixes ...string) (allowed []string, stripped []string, err error) {
	seen := make(map[string]bool, len(models))
	for _, raw := range models {
		m := strings.TrimSpace(raw)
		if m == "" {
			continue
		}
		if !IsAllowedStanceModel(m, extraAllowPrefixes...) {
			stripped = append(stripped, m)
			continue
		}
		if seen[m] {
			continue
		}
		seen[m] = true
		allowed = append(allowed, m)
	}
	if len(allowed) == 0 {
		return nil, stripped, ErrNoAllowedModel
	}
	return allowed, stripped, nil
}

// SanitizeNoGPTRoute clones rt while stripping every forbidden or unallowlisted
// model from Primary, Long, Short, and Fallback. It never mutates rt.
// Returns ErrNoAllowedModel if rt is nil or no allowed model remains.
func SanitizeNoGPTRoute(rt *model.Route, extraAllowPrefixes ...string) (*model.Route, error) {
	if rt == nil {
		return nil, ErrNoAllowedModel
	}
	var stripped []string
	filterSlice := func(in []string) []string {
		var out []string
		for _, raw := range in {
			m := strings.TrimSpace(raw)
			if m == "" {
				continue
			}
			if !IsAllowedStanceModel(m, extraAllowPrefixes...) {
				stripped = append(stripped, m)
				continue
			}
			if !slices.Contains(out, m) {
				out = append(out, m)
			}
		}
		return out
	}
	filterSingle := func(raw string) string {
		m := strings.TrimSpace(raw)
		if m == "" {
			return ""
		}
		if !IsAllowedStanceModel(m, extraAllowPrefixes...) {
			stripped = append(stripped, m)
			return ""
		}
		return m
	}

	out := &model.Route{
		Primary:   filterSlice(rt.Primary),
		Long:      filterSingle(rt.Long),
		Short:     filterSingle(rt.Short),
		Fallback:  filterSlice(rt.Fallback),
		LongAbove: rt.LongAbove,
		Timeout:   rt.Timeout,
		Stats:     rt.Stats,
		Logf:      rt.Logf,
		Now:       rt.Now,
	}
	if len(stripped) > 0 && rt.Logf != nil {
		rt.Logf("enkeep-memory: stance route stripped disallowed model(s): %s", strings.Join(stripped, ", "))
	}
	if len(out.Primary) == 0 && out.Short == "" {
		if len(out.Fallback) > 0 {
			out.Short = out.Fallback[0]
		} else if out.Long != "" {
			out.Short = out.Long
		}
	}
	if len(out.Primary) == 0 && out.Long == "" && out.Short != "" {
		out.Long = out.Short
	}
	if !out.Enabled() {
		return nil, fmt.Errorf("%w (stripped %d disallowed model(s))", ErrNoAllowedModel, len(stripped))
	}
	return out, nil
}

// RouteChainForEstimate resolves the ordered non-GPT candidate chain for a call
// of estTokens using a filtered copy of rt.
func RouteChainForEstimate(rt *model.Route, estTokens int, extraAllowPrefixes ...string) ([]string, error) {
	clean, err := SanitizeNoGPTRoute(rt, extraAllowPrefixes...)
	if err != nil {
		return nil, err
	}
	var chain []string
	add := func(m string) {
		m = strings.TrimSpace(m)
		if m == "" || !IsAllowedStanceModel(m, extraAllowPrefixes...) || slices.Contains(chain, m) || len(chain) >= 8 {
			return
		}
		chain = append(chain, m)
	}
	for _, m := range clean.Primary {
		add(m)
	}
	if clean.Size(estTokens) == model.SizeLong {
		add(clean.Long)
		add(clean.Short)
	} else {
		add(clean.Short)
		add(clean.Long)
	}
	for _, m := range clean.Fallback {
		add(m)
	}
	if len(chain) == 0 {
		return nil, ErrNoAllowedModel
	}
	return chain, nil
}

// ValidateAndClassify enforces the three generic anti-mixing and speaker-verifiability
// gates on a candidate before persistence:
//  1. Reject AI/assistant operational rules (interaction_rule) via structural
//     subject/actor + assistant-action detection without blocking domain stances.
//  2. Enforce topic/domain anchoring, verbatim quote presence in UnitBody, and
//     reasoning + counterexample/boundary completeness.
//  3. Enforce speaker verifiability: reject quotes explicitly attributed to
//     other speakers in diarized/multi-speaker units (RejectOtherSpeaker);
//     downgrade unattributed recaps and reported speech to tentative_unverified
//     with confidence="tentative" and speaker_verified=false.
func ValidateAndClassify(cand Candidate, src SpeakerContext) (Record, RejectReason) {
	layer := strings.ToLower(strings.TrimSpace(cand.Layer))
	if layer != LayerStance && layer != LayerDomainPrinciple {
		return Record{}, RejectInvalidLayer
	}
	summary := strings.TrimSpace(cand.StanceSummary)
	if summary == "" {
		return Record{}, RejectEmpty
	}
	domain := normalizeDomain(cand.Domain)
	if domain == "" {
		return Record{}, RejectInvalidDomain
	}
	topic := strings.TrimSpace(cand.Topic)
	reasoning := strings.TrimSpace(cand.ReasoningPrinciple)
	counter := strings.TrimSpace(cand.Counterexample)

	// Gate 1: Reject AI/assistant operational rules from mixing into user domain
	// principles or topic stances.
	if IsAIOperationRule(topic, summary, reasoning, counter) {
		return Record{}, RejectAIRule
	}

	// Reject vague personality traits that express no concrete domain judgement or position.
	if isVaguePersonalityStatement(summary, reasoning, counter) {
		return Record{}, RejectVaguePersonality
	}

	// Build, verify against UnitBody / speaker lines, and normalize source citations.
	refs, refReject := buildCandidateSourceRefs(cand, src)
	if refReject != RejectNone {
		return Record{}, refReject
	}
	if len(refs) == 0 {
		return Record{}, RejectMissingQuote
	}

	// Gate 2: Anchoring and completeness checks.
	projects := mergeUniqueSortedLowerStrings(src.Projects, cand.Projects)
	aliases := mergeUniqueSortedStrings(nil, cand.TopicAliases)
	entities := mergeUniqueSortedStrings(nil, cand.Entities)

	if layer == LayerStance {
		if topic == "" {
			return Record{}, RejectMissingAnchor
		}
		if len(projects) == 0 && len(entities) == 0 && len(aliases) == 0 {
			return Record{}, RejectMissingAnchor
		}
	} else {
		if strings.TrimSpace(cand.Domain) == "" {
			return Record{}, RejectMissingAnchor
		}
		if reasoning == "" {
			return Record{}, RejectMissingReasoning
		}
		if counter == "" {
			return Record{}, RejectMissingCounterexample
		}
		if topic == "" {
			topic = domain
		}
		if isSingleQuoteParaphrase(summary, refs) {
			return Record{}, RejectParaphrase
		}
	}

	// Gate 3: Speaker verifiability & epistemic downgrade.
	verifiedSelf := false
	for i := range refs {
		if refs[i].SpeakerStatus == SpeakerVerifiedSelf && refs[i].SpeakerVerified {
			verifiedSelf = true
		} else {
			refs[i].SpeakerVerified = false
		}
	}

	status := StatusActive
	confidence := normalizeConfidence(cand.Confidence)
	if !verifiedSelf {
		status = StatusTentativeUnverified
		confidence = ConfidenceTentative
	} else if confidence == "" {
		if countVerifiedDistinctRefs(refs) >= 2 {
			confidence = ConfidenceHigh
		} else {
			confidence = ConfidenceMedium
		}
	}

	updatedAt := strings.TrimSpace(src.UpdatedAt)
	if updatedAt == "" {
		updatedAt = strings.TrimSpace(cand.UpdatedAt)
	}
	if updatedAt == "" && strings.TrimSpace(src.Day) != "" {
		if t, err := time.Parse("2006-01-02", strings.TrimSpace(src.Day)); err == nil {
			updatedAt = t.UTC().Format(time.RFC3339)
		}
	}
	if updatedAt == "" {
		updatedAt = time.Now().UTC().Format(time.RFC3339)
	}

	originSpace := strings.TrimSpace(src.OriginSpace)
	if originSpace == "" {
		originSpace = strings.TrimSpace(cand.OriginSpace)
	}

	where := cand.Where.Clone()
	if where == nil {
		where = deriveDefaultWhere(projects, originSpace)
	} else {
		where = sanitizeWhereHint(where)
	}

	rec := Record{
		ID:                 DeterministicID(layer, domain, topic, summary),
		Layer:              layer,
		Domain:             domain,
		Topic:              topic,
		TopicAliases:       aliases,
		Projects:           projects,
		Entities:           entities,
		StanceSummary:      summary,
		ReasoningPrinciple: reasoning,
		Counterexample:     counter,
		SourceRefs:         refs,
		UpdatedAt:          updatedAt,
		Confidence:         confidence,
		Status:             status,
		Supersedes:         strings.TrimSpace(cand.Supersedes),
		OriginSpace:        originSpace,
		Where:              where,
	}
	normalizeRecordSlices(&rec)
	return rec, RejectNone
}

// IsAIOperationRule reports whether a candidate is an operational directive
// governing how an AI assistant/agent behaves toward the user (interaction,
// replies, confirmation, tool/repo workflow) rather than the user's own
// domain/business/technical judgement.
//
// Detection is strictly structural (subject/actor or implicit-assistant
// interaction imperative), never blocking domain-level stances about AI
// products, models, routing, extensibility, or prompts.
func IsAIOperationRule(topic, summary, reasoning, counter string) bool {
	sumLower := strings.ToLower(strings.TrimSpace(summary))
	if sumLower == "" {
		return false
	}
	topicLower := strings.ToLower(strings.TrimSpace(topic))
	head := strings.TrimSpace(topicLower + " " + sumLower)

	// 1. Explicit AI/assistant/agent actor subjects paired with a behavioral
	//    directive or interaction/workflow action (word-boundary matched).
	explicitENActorDirectives := []string{
		"assistant must", "assistant should", "assistant may not", "assistant cannot", "assistant never", "assistant always",
		"assistant replies must", "assistant replies should", "assistant responses must", "assistant responses should",
		"ai must", "ai should", "ai may not", "ai cannot", "ai never", "ai always",
		"the ai must", "the ai should", "the ai may not", "the ai cannot", "the ai never",
		"agent must", "agent should", "agent may not", "agent cannot", "agent never", "agent always",
		"copilot must", "copilot should", "copilot never",
		"chatbot must", "chatbot should", "chatbot never",
		"bot must", "bot should", "bot never",
	}
	for _, p := range explicitENActorDirectives {
		if hasASCIIPhrase(sumLower, p) {
			return true
		}
	}

	explicitZHActors := []string{
		"助手", "智能体", "给ai",
		"ai必须", "ai应当", "ai应该", "ai不得", "ai不要", "ai不能", "ai回复", "ai回答", "ai汇报",
		"代理必须", "代理应当", "代理应该", "代理不得", "代理不要", "代理不能", "代理在提交", "代理提交",
	}
	zhDirectives := []string{
		"必须", "应该", "应当", "不得", "不要", "禁止", "优先",
		"先问", "先查", "先确认", "先质疑",
		"回复", "回答", "汇报", "附带", "格式化", "跑测试", "提交", "只改", "只走",
	}
	for _, actor := range explicitZHActors {
		if strings.Contains(sumLower, actor) {
			for _, dir := range zhDirectives {
				if strings.Contains(sumLower, dir) {
					return true
				}
			}
		}
	}

	// English explicit assistant/copilot/chatbot/coding-agent actor + word-boundary
	// directive + assistant-interaction/workflow action.
	if hasAnyASCIIWord(head, "assistant", "copilot", "chatbot") {
		if hasAnyASCIIWord(sumLower, "must", "should", "never", "always", "avoid", "prefer", "reply", "replies", "respond", "format", "confirm", "ask", "wrap", "cite", "omit", "include") {
			return true
		}
	}
	if hasAnyASCIIWord(sumLower, "agent") &&
		hasAnyASCIIWord(sumLower, "must", "should", "never", "always", "avoid", "prefer") &&
		hasAnyASCIIWord(sumLower, "reply", "replies", "respond", "prompt", "confirm", "ask", "commit", "committing", "format", "formatting", "diff", "tests", "tool", "tools") {
		return true
	}

	// 2. Implicit-assistant user-interaction or coding-agent workflow imperatives
	//    that target the assistant's own conduct even without naming "assistant".
	implicitENImperatives := []string{
		"when replying to the user", "when answering the user",
		"before answering the user", "before answering", "before replying",
		"in every reply", "in every response",
		"confirm scope with me", "confirm with me before", "ask me before", "check with me before",
		"question necessity before", "push back when",
		"only modify this module", "only edit files in this",
		"run unit tests before committing", "format code before committing",
	}
	for _, p := range implicitENImperatives {
		if hasASCIIPhrase(sumLower, p) {
			return true
		}
	}

	implicitZHImperatives := []string{
		"回答前", "回复前", "回复用户时", "每次回复", "回复时先",
		"先质疑必要性", "先向我确认", "向我确认", "和我确认范围", "先问我",
		"改动只走本", "只改本扩展", "只改本模块", "只改当前模块",
		"提交前自动格式化", "提交代码前", "提交前先跑",
	}
	for _, p := range implicitZHImperatives {
		if strings.Contains(sumLower, p) {
			return true
		}
	}

	return false
}

func hasAnyASCIIWord(s string, words ...string) bool {
	for _, w := range words {
		if hasASCIIWord(s, w) {
			return true
		}
	}
	return false
}

func hasASCIIPhrase(s, phrase string) bool {
	start := 0
	for {
		idx := strings.Index(s[start:], phrase)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(phrase)
		leftOK := pos == 0 || !isASCIIAlphaNum(s[pos-1])
		rightOK := end == len(s) || !isASCIIAlphaNum(s[end])
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
}

func hasASCIIWord(s, word string) bool {
	return hasASCIIPhrase(s, word)
}

func isASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func isVaguePersonalityStatement(summary, reasoning, counter string) bool {
	if reasoning != "" || counter != "" {
		return false
	}
	low := strings.ToLower(strings.TrimSpace(summary))
	if len([]rune(low)) > 40 {
		return false
	}
	vague := []string{
		"user is pragmatic", "user is careful", "user is detail-oriented",
		"user prefers simplicity", "owner is pragmatic", "owner is cautious",
		"用户偏务实", "用户比较务实", "用户注重细节", "用户比较谨慎", "用户追求简单",
	}
	for _, v := range vague {
		if strings.Contains(low, v) {
			return true
		}
	}
	return false
}

func buildCandidateSourceRefs(cand Candidate, src SpeakerContext) ([]SourceRef, RejectReason) {
	var raw []SourceRef
	if len(cand.SourceRefs) > 0 {
		raw = append(raw, cand.SourceRefs...)
	} else if q := strings.TrimSpace(cand.Quote); q != "" {
		loc := strings.TrimSpace(cand.Locator)
		if loc == "" {
			loc = strings.TrimSpace(src.Locator)
		}
		raw = append(raw, SourceRef{
			Source:          strings.TrimSpace(src.Source),
			Ref:             strings.TrimSpace(src.Ref),
			Day:             strings.TrimSpace(src.Day),
			Locator:         loc,
			Quote:           q,
			SpeakerStatus:   src.SpeakerStatus,
			SpeakerVerified: src.SpeakerVerified,
			StaleFetchedAt:  strings.TrimSpace(src.StaleFetchedAt),
		})
	}
	if len(raw) == 0 {
		return nil, RejectMissingQuote
	}

	unitBodyNorm := normalizeMatchRunes(src.UnitBody)
	out := make([]SourceRef, 0, len(raw))
	sawOtherSpeaker := false
	for _, r := range raw {
		if r.Source == "" {
			r.Source = strings.TrimSpace(src.Source)
		}
		if r.Ref == "" {
			r.Ref = strings.TrimSpace(src.Ref)
		}
		if r.Day == "" {
			r.Day = strings.TrimSpace(src.Day)
		}
		if r.Locator == "" {
			r.Locator = strings.TrimSpace(src.Locator)
		}
		if r.StaleFetchedAt == "" {
			r.StaleFetchedAt = strings.TrimSpace(src.StaleFetchedAt)
		}
		r.Quote = strings.TrimSpace(r.Quote)
		if r.Quote == "" || r.Ref == "" {
			continue
		}
		// When UnitBody is supplied, verify the quote actually appears verbatim
		// (modulo case/whitespace/punctuation) inside the source unit body.
		if unitBodyNorm != "" {
			qn := normalizeMatchRunes(r.Quote)
			if len([]rune(qn)) < 4 || !strings.Contains(unitBodyNorm, qn) {
				continue
			}
		}

		// Enforce SpeakerContext ceiling: an unverified unit context can never be
		// self-upgraded to verified_self by a candidate.
		effStatus := normalizeSpeakerStatus(r.SpeakerStatus)
		ctxStatus := normalizeSpeakerStatus(src.SpeakerStatus)
		if ctxStatus == SpeakerUnverifiedRecap || ctxStatus == SpeakerReported {
			effStatus = ctxStatus
		} else if effStatus == "" {
			effStatus = ctxStatus
		}
		if effStatus == "" {
			effStatus = SpeakerUnverifiedRecap
		}
		r.SpeakerStatus = effStatus
		r.SpeakerVerified = effStatus == SpeakerVerifiedSelf && (src.SpeakerStatus == "" || src.SpeakerVerified)

		// On multi-speaker units with resolved speakers, reject quotes that
		// match another participant's line (OtherLines) and do not match OwnerLines.
		matchedOwner := len(src.OwnerLines) > 0 && quoteMatchesAnyLine(r.Quote, src.OwnerLines)
		matchedOther := len(src.OtherLines) > 0 && quoteMatchesAnyLine(r.Quote, src.OtherLines)
		if matchedOther && !matchedOwner {
			sawOtherSpeaker = true
			continue
		}
		if r.SpeakerVerified && len(src.OwnerLines) > 0 && !matchedOwner {
			// Speaker unknown (neither OwnerLines nor OtherLines): downgrade safely.
			r.SpeakerStatus = SpeakerReported
			r.SpeakerVerified = false
		}
		out = append(out, r)
	}
	merged := mergeSourceRefs(nil, out)
	if len(merged) == 0 {
		if sawOtherSpeaker {
			return nil, RejectOtherSpeaker
		}
		return nil, RejectMissingQuote
	}
	return merged, RejectNone
}

func quoteMatchesAnyLine(quote string, lines []string) bool {
	qn := normalizeMatchRunes(quote)
	if len([]rune(qn)) < 4 {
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

func normalizeSpeakerStatus(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case SpeakerVerifiedSelf:
		return SpeakerVerifiedSelf
	case SpeakerUnverifiedRecap:
		return SpeakerUnverifiedRecap
	case SpeakerReported:
		return SpeakerReported
	default:
		return ""
	}
}

func normalizeConfidence(c string) string {
	switch strings.ToLower(strings.TrimSpace(c)) {
	case ConfidenceHigh:
		return ConfidenceHigh
	case ConfidenceMedium:
		return ConfidenceMedium
	case ConfidenceTentative:
		return ConfidenceTentative
	default:
		return ""
	}
}

func deriveDefaultWhere(projects []string, originSpace string) *WhereHint {
	var places []WherePlace
	for _, p := range projects {
		if slug := strings.ToLower(strings.TrimSpace(p)); slug != "" {
			places = append(places, WherePlace{Kind: PlaceKindProject, ID: slug})
		}
	}
	if sp := strings.ToLower(strings.TrimSpace(originSpace)); sp != "" {
		places = append(places, WherePlace{Kind: PlaceKindSpace, ID: sp})
	}
	if len(places) > 0 {
		sortWherePlaces(places)
		return &WhereHint{
			Mode:   WhereModeLimited,
			Places: places,
		}
	}
	return &WhereHint{Mode: WhereModeAny}
}

func sanitizeWhereHint(w *WhereHint) *WhereHint {
	if w == nil {
		return nil
	}
	out := &WhereHint{
		Mode:      strings.ToLower(strings.TrimSpace(w.Mode)),
		Executors: validExecutors(w.Executors),
	}
	switch out.Mode {
	case WhereModeAny, WhereModeLimited, WhereModeUnstated:
	default:
		if len(w.Places) > 0 {
			out.Mode = WhereModeLimited
		} else {
			out.Mode = WhereModeAny
		}
	}
	filterPlaces := func(in []WherePlace) []WherePlace {
		var res []WherePlace
		for _, pl := range in {
			k := strings.ToLower(strings.TrimSpace(pl.Kind))
			id := strings.TrimSpace(pl.ID)
			if id == "" {
				continue
			}
			switch k {
			case PlaceKindSystem, PlaceKindSpace, PlaceKindProject, PlaceKindTask:
				res = append(res, WherePlace{Kind: k, ID: id, Name: strings.TrimSpace(pl.Name)})
			}
		}
		sortWherePlaces(res)
		return res
	}
	out.Places = filterPlaces(w.Places)
	out.Excluded = filterPlaces(w.Excluded)
	out.Reincluded = filterPlaces(w.Reincluded)
	if out.Mode == WhereModeLimited && len(out.Places) == 0 {
		out.Mode = WhereModeAny
	}
	return out
}

// isSingleQuoteParaphrase flags domain_principle summaries that merely copy a
// single raw quote almost verbatim (character-bigram Jaccard >= 0.90) without
// stating a generalized principle.
func isSingleQuoteParaphrase(summary string, refs []SourceRef) bool {
	if len(refs) != 1 {
		return false
	}
	sb := charBigrams(summary)
	qb := charBigrams(refs[0].Quote)
	if len(sb) < 6 || len(qb) < 6 {
		return false
	}
	inter := 0
	for k := range sb {
		if qb[k] {
			inter++
		}
	}
	union := len(sb) + len(qb) - inter
	if union == 0 {
		return false
	}
	return float64(inter)/float64(union) >= 0.90
}

func charBigrams(s string) map[string]bool {
	var runes []rune
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			runes = append(runes, r)
		}
	}
	if len(runes) < 2 {
		return nil
	}
	out := make(map[string]bool, len(runes)-1)
	for i := 0; i+1 < len(runes); i++ {
		out[string(runes[i:i+2])] = true
	}
	return out
}
