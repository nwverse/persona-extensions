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
// governing how an AI assistant/agent behaves toward the user (reply style,
// formatting, reporting, confirmation, or coding-agent workflow) rather than
// the user's own domain/business/industry judgement.
//
// Detection is strictly structural over summary clauses (topic is ignored):
//  1. Sentence-initial explicit assistant/AI/agent subject (excluding industry
//     or product noun compounds such as "voice assistant", "agent frameworks",
//     "智能体平台", "车载语音助手") followed within a short span by a directive
//     modal and an assistant-interaction/delivery/coding-workflow action.
//  2. Second-person user addressee ("for me" / "to me" / "with me" / "给我" /
//     "向我" / "帮我") paired with an imperative/directive and an interaction,
//     delivery, or code-authoring action.
//  3. Subjectless imperative clauses directly instructing reply, answer,
//     report, citation, formatting, or commit behavior.
func IsAIOperationRule(_ string, summary, _, _ string) bool {
	s := strings.TrimSpace(summary)
	if s == "" {
		return false
	}
	clauses := splitRuleClauses(s)
	for _, cl := range clauses {
		if isENAssistantRuleClause(cl) || isZHAssistantRuleClause(cl) {
			return true
		}
	}
	return false
}

func splitRuleClauses(s string) []string {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		switch r {
		case '。', '！', '？', '；', ';', '\n':
			return true
		default:
			return false
		}
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

var (
	enSubjectActors = map[string]bool{
		"assistant": true,
		"copilot":   true,
		"chatbot":   true,
		"bot":       true,
		"agent":     true,
		"ai":        true,
	}
	enBusinessAfterActor = map[string]bool{
		"adoption": true, "market": true, "markets": true, "vendor": true, "vendors": true,
		"framework": true, "frameworks": true, "platform": true, "platforms": true,
		"product": true, "products": true, "ecosystem": true, "industry": true,
		"sector": true, "pricing": true, "growth": true, "model": true, "models": true,
		"system": true, "systems": true, "infrastructure": true, "startup": true, "startups": true,
		"company": true, "companies": true, "architecture": true, "ranking": true,
		"diagnostics": true, "diagnosis": true, "healthcare": true, "strategy": true,
	}
	enModals = map[string]bool{
		"must": true, "should": true, "shall": true, "never": true, "always": true,
		"cannot": true, "can't": true, "may": true, "don't": true, "do": true, "ought": true,
	}
	// Reply, answer, report, formatting, citation, and confirmation actions
	// directly describe assistant-to-user output conduct.
	enReplyDeliveryActions = map[string]bool{
		"reply": true, "replies": true, "respond": true, "response": true, "responses": true,
		"answer": true, "answers": true, "report": true, "reports": true,
		"confirm": true, "ask": true, "format": true, "formatting": true,
		"words": true, "word": true, "conclusion": true, "summary": true, "table": true,
		"markdown": true, "fences": true, "boilerplate": true, "greetings": true,
		"cite": true, "citation": true, "citations": true, "page": true, "pages": true,
		"snippets": true,
	}
	// Coding-workflow actions qualify ONLY when paired with an explicit
	// assistant/agent subject or second-person user addressee ("for me"), so
	// general engineering stances (e.g. "Run offline CLI tests...") are not blocked.
	enCodingWorkflowActions = map[string]bool{
		"commit": true, "committing": true, "tests": true, "code": true, "coding": true,
		"dependencies": true, "dependency": true,
	}
	enImperativeVerbs = map[string]bool{
		"keep": true, "use": true, "reply": true, "respond": true, "answer": true,
		"report": true, "lead": true, "start": true, "begin": true, "end": true,
		"include": true, "attach": true, "omit": true, "avoid": true, "cite": true,
		"format": true, "run": true, "confirm": true, "ask": true, "write": true,
		"add": true, "wrap": true,
	}
	enNonAssistantBusinessWords = map[string]bool{
		"financial": true, "quarterly": true, "revenue": true, "cashflow": true,
		"customer": true, "customers": true, "market": true, "markets": true,
		"radiologists": true, "doctors": true, "patients": true, "clinical": true,
		"cluster": true, "latency": true, "failover": true, "benchmark": true,
		"retention": true, "pricing": true, "protocols": true, "adoption": true,
	}
)

func tokenizeENWords(s string) []string {
	var words []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			words = append(words, cur.String())
			cur.Reset()
		}
	}
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '\'' {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return words
}

func isENAssistantRuleClause(clause string) bool {
	words := tokenizeENWords(clause)
	if len(words) < 3 {
		return false
	}
	hasReplyAction := false
	hasCodingAction := false
	for _, w := range words {
		if enReplyDeliveryActions[w] {
			hasReplyAction = true
		}
		if enCodingWorkflowActions[w] {
			hasCodingAction = true
		}
	}
	if !hasReplyAction && !hasCodingAction {
		return false
	}

	// 1. Sentence-initial explicit assistant/AI/agent subject (after optional "please"/"the"/"my"/"our").
	idx := 0
	for idx < len(words) && (words[idx] == "please" || words[idx] == "the" || words[idx] == "my" || words[idx] == "our") {
		idx++
	}
	if idx < len(words) && enSubjectActors[words[idx]] {
		// Guard against industry/product noun compounds right after the actor word.
		if idx+1 < len(words) && enBusinessAfterActor[words[idx+1]] {
			return false
		}
		// Require a directive modal within <= 2 words after the actor subject
		// (e.g. "assistant must ...", "assistant replies should ...").
		modalFound := false
		limit := idx + 3
		if limit >= len(words) {
			limit = len(words) - 1
		}
		for j := idx + 1; j <= limit; j++ {
			if enModals[words[j]] {
				modalFound = true
				break
			}
		}
		if modalFound {
			return true
		}
	}

	// 2. Second-person user addressee ("for me" / "to me" / "with me" / "ask me" / "tell me")
	//    paired with an imperative or modal and an interaction/delivery/coding action.
	hasAddressee := false
	for i := 0; i < len(words); i++ {
		if words[i] == "me" && i > 0 {
			prev := words[i-1]
			if prev == "for" || prev == "to" || prev == "with" || prev == "ask" || prev == "tell" || prev == "show" || prev == "confirm" {
				hasAddressee = true
				break
			}
		}
	}
	if hasAddressee {
		hasDir := enImperativeVerbs[words[0]] || enModals[words[0]]
		if !hasDir && len(words) >= 2 && (words[0] == "always" || words[0] == "never" || words[0] == "please" || words[0] == "don't" || words[0] == "do") {
			hasDir = true
		}
		if hasDir {
			return true
		}
	}

	// 3. Subjectless imperative clause (verb at position 0, or after always/never/please/don't/do not)
	//    directing assistant-to-user reply/answer/report/formatting/citation behavior.
	if !hasReplyAction {
		return false
	}
	vIdx := 0
	if words[0] == "always" || words[0] == "never" || words[0] == "please" || words[0] == "don't" {
		vIdx = 1
	} else if len(words) >= 2 && words[0] == "do" && words[1] == "not" {
		vIdx = 2
	}
	if vIdx < len(words) && enImperativeVerbs[words[vIdx]] {
		for _, w := range words {
			if enNonAssistantBusinessWords[w] {
				return false
			}
		}
		return true
	}

	return false
}

var (
	zhSubjectActors = []string{"助手", "智能体", "代理", "机器人", "ai"}
	zhBusinessAfter = []string{
		"产品", "平台", "赛道", "市场", "框架", "厂商", "系统", "方案", "模型",
		"行业", "生态", "技术", "能力", "应用", "工具", "服务", "定价", "增长",
		"架构", "研发", "诊断", "医疗", "客服", "语音",
	}
	zhDirectives = []string{
		"必须", "应该", "应当", "不得", "不要", "不能", "禁止", "总是", "一律",
		"优先", "控制", "自动", "先", "附", "用中文", "用英文",
	}
	zhInteractionActions = []string{
		"回复", "回答", "汇报", "确认", "询问", "格式", "字数", "字以内",
		"结论", "表格", "页码", "链接", "证据", "代码", "提交", "测试", "依赖",
	}
	zhAddressees      = []string{"给我", "向我", "帮我", "对我", "问我", "和我"}
	zhImperativeHeads = []string{
		"用中文", "用英文", "回复", "回答", "汇报", "每次回复", "每次回答", "每次汇报",
		"提交代码前", "提交前", "先给", "先附", "先问", "先确认", "保持回复", "控制回复",
		"不要在回复", "不得在回复",
	}
)

func isZHAssistantRuleClause(clause string) bool {
	c := strings.ToLower(strings.TrimSpace(clause))
	if c == "" {
		return false
	}
	hasAction := false
	for _, act := range zhInteractionActions {
		if strings.Contains(c, act) {
			hasAction = true
			break
		}
	}
	if !hasAction {
		return false
	}

	// 1. Sentence-initial explicit subject (optionally preceded by 请/让/要求/希望).
	trimmed := c
	for _, lead := range []string{"请", "让", "要求", "希望"} {
		if strings.HasPrefix(trimmed, lead) {
			trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, lead))
			break
		}
	}
	for _, actor := range zhSubjectActors {
		if !strings.HasPrefix(trimmed, actor) {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(trimmed, actor))
		// For ASCII "ai", require non-ASCII-alphanumeric boundary after "ai".
		if actor == "ai" && len(rest) > 0 && isASCIIAlphaNum(rest[0]) {
			continue
		}
		// Reject industry/product compounds directly following the actor (e.g. 智能体平台).
		isBizCompound := false
		for _, biz := range zhBusinessAfter {
			if strings.HasPrefix(rest, biz) {
				isBizCompound = true
				break
			}
		}
		if isBizCompound {
			return false
		}
		for _, dir := range zhDirectives {
			if strings.Contains(rest, dir) {
				return true
			}
		}
	}

	// 2. Second-person user addressee ("给我"/"向我"/"帮我"/"问我") + interaction/coding action.
	for _, addr := range zhAddressees {
		if strings.Contains(c, addr) {
			return true
		}
	}

	// 3. Subjectless imperative clause instructing reply/answer/report/commit behavior.
	for _, head := range zhImperativeHeads {
		if strings.HasPrefix(c, head) {
			return true
		}
	}

	return false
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

	unitBodyTrimmed := strings.TrimSpace(src.UnitBody)
	unitBodyNorm := normalizeMatchRunes(unitBodyTrimmed)
	if unitBodyTrimmed != "" && unitBodyNorm == "" {
		return nil, RejectMissingQuote
	}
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
